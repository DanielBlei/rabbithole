// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package web

import (
	"context"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DanielBlei/rabbithole/internal/store"
)

// racedFeedPage reads a page past the end of 11 unread items, and runs write
// just before the second row read, the one that follows the tally.
func racedFeedPage(
	t *testing.T,
	write func(ctx context.Context, w *Web, ids []string),
) (rows []store.ItemRow, tally store.Tally, page int, lists int32) {
	t.Helper()
	w, db := configTestWeb(t)
	addWebItems(t, w, 11)
	ctx := context.Background()
	ids, err := w.db.MatchingIDs(ctx, store.ListFilter{})
	if err != nil || len(ids) != 11 {
		t.Fatalf("seed: %v, %d ids", err, len(ids))
	}
	var reads atomic.Int32
	db.ObserveStatements(func(q string) {
		if !strings.Contains(q, "LIMIT") {
			return
		}
		if reads.Add(1) == 2 {
			write(ctx, w, ids)
		}
	})
	fq := parseFeedQuery(url.Values{"view": {"1"}, "unread": {"1"}, "page": {"3"}})
	rows, tally, page, err = w.feedPage(ctx, fq)
	if err != nil {
		t.Fatalf("feedPage: %v", err)
	}
	return rows, tally, page, reads.Load()
}

func TestFeedPageRereadsWhenAWriteEmptiesTheClampedPage(t *testing.T) {
	rows, tally, page, lists := racedFeedPage(t, func(ctx context.Context, w *Web, ids []string) {
		if _, err := w.db.SetUserStateMany(ctx, ids[:1], store.ItemSeen); err != nil {
			t.Errorf("SetUserStateMany: %v", err)
		}
	})
	if len(rows) != 10 || tally.Count != 10 || page != 1 {
		t.Errorf("got %d rows, matching %d, page %d; want the 10 rows left on page 1", len(rows), tally.Count, page)
	}
	if lists != 3 {
		t.Errorf("row reads = %d, want 3 (asked page, clamped page, one retry)", lists)
	}
}

func TestFeedPageStaysEmptyWhenTheViewIsGenuinelyEmpty(t *testing.T) {
	rows, tally, _, _ := racedFeedPage(t, func(ctx context.Context, w *Web, ids []string) {
		if _, err := w.db.SetUserStateMany(ctx, ids, store.ItemSeen); err != nil {
			t.Errorf("SetUserStateMany: %v", err)
		}
	})
	if len(rows) != 0 || tally.Count != 0 {
		t.Errorf("got %d rows, matching %d; want the empty state", len(rows), tally.Count)
	}
}

func TestFeedPageDoesNotRetryOnTheNormalPath(t *testing.T) {
	w, db := configTestWeb(t)
	addWebItems(t, w, 11)
	var reads atomic.Int32
	db.ObserveStatements(func(q string) {
		if strings.Contains(q, "LIMIT") {
			reads.Add(1)
		}
	})
	fq := parseFeedQuery(url.Values{"view": {"1"}, "unread": {"1"}, "page": {"2"}})
	rows, tally, page, err := w.feedPage(context.Background(), fq)
	if err != nil || len(rows) != 1 || tally.Count != 11 || page != 2 || reads.Load() != 1 {
		t.Errorf("got %d rows, matching %d, page %d, %d row reads, err %v; want 1 row of 11 on page 2 from one read",
			len(rows), tally.Count, page, reads.Load(), err)
	}
}
