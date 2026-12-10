// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package redactfeeds_test

import (
	"testing"

	"github.com/DanielBlei/rabbithole/internal/config"
	"github.com/DanielBlei/rabbithole/internal/redactfeeds"
)

func TestFeedsDoc(t *testing.T) {
	doc := config.FeedsDoc{
		Defaults: config.FeedDefaults{MaxItems: new(int)},
		Feeds: []config.Feed{
			{Name: "Private", URL: "https://user:pass@example.com/rss?token=synthetic-secret"},
			{Name: "Public", URL: "https://example.com/public?path=feed"},
		},
	}

	got := redactfeeds.FeedsDoc(doc)
	if got.Feeds[0].URL != "https://example.com/rss?token=REDACTED" ||
		got.Feeds[1].URL != "https://example.com/public?path=feed" {
		t.Errorf("FeedsDoc URLs = %q, %q", got.Feeds[0].URL, got.Feeds[1].URL)
	}
	if doc.Feeds[0].URL != "https://user:pass@example.com/rss?token=synthetic-secret" {
		t.Errorf("input feed URL was changed to %q", doc.Feeds[0].URL)
	}
}
