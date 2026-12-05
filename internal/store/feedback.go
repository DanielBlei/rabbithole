// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/DanielBlei/rabbithole/internal/feedback"
)

const (
	// maxFeedbackExclusionValues bounds each identity namespace. Three
	// namespaces plus the fixed query parameters stay below SQLite's default
	// 999-variable limit even when every list is full.
	maxFeedbackExclusionValues = 300
	// maxFeedbackScan bounds the fallback query used when an operation has more
	// candidates than fit in one NOT IN list. It examines the newest rated rows
	// in a single query, so adaptive feedback can still deactivate only when
	// every row in that window is itself a current candidate.
	maxFeedbackScan = 500
)

// CountExplicitFeedback returns how many items carry an explicit thumbs-up or
// thumbs-down rating. It counts the whole history, unlike RecentFeedback, which
// is bounded for the prompt, so the UI can show how much signal has accumulated.
func (s *Store) CountExplicitFeedback(ctx context.Context) (int, error) {
	var n int
	if err := s.queryRow(ctx,
		"SELECT COUNT(*) FROM items WHERE user_score IN (10, 0)",
	).Scan(&n); err != nil {
		return 0, fmt.Errorf("count explicit feedback: %w", err)
	}
	return n, nil
}

// RecentFeedback returns up to feedback.MaxExamples explicitly positive and
// negative ratings, newest item date first. Publication date is preferred;
// first-seen date is used when publication date is absent. Intermediate and
// missing ratings are excluded. Item ID makes equal dates deterministic.
func (s *Store) RecentFeedback(ctx context.Context) ([]feedback.Example, error) {
	return s.RecentFeedbackExcluding(ctx, ItemIdentityExclusion{})
}

// RecentFeedbackExcluding is RecentFeedback with the supplied item IDs, raw
// GUIDs, and nonempty links removed before the per-polarity limit. The SQL
// exclusion lists are bounded; when one is truncated, the store rescans the
// newest maxFeedbackScan rated rows and filters candidates in memory, so no
// candidate is ever returned as its own example.
func (s *Store) RecentFeedbackExcluding(
	ctx context.Context,
	excluded ItemIdentityExclusion,
) ([]feedback.Example, error) {
	all := normalizeIdentityExclusion(excluded)
	sqlExcluded := boundedIdentityExclusion(all)
	oversized := len(all.IDs) > len(sqlExcluded.IDs) ||
		len(all.GUIDs) > len(sqlExcluded.GUIDs) ||
		len(all.Links) > len(sqlExcluded.Links)
	examples := make([]feedback.Example, 0, 2*feedback.MaxExamples)
	for _, score := range []int{10, 0} {
		selected, err := s.recentFeedbackForScore(ctx, score, sqlExcluded, all, oversized)
		if err != nil {
			return nil, err
		}
		examples = append(examples, selected...)
	}
	return examples, nil
}

func (s *Store) recentFeedbackForScore(
	ctx context.Context,
	score int,
	sqlExcluded ItemIdentityExclusion,
	allExcluded ItemIdentityExclusion,
	oversized bool,
) ([]feedback.Example, error) {
	examples, err := s.queryFeedback(ctx, score, sqlExcluded, feedback.MaxExamples)
	if err != nil {
		return nil, err
	}
	if !oversized {
		return examples, nil
	}
	// Candidates beyond the bounded NOT IN list can occupy the query's limit
	// and then be dropped by the caller. Rescan a bounded newest-first window
	// without SQL exclusion so older eligible ratings can backfill the slots.
	usable := filterExcluded(examples, allExcluded)
	if len(usable) == feedback.MaxExamples {
		return usable, nil
	}
	scanned, err := s.queryFeedback(ctx, score, ItemIdentityExclusion{}, maxFeedbackScan)
	if err != nil {
		return nil, err
	}
	return filterExcluded(scanned, allExcluded), nil
}

func (s *Store) queryFeedback(
	ctx context.Context,
	score int,
	excluded ItemIdentityExclusion,
	limit int,
) ([]feedback.Example, error) {
	query := `SELECT id, guid, title, source, link, COALESCE(summary, ''),
		user_score, user_note, published_at, created_at
		FROM items
		WHERE user_score = ?`
	noDemo, demoArgs := demoExclusion("")
	query += ` AND ` + noDemo
	args := append([]any{score}, demoArgs...)
	appendExclusion := func(column string, values []string, nullSafe bool) {
		if len(values) == 0 {
			return
		}
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(values)), ",")
		predicate := column + ` NOT IN (` + placeholders + `)`
		if nullSafe {
			predicate = `(` + column + ` IS NULL OR ` + predicate + `)`
		}
		query += ` AND ` + predicate
		args = append(args, stringsToAny(values)...)
	}
	appendExclusion("id", excluded.IDs, false)
	appendExclusion("guid", excluded.GUIDs, true)
	appendExclusion("link", excluded.Links, true)
	query += ` ORDER BY ` + itemDate + ` DESC, id ASC LIMIT ?`
	args = append(args, limit)

	rows, err := s.query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query recent feedback with score %d: %w", score, err)
	}
	defer func() { _ = rows.Close() }()

	examples := make([]feedback.Example, 0, limit)
	for rows.Next() {
		var (
			example     feedback.Example
			userScore   int
			userNote    sql.NullString
			publishedAt sql.NullTime
			guid        sql.NullString
			link        sql.NullString
		)
		if err := rows.Scan(
			&example.ItemID,
			&guid,
			&example.Title,
			&example.Source,
			&link,
			&example.Summary,
			&userScore,
			&userNote,
			&publishedAt,
			&example.FirstSeenAt,
		); err != nil {
			return nil, fmt.Errorf("scan recent feedback with score %d: %w", score, err)
		}
		if guid.Valid {
			example.GUID = guid.String
		}
		if link.Valid {
			example.Link = link.String
		}
		example.UserScore = userScore
		example.PublishedAt = utcTimePtr(publishedAt)
		example.FirstSeenAt = utcTime(example.FirstSeenAt)
		if userNote.Valid {
			note := userNote.String
			example.UserNote = &note
		}
		examples = append(examples, example)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate recent feedback with score %d: %w", score, err)
	}
	return examples, nil
}

// filterExcluded drops candidates and duplicate IDs from an ordered scan and
// keeps the newest MaxExamples. Ordering comes from queryFeedback.
func filterExcluded(examples []feedback.Example, excluded ItemIdentityExclusion) []feedback.Example {
	excludedIDs := identityKeySet(excluded.IDs)
	excludedGUIDs := identityKeySet(excluded.GUIDs)
	excludedLinks := identityKeySet(excluded.Links)
	out := make([]feedback.Example, 0, feedback.MaxExamples)
	seen := make(map[string]struct{}, feedback.MaxExamples)
	for _, example := range examples {
		if _, skip := excludedIDs[example.ItemID]; skip {
			continue
		}
		if example.GUID != "" {
			if _, skip := excludedGUIDs[example.GUID]; skip {
				continue
			}
		}
		if example.Link != "" {
			if _, skip := excludedLinks[example.Link]; skip {
				continue
			}
		}
		if _, duplicate := seen[example.ItemID]; duplicate {
			continue
		}
		seen[example.ItemID] = struct{}{}
		out = append(out, example)
		if len(out) == feedback.MaxExamples {
			break
		}
	}
	return out
}

func identityKeySet(values []string) map[string]struct{} {
	out := make(map[string]struct{}, len(values))
	for _, value := range values {
		if value != "" {
			out[value] = struct{}{}
		}
	}
	return out
}

func normalizeIdentityExclusion(excluded ItemIdentityExclusion) ItemIdentityExclusion {
	return ItemIdentityExclusion{
		IDs:   uniqueStrings(excluded.IDs),
		GUIDs: uniqueStrings(excluded.GUIDs),
		Links: uniqueStrings(excluded.Links),
	}
}

func boundedIdentityExclusion(excluded ItemIdentityExclusion) ItemIdentityExclusion {
	bound := func(values []string) []string {
		if len(values) > maxFeedbackExclusionValues {
			return values[:maxFeedbackExclusionValues]
		}
		return values
	}
	return ItemIdentityExclusion{
		IDs:   bound(excluded.IDs),
		GUIDs: bound(excluded.GUIDs),
		Links: bound(excluded.Links),
	}
}
