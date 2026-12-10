// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package redact

import (
	"net/url"
	"strings"
	"unicode"
)

const redactedURL = "[redacted URL]"

// Query parameters with these names are treated as credentials. Matching is
// case-insensitive and applies after percent-decoding, so common encodings of
// the same key are covered. It is deliberately an allowlist of known sensitive
// names; a feed provider may still place a credential in an ordinary-looking,
// provider-specific parameter.
var sensitiveQueryKeys = map[string]bool{
	"access_token":  true,
	"api_key":       true,
	"apikey":        true,
	"auth":          true,
	"client_secret": true,
	"id_token":      true,
	"password":      true,
	"passwd":        true,
	"pwd":           true,
	"refresh_token": true,
	"secret":        true,
	"token":         true,
}

// URL returns raw with userinfo and credential-bearing query parameters
// redacted. A URL that cannot be parsed or safely rewritten yields "" — the
// safe choice for a value that may be displayed, logged or stored: the raw text
// could be exactly the credential. A URL without either kind of credential is
// returned unchanged.
func URL(raw string) string {
	clean, ok := sanitizeURL(raw)
	if !ok {
		return ""
	}
	return clean
}

// String redacts any absolute URL with userinfo or credential-bearing query
// parameters that appears inside an arbitrary string, such as an error message
// that embeds the request URL. URL-shaped text that cannot be safely rewritten
// is replaced by a generic marker instead of returning potentially
// credential-bearing text.
func String(s string) string {
	var out strings.Builder
	last := 0
	for {
		start, end, ok := nextURLCandidate(s, last)
		if !ok {
			out.WriteString(s[last:])
			return out.String()
		}
		candidate := s[start : start+end]
		clean, ok := sanitizeURL(candidate)
		if !ok {
			clean = redactedURL
		}
		out.WriteString(s[last:start])
		out.WriteString(clean)
		last = start + end
	}
}

func nextURLCandidate(s string, from int) (start, end int, ok bool) {
	sep := strings.Index(s[from:], "://")
	if sep < 0 {
		return 0, 0, false
	}
	start = from + sep
	for start > from && isSchemeByte(s[start-1]) {
		start--
	}
	if start == from+sep {
		return nextURLCandidate(s, from+sep+len("://"))
	}
	return start, urlCandidateEnd(s[start:]), true
}

func isSchemeByte(b byte) bool {
	return b == '-' || b == '.' || b == '+' ||
		(b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func sanitizeURL(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return "", false
	}
	values, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "", false
	}
	credential := u.User != nil
	for key, vals := range values {
		if !sensitiveQueryKey(key) {
			continue
		}
		credential = true
		for i := range vals {
			vals[i] = "REDACTED"
		}
		values[key] = vals
	}
	if !credential {
		return raw, true
	}
	clean := *u
	clean.User = nil
	clean.RawQuery = values.Encode()
	return clean.String(), true
}

func sensitiveQueryKey(key string) bool {
	return sensitiveQueryKeys[strings.ToLower(key)]
}

func urlCandidateEnd(candidate string) int {
	for i := 0; i < len(candidate); i++ {
		if candidate[i] == '"' || candidate[i] == '<' || candidate[i] == '>' || candidate[i] == '`' {
			return i
		}
		if r := rune(candidate[i]); unicode.IsSpace(r) || unicode.IsControl(r) {
			return i
		}
	}
	return len(candidate)
}
