// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package ingest

import (
	"context"
	"fmt"

	"github.com/rs/zerolog"

	"github.com/DanielBlei/rabbithole/internal/feedback"
	"github.com/DanielBlei/rabbithole/internal/feeds"
	"github.com/DanielBlei/rabbithole/internal/profile"
	"github.com/DanielBlei/rabbithole/internal/rank"
	"github.com/DanielBlei/rabbithole/internal/store"
)

// loadScoringContext snapshots the active profile and recent explicit ratings
// once per ingest or rescore operation. Reading feedback here rather than per
// batch keeps every item in a run scored against the same context. Adaptive
// ranking can be switched off, in which case the context is exactly the
// profile-only one and the store is not read for feedback. A read failure
// aborts like the other run-wide store reads instead of silently falling back to
// profile-only scoring; callers skip this call when there is nothing to score.
// Items in candidates are the operation's scoring targets; they never appear as
// feedback examples for their own scores.
func loadScoringContext(
	ctx context.Context,
	db *store.Store,
	activeProfile profile.Snapshot,
	candidates []feeds.Item,
	adaptiveRanking bool,
) (rank.ScoringContext, error) {
	if !adaptiveRanking {
		return rank.ProfileContext(activeProfile.Content), nil
	}
	identityExclusion := store.NewItemIdentityExclusion(candidates)
	examples, err := db.RecentFeedbackExcluding(ctx, identityExclusion)
	if err != nil {
		return rank.ScoringContext{}, fmt.Errorf("load explicit feedback: %w", err)
	}
	selection := feedback.SelectExcluding(examples, candidateKeys(candidates))
	if selection.Active() {
		zerolog.Ctx(ctx).Info().
			Int("positive", len(selection.Positive)).
			Int("negative", len(selection.Negative)).
			Msg("using explicit reader feedback for scoring")
	}
	return rank.ScoringContext{Profile: activeProfile.Content, Feedback: selection}, nil
}

// candidateKeys indexes every item being scored by one operation. It includes
// namespaced IDs, raw GUIDs, and nonempty links so identity resolution, SQL
// exclusion, and in-memory selection agree without treating equal values from
// different identity namespaces as the same key.
// Passing the whole candidate set, rather than just the current batch, keeps
// feedback context identical across batches and prevents an item from coaching
// its own score during ingest or rescore.
func candidateKeys(items []feeds.Item) map[string]struct{} {
	keys := make(map[string]struct{}, 2*len(items))
	for _, item := range items {
		if item.ID != "" {
			keys["id:"+item.ID] = struct{}{}
		}
		if item.GUID != "" {
			keys["guid:"+item.GUID] = struct{}{}
		}
		if item.Link != "" {
			keys["link:"+item.Link] = struct{}{}
		}
	}
	return keys
}
