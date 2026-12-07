// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package ingest

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DanielBlei/rabbithole/internal/config"
	"github.com/DanielBlei/rabbithole/internal/feeds"
	"github.com/DanielBlei/rabbithole/internal/store"
)

func linklessRSS(titles ...string) string {
	items := ""
	for i, title := range titles {
		items += fmt.Sprintf(
			"<item><title>%s</title><description>summary %d</description></item>",
			title, i+1,
		)
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel><title>Feed</title>%s</channel></rss>`, items)
}

func guidOnlyRSS(guids ...string) string {
	items := ""
	for i, guid := range guids {
		items += fmt.Sprintf(
			"<item><title>Title %d</title><guid isPermaLink=\"false\">%s</guid><description>summary %d</description></item>",
			i+1,
			guid,
			i+1,
		)
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel><title>Feed</title>%s</channel></rss>`, items)
}

func linkOnlyRSS(title, link string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel><title>Feed</title>
<item><title>%s</title><link>%s</link><description>summary</description></item>
</channel></rss>`, title, link)
}

func TestRunRecordsDistinctLinklessItems(t *testing.T) {
	cfg := testConfig(t, config.Feed{
		Name: "Linkless", URL: serveRSS(t, linklessRSS("One", "Two", "Three")),
	})
	db := openStore(t, cfg)
	scorer := &staticScorer{}
	out, _, err := runWithScorer(t, t.Context(), cfg, db, fixedResolver(scorer, nil),
		Options{Record: true, Client: loopbackClient})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Scored != 3 || len(out.Unseen) != 3 || out.Skipped != 0 {
		t.Fatalf("outcome = scored %d unseen %d skipped %d; want 3 3 0",
			out.Scored, len(out.Unseen), out.Skipped)
	}
	rows, err := db.List(t.Context(), store.ListFilter{})
	if err != nil || len(rows) != 3 {
		t.Fatalf("List = %d rows, err %v; want 3", len(rows), err)
	}
	for _, row := range rows {
		if row.Link != "" {
			t.Fatalf("link-less item %s unexpectedly has link %q", row.ID, row.Link)
		}
	}
}

func TestRunRecordsGUIDItemsWithoutLinks(t *testing.T) {
	cfg := testConfig(t, config.Feed{
		Name: "GUID only", URL: serveRSS(t, guidOnlyRSS("urn:one", "urn:two", "urn:three")),
	})
	db := openStore(t, cfg)
	scorer := &staticScorer{}
	out, _, err := runWithScorer(t, t.Context(), cfg, db, fixedResolver(scorer, nil),
		Options{Record: true, Client: loopbackClient})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Scored != 3 || out.Skipped != 0 {
		t.Fatalf("outcome = scored %d skipped %d; want 3 0", out.Scored, out.Skipped)
	}
	rows, err := db.List(t.Context(), store.ListFilter{})
	if err != nil || len(rows) != 3 {
		t.Fatalf("List = %d rows, err %v; want 3", len(rows), err)
	}
}

func TestRunRepeatedUnchangedIngestIsNoOp(t *testing.T) {
	cfg := testConfig(t, config.Feed{
		Name: "Stable", URL: serveRSS(t, feedRSSWithGUID("Stable", "urn:stable", "https://x.test/stable")),
	})
	db := openStore(t, cfg)
	first := &staticScorer{}
	if _, _, err := runWithScorer(t, t.Context(), cfg, db, fixedResolver(first, nil),
		Options{Record: true, Client: loopbackClient}); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	firstRows, err := db.List(t.Context(), store.ListFilter{})
	if err != nil || len(firstRows) != 1 {
		t.Fatalf("first List = %d rows, err %v; want 1", len(firstRows), err)
	}

	second := &staticScorer{}
	var resolverCalls atomic.Int32
	out, _, err := runWithScorer(t, t.Context(), cfg, db, fixedResolver(second, &resolverCalls),
		Options{Record: true, Client: loopbackClient})
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if resolverCalls.Load() != 0 || second.Calls() != 0 || out.Scored != 0 || out.Skipped != 1 {
		t.Fatalf(
			"second run resolver=%d scorer=%d outcome=%+v; want no scoring",
			resolverCalls.Load(),
			second.Calls(),
			out,
		)
	}
	secondRows, err := db.List(t.Context(), store.ListFilter{})
	if err != nil || len(secondRows) != 1 || secondRows[0].ID != firstRows[0].ID {
		t.Fatalf("second List = %+v (err %v); want unchanged row %s", secondRows, err, firstRows[0].ID)
	}
}

func TestRunStableGUIDChangedLinkUpdatesMetadataOnly(t *testing.T) {
	var body atomic.Value
	body.Store(feedRSSWithGUID("Stable", "urn:stable", "https://x.test/old"))
	srvURL := serveDynamicRSS(t, &body)
	cfg := testConfig(t, config.Feed{Name: "Stable", URL: srvURL})
	db := openStore(t, cfg)

	first := &staticScorer{}
	if _, _, err := runWithScorer(t, t.Context(), cfg, db, fixedResolver(first, nil),
		Options{Record: true, Client: loopbackClient}); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	rows, err := db.List(t.Context(), store.ListFilter{})
	if err != nil || len(rows) != 1 {
		t.Fatalf("first List = %d rows, err %v; want 1", len(rows), err)
	}
	canonicalID := rows[0].ID
	rating, bookmark, note := 10, true, "keep this"
	if err := db.UpdateUserStateByID(t.Context(), canonicalID, store.UserPatch{
		UserScore: &rating, Bookmarked: &bookmark, UserNote: &note,
	}); err != nil {
		t.Fatalf("seed user state: %v", err)
	}

	body.Store(feedRSSWithGUID("Stable", "urn:stable", "https://x.test/new"))
	second := &staticScorer{}
	var resolverCalls atomic.Int32
	out, _, err := runWithScorer(t, t.Context(), cfg, db, fixedResolver(second, &resolverCalls),
		Options{Record: true, Client: loopbackClient})
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if resolverCalls.Load() != 0 || second.Calls() != 0 || out.Scored != 0 {
		t.Fatalf(
			"changed link caused scoring: resolver=%d scorer=%d outcome=%+v",
			resolverCalls.Load(),
			second.Calls(),
			out,
		)
	}
	row, err := db.GetByID(t.Context(), canonicalID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if row.Link != "https://x.test/new" {
		t.Fatalf("link = %q, want changed link; outcome=%+v", row.Link, out)
	}
	if row.UserScore == nil || *row.UserScore != rating || !row.Bookmarked ||
		row.UserNote == nil || *row.UserNote != note {
		t.Fatalf("user state changed: %+v", row)
	}
	if row.LLMScore == nil || row.LLMScoreReason == nil || row.LLMScoreModel == nil {
		t.Fatalf("score provenance lost: %+v", row)
	}
}

func TestRunLinkDerivedRowGainsGUIDThenChangesLink(t *testing.T) {
	var body atomic.Value
	body.Store(linkOnlyRSS("Original", "https://x.test/original"))
	srvURL := serveDynamicRSS(t, &body)
	cfg := testConfig(t, config.Feed{Name: "Identity", URL: srvURL})
	db := openStore(t, cfg)
	first := &staticScorer{}
	if _, _, err := runWithScorer(t, t.Context(), cfg, db, fixedResolver(first, nil),
		Options{Record: true, Client: loopbackClient}); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	rows, err := db.List(t.Context(), store.ListFilter{})
	if err != nil || len(rows) != 1 {
		t.Fatalf("first List = %d rows, err %v; want 1", len(rows), err)
	}
	canonicalID := rows[0].ID
	rating := 0
	if err := db.UpdateUserStateByID(t.Context(), canonicalID, store.UserPatch{UserScore: &rating}); err != nil {
		t.Fatalf("rate: %v", err)
	}

	for _, next := range []string{
		feedRSSWithGUID("Original", "urn:stable", "https://x.test/original"),
		feedRSSWithGUID("Original", "urn:stable", "https://x.test/moved"),
	} {
		body.Store(next)
		scorer := &staticScorer{}
		var resolverCalls atomic.Int32
		out, _, err := runWithScorer(t, t.Context(), cfg, db, fixedResolver(scorer, &resolverCalls),
			Options{Record: true, Client: loopbackClient})
		if err != nil {
			t.Fatalf("Run after identity evolution: %v", err)
		}
		if resolverCalls.Load() != 0 || scorer.Calls() != 0 || out.Scored != 0 {
			t.Fatalf(
				"identity evolution caused scoring: resolver=%d scorer=%d outcome=%+v",
				resolverCalls.Load(),
				scorer.Calls(),
				out,
			)
		}
	}
	row, err := db.GetByID(t.Context(), canonicalID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if row.Link != "https://x.test/moved" || row.UserScore == nil || *row.UserScore != rating {
		t.Fatalf("row = %+v, want canonical metadata update with user state", row)
	}
	assertIngestItemCount(t, db, 1)
}

func TestRunScoresCanonicalIdentityOnce(t *testing.T) {
	cfg := testConfig(t, config.Feed{
		Name: "Shared again",
		URL: serveRSS(t, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel><title>Feed</title>
<item><title>Shared</title><link>https://x.test/shared</link><description>summary</description></item>
<item><title>Shared with GUID</title><link>https://x.test/shared</link><guid isPermaLink="false">urn:shared</guid><description>summary</description></item>
</channel></rss>`),
	})
	db := openStore(t, cfg)
	// The config helper uses a new database, so seed the scored canonical row there.
	seed := feeds.Item{ID: "canonical", Link: "https://x.test/shared", Source: "Shared", Title: "Shared"}
	if err := db.Record(t.Context(), []feeds.Item{seed}, []store.DigestEntry{{
		Item: seed, Score: 7, Reason: "seed", Model: "seed",
	}}, time.Now()); err != nil {
		t.Fatalf("seed Record: %v", err)
	}
	scorer := &staticScorer{}
	out, _, err := runWithScorer(t, t.Context(), cfg, db, fixedResolver(scorer, nil),
		Options{Record: true, Client: loopbackClient})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if scorer.Calls() != 0 || out.Scored != 0 || out.Skipped != 2 {
		t.Fatalf("outcome = %+v scorer calls %d; want both candidates resolved without scoring", out, scorer.Calls())
	}
	assertIngestItemCount(t, db, 1)
}

func TestRunRejectsAmbiguousIdentityBeforeScoring(t *testing.T) {
	const guid = "urn:ambiguous"
	const link = "https://x.test/ambiguous"
	cfg := testConfig(t, config.Feed{
		Name: "Ambiguous", URL: serveRSS(t, feedRSSWithGUID("Ambiguous", guid, link)),
	})
	db := openStore(t, cfg)
	guidRow := feeds.Item{ID: "guid-owner", GUID: guid, Source: "A", Title: "GUID owner"}
	linkRow := feeds.Item{ID: "link-owner", Link: link, Source: "B", Title: "Link owner"}
	seed := func(item feeds.Item) store.DigestEntry {
		return store.DigestEntry{Item: item, Score: 7, Reason: "seed", Model: "seed"}
	}
	if err := db.Record(t.Context(), []feeds.Item{guidRow, linkRow},
		[]store.DigestEntry{seed(guidRow), seed(linkRow)}, time.Now()); err != nil {
		t.Fatalf("seed Record: %v", err)
	}

	scorer := &staticScorer{}
	_, _, err := runWithScorer(t, t.Context(), cfg, db, fixedResolver(scorer, nil),
		Options{Record: true, Client: loopbackClient})
	if !errors.Is(err, store.ErrItemIdentityConflict) {
		t.Fatalf("Run error = %v, want ErrItemIdentityConflict", err)
	}
	if scorer.Calls() != 0 {
		t.Fatalf("ambiguous candidates reached scorer %d times", scorer.Calls())
	}
	assertIngestItemCount(t, db, 2)
}

func BenchmarkRunRepeatedUnchangedIngest(b *testing.B) {
	body := feedRSSWithGUID("Benchmark", "urn:benchmark", "https://x.test/benchmark")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	dbPath := filepath.Join(b.TempDir(), "benchmark.db")
	db, err := store.Open(dbPath)
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	cfg := config.Config{
		Inference: config.InferenceConfig{
			BatchSize: 10, MaxParallel: 2, Provider: "heuristic", Model: "benchmark",
		},
	}
	since := config.Duration(365 * 24 * time.Hour)
	if _, err := db.SeedFeeds(b.Context(), config.FeedsDoc{
		Defaults: config.FeedDefaults{Since: &since},
		Feeds:    []config.Feed{{Name: "Benchmark", URL: srv.URL}},
	}); err != nil {
		b.Fatalf("SeedFeeds: %v", err)
	}
	opts := Options{Record: true, Client: loopbackClient}
	if _, err := run(b.Context(), cfg, testProfile("benchmark"), db, time.Now(), opts,
		fixedResolver(&staticScorer{}, nil)); err != nil {
		b.Fatalf("seed run: %v", err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := run(b.Context(), cfg, testProfile("benchmark"), db, time.Now(), opts,
			fixedResolver(&staticScorer{}, nil)); err != nil {
			b.Fatalf("run: %v", err)
		}
	}
}

func serveDynamicRSS(t *testing.T, body *atomic.Value) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(body.Load().(string)))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func assertIngestItemCount(t *testing.T, db *store.Store, want int) {
	t.Helper()
	rows, err := db.List(t.Context(), store.ListFilter{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(rows) != want {
		t.Fatalf("item count = %d, want %d", len(rows), want)
	}
}

func TestRunBackfillsGUIDFromDedupedItemThenFollowsLinkChange(t *testing.T) {
	const twoItems = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel><title>Feed</title>
<item><title>Shared</title><link>https://x.test/shared</link><description>summary</description></item>
<item><title>Shared with GUID</title><link>https://x.test/shared</link>
<guid isPermaLink="false">urn:shared</guid><description>summary</description></item>
</channel></rss>`
	var body atomic.Value
	body.Store(twoItems)
	cfg := testConfig(t, config.Feed{Name: "Identity", URL: serveDynamicRSS(t, &body)})
	db := openStore(t, cfg)
	if _, _, err := runWithScorer(t, t.Context(), cfg, db, fixedResolver(&staticScorer{}, nil),
		Options{Record: true, Client: loopbackClient}); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	assertIngestItemCount(t, db, 1)

	// The GUID arrived only on the deduped entry. Once it is backfilled, a
	// later link change must follow it to the same canonical row.
	body.Store(feedRSSWithGUID("Shared", "urn:shared", "https://x.test/moved"))
	out, _, err := runWithScorer(t, t.Context(), cfg, db, fixedResolver(&staticScorer{}, nil),
		Options{Record: true, Client: loopbackClient})
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if out.Scored != 0 {
		t.Fatalf("second Run scored %d items, want 0 (identity already known)", out.Scored)
	}
	assertIngestItemCount(t, db, 1)
	rows, err := db.List(t.Context(), store.ListFilter{})
	if err != nil || len(rows) != 1 || rows[0].Link != "https://x.test/moved" {
		t.Fatalf("rows = %+v, err %v; want one row moved to the new link", rows, err)
	}
}

func TestRunPersistsScoreForExistingUnscoredItem(t *testing.T) {
	const link = "https://x.test/later"
	cfg := testConfig(t, config.Feed{Name: "Feed", URL: serveRSS(t, linkOnlyRSS("Later", link))})
	db := openStore(t, cfg)
	seed := feeds.Item{ID: "seed-unscored", Link: link, Source: "Feed", Title: "Later"}
	if err := db.Record(t.Context(), []feeds.Item{seed}, nil, time.Now()); err != nil {
		t.Fatalf("seed unscored item: %v", err)
	}
	out, _, err := runWithScorer(t, t.Context(), cfg, db, fixedResolver(&staticScorer{}, nil),
		Options{Record: true, Client: loopbackClient})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.Scored != 1 {
		t.Fatalf("Scored = %d, want 1", out.Scored)
	}
	row, err := db.GetByID(t.Context(), seed.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if row.LLMScore == nil || *row.LLMScore != 6 {
		t.Fatalf("existing unscored item kept score %v, want 6 persisted", row.LLMScore)
	}
}

func TestRunBackfillsGUIDFromDuplicateOnlyFeed(t *testing.T) {
	// Alpha carries only the link; Beta carries the same link plus the only GUID,
	// so Beta is duplicate-only but still owns identity metadata the canonical
	// row lacks. It must reach record() so the GUID backfill lands.
	const (
		link = "https://x.test/dup"
		guid = "urn:dup"
	)
	alpha := config.Feed{Name: "Alpha", URL: serveRSS(t, linkOnlyRSS("Shared", link))}
	var betaBody atomic.Value
	betaBody.Store(feedRSSWithGUID("Shared", guid, link))
	beta := config.Feed{Name: "Beta", URL: serveDynamicRSS(t, &betaBody)}
	cfg := testConfig(t, alpha, beta)
	db := openStore(t, cfg)

	if _, _, err := runWithScorer(t, t.Context(), cfg, db, fixedResolver(&staticScorer{}, nil),
		Options{Record: true, Client: loopbackClient}); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	assertIngestItemCount(t, db, 1)

	// If the GUID was persisted, moving it to a new link follows the same
	// canonical row. Stale metadata would instead insert a second row.
	betaBody.Store(feedRSSWithGUID("Shared", guid, "https://x.test/moved"))
	if _, _, err := runWithScorer(t, t.Context(), cfg, db, fixedResolver(&staticScorer{}, nil),
		Options{Record: true, Client: loopbackClient}); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	assertIngestItemCount(t, db, 1)
	rows, err := db.List(t.Context(), store.ListFilter{})
	if err != nil || len(rows) != 1 || rows[0].Link != "https://x.test/moved" {
		t.Fatalf("rows = %+v, err %v; want one row moved to the new link", rows, err)
	}
}
