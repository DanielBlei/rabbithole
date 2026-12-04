// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/DanielBlei/rabbithole/internal/feeds"
)

// seedBulkItems records n unread items from source and returns their ids.
func seedBulkItems(t *testing.T, s *Store, source string, n int) []string {
	t.Helper()
	items := make([]feeds.Item, n)
	for i := range items {
		items[i] = feeds.Item{
			ID:     fmt.Sprintf("%s-%d", source, i),
			Source: source,
			Title:  fmt.Sprintf("%s item %d", source, i),
			Link:   fmt.Sprintf("https://example.com/%s/%d", source, i),
		}
	}
	if err := s.Record(context.Background(), items, nil, time.Now()); err != nil {
		t.Fatalf("Record: %v", err)
	}
	ids, err := s.MatchingIDs(context.Background(), ListFilter{})
	if err != nil {
		t.Fatalf("MatchingIDs: %v", err)
	}
	if len(ids) < n {
		t.Fatalf("seeded %d items, store holds %d", n, len(ids))
	}
	return ids
}

func setStatus(t *testing.T, s *Store, id, status string) {
	t.Helper()
	if err := s.UpdateUserStateByID(context.Background(), id, UserPatch{Status: &status}); err != nil {
		t.Fatalf("set status %s: %v", status, err)
	}
}

func TestSetUserStateManyBookmark(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	ids := seedBulkItems(t, s, "S", 3)

	changed, err := s.SetUserStateMany(ctx, ids, ItemBookmark)
	if err != nil || changed != 3 {
		t.Fatalf("first bookmark: changed=%d err=%v, want 3", changed, err)
	}
	for _, id := range ids {
		if !mustGetByID(t, s, id).Bookmarked {
			t.Errorf("item %s not bookmarked", id)
		}
	}
	changed, err = s.SetUserStateMany(ctx, ids, ItemBookmark)
	if err != nil || changed != 0 {
		t.Errorf("second bookmark: changed=%d err=%v, want 0 (already bookmarked)", changed, err)
	}
}

func TestSetUserStateManyStatusActionsSkipNoOpRows(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	ids := seedBulkItems(t, s, "S", 4)
	a, b, c, d := ids[0], ids[1], ids[2], ids[3]
	setStatus(t, s, b, StatusRead)

	// Seen: a is unread so changes, b is already read so does not.
	changed, err := s.SetUserStateMany(ctx, []string{a, b}, ItemSeen)
	if err != nil || changed != 1 {
		t.Fatalf("seen: changed=%d err=%v, want 1", changed, err)
	}
	if got := mustGetByID(t, s, a).Status; got != StatusRead {
		t.Errorf("seen: a status = %s, want read", got)
	}

	// Hide: a and b are read, c is unread; all three change, a second pass none.
	changed, err = s.SetUserStateMany(ctx, []string{a, b, c}, ItemHide)
	if err != nil || changed != 3 {
		t.Fatalf("hide: changed=%d err=%v, want 3", changed, err)
	}
	changed, err = s.SetUserStateMany(ctx, []string{a, b, c}, ItemHide)
	if err != nil || changed != 0 {
		t.Errorf("hide again: changed=%d err=%v, want 0", changed, err)
	}

	// Unhide: a, b and c are skipped and go back to unread; d was never hidden,
	// and the unknown id is ignored.
	changed, err = s.SetUserStateMany(ctx, []string{a, b, c, d, "no-such-item"}, ItemUnhide)
	if err != nil || changed != 3 {
		t.Fatalf("unhide: changed=%d err=%v, want 3", changed, err)
	}
	for _, id := range []string{a, b, c, d} {
		if got := mustGetByID(t, s, id).Status; got != StatusUnread {
			t.Errorf("unhide: item %s status = %s, want unread", id, got)
		}
	}
}

func TestSetUserStateManyChunksLargeIDLists(t *testing.T) {
	s := openTestStore(t)
	ids := seedBulkItems(t, s, "S", 1200)

	changed, err := s.SetUserStateMany(context.Background(), ids, ItemSeen)
	if err != nil || changed != len(ids) {
		t.Fatalf("seen over %d ids: changed=%d err=%v", len(ids), changed, err)
	}
}

func TestSetUserStateManyEmptyAndUnknown(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	seedBulkItems(t, s, "S", 1)

	if changed, err := s.SetUserStateMany(ctx, nil, ItemHide); err != nil || changed != 0 {
		t.Errorf("empty ids: changed=%d err=%v, want 0, nil", changed, err)
	}
	if changed, err := s.SetUserStateMany(ctx, []string{"no-such-item"}, ItemHide); err != nil || changed != 0 {
		t.Errorf("unknown ids: changed=%d err=%v, want 0, nil", changed, err)
	}
	if _, err := s.SetUserStateMany(ctx, []string{"x"}, ItemBulkOp("delete")); err == nil {
		t.Error("unknown action: want an error")
	}
}

func TestSetUserStateManyStampsUpdatedAt(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	ids := seedBulkItems(t, s, "S", 1)
	old := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := s.exec(ctx, "UPDATE items SET updated_at = ? WHERE id = ?", sqlTime(old), ids[0]); err != nil {
		t.Fatalf("backdate: %v", err)
	}

	if _, err := s.SetUserStateMany(ctx, ids, ItemBookmark); err != nil {
		t.Fatalf("SetUserStateMany: %v", err)
	}
	var updated time.Time
	if err := s.queryRow(ctx, "SELECT updated_at FROM items WHERE id = ?", ids[0]).Scan(&updated); err != nil {
		t.Fatalf("read updated_at: %v", err)
	}
	if !updated.After(old) {
		t.Errorf("updated_at = %v, want it moved past %v", updated, old)
	}
}

func TestMatchingIDsScopesByStatusAndSource(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	a := seedBulkItems(t, s, "A", 2)
	seedBulkItems(t, s, "B", 2)
	setStatus(t, s, a[0], StatusRead)

	all, err := s.MatchingIDs(ctx, ListFilter{Statuses: []string{StatusUnread, StatusRead}})
	if err != nil || len(all) != 4 {
		t.Fatalf("read and unread: len=%d err=%v, want 4", len(all), err)
	}
	unread, err := s.MatchingIDs(ctx, ListFilter{Statuses: []string{StatusUnread}, Sources: []string{"A"}})
	if err != nil || !slices.Equal(unread, []string{a[1]}) {
		t.Errorf("unread from A: got %v err=%v, want [%s]", unread, err, a[1])
	}
	read, err := s.MatchingIDs(ctx, ListFilter{Statuses: []string{StatusRead}})
	if err != nil || !slices.Equal(read, []string{a[0]}) {
		t.Errorf("read: got %v err=%v, want [%s]", read, err, a[0])
	}
}

func TestMatchingIDsIgnoresLimitAndSort(t *testing.T) {
	s := openTestStore(t)
	seedBulkItems(t, s, "S", 150)

	ids, err := s.MatchingIDs(context.Background(), ListFilter{
		Statuses: []string{StatusUnread},
		Limit:    10,
		SortBy:   SortByOldest,
	})
	if err != nil {
		t.Fatalf("MatchingIDs: %v", err)
	}
	if len(ids) != 150 {
		t.Errorf("len = %d, want all 150 matches", len(ids))
	}
}

func TestMatchingIDsEmptyIsNotNil(t *testing.T) {
	s := openTestStore(t)
	seedBulkItems(t, s, "S", 1)

	ids, err := s.MatchingIDs(context.Background(), ListFilter{Sources: []string{"nothing"}})
	if err != nil {
		t.Fatalf("MatchingIDs: %v", err)
	}
	if ids == nil || len(ids) != 0 {
		t.Errorf("ids = %#v, want a non-nil empty slice", ids)
	}
}

func TestMatchingIDsRejectsInvalidFilter(t *testing.T) {
	s := openTestStore(t)
	_, err := s.MatchingIDs(context.Background(), ListFilter{Statuses: []string{"bogus"}})
	if !errors.Is(err, ErrInvalidFilter) {
		t.Errorf("err = %v, want ErrInvalidFilter", err)
	}
}
