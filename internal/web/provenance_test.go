// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package web

import (
	htmltemplate "html/template"
	"strings"
	"testing"

	"github.com/DanielBlei/rabbithole/internal/store"
)

func TestToRowShowsFeedbackProvenance(t *testing.T) {
	score := 8
	positive, negative := 3, 2
	hash := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	row := store.ItemRow{
		ID: "a", Source: "S", Title: "A", Link: "https://x/a",
		LLMScore: &score, LLMFeedbackPositive: &positive, LLMFeedbackNegative: &negative,
		LLMFeedbackHash: &hash,
	}
	got := toRow(row)
	if !strings.Contains(got.ScoreFeedback, "feedback 3P/2N @0123456789ab") {
		t.Errorf("ScoreFeedback = %q", got.ScoreFeedback)
	}
}

func TestLinklessItemRowRendersWithoutEmptyAnchor(t *testing.T) {
	score := 8
	data := toRow(store.ItemRow{
		ID: "linkless", Source: "S", Title: "Link-less title", LLMScore: &score,
	})
	tpl, err := htmltemplate.ParseFiles(
		"templates/partials/row.html",
		"templates/partials/brief.html",
		"templates/partials/classification.html",
	)
	if err != nil {
		t.Fatalf("parse row template: %v", err)
	}
	var out strings.Builder
	if err := tpl.ExecuteTemplate(&out, "row", data); err != nil {
		t.Fatalf("execute row template: %v", err)
	}
	rendered := out.String()
	if strings.Contains(rendered, `href=""`) || strings.Contains(rendered, "<a href") {
		t.Fatalf("link-less row rendered an anchor: %s", rendered)
	}
	if !strings.Contains(rendered, "Link-less title") ||
		!strings.Contains(rendered, `/items/linkless/seen`) ||
		!strings.Contains(rendered, `/items/linkless/hide`) {
		t.Fatalf("link-less row lost its title or actions: %s", rendered)
	}
}

func TestToRowOmitsFeedbackProvenanceWithoutFeedback(t *testing.T) {
	score := 8
	got := toRow(store.ItemRow{ID: "a", Source: "S", Title: "A", Link: "https://x/a", LLMScore: &score})
	if got.ScoreFeedback != "" {
		t.Errorf("ScoreFeedback = %q, want empty", got.ScoreFeedback)
	}
}
