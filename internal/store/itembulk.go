// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// ItemBulkOp names an action applied to many items at once.
type ItemBulkOp string

const (
	ItemBookmark ItemBulkOp = "bookmark"
	ItemSeen     ItemBulkOp = "seen"
	ItemHide     ItemBulkOp = "hide"
	ItemUnhide   ItemBulkOp = "unhide"
)

// itemBulkChunk bounds how many ids go into one IN list.
const itemBulkChunk = 500

// change returns the SET clause and the WHERE condition that selects the rows
// the action changes. A row already in the target state fails the condition,
// so it is neither written nor counted.
func (op ItemBulkOp) change() (set string, setArgs []any, cond string, condArgs []any, err error) {
	switch op {
	case ItemBookmark:
		return "bookmarked = TRUE", nil, "bookmarked = FALSE", nil, nil
	case ItemSeen:
		return "status = ?", []any{StatusRead}, "status <> ?", []any{StatusRead}, nil
	case ItemHide:
		return "status = ?", []any{StatusSkipped}, "status <> ?", []any{StatusSkipped}, nil
	case ItemUnhide:
		return "status = ?", []any{StatusUnread}, "status = ?", []any{StatusSkipped}, nil
	}
	return "", nil, "", nil, fmt.Errorf("unknown item bulk action %q", op)
}

// SetUserStateMany applies op to the items named by ids in one transaction and
// returns how many rows it changed. Ids that match no item are ignored, and
// rows already in the state op would set are left untouched and not counted.
// Changed rows get the same updated_at stamp a single-item update writes.
func (s *Store) SetUserStateMany(ctx context.Context, ids []string, op ItemBulkOp) (int, error) {
	set, setArgs, cond, condArgs, err := op.change()
	if err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	var changed int
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		now := sqlTime(time.Now())
		for start := 0; start < len(ids); start += itemBulkChunk {
			chunk := ids[start:min(start+itemBulkChunk, len(ids))]
			q := "UPDATE items SET " + set + ", updated_at = ? WHERE id IN (" +
				placeholders(len(chunk)) + ") AND " + cond

			args := make([]any, 0, len(setArgs)+1+len(chunk)+len(condArgs))
			args = append(args, setArgs...)
			args = append(args, now)
			for _, id := range chunk {
				args = append(args, id)
			}
			args = append(args, condArgs...)

			res, err := s.txExec(ctx, tx, q, args...)
			if err != nil {
				return fmt.Errorf("bulk update items: %w", err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return fmt.Errorf("rows affected: %w", err)
			}
			changed += int(n)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return changed, nil
}

// MatchingIDs returns the id of every item filter matches, in no particular
// order. Limit and SortBy are ignored, so the result is the whole set and not
// one page of it. An empty result is an empty slice, never nil.
func (s *Store) MatchingIDs(ctx context.Context, filter ListFilter) ([]string, error) {
	if err := filter.validate(); err != nil {
		return nil, err
	}
	where, args := filter.whereClause(s.d)
	q := "SELECT id FROM items"
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	rows, err := s.query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("query matching ids: %w", err)
	}
	defer func() { _ = rows.Close() }()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan matching id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read matching ids: %w", err)
	}
	return ids, nil
}
