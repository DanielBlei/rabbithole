// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package redact_test

import (
	"strings"
	"testing"

	"github.com/DanielBlei/rabbithole/internal/redact"
)

func TestIngestHistoryErrorNeverContainsUserinfo(t *testing.T) {
	cases := []string{
		`fetch https://alice:secret@example.com/feed failed: Get "https://alice:secret@example.com/feed": not found`,
		`Get "https://user:pass@example.com/rss?token=abc": context canceled`,
		`plain error without url`,
	}
	for _, c := range cases {
		got := redact.String(c)
		if strings.Contains(got, "://alice:") || strings.Contains(got, "://user:") {
			t.Errorf("String(%q) = %q still contains userinfo", c, got)
		}
	}
}

func TestFeedURLLoggedRedacted(t *testing.T) {
	raw := "https://user:pass@example.com/rss"
	got := redact.URL(raw)
	if strings.Contains(got, "user") || strings.Contains(got, "pass") {
		t.Fatalf("URL(%q) = %q still leaks credential", raw, got)
	}
	if got != "https://example.com/rss" {
		t.Fatalf("URL(%q) = %q, want https://example.com/rss", raw, got)
	}
}
