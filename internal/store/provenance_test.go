// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"testing"
	"time"

	"github.com/DanielBlei/rabbithole/internal/feeds"
)

func TestFeedbackProvenanceRoundTrip(t *testing.T) {
	db := openTestStore(t)
	ctx := t.Context()
	item := feeds.Item{ID: "p", Source: "S", Title: "P", Link: "https://x/p"}
	if err := db.Record(ctx, []feeds.Item{item}, []DigestEntry{{
		Item: item, Score: 8, Reason: "match", Model: "m",
		ProfileID: "prof", ProfileName: "Profile", ProfileHash: "profile-hash",
		FeedbackPositive: 3, FeedbackNegative: 2, FeedbackHash: "feedback-hash",
	}}, time.Now()); err != nil {
		t.Fatalf("Record: %v", err)
	}
	row, err := db.Get(ctx, item.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if row.LLMFeedbackPositive == nil || *row.LLMFeedbackPositive != 3 ||
		row.LLMFeedbackNegative == nil || *row.LLMFeedbackNegative != 2 ||
		row.LLMFeedbackHash == nil || *row.LLMFeedbackHash != "feedback-hash" {
		t.Fatalf("provenance = +%v -%v @%v, want 3/2/feedback-hash",
			row.LLMFeedbackPositive, row.LLMFeedbackNegative, row.LLMFeedbackHash)
	}
}

func TestReplaceItemScoresSetsAndClearsFeedbackProvenance(t *testing.T) {
	db := openTestStore(t)
	ctx := t.Context()
	item := feeds.Item{ID: "p", Source: "S", Title: "P", Link: "https://x/p"}
	if err := db.Record(ctx, []feeds.Item{item}, []DigestEntry{{
		Item: item, Score: 8, Reason: "match", Model: "m",
		ProfileID: "prof", ProfileName: "Profile", ProfileHash: "profile-hash",
		FeedbackPositive: 3, FeedbackNegative: 0, FeedbackHash: "old-hash",
	}}, time.Now()); err != nil {
		t.Fatalf("Record: %v", err)
	}

	// A rescore without feedback must replace the whole score, stale
	// provenance included.
	if _, err := db.ReplaceItemScores(ctx, []ScoreReplacement{{
		ItemID: "p", Score: 6, Reason: "rescored", Model: "m2",
		ProfileID: "prof", ProfileName: "Profile", ProfileHash: "profile-hash",
	}}); err != nil {
		t.Fatalf("ReplaceItemScores(no feedback): %v", err)
	}
	row, err := db.Get(ctx, item.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if row.LLMFeedbackHash != nil || row.LLMFeedbackPositive != nil || row.LLMFeedbackNegative != nil {
		t.Fatalf("cleared rescore kept provenance = +%v -%v @%v",
			row.LLMFeedbackPositive, row.LLMFeedbackNegative, row.LLMFeedbackHash)
	}

	if _, err := db.ReplaceItemScores(ctx, []ScoreReplacement{{
		ItemID: "p", Score: 9, Reason: "feedback rescore", Model: "m3",
		ProfileID: "prof", ProfileName: "Profile", ProfileHash: "profile-hash",
		FeedbackPositive: 1, FeedbackNegative: 4, FeedbackHash: "new-hash",
	}}); err != nil {
		t.Fatalf("ReplaceItemScores(feedback): %v", err)
	}
	row, err = db.Get(ctx, item.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if row.LLMFeedbackPositive == nil || *row.LLMFeedbackPositive != 1 ||
		row.LLMFeedbackNegative == nil || *row.LLMFeedbackNegative != 4 ||
		row.LLMFeedbackHash == nil || *row.LLMFeedbackHash != "new-hash" {
		t.Fatalf("new provenance = +%v -%v @%v, want 1/4/new-hash",
			row.LLMFeedbackPositive, row.LLMFeedbackNegative, row.LLMFeedbackHash)
	}
}

func TestCountExplicitFeedback(t *testing.T) {
	db := openTestStore(t)
	ctx := t.Context()
	items := []feeds.Item{
		{ID: "up", Source: "S", Title: "Up", Link: "https://x/up"},
		{ID: "down", Source: "S", Title: "Down", Link: "https://x/down"},
		{ID: "mid", Source: "S", Title: "Mid", Link: "https://x/mid"},
		{ID: "unrated", Source: "S", Title: "Unrated", Link: "https://x/unrated"},
	}
	if err := db.Record(ctx, items, nil, time.Now()); err != nil {
		t.Fatalf("Record: %v", err)
	}
	for id, score := range map[string]int{"up": 10, "down": 0, "mid": 5} {
		value := score
		if err := db.UpdateUserState(ctx, id, UserPatch{UserScore: &value}); err != nil {
			t.Fatalf("rate %s: %v", id, err)
		}
	}
	got, err := db.CountExplicitFeedback(ctx)
	if err != nil {
		t.Fatalf("CountExplicitFeedback: %v", err)
	}
	if got != 2 {
		t.Errorf("count = %d, want 2 explicit ratings (intermediate ignored)", got)
	}
}

func TestOpenMigratesV4FeedbackProvenance(t *testing.T) {
	db := openTestStore(t)
	ctx := t.Context()
	item := feeds.Item{ID: "old", Source: "S", Title: "Old", Link: "https://x/old"}
	if err := db.Record(ctx, []feeds.Item{item}, []DigestEntry{{
		Item: item, Score: 7, Reason: "old", Model: "m",
		ProfileID: "prof", ProfileName: "Profile", ProfileHash: "profile-hash",
	}}, time.Now()); err != nil {
		t.Fatalf("Record: %v", err)
	}
	// A fresh database is already version 6. Make the fixture look like the
	// version-4 schema so initSchema exercises 4 -> 5 -> 6 in order.
	if onPostgres() {
		if _, err := db.exec(ctx, "DROP INDEX IF EXISTS idx_items_feed_id"); err != nil {
			t.Fatalf("drop feed index: %v", err)
		}
		if _, err := db.exec(ctx, "ALTER TABLE items DROP CONSTRAINT items_link_not_empty"); err != nil {
			t.Fatalf("drop link check: %v", err)
		}
		for _, column := range []string{"guid", "feed_id", "identity_kind"} {
			if _, err := db.exec(ctx, "ALTER TABLE items DROP COLUMN "+column); err != nil {
				t.Fatalf("drop %s: %v", column, err)
			}
		}
	} else {
		rebuildSQLiteItemsV4Fixture(t, db)
	}
	if onPostgres() {
		for _, column := range []string{
			"llm_feedback_positive", "llm_feedback_negative", "llm_feedback_hash",
		} {
			if _, err := db.exec(ctx, "ALTER TABLE items DROP COLUMN "+column); err != nil {
				t.Fatalf("drop %s: %v", column, err)
			}
		}
		if _, err := db.exec(ctx, "UPDATE schema_version SET version = 4 WHERE id = 1"); err != nil {
			t.Fatalf("set version 4: %v", err)
		}
	} else {
		if _, err := db.exec(ctx, "PRAGMA user_version = 4"); err != nil {
			t.Fatalf("set version 4: %v", err)
		}
	}
	if err := initSchema(ctx, db.db, db.d, "test"); err != nil {
		t.Fatalf("initSchema from v4: %v", err)
	}
	row, err := db.Get(ctx, item.ID)
	if err != nil {
		t.Fatalf("Get after migration: %v", err)
	}
	if row.LLMScore == nil || *row.LLMScore != 7 || row.LLMFeedbackHash != nil {
		t.Fatalf("historical row after migration = %+v", row)
	}
	migratedItem := feeds.Item{ID: "migrated", Source: "S", Title: "Migrated", Link: "https://x/migrated"}
	if err := db.Record(ctx, []feeds.Item{migratedItem}, []DigestEntry{{
		Item: migratedItem, Score: 8, Reason: "new", Model: "m",
		ProfileID: "prof", ProfileName: "Profile", ProfileHash: "profile-hash",
		FeedbackPositive: 2, FeedbackNegative: 1, FeedbackHash: "migrated-hash",
	}}, time.Now()); err != nil {
		t.Fatalf("Record after migration: %v", err)
	}
	row, err = db.Get(ctx, migratedItem.ID)
	if err != nil {
		t.Fatalf("Get after migration write: %v", err)
	}
	if row.LLMFeedbackHash == nil || *row.LLMFeedbackHash != "migrated-hash" {
		t.Fatalf("migrated columns unavailable: %+v", row)
	}
}

func rebuildSQLiteItemsV4Fixture(t *testing.T, db *Store) {
	t.Helper()
	ctx := context.Background()
	conn, err := db.db.Conn(ctx)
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
	stmts := []string{
		`DROP TABLE IF EXISTS items_v4_fixture`,
		`CREATE TABLE items_v4_fixture (
			id TEXT PRIMARY KEY, source TEXT NOT NULL, title TEXT NOT NULL,
			link TEXT NOT NULL UNIQUE, summary TEXT, published_at TIMESTAMP,
			created_at TIMESTAMP NOT NULL, updated_at TIMESTAMP NOT NULL,
			llm_score INTEGER, llm_score_reason TEXT, llm_score_model TEXT,
			llm_profile_id TEXT, llm_profile_name TEXT, llm_profile_hash TEXT,
			digested_on DATE, status TEXT NOT NULL DEFAULT 'unread',
			user_score INTEGER, user_note TEXT, bookmarked BOOLEAN NOT NULL DEFAULT 0,
			tags TEXT)`,
		`INSERT INTO items_v4_fixture
			(id, source, title, link, summary, published_at, created_at, updated_at,
			 llm_score, llm_score_reason, llm_score_model, llm_profile_id,
			 llm_profile_name, llm_profile_hash, digested_on, status, user_score,
			 user_note, bookmarked, tags)
			SELECT id, source, title, link, summary, published_at, created_at, updated_at,
			 llm_score, llm_score_reason, llm_score_model, llm_profile_id,
			 llm_profile_name, llm_profile_hash, digested_on, status, user_score,
			 user_note, bookmarked, tags FROM items`,
		`DROP TABLE items`,
		`ALTER TABLE items_v4_fixture RENAME TO items`,
		`PRAGMA user_version = 4`,
	}
	for _, stmt := range stmts {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("build version-4 fixture: %v", err)
		}
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		t.Fatalf("commit fixture rebuild: %v", err)
	}
	committed = true
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		t.Fatalf("restore fixture foreign keys: %v", err)
	}
	if err := validateSQLiteConnection(ctx, conn); err != nil {
		t.Fatalf("validate fixture: %v", err)
	}
}
