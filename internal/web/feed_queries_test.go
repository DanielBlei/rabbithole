// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package web

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DanielBlei/rabbithole/internal/config"
	"github.com/DanielBlei/rabbithole/internal/feeds"
	"github.com/DanielBlei/rabbithole/internal/store"
)

type statementLog struct {
	mu sync.Mutex
	q  []string
}

func (l *statementLog) add(q string) {
	l.mu.Lock()
	l.q = append(l.q, strings.Join(strings.Fields(q), " "))
	l.mu.Unlock()
}

func (l *statementLog) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.q
	l.q = nil
	return out
}

func countedWeb(t *testing.T, items int) (*Web, *statementLog) {
	t.Helper()
	w, db := configTestWeb(t)
	addWebItems(t, w, items)
	ctx := context.Background()
	if err := w.db.ReplaceStoryClusters(ctx, []store.StoryCluster{{
		ID: "story-1", RepresentativeItemID: "bulk-0", Method: "exact", Confidence: 1,
		Items: []store.StoryClusterItem{{ItemID: "bulk-0", Position: 0}, {ItemID: "bulk-1", Position: 1}},
	}}); err != nil {
		t.Fatalf("ReplaceStoryClusters: %v", err)
	}
	run, err := w.db.StartIngestRun(ctx, "test")
	if err != nil {
		t.Fatalf("StartIngestRun: %v", err)
	}
	if err := w.db.FinishIngestRun(ctx, run, store.IngestStatusOK, store.IngestCounts{}, ""); err != nil {
		t.Fatalf("FinishIngestRun: %v", err)
	}
	l := &statementLog{}
	db.ObserveStatements(l.add)
	return w, l
}

// feedWarmStatements caps a warm default render: tally, page, store version,
// briefs, config version, story clusters, last ingest run. It holds for any
// page size, so it only grows on purpose.
const feedWarmStatements = 7

func TestFeedWarmStatementsDoNotGrowWithPageSize(t *testing.T) {
	w, l := countedWeb(t, 120)
	get(t, w, "/feed")
	l.take()

	for _, target := range []string{"/feed", "/feed?size=10", "/feed?size=100", "/feed?page=2&size=10"} {
		get(t, w, target)
		got := l.take()
		if len(got) > feedWarmStatements {
			t.Errorf("GET %s sent %d statements, want at most %d:\n%s",
				target, len(got), feedWarmStatements, strings.Join(got, "\n"))
		}
		for _, q := range got {
			if strings.Contains(q, "GROUP BY source") || strings.Contains(q, "GROUP BY tags") {
				t.Errorf("GET %s re-read the chips on a warm cache: %s", target, q)
			}
		}
	}
}

func TestFeedChipsAndCountFollowWrites(t *testing.T) {
	w, _ := countedWeb(t, 3)
	ctx := context.Background()
	page := get(t, w, "/feed")
	if !strings.Contains(page, `id="statTotal">3<`) || strings.Contains(page, "Fresh") {
		t.Fatalf("starting page: want a total of 3 and no Fresh chip")
	}

	if err := w.db.Record(ctx, []feeds.Item{{
		ID: "fresh", Source: "Fresh", Title: "Fresh", Link: "https://x/fresh", Tags: []string{"newtag"},
	}}, nil, time.Now()); err != nil {
		t.Fatalf("Record: %v", err)
	}
	page = get(t, w, "/feed")
	for _, want := range []string{`id="statTotal">4<`, `value="Fresh"`, `value="newtag"`} {
		if !strings.Contains(page, want) {
			t.Errorf("after ingest: page missing %q", want)
		}
	}

	feedID, err := w.db.AddFeed(ctx, config.Feed{Name: "Fresh", URL: "https://x/fresh.xml"})
	if err != nil {
		t.Fatalf("AddFeed: %v", err)
	}
	get(t, w, "/feed")
	if _, err := w.db.UpdateFeed(ctx, feedID, config.Feed{Name: "Renamed", URL: "https://x/fresh.xml"}); err != nil {
		t.Fatalf("UpdateFeed: %v", err)
	}
	page = get(t, w, "/feed")
	if strings.Contains(page, `value="Fresh"`) || !strings.Contains(page, `value="Renamed"`) {
		t.Errorf("after rename: want the Renamed chip and no Fresh chip")
	}

	post(t, w, "/items/fresh/seen")
	page = get(t, w, "/feed")
	if !strings.Contains(page, `id="statTotal">4<`) {
		t.Errorf("after mark-seen: total should stay 4")
	}

	if _, err := w.db.PruneItems(ctx, store.PruneFilter{All: true, IncludeSaved: true}); err != nil {
		t.Fatalf("PruneItems: %v", err)
	}
	page = get(t, w, "/feed")
	if !strings.Contains(page, `id="statTotal">0<`) || strings.Contains(page, `value="Renamed"`) {
		t.Errorf("after prune: want a total of 0 and no source chips")
	}
}

func TestFeedWarmReadsOverlap(t *testing.T) {
	// A serial render pays the full 5*delay in sleeps, so the wide delay
	// keeps a loaded CI runner's overhead from tipping a passing overlap
	// over the limit.
	const delay = 100 * time.Millisecond
	w, l := countedWeb(t, 30)
	get(t, w, "/feed")
	l.take()
	w.db.ObserveStatements(func(string) { time.Sleep(delay) })

	start := time.Now()
	get(t, w, "/feed")
	elapsed := time.Since(start)
	if n := len(l.take()); n < 5 {
		t.Fatalf("render sent %d statements, want the usual reads", n)
	}
	if limit := 5 * delay; elapsed > limit {
		t.Errorf("render took %v, want under %v: the reads are not overlapping", elapsed, limit)
	}
}

func TestFeedPastTheEndServesTheLastPage(t *testing.T) {
	w, _ := countedWeb(t, 25)
	last := get(t, w, "/feed?size=10&page=3")
	for _, target := range []string{"/feed?size=10&page=99", "/feed?size=10&page=100000"} {
		got := get(t, w, target)
		if text := pageCountText(t, got); text != pageCountText(t, last) {
			t.Errorf("GET %s: count %q, want %q", target, text, pageCountText(t, last))
		}
		if rowCount(got) != rowCount(last) || rowCount(got) == 0 {
			t.Errorf("GET %s: %d rows, want the last page's %d", target, rowCount(got), rowCount(last))
		}
	}
}
