// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package redactfeeds

import (
	"github.com/DanielBlei/rabbithole/internal/config"
	"github.com/DanielBlei/rabbithole/internal/redact"
)

// FeedsDoc returns a copy of doc with every feed URL redacted. It is for
// serialization and display boundaries; ingestion must keep using the original
// URL so credentials still authenticate.
func FeedsDoc(doc config.FeedsDoc) config.FeedsDoc {
	doc.Feeds = append([]config.Feed(nil), doc.Feeds...)
	for i := range doc.Feeds {
		doc.Feeds[i].URL = redact.URL(doc.Feeds[i].URL)
	}
	return doc
}
