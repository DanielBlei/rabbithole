// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package web

import (
	"context"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DanielBlei/rabbithole/internal/feeds"
	"github.com/DanielBlei/rabbithole/internal/store"
)

// pagedWeb is newTestWeb's item plus 30: 31 unread, four pages of ten.
func pagedWeb(t *testing.T) *Web {
	t.Helper()
	w := newTestWeb(t)
	addWebItems(t, w, 30)
	return w
}

func rowCount(page string) int {
	return strings.Count(page, "data-bulk-check")
}

func pageCountText(t *testing.T, page string) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)<span class="pageinfo" id="pageInfo">(.*?)</span>\s*<div class="nav-right"`).
		FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no page info in the page")
	}
	return plainText(m[1])
}

// plainText also drops the size hint's hover bubble.
func plainText(markup string) string {
	markup = regexp.MustCompile(`<span class="rowsize__hint"[^>]*>[^<]*</span>`).ReplaceAllString(markup, "")
	text := regexp.MustCompile(`<[^>]*>`).ReplaceAllString(markup, "")
	return strings.Join(strings.Fields(html.UnescapeString(text)), " ")
}

// stepHref is "" when the step is a disabled button.
func stepHref(page, id string) string {
	m := regexp.MustCompile(`id="` + id + `" href="([^"]*)"`).FindStringSubmatch(page)
	if m == nil {
		return ""
	}
	return html.UnescapeString(m[1])
}

func TestFeedPagesTenRowsByDefault(t *testing.T) {
	page := get(t, pagedWeb(t), "/feed")

	if n := rowCount(page); n != 10 {
		t.Errorf("%d rows rendered, want the first page of 10", n)
	}
	if got := pageCountText(t, page); !strings.HasPrefix(got, "items 1-10 of 31") {
		t.Errorf("page count = %q, want items 1-10 of 31", got)
	}
	wantAttrs(t, "pane", tagWith(t, page, "id", "pane"), map[string]string{
		"data-matching": "31", "data-page": "1", "data-size": "10",
	})
	if stepHref(page, "btnNext") != "/feed?page=2" {
		t.Errorf("next = %q, want /feed?page=2", stepHref(page, "btnNext"))
	}
	if stepHref(page, "btnPrev") != "" || stepHref(page, "btnFirst") != "" {
		t.Error("the first page offers no prev or first link")
	}
	wantAttrs(t, "prev on the first page", tagWith(t, page, "id", "btnPrev"), map[string]string{"disabled": present})
}

func TestFeedPageSizes(t *testing.T) {
	w := pagedWeb(t)
	cases := []struct {
		query string
		rows  int
		count string
	}{
		{"size=25", 25, "items 1-25 of 31"},
		{"size=50", 31, "items 1-31 of 31"},
		{"size=10", 10, "items 1-10 of 31"},
		{"size=7", 10, "items 1-10 of 31"},
		{"size=abc", 10, "items 1-10 of 31"},
	}
	for _, c := range cases {
		t.Run(c.query, func(t *testing.T) {
			page := get(t, w, "/feed?"+c.query)
			if n := rowCount(page); n != c.rows {
				t.Errorf("%d rows, want %d", n, c.rows)
			}
			if got := pageCountText(t, page); !strings.HasPrefix(got, c.count) {
				t.Errorf("page count = %q, want %s", got, c.count)
			}
		})
	}
}

func TestFeedSizeLinkCyclesAndResetsThePage(t *testing.T) {
	w := pagedWeb(t)
	want := map[string]string{"": "25", "size=25": "50", "size=50": "10"}
	for query, next := range want {
		page := get(t, w, "/feed?page=2&"+query)
		m := regexp.MustCompile(`href="([^"]*)" data-rows-btn data-rows-size="(\d+)"`).FindStringSubmatch(page)
		if m == nil {
			t.Fatalf("%q: no size link", query)
		}
		href, err := url.Parse(html.UnescapeString(m[1]))
		if err != nil {
			t.Fatalf("%q: bad href: %v", query, err)
		}
		if href.Query().Get("size") != next || m[2] != next {
			t.Errorf("%q: size link goes to %q (data %q), want %s", query, href.Query().Get("size"), m[2], next)
		}
		if href.Query().Has("page") {
			t.Errorf("%q: a new size should start at the first page, got %s", query, href)
		}
	}
}

func TestFeedSecondPageIsTheNextRows(t *testing.T) {
	w := pagedWeb(t)
	first := get(t, w, "/feed")
	second := get(t, w, "/feed?page=2")

	if n := rowCount(second); n != 10 {
		t.Errorf("%d rows on page 2, want 10", n)
	}
	if got := pageCountText(t, second); !strings.HasPrefix(got, "items 11-20 of 31") {
		t.Errorf("page count = %q, want items 11-20 of 31", got)
	}
	ids := regexp.MustCompile(`data-bulk-check[^>]*value="([^"]*)"`)
	seen := map[string]bool{}
	for _, m := range ids.FindAllStringSubmatch(first, -1) {
		seen[m[1]] = true
	}
	for _, m := range ids.FindAllStringSubmatch(second, -1) {
		if seen[m[1]] {
			t.Errorf("item %s is on both page 1 and page 2", m[1])
		}
	}
	if stepHref(second, "btnPrev") != "/feed" || stepHref(second, "btnFirst") != "/feed" {
		t.Errorf("prev %q first %q, want the bare feed", stepHref(second, "btnPrev"), stepHref(second, "btnFirst"))
	}
	if stepHref(second, "btnNext") != "/feed?page=3" {
		t.Errorf("next = %q, want /feed?page=3", stepHref(second, "btnNext"))
	}
}

func TestFeedPageBeyondTheEndClampsToTheLast(t *testing.T) {
	w := pagedWeb(t)
	for _, query := range []string{"page=99", "page=4"} {
		page := get(t, w, "/feed?"+query)
		if n := rowCount(page); n != 1 {
			t.Errorf("%s: %d rows, want the last page's 1", query, n)
		}
		if got := pageCountText(t, page); !strings.HasPrefix(got, "items 31-31 of 31") {
			t.Errorf("%s: page count = %q, want items 31-31 of 31", query, got)
		}
		wantAttrs(t, query, tagWith(t, page, "id", "pane"), map[string]string{"data-page": "4"})
		if stepHref(page, "btnNext") != "" {
			t.Errorf("%s: the last page has no next link", query)
		}
		if stepHref(page, "btnPrev") != "/feed?page=3" {
			t.Errorf("%s: prev = %q, want /feed?page=3", query, stepHref(page, "btnPrev"))
		}
	}
	for _, query := range []string{"page=0", "page=-3", "page=abc"} {
		wantAttrs(t, query, tagWith(t, get(t, w, "/feed?"+query), "id", "pane"), map[string]string{"data-page": "1"})
	}
}

func TestFeedPagerKeepsTheFilters(t *testing.T) {
	w := pagedWeb(t)
	page := get(t, w, "/feed?source=S2&search=Bulk&size=25&sort=oldest&page=2")

	if n := rowCount(page); n != 5 {
		t.Errorf("%d rows, want the 5 left over from 30 on a page of 25", n)
	}
	if got := pageCountText(t, page); !strings.HasPrefix(got, "items 26-30 of 30") {
		t.Errorf("page count = %q, want items 26-30 of 30", got)
	}
	prev, err := url.Parse(stepHref(page, "btnPrev"))
	if err != nil {
		t.Fatalf("bad prev: %v", err)
	}
	for k, v := range map[string]string{"source": "S2", "search": "Bulk", "size": "25", "sort": "oldest"} {
		if got := prev.Query().Get(k); got != v {
			t.Errorf("prev drops %s: got %q, want %q (%s)", k, got, v, prev)
		}
	}
	if prev.Query().Has("page") {
		t.Errorf("page 1 carries no page param: %s", prev)
	}

	next, err := url.Parse(stepHref(get(t, w, "/feed?source=S2&search=Bulk&size=10"), "btnNext"))
	if err != nil {
		t.Fatalf("bad next: %v", err)
	}
	if next.Query().Get("page") != "2" || next.Query().Get("source") != "S2" ||
		next.Query().Get("search") != "Bulk" || next.Query().Get("size") != "10" {
		t.Errorf("next = %s, want page 2 with the filters", next)
	}

	if !strings.Contains(page, `<input type="hidden" name="size" value="25">`) {
		t.Error("the filter form does not carry the page size")
	}
	if strings.Contains(get(t, w, "/feed"), `name="size"`) {
		t.Error("the default size should not be written into the filter form")
	}
}

func TestFeedDroppingAFilterStartsOverFromThePageOne(t *testing.T) {
	page := get(t, pagedWeb(t), "/feed?search=Bulk&page=2")
	m := regexp.MustCompile(`<a class="cmd__arg" href="([^"]*)"[^>]*><i>--search`).FindStringSubmatch(page)
	if m == nil {
		t.Fatal("no --search argument link")
	}
	if got := html.UnescapeString(m[1]); strings.Contains(got, "page=") {
		t.Errorf("dropping the search keeps the page: %s", got)
	}
}

func TestFeedPageOfAFilteredShortSet(t *testing.T) {
	w := pagedWeb(t)
	page := get(t, w, "/feed?search=Bulk+1")
	// Bulk 1 and Bulk 10..19 make eleven.
	if got := pageCountText(t, page); !strings.HasPrefix(got, "items 1-10 of 11") {
		t.Errorf("page count = %q, want items 1-10 of 11", got)
	}
	page = get(t, w, "/feed?search=Bulk+1&page=2")
	if n := rowCount(page); n != 1 {
		t.Errorf("%d rows on page 2, want 1", n)
	}
	if got := pageCountText(t, page); !strings.HasPrefix(got, "items 11-11 of 11") {
		t.Errorf("page count = %q, want items 11-11 of 11", got)
	}
}

func TestFeedBothPagersAgree(t *testing.T) {
	page := get(t, pagedWeb(t), "/feed?page=2")
	bottom := regexp.MustCompile(`(?s)<span class="pagenav__info" id="pageInfoBottom">(.*?)</span>\s*<a`).
		FindStringSubmatch(page)
	if bottom == nil {
		t.Fatal("no bottom pager")
	}
	text := plainText(bottom[1])
	if want := pageCountText(t, page); text != want {
		t.Errorf("bottom count %q differs from the bar's %q", text, want)
	}
	if stepHref(page, "btnNextBottom") != stepHref(page, "btnNext") ||
		stepHref(page, "btnPrevBottom") != stepHref(page, "btnPrev") {
		t.Error("the bottom pager links go somewhere else than the bar's")
	}
}

func TestFeedNoPagerWhenNothingMatches(t *testing.T) {
	page := get(t, pagedWeb(t), "/feed?view=1")
	if strings.Contains(page, `id="pageInfo"`) || strings.Contains(page, `id="pagenav"`) {
		t.Error("a feed with no status chip on has nothing to page")
	}
	wantAttrs(t, "pane", tagWith(t, page, "id", "pane"), map[string]string{"data-matching": "0", "data-page": "1"})
}

func TestFeedStatTilesCoverTheWholeMatchSet(t *testing.T) {
	w := newTestWeb(t)
	var scored []store.DigestEntry
	var items []feeds.Item
	for i := range 24 {
		it := feeds.Item{
			ID: fmt.Sprintf("s-%d", i), Source: "S2", Title: fmt.Sprintf("Scored %d", i),
			Link: fmt.Sprintf("https://example.org/s/%d", i),
		}
		score := 3
		if i < 12 {
			score = 9
		}
		items = append(items, it)
		scored = append(scored, store.DigestEntry{Item: it, Score: score})
	}
	if err := w.db.Record(context.Background(), items, scored, time.Now()); err != nil {
		t.Fatalf("Record: %v", err)
	}

	tile := func(page, id string) string {
		m := regexp.MustCompile(`id="` + id + `"[^>]*>([^<]*)<`).FindStringSubmatch(page)
		if m == nil {
			t.Fatalf("no %s tile", id)
		}
		return m[1]
	}
	// 12 at 9 and 12 at 3 are scored; the seeded item is unscored.
	for _, path := range []string{"/feed", "/feed?page=2", "/feed?page=3"} {
		page := get(t, w, path)
		if got := tile(page, "statHigh"); got != "12" {
			t.Errorf("%s: high signal = %s, want 12", path, got)
		}
		if got := tile(page, "statAvg"); got != "6.0" {
			t.Errorf("%s: avg score = %s, want 6.0", path, got)
		}
		if got := pageCountText(t, page); !strings.Contains(got, "of 25") {
			t.Errorf("%s: page count = %q, want a total of 25", path, got)
		}
	}
}
