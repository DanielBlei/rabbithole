// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DanielBlei/rabbithole/internal/feeds"
	"github.com/DanielBlei/rabbithole/internal/store"
)

// addWebItems records n more unread items on top of newTestWeb's one.
func addWebItems(t *testing.T, w *Web, n int) {
	t.Helper()
	items := make([]feeds.Item, n)
	for i := range items {
		items[i] = feeds.Item{
			ID:     fmt.Sprintf("bulk-%d", i),
			Source: "S2",
			Title:  fmt.Sprintf("Bulk %d", i),
			Link:   fmt.Sprintf("https://example.org/bulk/%d", i),
		}
	}
	if err := w.db.Record(context.Background(), items, nil, time.Now()); err != nil {
		t.Fatalf("Record: %v", err)
	}
}

func serveReq(w *Web, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	w.Routes().ServeHTTP(rec, req)
	return rec
}

func getMatching(t *testing.T, w *Web, query string) matchingIDsReply {
	t.Helper()
	rec := serveReq(w, httptest.NewRequest(http.MethodGet, "/items/matching?"+query, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /items/matching?%s: status %d, body %s", query, rec.Code, rec.Body)
	}
	var reply matchingIDsReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatalf("decode matching reply: %v", err)
	}
	return reply
}

func postBulk(w *Web, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/items/bulk", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return serveReq(w, req)
}

func TestItemsMatchingReturnsEveryMatchPastTheLimit(t *testing.T) {
	w := newTestWeb(t)
	addWebItems(t, w, 149)

	reply := getMatching(t, w, "view=1&unread=1")
	if len(reply.IDs) != 150 {
		t.Errorf("ids = %d, want all 150 matches, not one page of %d", len(reply.IDs), listLimit)
	}
}

func TestItemsMatchingFollowsTheFeedScope(t *testing.T) {
	w := newTestWeb(t)
	addWebItems(t, w, 2)
	ids, err := w.db.MatchingIDs(context.Background(), store.ListFilter{})
	if err != nil || len(ids) != 3 {
		t.Fatalf("seed: %d ids, err %v", len(ids), err)
	}
	hidden := store.StatusSkipped
	if err := w.db.UpdateUserStateByID(context.Background(), ids[0], store.UserPatch{Status: &hidden}); err != nil {
		t.Fatalf("hide: %v", err)
	}

	if got := len(getMatching(t, w, "view=1&unread=1").IDs); got != 2 {
		t.Errorf("unread matches = %d, want 2", got)
	}
	if got := getMatching(t, w, "view=1&hidden=1").IDs; len(got) != 1 || got[0] != ids[0] {
		t.Errorf("hidden matches = %v, want [%s]", got, ids[0])
	}
	// A bare request is the landing view, unread only, the same as /feed.
	if got := len(getMatching(t, w, "").IDs); got != 2 {
		t.Errorf("bare query matches = %d, want the unread 2", got)
	}
}

func TestItemsMatchingWithEveryStatusClearedIsEmptyArray(t *testing.T) {
	w := newTestWeb(t)
	rec := serveReq(w, httptest.NewRequest(http.MethodGet, "/items/matching?view=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if body := strings.TrimSpace(rec.Body.String()); body != `{"ids":[]}` {
		t.Errorf("body = %s, want {\"ids\":[]} (an item exists, so this is the status short-circuit)", body)
	}
}

func TestItemsBulkActionChangesRows(t *testing.T) {
	w := newTestWeb(t)
	addWebItems(t, w, 2)
	ids, err := w.db.MatchingIDs(context.Background(), store.ListFilter{})
	if err != nil {
		t.Fatalf("MatchingIDs: %v", err)
	}

	rec := postBulk(w, url.Values{"action": {"bookmark"}, "ids": {strings.Join(ids, ",")}})
	if rec.Code != http.StatusOK {
		t.Fatalf("bookmark: status %d, body %s", rec.Code, rec.Body)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"changed":3}` {
		t.Errorf("bookmark body = %s, want {\"changed\":3}", got)
	}

	rec = postBulk(w, url.Values{"action": {"bookmark"}, "ids": {ids[0]}})
	if got := strings.TrimSpace(rec.Body.String()); got != `{"changed":0}` {
		t.Errorf("repeat bookmark body = %s, want {\"changed\":0}", got)
	}

	rec = postBulk(w, url.Values{"action": {"seen"}, "ids": {ids[0] + ",no-such-item"}})
	if got := strings.TrimSpace(rec.Body.String()); got != `{"changed":1}` {
		t.Errorf("seen with an unknown id body = %s, want {\"changed\":1}", got)
	}
}

func TestItemsBulkTenThousandIDsSucceeds(t *testing.T) {
	w := newTestWeb(t)
	ids, err := w.db.MatchingIDs(context.Background(), store.ListFilter{})
	if err != nil || len(ids) != 1 {
		t.Fatalf("seed: %v, %d ids", err, len(ids))
	}
	list := []string{ids[0]}
	for i := range 10000 {
		list = append(list, fmt.Sprintf("%032x", i))
	}

	rec := postBulk(w, url.Values{"action": {"hide"}, "ids": {strings.Join(list, ",")}})
	if rec.Code != http.StatusOK {
		t.Fatalf("10001 ids: status %d, body %s", rec.Code, rec.Body)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"changed":1}` {
		t.Errorf("body = %s, want {\"changed\":1}", got)
	}
}

func TestItemsBulkRejectsBadRequests(t *testing.T) {
	w := newTestWeb(t)
	ids, err := w.db.MatchingIDs(context.Background(), store.ListFilter{})
	if err != nil || len(ids) != 1 {
		t.Fatalf("seed: %v, %d ids", err, len(ids))
	}

	cases := []struct {
		name string
		form url.Values
		want int
	}{
		{"unknown action", url.Values{"action": {"delete"}, "ids": {ids[0]}}, http.StatusBadRequest},
		{"missing action", url.Values{"ids": {ids[0]}}, http.StatusBadRequest},
		{"empty ids", url.Values{"action": {"bookmark"}, "ids": {""}}, http.StatusBadRequest},
		{"blank ids only", url.Values{"action": {"bookmark"}, "ids": {" , ,"}}, http.StatusBadRequest},
		{"no ids field", url.Values{"action": {"bookmark"}}, http.StatusBadRequest},
		{"oversized body", url.Values{
			"action": {"bookmark"},
			"ids":    {strings.Repeat("a,", 9<<20)},
		}, http.StatusRequestEntityTooLarge},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := postBulk(w, c.form).Code; got != c.want {
				t.Errorf("status = %d, want %d", got, c.want)
			}
		})
	}
}

func TestMatchingCountUsesTheFullMatchSet(t *testing.T) {
	w := newTestWeb(t)
	ctx := context.Background()
	addWebItems(t, w, 149)

	fq := parseFeedQuery(url.Values{"view": {"1"}, "unread": {"1"}})
	rows, err := w.db.List(ctx, fq.filter)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(rows) != listLimit {
		t.Fatalf("page holds %d rows, want a full page of %d", len(rows), listLimit)
	}
	if got, err := w.matchingCount(ctx, fq, rows); err != nil || got != 150 {
		t.Errorf("full page: matching = %d err %v, want 150", got, err)
	}

	short := parseFeedQuery(url.Values{"view": {"1"}, "unread": {"1"}, "search": {"Bulk 1"}})
	shortRows, err := w.db.List(ctx, short.filter)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	got, err := w.matchingCount(ctx, short, shortRows)
	if err != nil || got != len(shortRows) {
		t.Errorf("short page: matching = %d err %v, want the %d rows", got, err, len(shortRows))
	}

	cleared := parseFeedQuery(url.Values{"view": {"1"}})
	if got, err := w.matchingCount(ctx, cleared, nil); err != nil || got != 0 {
		t.Errorf("all statuses cleared: matching = %d err %v, want 0", got, err)
	}
}

func TestItemsMatchingHonoursEveryFilter(t *testing.T) {
	w := newTestWeb(t)
	ctx := context.Background()
	// Noon, so a day boundary never falls between an item and its window.
	y, m, d := time.Now().Date()
	noon := time.Date(y, m, d, 12, 0, 0, 0, time.Local)
	daysAgo := func(n int) time.Time { return noon.AddDate(0, 0, -n) }
	item := func(id, source, title string, age int, tags ...string) feeds.Item {
		return feeds.Item{
			ID: id, Source: source, Title: title, Link: "https://example.org/f/" + id,
			Published: daysAgo(age), Tags: tags,
		}
	}
	items := []feeds.Item{
		item("k1", "Alpha", "Kernel news", 0, "infra"),
		item("k2", "Alpha", "Garden notes", 3, "home"),
		item("k3", "Beta", "Kernel deep dive", 10, "infra"),
		item("k4", "Beta", "Cooking", 20, "home"),
		item("k5", "Gamma", "Kernel gardening", 40, "home"),
	}
	scores := map[string]int{"k1": 9, "k2": 2, "k3": 6, "k4": 8, "k5": 4}
	scored := make([]store.DigestEntry, len(items))
	for i, it := range items {
		scored[i] = store.DigestEntry{Item: it, Score: scores[it.ID]}
	}
	if err := w.db.Record(ctx, items, scored, noon); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if _, err := w.db.SetUserStateMany(ctx, []string{"k2", "k3"}, store.ItemBookmark); err != nil {
		t.Fatalf("bookmark: %v", err)
	}
	// newTestWeb's own item is hidden, so it only shows where hidden is asked for.
	if _, err := w.db.SetUserStateMany(ctx, []string{"a"}, store.ItemHide); err != nil {
		t.Fatalf("hide: %v", err)
	}

	date := func(age int) string { return daysAgo(age).Format("2006-01-02") }
	cases := []struct {
		name  string
		query string
		want  []string
	}{
		{"unfiltered", "", []string{"k1", "k2", "k3", "k4", "k5"}},
		{"one source", "source=Alpha", []string{"k1", "k2"}},
		{"two sources", "source=Alpha&source=Gamma", []string{"k1", "k2", "k5"}},
		{"tag", "tag=infra", []string{"k1", "k3"}},
		{"search", "search=kernel", []string{"k1", "k3", "k5"}},
		{"score band", "smin=4&smax=8", []string{"k3", "k4", "k5"}},
		{"published today", "published=today", []string{"k1"}},
		{"published 7d", "published=7d", []string{"k1", "k2"}},
		{"published 30d", "published=30d", []string{"k1", "k2", "k3", "k4"}},
		{"custom range", "published=custom&from=" + date(20) + "&to=" + date(3), []string{"k2", "k3", "k4"}},
		{"bookmarked", "bookmarked=1", []string{"k2", "k3"}},
		{"hidden view", "view=1&hidden=1", []string{"a"}},
		{"source and score", "source=Beta&smin=7&smax=10", []string{"k4"}},
		{"search and tag", "search=kernel&tag=home", []string{"k5"}},
		{"tag, window and bookmark", "tag=infra&published=14d&bookmarked=1", []string{"k3"}},
		{"nothing in both", "source=Alpha&search=cooking", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := getMatching(t, w, c.query).IDs
			slices.Sort(got)
			if !slices.Equal(got, c.want) {
				t.Errorf("/items/matching?%s = %v, want %v", c.query, got, c.want)
			}
		})
	}
}
