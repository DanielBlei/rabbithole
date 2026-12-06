// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package web

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DanielBlei/rabbithole/internal/decisionbrief"
	"github.com/DanielBlei/rabbithole/internal/feeds"
	"github.com/DanielBlei/rabbithole/internal/store"
)

func getPath(t *testing.T, w *Web, path string, want int) string {
	t.Helper()
	rec := httptest.NewRecorder()
	w.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != want {
		t.Fatalf("GET %s = %d, want %d; body=%s", path, rec.Code, want, rec.Body)
	}
	return rec.Body.String()
}

func TestRowLazyPlaceholders(t *testing.T) {
	w := newTestWeb(t)
	body := feedPage(t, w)

	for _, want := range []string{
		`class="tg-radio tg-radio-note" hx-get="/items/a/note"`,
		`class="tg-radio tg-radio-dive" hx-get="/items/a/brief/status"`,
		`hx-trigger="change[!target.dataset.ok]"`,
		`hx-on::after-request="if(event.detail.successful)this.dataset.ok=1"`,
		`hx-target="next .tg-panel-note"`,
		`hx-target="next .tg-panel-dive"`,
		`<div class="note-view"><p class="note-empty">No note yet.</p></div>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("feed row missing %q:\n%s", want, body)
		}
	}
	for _, absent := range []string{`class="note-input"`, `class="note-toggle"`, `id="brief-a"`, `class="note-form"`} {
		if strings.Contains(body, absent) {
			t.Errorf("collapsed row still renders %q", absent)
		}
	}
}

func TestRowHoistsTargetAndSwap(t *testing.T) {
	w := newTestWeb(t)
	body := postForm(t, w, "/items/a/seen", nil)

	if !strings.Contains(body, `data-tags="" hx-target="closest .row" hx-swap="outerHTML">`) {
		t.Errorf("row root missing the shared target and swap:\n%s", body)
	}
	if n := strings.Count(body, `hx-target="closest .row"`); n != 1 {
		t.Errorf("hx-target=closest .row appears %d times, want once", n)
	}
}

func TestRowThumbsUseSprite(t *testing.T) {
	w := newTestWeb(t)
	body := feedPage(t, w)

	if n := strings.Count(body, `<symbol id="i-thumb-up"`); n != 1 {
		t.Errorf("thumb-up symbol defined %d times, want once", n)
	}
	if n := strings.Count(body, `<symbol id="i-thumb-down"`); n != 1 {
		t.Errorf("thumb-down symbol defined %d times, want once", n)
	}
	for _, want := range []string{`<use href="#i-thumb-up"/>`, `<use href="#i-thumb-down"/>`} {
		if !strings.Contains(body, want) {
			t.Errorf("row missing %q", want)
		}
	}
	if strings.Count(body, `d="M14 9V5`) != 1 || strings.Count(body, `d="M10 15v4`) != 1 {
		t.Errorf("thumb paths should appear only in the sprite")
	}
}

func TestNotePanelEndpoint(t *testing.T) {
	w := newTestWeb(t)
	body := getPath(t, w, "/items/a/note", http.StatusOK)

	for _, want := range []string{
		`id="note-edit-a"`, `class="note-input"`, `hx-post="/items/a/note"`,
		`+ add`, `for="note-edit-a"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("note panel missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, `class="row`) {
		t.Errorf("note panel should be a fragment, not a row:\n%s", body)
	}
	getPath(t, w, "/items/missing/note", http.StatusNotFound)
}

func TestNoteSaveAfterLazyLoad(t *testing.T) {
	w := newTestWeb(t)
	getPath(t, w, "/items/a/note", http.StatusOK)

	row := postForm(t, w, "/items/a/note", url.Values{"note": {"remember **this**"}})
	if !strings.Contains(row, "<strong>this</strong>") || !strings.Contains(row, `class="note-input"`) {
		t.Errorf("saved row does not carry the note inline:\n%s", row)
	}
	if strings.Contains(row, `hx-get="/items/a/note"`) {
		t.Errorf("a row with a note should not lazy-load its panel")
	}

	panel := getPath(t, w, "/items/a/note", http.StatusOK)
	if !strings.Contains(panel, "remember **this**") || !strings.Contains(panel, ">edit<") {
		t.Errorf("panel after save missing the note:\n%s", panel)
	}
}

func TestRowPendingAndReadyBriefStayInline(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	w := newBriefWeb(t, func(context.Context) (decisionbrief.Generator, decisionbrief.Provenance, error) {
		return briefGen(func(context.Context, string, string, json.RawMessage, int) (string, error) {
			<-release
			return briefJSON, nil
		}), decisionbrief.Provenance{}, nil
	}, briefFetcher(new(int)))

	post(t, w, "/items/a/brief")
	body := feedPage(t, w)
	for _, want := range []string{`id="brief-a"`, `hx-trigger="every 2s`} {
		if !strings.Contains(body, want) {
			t.Errorf("running row missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, `class="tg-radio tg-radio-dive" hx-get`) {
		t.Errorf("running row still defers its dive panel")
	}

	score := 8
	recordPhase4Item(t, w, "r")
	savePhase4Brief(t, w, store.ItemBrief{
		ItemID: "r", Status: store.ItemBriefReady, Score: &score,
		Recommendation: "read", Why: "because",
	})
	body = feedPage(t, w)
	if !strings.Contains(body, `id="brief-r"`) || !strings.Contains(body, `hx-post="/items/r/brief/refresh"`) {
		t.Errorf("ready row missing its full panel:\n%s", body)
	}
}

func TestRowLazyNoteURLEscapesID(t *testing.T) {
	var buf strings.Builder
	rd := toRow(store.ItemRow{ID: "a b/c?"})
	rd.Brief = unavailableView(rd.ID)
	if err := feedTmpl.ExecuteTemplate(&buf, "row", rd); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `hx-get="/items/a%20b%2Fc%3F/note"`) {
		t.Errorf("note URL does not carry the path-escaped id:\n%s", buf.String())
	}
}

func TestRowActionsWorkForAnyItemID(t *testing.T) {
	w := newTestWeb(t)
	ctx := context.Background()
	const id = "a b/c?#%"
	if err := w.db.Record(
		ctx,
		[]feeds.Item{{ID: id, Source: "S1", Title: "Odd", Link: "https://x/odd"}},
		nil,
		time.Now(),
	); err != nil {
		t.Fatalf("Record: %v", err)
	}
	item, err := w.db.Get(ctx, id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	rd := toRow(item)
	rd.Brief = unavailableView(id)
	var buf strings.Builder
	if err := feedTmpl.ExecuteTemplate(&buf, "row", rd); err != nil {
		t.Fatal(err)
	}
	lazy := getPath(t, w, "/items/"+url.PathEscape(id)+"/note", http.StatusOK)

	posts := regexp.MustCompile(`hx-post="(/items/[^"]+)"`)
	var paths []string
	for _, page := range []string{buf.String(), lazy} {
		for _, m := range posts.FindAllStringSubmatch(page, -1) {
			paths = append(paths, html.UnescapeString(m[1]))
		}
	}
	if len(paths) != 6 {
		t.Fatalf("found %d post URLs %v, want seen, hide, two rates, bookmark and the note form", len(paths), paths)
	}
	for _, p := range paths {
		if strings.ContainsAny(strings.Split(p, "/")[2], " ?#") {
			t.Errorf("URL %q carries the raw id", p)
		}
		postForm(t, w, p, url.Values{"score": {"10"}, "note": {"n"}})
	}
	got, err := w.db.Get(ctx, id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !got.Bookmarked || got.UserNote == nil {
		t.Errorf("actions did not reach the item: bookmarked=%v note=%v", got.Bookmarked, got.UserNote)
	}
}
