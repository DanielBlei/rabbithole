package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/DanielBlei/rabbithole/internal/feeds"
)

func TestRecordLinkLessFallbackItemsCoexist(t *testing.T) {
	db := openTestStore(t)
	ctx := context.Background()
	items := []feeds.Item{
		{ID: "fallback-1", FeedID: "feed-1", Source: "Feed", Title: "One", Summary: "first"},
		{ID: "fallback-2", FeedID: "feed-1", Source: "Feed", Title: "Two", Summary: "second"},
		{ID: "fallback-3", FeedID: "feed-1", Source: "Feed", Title: "Three", Summary: "third"},
	}
	if err := db.Record(ctx, items, nil, time.Now()); err != nil {
		t.Fatalf("Record: %v", err)
	}
	assertItemCount(t, db, 3)
}

func TestRecordGUIDItemsWithoutLinksCoexist(t *testing.T) {
	db := openTestStore(t)
	ctx := context.Background()
	items := []feeds.Item{
		{ID: "guid-id-1", GUID: "guid-1", FeedID: "feed-1", Source: "Feed", Title: "One"},
		{ID: "guid-id-2", GUID: "guid-2", FeedID: "feed-1", Source: "Feed", Title: "Two"},
	}
	if err := db.Record(ctx, items, nil, time.Now()); err != nil {
		t.Fatalf("Record: %v", err)
	}
	assertItemCount(t, db, 2)
}

func TestRecordStableGUIDChangedLinkPreservesState(t *testing.T) {
	db := openTestStore(t)
	ctx := context.Background()
	item := feeds.Item{ID: "guid-id", GUID: "guid", Source: "Feed", Title: "Article", Link: "https://x.test/old"}
	score := 8
	if err := db.Record(ctx, []feeds.Item{item}, []DigestEntry{{
		Item: item, Score: score, Reason: "important", Model: "model",
		ProfileID: "profile", ProfileName: "Profile", ProfileHash: "hash",
	}}, time.Now()); err != nil {
		t.Fatalf("seed Record: %v", err)
	}
	bookmarked := true
	rating := 10
	if err := db.UpdateUserStateByID(ctx, item.ID, UserPatch{Bookmarked: &bookmarked, UserScore: &rating}); err != nil {
		t.Fatalf("update user state: %v", err)
	}

	changed := item
	changed.Link = "https://x.test/new"
	if err := db.Record(ctx, []feeds.Item{changed}, nil, time.Now()); err != nil {
		t.Fatalf("Record changed link: %v", err)
	}
	row, err := db.GetByID(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if row.Link != changed.Link {
		t.Fatalf("link = %q, want %q", row.Link, changed.Link)
	}
	if row.LLMScore == nil || *row.LLMScore != score || row.LLMScoreModel == nil || *row.LLMScoreModel != "model" {
		t.Fatalf("score provenance changed: %+v", row)
	}
	if !row.Bookmarked || row.UserScore == nil || *row.UserScore != rating {
		t.Fatalf("user state changed: %+v", row)
	}
	assertItemCount(t, db, 1)
}

func TestRecordLinkDerivedRowGainsGUIDThenChangesLink(t *testing.T) {
	db := openTestStore(t)
	ctx := context.Background()
	original := feeds.Item{ID: "link-id", Source: "Feed", Title: "Article", Link: "https://x.test/old"}
	if err := db.Record(ctx, []feeds.Item{original}, nil, time.Now()); err != nil {
		t.Fatalf("seed original: %v", err)
	}

	withGUID := original
	withGUID.ID = "guid-id"
	withGUID.GUID = "guid"
	if err := db.Record(ctx, []feeds.Item{withGUID}, nil, time.Now()); err != nil {
		t.Fatalf("backfill GUID: %v", err)
	}
	if row, err := db.GetByID(ctx, original.ID); err != nil || row.Link != original.Link {
		t.Fatalf("after GUID backfill row=%+v err=%v, want original canonical row", row, err)
	}
	assertItemGUID(t, db, original.ID, "guid")

	changed := withGUID
	changed.Link = "https://x.test/new"
	if err := db.Record(ctx, []feeds.Item{changed}, nil, time.Now()); err != nil {
		t.Fatalf("change link by GUID: %v", err)
	}
	row, err := db.GetByID(ctx, original.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if row.Link != changed.Link {
		t.Fatalf("link = %q, want %q", row.Link, changed.Link)
	}
	assertItemCount(t, db, 1)
}

func TestRecordUnchangedScoredItemIsNoOp(t *testing.T) {
	db := openTestStore(t)
	ctx := context.Background()
	item := feeds.Item{ID: "id", GUID: "guid", Source: "Feed", Title: "Article", Link: "https://x.test/a"}
	if err := db.Record(ctx, []feeds.Item{item}, []DigestEntry{{
		Item: item, Score: 7, Reason: "ok", Model: "model",
		ProfileID: "profile", ProfileName: "Profile", ProfileHash: "hash",
	}}, time.Now()); err != nil {
		t.Fatalf("seed Record: %v", err)
	}
	before, err := db.GetByID(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetByID before: %v", err)
	}
	// Pin updated_at to a known earlier value so a write during the no-op
	// Record is unambiguous, rather than hoping a same-tick read differs.
	if _, err := db.exec(
		ctx,
		"UPDATE items SET updated_at = ? WHERE id = ?",
		sqlTime(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)),
		item.ID,
	); err != nil {
		t.Fatalf("pin updated_at: %v", err)
	}
	var beforeUpdated time.Time
	if err := db.queryRow(ctx, "SELECT updated_at FROM items WHERE id = ?", item.ID).Scan(&beforeUpdated); err != nil {
		t.Fatalf("read before updated_at: %v", err)
	}
	if err := db.Record(ctx, []feeds.Item{item}, nil, time.Now()); err != nil {
		t.Fatalf("unchanged Record: %v", err)
	}
	after, err := db.GetByID(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetByID after: %v", err)
	}
	if *before.LLMScore != *after.LLMScore || *before.LLMScoreReason != *after.LLMScoreReason ||
		*before.LLMScoreModel != *after.LLMScoreModel || *before.LLMProfileID != *after.LLMProfileID {
		t.Fatalf("score provenance changed: before=%+v after=%+v", before, after)
	}
	var afterUpdated time.Time
	if err := db.queryRow(ctx, "SELECT updated_at FROM items WHERE id = ?", item.ID).Scan(&afterUpdated); err != nil {
		t.Fatalf("read after updated_at: %v", err)
	}
	if !beforeUpdated.Equal(afterUpdated) {
		t.Fatalf("updated_at changed for no-op: before=%s after=%s", beforeUpdated, afterUpdated)
	}
	assertItemCount(t, db, 1)
}

func TestLinklessScoredItemsRemainReadableAndEligible(t *testing.T) {
	db := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	item := feeds.Item{ID: "linkless", GUID: "urn:linkless", Source: "Feed", Title: "No link", Published: now}
	if err := db.Record(ctx, []feeds.Item{item}, []DigestEntry{{
		Item: item, Score: 8, Reason: "summary-only", Model: "model",
	}}, now); err != nil {
		t.Fatalf("Record: %v", err)
	}

	scored, err := db.RecentScoredItems(ctx, now.Add(-time.Minute))
	if err != nil || len(scored) != 1 || scored[0].ID != item.ID {
		t.Fatalf("RecentScoredItems = %d rows, err %v; want link-less item", len(scored), err)
	}
	stories, err := db.StoryItems(ctx, 10)
	if err != nil || len(stories) != 1 || stories[0].ID != item.ID {
		t.Fatalf("StoryItems = %d rows, err %v; want link-less item", len(stories), err)
	}
	digests, err := db.DigestItems(ctx, now.Add(-time.Minute), now.Add(time.Minute), 10)
	if err != nil || len(digests) != 1 || digests[0].Item.ID != item.ID {
		t.Fatalf("DigestItems = %d rows, err %v; want link-less item", len(digests), err)
	}
	briefings, err := db.BriefingItems(ctx, now.Add(-time.Minute), now.Add(time.Minute), 10)
	if err != nil || len(briefings) != 1 || briefings[0].ID != item.ID {
		t.Fatalf("BriefingItems = %d rows, err %v; want link-less item", len(briefings), err)
	}
	classification, err := db.EligibleClassificationItems(ctx, now.Add(-time.Minute), 10, 1)
	if err != nil || len(classification) != 1 || classification[0].ID != item.ID {
		t.Fatalf("EligibleClassificationItems = %d rows, err %v; want link-less item", len(classification), err)
	}
}

func TestRecordRejectsAmbiguousIdentityConflict(t *testing.T) {
	db := openTestStore(t)
	ctx := context.Background()
	guidRow := feeds.Item{ID: "guid-row", GUID: "urn:ambiguous", Source: "A", Title: "GUID row"}
	linkRow := feeds.Item{ID: "link-row", Link: "https://x.test/conflict", Source: "B", Title: "Link row"}
	seed := func(item feeds.Item) DigestEntry {
		return DigestEntry{Item: item, Score: 7, Reason: "seed", Model: "seed"}
	}
	if err := db.Record(ctx, []feeds.Item{guidRow, linkRow},
		[]DigestEntry{seed(guidRow), seed(linkRow)}, time.Now()); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
	type rowState struct {
		guid, link, model string
		score, userScore  int
	}
	capture := func(id string) rowState {
		var state rowState
		if err := db.queryRow(ctx, `SELECT COALESCE(guid, ''), COALESCE(link, ''),
			COALESCE(llm_score_model, ''), COALESCE(llm_score, -1), COALESCE(user_score, -1)
			FROM items WHERE id = ?`, id).Scan(
			&state.guid, &state.link, &state.model, &state.score, &state.userScore); err != nil {
			t.Fatalf("read %s: %v", id, err)
		}
		return state
	}
	before := map[string]rowState{guidRow.ID: capture(guidRow.ID), linkRow.ID: capture(linkRow.ID)}

	incoming := feeds.Item{
		ID: "incoming", GUID: guidRow.GUID, Link: linkRow.Link,
		Source: "C", Title: "Ambiguous",
	}
	err := db.Record(ctx, []feeds.Item{incoming}, []DigestEntry{{
		Item: incoming, Score: 8, Reason: "must not write", Model: "must-not-write",
	}}, time.Now())
	if !errors.Is(err, ErrItemIdentityConflict) {
		t.Fatalf("Record error = %v, want ErrItemIdentityConflict", err)
	}
	assertItemCount(t, db, 2)
	for _, id := range []string{guidRow.ID, linkRow.ID} {
		if got := capture(id); got != before[id] {
			t.Fatalf("ambiguous write changed row %s: before=%+v after=%+v", id, before[id], got)
		}
	}
}

func TestConcurrentRecordPreservesUniquenessAndUserState(t *testing.T) {
	db := openTestStore(t)
	ctx := context.Background()
	item := feeds.Item{
		ID: "shared-guid", GUID: "urn:concurrent", Source: "Feed",
		Title: "Concurrent", Link: "https://x.test/initial",
	}
	if err := db.Record(ctx, []feeds.Item{item}, nil, time.Now()); err != nil {
		t.Fatalf("seed item: %v", err)
	}
	rating, note := 0, "user-owned"
	if err := db.UpdateUserStateByID(ctx, item.ID, UserPatch{
		UserScore: &rating, UserNote: &note,
	}); err != nil {
		t.Fatalf("seed user state: %v", err)
	}

	const writers = 12
	var wait sync.WaitGroup
	errs := make([]error, writers)
	for i := 0; i < writers; i++ {
		wait.Add(1)
		go func(i int) {
			defer wait.Done()
			concurrent := item
			concurrent.Link = fmt.Sprintf("https://x.test/concurrent/%d", i)
			errs[i] = db.Record(context.Background(), []feeds.Item{concurrent}, []DigestEntry{{
				Item: concurrent, Score: 8, Reason: "concurrent", Model: "concurrent-model",
			}}, time.Now())
		}(i)
	}
	wait.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent Record %d: %v", i, err)
		}
	}
	assertItemCount(t, db, 1)
	row, err := db.GetByID(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	var guid sql.NullString
	if err := db.queryRow(
		ctx,
		"SELECT guid FROM items WHERE id = ?", item.ID,
	).Scan(&guid); err != nil || !guid.Valid || guid.String != item.GUID {
		t.Fatalf("concurrent guid = %+v, err %v; want %q", guid, err, item.GUID)
	}
	if row.UserScore == nil || *row.UserScore != rating ||
		row.UserNote == nil || *row.UserNote != note || row.LLMScore == nil {
		t.Fatalf("concurrent row = %+v, want one scored row with user state", row)
	}
}

func assertItemCount(t *testing.T, db *Store, want int) {
	t.Helper()
	var got int
	if err := db.db.QueryRow("SELECT COUNT(*) FROM items").Scan(&got); err != nil {
		t.Fatalf("count items: %v", err)
	}
	if got != want {
		t.Fatalf("item count = %d, want %d", got, want)
	}
}

func assertItemGUID(t *testing.T, db *Store, id, want string) {
	t.Helper()
	var guid sql.NullString
	if err := db.queryRow(context.Background(), "SELECT guid FROM items WHERE id = ?", id).Scan(&guid); err != nil {
		t.Fatalf("read guid: %v", err)
	}
	if !guid.Valid || guid.String != want {
		t.Fatalf("guid = %+v, want %q", guid, want)
	}
}

func TestRecordRejectsDifferentGuidOnSharedLink(t *testing.T) {
	db := openTestStore(t)
	ctx := context.Background()
	const link = "https://x.test/recycled"
	seed := feeds.Item{ID: "g1-row", GUID: "urn:g1", Link: link, Source: "A", Title: "First"}
	if err := db.Record(ctx, []feeds.Item{seed},
		[]DigestEntry{{Item: seed, Score: 7, Reason: "seed", Model: "seed"}}, time.Now()); err != nil {
		t.Fatalf("seed row: %v", err)
	}

	// Same URL, different nonblank GUID: an ambiguous identity, not the same item.
	incoming := feeds.Item{ID: "g2-row", GUID: "urn:g2", Link: link, Source: "B", Title: "Second"}
	if _, err := db.ResolveItems(ctx, []feeds.Item{incoming}); !errors.Is(err, ErrItemIdentityConflict) {
		t.Fatalf("ResolveItems error = %v, want ErrItemIdentityConflict", err)
	}
	err := db.Record(ctx, []feeds.Item{incoming},
		[]DigestEntry{{Item: incoming, Score: 9, Reason: "must not write", Model: "must-not-write"}},
		time.Now())
	if !errors.Is(err, ErrItemIdentityConflict) {
		t.Fatalf("Record error = %v, want ErrItemIdentityConflict", err)
	}
	assertItemCount(t, db, 1)
	var guid, model string
	if err := db.queryRow(ctx,
		`SELECT COALESCE(guid, ''), COALESCE(llm_score_model, '') FROM items WHERE id = ?`,
		seed.ID).Scan(&guid, &model); err != nil {
		t.Fatalf("read stored row: %v", err)
	}
	if guid != "urn:g1" || model != "seed" {
		t.Fatalf("stored row guid=%q model=%q; want unchanged urn:g1 / seed", guid, model)
	}
}

func TestRecordReallocatesLinkDerivedIDAfterMove(t *testing.T) {
	db := openTestStore(t)
	ctx := context.Background()
	const (
		oldURL   = "https://x.test/old"
		newURL   = "https://x.test/new"
		sharedID = "link-derived-id"
	)
	// Row that was link-derived from oldURL, then gained a GUID and moved. Its
	// canonical ID stays fixed even though it no longer owns oldURL.
	moved := feeds.Item{ID: sharedID, GUID: "urn:moved", Link: newURL, FeedID: "feed",
		Title: "Moved", Summary: "s", Source: "A"}
	if err := db.Record(ctx, []feeds.Item{moved},
		[]DigestEntry{{Item: moved, Score: 8, Reason: "seed", Model: "seed"}}, time.Now()); err != nil {
		t.Fatalf("seed moved row: %v", err)
	}

	// Write-time resolution (no prior ResolveItems) must still reallocate a
	// link-only newcomer whose parser ID collides with the moved row.
	newcomer := feeds.Item{ID: sharedID, Link: oldURL, FeedID: "feed",
		Title: "Newcomer", Summary: "s", Source: "B"}
	if err := db.Record(ctx, []feeds.Item{newcomer},
		[]DigestEntry{{Item: newcomer, Score: 3, Reason: "new", Model: "m"}}, time.Now()); err != nil {
		t.Fatalf("record newcomer: %v", err)
	}
	assertItemCount(t, db, 2)

	rows, err := db.List(ctx, ListFilter{})
	if err != nil || len(rows) != 2 {
		t.Fatalf("List = %d rows, err %v; want 2", len(rows), err)
	}
	byLink := map[string]ItemRow{}
	for _, r := range rows {
		byLink[r.Link] = r
	}
	mv, okM := byLink[newURL]
	nw, okN := byLink[oldURL]
	if !okM || !okN {
		t.Fatalf("want rows at both URLs, got %+v", rows)
	}
	if mv.ID != sharedID || mv.LLMScore == nil || *mv.LLMScore != 8 {
		t.Fatalf("moved row changed: %+v", mv)
	}
	if nw.ID == sharedID {
		t.Fatalf("newcomer reused moved id %q", sharedID)
	}
	if nw.LLMScore == nil || *nw.LLMScore != 3 {
		t.Fatalf("newcomer row = %+v; want its own score 3", nw)
	}
}
