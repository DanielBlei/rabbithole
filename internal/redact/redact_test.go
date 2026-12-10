// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package redact

import (
	"testing"
)

func TestURL(t *testing.T) {
	tests := []struct{ in, want string }{
		{"https://user:pass@example.com/rss", "https://example.com/rss"},
		{"https://user@example.com/rss", "https://example.com/rss"},
		{"https://example.com/rss", "https://example.com/rss"},
		{"https://example.com/rss?token=secret", "https://example.com/rss?token=REDACTED"},
		{"https://example.com/rss?TOKEN=synthetic-secret", "https://example.com/rss?TOKEN=REDACTED"},
		{"https://example.com/rss?t%6Fken=synthetic-secret", "https://example.com/rss?token=REDACTED"},
		{"https://example.com/rss?api_key=synthetic-key&id=42", "https://example.com/rss?api_key=REDACTED&id=42"},
		{"https://example.com/rss?token=one&token=two", "https://example.com/rss?token=REDACTED&token=REDACTED"},
		{"https://example.com/rss?token=p%40ss&path=%2Fx", "https://example.com/rss?path=%2Fx&token=REDACTED"},
		{"https://user:p%40ss@example.com/rss", "https://example.com/rss"},
		{"", ""},
		{"::not a url::", ""},
		{"ftp://example.com/feed", "ftp://example.com/feed"},
		{"https://example.com/rss?token=synthetic&&", "https://example.com/rss?token=REDACTED"},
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
		{
			`Get "https://example.com/rss?token=synthetic": dial error`,
			`Get "https://example.com/rss?token=REDACTED": dial error`,
		},
		{`https://bearer'secret@example.com/rss failed`, `https://example.com/rss failed`},
		{`multiple https://a:b@x.test/ and https://c@d@y.test/`, `multiple https://x.test/ and https://y.test/`},
		{``, ``},
		{`broken https://user:pass@example.com/rss?token=%ZZ failed`, `broken [redacted URL] failed`},
		{`Get "HTTP://user:pass@example.com/rss": failed`, `Get "http://example.com/rss": failed`},
		{`invalid ftp://user:pass@example.com/rss?token=synthetic`, `invalid ftp://example.com/rss?token=REDACTED`},
		{`invalid scheme://example.com/feed`, `invalid scheme://example.com/feed`},
	}
	for _, tt := range tests {
		if got := String(tt.in); got != tt.want {
			t.Errorf("String(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
