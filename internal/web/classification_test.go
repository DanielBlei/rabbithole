// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package web

import (
	"context"
	"fmt"
	"html/template"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DanielBlei/rabbithole/internal/feeds"
	"github.com/DanielBlei/rabbithole/internal/store"
)

func tag(slug, label, kind string) store.ItemTag {
	return store.ItemTag{Slug: slug, Label: label, Kind: kind, ClassifierVersion: 1}
}

func kws(n int) []store.ItemTag {
	out := make([]store.ItemTag, 0, n)
	for i := 1; i <= n; i++ {
		slug := fmt.Sprintf("kw-%02d", i)
		out = append(out, tag(slug, fmt.Sprintf("Keyword %d", i), store.TagKindKeyword))
	}
	return out
}

func okState(version, attempts int) store.ClassificationState {
	return store.ClassificationState{
		ItemID:            "a",
		ClassifierVersion: version,
		Status:            store.ClassificationOK,
		Attempts:          attempts,
	}
}

func TestClassificationViewHiddenWhenKeywordsOff(t *testing.T) {
	view := classificationViewFor(
		[]store.ItemTag{tag("go", "Go", store.TagKindKeyword)},
		okState(1, 0), true,
		classificationPrefs{Keywords: false},
	)
	if view.Rail || view.Detail {
		t.Fatalf("hidden view rendered something: %+v", view)
	}
}

func TestClassificationViewTruncatesRowAndCountsOverflow(t *testing.T) {
	view := classificationViewFor(kws(5), okState(2, 0), true, classificationPrefs{Keywords: true})
	if got := len(view.RowKeywords); got != classificationRowCap {
		t.Fatalf("row keywords = %d, want %d", got, classificationRowCap)
	}
	if view.KeywordTotal != 5 || view.MoreKeywords != 2 {
		t.Fatalf("total = %d, more = %d, want 5/2", view.KeywordTotal, view.MoreKeywords)
	}
	if len(view.RowKeywords)+view.MoreKeywords != view.KeywordTotal {
		t.Fatalf(
			"row + more = %d, want %d",
			len(view.RowKeywords)+view.MoreKeywords,
			view.KeywordTotal,
		)
	}
	// Alphabetical by slug, as the store returns them.
	for i := 1; i < len(view.RowKeywords); i++ {
		if view.RowKeywords[i-1].Slug >= view.RowKeywords[i].Slug {
			t.Fatalf("row keywords out of order: %+v", view.RowKeywords)
		}
	}
	if !strings.Contains(view.Provenance, "classifier v2") ||
		!strings.Contains(view.Provenance, "5 keywords") {
		t.Fatalf("provenance = %q", view.Provenance)
	}
}

func TestClassificationViewAssumptionsNeverShownAlone(t *testing.T) {
	prefs := classificationPrefs{Keywords: true, Assumptions: true}
	view := classificationViewFor(
		[]store.ItemTag{tag("concurrency", "Concurrency", store.TagKindAssumption)},
		okState(1, 0), true, prefs)
	if view.Rail || len(view.Assumptions) != 0 || view.KeywordTotal != 0 {
		t.Fatalf("assumptions leaked without keywords: %+v", view)
	}
	if view.HasTags {
		t.Fatal("assumption-only item reported HasTags")
	}
}

func TestClassificationViewAssumptionsRequireTheSetting(t *testing.T) {
	tags := append(kws(1), tag("concurrency", "Concurrency", store.TagKindAssumption))
	for _, prefs := range []classificationPrefs{
		{Keywords: true, Assumptions: false},
		{Keywords: true, Assumptions: true},
	} {
		view := classificationViewFor(tags, okState(1, 0), true, prefs)
		if prefs.Assumptions {
			if len(view.Assumptions) != 1 || view.AssumptionCount != 1 {
				t.Fatalf("assumptions enabled: view = %+v", view)
			}
			continue
		}
		if len(view.Assumptions) != 0 || view.AssumptionCount != 0 {
			t.Fatalf("assumptions disabled but rendered: %+v", view)
		}
	}
}

func TestClassificationViewProvenanceCountsPermittedAssumptions(t *testing.T) {
	tags := append(
		kws(2),
		tag("a-one", "A one", store.TagKindAssumption),
		tag("b-two", "B two", store.TagKindAssumption),
	)
	view := classificationViewFor(tags, okState(3, 1), true, classificationPrefs{Keywords: true})
	if !strings.Contains(view.Provenance, "2 keywords") ||
		strings.Contains(view.Provenance, "2 assumptions") {
		t.Fatalf("hidden assumptions counted in provenance: %q", view.Provenance)
	}
}

func TestClassificationViewLifecycleStates(t *testing.T) {
	prefs := classificationPrefs{Keywords: true, Assumptions: true}
	for _, tc := range []struct {
		name    string
		state   store.ClassificationState
		has     bool
		want    string
		rail    bool
		detail  bool
		keyword int
	}{
		{name: "pending", state: store.ClassificationState{ClassifierVersion: 1, Status: store.ClassificationPending}, has: true, want: classificationPending, rail: true, detail: true},
		{name: "failed", state: store.ClassificationState{ClassifierVersion: 1, Status: store.ClassificationFailed, Attempts: 4}, has: true, want: classificationFailed, rail: true, detail: true},
		{name: "missing", has: false, want: classificationMissing, rail: false, detail: true},
		{name: "ok empty", state: okState(1, 0), has: true, want: classificationOK, rail: false, detail: true},
	} {
		view := classificationViewFor(nil, tc.state, tc.has, prefs)
		if view.State != tc.want || view.Rail != tc.rail || view.Detail != tc.detail {
			t.Errorf("%s: view = %+v", tc.name, view)
		}
	}
	failed := classificationViewFor(
		nil,
		store.ClassificationState{
			ClassifierVersion: 1,
			Status:            store.ClassificationFailed,
			Attempts:          4,
		},
		true,
		prefs,
	)
	if failed.Attempts != 4 {
		t.Errorf("attempts = %d, want 4", failed.Attempts)
	}
}

func TestClassificationViewNonAsciiLabels(t *testing.T) {
	view := classificationViewFor(
		[]store.ItemTag{tag("über-alles", "Über alles — naïve café", store.TagKindKeyword)},
		okState(1, 0), true, classificationPrefs{Keywords: true})
	if view.KeywordTotal != 1 || view.RowKeywords[0].Label != "Über alles — naïve café" {
		t.Fatalf("view = %+v", view)
	}
}

func renderClassification(t *testing.T, rowData rowData) string {
	t.Helper()
	tpl, err := template.ParseFiles(
		"templates/partials/row.html",
		"templates/partials/brief.html",
		"templates/partials/classification.html",
	)
	if err != nil {
		t.Fatalf("parse partials: %v", err)
	}
	var out strings.Builder
	if err := tpl.ExecuteTemplate(&out, "row", rowData); err != nil {
		t.Fatalf("execute row template: %v", err)
	}
	return out.String()
}

func TestClassificationRowMarkup(t *testing.T) {
	score := 7
	base := func() rowData {
		return toRow(
			store.ItemRow{ID: "a", Source: "S", Title: "A", Link: "https://x/a", LLMScore: &score},
		)
	}
	tests := []struct {
		name     string
		view     classificationView
		contains []string
		absent   []string
	}{
		{name: "ok truncates and escapes",
			view: classificationView{
				State: classificationOK, Rail: true, Detail: true,
				Keywords: []tagView{{Slug: "one", Label: "One"}},
				RowKeywords: []tagView{
					{Slug: "x", Label: `<script>alert(1)</script>`},
				}, MoreKeywords: 2, KeywordTotal: 3,
			},
			contains: []string{"+2 keywords", "&lt;script&gt;"},
			absent:   []string{"<script>"},
		},
		{name: "pluralone keyword overflow",
			view: classificationView{
				State: classificationOK, Rail: true, Detail: true,
				RowKeywords: []tagView{{Slug: "a", Label: "A"}}, MoreKeywords: 1, KeywordTotal: 2,
			},
			contains: []string{"+1 keyword</span>"},
			absent:   []string{"+1 keywords"},
		},
		{name: "pending renders the status indicator",
			view:     classificationView{State: classificationPending, Rail: true, Detail: true},
			contains: []string{"classifying"},
		},
		{name: "failed renders the unavailable note",
			view: classificationView{
				State:    classificationFailed,
				Rail:     true,
				Detail:   true,
				Attempts: 2,
			},
			contains: []string{"classification unavailable", "after 2 attempts"},
		},
		{name: "missing renders nothing in the row",
			view:     classificationView{State: classificationMissing, Detail: true},
			absent:   []string{"cls-list", "cls-state"},
			contains: []string{"Not classified yet."},
		},
		{name: "ok without keywords renders no rail",
			view:     classificationView{State: classificationOK, Detail: true, HasTags: false},
			absent:   []string{"cls-list", "cls-state"},
			contains: []string{"No content tags were found"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rd := base()
			rd.Classification = tc.view
			out := renderClassification(t, rd)
			for _, want := range tc.contains {
				if !strings.Contains(out, want) {
					t.Errorf("rendered row lacks %q:\n%s", want, out)
				}
			}
			for _, bad := range tc.absent {
				if strings.Contains(out, bad) {
					t.Errorf("rendered row contains %q:\n%s", bad, out)
				}
			}
		})
	}
}

func TestClassificationRowAssumptionIndicator(t *testing.T) {
	score := 5
	rd := toRow(
		store.ItemRow{ID: "a", Source: "S", Title: "A", Link: "https://x/a", LLMScore: &score},
	)
	rd.Classification = classificationView{
		State: classificationOK, Rail: true, Detail: true,
		Keywords:    []tagView{{Slug: "k", Label: "K"}},
		RowKeywords: []tagView{{Slug: "k", Label: "K"}}, KeywordTotal: 1,
		AssumptionCount: 3,
	}
	out := renderClassification(t, rd)
	for _, want := range []string{"3 inferred", "Inferred assumptions:", "data-kind=\"keyword\""} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered row lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, `data-kind="assumption"`) {
		t.Error("row must not render individual assumption chips")
	}
}

func seedItemWithTags(t *testing.T, w *Web, id string, keywords, assumptions []string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now()
	it := feeds.Item{ID: id, Source: "S", Title: "Title " + id, Link: "https://x/" + id}
	if err := w.db.Record(ctx, []feeds.Item{it},
		[]store.DigestEntry{{Item: it, Score: 8, Reason: "relevant"}}, now); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if _, err := w.db.ReplaceItemTags(ctx, id, 1, "", keywords, assumptions); err != nil {
		t.Fatalf("ReplaceItemTags: %v", err)
	}
}

func TestFeedRendersClassificationRailByDefault(t *testing.T) {
	w := newTestWeb(t)
	seedItemWithTags(
		t,
		w,
		"a",
		[]string{"vllm", "go", "backoff", "scheduler"},
		[]string{"concurrency"},
	)
	rec := httptest.NewRecorder()
	w.Routes().ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	body := rec.Body.String()
	for _, want := range []string{"cls-chip", "data-slug=\"backoff\"", "data-slug=\"go\"", "data-slug=\"scheduler\"", "+1 keyword"} {
		if !strings.Contains(body, want) {
			t.Errorf("feed render lacks %q", want)
		}
	}
	if strings.Contains(body, `data-kind="assumption"`) {
		t.Error("assumptions must not render by default")
	}
	rail := body
	if i := strings.Index(body, `<div class="toggles">`); i >= 0 {
		rail = body[:i]
	}
	if strings.Contains(rail, `data-slug="vllm"`) {
		t.Error("a 4th keyword rendered in the row rail")
	}
}

func TestFeedClassificationDisplayStates(t *testing.T) {
	for _, tc := range []struct {
		name     string
		save     []string // display values saved in order, last is in force
		contains []string
		absent   []string
		stored   []string // fragments expected in the saved YAML
	}{
		{name: "hidden omits classification entirely",
			save:   []string{"hidden"},
			absent: []string{"cls-chip", "cls-state", "dive-class", "Not classified yet"},
			stored: []string{"show_keywords: false", "show_assumptions: false"},
		},
		{name: "keywords only shows keywords not assumptions",
			save:     []string{"hidden", "keywords"}, // the default: pin away, then pick it
			contains: []string{"cls-chip", "dive-class", "Keywords"},
			absent:   []string{`data-kind="assumption"`, "1 inferred"},
			stored:   []string{"show_keywords: true", "show_assumptions: false"},
		},
		{name: "keywords and assumptions",
			save:     []string{"both"},
			contains: []string{`data-kind="assumption"`, "1 inferred", "Assumptions"},
			stored:   []string{"show_keywords: true", "show_assumptions: true"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wWeb, db := configTestWeb(t)
			seedItemWithTags(t, wWeb, "a", []string{"go", "scheduler"}, []string{"concurrency"})

			for i, display := range tc.save {
				form := url.Values{"expected_version": {fmt.Sprint(i)},
					"classification.display": {display}, "inference.provider": {"heuristic"}}
				req := httptest.NewRequest(
					"POST",
					"/settings/save",
					strings.NewReader(form.Encode()),
				)
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				rec := httptest.NewRecorder()
				wWeb.Routes().ServeHTTP(rec, req)
				if rec.Code != 200 {
					t.Fatalf("save %q = %d, body=%s", display, rec.Code, rec.Body)
				}
			}
			saved, ok, err := db.ActiveConfig(context.Background())
			if err != nil || !ok {
				t.Fatalf("ActiveConfig: %v, %v", err, ok)
			}
			for _, want := range tc.stored {
				if !strings.Contains(saved.Content, want) {
					t.Errorf("saved config lacks %q:\n%s", want, saved.Content)
				}
			}

			list := httptest.NewRecorder()
			wWeb.Routes().ServeHTTP(list, httptest.NewRequest("GET", "/", nil))
			body := list.Body.String()
			for _, want := range tc.contains {
				if !strings.Contains(body, want) {
					t.Errorf("render lacks %q", want)
				}
			}
			for _, bad := range tc.absent {
				if strings.Contains(body, bad) {
					t.Errorf("render contains %q", bad)
				}
			}
		})
	}
}

func TestSettingsSaveRejectsBogusClassificationDisplay(t *testing.T) {
	w, _ := configTestWeb(t)
	form := url.Values{"expected_version": {"0"}, "classification.display": {"assumptions"}}
	req := httptest.NewRequest("POST", "/settings/save", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	w.Routes().ServeHTTP(rec, req)
	if rec.Code != 422 {
		t.Fatalf("save = %d, want 422; body=%s", rec.Code, rec.Body)
	}
}

func TestClassificationViewProvenancePluralisation(t *testing.T) {
	prefs := classificationPrefs{Keywords: true, Assumptions: true}
	cases := []struct {
		name        string
		keywords    int
		assumptions int
		want        string
	}{
		{name: "zero", keywords: 0, assumptions: 0, want: "0 keywords · 0 assumptions"},
		{name: "one", keywords: 1, assumptions: 1, want: "1 keyword · 1 assumption"},
		{name: "many", keywords: 2, assumptions: 2, want: "2 keywords · 2 assumptions"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tags := kws(tc.keywords)
			for i := 1; i <= tc.assumptions; i++ {
				tags = append(tags, tag(
					fmt.Sprintf("as-%02d", i),
					fmt.Sprintf("Assumption %d", i),
					store.TagKindAssumption,
				))
			}
			view := classificationViewFor(tags, okState(1, 0), true, prefs)
			if !strings.Contains(view.Provenance, tc.want) {
				t.Fatalf("provenance = %q, want substring %q", view.Provenance, tc.want)
			}
		})
	}
}

func TestFeedFailureRendersControlledMessageNotLastError(t *testing.T) {
	w := newTestWeb(t)
	secret := "sk-synthetic-secret-9f8e7d6c5b"
	lastErr := "provider request failed: Authorization: Bearer " + secret
	if err := w.db.MarkClassificationFailed(
		context.Background(), "a", 1, 3, lastErr, time.Now().Add(time.Hour), "",
	); err != nil {
		t.Fatalf("MarkClassificationFailed: %v", err)
	}
	rec := httptest.NewRecorder()
	w.Routes().ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	body := rec.Body.String()
	for _, bad := range []string{secret, lastErr, "Bearer", "provider request failed"} {
		if strings.Contains(body, bad) {
			t.Errorf("feed render leaks failure detail %q", bad)
		}
	}
	for _, want := range []string{"classification unavailable", "Classification failed.", "after 3 attempts"} {
		if !strings.Contains(body, want) {
			t.Errorf("feed render lacks controlled failure message %q", want)
		}
	}
}
