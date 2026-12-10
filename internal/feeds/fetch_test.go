// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package feeds

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"github.com/DanielBlei/rabbithole/internal/httpclient"
)

const sampleRSS = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel>
  <title>Test Feed</title>
  <item>
    <title>Scaling vLLM inference</title>
    <link>https://example.com/vllm</link>
    <guid>https://example.com/vllm</guid>
    <description><![CDATA[<p>How we cut <b>latency</b> with continuous batching.</p>]]></description>
    <pubDate>Mon, 02 Jan 2006 15:04:05 GMT</pubDate>
  </item>
  <item>
    <title>Intro to Python</title>
    <link>https://example.com/python</link>
    <guid>https://example.com/python</guid>
    <description>Beginner tutorial.</description>
  </item>
</channel></rss>`

func TestFetchAllParsesItems(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(sampleRSS))
	}))
	defer srv.Close()

	results := FetchAll(context.Background(), srv.Client(), []Source{{Name: "Test", URL: srv.URL}})
	if len(results) != 1 {
		t.Fatalf("got %d results, want 1", len(results))
	}
	if results[0].Err != nil {
		t.Fatalf("fetch error: %v", results[0].Err)
	}
	items := results[0].Items
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}

	first := items[0]
	if first.Title != "Scaling vLLM inference" {
		t.Errorf("title = %q", first.Title)
	}
	if first.Source != "Test" {
		t.Errorf("source = %q", first.Source)
	}
	if first.ID == "" {
		t.Error("ID is empty")
	}
	// HTML should be stripped from the summary.
	if want := "How we cut latency with continuous batching."; first.Summary != want {
		t.Errorf("summary = %q, want %q", first.Summary, want)
	}
	if first.Published.IsZero() {
		t.Error("expected a parsed publish date")
	}
}

func TestFetchAllSkipsBadFeed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	results := FetchAll(context.Background(), srv.Client(), []Source{{Name: "Bad", URL: srv.URL}})
	if n := len(results[0].Items); n != 0 {
		t.Fatalf("got %d items, want 0 from a failing feed", n)
	}
	// The failure must be reported rather than swallowed — feed health is
	// built from it.
	if len(results) != 1 || results[0].Err == nil {
		t.Fatal("expected a Result carrying the fetch error")
	}
	if results[0].Source.Name != "Bad" {
		t.Errorf("result source = %q, want Bad", results[0].Source.Name)
	}
}

func TestFetchAllWarnsWithRedactedQueryCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Close()

	var logs bytes.Buffer
	ctx := zerolog.New(&logs).Level(zerolog.WarnLevel).WithContext(t.Context())
	redactedURL := srv.URL + "/feed"
	results := FetchAll(ctx, srv.Client(), []Source{
		{Name: "Bad", URL: redactedURL + "?token=synthetic-secret"},
	})
	if len(results) != 1 || results[0].Err == nil {
		t.Fatalf("results = %+v, want one failure", results)
	}
	if strings.Contains(logs.String(), "synthetic-secret") ||
		strings.Contains(logs.String(), "synthetic-expected") {
		t.Fatalf("warning log leaked a query credential: %s", logs.String())
	}
	if !strings.Contains(logs.String(), "token=REDACTED") ||
		!strings.Contains(logs.String(), redactedURL) {
		t.Fatalf("warning log lacks the redacted URL: %s", logs.String())
	}
}

func TestNewClientContinuesAuthenticatedFeedRetrieval(t *testing.T) {
	t.Setenv(httpclient.AllowPrivateEnv, "1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" && r.URL.Query().Get("token") != "synthetic-query" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.URL.Path == "/basic" {
			user, pass, ok := r.BasicAuth()
			if !ok || user != "synthetic-user" || pass != "synthetic-password" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(sampleRSS))
	}))
	defer srv.Close()

	client := NewClient("test")
	results := FetchAll(context.Background(), client, []Source{
		{Name: "Query", URL: srv.URL + "/token?token=synthetic-query"},
		{
			Name: "Basic",
			URL:  strings.Replace(srv.URL+"/basic", "http://", "http://synthetic-user:synthetic-password@", 1),
		},
	})
	for _, result := range results {
		if result.Err != nil {
			t.Fatalf("%s fetch error: %v", result.Source.Name, result.Err)
		}
		if len(result.Items) != 2 {
			t.Fatalf("%s items = %d, want 2", result.Source.Name, len(result.Items))
		}
	}
}

func TestFetchAllReturnsResultsInSourceOrder(t *testing.T) {
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(sampleRSS))
	}))
	defer good.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer bad.Close()

	// Fetches run concurrently; results must still come back positionally so
	// a caller can pair them with the sources it passed in.
	sources := []Source{{Name: "A", URL: bad.URL}, {Name: "B", URL: good.URL}, {Name: "C", URL: bad.URL}}
	results := FetchAll(context.Background(), good.Client(), sources)
	if len(results) != 3 {
		t.Fatalf("got %d results, want 3", len(results))
	}
	for i, want := range []string{"A", "B", "C"} {
		if results[i].Source.Name != want {
			t.Errorf("results[%d].Source.Name = %q, want %q", i, results[i].Source.Name, want)
		}
	}
	if results[1].Err != nil {
		t.Errorf("B should have succeeded: %v", results[1].Err)
	}
	if results[0].Err == nil || results[2].Err == nil {
		t.Error("A and C should have failed")
	}
}

func TestFetchAllRefusesLoopbackByDefault(t *testing.T) {
	t.Setenv(httpclient.AllowPrivateEnv, "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(sampleRSS))
	}))
	defer srv.Close()

	for _, client := range []*http.Client{nil, NewClient("1.2.3")} {
		res := FetchAll(context.Background(), client, []Source{{Name: "Local", URL: srv.URL}})[0]
		if !errors.Is(res.Err, httpclient.ErrBlockedAddress) {
			t.Errorf("err = %v, want ErrBlockedAddress", res.Err)
		}
	}
}

// The over-cap path runs against a test-scoped cap, so the check needs
// kilobytes instead of a 16 MiB body inside the fetch timeout.
func TestFetchAllRejectsOversizedBody(t *testing.T) {
	const maxFeed = 64 << 10
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<?xml version="1.0"?><rss version="2.0"><channel><title>Big</title><description>`))
		chunk := []byte(strings.Repeat("x", 4<<10))
		for range maxFeed/len(chunk) + 1 {
			_, _ = w.Write(chunk)
		}
		_, _ = w.Write([]byte(`</description></channel></rss>`))
	}))
	defer srv.Close()

	res := fetchAll(context.Background(), srv.Client(), []Source{{Name: "Big", URL: srv.URL}}, maxFeed)[0]
	if !errors.Is(res.Err, httpclient.ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", res.Err)
	}
	if len(res.Items) != 0 {
		t.Errorf("got %d items from an oversized feed", len(res.Items))
	}
}

func TestNewClientSendsUserAgentAndHonoursOptIn(t *testing.T) {
	t.Setenv(httpclient.AllowPrivateEnv, "1")
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("User-Agent")
		_, _ = w.Write([]byte(sampleRSS))
	}))
	defer srv.Close()

	res := FetchAll(context.Background(), NewClient("1.2.3"), []Source{{Name: "UA", URL: srv.URL}})[0]
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if want := "rabbithole/1.2.3 (+https://github.com/DanielBlei/rabbithole)"; got != want {
		t.Errorf("User-Agent = %q, want %q", got, want)
	}
}

func TestMakeIDStable(t *testing.T) {
	a := makeID("guid-1", "https://x.com/a")
	b := makeID("guid-1", "https://x.com/different")
	if a != b {
		t.Error("ID should be derived from GUID when present")
	}
	c := makeID("", "https://x.com/a")
	if c == a {
		t.Error("link-derived ID should differ from guid-derived ID")
	}
}

func TestParseFeedLinkLessItemsGetDistinctFallbackIDs(t *testing.T) {
	const rss = `<?xml version="1.0"?>
<rss version="2.0"><channel><title>Linkless</title>
<item><title>One</title><description>first</description></item>
<item><title>Two</title><description>second</description></item>
<item><title>Three</title><description>third</description></item>
</channel></rss>`
	items, _, err := ParseFeed(Source{ID: "feed-1", Name: "Linkless"}, strings.NewReader(rss))
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		if item.ID == "" || item.ID == makeID("", "") {
			t.Fatalf("item %q has non-fallback identity %q", item.Title, item.ID)
		}
		if seen[item.ID] {
			t.Fatalf("duplicate fallback ID for %q", item.Title)
		}
		seen[item.ID] = true
	}
	if len(items) != 3 {
		t.Fatalf("items = %d, want 3", len(items))
	}
}

// ParseFeed builds the same items, in the same way, as a fetch of the document.
func TestParseFeedMatchesFetchOne(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(sampleRSS))
	}))
	defer srv.Close()

	src := Source{Name: "Test", URL: srv.URL, Tags: []string{"a"}}
	want, wantSite, _, err := fetchOne(context.Background(), newParser(srv.Client(), MaxFeedBytes), src)
	if err != nil {
		t.Fatalf("fetchOne: %v", err)
	}
	got, gotSite, err := ParseFeed(src, strings.NewReader(sampleRSS))
	if err != nil {
		t.Fatalf("ParseFeed: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseFeed items = %+v, want %+v", got, want)
	}
	if gotSite != wantSite {
		t.Errorf("site = %q, want %q", gotSite, wantSite)
	}
	if _, _, err := ParseFeed(src, strings.NewReader("not a feed")); err == nil {
		t.Error("ParseFeed accepted a document that is not a feed")
	}
}

func TestItemsFromFeedTreatsWhitespaceOnlyIdentityAsAbsent(t *testing.T) {
	const rss = `<?xml version="1.0"?>
<rss version="2.0"><channel><title>Whitespace</title>
<item><title>One</title><guid isPermaLink="false"><![CDATA[   ]]></guid><description>first</description></item>
<item><title>Two</title><link><![CDATA[  ]]></link><description>second</description></item>
<item><title>Three</title><guid isPermaLink="false">urn:keep me</guid><description>third</description></item>
</channel></rss>`
	items, _, skipped, err := ParseFeedWithStats(Source{ID: "feed-1", Name: "Whitespace"}, strings.NewReader(rss))
	if err != nil {
		t.Fatal(err)
	}
	if skipped != 0 || len(items) != 3 {
		t.Fatalf("items = %d skipped = %d, want 3 and 0", len(items), skipped)
	}
	if items[0].GUID != "" || items[0].Link != "" {
		t.Fatalf("whitespace GUID survived: %+v", items[0])
	}
	if items[1].GUID != "" || items[1].Link != "" {
		t.Fatalf("whitespace link survived: %+v", items[1])
	}
	if items[0].ID == items[1].ID {
		t.Fatalf("whitespace-only identities collided: %q", items[0].ID)
	}
	if items[2].GUID != "urn:keep me" {
		t.Fatalf("usable GUID bytes changed: %q", items[2].GUID)
	}
}

func TestParseFeedFallbackHashesSummaryBeyondLimit(t *testing.T) {
	head := strings.Repeat("a", summaryLimit)
	const rss = `<?xml version="1.0"?>
<rss version="2.0"><channel><title>Long</title>
<item><title>Same</title><description>%s one</description></item>
<item><title>Same</title><description>%s two</description></item>
</channel></rss>`
	items, _, skipped, err := ParseFeedWithStats(
		Source{ID: "feed-1", Name: "Long"},
		strings.NewReader(fmt.Sprintf(rss, head, head)),
	)
	if err != nil {
		t.Fatal(err)
	}
	if skipped != 0 || len(items) != 2 {
		t.Fatalf("items = %d skipped = %d, want 2 and 0", len(items), skipped)
	}
	if items[0].ID == items[1].ID {
		t.Fatalf("fallback IDs collided for summaries differing after the limit: %q", items[0].ID)
	}
	if items[0].Summary != items[1].Summary {
		t.Fatalf("stored summaries should be truncated identically: %q vs %q", items[0].Summary, items[1].Summary)
	}
}

func TestParseFeedWithStatsReportsSkippedIdentity(t *testing.T) {
	const rss = `<?xml version="1.0"?>
<rss version="2.0"><channel><title>Empty</title>
<item></item>
</channel></rss>`
	items, _, skipped, err := ParseFeedWithStats(Source{ID: "feed-1", Name: "Empty"}, strings.NewReader(rss))
	if err != nil {
		t.Fatalf("ParseFeedWithStats: %v", err)
	}
	if len(items) != 0 || skipped != 1 {
		t.Fatalf("items = %d skipped = %d, want 0 and 1", len(items), skipped)
	}
	plain, _, err := ParseFeed(Source{ID: "feed-1", Name: "Empty"}, strings.NewReader(rss))
	if err != nil || len(plain) != 0 {
		t.Fatalf("ParseFeed = %d items, err %v; want none", len(plain), err)
	}
}
