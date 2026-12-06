// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package rank

import (
	"context"
	"strconv"
	"testing"

	"github.com/DanielBlei/rabbithole/internal/feeds"
)

// Regression harness for issue #89: for any multi-item batch, every scored
// index must be strictly 1-based in [1, N] and unique; violation rejects the
// batch so the retry path scores each item alone.

func TestParseScoresRejectsZeroIndexInMultiItemBatch(t *testing.T) {
	items := testItems() // 2 items
	raw := `{"scores":[{"index":0,"score":9,"reason":"deep inference work"},{"index":2,"score":2,"reason":"basic guide"}]}`
	if _, err := ParseScores(raw, items); err == nil {
		t.Fatal("ParseScores with index:0 in 2-item batch: got no error, want batch rejected")
	}
}

func TestParseScoresRejectsDuplicateIndex(t *testing.T) {
	items := testItems()
	raw := `{"scores":[{"index":1,"score":9,"reason":"deep inference work"},{"index":1,"score":2,"reason":"basic guide"}]}`
	if _, err := ParseScores(raw, items); err == nil {
		t.Fatal("ParseScores with duplicate index 1: got no error, want batch rejected")
	}
}

func TestParseScoresRejectsOutOfRangeIndex(t *testing.T) {
	items := testItems()
	raw := `{"scores":[{"index":3,"score":9,"reason":"deep inference work"},{"index":2,"score":2,"reason":"basic guide"}]}`
	if _, err := ParseScores(raw, items); err == nil {
		t.Fatal("ParseScores with index:3 for N=2: got no error, want batch rejected")
	}
}

func TestParseScoresRejectsNegativeIndex(t *testing.T) {
	items := testItems()
	raw := `{"scores":[{"index":-1,"score":9,"reason":"deep inference work"},{"index":2,"score":2,"reason":"basic guide"}]}`
	if _, err := ParseScores(raw, items); err == nil {
		t.Fatal("ParseScores with index:-1: got no error, want batch rejected")
	}
}

func TestParseScoresAcceptsValidIndexes(t *testing.T) {
	items := testItems()
	raw := `{"scores":[{"index":1,"score":9,"reason":"deep inference work"},{"index":2,"score":2,"reason":"basic guide"}]}`
	got, err := ParseScores(raw, items)
	if err != nil {
		t.Fatalf("valid 1..N should be accepted: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d scores, want 2", len(got))
	}
}

func TestParseScoresPartialValidBatchIsAccepted(t *testing.T) {
	// A batch of 3 where the model only returned 2 valid scores is sparse, not
	// invalid — callers retry the missing item.
	items := make([]feeds.Item, 3)
	for i := range items {
		items[i] = feeds.Item{ID: string(rune('a' + i)), Title: "t"}
	}
	raw := `{"scores":[{"index":1,"score":9,"reason":"deep inference work"},{"index":2,"score":2,"reason":"basic guide"}]}`
	got, err := ParseScores(raw, items)
	if err != nil {
		t.Fatalf("sparse valid indexes for N=3: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d scores, want 2 (sparse valid batch kept, missing retried)", len(got))
	}
}

func TestParseScoresSingleItemBatchAlwaysLenient(t *testing.T) {
	item := []feeds.Item{{ID: "a", Title: "t"}}
	for _, raw := range []string{
		`{"scores":[{"index":0,"score":9,"reason":"deep inference work"}]}`,
		`{"scores":[{"index":99,"score":9,"reason":"deep inference work"}]}`,
		`{"scores":[{"index":-1,"score":9,"reason":"deep inference work"}]}`,
	} {
		if _, err := ParseScores(raw, item); err != nil {
			t.Fatalf("single-item batch with raw index %q should be lenient: %v", raw, err)
		}
	}
}

func TestParseScoresDuplicateAmongUnscoredDoesNotPoisonBatch(t *testing.T) {
	// Two entries without usable scores share an index — they are dropped before
	// mapping, so the surviving scored entry's valid index must not be rejected.
	items := testItems()
	raw := `{"scores":[{"index":1,"reason":"no score at all"},{"index":1,"reason":"also none here"},{"index":1,"score":7,"reason":"valid and useful work"}]}`
	got, err := ParseScores(raw, items)
	if err != nil {
		t.Fatalf("duplicate among unscored entries should not reject the batch: %v", err)
	}
	if len(got) != 1 || got[0].ID != "a" {
		t.Fatalf("got %+v, want the one valid scored entry for a", got)
	}
}

func TestScoreBatchRejectsInvalidIndexesAndRetriesIndividually(t *testing.T) {
	noBackoff(t)
	items := testItems()

	scorer := &stubScorer{fn: func(batch []feeds.Item) ([]ItemScore, error) {
		if len(batch) == 2 {
			raw := `{"scores":[{"index":0,"score":9,"reason":"deep inference work"},{"index":1,"score":2,"reason":"basic guide"}]}`
			return ParseScores(raw, batch)
		}
		return ParseScores(`{"scores":[{"index":1,"score":5,"reason":"relevant to the reader."}]}`, batch)
	}}

	got := ScoreAll(context.Background(), scorer, "profile", items, 2, 1)
	if len(got) != len(items) {
		t.Fatalf("got %d scores after retry, want %d (all items eventually scored)", len(got), len(items))
	}
	for _, it := range items {
		if _, ok := got[it.ID]; !ok {
			t.Errorf("item %q missing after retry of rejected batch", it.ID)
		}
	}
}

func TestParseScoresEmptyBatchDoesNotPanic(t *testing.T) {
	// A scored entry reported against an empty batch must not panic on
	// items[idx]: the bounds check drops it and ParseScores returns the usual
	// "no valid scores" error so the caller can retry.
	for _, idx := range []int{-1, 0, 1, 5, 99} {
		raw := `{"scores":[{"index":` + strconv.Itoa(idx) + `,"score":9,"reason":"deep inference work"}]}`
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("ParseScores(empty items, index %d) panicked: %v", idx, r)
				}
			}()
			if _, err := ParseScores(raw, nil); err == nil {
				t.Fatalf("ParseScores(empty items, index %d): got nil error, want rejection", idx)
			}
		}()
	}
}

func TestParseScoresEmptyBatchEmptyResponse(t *testing.T) {
	// No items and no usable verdict is an error, never a panic, for every
	// shape a model might return.
	for _, raw := range []string{
		`{"scores":[]}`,
		`{"scores":null}`,
		`{}`,
		`not json at all`,
	} {
		if _, err := ParseScores(raw, nil); err == nil {
			t.Fatalf("ParseScores(nil items, %q): got nil error, want rejection", raw)
		}
	}
}
