// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DanielBlei/rabbithole/internal/feeds"
)

const itemsV5FixtureDDL = `
CREATE TABLE items_v5_fixture (
	id TEXT PRIMARY KEY,
	source TEXT NOT NULL,
	title TEXT NOT NULL,
	link TEXT NOT NULL UNIQUE,
	summary TEXT,
	published_at TIMESTAMP,
	created_at TIMESTAMP NOT NULL,
	updated_at TIMESTAMP NOT NULL,
	llm_score INTEGER,
	llm_score_reason TEXT,
	llm_score_model TEXT,
	llm_profile_id TEXT,
	llm_profile_name TEXT,
	llm_profile_hash TEXT,
	llm_feedback_positive INTEGER,
	llm_feedback_negative INTEGER,
	llm_feedback_hash TEXT,
	digested_on DATE,
	status TEXT NOT NULL DEFAULT 'unread',
	user_score INTEGER,
	user_note TEXT,
	bookmarked BOOLEAN NOT NULL DEFAULT 0,
	tags TEXT
)`

const emptyInputHashID = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func TestMigrateItemsV5SQLitePreservesHistoryAndDependents(t *testing.T) {
	if onPostgres() {
		t.Skip("SQLite table rebuild is engine-specific")
	}
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "items-v5.db")
	fresh, err := Open(path)
	if err != nil {
		t.Fatalf("open seed store: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	linked := feeds.Item{
		ID: "linked", GUID: "urn:linked", Source: "Feed", Title: "Linked",
		Link: "https://x.test/linked", Summary: "linked summary", Published: now,
	}
	emptyHashID := emptyInputHashID
	emptyHash := feeds.Item{
		ID: emptyHashID, Source: "Feed", Title: "Historical empty identity", Published: now,
	}
	items := []feeds.Item{linked, emptyHash}
	score := func(item feeds.Item) DigestEntry {
		return DigestEntry{
			Item: item, Score: 8, Reason: "keep score", Model: "keep-model",
			ProfileID: "profile", ProfileName: "Reader", ProfileHash: "profile-hash",
			FeedbackPositive: 2, FeedbackNegative: 1, FeedbackHash: "feedback-hash",
		}
	}
	if err := fresh.Record(ctx, items, []DigestEntry{
		score(linked), score(emptyHash),
	}, now); err != nil {
		t.Fatalf("seed items: %v", err)
	}
	rating, bookmark, note := 10, true, "keep note"
	for _, item := range items {
		if err := fresh.UpdateUserStateByID(ctx, item.ID, UserPatch{
			UserScore: &rating, Bookmarked: &bookmark, UserNote: &note,
		}); err != nil {
			t.Fatalf("seed user state %s: %v", item.ID, err)
		}
	}
	if _, err := fresh.ReplaceItemTags(ctx, linked.ID, 1, "", []string{"systems"}, nil); err != nil {
		t.Fatalf("seed classification: %v", err)
	}
	brief := briefFixture(linked.ID)
	if err := fresh.SaveItemBrief(ctx, brief); err != nil {
		t.Fatalf("seed item brief: %v", err)
	}
	storedBrief, err := fresh.ItemBrief(ctx, linked.ID)
	if err != nil {
		t.Fatalf("read seeded item brief: %v", err)
	}
	brief = storedBrief
	cluster := StoryCluster{
		ID: "story", RepresentativeItemID: linked.ID, Method: "test", Confidence: 1,
		Items: []StoryClusterItem{{ItemID: linked.ID, Position: 0}, {ItemID: emptyHash.ID, Position: 1}},
	}
	if err := fresh.ReplaceStoryClusters(ctx, []StoryCluster{cluster}); err != nil {
		t.Fatalf("seed story cluster: %v", err)
	}
	briefingStart := now.Truncate(24 * time.Hour)
	briefing := Briefing{
		ID: "briefing", PeriodKind: "daily", PeriodStart: briefingStart,
		PeriodEnd: briefingStart.Add(24 * time.Hour), Status: BriefingReady,
		BodyMD: "# Keep", ReferencedItemIDs: []string{linked.ID, emptyHash.ID},
	}
	if _, err := fresh.SaveBriefing(ctx, briefing); err != nil {
		t.Fatalf("seed briefing: %v", err)
	}
	makeSQLiteItemsV5Fixture(t, fresh)
	if err := fresh.Close(); err != nil {
		t.Fatalf("close seed store: %v", err)
	}

	migrated, err := Open(path)
	if err != nil {
		t.Fatalf("open migrated store: %v", err)
	}
	defer func() { _ = migrated.Close() }()
	assertMigratedItemsHistory(t, migrated, items, brief, cluster, briefing)
	assertSQLiteItemsSchemaParity(t, path)
}

func TestMigrateItemsV5SQLiteRollsBackAndRetries(t *testing.T) {
	if onPostgres() {
		t.Skip("SQLite table rebuild is engine-specific")
	}
	path := seedMinimalItemsV5(t)
	insertOrphanClassification(t, path)

	if _, err := Open(path); err == nil {
		t.Fatal("Open with an orphan dependent succeeded, want migration validation failure")
	}
	raw, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		t.Fatalf("open raw failed migration: %v", err)
	}
	var version, tempTables, linkNotNull int
	if err := raw.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatalf("read failed version: %v", err)
	}
	if err := raw.QueryRow(
		"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'items_v6'",
	).Scan(&tempTables); err != nil {
		t.Fatalf("count temporary table: %v", err)
	}
	if err := raw.QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('items') WHERE name = 'link' AND \"notnull\" = 1",
	).Scan(&linkNotNull); err != nil {
		t.Fatalf("inspect failed link nullability: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw failed migration: %v", err)
	}
	if version != 5 || tempTables != 0 || linkNotNull != 1 {
		t.Fatalf(
			"failed migration changed schema: version=%d temp=%d link_not_null=%d",
			version,
			tempTables,
			linkNotNull,
		)
	}

	removeOrphanClassification(t, path)
	migrated, err := Open(path)
	if err != nil {
		t.Fatalf("retry migration: %v", err)
	}
	defer func() { _ = migrated.Close() }()
	assertSQLiteItemsSchemaParity(t, path)
}

func TestMigrateItemsV5SQLiteConcurrentStartup(t *testing.T) {
	if onPostgres() {
		t.Skip("SQLite table rebuild is engine-specific")
	}
	path := seedMinimalItemsV5(t)
	stores := make([]*Store, 2)
	errs := make([]error, 2)
	var wait sync.WaitGroup
	for i := range stores {
		wait.Add(1)
		go func(i int) {
			defer wait.Done()
			stores[i], errs[i] = Open(path)
		}(i)
	}
	wait.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent Open %d: %v", i, err)
		}
		defer func() { _ = stores[i].Close() }()
	}
	var version, items int
	if err := stores[0].db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatalf("read concurrent version: %v", err)
	}
	if err := stores[0].db.QueryRow("SELECT COUNT(*) FROM items").Scan(&items); err != nil {
		t.Fatalf("count concurrent items: %v", err)
	}
	if version != schemaVersionIdentity || items != 1 {
		t.Fatalf("concurrent migration state = version %d, items %d; want %d, 1", version, items, schemaVersionIdentity)
	}
}

func TestMigrateItemsV5SQLiteDoesNotBlockWALReader(t *testing.T) {
	if onPostgres() {
		t.Skip("SQLite table rebuild is engine-specific")
	}
	path := seedMinimalItemsV5(t)
	reader, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		t.Fatalf("open WAL reader: %v", err)
	}
	defer func() { _ = reader.Close() }()
	if _, err := reader.Exec("PRAGMA journal_mode = WAL"); err != nil {
		t.Fatalf("enable WAL: %v", err)
	}
	rows, err := reader.Query("SELECT id FROM items")
	if err != nil {
		t.Fatalf("begin WAL read: %v", err)
	}
	if !rows.Next() {
		t.Fatalf("WAL read had no row: %v", rows.Err())
	}

	migrated := make(chan *Store, 1)
	migrationErr := make(chan error, 1)
	go func() {
		store, err := Open(path)
		migrated <- store
		migrationErr <- err
	}()
	store, err := <-migrated, <-migrationErr
	if err != nil {
		t.Fatalf("migrate with WAL reader: %v", err)
	}
	defer func() { _ = store.Close() }()
	if err := rows.Close(); err != nil {
		t.Fatalf("close WAL read: %v", err)
	}
	var version int
	if err := reader.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatalf("read version after WAL snapshot: %v", err)
	}
	if version != schemaVersionIdentity {
		t.Fatalf("version after WAL reader = %d, want %d", version, schemaVersionIdentity)
	}
}

func TestMigrateItemsV5PostgresPreservesHistoryAndSchemaParity(t *testing.T) {
	if !onPostgres() {
		t.Skip("Postgres migration parity is exercised when TEST_DATABASE_URL is set")
	}
	ctx := context.Background()
	target := newMigrationTarget(t)
	now := time.Now().UTC().Truncate(time.Second)
	linked := feeds.Item{
		ID: "pg-linked", GUID: "urn:pg-linked", Source: "Feed", Title: "Linked",
		Link: "https://x.test/pg-linked", Published: now,
	}
	emptyLink := feeds.Item{
		ID: "pg-empty", GUID: "urn:pg-empty", Source: "Feed", Title: "Empty link",
		Link: "https://x.test/pg-empty", Published: now,
	}
	entry := func(item feeds.Item) DigestEntry {
		return DigestEntry{Item: item, Score: 9, Reason: "keep", Model: "model"}
	}
	if err := target.store.Record(ctx, []feeds.Item{linked, emptyLink},
		[]DigestEntry{entry(linked), entry(emptyLink)}, now); err != nil {
		t.Fatalf("seed Postgres items: %v", err)
	}
	rating := 10
	for _, item := range []feeds.Item{linked, emptyLink} {
		if err := target.store.UpdateUserStateByID(ctx, item.ID, UserPatch{UserScore: &rating}); err != nil {
			t.Fatalf("seed Postgres user state: %v", err)
		}
	}
	for _, stmt := range []string{
		`DROP INDEX idx_items_feed_id`,
		`ALTER TABLE items DROP CONSTRAINT items_link_not_empty`,
		`ALTER TABLE items DROP CONSTRAINT items_guid_not_empty`,
		`ALTER TABLE items DROP CONSTRAINT items_guid_key`,
		`ALTER TABLE items DROP COLUMN guid`,
		`ALTER TABLE items DROP COLUMN feed_id`,
		`ALTER TABLE items DROP COLUMN identity_kind`,
		`UPDATE items SET link = '' WHERE id = 'pg-empty'`,
		`ALTER TABLE items ALTER COLUMN link SET NOT NULL`,
		`UPDATE schema_version SET version = 5 WHERE id = 1`,
	} {
		if _, err := target.store.db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("build Postgres v5 fixture (%s): %v", stmt, err)
		}
	}

	migrated, err := target.open(t)
	if err != nil {
		t.Fatalf("open migrated Postgres store: %v", err)
	}
	row, err := migrated.GetByID(ctx, "pg-empty")
	if err != nil {
		t.Fatalf("GetByID migrated empty link: %v", err)
	}
	if row.Link != "" || row.UserScore == nil || *row.UserScore != rating || row.LLMScore == nil {
		t.Fatalf("migrated empty-link row = %+v, want NULL link with state and score", row)
	}
	var identityKind string
	if err := migrated.db.QueryRowContext(ctx,
		"SELECT identity_kind FROM items WHERE id = 'pg-empty'").Scan(&identityKind); err != nil {
		t.Fatalf("read migrated identity kind: %v", err)
	}
	if identityKind != "legacy_linkless" {
		t.Fatalf("migrated identity kind = %q, want legacy_linkless", identityKind)
	}

	// The suite's run schema holds the migrated table. Build the fresh side in
	// its own schema: openTestStore would truncate the shared tables and both
	// reads would describe the same table, hiding migration drift.
	freshDSN, dropFresh, err := setupTestSchema(testPGDSN)
	if err != nil {
		t.Fatalf("create fresh parity schema: %v", err)
	}
	defer dropFresh()
	fresh, err := openPostgres(ctx, freshDSN, "test", pgOptions{})
	if err != nil {
		t.Fatalf("open fresh Postgres store: %v", err)
	}
	defer func() { _ = fresh.Close() }()
	got, err := readPostgresItemsSchema(t, migrated.db)
	if err != nil {
		t.Fatalf("read migrated Postgres schema: %v", err)
	}
	want, err := readPostgresItemsSchema(t, fresh.db)
	if err != nil {
		t.Fatalf("read fresh Postgres schema: %v", err)
	}
	if !reflect.DeepEqual(got.columns, want.columns) {
		t.Fatalf("Postgres item columns differ:\n got=%v\nwant=%v", got.columns, want.columns)
	}
	if !reflect.DeepEqual(got.constraints, want.constraints) {
		t.Fatalf("Postgres item constraints differ:\n got=%v\nwant=%v", got.constraints, want.constraints)
	}
	if !reflect.DeepEqual(got.indexes, want.indexes) {
		t.Fatalf("Postgres item indexes differ:\n got=%v\nwant=%v", got.indexes, want.indexes)
	}
}

func seedMinimalItemsV5(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "items-v5.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("open seed store: %v", err)
	}
	item := feeds.Item{ID: "item", GUID: "urn:item", Source: "Feed", Title: "Item", Link: "https://x.test/item"}
	if err := s.Record(context.Background(), []feeds.Item{item}, nil, time.Now()); err != nil {
		t.Fatalf("seed item: %v", err)
	}
	makeSQLiteItemsV5Fixture(t, s)
	if err := s.Close(); err != nil {
		t.Fatalf("close seed store: %v", err)
	}
	return path
}

func insertOrphanClassification(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		t.Fatalf("open orphan writer: %v", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec("PRAGMA foreign_keys = OFF"); err != nil {
		t.Fatalf("disable orphan foreign keys: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO item_classification
		(item_id, classifier_version, status, attempts, next_attempt_at, last_error, updated_at)
		VALUES ('orphan', 1, 'pending', 0, NULL, '', CURRENT_TIMESTAMP)`); err != nil {
		t.Fatalf("insert orphan: %v", err)
	}
	if _, err := db.Exec("PRAGMA foreign_keys = ON"); err != nil {
		t.Fatalf("restore orphan foreign keys: %v", err)
	}
}

func removeOrphanClassification(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		t.Fatalf("open orphan remover: %v", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec("DELETE FROM item_classification WHERE item_id = 'orphan'"); err != nil {
		t.Fatalf("remove orphan: %v", err)
	}
}

type postgresItemsSchema struct {
	columns     [][]string
	constraints map[string]string
	indexes     map[string]string
}

func readPostgresItemsSchema(t *testing.T, db *sql.DB) (postgresItemsSchema, error) {
	t.Helper()
	out := postgresItemsSchema{
		constraints: map[string]string{},
		indexes:     map[string]string{},
	}
	columnRows, err := db.QueryContext(t.Context(), `
		SELECT column_name, data_type, is_nullable, COALESCE(column_default, '')
		FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'items'
		ORDER BY ordinal_position`)
	if err != nil {
		return out, err
	}
	for columnRows.Next() {
		var values [4]string
		if err := columnRows.Scan(&values[0], &values[1], &values[2], &values[3]); err != nil {
			_ = columnRows.Close()
			return out, err
		}
		out.columns = append(out.columns, values[:])
	}
	if err := columnRows.Err(); err != nil {
		_ = columnRows.Close()
		return out, err
	}
	_ = columnRows.Close()

	constraintRows, err := db.QueryContext(t.Context(), `
		SELECT conname, pg_get_constraintdef(oid)
		FROM pg_constraint
		WHERE conrelid = 'items'::regclass
		ORDER BY conname`)
	if err != nil {
		return out, err
	}
	for constraintRows.Next() {
		var name, definition string
		if err := constraintRows.Scan(&name, &definition); err != nil {
			_ = constraintRows.Close()
			return out, err
		}
		out.constraints[name] = definition
	}
	if err := constraintRows.Err(); err != nil {
		_ = constraintRows.Close()
		return out, err
	}
	_ = constraintRows.Close()

	indexRows, err := db.QueryContext(t.Context(), `
		SELECT indexname, replace(indexdef, current_schema() || '.', '')
		FROM pg_indexes
		WHERE schemaname = current_schema() AND tablename = 'items'
		ORDER BY indexname`)
	if err != nil {
		return out, err
	}
	for indexRows.Next() {
		var name, definition string
		if err := indexRows.Scan(&name, &definition); err != nil {
			_ = indexRows.Close()
			return out, err
		}
		out.indexes[name] = definition
	}
	if err := indexRows.Err(); err != nil {
		_ = indexRows.Close()
		return out, err
	}
	_ = indexRows.Close()
	return out, nil
}

func makeSQLiteItemsV5Fixture(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		t.Fatalf("reserve fixture connection: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		t.Fatalf("disable fixture foreign keys: %v", err)
	}
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("begin fixture rebuild: %v", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA foreign_keys = ON")
	}()
	copyColumns := strings.Join(itemsV5Columns, ", ")
	linkCopy := strings.Replace(copyColumns, "link", "COALESCE(link, '')", 1)
	stmts := []string{
		`DROP TABLE IF EXISTS items_v5_fixture`,
		itemsV5FixtureDDL,
		fmt.Sprintf(`INSERT INTO items_v5_fixture (%s) SELECT %s FROM items`, copyColumns, linkCopy),
		`DROP TABLE items`,
		`ALTER TABLE items_v5_fixture RENAME TO items`,
		`CREATE INDEX idx_items_digested ON items(digested_on)`,
		`CREATE INDEX idx_items_created ON items(created_at)`,
		`CREATE INDEX idx_items_source_created ON items(source, created_at)`,
		`CREATE INDEX idx_items_date ON items(COALESCE(published_at, created_at))`,
		`CREATE INDEX idx_items_bookmarked ON items(bookmarked)`,
		`PRAGMA user_version = 5`,
	}
	for _, stmt := range stmts {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("build v5 items fixture: %v", err)
		}
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		t.Fatalf("commit v5 items fixture: %v", err)
	}
	committed = true
	if _, err := conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA foreign_keys = ON"); err != nil {
		t.Fatalf("restore fixture foreign keys: %v", err)
	}
	if err := validateSQLiteConnection(ctx, conn); err != nil {
		t.Fatalf("validate v5 fixture: %v", err)
	}
}

func assertMigratedItemsHistory(
	t *testing.T,
	s *Store,
	items []feeds.Item,
	brief ItemBrief,
	cluster StoryCluster,
	briefing Briefing,
) {
	t.Helper()
	ctx := context.Background()
	for _, want := range items {
		row, err := s.GetByID(ctx, want.ID)
		if err != nil {
			t.Fatalf("GetByID %s: %v", want.ID, err)
		}
		if row.Link != want.Link {
			t.Fatalf("link for %s = %q, want %q", want.ID, row.Link, want.Link)
		}
		if row.LLMScore == nil || *row.LLMScore != 8 || row.LLMScoreReason == nil ||
			*row.LLMScoreReason != "keep score" || row.LLMScoreModel == nil ||
			*row.LLMScoreModel != "keep-model" || row.LLMFeedbackHash == nil ||
			*row.LLMFeedbackHash != "feedback-hash" {
			t.Fatalf("score provenance changed for %s: %+v", want.ID, row)
		}
		if row.UserScore == nil || *row.UserScore != 10 || !row.Bookmarked ||
			row.UserNote == nil || *row.UserNote != "keep note" {
			t.Fatalf("user state changed for %s: %+v", want.ID, row)
		}
	}
	var identityKind string
	if err := s.db.QueryRowContext(ctx,
		"SELECT identity_kind FROM items WHERE id = ?", emptyInputHashID).Scan(&identityKind); err != nil {
		t.Fatalf("read sentinel identity kind: %v", err)
	}
	if identityKind != "legacy_empty" {
		t.Fatalf("sentinel identity kind = %q, want legacy_empty", identityKind)
	}
	if _, ok, err := s.ClassificationState(ctx, items[0].ID); err != nil || !ok {
		t.Fatalf("classification state = %v, %v; want present", ok, err)
	}
	gotBrief, err := s.ItemBrief(ctx, items[0].ID)
	if err != nil {
		t.Fatalf("ItemBrief: %v", err)
	}
	assertItemBriefEqual(t, gotBrief, brief)
	gotClusters, err := s.StoryClusters(ctx)
	if err != nil || len(gotClusters) != 1 {
		t.Fatalf("story clusters = %+v, err %v; want 1 cluster", gotClusters, err)
	}
	gotCluster := gotClusters[0]
	if gotCluster.ID != cluster.ID || gotCluster.RepresentativeItemID != cluster.RepresentativeItemID ||
		!reflect.DeepEqual(gotCluster.Items, cluster.Items) {
		t.Fatalf("story cluster = %+v, want %+v", gotCluster, cluster)
	}
	gotBriefing, err := s.BriefingForPeriod(ctx, briefing.PeriodKind, briefing.PeriodStart)
	if err != nil {
		t.Fatalf("BriefingForPeriod: %v", err)
	}
	if !reflect.DeepEqual(gotBriefing.ReferencedItemIDs, briefing.ReferencedItemIDs) {
		t.Fatalf("briefing references = %v, want %v", gotBriefing.ReferencedItemIDs, briefing.ReferencedItemIDs)
	}
}

type sqliteItemsSchema struct {
	columns       [][]any
	indexes       map[string][]any
	indexRows     map[string][]string
	triggers      map[string]string
	normalizedSQL string
}

func assertSQLiteItemsSchemaParity(t *testing.T, migratedPath string) {
	t.Helper()
	freshPath := filepath.Join(t.TempDir(), "fresh.db")
	fresh, err := Open(freshPath)
	if err != nil {
		t.Fatalf("open fresh store: %v", err)
	}
	defer func() { _ = fresh.Close() }()
	got, err := readSQLiteItemsSchema(t, fresh.db)
	if err != nil {
		t.Fatalf("read fresh schema: %v", err)
	}
	migrated, err := sql.Open("sqlite", dsn(migratedPath))
	if err != nil {
		t.Fatalf("open migrated schema: %v", err)
	}
	defer func() { _ = migrated.Close() }()
	want, err := readSQLiteItemsSchema(t, migrated)
	if err != nil {
		t.Fatalf("read migrated schema: %v", err)
	}
	if !reflect.DeepEqual(got.columns, want.columns) {
		t.Fatalf("item columns differ:\n got=%v\nwant=%v", got.columns, want.columns)
	}
	if !reflect.DeepEqual(got.indexes, want.indexes) || !reflect.DeepEqual(got.indexRows, want.indexRows) {
		t.Fatalf(
			"item indexes differ:\n got=%v/%v\nwant=%v/%v",
			got.indexes,
			got.indexRows,
			want.indexes,
			want.indexRows,
		)
	}
	if !reflect.DeepEqual(got.triggers, want.triggers) {
		t.Fatalf("item triggers differ:\n got=%v\nwant=%v", got.triggers, want.triggers)
	}
	if got.normalizedSQL != want.normalizedSQL {
		t.Fatalf("item table SQL differs:\n got=%s\nwant=%s", got.normalizedSQL, want.normalizedSQL)
	}
}

func readSQLiteItemsSchema(t *testing.T, db *sql.DB) (sqliteItemsSchema, error) {
	t.Helper()
	ctx := t.Context()
	out := sqliteItemsSchema{
		indexes:   map[string][]any{},
		indexRows: map[string][]string{},
		triggers:  map[string]string{},
	}
	columnRows, err := db.QueryContext(ctx, "PRAGMA table_info(items)")
	if err != nil {
		return out, err
	}
	for columnRows.Next() {
		var cid, notNull, pk int
		var name, columnType string
		var defaultValue any
		if err := columnRows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			_ = columnRows.Close()
			return out, err
		}
		out.columns = append(out.columns, []any{name, columnType, notNull, defaultValue, pk})
	}
	if err := columnRows.Err(); err != nil {
		_ = columnRows.Close()
		return out, err
	}
	_ = columnRows.Close()

	indexRows, err := db.QueryContext(ctx, "PRAGMA index_list(items)")
	if err != nil {
		return out, err
	}
	var indexNames []string
	for indexRows.Next() {
		var sequence, unique, partial int
		var name, origin string
		if err := indexRows.Scan(&sequence, &name, &unique, &origin, &partial); err != nil {
			_ = indexRows.Close()
			return out, err
		}
		out.indexes[name] = []any{unique, origin, partial}
		indexNames = append(indexNames, name)
	}
	if err := indexRows.Err(); err != nil {
		_ = indexRows.Close()
		return out, err
	}
	_ = indexRows.Close()
	for _, name := range indexNames {
		rows, err := db.QueryContext(ctx, "PRAGMA index_info("+name+")")
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var sequence, rank int
			var column sql.NullString
			if err := rows.Scan(&sequence, &rank, &column); err != nil {
				_ = rows.Close()
				return out, err
			}
			columnValue := "<expression>"
			if column.Valid {
				columnValue = column.String
			}
			out.indexRows[name] = append(out.indexRows[name], fmt.Sprintf("%d:%d:%s", sequence, rank, columnValue))
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return out, err
		}
		_ = rows.Close()
	}

	triggerRows, err := db.QueryContext(ctx,
		"SELECT name, sql FROM sqlite_master WHERE type = 'trigger' AND tbl_name = 'items'")
	if err != nil {
		return out, err
	}
	for triggerRows.Next() {
		var name, ddl string
		if err := triggerRows.Scan(&name, &ddl); err != nil {
			_ = triggerRows.Close()
			return out, err
		}
		out.triggers[name] = ddl
	}
	if err := triggerRows.Err(); err != nil {
		_ = triggerRows.Close()
		return out, err
	}
	_ = triggerRows.Close()

	var tableSQL string
	if err := db.QueryRowContext(ctx,
		"SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'items'").Scan(&tableSQL); err != nil {
		return out, err
	}
	out.normalizedSQL = normalizeSQLiteDDL(tableSQL)
	return out, nil
}

func normalizeSQLiteDDL(ddl string) string {
	ddl = strings.ReplaceAll(ddl, "items_v6", "items")
	ddl = strings.ReplaceAll(ddl, `"`, "")
	ddl = strings.ReplaceAll(ddl, "`", "")
	return strings.Join(strings.Fields(ddl), " ")
}
