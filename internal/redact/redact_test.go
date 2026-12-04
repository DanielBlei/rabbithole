// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package redact

import (
	"testing"

	"github.com/DanielBlei/rabbithole/internal/config"
)

func TestURL(t *testing.T) {
	tests := []struct{ in, want string }{
		{"https://user:pass@example.com/rss", "https://example.com/rss"},
		{"https://user@example.com/rss", "https://example.com/rss"},
		{"https://example.com/rss", "https://example.com/rss"},
		{"https://example.com/rss?token=secret", "https://example.com/rss?token=secret"},
		{"", ""},
		{"::not a url::", ""},
		{"https://user:p%40ss@example.com/rss", "https://example.com/rss"},
	}
	for _, tt := range tests {
		if got := URL(tt.in); got != tt.want {
			t.Errorf("URL(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestString(t *testing.T) {
	tests := []struct{ in, want string }{
		{`Get "https://user:pass@example.com/rss": dial error`, `Get "https://example.com/rss": dial error`},
		{`no url here`, `no url here`},
		{`https://user@example.com/rss`, `https://example.com/rss`},
		{`multiple https://a:b@x.test/ and https://c@d@y.test/`, `multiple https://x.test/ and https://y.test/`},
		{``, ``},
	}
	for _, tt := range tests {
		if got := String(tt.in); got != tt.want {
			t.Errorf("String(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestFeedsDoc(t *testing.T) {
	doc := config.FeedsDoc{
		Defaults: config.FeedDefaults{MaxItems: new(int)},
		Feeds: []config.Feed{
			{Name: "Private", URL: "https://user:pass@example.com/rss"},
			{Name: "Public", URL: "https://example.com/public"},
		},
	}

	got := FeedsDoc(doc)
	if got.Feeds[0].URL != "https://example.com/rss" || got.Feeds[1].URL != "https://example.com/public" {
		t.Errorf("FeedsDoc URLs = %q, %q", got.Feeds[0].URL, got.Feeds[1].URL)
	}
	if doc.Feeds[0].URL != "https://user:pass@example.com/rss" {
		t.Errorf("input feed URL was changed to %q", doc.Feeds[0].URL)
	}
}
