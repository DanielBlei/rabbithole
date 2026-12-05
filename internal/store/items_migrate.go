package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// itemsV5Columns is the exact version-5 items shape this rebuild knows how to
// copy. A database with another shape is refused rather than partially migrated.
var itemsV5Columns = []string{
	"id", "source", "title", "link", "summary", "published_at", "created_at",
	"updated_at", "llm_score", "llm_score_reason", "llm_score_model",
	"llm_profile_id", "llm_profile_name", "llm_profile_hash",
	"llm_feedback_positive", "llm_feedback_negative", "llm_feedback_hash",
	"digested_on", "status", "user_score", "user_note", "bookmarked", "tags",
}

const itemsV6TempTable = "items_v6"

const itemsV6TableDDL = `
CREATE TABLE items_v6 (
	id               TEXT PRIMARY KEY,
	source           TEXT NOT NULL,
	title            TEXT NOT NULL,
	link             TEXT UNIQUE,
	summary          TEXT,
	published_at     TIMESTAMP,
	created_at       TIMESTAMP NOT NULL,
	updated_at       TIMESTAMP NOT NULL,
	llm_score        INTEGER,
	llm_score_reason TEXT,
	llm_score_model  TEXT,
	llm_profile_id   TEXT,
	llm_profile_name TEXT,
	llm_profile_hash TEXT,
	llm_feedback_positive INTEGER,
	llm_feedback_negative INTEGER,
	llm_feedback_hash TEXT,
	digested_on      DATE,
	status           TEXT NOT NULL DEFAULT 'unread',
	user_score       INTEGER,
	user_note        TEXT,
	bookmarked       BOOLEAN NOT NULL DEFAULT 0,
	tags             TEXT,
	guid             TEXT UNIQUE,
	feed_id          TEXT,
	identity_kind    TEXT NOT NULL DEFAULT '',
	CHECK (link IS NULL OR link <> ''),
	CHECK (guid IS NULL OR guid <> '')
)`

// migrateItemsV5SQLite rebuilds items because SQLite cannot relax the version-5
// inline NOT NULL UNIQUE link definition in place. The migration takes the
// SQLite write lock before inspecting or changing schema, rechecks the version
// after locking, and keeps DDL, data copy, validation, and version stamping in
// one transaction. Foreign keys are disabled only on the dedicated connection
// performing the parent-table rebuild and are restored on every exit path.
func migrateItemsV5SQLite(ctx context.Context, db *sql.DB) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("reserve items migration connection: %w", err)
	}
	var tx *sql.Tx
	restored := false
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
		if !restored {
			restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_, _ = conn.ExecContext(restoreCtx, "PRAGMA foreign_keys = ON")
		}
		_ = conn.Close()
	}()

	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return fmt.Errorf("disable foreign keys for items migration: %w", err)
	}
	tx, err = conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin items migration: %w", err)
	}

	version, err := readSQLiteVersionTx(ctx, tx)
	if err != nil {
		return err
	}
	if version == schemaVersionIdentity {
		if err := tx.Rollback(); err != nil {
			return fmt.Errorf("rollback already-migrated items check: %w", err)
		}
		tx = nil
		if err := restoreSQLiteForeignKeys(ctx, conn); err != nil {
			return err
		}
		restored = true
		return nil
	}
	if version != schemaVersionFeedback {
		return fmt.Errorf("items migration expects schema version %d, got %d",
			schemaVersionFeedback, version)
	}

	if err := validateItemsV5Shape(ctx, tx); err != nil {
		return err
	}
	if err := refuseExistingTempTable(ctx, tx); err != nil {
		return err
	}
	indexes, triggers, err := captureItemsSchemaObjects(ctx, tx)
	if err != nil {
		return err
	}

	stmts := []string{
		itemsV6TableDDL,
		`INSERT INTO items_v6 (` + strings.Join(itemsV5Columns, ", ") + `)
			SELECT ` + strings.Replace(strings.Join(itemsV5Columns, ", "), "link", "NULLIF(link, '')", 1) + ` FROM items`,
		`UPDATE items_v6 SET link = NULL WHERE link = ''`,
		`UPDATE items_v6 SET identity_kind = CASE
			WHEN link IS NULL AND id = 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855'
				THEN 'legacy_empty'
			WHEN link IS NULL THEN 'legacy_linkless'
			ELSE 'legacy'
		END`,
		`DROP TABLE items`,
		`ALTER TABLE items_v6 RENAME TO items`,
		`CREATE INDEX IF NOT EXISTS idx_items_feed_id ON items(feed_id)`,
	}
	for _, stmt := range stmts {
		if _, err := execRawTx(ctx, tx, stmt); err != nil {
			return fmt.Errorf("migrate items to version 6: %w", err)
		}
	}
	for _, ddl := range append(indexes, triggers...) {
		if _, err := execRawTx(ctx, tx, ddl); err != nil {
			return fmt.Errorf("restore items schema object: %w", err)
		}
	}

	if err := validateSQLiteTransaction(ctx, tx); err != nil {
		return err
	}
	if _, err := execRawTx(ctx, tx,
		fmt.Sprintf("PRAGMA user_version = %d", schemaVersionIdentity)); err != nil {
		return fmt.Errorf("stamp schema version 6: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit items migration: %w", err)
	}
	tx = nil

	if err := restoreSQLiteForeignKeys(ctx, conn); err != nil {
		return err
	}
	restored = true
	if err := validateSQLiteConnection(ctx, conn); err != nil {
		return fmt.Errorf("verify items migration: %w", err)
	}
	return nil
}

func readSQLiteVersionTx(ctx context.Context, tx *sql.Tx) (int, error) {
	var version int
	if err := queryRowRawTx(ctx, tx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, fmt.Errorf("read schema version after items migration lock: %w", err)
	}
	return version, nil
}

func validateItemsV5Shape(ctx context.Context, tx *sql.Tx) error {
	rows, err := queryRawTx(ctx, tx, "PRAGMA table_info(items)")
	if err != nil {
		return fmt.Errorf("inspect items columns: %w", err)
	}
	defer func() { _ = rows.Close() }()
	got := make(map[string]bool, len(itemsV5Columns))
	for rows.Next() {
		var cid, notNull int
		var name, ctype string
		var defaultValue any
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &defaultValue, &pk); err != nil {
			return fmt.Errorf("scan items column: %w", err)
		}
		got[name] = true
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate items columns: %w", err)
	}
	if len(got) != len(itemsV5Columns) {
		return fmt.Errorf("unsupported items schema: got %d columns, want %d",
			len(got), len(itemsV5Columns))
	}
	for _, name := range itemsV5Columns {
		if !got[name] {
			return fmt.Errorf("unsupported items schema: missing column %q", name)
		}
	}
	return nil
}

func refuseExistingTempTable(ctx context.Context, tx *sql.Tx) error {
	var n int
	if err := queryRowRawTx(ctx, tx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`,
		itemsV6TempTable).Scan(&n); err != nil {
		return fmt.Errorf("inspect temporary items table: %w", err)
	}
	if n != 0 {
		return fmt.Errorf("temporary table %s already exists; refusing to migrate over it",
			itemsV6TempTable)
	}
	return nil
}

func captureItemsSchemaObjects(ctx context.Context, tx *sql.Tx) ([]string, []string, error) {
	indexRows, err := queryRawTx(ctx, tx, `
		SELECT sql FROM sqlite_master
		WHERE type = 'index' AND tbl_name = 'items' AND sql IS NOT NULL`)
	if err != nil {
		return nil, nil, fmt.Errorf("inspect items indexes: %w", err)
	}
	indexes, err := scanSchemaDDL(indexRows)
	if err != nil {
		return nil, nil, fmt.Errorf("scan items indexes: %w", err)
	}

	triggerRows, err := queryRawTx(ctx, tx, `
		SELECT sql FROM sqlite_master
		WHERE type = 'trigger' AND tbl_name = 'items'`)
	if err != nil {
		return nil, nil, fmt.Errorf("inspect items triggers: %w", err)
	}
	triggers, err := scanSchemaDDL(triggerRows)
	if err != nil {
		return nil, nil, fmt.Errorf("scan items triggers: %w", err)
	}
	return indexes, triggers, nil
}

func scanSchemaDDL(rows *sql.Rows) ([]string, error) {
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var ddl string
		if err := rows.Scan(&ddl); err != nil {
			return nil, err
		}
		if strings.TrimSpace(ddl) != "" {
			out = append(out, ddl)
		}
	}
	return out, rows.Err()
}

func validateSQLiteTransaction(ctx context.Context, tx *sql.Tx) error {
	fkRows, err := queryRawTx(ctx, tx, "PRAGMA foreign_key_check")
	if err != nil {
		return fmt.Errorf("check foreign keys before commit: %w", err)
	}
	if fkRows.Next() {
		_ = fkRows.Close()
		return fmt.Errorf("foreign key check failed before commit")
	}
	if err := fkRows.Err(); err != nil {
		_ = fkRows.Close()
		return fmt.Errorf("iterate foreign key check: %w", err)
	}
	if err := fkRows.Close(); err != nil {
		return fmt.Errorf("close foreign key check: %w", err)
	}
	rows, err := queryRawTx(ctx, tx, "PRAGMA integrity_check")
	return checkSQLiteIntegrity(rows, err)
}

func validateSQLiteConnection(ctx context.Context, conn *sql.Conn) error {
	var enabled bool
	if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&enabled); err != nil {
		return fmt.Errorf("read foreign_keys setting: %w", err)
	}
	if !enabled {
		return fmt.Errorf("foreign keys were not restored")
	}
	fkRows, err := conn.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return fmt.Errorf("check foreign keys after commit: %w", err)
	}
	if fkRows.Next() {
		_ = fkRows.Close()
		return fmt.Errorf("foreign key check failed after commit")
	}
	if err := fkRows.Err(); err != nil {
		_ = fkRows.Close()
		return fmt.Errorf("iterate foreign key check after commit: %w", err)
	}
	if err := fkRows.Close(); err != nil {
		return fmt.Errorf("close foreign key check after commit: %w", err)
	}
	rows, err := conn.QueryContext(ctx, "PRAGMA integrity_check")
	return checkSQLiteIntegrity(rows, err)
}

func restoreSQLiteForeignKeys(ctx context.Context, conn *sql.Conn) error {
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := conn.ExecContext(restoreCtx, "PRAGMA foreign_keys = ON"); err != nil {
		return fmt.Errorf("restore foreign keys: %w", err)
	}
	return nil
}

func checkSQLiteIntegrity(rows *sql.Rows, err error) error {
	if err != nil {
		return fmt.Errorf("run integrity check: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var result string
		if err := rows.Scan(&result); err != nil {
			return fmt.Errorf("scan integrity check: %w", err)
		}
		if result != "ok" {
			return fmt.Errorf("integrity check failed: %s", result)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate integrity check: %w", err)
	}
	return nil
}
