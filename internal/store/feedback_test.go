// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/DanielBlei/rabbithole/internal/feedback"
	"github.com/DanielBlei/rabbithole/internal/feeds"
)

func TestRecentFeedbackIsBoundedFilteredAndOrdered(t *testing.T) {
	db := openTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, time.October, 22, 12, 0, 0, 0, time.UTC)
	date := func(daysAgo int) time.Time { return now.Add(-time.Duration(daysAgo) * 24 * time.Hour) }

	type itemSpec struct {
		id        string
		score     *int
		published time.Time
		firstSeen time.Time
		summary   string
		note      *string
	}
	score := func(value int) *int { return &value }
	note := "keep this note"
	specs := []itemSpec{
		{id: "p-newest", score: score(10), published: date(1), firstSeen: date(10), note: &note},
		{id: "p-second", score: score(10), published: date(2), firstSeen: now, summary: "has summary"},
		{id: "p-undated-new", score: score(10), firstSeen: date(3)},
		{id: "p-undated-old", score: score(10), firstSeen: date(4)},
		{id: "p-tie-b", score: score(10), published: date(5), firstSeen: now},
		{id: "p-tie-a", score: score(10), published: date(5), firstSeen: now},
		{id: "p-oldest", score: score(10), published: date(6), firstSeen: now},
		{id: "n-newest", score: score(0), published: date(1), firstSeen: date(10)},
		{id: "n-second", score: score(0), published: date(2), firstSeen: now},
		{id: "n-undated-new", score: score(0), firstSeen: date(3)},
		{id: "n-undated-old", score: score(0), firstSeen: date(4)},
		{id: "n-tie-b", score: score(0), published: date(5), firstSeen: now},
		{id: "n-tie-a", score: score(0), published: date(5), firstSeen: now},
		{id: "n-oldest", score: score(0), published: date(6), firstSeen: now},
		{id: "intermediate-low", score: score(1), published: date(1), firstSeen: now},
		{id: "intermediate-high", score: score(9), published: date(1), firstSeen: now},
		{id: "unrated", published: date(1), firstSeen: now},
	}
	items := make([]feeds.Item, 0, len(specs))
	for _, spec := range specs {
		items = append(items, feeds.Item{
			ID: spec.id, Title: "Title " + spec.id, Source: "Source " + spec.id,
			Link: "https://example.test/" + spec.id, Summary: spec.summary,
			Published: spec.published,
		})
	}
	if err := db.Record(ctx, items, nil, now); err != nil {
		t.Fatalf("Record: %v", err)
	}
	for _, spec := range specs {
		if spec.firstSeen.IsZero() {
			continue
		}
		_, err := db.exec(ctx,
			"UPDATE items SET created_at = ? WHERE id = ?",
			sqlTime(spec.firstSeen), spec.id,
		)
		if err != nil {
			t.Fatalf("set first-seen date for %s: %v", spec.id, err)
		}
		if spec.score != nil {
			patch := UserPatch{UserScore: spec.score, UserNote: spec.note}
			if err := db.UpdateUserState(ctx, spec.id, patch); err != nil {
				t.Fatalf("rate %s: %v", spec.id, err)
			}
		}
	}

	got, err := db.RecentFeedback(ctx)
	if err != nil {
		t.Fatalf("RecentFeedback: %v", err)
	}
	selected := feedback.Select(got)
	wantPositive := []string{"p-newest", "p-second", "p-undated-new", "p-undated-old", "p-tie-a"}
	wantNegative := []string{"n-newest", "n-second", "n-undated-new", "n-undated-old", "n-tie-a"}
	if gotIDs := feedbackIDs(selected.Positive); !reflect.DeepEqual(gotIDs, wantPositive) {
		t.Errorf("positive IDs = %v, want %v", gotIDs, wantPositive)
	}
	if gotIDs := feedbackIDs(selected.Negative); !reflect.DeepEqual(gotIDs, wantNegative) {
		t.Errorf("negative IDs = %v, want %v", gotIDs, wantNegative)
	}
	if len(got) != 2*feedback.MaxExamples {
		t.Fatalf("RecentFeedback returned %d rows, want at most %d", len(got), 2*feedback.MaxExamples)
	}

	byID := make(map[string]feedback.Example, len(got))
	for _, example := range got {
		byID[example.ItemID] = example
	}
	newest := byID["p-newest"]
	if newest.Title != "Title p-newest" || newest.Source != "Source p-newest" ||
		newest.Link != "https://example.test/p-newest" || newest.Summary != "" {
		t.Errorf("stored item fields = %+v", newest)
	}
	if newest.UserNote == nil || *newest.UserNote != note {
		t.Errorf("user note = %v, want %q", newest.UserNote, note)
	}
	if newest.PublishedAt == nil || !newest.PublishedAt.Equal(date(1)) || !newest.FirstSeenAt.Equal(date(10)) {
		t.Errorf("dates = published %v, first seen %v", newest.PublishedAt, newest.FirstSeenAt)
	}
	if byID["p-second"].UserNote != nil {
		t.Errorf("missing note should remain nil; got %v", byID["p-second"].UserNote)
	}
}

func TestRecentFeedbackExcludingSkipsNewestBeforeLimit(t *testing.T) {
	db := openTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, time.October, 22, 12, 0, 0, 0, time.UTC)
	ids := []string{"r1", "r2", "r3", "r4", "r5", "r6", "r7", "r8"}
	items := make([]feeds.Item, 0, len(ids))
	for i, id := range ids {
		items = append(items, feeds.Item{
			ID: id, Source: "Source", Title: "Title " + id, Link: "https://example.test/" + id,
			Published: now.Add(-time.Duration(len(ids)-i-1) * 24 * time.Hour),
		})
	}
	if err := db.Record(ctx, items, nil, now); err != nil {
		t.Fatalf("Record: %v", err)
	}
	for _, item := range items {
		rating := 10
		if err := db.UpdateUserState(ctx, item.ID, UserPatch{UserScore: &rating}); err != nil {
			t.Fatalf("rate %s: %v", item.ID, err)
		}
	}

	// Exclude the five newest ratings, which the old query would have fetched
	// and then discarded, leaving no feedback at all.
	var excluded ItemIdentityExclusion
	for _, item := range items[3:] {
		excluded.Links = append(excluded.Links, item.Link)
	}
	got, err := db.RecentFeedbackExcluding(ctx, excluded)
	if err != nil {
		t.Fatalf("RecentFeedbackExcluding: %v", err)
	}
	selected := feedback.Select(got)
	if gotIDs := feedbackIDs(selected.Positive); !reflect.DeepEqual(gotIDs, []string{"r3", "r2", "r1"}) {
		t.Errorf("positive IDs = %v, want the three older ratings r3, r2, r1", gotIDs)
	}
	if !selected.Active() {
		t.Errorf("selection = %+v, want active after backfilling older ratings", selected)
	}
}

func TestRecentFeedbackExcludingMatchesAnyIdentityKey(t *testing.T) {
	db := openTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, time.November, 5, 12, 0, 0, 0, time.UTC)
	items := []feeds.Item{
		{ID: "id-only", Source: "Source", Title: "ID only", Published: now},
		{ID: "guid-row", GUID: "urn:guid", Source: "Source", Title: "GUID only", Published: now},
		{ID: "link-row", Link: "https://example.test/link", Source: "Source", Title: "Link only", Published: now},
		{ID: "null-identity", Source: "Source", Title: "No GUID or link", Published: now},
	}
	if err := db.Record(ctx, items, nil, now); err != nil {
		t.Fatalf("Record: %v", err)
	}
	for _, item := range items {
		rating := 10
		if err := db.UpdateUserStateByID(ctx, item.ID, UserPatch{UserScore: &rating}); err != nil {
			t.Fatalf("rate %s: %v", item.ID, err)
		}
	}

	tests := []struct {
		name     string
		excluded ItemIdentityExclusion
		missing  string
	}{
		{name: "id only", excluded: ItemIdentityExclusion{IDs: []string{"id-only"}}, missing: "id-only"},
		{name: "guid only", excluded: ItemIdentityExclusion{GUIDs: []string{"urn:guid"}}, missing: "guid-row"},
		{
			name:     "link only",
			excluded: ItemIdentityExclusion{Links: []string{"https://example.test/link"}},
			missing:  "link-row",
		},
		{name: "empty", excluded: ItemIdentityExclusion{}, missing: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := db.RecentFeedbackExcluding(ctx, test.excluded)
			if err != nil {
				t.Fatalf("RecentFeedbackExcluding: %v", err)
			}
			ids := feedbackIDs(feedback.Select(got).Positive)
			if test.missing != "" && slices.Contains(ids, test.missing) {
				t.Fatalf("excluded item %s remained in %v", test.missing, ids)
			}
			// The link-less, GUID-less row must stay visible no matter which
			// identity namespace is excluded; this guards the IS NULL branch of
			// the exclusion query in every case, not just the empty one.
			if !slices.Contains(ids, "null-identity") {
				t.Fatalf("link-less unrated identity was hidden for case %q: %v", test.name, ids)
			}
		})
	}
}

func TestRecentFeedbackExcludingBackfillsBeyondExclusionCap(t *testing.T) {
	db := openTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, time.October, 22, 12, 0, 0, 0, time.UTC)
	items := make([]feeds.Item, 0, 8)
	for i := 1; i <= 8; i++ {
		id := "r" + strconv.Itoa(i)
		items = append(items, feeds.Item{
			ID: id, Source: "Source", Title: "Title " + id, Link: "https://example.test/" + id,
			Published: now.Add(-time.Duration(8-i) * time.Hour),
		})
	}
	if err := db.Record(ctx, items, nil, now); err != nil {
		t.Fatalf("Record: %v", err)
	}
	for _, item := range items {
		rating := 10
		if err := db.UpdateUserState(ctx, item.ID, UserPatch{UserScore: &rating}); err != nil {
			t.Fatalf("rate %s: %v", item.ID, err)
		}
	}

	// Fill the bounded SQL exclusion list so the five newest ratings fall past
	// it. They are still candidates, so the fallback scan must skip them and
	// backfill the three older ratings.
	excluded := ItemIdentityExclusion{Links: make([]string, 0, maxFeedbackExclusionValues+6)}
	for i := 0; i < maxFeedbackExclusionValues; i++ {
		excluded.Links = append(excluded.Links, "https://filler.test/"+strconv.Itoa(i))
	}
	for i := 4; i <= 8; i++ {
		excluded.Links = append(excluded.Links, "https://example.test/r"+strconv.Itoa(i))
	}
	excluded.Links = append(excluded.Links, "", excluded.Links[0])

	got, err := db.RecentFeedbackExcluding(ctx, excluded)
	if err != nil {
		t.Fatalf("RecentFeedbackExcluding: %v", err)
	}
	selected := feedback.Select(got)
	if gotIDs := feedbackIDs(selected.Positive); !reflect.DeepEqual(gotIDs, []string{"r3", "r2", "r1"}) {
		t.Errorf("positive IDs = %v, want older ratings r3, r2, r1", gotIDs)
	}
	if !selected.Active() {
		t.Errorf("selection = %+v, want active after backfilling older ratings", selected)
	}
}

func TestFilterExcludedHandlesOversizedIdentityLists(t *testing.T) {
	fillers := func(namespace string) []string {
		values := make([]string, 0, maxFeedbackExclusionValues+5)
		for i := 0; i < maxFeedbackExclusionValues; i++ {
			values = append(values, namespace+"-filler-"+strconv.Itoa(i))
		}
		return values
	}
	examples := []feedback.Example{
		{ItemID: "id-target", UserScore: 10},
		{ItemID: "guid-target", GUID: "guid-value", UserScore: 10},
		{ItemID: "link-target", Link: "https://x.test/target", UserScore: 10},
		{ItemID: "kept", UserScore: 10},
	}
	excluded := ItemIdentityExclusion{
		IDs:   append(fillers("id"), "id-target"),
		GUIDs: append(fillers("guid"), "guid-value"),
		Links: append(fillers("link"), "https://x.test/target"),
	}

	got := filterExcluded(examples, excluded)
	if len(got) != 1 || got[0].ItemID != "kept" {
		t.Fatalf("filtered examples = %+v, want only kept", got)
	}
}

func TestQueryFeedbackFullBoundedExclusionStaysWithinParameterLimit(t *testing.T) {
	db := openTestStore(t)
	values := func(namespace string) []string {
		out := make([]string, maxFeedbackExclusionValues)
		for i := range out {
			out[i] = namespace + ":" + strconv.Itoa(i)
		}
		return out
	}
	excluded := ItemIdentityExclusion{
		IDs:   values("id"),
		GUIDs: values("guid"),
		Links: values("link"),
	}
	if _, err := db.queryFeedback(
		context.Background(), 10, excluded, feedback.MaxExamples,
	); err != nil {
		t.Fatalf("queryFeedback with full bounded exclusion: %v", err)
	}
}

func TestNormalizeIdentityExclusion(t *testing.T) {
	links := []string{"", "https://example.test/first", "https://example.test/first"}
	for i := 0; i < maxFeedbackExclusionValues+20; i++ {
		links = append(links, "https://example.test/"+strconv.Itoa(i))
	}
	got := normalizeIdentityExclusion(ItemIdentityExclusion{Links: links}).Links
	if want := maxFeedbackExclusionValues + 21; len(got) != want {
		t.Fatalf("normalized links = %d, want %d", len(got), want)
	}
	if got[0] != "https://example.test/first" {
		t.Errorf("first link = %q, want the first non-empty unique link", got[0])
	}
	seen := make(map[string]bool, len(got))
	for _, link := range got {
		if link == "" || seen[link] {
			t.Errorf("normalized links contain empty or duplicate %q", link)
		}
		seen[link] = true
	}
}

func feedbackIDs(examples []feedback.Example) []string {
	ids := make([]string, len(examples))
	for i, example := range examples {
		ids[i] = example.ItemID
	}
	return ids
}
