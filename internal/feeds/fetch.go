// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package feeds

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/mmcdole/gofeed"
	"github.com/rs/zerolog"

	"github.com/DanielBlei/rabbithole/internal/httpclient"
	"github.com/DanielBlei/rabbithole/internal/redact"
)

// FetchTimeout bounds how long one source may take to fetch.
const FetchTimeout = 30 * time.Second

const (
	fetchTimeout = FetchTimeout
	maxParallel  = 8
	// MaxFeedBytes caps one feed response body.
	MaxFeedBytes = 16 << 20
	// maxFeedRedirects is the redirect chain a feed fetch follows.
	maxFeedRedirects = 5
	// summaryLimit caps the summary text sent to the scoring model.
	// Most RSS feeds only provide a short excerpt (300-600 chars) in
	// <description>, not the full article; the limit guards against
	// the rare feed that inlines entire posts via <content:encoded>.
	summaryLimit = 1500
)

// Source identifies a feed to fetch. Tags are the feed's configured labels,
type Source struct {
	ID   string
	Name string
	URL  string
	Tags []string
}

// Result is one source's fetch outcome. A failed fetch is a Result with Err
// set and no Items — failures are reported, not swallowed, so the caller can
// record feed health and still carry on with the sources that did work.
type Result struct {
	Source Source
	Items  []Item
	Err    error
	// IdentitySkipped counts entries with no GUID, link, or usable fallback
	// identity material. They are dropped explicitly rather than collapsed.
	IdentitySkipped int
	// Site is the feed's own site address from its link, empty when the feed
	// declares none or the source is not a feed.
	Site    string
	Elapsed time.Duration
	At      time.Time // when the fetch finished
}

// NewClient returns the client feed ingestion fetches through: it refuses
// private and metadata addresses (the private ranges open with
// RABBITHOLE_ALLOW_PRIVATE_FETCH), follows a few redirects, honours the proxy
// environment and identifies itself as rabbithole/version.
func NewClient(version string) *http.Client {
	if version == "" {
		version = "dev"
	}
	return httpclient.NewSafe(httpclient.Options{
		Timeout:      fetchTimeout,
		AnyPort:      true,
		MaxRedirects: maxFeedRedirects,
		UserAgent:    "rabbithole/" + version + " (+https://github.com/DanielBlei/rabbithole)",
		AllowPrivate: httpclient.AllowPrivateFromEnv(),
		Proxy:        http.ProxyFromEnvironment,
	})
}

// FetchAll fetches every source concurrently through client and returns one
// Result per source, in the order the sources were given. A nil client means
// NewClient. Individual feed failures are logged and carried on the Result
// rather than failing the run.
func FetchAll(ctx context.Context, client *http.Client, sources []Source) []Result {
	return fetchAll(ctx, client, sources, MaxFeedBytes)
}

// fetchAll is FetchAll with an explicit feed cap, so tests exercise the
// over-cap path without moving production-sized bodies under a deadline.
func fetchAll(ctx context.Context, client *http.Client, sources []Source, maxFeed int64) []Result {
	if client == nil {
		client = NewClient("")
	}
	logger := zerolog.Ctx(ctx)
	sem := make(chan struct{}, maxParallel)
	// Indexed writes rather than an append under a mutex, so results come back
	// in source order and a run's logs/health rows read predictably.
	results := make([]Result, len(sources))
	var wg sync.WaitGroup
	for i, src := range sources {
		wg.Add(1)
		go func(i int, src Source) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			logger.Debug().Str("feed", src.Name).Msg("fetching feed")
			start := time.Now()
			// gofeed.Parser lazily initializes internal state on first use and
			// is not goroutine-safe, so each fetch gets its own (cheap) parser.
			items, site, identitySkipped, err := fetchOne(ctx, newParser(client, maxFeed), src)
			res := Result{
				Source:          src,
				Items:           items,
				Site:            site,
				IdentitySkipped: identitySkipped,
				Err:             err,
				Elapsed:         time.Since(start),
				At:              time.Now(),
			}
			if err != nil {
				logger.Warn().Str("feed", src.Name).Str("error", redact.String(err.Error())).Msg("skipping feed")
			} else {
				logger.Debug().Str("feed", src.Name).Int("items", len(items)).
					Str("elapsed", res.Elapsed.Round(100*time.Millisecond).String()).Msg("feed fetched")
				if identitySkipped > 0 {
					logger.Warn().Str("feed", src.Name).Int("items", identitySkipped).
						Msg("skipped items without stable identity material")
				}
			}
			results[i] = res
		}(i, src)
	}
	wg.Wait()
	return results
}

// newParser returns a parser bound to client. The User-Agent is left empty so
// the client's own applies, and a body past maxFeed fails the parse.
func newParser(client *http.Client, maxFeed int64) *gofeed.Parser {
	p := gofeed.NewParser()
	p.Client = client
	p.UserAgent = ""
	p.MaxByteSize = maxFeed
	return p
}

// fetchOne returns a feed's items and its site address (http or https only).
func fetchOne(ctx context.Context, parser *gofeed.Parser, src Source) ([]Item, string, int, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()

	feed, err := parser.ParseURLWithContext(src.URL, ctx)
	if errors.Is(err, gofeed.ErrResponseTooLarge) {
		return nil, "", 0, fmt.Errorf("%w: over %d bytes", httpclient.ErrTooLarge, parser.MaxByteSize)
	}
	if err != nil {
		return nil, "", 0, err
	}
	items, identitySkipped := itemsFromFeed(src, feed)
	return items, siteLink(src.URL, feed.Link), identitySkipped, nil
}

// ParseFeed parses one feed document the way a fetch does, so a built-in
// document yields items built exactly like fetched ones. It returns the items
// and the feed's site address.
func ParseFeed(src Source, r io.Reader) ([]Item, string, error) {
	items, site, _, err := ParseFeedWithStats(src, r)
	return items, site, err
}

// ParseFeedWithStats is ParseFeed plus the count of entries rejected because
// they carried no usable identity material, so callers can surface the same
// diagnostic a live fetch reports.
func ParseFeedWithStats(src Source, r io.Reader) ([]Item, string, int, error) {
	feed, err := gofeed.NewParser().Parse(r)
	if err != nil {
		return nil, "", 0, err
	}
	items, identitySkipped := itemsFromFeed(src, feed)
	return items, siteLink(src.URL, feed.Link), identitySkipped, nil
}

// itemsFromFeed builds the stored items for one parsed feed.
func itemsFromFeed(src Source, feed *gofeed.Feed) ([]Item, int) {
	items := make([]Item, 0, len(feed.Items))
	identitySkipped := 0
	for _, it := range feed.Items {
		published := selectedIdentityTime(it.PublishedParsed, it.UpdatedParsed)
		dateKind := identityDateKind(it.PublishedParsed, it.UpdatedParsed)
		// Normalize identity inputs before deriving an ID: a whitespace-only
		// GUID or link is absence, not a key (gofeed preserves CDATA whitespace),
		// while usable values keep their exact bytes.
		summary := normalizeSummary(it.Description)
		if summary == "" {
			summary = normalizeSummary(it.Content)
		}
		guid := usableIdentityValue(it.GUID)
		link := usableIdentityValue(it.Link)
		item := Item{
			GUID:      guid,
			FeedID:    src.ID,
			Source:    src.Name,
			Title:     CollapseWhitespace(it.Title),
			Link:      link,
			Summary:   truncateSummary(summary),
			Published: published,
			DateKind:  dateKind,
			Tags:      src.Tags,
		}
		if hasFeedIdentity(guid, link) {
			item.ID = makeID(guid, link)
		} else {
			// Hash the complete normalized summary: two entries that differ only
			// after the model-input limit still need distinct fallback IDs.
			var ok bool
			item.ID, ok = makeFallbackID(src.ID, item.Title, summary, dateKind, published)
			if !ok {
				identitySkipped++
				continue
			}
		}
		items = append(items, item)
	}
	return items, identitySkipped
}

// siteLink resolves a channel link against the feed's address and keeps it only
// when it is an http(s) address.
func siteLink(feedURL, link string) string {
	link = strings.TrimSpace(link)
	base, err := url.Parse(feedURL)
	if link == "" || err != nil {
		return ""
	}
	ref, err := url.Parse(link)
	if err != nil {
		return ""
	}
	site := base.ResolveReference(ref).String()
	if SiteOrigin(site) == "" {
		return ""
	}
	return site
}

var tagRE = regexp.MustCompile(`<[^>]*>`)

// CollapseWhitespace turns any run of whitespace, including newlines, into a single space, so
// a title or summary can't sneak in an extra line that looks like part of the prompt's structure.
func CollapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// normalizeSummary strips HTML tags, unescapes entities, and collapses
// whitespace. Identity consumes this whole form; storage and scoring truncate
// separately so entries differing only after the limit keep distinct IDs.
func normalizeSummary(s string) string {
	s = tagRE.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return CollapseWhitespace(s)
}

// truncateSummary caps the summary at summaryLimit so scoring prompts stay small.
func truncateSummary(s string) string {
	if len(s) > summaryLimit {
		return s[:summaryLimit] + "…"
	}
	return s
}

// cleanSummary returns the prompt-sized normalized summary.
func cleanSummary(s string) string {
	return truncateSummary(normalizeSummary(s))
}
