// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package redact

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/DanielBlei/rabbithole/internal/config"
)

// URL returns raw with any userinfo removed. A URL that cannot be parsed
// yields "" — the safe choice for a value that may be displayed, logged or
// stored: the raw text could be exactly the credential. A URL without userinfo
// is returned unchanged. This is identical to articlefetch.WithoutUserinfo but
// lives in a lower-level package so feeds, ingest and store can all use it
// without import cycles.
func URL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if u.User == nil {
		return raw
	}
	clean := *u
	clean.User = nil
	return clean.String()
}

var urlWithUserinfoRE = regexp.MustCompile(`https?://[^/\s"']+@`)

// String redacts any URL with userinfo that appears inside an arbitrary
// string (for example an error message that embeds the request URL). It replaces
// the userinfo portion with the host only, preserving the rest of the message
// for diagnostics. If no URL with userinfo is found the input is returned unchanged.
func String(s string) string {
	return urlWithUserinfoRE.ReplaceAllStringFunc(s, func(m string) string {
		prefix := "https://"
		if strings.HasPrefix(m, "http://") {
			prefix = "http://"
		}
		return prefix
	})
}

// FeedsDoc returns a copy of doc with every feed URL stripped of userinfo. It
// is for serialization boundaries that render a shareable seed file; ingestion
// must keep using the original URL so credentials still authenticate.
func FeedsDoc(doc config.FeedsDoc) config.FeedsDoc {
	doc.Feeds = append([]config.Feed(nil), doc.Feeds...)
	for i := range doc.Feeds {
		doc.Feeds[i].URL = URL(doc.Feeds[i].URL)
	}
	return doc
}
