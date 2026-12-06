// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/DanielBlei/rabbithole/internal/config"
	"github.com/DanielBlei/rabbithole/internal/feeds"
	"github.com/DanielBlei/rabbithole/internal/ingest"
	"github.com/DanielBlei/rabbithole/internal/store"
)

// testIngestManager builds the ingest manager New requires; the manager is
// idle in these tests unless a test drives it.
func testIngestManager(t *testing.T, db *store.Store) *ingest.Manager {
	t.Helper()
	think := false
	cfg := &config.Config{}
	cfg.Inference.Think = &think
	cfg.Inference.Provider = "heuristic"
	cfg.Inference.Model = "test-model"
	cfg.Inference.BatchSize = 1
	cfg.Inference.MaxParallel = 1
	m, err := ingest.NewManager(db, config.Static(*cfg), zerolog.InfoLevel)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	return m
}

func newTestWeb(t *testing.T) *Web {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Record(context.Background(),
		[]feeds.Item{{ID: "a", Source: "S1", Title: "A", Link: "https://x/a"}},
		nil, time.Now()); err != nil {
		t.Fatalf("Record: %v", err)
	}
	return New(db, config.Static{}, testIngestManager(t, db))
}

func post(t *testing.T, w *Web, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	w.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s: status = %d, want 200; body=%s", path, rec.Code, rec.Body)
	}
	return rec
}

// postFormCode is postForm without the 200 assertion, for the rejection paths.
func postFormCode(w *Web, path string, form url.Values) int {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	w.Routes().ServeHTTP(rec, req)
	return rec.Code
}

func statusOf(t *testing.T, w *Web, id string) string {
	t.Helper()
	row, err := w.db.Get(context.Background(), id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	return row.Status
}

// Clicking seen/hide persists the status to the store, and clicking the same
// control again toggles it back to unread — both writes hit the DB, not just
// the rendered row.
func TestToggleSeenHidePersists(t *testing.T) {
	w := newTestWeb(t)

	rec := post(t, w, "/items/a/seen")
	if got := statusOf(t, w, "a"); got != store.StatusRead {
		t.Errorf("after seen: status = %q, want %q", got, store.StatusRead)
	}
	if !strings.Contains(rec.Body.String(), "is-seen") {
		t.Errorf("seen response missing is-seen class; body=%s", rec.Body)
	}

	post(t, w, "/items/a/seen") // un-click
	if got := statusOf(t, w, "a"); got != store.StatusUnread {
		t.Errorf("after seen toggle-off: status = %q, want %q", got, store.StatusUnread)
	}

	post(t, w, "/items/a/hide")
	if got := statusOf(t, w, "a"); got != store.StatusSkipped {
		t.Errorf("after hide: status = %q, want %q", got, store.StatusSkipped)
	}

	post(t, w, "/items/a/hide") // un-click
	if got := statusOf(t, w, "a"); got != store.StatusUnread {
		t.Errorf("after hide toggle-off: status = %q, want %q", got, store.StatusUnread)
	}
}

// seen and hide are mutually exclusive off the unread baseline: hiding an item
// that's currently seen flips it straight to skipped, not back through unread.
func TestSeenHideMutuallyExclusive(t *testing.T) {
	w := newTestWeb(t)

	post(t, w, "/items/a/seen")
	if got := statusOf(t, w, "a"); got != store.StatusRead {
		t.Fatalf("after seen: status = %q, want %q", got, store.StatusRead)
	}
	post(t, w, "/items/a/hide")
	if got := statusOf(t, w, "a"); got != store.StatusSkipped {
		t.Errorf("hide after seen: status = %q, want %q", got, store.StatusSkipped)
	}
}

// scoreOf reads back an item's stored rating, nil when it has none.
func scoreOf(t *testing.T, w *Web, id string) *int {
	t.Helper()
	row, err := w.db.Get(context.Background(), id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	return row.UserScore
}

// A thumb writes user_score and lights up in the returned row; the same thumb
// again clears the rating rather than rewriting it, so 0 (thumbs down) stays
// distinguishable from unrated.
func TestRateTogglesUserScore(t *testing.T) {
	w := newTestWeb(t)

	body := postForm(t, w, "/items/a/rate", url.Values{"score": {"10"}})
	if got := scoreOf(t, w, "a"); got == nil || *got != 10 {
		t.Fatalf("after thumbs up: user score = %v, want 10", got)
	}
	if !strings.Contains(body, "rate-up is-active") {
		t.Errorf("rated row missing lit up-thumb; body=%s", body)
	}

	body = postForm(t, w, "/items/a/rate", url.Values{"score": {"10"}})
	if got := scoreOf(t, w, "a"); got != nil {
		t.Fatalf("re-posting the same score: user score = %d, want cleared", *got)
	}
	if strings.Contains(body, "is-active") {
		t.Errorf("cleared row still lights a thumb; body=%s", body)
	}

	// Thumbs down is a real 0, not a clear.
	postForm(t, w, "/items/a/rate", url.Values{"score": {"0"}})
	if got := scoreOf(t, w, "a"); got == nil || *got != 0 {
		t.Fatalf("after thumbs down: user score = %v, want 0", got)
	}
}

// A score outside the store's range, or one that isn't a number, is the
// request's fault — a 400, not the 500 the store's own range error would map to.
func TestRateRejectsBadScore(t *testing.T) {
	w := newTestWeb(t)

	for _, score := range []string{"99", "-1", "up", ""} {
		if code := postFormCode(w, "/items/a/rate", url.Values{"score": {score}}); code != http.StatusBadRequest {
			t.Errorf("rate score=%q: status = %d, want 400", score, code)
		}
	}
	if got := scoreOf(t, w, "a"); got != nil {
		t.Errorf("a rejected rate wrote %d, want nothing stored", *got)
	}
	if code := postFormCode(w, "/items/nope/rate", url.Values{"score": {"10"}}); code != http.StatusNotFound {
		t.Errorf("rating an unknown item: status = %d, want 404", code)
	}
}

// newEmptyWeb is newTestWeb's counterpart for the first-run path: a store with
// no items and no ingest history at all.
func newEmptyWeb(t *testing.T) *Web {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "empty.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return New(db, config.Static{}, testIngestManager(t, db))
}

// A never-ingested store lands on the first-run zero-state: the ingest chip and
// the amber edge tab show, and the pane offers the runner rather than an empty
// page.
func TestFeedZeroStateNeverIngested(t *testing.T) {
	body := get(t, newEmptyWeb(t), "/feed")

	for _, want := range []string{
		"ingest never ran", // topbar chip
		"navtab--warn",     // the side menu's edge tab, amber
		"Nothing has been ingested yet",
		"run ingest",
		`class="filter filter--source"`, // the bar keeps its shape with no sources
	} {
		if !strings.Contains(body, want) {
			t.Errorf("first-run feed missing %q", want)
		}
	}
	// Nothing to page through, so the pager isn't rendered.
	if strings.Contains(body, `id="btnFirst"`) {
		t.Error("empty feed should not render the pager")
	}
}

// An ingest that ran and brought nothing home reads differently from one that
// never ran: same actions, but it points at the feed list rather than claiming
// the feed was never pulled.
func TestFeedZeroStateAfterEmptyRun(t *testing.T) {
	w := newEmptyWeb(t)
	id, err := w.db.StartIngestRun(context.Background(), store.IngestTriggerManual)
	if err != nil {
		t.Fatalf("StartIngestRun: %v", err)
	}
	if err := w.db.FinishIngestRun(
		context.Background(),
		id,
		store.IngestStatusOK,
		store.IngestCounts{},
		"",
	); err != nil {
		t.Fatalf("FinishIngestRun: %v", err)
	}

	body := get(t, w, "/feed")
	if !strings.Contains(body, "The last run came back empty") {
		t.Errorf("post-run empty feed missing the dry wording; body=%s", body)
	}
	// The run cleared the first-run chrome, so neither the chip nor the welcome
	// should still be nagging.
	if strings.Contains(body, "ingest never ran") || strings.Contains(body, `id="welcomeModal"`) {
		t.Error("first-run chrome should clear once a run is recorded")
	}
}

// The welcome dialog greets a store with no run and no items, on both pages,
// until it is dismissed. Items stored by a CLI ingest, which records no run,
// are not a first run.
func TestWelcomeDialog(t *testing.T) {
	withRun := func(t *testing.T) *Web {
		t.Helper()
		w := newEmptyWeb(t)
		id, err := w.db.StartIngestRun(context.Background(), store.IngestTriggerManual)
		if err != nil {
			t.Fatalf("StartIngestRun: %v", err)
		}
		if err := w.db.FinishIngestRun(
			context.Background(),
			id,
			store.IngestStatusOK,
			store.IngestCounts{},
			"",
		); err != nil {
			t.Fatalf("FinishIngestRun: %v", err)
		}
		return w
	}
	dismissed := func(t *testing.T) *Web {
		t.Helper()
		w := newEmptyWeb(t)
		if code := postFormCode(w, "/welcome/"+store.OnboardingDismissed, nil); code != http.StatusNoContent {
			t.Fatalf("POST /welcome/dismissed = %d, want 204", code)
		}
		return w
	}
	tests := []struct {
		name    string
		web     func(t *testing.T) *Web
		path    string
		welcome bool
	}{
		{name: "feed, nothing ingested", web: newEmptyWeb, path: "/feed", welcome: true},
		{name: "maze, nothing ingested", web: newEmptyWeb, path: "/maze", welcome: true},
		{name: "other page, nothing ingested", web: newEmptyWeb, path: "/sources"},
		{name: "dismissed", web: dismissed, path: "/feed"},
		{name: "feed, run recorded", web: withRun, path: "/feed"},
		{name: "maze, run recorded", web: withRun, path: "/maze"},
		{name: "feed, items without a run", web: newTestWeb, path: "/feed"},
		{name: "items once seen keep it away", web: func(t *testing.T) *Web {
			w := newTestWeb(t)
			get(t, w, "/feed")
			if _, err := w.db.PruneItems(
				context.Background(),
				store.PruneFilter{All: true, IncludeSaved: true},
			); err != nil {
				t.Fatalf("PruneItems: %v", err)
			}
			return w
		}, path: "/feed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := get(t, tt.web(t), tt.path)
			if got := strings.Contains(body, `id="welcomeModal"`); got != tt.welcome {
				t.Fatalf("welcome rendered = %v, want %v", got, tt.welcome)
			}
			if !tt.welcome {
				return
			}
			start := strings.Index(body, `id="welcomeModal"`)
			rest := body[start:]
			end := strings.Index(rest, "<script")
			if end < 0 {
				t.Fatal("welcome block end not found")
			}
			block := rest[:end]
			for _, want := range []string{
				"Nothing fetched yet.",
				"See your feed and where sources live, then watch a demo ingestion.",
				`<p class="welcome__q">Take the tour? <span class="welcome__acc" aria-hidden="true">[Y/n]</span>`,
				"Enter takes the tour. Skip it and find it later under Settings, General.",
				"Skip for now",
				`aria-keyshortcuts="y"`,
				`aria-keyshortcuts="n"`,
				`clk-btn clk-btn--go`,
			} {
				if !strings.Contains(block, want) {
					t.Errorf("welcome missing %q", want)
				}
			}
			for _, label := range []string{"Skip for now", "Take the tour</button>"} {
				i := strings.Index(block, label)
				open := strings.LastIndex(block[:i], "<button")
				if !strings.Contains(block[open:i], "data-modal-close") {
					t.Errorf("button %q has no data-modal-close", label)
				}
			}
			if strings.Count(block, "data-tour-start") != 1 {
				t.Error("exactly the tour button starts the tour")
			}
		})
	}
}

// Only the dismissal can be recorded.
func TestWelcomeStepRejectsUnknown(t *testing.T) {
	if code := postFormCode(newEmptyWeb(t), "/welcome/sources", nil); code != http.StatusBadRequest {
		t.Errorf("POST /welcome/sources = %d, want 400", code)
	}
	if code := postFormCode(newEmptyWeb(t), "/welcome/dismissed", nil); code != http.StatusNoContent {
		t.Errorf("POST /welcome/dismissed = %d, want 204", code)
	}
}

// With items in the store, an empty page is the filters' doing — say so, and
// offer the way back rather than an ingest that would change nothing.
func TestFeedZeroStateFiltered(t *testing.T) {
	body := get(t, newTestWeb(t), "/feed?view=1")

	if !strings.Contains(body, "No items match these filters") {
		t.Errorf("filtered-empty feed missing its wording; body=%s", body)
	}
	if !strings.Contains(body, "clear filters") {
		t.Error("filtered-empty feed missing the clear-filters way out")
	}
	if strings.Contains(body, `class="feed-empty__go" type="button" hx-get="/ingest"`) {
		t.Error("filtered-empty feed should not offer an ingest")
	}
}

// The zero-state quotes the view it's empty for, so the shell line has to carry
// the active filters — including the all-cleared case, which is the reason the
// page is empty at all.
func TestPageDataCmd(t *testing.T) {
	tests := []struct {
		name string
		data pageData
		want string
	}{
		// Unread-only is the landing view: the line says nothing it would say on
		// every page.
		{"landing view", pageData{FilterShowUnread: true}, "feed"},
		{
			"window and statuses",
			pageData{FilterShowUnread: true, FilterShowSeen: true, FilterPublished: "7d"},
			"feed --unread --seen --published 7d",
		},
		{
			"bookmark library",
			pageData{FilterShowUnread: true, FilterShowSeen: true, FilterShowHidden: true, FilterShowBookmark: true},
			"feed --unread --seen --hidden --bookmarked",
		},
		{"no status picked", pageData{}, "feed --status none"},
		{
			"search, quoted because it's free text",
			pageData{FilterShowUnread: true, FilterSearch: "edge cases"},
			`feed --search "edge cases"`,
		},
		{
			// Only the picked chips make it into the line, repeated per pick.
			"multi-select chips",
			pageData{
				FilterShowUnread: true,
				Sources:          []pickChip{{Value: "Red Hat", On: true}, {Value: "HF blog"}},
				Tags:             []pickChip{{Value: "AI", On: true}, {Value: "Infra", On: true}},
			},
			`feed --source "Red Hat" --tag "AI" --tag "Infra"`,
		},
		{
			"custom range wins over the window",
			pageData{
				FilterShowUnread: true,
				FilterCustom:     true,
				FilterPublished:  "7d",
				FilterFrom:       "2026-01-02",
				FilterTo:         "2026-01-09",
			},
			"feed --from 2026-01-02 --to 2026-01-09",
		},
		{
			"score band, spelled the way the button wears it",
			pageData{FilterShowUnread: true, ScorePick: wornScore(2, 5, true)},
			"feed --score 2-5",
		},
		{
			// The full scale is the filter off, so it says nothing.
			"unnarrowed score band",
			pageData{FilterShowUnread: true, ScorePick: wornScore(0, 10, false)},
			"feed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.data.cmd(); got != tt.want {
				t.Errorf("cmd() = %q, want %q", got, tt.want)
			}
		})
	}
}

// The search control is a real query, not only a client-side filter: search=
// narrows what the server renders (so an item on another page is
// reachable), and the text comes back in the field it was typed into.
func TestFeedSearch(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	items := []feeds.Item{
		{ID: "a", Source: "S1", Title: "Kubernetes at the edge", Link: "https://x/a"},
		{ID: "b", Source: "S1", Title: "Fine-tuning on one GPU", Link: "https://x/b"},
	}
	if err := db.Record(context.Background(), items, nil, time.Now()); err != nil {
		t.Fatalf("Record: %v", err)
	}
	w := New(db, config.Static{}, testIngestManager(t, db))

	body := get(t, w, "/feed?view=1&unread=1&search=kuber")
	if !strings.Contains(body, "Kubernetes at the edge") {
		t.Errorf("search dropped the matching item; body=%s", body)
	}
	if strings.Contains(body, "Fine-tuning on one GPU") {
		t.Error("search rendered an item it doesn't match")
	}
	if !strings.Contains(body, `value="kuber"`) {
		t.Error("search text didn't come back in the search field")
	}
}

// Rows per page is the pager's own count: the range it names is a link to the
// same feed at the next page size, so it renders wherever the count does and
// only when there is something to page.
func TestFeedPagerRowsControl(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	items := []feeds.Item{{ID: "a", Source: "S1", Title: "One", Link: "https://x/a"}}
	if err := db.Record(context.Background(), items, nil, time.Now()); err != nil {
		t.Fatalf("Record: %v", err)
	}
	w := New(db, config.Static{}, testIngestManager(t, db))

	body := get(t, w, "/feed")
	// Both pagers carry it: they write the same sentence.
	if n := strings.Count(body, "data-rows-btn"); n != 2 {
		t.Errorf("rows control renders %d times, want one per pager; body=%s", n, body)
	}
	if !strings.Contains(body, "rowsize__hint") {
		t.Error("the rows control has no hint to name the setting it changes")
	}

	// Nothing to page through, nothing to size: the pagers are not rendered.
	body = get(t, w, "/feed?view=1&search=nothingmatchesthis")
	if strings.Contains(body, "data-rows-btn") {
		t.Error("an empty feed should carry no pager and no rows control")
	}
}

// The bar reads the view back as a command, and every argument on it is a way
// out of that one filter: the link is this same query minus itself, so the rest
// of the narrowing survives dropping one part of it.
func TestFeedCmdArgs(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	items := []feeds.Item{
		{ID: "a", Source: "Red Hat", Title: "Edge computing", Link: "https://x/a", Tags: []string{"Infra"}},
		{ID: "b", Source: "HF blog", Title: "Small models", Link: "https://x/b", Tags: []string{"AI"}},
	}
	if err := db.Record(context.Background(), items, nil, time.Now()); err != nil {
		t.Fatalf("Record: %v", err)
	}
	w := New(db, config.Static{}, testIngestManager(t, db))

	body := get(t, w, "/feed?view=1&unread=1&source=Red+Hat&source=HF+blog&published=7d")
	for _, want := range []string{"--source", "--published"} {
		if !strings.Contains(body, want) {
			t.Errorf("the line is missing %s; body=%s", want, body)
		}
	}
	// Dropping one source keeps the other, and keeps the window.
	if !strings.Contains(body, "/feed?published=7d&amp;source=HF&#43;blog&amp;unread=1&amp;view=1") {
		t.Errorf("no way out of the Red Hat pick alone; body=%s", body)
	}
	// Dropping the window keeps both sources, and takes the custom dates with it.
	if !strings.Contains(body, "/feed?source=Red&#43;Hat&amp;source=HF&#43;blog&amp;unread=1&amp;view=1") {
		t.Errorf("no way out of the window alone; body=%s", body)
	}

	// The landing view is unread-only, which every page would say: the line is
	// the bare command, and only a real narrowing puts arguments on it.
	body = get(t, w, "/feed")
	if strings.Contains(body, "cmd__arg") {
		t.Errorf("an unfiltered bar should carry no arguments; body=%s", body)
	}
	// It comes back as soon as the statuses are a choice rather than the default.
	body = get(t, w, "/feed?view=1&unread=1&seen=1")
	if !strings.Contains(body, "--unread") || !strings.Contains(body, "--seen") {
		t.Errorf("a mixed status view should spell both statuses; body=%s", body)
	}
}

// Source and tag chips are store queries, not a sieve over the rendered rows:
// they narrow what comes back, their options survive being picked, and the
// clear-all way out appears only once something is narrowing.
func TestFeedSourceAndTagFilters(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	items := []feeds.Item{
		{ID: "a", Source: "Red Hat", Title: "Edge computing", Link: "https://x/a", Tags: []string{"Infra"}},
		{ID: "b", Source: "HF blog", Title: "Small models", Link: "https://x/b", Tags: []string{"AI"}},
	}
	if err := db.Record(context.Background(), items, nil, time.Now()); err != nil {
		t.Fatalf("Record: %v", err)
	}
	w := New(db, config.Static{}, testIngestManager(t, db))

	body := get(t, w, "/feed?view=1&unread=1&source=Red+Hat")
	if !strings.Contains(body, "Edge computing") || strings.Contains(body, "Small models") {
		t.Errorf("source filter didn't narrow the render; body=%s", body)
	}
	// The whole point of sourcing the options from the store: the feed you
	// filtered out is still on offer, so you can switch to it.
	if !strings.Contains(body, `value="HF blog"`) {
		t.Error("source chips lost the option that isn't in the current view")
	}
	if !strings.Contains(body, "filter__clear") {
		t.Error("a narrowed bar should offer the reset")
	}

	body = get(t, w, "/feed?view=1&unread=1&tag=AI")
	if !strings.Contains(body, "Small models") || strings.Contains(body, "Edge computing") {
		t.Errorf("tag filter didn't narrow the render; body=%s", body)
	}

	// Both at once, on rows that satisfy neither together.
	body = get(t, w, "/feed?view=1&unread=1&source=Red+Hat&tag=AI")
	if strings.Contains(body, "Edge computing") || strings.Contains(body, "Small models") {
		t.Error("source and tag should AND, not OR")
	}

	if body = get(t, w, "/feed"); strings.Contains(body, "filter__clear") {
		t.Error("an unfiltered bar should not offer the reset")
	}
}

// The score band is a store query like the rest of the bar: it narrows what
// comes back, both ends are included, and an item the model never scored is out
// of every band, but still in an unfiltered feed.
func TestFeedScoreFilter(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	items := []feeds.Item{
		{ID: "a", Source: "S1", Title: "Scored two", Link: "https://x/a"},
		{ID: "b", Source: "S1", Title: "Scored five", Link: "https://x/b"},
		{ID: "c", Source: "S1", Title: "Scored nine", Link: "https://x/c"},
		{ID: "d", Source: "S1", Title: "Never scored", Link: "https://x/d"},
	}
	digested := []store.DigestEntry{
		{Item: items[0], Score: 2, Reason: "low"},
		{Item: items[1], Score: 5, Reason: "mid"},
		{Item: items[2], Score: 9, Reason: "high"},
	}
	if err := db.Record(context.Background(), items, digested, time.Now()); err != nil {
		t.Fatalf("Record: %v", err)
	}
	w := New(db, config.Static{}, testIngestManager(t, db))

	// Both ends included: the 2 and the 5 are in, the 9 is not.
	body := get(t, w, "/feed?view=1&unread=1&smin=2&smax=5")
	for _, want := range []string{"Scored two", "Scored five"} {
		if !strings.Contains(body, want) {
			t.Errorf("score band dropped %q, which sits on its edge", want)
		}
	}
	for _, unwanted := range []string{"Scored nine", "Never scored"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("score band rendered %q", unwanted)
		}
	}
	if !strings.Contains(body, "filter__clear") {
		t.Error("a narrowed bar should offer the reset")
	}

	// The full scale is the filter off, so the unscored item is back.
	body = get(t, w, "/feed?view=1&unread=1&smin=0&smax=10")
	if !strings.Contains(body, "Never scored") {
		t.Error("the full scale should be the filter off, unscored items included")
	}
	if strings.Contains(body, "filter__clear") {
		t.Error("the full scale is not a narrowing and should not offer the reset")
	}

	// Thumbs that crossed, or a hand-written URL with the ends the wrong way
	// round: a band is the two numbers whichever order they arrive in.
	body = get(t, w, "/feed?view=1&unread=1&smin=9&smax=5")
	if !strings.Contains(body, "Scored five") || !strings.Contains(body, "Scored nine") {
		t.Errorf("a crossed pair should read as the band between them; body=%s", body)
	}
	if strings.Contains(body, "Scored two") {
		t.Error("a crossed pair widened the band instead of reversing it")
	}

	// Out of range is pulled back to the end of the scale rather than rejected.
	body = get(t, w, "/feed?view=1&unread=1&smin=-5&smax=5")
	if !strings.Contains(body, "Scored two") || strings.Contains(body, "Scored nine") {
		t.Errorf("an out-of-range floor should clamp to 0, not error; body=%s", body)
	}
	if strings.Contains(body, "Never scored") {
		t.Error("a clamped band is still a band; the unscored item should be out")
	}
}

// A mutation on an unknown id is a 404, not a 500 or a silent write.
func TestToggleUnknownItem(t *testing.T) {
	w := newTestWeb(t)
	rec := httptest.NewRecorder()
	w.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/items/nope/seen", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

// Assets carry an ETag either way; what --dev changes is whether the browser
// may reuse one without asking, which is the difference between an edited
// stylesheet showing on the next reload and up to staticMaxAge later.
func TestStaticCacheControlFollowsDev(t *testing.T) {
	for _, tc := range []struct {
		name string
		dev  bool
		want string
	}{
		{"default", false, staticMaxAge},
		{"dev", true, staticDev},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newTestWeb(t)
			w.SetDev(tc.dev)
			rec := httptest.NewRecorder()
			w.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/style.css", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /static/style.css = %d, want 200", rec.Code)
			}
			if got := rec.Header().Get("Cache-Control"); got != tc.want {
				t.Errorf("Cache-Control = %q, want %q", got, tc.want)
			}
			if rec.Header().Get("ETag") == "" {
				t.Error("no ETag, so a revalidation costs the whole file")
			}
		})
	}
}

// userSource is a config.Source whose user can change between requests.
type userSource struct {
	mu   sync.Mutex
	user string
}

func (u *userSource) Active(context.Context) (config.Config, int, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return config.Config{User: u.user}, 0, nil
}

// The prompt user is read from each request's config snapshot, so a changed
// config shows without rebuilding Web.
func TestPromptUserResolvedPerRequest(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	src := &userSource{user: "alice"}
	w := New(db, src, testIngestManager(t, db))

	for _, name := range []string{"alice", "bob"} {
		src.mu.Lock()
		src.user = name
		src.mu.Unlock()
		rec := httptest.NewRecorder()
		w.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/maze", nil))
		if !strings.Contains(rec.Body.String(), name+"@rabbithole") {
			t.Errorf("/maze for user %q: prompt not found in body", name)
		}
	}
}

func TestPagesRenderWhenTheStoredConfigIsUnreadable(t *testing.T) {
	w, db := configTestWeb(t)
	if _, err := db.SaveConfig(t.Context(), "bogus_key: 1\n", "h", store.ConfigSourceUI, 0); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/feed", "/maze", "/ingest"} {
		if body := get(t, w, path); !strings.Contains(body, "@rabbithole") {
			t.Errorf("GET %s rendered without the prompt:\n%.300s", path, body)
		}
	}
	// The Sources pages have no prompt line; their headings show they rendered.
	// A source is needed for the Overview to show more than its first-run prompt.
	if _, err := db.AddFeed(t.Context(), config.Feed{Name: "Alpha", URL: "https://alpha.test/feed"}); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"/sources": "ov-brief", "/sources/manage": "Manage sources"} {
		if body := get(t, w, path); !strings.Contains(body, want) {
			t.Errorf("GET %s rendered without %q:\n%.300s", path, want, body)
		}
	}
}

// TestRoutesRegister checks that each route Routes() registers matches a
// request. The table must list every route; a pattern conflict panics when
// Routes() builds the mux.
func TestRoutesRegister(t *testing.T) {
	h := newTestWeb(t).Routes()
	mux, ok := h.(*http.ServeMux)
	if !ok {
		t.Fatalf("Routes() returned %T, want *http.ServeMux", h)
	}
	routes := []struct{ method, path, want string }{
		{"GET", "/", "GET /{$}"},
		{"GET", "/feed", "GET /feed"},
		{"GET", "/maze", "GET /maze"},
		{"GET", "/icons/abc", "GET /icons/{feedID}"},
		{"GET", "/icons/library/abc", "GET /icons/library/{id}"},
		{"GET", "/settings", "GET /settings"},
		{"GET", "/settings/x", "GET /settings/{tab}"},
		{"POST", "/settings/review", "POST /settings/review"},
		{"POST", "/settings/save", "POST /settings/save"},
		{"POST", "/settings/test", "POST /settings/test"},
		{"POST", "/settings/key", "POST /settings/key"},
		{"POST", "/settings/rollback", "POST /settings/rollback"},
		{"GET", "/settings/versions/1/diff", "GET /settings/versions/{n}/diff"},
		{"GET", "/settings/export", "GET /settings/export"},
		{"GET", "/settings/import", "GET /settings/import"},
		{"POST", "/settings/import/preview", "POST /settings/import/preview"},
		{"POST", "/settings/import/apply", "POST /settings/import/apply"},
		{"GET", "/login", "GET /login"},
		{"POST", "/login", "POST /login"},
		{"POST", "/logout", "POST /logout"},
		{"GET", "/setup", "GET /setup"},
		{"POST", "/setup", "POST /setup"},
		{"POST", "/account/remember", "POST /account/remember"},
		{"POST", "/account/everywhere", "POST /account/everywhere"},
		{"GET", "/profiles", "GET /profiles"},
		{"GET", "/profiles/new", "GET /profiles/new"},
		{"GET", "/profiles/1/edit", "GET /profiles/{id}/edit"},
		{"GET", "/profiles/1/confirm-delete", "GET /profiles/{id}/confirm-delete"},
		{"POST", "/profiles", "POST /profiles"},
		{"POST", "/profiles/1", "POST /profiles/{id}"},
		{"POST", "/profiles/1/duplicate", "POST /profiles/{id}/duplicate"},
		{"POST", "/profiles/1/active", "POST /profiles/{id}/active"},
		{"GET", "/profiles/rescore", "GET /profiles/rescore"},
		{"POST", "/profiles/rescore", "POST /profiles/rescore"},
		{"DELETE", "/profiles/1", "DELETE /profiles/{id}"},
		{"GET", "/sources", "GET /sources"},
		{"GET", "/sources/manage", "GET /sources/manage"},
		{"GET", "/sources/new", "GET /sources/new"},
		{"GET", "/sources/live", "GET /sources/live"},
		{"GET", "/sources/check", "GET /sources/check"},
		{"GET", "/sources/defaults", "GET /sources/defaults"},
		{"GET", "/sources/export", "GET /sources/export"},
		{"GET", "/sources/import", "GET /sources/import"},
		{"GET", "/sources/feed/1", "GET /sources/feed/{id}"},
		{"GET", "/sources/libfill", "GET /sources/libfill"},
		{"GET", "/sources/library", "GET /sources/library"},
		{"GET", "/sources/library/blogs", "GET /sources/library/{group}"},
		{"POST", "/sources/library/apply", "POST /sources/library/apply"},
		{"POST", "/sources/library/restore", "POST /sources/library/restore"},
		{"POST", "/sources/library/refresh", "POST /sources/library/refresh"},
		{"POST", "/sources", "POST /sources"},
		{"POST", "/sources/bulk", "POST /sources/bulk"},
		{"POST", "/sources/discover", "POST /sources/discover"},
		{"POST", "/sources/preview", "POST /sources/preview"},
		{"POST", "/sources/undo/abc", "POST /sources/undo/{token}"},
		{"POST", "/sources/import", "POST /sources/import"},
		{"POST", "/sources/import/preview", "POST /sources/import/preview"},
		{"POST", "/sources/import/apply", "POST /sources/import/apply"},
		{"POST", "/sources/defaults", "POST /sources/defaults"},
		{"POST", "/sources/feed/1", "POST /sources/feed/{id}"},
		{"POST", "/sources/feed/1/enabled", "POST /sources/feed/{id}/enabled"},
		{"POST", "/sources/feed/1/restore", "POST /sources/feed/{id}/restore"},
		{"DELETE", "/sources/feed/1", "DELETE /sources/feed/{id}"},
		{"GET", "/ingestion", "GET /ingestion"},
		{"GET", "/ingestion/live", "GET /ingestion/live"},
		{"GET", "/ingestion/runs/1", "GET /ingestion/runs/{id}"},
		{"GET", "/ingestion/runs/1/log", "GET /ingestion/runs/{id}/log"},
		{"GET", "/ingest", "GET /ingest"},
		{"GET", "/ingest/status", "GET /ingest/status"},
		{"GET", "/ingest/chrome", "GET /ingest/chrome"},
		{"GET", "/ingest/runs/1/log", "GET /ingest/runs/{id}/log"},
		{"POST", "/ingest/run", "POST /ingest/run"},
		{"POST", "/ingest/cancel", "POST /ingest/cancel"},
		{"POST", "/welcome/x", "POST /welcome/{step}"},
		{"GET", "/items/1/note", "GET /items/{id}/note"},
		{"POST", "/items/1/note", "POST /items/{id}/note"},
		{"POST", "/items/1/seen", "POST /items/{id}/seen"},
		{"POST", "/items/1/hide", "POST /items/{id}/hide"},
		{"POST", "/items/1/bookmark", "POST /items/{id}/bookmark"},
		{"POST", "/items/1/rate", "POST /items/{id}/rate"},
		{"POST", "/todos", "POST /todos"},
		{"POST", "/todos/1/toggle", "POST /todos/{id}/toggle"},
		{"POST", "/todos/1/tags", "POST /todos/{id}/tags"},
		{"DELETE", "/todos/1", "DELETE /todos/{id}"},
		{"POST", "/ideas", "POST /ideas"},
		{"POST", "/ideas/reorder", "POST /ideas/reorder"},
		{"POST", "/ideas/1", "POST /ideas/{id}"},
		{"DELETE", "/ideas/1", "DELETE /ideas/{id}"},
		{"GET", "/static/x.css", "GET /static/"},
	}
	for _, r := range routes {
		req := httptest.NewRequest(r.method, r.path, nil)
		if _, pattern := mux.Handler(req); pattern != r.want {
			t.Errorf("%s %s matched %q, want %q", r.method, r.path, pattern, r.want)
		}
	}
}
