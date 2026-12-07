// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

// Package feeds fetches and normalizes items from supported content sources.
package feeds

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"time"
)

// Item is a normalized feed entry, independent of feed format.
type Item struct {
	ID        string    // canonical identifier; immutable once persisted
	GUID      string    // raw RSS/Atom GUID, empty when absent
	FeedID    string    // stable configured feed identity, for fallback provenance
	Source    string    // configured feed name; display metadata, not identity
	Title     string    // entry title
	Link      string    // article URL, empty when absent
	Summary   string    // description/summary text (plain-ish)
	Published time.Time // selected publication or update time, zero if unknown
	DateKind  string    // published, updated, or missing; used by fallback identity
	Tags      []string  // the source feed's configured tags, nil when it has none
}

// makeID derives a stable ID from the most reliable available key.
// GUID is preferred; link is the fallback.
func makeID(guid, link string) string {
	key := guid
	if key == "" {
		key = link
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

const (
	DateKindPublished = "published"
	DateKindUpdated   = "updated"
	DateKindMissing   = "missing"
)

// makeFallbackID builds a deterministic identity for entries that provide neither
// a GUID nor a link. It is deliberately feed-scoped: the same title in two feeds
// is not evidence that they are the same item. Values are length-prefixed so no
// pair of fields can imitate another field boundary.
func makeFallbackID(feedID, title, summary, dateKind string, published time.Time) (string, bool) {
	feedID = strings.TrimSpace(feedID)
	title = CollapseWhitespace(title)
	summary = CollapseWhitespace(summary)
	if feedID == "" || (title == "" && summary == "") {
		return "", false
	}
	if dateKind != DateKindPublished && dateKind != DateKindUpdated {
		dateKind = DateKindMissing
	}
	dateValue := ""
	if dateKind != DateKindMissing {
		dateValue = published.UTC().Format(time.RFC3339Nano)
	}

	hash := sha256.New()
	writeFallbackField(hash, "domain", "rabbithole.item-fallback.v1")
	writeFallbackField(hash, "feed_id", feedID)
	writeFallbackField(hash, "title", title)
	writeFallbackField(hash, "date_kind", dateKind)
	writeFallbackField(hash, "date_value", dateValue)
	writeFallbackField(hash, "summary", summary)
	return hex.EncodeToString(hash.Sum(nil)), true
}

// FallbackID exposes makeFallbackID so a caller that must reallocate an identity
// (for example, when a parser-derived link ID collides with a row that has moved
// off that URL) can derive a stable, feed-scoped, distinct canonical ID.
func FallbackID(feedID, title, summary, dateKind string, published time.Time) (string, bool) {
	return makeFallbackID(feedID, title, summary, dateKind, published)
}

func writeFallbackField(hash interface{ Write([]byte) (int, error) }, name, value string) {
	_, _ = hash.Write([]byte(name))
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(value)))
	_, _ = hash.Write(length[:])
	_, _ = hash.Write([]byte(value))
}

// usableIdentityValue treats whitespace-only identity material as absence while
// preserving the exact bytes of usable values.
func usableIdentityValue(value string) string {
	if strings.TrimSpace(value) == "" {
		return ""
	}
	return value
}

// hasFeedIdentity reports whether an entry carries a stable feed-provided key.
// Whitespace-only values are absence, but makeID deliberately receives the exact
// nonempty values so existing GUID/link IDs remain byte-compatible.
func hasFeedIdentity(guid, link string) bool {
	return strings.TrimSpace(guid) != "" || strings.TrimSpace(link) != ""
}

func identityDateKind(published, updated *time.Time) string {
	switch {
	case published != nil:
		return DateKindPublished
	case updated != nil:
		return DateKindUpdated
	default:
		return DateKindMissing
	}
}

func selectedIdentityTime(published, updated *time.Time) time.Time {
	if published != nil {
		return *published
	}
	if updated != nil {
		return *updated
	}
	return time.Time{}
}
