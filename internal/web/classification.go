// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package web

import (
	"context"
	"fmt"

	"github.com/rs/zerolog/log"

	"github.com/DanielBlei/rabbithole/internal/store"
)

// The classification presentation, shared by the feed row's bounded rail and
// the dive panel's complete labelled record. One view model owns the
// visibility filtering, the row truncation, the overflow count and the
// assumption count, so the two renderings cannot drift apart.

const (
	classificationOK      = "ok"
	classificationPending = "pending"
	classificationFailed  = "failed"
	classificationMissing = "missing"

	// classificationRowCap bounds the keyword chips a feed row shows. The store
	// keeps at most eight keywords per item; this is a display cap only.
	classificationRowCap = 3
)

type tagView struct {
	Slug  string
	Label string
}

// classificationView is everything the row and the dive render for one item.
// The zero value renders nothing: classification display is disabled, or the
// read failed and the row degrades to silence.
type classificationView struct {
	// State is the classification lifecycle state: ok, pending, failed or missing.
	State string
	// Rail renders the row's bounded rail. False for an ok item with no
	// keywords: an empty rail would say "checked, found something" when nothing
	// was found.
	Rail bool
	// Detail renders the dive block.
	Detail bool
	// Keywords and Assumptions are the complete permitted set, alphabetical by
	// the canonical slug as the store returns them. Assumptions are nil unless
	// they may be shown: enabled in settings, and at least one keyword present.
	Keywords    []tagView
	Assumptions []tagView
	// Row projection of Keywords: at most classificationRowCap entries plus the
	// overflow count. len(RowKeywords)+MoreKeywords == len(Keywords).
	RowKeywords  []tagView
	MoreKeywords int
	// AssumptionCount is the permitted assumption count, for the row's
	// inferred-count indicator and the dive's group heading.
	AssumptionCount int
	KeywordTotal    int
	HasTags         bool   // ok with at least one permitted tag (for dive copy)
	Attempts        int    // failed attempts, for the dive's failure line
	Provenance      string // classifier version and permitted counts; ok states only
}

type classificationPrefs struct {
	Keywords    bool
	Assumptions bool
}

// classificationPrefsFor reads the saved display settings, falling back to the
// defaults (keywords on, assumptions off) when the config cannot be read.
func (s *Web) classificationPrefsFor(ctx context.Context) classificationPrefs {
	cfg, _, err := s.src.Active(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("run config unreadable; hiding assumptions, showing keywords")
		return classificationPrefs{Keywords: true}
	}
	cl := cfg.Classification
	return classificationPrefs{
		Keywords:    cl.ShowKeywordsEnabled(),
		Assumptions: cl.ShowAssumptionsEnabled(),
	}
}

// classificationViewFor builds the view model for one item from its tags and
// queue state. Assumptions are never shown independently of keywords, and the
// zero value (nothing rendered) is returned when classification display is
// disabled.
func classificationViewFor(
	tags []store.ItemTag,
	state store.ClassificationState,
	hasState bool,
	prefs classificationPrefs,
) classificationView {
	if !prefs.Keywords {
		return classificationView{}
	}
	view := classificationView{}

	if !hasState {
		view.State = classificationMissing
		view.Detail = true
		return view
	}

	switch state.Status {
	case store.ClassificationPending:
		view.State = classificationPending
	case store.ClassificationFailed:
		view.State = classificationFailed
	default:
		view.State = classificationOK
	}
	view.Attempts = state.Attempts
	view.Detail = true

	if view.State != classificationOK {
		view.Rail = true
		return view
	}

	for _, tag := range tags {
		tv := tagView{Slug: tag.Slug, Label: tag.Label}
		switch tag.Kind {
		case store.TagKindKeyword:
			view.Keywords = append(view.Keywords, tv)
		case store.TagKindAssumption:
			view.Assumptions = append(view.Assumptions, tv)
		}
	}
	// The zero-keyword rule: an inference is never shown without the facts it
	// was derived from, so assumptions are withheld entirely when no keyword
	// was recorded.
	if len(view.Keywords) == 0 || !prefs.Assumptions {
		view.Assumptions = nil
	}
	view.KeywordTotal = len(view.Keywords)
	view.AssumptionCount = len(view.Assumptions)
	view.RowKeywords = view.Keywords
	if len(view.RowKeywords) > classificationRowCap {
		view.RowKeywords = view.RowKeywords[:classificationRowCap]
	}
	view.MoreKeywords = view.KeywordTotal - len(view.RowKeywords)
	view.HasTags = view.KeywordTotal > 0
	view.Rail = len(view.RowKeywords) > 0
	view.Provenance = fmt.Sprintf("classifier v%d · %s · %s",
		state.ClassifierVersion,
		plural(view.KeywordTotal, "keyword", "keywords"),
		plural(view.AssumptionCount, "assumption", "assumptions"))
	return view
}
