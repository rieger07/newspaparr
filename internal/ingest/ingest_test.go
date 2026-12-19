package ingest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/newspaparr/newspaparr/internal/db"
)

func openIngestTestDB(t *testing.T) (*db.DB, db.Source, db.Feed) {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "ingest.db"))
	if err != nil {
		t.Fatalf("db.Open error: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })

	src, err := d.UpsertSource(ctx, db.Source{
		DisplayName: "Local Test News",
		Domain:      "127.0.0.1",
		DefaultLean: "center",
	})
	if err != nil {
		t.Fatalf("UpsertSource error: %v", err)
	}
	feed, err := d.CreateFeed(ctx, db.Feed{
		SourceID:            src.ID,
		Name:                "Top Stories",
		URL:                 "http://127.0.0.1/placeholder.xml",
		Category:            "world",
		PollIntervalSeconds: 600,
		Enabled:             true,
	})
	if err != nil {
		t.Fatalf("CreateFeed error: %v", err)
	}
	return d, src, feed
}

func TestSSRFProtection(t *testing.T) {
	for _, bad := range []string{
		"file:///etc/passwd",
		"ftp://example.com/feed.xml",
		"javascript:alert(1)",
		"",
		"http:///no-host",
	} {
		if err := ValidateURLScheme(bad); err == nil {
			t.Errorf("ValidateURLScheme(%q) expected error, got nil", bad)
		}
	}
	for _, good := range []string{
		"http://example.com/rss.xml",
		"https://news.example.org/atom.xml",
	} {
		if err := ValidateURLScheme(good); err != nil {
			t.Errorf("ValidateURLScheme(%q) unexpected error: %v", good, err)
		}
	}

	blockedTargets := []string{
		"127.0.0.1",
		"169.254.169.254",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.1.1",
		"100.64.0.1",
		"0.0.0.1",
		"224.0.0.1",
		"::1",
		"fc00::1",
		"fe80::1",
		"::ffff:127.0.0.1",
		"::ffff:169.254.169.254",
		"::ffff:10.0.0.1",
	}
	for _, raw := range blockedTargets {
		addr := netip.MustParseAddr(raw)
		if !isBlockedAddr(addr, nil) {
			t.Errorf("expected %s to be blocked with empty allowPrivate", raw)
		}
	}

	// Public IP should be allowed.
	if isBlockedAddr(netip.MustParseAddr("93.184.216.34"), nil) {
		t.Error("expected public IP 93.184.216.34 to be allowed")
	}

	// Allowlist should permit matching IP while continuing to block others.
	allow10 := normalizePrefixes([]netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")})
	if isBlockedAddr(netip.MustParseAddr("10.0.0.1"), allow10) {
		t.Error("expected 10.0.0.1 to be allowed when 10.0.0.0/8 is allowlisted")
	}
	if !isBlockedAddr(netip.MustParseAddr("169.254.169.254"), allow10) {
		t.Error("expected 169.254.169.254 to remain blocked")
	}

	// Full HTTP client check against httptest.NewServer (127.0.0.1).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect-file" {
			http.Redirect(w, r, "file:///etc/passwd", http.StatusFound)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/hop/") {
			var n int
			_, _ = fmt.Sscanf(r.URL.Path, "/hop/%d", &n)
			if n < 7 {
				http.Redirect(w, r, fmt.Sprintf("/hop/%d", n+1), http.StatusFound)
				return
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	strictClient := NewSafeHTTPClient(5*time.Second, nil)
	if _, err := strictClient.Get(srv.URL); err == nil {
		t.Fatal("expected strict safe client to block httptest server on 127.0.0.1")
	}
	if _, err := strictClient.Get("file:///etc/passwd"); err == nil {
		t.Fatal("expected strict safe client to block file:// scheme")
	}

	allowLoopback := []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}
	testClient := NewSafeHTTPClient(5*time.Second, allowLoopback)
	resp, err := testClient.Get(srv.URL)
	if err != nil {
		t.Fatalf("expected loopback-allowlisted client to succeed, got: %v", err)
	}
	_ = resp.Body.Close()

	if _, err := testClient.Get(srv.URL + "/redirect-file"); err == nil {
		t.Fatal("expected redirect to file:// to be blocked")
	}
	if _, err := testClient.Get(srv.URL + "/hop/0"); err == nil {
		t.Fatal("expected >5 redirects to be blocked")
	}
}

func TestRateLimiterAndBackoff(t *testing.T) {
	limiter := NewDomainLimiter()
	limiter.SetDomainLimit("www.Example.COM", 600, 1)

	ctx := context.Background()
	if err := limiter.Wait(ctx, "example.com:443"); err != nil {
		t.Fatalf("first Wait error: %v", err)
	}

	cancelCtx, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	if err := limiter.Wait(cancelCtx, "EXAMPLE.COM"); err == nil {
		t.Fatal("expected second immediate Wait on burst=1 limiter to hit deadline")
	}

	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	if got := ComputeBackoff(1, "120", 10*time.Minute, now); got != 120*time.Second {
		t.Errorf("numeric Retry-After = %v, want 120s", got)
	}
	if got := ComputeBackoff(1, "999999", 10*time.Minute, now); got != 6*time.Hour {
		t.Errorf("capped numeric Retry-After = %v, want 6h", got)
	}
	httpDate := now.Add(90 * time.Second).Format(http.TimeFormat)
	if got := ComputeBackoff(1, httpDate, 10*time.Minute, now); got != 90*time.Second {
		t.Errorf("HTTP-date Retry-After = %v, want 90s", got)
	}
	if got := ComputeBackoff(1, "", 10*time.Minute, now); got != 20*time.Minute {
		t.Errorf("exp backoff failure 1 = %v, want 20m", got)
	}
	if got := ComputeBackoff(2, "", 10*time.Minute, now); got != 40*time.Minute {
		t.Errorf("exp backoff failure 2 = %v, want 40m", got)
	}
	if got := ComputeBackoff(20, "", 10*time.Minute, now); got != 6*time.Hour {
		t.Errorf("exp backoff cap = %v, want 6h", got)
	}
}

func TestCanonicalizeURLAndSlugTokens(t *testing.T) {
	raw := "HTTPS://Example.COM:443/2026/12/18/Central-Bank_Raises-Rates.html?z=last&utm_source=rss&utm_medium=email&fbclid=abc&gclid=xyz&ref=home&mc_cid=11&mc_eid=22&smid=tw&a=2&a=1&custom_track=9#section-2"
	gotURL, gotSlug, err := CanonicalizeURL(raw, []string{"smid", "custom_*"})
	if err != nil {
		t.Fatalf("CanonicalizeURL error: %v", err)
	}
	wantURL := "https://example.com/2026/12/18/Central-Bank_Raises-Rates.html?a=1&a=2&z=last"
	if gotURL != wantURL {
		t.Errorf("canonical = %q, want %q", gotURL, wantURL)
	}
	wantSlug := "central bank raises rates"
	if gotSlug != wantSlug {
		t.Errorf("slugTokens = %q, want %q", gotSlug, wantSlug)
	}

	if _, _, err := CanonicalizeURL("file:///tmp/a", nil); err == nil {
		t.Fatal("expected error for file:// scheme")
	}
}

func TestOPMLRoundTrip(t *testing.T) {
	input := `<?xml version="1.0" encoding="UTF-8"?>
<opml version="2.0">
  <head><title>My Feeds</title></head>
  <body>
    <outline text="Root Feed" title="Root Feed" type="rss" xmlUrl="https://example.com/root.xml" htmlUrl="https://example.com/"/>
    <outline text="World" title="World">
      <outline text="AP Top" title="AP Top" type="rss" xmlUrl="https://apnews.com/rss" htmlUrl="https://apnews.com"/>
      <outline text="Europe" title="Europe">
        <outline text="Euro News" title="Euro News" type="rss" xmlUrl="https://euro.example.org/feed.xml" htmlUrl="https://euro.example.org"/>
      </outline>
    </outline>
  </body>
</opml>`

	parsed, err := ParseOPML(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseOPML error: %v", err)
	}
	want := []OPMLFeed{
		{Title: "Root Feed", XMLURL: "https://example.com/root.xml", HTMLURL: "https://example.com/", Category: ""},
		{Title: "AP Top", XMLURL: "https://apnews.com/rss", HTMLURL: "https://apnews.com", Category: "World"},
		{Title: "Euro News", XMLURL: "https://euro.example.org/feed.xml", HTMLURL: "https://euro.example.org", Category: "World/Europe"},
	}
	if !reflect.DeepEqual(parsed, want) {
		t.Fatalf("parsed OPML = %+v, want %+v", parsed, want)
	}

	exported, err := ExportOPML("My Feeds", parsed)
	if err != nil {
		t.Fatalf("ExportOPML error: %v", err)
	}
	roundTrip, err := ParseOPML(bytes.NewReader(exported))
	if err != nil {
		t.Fatalf("ParseOPML(exported) error: %v", err)
	}
	if !reflect.DeepEqual(roundTrip, want) {
		t.Fatalf("round-trip OPML = %+v, want %+v\nexported:\n%s", roundTrip, want, string(exported))
	}
}

func TestFetcherPollFeedLifecycle(t *testing.T) {
	ctx := context.Background()
	d, _, feed := openIngestTestDB(t)

	var (
		mode        atomic.Int32 // 0=200 initial, 1=304, 2=200 duplicate with tracking params, 3=429
		gotINM      atomic.Value
		gotIMS      atomic.Value
	)
	const (
		etagValue    = `"v1-etag"`
		lastModValue = "Fri, 18 Dec 2026 12:00:00 GMT"
	)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotINM.Store(r.Header.Get("If-None-Match"))
		gotIMS.Store(r.Header.Get("If-Modified-Since"))

		switch mode.Load() {
		case 0:
			w.Header().Set("Content-Type", "application/rss+xml")
			w.Header().Set("ETag", etagValue)
			w.Header().Set("Last-Modified", lastModValue)
			fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel>
  <title>Test Feed</title>
  <link>%s</link>
  <item>
    <title>Central Bank Holds Rates</title>
    <link>%s/2026/12/central-bank-holds-rates?utm_source=rss&amp;fbclid=123</link>
    <guid>item-1</guid>
    <description><![CDATA[<p>Officials cited <b>cooling</b> inflation.</p><script>bad()</script><p>Markets rallied.</p>]]></description>
    <pubDate>Fri, 18 Dec 2026 11:00:00 GMT</pubDate>
  </item>
</channel></rss>`, srv.URL, srv.URL)
		case 1:
			w.WriteHeader(http.StatusNotModified)
		case 2:
			w.Header().Set("Content-Type", "application/rss+xml")
			fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel>
  <title>Test Feed</title>
  <link>%s</link>
  <item>
    <title>Central Bank Holds Rates</title>
    <link>%s/2026/12/central-bank-holds-rates?utm_source=newsletter&amp;gclid=456</link>
    <guid>item-1</guid>
    <description>Duplicate entry with different tracking params.</description>
    <pubDate>Fri, 18 Dec 2026 11:00:00 GMT</pubDate>
  </item>
</channel></rss>`, srv.URL, srv.URL)
		case 3:
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer srv.Close()

	// Update feed URL to point at httptest server.
	if _, err := d.Write.ExecContext(ctx, `UPDATE feeds SET url = ? WHERE id = ?`, srv.URL+"/rss.xml", feed.ID); err != nil {
		t.Fatalf("update feed url: %v", err)
	}
	feed, err := d.GetFeed(ctx, feed.ID)
	if err != nil {
		t.Fatalf("GetFeed error: %v", err)
	}

	fixedNow := time.Date(2026, 12, 18, 12, 30, 0, 0, time.UTC)
	client := NewSafeHTTPClient(5*time.Second, []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")})
	limiter := NewDomainLimiter()
	limiter.SetDomainLimit("127.0.0.1", 600, 10)
	fetcher := NewFetcher(d, client, limiter, "NewspaparrTest/1.0")
	fetcher.now = func() time.Time { return fixedNow }

	// 1. 200 OK ingestion.
	out1, err := fetcher.PollFeed(ctx, feed)
	if err != nil {
		t.Fatalf("PollFeed(200) error: %v", err)
	}
	if out1.HTTPStatus != 200 || out1.NotModified || out1.ItemsSeen != 1 || out1.ItemsInserted != 1 {
		t.Fatalf("unexpected outcome1: %+v", out1)
	}

	articles, err := d.ListRecentArticles(ctx, 10)
	if err != nil || len(articles) != 1 {
		t.Fatalf("ListRecentArticles got %d, err=%v", len(articles), err)
	}
	art := articles[0]
	wantURL := srv.URL + "/2026/12/central-bank-holds-rates"
	if art.CanonicalURL != wantURL {
		t.Errorf("canonical_url = %q, want %q", art.CanonicalURL, wantURL)
	}
	if art.URLSlugTokens != "central bank holds rates" {
		t.Errorf("url_slug_tokens = %q, want %q", art.URLSlugTokens, "central bank holds rates")
	}
	wantLead := "Officials cited cooling inflation. Markets rallied."
	if art.LeadText != wantLead {
		t.Errorf("lead_text = %q, want %q", art.LeadText, wantLead)
	}
	wantSum := sha256.Sum256([]byte(art.Headline + "\n" + wantLead))
	if art.ContentSHA256 != hex.EncodeToString(wantSum[:]) {
		t.Errorf("content_sha256 = %q, want %q", art.ContentSHA256, hex.EncodeToString(wantSum[:]))
	}

	feed, err = d.GetFeed(ctx, feed.ID)
	if err != nil {
		t.Fatalf("GetFeed after 200 error: %v", err)
	}
	if feed.ETag == nil || *feed.ETag != etagValue {
		t.Fatalf("stored ETag = %v, want %q", feed.ETag, etagValue)
	}
	if feed.LastModified == nil || *feed.LastModified != lastModValue {
		t.Fatalf("stored LastModified = %v, want %q", feed.LastModified, lastModValue)
	}

	// 2. 304 Not Modified preserves ETag and Last-Modified.
	mode.Store(1)
	fixedNow = fixedNow.Add(15 * time.Minute)
	out2, err := fetcher.PollFeed(ctx, feed)
	if err != nil {
		t.Fatalf("PollFeed(304) error: %v", err)
	}
	if out2.HTTPStatus != 304 || !out2.NotModified || out2.ItemsInserted != 0 {
		t.Fatalf("unexpected outcome2: %+v", out2)
	}
	if gotINM.Load() != etagValue || gotIMS.Load() != lastModValue {
		t.Fatalf("conditional headers sent: INM=%v IMS=%v", gotINM.Load(), gotIMS.Load())
	}
	feed, err = d.GetFeed(ctx, feed.ID)
	if err != nil {
		t.Fatalf("GetFeed after 304 error: %v", err)
	}
	if feed.ETag == nil || *feed.ETag != etagValue || feed.LastModified == nil || *feed.LastModified != lastModValue {
		t.Fatalf("304 cleared caching headers: etag=%v lastMod=%v", feed.ETag, feed.LastModified)
	}

	// 3. Duplicate suppression on 200 OK with different tracking params.
	mode.Store(2)
	fixedNow = fixedNow.Add(15 * time.Minute)
	out3, err := fetcher.PollFeed(ctx, feed)
	if err != nil {
		t.Fatalf("PollFeed(dup) error: %v", err)
	}
	if out3.ItemsSeen != 1 || out3.ItemsInserted != 0 {
		t.Fatalf("expected duplicate suppressed, got %+v", out3)
	}

	// 4. 429 + Retry-After backoff.
	mode.Store(3)
	fixedNow = fixedNow.Add(15 * time.Minute)
	out4, err := fetcher.PollFeed(ctx, feed)
	if err == nil {
		t.Fatal("expected error on HTTP 429")
	}
	if out4.HTTPStatus != 429 || out4.Error == "" {
		t.Fatalf("unexpected outcome4: %+v", out4)
	}
	feed, err = d.GetFeed(ctx, feed.ID)
	if err != nil {
		t.Fatalf("GetFeed after 429 error: %v", err)
	}
	if feed.ConsecutiveFailures != 1 {
		t.Errorf("consecutive_failures = %d, want 1", feed.ConsecutiveFailures)
	}
	if feed.LastHTTPStatus == nil || *feed.LastHTTPStatus != 429 {
		t.Errorf("last_http_status = %v, want 429", feed.LastHTTPStatus)
	}
	wantNextPoll := fixedNow.Add(120 * time.Second).Unix()
	if feed.NextPollAt != wantNextPoll {
		t.Errorf("next_poll_at = %d, want %d", feed.NextPollAt, wantNextPoll)
	}
	if feed.LastError == nil || *feed.LastError == "" {
		t.Error("expected last_error to be populated")
	}
}

func TestSchedulerRunPollsDueFeedsAndStopsCleanly(t *testing.T) {
	ctx := context.Background()
	d, _, feed := openIngestTestDB(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><rss version="2.0"><channel><title>S</title><item><title>Scheduled Story</title><link>http://127.0.0.1/scheduled-story</link></item></channel></rss>`)
	}))
	defer srv.Close()

	if _, err := d.Write.ExecContext(ctx, `UPDATE feeds SET url = ?, next_poll_at = ? WHERE id = ?`, srv.URL, time.Now().UTC().Unix()-10, feed.ID); err != nil {
		t.Fatalf("update feed: %v", err)
	}

	client := NewSafeHTTPClient(5*time.Second, []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")})
	limiter := NewDomainLimiter()
	limiter.SetDomainLimit("127.0.0.1", 600, 10)
	fetcher := NewFetcher(d, client, limiter, "NewspaparrTest/1.0")

	var (
		mu     sync.Mutex
		events []PollOutcome
	)
	schedCtx, cancel := context.WithCancel(ctx)
	sched := NewScheduler(d, fetcher, 20*time.Millisecond, 2, func(eventType string, payload any) {
		if eventType != "feed.polled" {
			return
		}
		out, ok := payload.(PollOutcome)
		if !ok {
			return
		}
		mu.Lock()
		events = append(events, out)
		mu.Unlock()
		cancel()
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		sched.Run(schedCtx)
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("scheduler did not shut down after context cancellation")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 1 || events[0].FeedID != feed.ID || events[0].ItemsInserted != 1 {
		t.Fatalf("unexpected scheduler events: %+v", events)
	}
}

func TestFetcherOnArticleInsertedHook(t *testing.T) {
	ctx := context.Background()
	d, _, feed := openIngestTestDB(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = fmt.Fprint(w, `<?xml version="1.0"?><rss version="2.0"><channel><title>Hook Feed</title><item><title>Hook Story</title><link>http://127.0.0.1/hook-story</link><guid>hook-1</guid></item></channel></rss>`)
	}))
	defer srv.Close()

	if _, err := d.Write.ExecContext(ctx, `UPDATE feeds SET url = ? WHERE id = ?`, srv.URL, feed.ID); err != nil {
		t.Fatalf("update feed: %v", err)
	}
	feed, _ = d.GetFeed(ctx, feed.ID)

	client := NewSafeHTTPClient(5*time.Second, []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")})
	limiter := NewDomainLimiter()
	limiter.SetDomainLimit("127.0.0.1", 600, 10)
	fetcher := NewFetcher(d, client, limiter, "NewspaparrTest/1.0")

	var hooked []string
	fetcher.SetOnArticleInserted(func(_ context.Context, a db.Article) {
		hooked = append(hooked, a.ID)
	})

	if _, err := fetcher.PollFeed(ctx, feed); err != nil {
		t.Fatalf("first PollFeed error: %v", err)
	}
	// Polling the identical feed again must not re-fire the hook.
	if _, err := fetcher.PollFeed(ctx, feed); err != nil {
		t.Fatalf("second PollFeed error: %v", err)
	}
	if len(hooked) != 1 || hooked[0] == "" {
		t.Fatalf("expected hook called once with non-empty ID, got %v", hooked)
	}
}
