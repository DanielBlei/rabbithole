package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/DanielBlei/rabbithole/internal/feeds"
)

const recordRetryLimit = 3

// ItemIdentityResolution is the shared answer to "which canonical row does this
// incoming item represent?" Ingestion uses it before scoring so candidates that
// arrive under different derived IDs but resolve to one row are scored at most
// once, while Record performs the same resolution again inside its transaction.
type ItemIdentityResolution struct {
	Item                   feeds.Item
	CanonicalID            string
	Exists                 bool
	Scored                 bool
	RequiresMetadataUpdate bool
}

// ItemIdentityExclusion carries every persisted identity a scoring operation
// must exclude from adaptive feedback. IDs, raw GUIDs, and links are handled
// independently because an incoming item may expose any subset of them.
type ItemIdentityExclusion struct {
	IDs   []string
	GUIDs []string
	Links []string
}

// NewItemIdentityExclusion normalizes an incoming candidate set into its
// nonempty identity keys.
func NewItemIdentityExclusion(items []feeds.Item) ItemIdentityExclusion {
	exclusion := ItemIdentityExclusion{}
	seenID := make(map[string]struct{}, len(items))
	seenGUID := make(map[string]struct{}, len(items))
	seenLink := make(map[string]struct{}, len(items))
	for _, item := range items {
		if item.ID != "" {
			if _, exists := seenID[item.ID]; !exists {
				seenID[item.ID] = struct{}{}
				exclusion.IDs = append(exclusion.IDs, item.ID)
			}
		}
		if strings.TrimSpace(item.GUID) != "" {
			if _, exists := seenGUID[item.GUID]; !exists {
				seenGUID[item.GUID] = struct{}{}
				exclusion.GUIDs = append(exclusion.GUIDs, item.GUID)
			}
		}
		if strings.TrimSpace(item.Link) != "" {
			if _, exists := seenLink[item.Link]; !exists {
				seenLink[item.Link] = struct{}{}
				exclusion.Links = append(exclusion.Links, item.Link)
			}
		}
	}
	return exclusion
}

type itemIdentityRow struct {
	id           string
	guid         sql.NullString
	link         sql.NullString
	feedID       sql.NullString
	identityKind sql.NullString
	scored       bool
}

// ResolveItems maps each incoming item to its canonical row. It detects
// ambiguous ID/GUID/link matches before ingestion spends model inference on
// them. The result is advisory for scoring; Record re-resolves under its write
// transaction before persisting.
func (s *Store) ResolveItems(ctx context.Context, items []feeds.Item) ([]ItemIdentityResolution, error) {
	ids := make([]string, 0, len(items))
	guids := make([]string, 0, len(items))
	links := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
		if strings.TrimSpace(item.GUID) != "" {
			guids = append(guids, item.GUID)
		}
		if strings.TrimSpace(item.Link) != "" {
			links = append(links, item.Link)
		}
	}

	byID, byGUID, byLink, err := s.identityRows(ctx, uniqueStrings(ids), uniqueStrings(guids), uniqueStrings(links))
	if err != nil {
		return nil, err
	}

	out := make([]ItemIdentityResolution, 0, len(items))
	for _, item := range items {
		rows := collectIdentityRows(byID, byGUID, byLink, item)
		if len(rows) == 1 && urlReused(item, rows[0]) {
			// The parser-derived link ID is occupied by a row that has moved off
			// this URL: a different article now owns it. Reallocate a stable,
			// distinct identity and resolve that instead of inheriting the row.
			item = reallocatedIdentity(item)
			xID, xGUID, xLink, ierr := s.identityRows(ctx, []string{item.ID}, nil, nil)
			if ierr != nil {
				return nil, ierr
			}
			rows = collectIdentityRows(xID, xGUID, xLink, item)
		}
		if len(rows) == 0 {
			out = append(out, ItemIdentityResolution{
				Item:        item,
				CanonicalID: item.ID,
			})
			continue
		}
		if len(rows) > 1 {
			return nil, fmt.Errorf("%w: item %s matches %d rows", ErrItemIdentityConflict, item.ID, len(rows))
		}
		row := rows[0]
		if guidLinkConflict(item, row) {
			return nil, fmt.Errorf("%w: item %s link %s conflicts with stored guid %s",
				ErrItemIdentityConflict, item.ID, item.Link, row.guid.String)
		}
		out = append(out, ItemIdentityResolution{
			Item:                   item,
			CanonicalID:            row.id,
			Exists:                 true,
			Scored:                 row.scored,
			RequiresMetadataUpdate: itemRequiresMetadataUpdate(item, row),
		})
	}
	return out, nil
}

func (s *Store) identityRows(
	ctx context.Context,
	ids, guids, links []string,
) (map[string]*itemIdentityRow, map[string]*itemIdentityRow, map[string]*itemIdentityRow, error) {
	byID := make(map[string]*itemIdentityRow, len(ids))
	byGUID := make(map[string]*itemIdentityRow, len(guids))
	byLink := make(map[string]*itemIdentityRow, len(links))

	// A row's GUID and link are current only for the query that matched on
	// them. Indexing them from other queries would keep a stale alias after a
	// concurrent write moved the row, so an incoming item could resolve to a
	// row that no longer owns that GUID or link.
	add := func(rows []*itemIdentityRow, column string) {
		for _, row := range rows {
			byID[row.id] = row
			if column == "guid" && row.guid.Valid && row.guid.String != "" {
				byGUID[row.guid.String] = row
			}
			if column == "link" && row.link.Valid && row.link.String != "" {
				byLink[row.link.String] = row
			}
		}
	}

	for _, query := range []struct {
		column string
		values []string
	}{
		{column: "id", values: ids},
		{column: "guid", values: guids},
		{column: "link", values: links},
	} {
		values := query.values
		column := query.column
		for start := 0; start < len(values); start += linkChunkSize {
			chunk := values[start:min(start+linkChunkSize, len(values))]
			rows, err := s.queryIdentityChunk(ctx, column, chunk)
			if err != nil {
				return nil, nil, nil, err
			}
			add(rows, column)
		}
	}
	return byID, byGUID, byLink, nil
}

func (s *Store) queryIdentityChunk(ctx context.Context, column string, values []string) ([]*itemIdentityRow, error) {
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(values)), ",")
	query := `SELECT id, guid, link, feed_id, identity_kind, llm_score IS NOT NULL
		FROM items WHERE ` + column + ` IN (` + placeholders + `)`
	rows, err := s.query(ctx, query, stringsToAny(values)...)
	if err != nil {
		return nil, fmt.Errorf("query item identities by %s: %w", column, err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]*itemIdentityRow, 0, len(values))
	for rows.Next() {
		row := &itemIdentityRow{}
		if err := rows.Scan(&row.id, &row.guid, &row.link, &row.feedID,
			&row.identityKind, &row.scored); err != nil {
			return nil, fmt.Errorf("scan item identity by %s: %w", column, err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate item identities by %s: %w", column, err)
	}
	return out, nil
}

// guidLinkConflict reports whether item matches an existing row only through a
// shared link while both carry different, nonblank GUIDs. That is an ambiguous
// identity (two distinct GUIDs on one URL), so it must be rejected rather than
// silently reusing the row and dropping the incoming GUID. A stored row with no
// GUID (a pending backfill) or identical GUIDs is not a conflict.
func guidLinkConflict(item feeds.Item, row *itemIdentityRow) bool {
	if strings.TrimSpace(item.GUID) == "" || !row.guid.Valid {
		return false
	}
	stored := strings.TrimSpace(row.guid.String)
	return stored != "" && stored != strings.TrimSpace(item.GUID)
}

// linkDerivedID reports whether the item's canonical ID is derived from its link
// alone. Such IDs come from feed parsing, not an explicit canonical key, so they
// must not be treated as permanent aliases for a URL an article has since left.
func linkDerivedID(item feeds.Item) bool {
	return strings.TrimSpace(item.GUID) == "" && strings.TrimSpace(item.Link) != ""
}

// urlReused reports whether a link-derived item matched row only through its
// derived ID while row no longer owns the item's current link. That means a new
// article now occupies the URL, so row's score and user state must not transfer.
func urlReused(item feeds.Item, row *itemIdentityRow) bool {
	if !linkDerivedID(item) {
		return false
	}
	return !row.link.Valid || row.link.String != item.Link
}

// reallocatedIdentity gives a link-derived item whose parser ID collides with a
// row that moved off its link a distinct, stable canonical ID: the feed-scoped
// fallback fingerprint when derivable, otherwise a domain-tagged hash. This keeps
// the new article separate across runs instead of inheriting the moved row.
func reallocatedIdentity(item feeds.Item) feeds.Item {
	if id, ok := feeds.FallbackID(item.FeedID, item.Title, item.Summary, item.DateKind, item.Published); ok {
		item.ID = id
		return item
	}
	sum := sha256.Sum256([]byte("rabbithole.url-reuse.v1\x00" + item.Link + "\x00" + item.Title))
	item.ID = hex.EncodeToString(sum[:])
	return item
}

func collectIdentityRows(
	byID, byGUID, byLink map[string]*itemIdentityRow,
	item feeds.Item,
) []*itemIdentityRow {
	seen := make(map[string]bool, 3)
	var rows []*itemIdentityRow
	add := func(row *itemIdentityRow) {
		if row == nil || seen[row.id] {
			return
		}
		seen[row.id] = true
		rows = append(rows, row)
	}
	add(byID[item.ID])
	if strings.TrimSpace(item.GUID) != "" {
		add(byGUID[item.GUID])
	}
	if strings.TrimSpace(item.Link) != "" {
		add(byLink[item.Link])
	}
	return rows
}

func itemRequiresMetadataUpdate(item feeds.Item, row *itemIdentityRow) bool {
	return metadataChanges(item, row) != nil
}

func metadataChanges(item feeds.Item, row *itemIdentityRow) []metadataChange {
	var changes []metadataChange
	if !row.guid.Valid && strings.TrimSpace(item.GUID) != "" {
		changes = append(changes, metadataChange{column: "guid", value: item.GUID})
	}
	if strings.TrimSpace(item.Link) != "" &&
		(!row.link.Valid || row.link.String != item.Link) {
		changes = append(changes, metadataChange{column: "link", value: item.Link})
	}
	if !row.feedID.Valid && strings.TrimSpace(item.FeedID) != "" {
		changes = append(changes, metadataChange{column: "feed_id", value: item.FeedID})
	}
	if len(changes) > 0 {
		kind := inferredIdentityKind(item)
		if kind != "" && (!row.identityKind.Valid || isLegacyIdentityKind(row.identityKind.String)) {
			changes = append(changes, metadataChange{column: "identity_kind", value: kind})
		}
	}
	return changes
}

type metadataChange struct {
	column string
	value  string
}

func isLegacyIdentityKind(kind string) bool {
	return kind == "" || kind == "legacy" || kind == "legacy_linkless"
}

func inferredIdentityKind(item feeds.Item) string {
	switch {
	case strings.TrimSpace(item.GUID) != "":
		return "guid"
	case strings.TrimSpace(item.Link) != "":
		return "link"
	default:
		return "fallback"
	}
}

func (s *Store) recordWithRetries(ctx context.Context, all []feeds.Item, scored []DigestEntry, day time.Time) error {
	for _, item := range all {
		if strings.TrimSpace(item.ID) == "" {
			return fmt.Errorf("record item id cannot be blank")
		}
	}
	var lastErr error
	for attempt := 0; attempt < recordRetryLimit; attempt++ {
		err := s.recordTx(ctx, all, scored, day)
		if err == nil {
			return nil
		}
		if errors.Is(err, ErrItemIdentityConflict) || !isRetryablePersistenceError(err) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		lastErr = err
	}
	return fmt.Errorf("record items after %d attempts: %w", recordRetryLimit, lastErr)
}

func isRetryablePersistenceError(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	switch pgErr.Code {
	case "23505", "40001", "40P01":
		return true
	default:
		return false
	}
}

func (s *Store) recordTx(ctx context.Context, all []feeds.Item, scored []DigestEntry, day time.Time) error {
	byID := make(map[string]DigestEntry, len(scored))
	for _, entry := range scored {
		byID[entry.Item.ID] = entry
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin record tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	const insertQuery = `INSERT INTO items
		(id, source, title, link, summary, published_at, created_at, updated_at,
		 llm_score, llm_score_reason, llm_score_model, llm_profile_id,
		 llm_profile_name, llm_profile_hash, llm_feedback_positive,
		 llm_feedback_negative, llm_feedback_hash, digested_on, tags,
		 guid, feed_id, identity_kind)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT DO NOTHING`
	stmt, err := s.prepareTx(ctx, tx, insertQuery)
	if err != nil {
		return fmt.Errorf("prepare item insert: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	now := sqlTime(time.Now())
	dayStr := day.Format("2006-01-02")
	changed := false
	for _, item := range all {
		entry, hasScore := byID[item.ID]
		inserted, err := s.insertItemTx(ctx, stmt, item, entry, hasScore, now, dayStr)
		if err != nil {
			return err
		}
		if inserted {
			changed = true
			continue
		}

		row, eff, err := s.resolveItemTx(ctx, tx, item)
		if err != nil {
			return err
		}
		if row == nil {
			inserted, err = s.insertItemTx(ctx, stmt, eff, entry, hasScore, now, dayStr)
			if err != nil {
				return err
			}
			if !inserted {
				return fmt.Errorf("item %s disappeared after insert conflict", eff.ID)
			}
			changed = true
			continue
		}
		updated, err := s.updateItemTx(ctx, tx, eff, entry, hasScore, row, now, dayStr)
		if err != nil {
			return err
		}
		changed = changed || updated
	}
	if !changed {
		return tx.Commit()
	}
	return s.commitWrite(ctx, tx)
}

func (s *Store) insertItemTx(
	ctx context.Context,
	stmt *sql.Stmt,
	item feeds.Item,
	entry DigestEntry,
	hasScore bool,
	now any,
	dayStr string,
) (bool, error) {
	var (
		llmScore       any
		llmScoreReason any
		llmScoreModel  any
		profileID      any
		profileName    any
		profileHash    any
		feedbackPos    any
		feedbackNeg    any
		feedbackHash   any
		digestDay      any
	)
	if hasScore {
		llmScore = entry.Score
		llmScoreReason = entry.Reason
		if entry.Model != "" {
			llmScoreModel = entry.Model
		}
		if entry.ProfileID != "" {
			profileID = entry.ProfileID
		}
		if entry.ProfileName != "" {
			profileName = entry.ProfileName
		}
		if entry.ProfileHash != "" {
			profileHash = entry.ProfileHash
		}
		if entry.FeedbackHash != "" {
			feedbackPos = entry.FeedbackPositive
			feedbackNeg = entry.FeedbackNegative
			feedbackHash = entry.FeedbackHash
		}
		if entry.Digested {
			digestDay = dayStr
		}
	}
	var tags any
	if joined := strings.Join(item.Tags, ","); joined != "" {
		tags = joined
	}
	result, err := stmt.ExecContext(ctx,
		item.ID, item.Source, item.Title, nullableText(item.Link), item.Summary,
		sqlTimeOrNull(item.Published), now, now, llmScore, llmScoreReason, llmScoreModel,
		profileID, profileName, profileHash, feedbackPos, feedbackNeg, feedbackHash,
		digestDay, tags, nullableText(item.GUID), nullableText(item.FeedID),
		inferredIdentityKind(item))
	if err != nil {
		return false, fmt.Errorf("insert item %s: %w", item.ID, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("insert item %s rows affected: %w", item.ID, err)
	}
	return affected == 1, nil
}

func (s *Store) queryResolvedRows(ctx context.Context, tx *sql.Tx, item feeds.Item) ([]*itemIdentityRow, error) {
	query := `SELECT id, guid, link, feed_id, identity_kind, llm_score IS NOT NULL
		FROM items
		WHERE id = ?
		   OR (? <> '' AND guid = ?)
		   OR (? <> '' AND link = ?)
		ORDER BY id`
	if s.d.name() == "postgres" {
		query += ` FOR UPDATE`
	}
	rows, err := s.txQuery(ctx, tx, query,
		item.ID, item.GUID, item.GUID, item.Link, item.Link)
	if err != nil {
		return nil, fmt.Errorf("resolve item %s: %w", item.ID, err)
	}
	defer func() { _ = rows.Close() }()

	var out []*itemIdentityRow
	for rows.Next() {
		row := &itemIdentityRow{}
		if err := rows.Scan(&row.id, &row.guid, &row.link, &row.feedID,
			&row.identityKind, &row.scored); err != nil {
			return nil, fmt.Errorf("scan resolved item %s: %w", item.ID, err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate resolved item %s: %w", item.ID, err)
	}
	return out, nil
}

// resolveItemTx resolves item to at most one persisted row, returning the
// effective item too: when a parser-derived link ID matches a row that has moved
// off that link (a new article now occupies the URL), the item is reallocated a
// stable, distinct identity and resolved under it instead of inheriting the moved
// row. The returned item carries the ID that must be inserted or updated.
func (s *Store) resolveItemTx(
	ctx context.Context,
	tx *sql.Tx,
	item feeds.Item,
) (*itemIdentityRow, feeds.Item, error) {
	out, err := s.queryResolvedRows(ctx, tx, item)
	if err != nil {
		return nil, item, err
	}
	if len(out) == 0 {
		return nil, item, nil
	}
	if len(out) > 1 {
		return nil, item, fmt.Errorf("%w: item %s matches %d rows", ErrItemIdentityConflict, item.ID, len(out))
	}
	if urlReused(item, out[0]) {
		item = reallocatedIdentity(item)
		alt, altErr := s.queryResolvedRows(ctx, tx, item)
		if altErr != nil {
			return nil, item, altErr
		}
		switch {
		case len(alt) == 0:
			return nil, item, nil
		case len(alt) > 1:
			return nil, item, fmt.Errorf("%w: item %s matches %d rows", ErrItemIdentityConflict, item.ID, len(alt))
		case urlReused(item, alt[0]):
			return nil, item, fmt.Errorf(
				"%w: item %s cannot relocate off a reused link",
				ErrItemIdentityConflict, item.ID,
			)
		case guidLinkConflict(item, alt[0]):
			return nil, item, fmt.Errorf("%w: item %s link %s conflicts with stored guid %s",
				ErrItemIdentityConflict, item.ID, item.Link, alt[0].guid.String)
		}
		return alt[0], item, nil
	}
	if guidLinkConflict(item, out[0]) {
		return nil, item, fmt.Errorf("%w: item %s link %s conflicts with stored guid %s",
			ErrItemIdentityConflict, item.ID, item.Link, out[0].guid.String)
	}
	return out[0], item, nil
}

func (s *Store) updateItemTx(
	ctx context.Context,
	tx *sql.Tx,
	item feeds.Item,
	entry DigestEntry,
	hasScore bool,
	row *itemIdentityRow,
	now any,
	dayStr string,
) (bool, error) {
	changes := metadataChanges(item, row)
	scoreUpdate := hasScore && !row.scored
	if len(changes) == 0 && !scoreUpdate {
		return false, nil
	}

	sets := make([]string, 0, 15)
	args := make([]any, 0, 16)
	for _, change := range changes {
		sets = append(sets, change.column+" = ?")
		args = append(args, change.value)
	}
	if scoreUpdate {
		sets = append(sets,
			"llm_score = ?", "llm_score_reason = ?", "llm_score_model = ?",
			"llm_profile_id = ?", "llm_profile_name = ?", "llm_profile_hash = ?",
			"llm_feedback_positive = ?", "llm_feedback_negative = ?",
			"llm_feedback_hash = ?", "digested_on = COALESCE(?, digested_on)",
			"tags = ?")
		var digestDay any
		if entry.Digested {
			digestDay = dayStr
		}
		var profileID, profileName, profileHash, feedbackHash any
		if entry.ProfileID != "" {
			profileID = entry.ProfileID
		}
		if entry.ProfileName != "" {
			profileName = entry.ProfileName
		}
		if entry.ProfileHash != "" {
			profileHash = entry.ProfileHash
		}
		var feedbackPos, feedbackNeg any
		if entry.FeedbackHash != "" {
			feedbackPos = entry.FeedbackPositive
			feedbackNeg = entry.FeedbackNegative
			feedbackHash = entry.FeedbackHash
		}
		var tags any
		if joined := strings.Join(item.Tags, ","); joined != "" {
			tags = joined
		}
		args = append(args, entry.Score, entry.Reason, nullableText(entry.Model),
			profileID, profileName, profileHash, feedbackPos, feedbackNeg,
			feedbackHash, digestDay, tags)
	}
	sets = append(sets, "updated_at = ?")
	args = append(args, now, row.id)

	query := "UPDATE items SET " + strings.Join(sets, ", ") + " WHERE id = ?"
	result, err := s.txExec(ctx, tx, query, args...)
	if err != nil {
		return false, fmt.Errorf("update item %s: %w", row.id, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("update item %s rows affected: %w", row.id, err)
	}
	if affected != 1 {
		return false, fmt.Errorf("update item %s affected %d rows", row.id, affected)
	}
	return true, nil
}

func nullableText(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func stringsToAny(values []string) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}
