package archive_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/newspaparr/newspaparr/internal/adapter"
	"github.com/newspaparr/newspaparr/internal/archive"
	"github.com/newspaparr/newspaparr/internal/db"
	"github.com/newspaparr/newspaparr/internal/ingest"
	"github.com/newspaparr/newspaparr/internal/vault"
)

func TestExtractFromHTML_MetadataSelectorsAndXSS(t *testing.T) {
	rawHTML := `<!doctype html>
<html>
<head>
  <title>Ignored Document Title</title>
  <meta property="og:title" content="OG Fallback Title">
  <meta property="og:description" content="OG summary lead.">
  <meta property="article:published_time" content="2026-03-15T12:30:00Z">
  <meta property="og:image" content="/images/hero.png">
  <script type="application/ld+json">
  {
    "@context": "https://schema.org",
    "@graph": [
      {
        "@type": "NewsArticle",
        "headline": "JSON-LD Headline",
        "description": "Structured summary from JSON-LD.",
        "datePublished": "2026-03-15T14:00:00Z",
        "author": [{"@type": "Person", "name": "Jane Reporter"}],
        "image": {"@type": "ImageObject", "url": "https://news.example.com/assets/lead.jpg"}
      }
    ]
  }
  </script>
  <style>.hidden { display: none; }</style>
</head>
<body>
  <nav><a href="/">Home</a></nav>
  <header><h1>Site Banner</h1></header>
  <main>
    <article>
      <div class="ad-slot">Buy now</div>
      <div id="promo-box">Subscribe today</div>
      <div data-testid="inline-message">Inline promo</div>
      <span class="noise">Span noise</span>
      <p data-ad="true">Attr noise paragraph</p>
      <section name="articleBody">
        <h2>Section One</h2>
        <p onclick="alert(1)">First real paragraph with <a href="javascript:alert(2)">bad link</a>.</p>
        <p>Second paragraph.</p>
        <blockquote>Quoted statement.</blockquote>
        <ul>
          <li>First item</li>
          <li>Second item</li>
        </ul>
        <pre><code>fmt.Println("hi")</code></pre>
        <img src="/pic.png" alt="Sample" onerror="alert(3)">
        <img src="/pic.png" alt="Duplicate">
        <img src="javascript:alert(4)" alt="Bad JS">
        <img src="data:image/svg+xml,<svg></svg>" alt="Bad Data">
        <script>alert('xss')</script>
        <iframe src="https://evil.example/frame"></iframe>
        <svg><script>alert(5)</script></svg>
      </section>
    </article>
  </main>
  <aside>Related links</aside>
  <footer>Copyright</footer>
</body>
</html>`

	sel := &adapter.ManifestSelectors{
		Body: []string{"section[name='articleBody']", "article"},
		Remove: []string{
			".ad-slot",
			"#promo-box",
			"[data-testid='inline-message']",
			"span.noise",
			"p[data-ad='true']",
		},
	}

	got := archive.ExtractFromHTML(rawHTML, "https://news.example.com/2026/story", sel)

	if got.Title != "JSON-LD Headline" {
		t.Fatalf("Title = %q, want %q", got.Title, "JSON-LD Headline")
	}
	if got.Byline != "Jane Reporter" {
		t.Fatalf("Byline = %q, want %q", got.Byline, "Jane Reporter")
	}
	if got.PublishedAt != "2026-03-15T14:00:00Z" {
		t.Fatalf("PublishedAt = %q, want %q", got.PublishedAt, "2026-03-15T14:00:00Z")
	}
	if got.Lead != "Structured summary from JSON-LD." {
		t.Fatalf("Lead = %q, want %q", got.Lead, "Structured summary from JSON-LD.")
	}

	for _, forbidden := range []string{"<script", "onerror", "onclick", "javascript:", "data:image", "<iframe", "<svg", "ad-slot", "Buy now", "Subscribe today", "Inline promo", "Span noise", "Attr noise"} {
		if strings.Contains(strings.ToLower(got.CleanHTML), strings.ToLower(forbidden)) {
			t.Errorf("CleanHTML leaked forbidden substring %q:\n%s", forbidden, got.CleanHTML)
		}
	}
	for _, want := range []string{"<h2>Section One</h2>", "<p>First real paragraph with bad link.</p>", "<blockquote>Quoted statement.</blockquote>", "<li>First item</li>", "<pre><code>fmt.Println(&#34;hi&#34;)</code></pre>"} {
		if !strings.Contains(got.CleanHTML, want) {
			t.Errorf("CleanHTML missing %q:\n%s", want, got.CleanHTML)
		}
	}

	wantImgs := []string{
		"https://news.example.com/pic.png",
		"https://news.example.com/assets/lead.jpg",
		"https://news.example.com/images/hero.png",
	}
	if len(got.ImageURLs) != len(wantImgs) {
		t.Fatalf("ImageURLs = %v, want %v", got.ImageURLs, wantImgs)
	}
	for i := range wantImgs {
		if got.ImageURLs[i] != wantImgs[i] {
			t.Errorf("ImageURLs[%d] = %q, want %q", i, got.ImageURLs[i], wantImgs[i])
		}
	}
}

func TestExtractFromHTML_OpenGraphFallbackAndReadabilityDensity(t *testing.T) {
	rawHTML := `<!doctype html>
<html>
<head>
  <meta property="og:title" content="OG Only Headline">
  <meta property="og:description" content="OG description here.">
  <meta property="article:published_time" content="2026-04-01T08:00:00Z">
  <meta property="og:image" content="https://example.org/og.png">
</head>
<body>
  <div class="sidebar-links">
    <p><a href="/1">Link one text repeated for link density test</a></p>
    <p><a href="/2">Link two text repeated for link density test</a></p>
    <p><a href="/3">Link three text repeated for link density test</a></p>
  </div>
  <div class="story-content">
    <p>Analysts reported steady economic growth across regional manufacturing hubs, citing stronger export demand, improved shipping capacity, and lower energy costs.</p>
    <p>Local officials noted that municipal infrastructure projects remain on schedule, with new rail upgrades, water mains, and transit hubs opening later this year.</p>
    <p>Independent auditors verified the quarterly disclosures and confirmed compliance with reporting standards, giving investors clearer visibility into capital plans.</p>
  </div>
</body>
</html>`

	got := archive.ExtractFromHTML(rawHTML, "https://example.org/article", nil)
	if got.Title != "OG Only Headline" {
		t.Errorf("Title = %q, want %q", got.Title, "OG Only Headline")
	}
	if got.Lead != "OG description here." {
		t.Errorf("Lead = %q, want %q", got.Lead, "OG description here.")
	}
	if got.PublishedAt != "2026-04-01T08:00:00Z" {
		t.Errorf("PublishedAt = %q, want %q", got.PublishedAt, "2026-04-01T08:00:00Z")
	}
	if !strings.Contains(got.PlainText, "steady economic growth") {
		t.Errorf("PlainText missed main container content: %q", got.PlainText)
	}
	if strings.Contains(got.PlainText, "Link one text") {
		t.Errorf("PlainText wrongly selected link-heavy sidebar: %q", got.PlainText)
	}
	if len(got.ImageURLs) != 1 || got.ImageURLs[0] != "https://example.org/og.png" {
		t.Errorf("ImageURLs = %v, want [https://example.org/og.png]", got.ImageURLs)
	}
}

func TestExtractFromHTML_RemoveRulesAllForms(t *testing.T) {
	rawHTML := `<html><body><article>
		<p>Keep me.</p>
		<mark>tag rule</mark>
		<div class="drop-me">class rule</div>
		<div id="drop-id">id rule</div>
		<div data-kind="junk">attr rule</div>
		<section class="drop-sec">tag class rule</section>
		<div data-slot="ad">tag attr rule</div>
	</article></body></html>`

	sel := &adapter.ManifestSelectors{
		Body:   []string{"article"},
		Remove: []string{"mark", ".drop-me", "#drop-id", "[data-kind='junk']", "section.drop-sec", "div[data-slot='ad']"},
	}

	got := archive.ExtractFromHTML(rawHTML, "https://example.org/post", sel)
	if got.PlainText != "Keep me." {
		t.Fatalf("PlainText = %q, want %q", got.PlainText, "Keep me.")
	}
}

func TestRenderMarkdownAndTypstEscaping(t *testing.T) {
	fact := 0.88
	meta := archive.ArchiveMetadata{
		Title:         `Special: "Quotes" & #Tags`,
		SourceName:    "Example Press",
		Domain:        "example.com",
		Author:        "Alex Writer",
		CanonicalURL:  "https://example.com/story",
		PublishedAt:   "2026-05-01T10:00:00Z",
		ArchivedAt:    "2026-05-01T11:00:00Z",
		ClusterID:     "cluster-123",
		Lean:          "center",
		Factuality:    &fact,
		Ownership:     "Independent Trust",
		ContentSHA256: "abc123",
	}
	blocks := []archive.ContentBlock{
		{Kind: "h2", Text: "Overview"},
		{Kind: "p", Text: "Body with *stars* and $100."},
		{Kind: "img", URL: "https://example.com/img.png", Alt: "Chart [1]"},
	}
	localImgs := map[string]string{"https://example.com/img.png": "img-01.png"}

	md := archive.RenderMarkdown(meta, blocks, localImgs)
	for _, want := range []string{
		"---\n",
		`title: "Special: \"Quotes\" & #Tags"`,
		`source: "Example Press"`,
		`domain: "example.com"`,
		`author: "Alex Writer"`,
		`canonical_url: "https://example.com/story"`,
		`published_at: "2026-05-01T10:00:00Z"`,
		`archived_at: "2026-05-01T11:00:00Z"`,
		`cluster_id: "cluster-123"`,
		`lean: "center"`,
		"factuality: 0.88",
		`ownership: "Independent Trust"`,
		`content_sha256: "abc123"`,
		"![Chart \\[1\\]](images/img-01.png)",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown missing %q:\n%s", want, md)
		}
	}

	raw := `#*_ $ <> @ \ [] ~ ` + "`"
	wantEsc := `\#\*\_ \$ \<\> \@ \\ \[\] \~ \` + "`"
	if got := archive.EscapeTypst(raw); got != wantEsc {
		t.Errorf("EscapeTypst(%q) = %q, want %q", raw, got, wantEsc)
	}

	typ := archive.RenderTypstSource(meta, blocks, localImgs)
	if !strings.Contains(typ, `image("images/img-01.png"`) {
		t.Errorf("Typst missing localized image reference:\n%s", typ)
	}
	if !strings.Contains(typ, `\*stars\*`) || !strings.Contains(typ, `\$100`) {
		t.Errorf("Typst did not escape body markup:\n%s", typ)
	}
}

func TestFetchReaderView_AuthCookieAnd403Fallback(t *testing.T) {
	ctx := context.Background()
	database, v, userID := setupTestDBAndVault(t)

	var seenCookie string
	var statusCode int = http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenCookie = r.Header.Get("Cookie")
		w.WriteHeader(statusCode)
		if statusCode == http.StatusOK {
			_, _ = w.Write([]byte(`<html><body><article><p>Subscriber-only full article body paragraph with details.</p></article></body></html>`))
		} else {
			_, _ = w.Write([]byte(`<html><body>Forbidden</body></html>`))
		}
	}))
	defer srv.Close()

	srvURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	manifestYAML := `schema_version: 1
id: paywalled
name: Paywalled Daily
domains:
  - ` + srvURL.Hostname() + `
extraction:
  selectors:
    body: ["article"]
auth:
  mode: on_demand_cookie
  auth_cookie_vault_key: "publisher.paywalled.cookie"
`
	reg, err := adapter.LoadRegistry(fstest.MapFS{"paywalled.yaml": {Data: []byte(manifestYAML)}}, "")
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}

	adapterID := "paywalled"
	src, err := database.UpsertSource(ctx, db.Source{
		ID:          "paywalled",
		AdapterID:   &adapterID,
		DisplayName: "Paywalled Daily",
		Domain:      srvURL.Hostname(),
		DefaultLean: "center",
	})
	if err != nil {
		t.Fatalf("UpsertSource: %v", err)
	}

	art := db.Article{
		ID:            "art-auth-1",
		SourceID:      src.ID,
		CanonicalURL:  srv.URL + "/story",
		Headline:      "Paywalled Story",
		LeadText:      "RSS summary fallback.",
		ContentSHA256: "sha-auth-1",
		PublishedAt:   time.Date(2026, 5, 2, 10, 0, 0, 0, time.UTC).Unix(),
	}
	if _, err := database.InsertArticleIfNew(ctx, art); err != nil {
		t.Fatalf("InsertArticleIfNew: %v", err)
	}

	safeClient := ingest.NewSafeHTTPClient(5*time.Second, []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")})
	arch := archive.NewArchiver(database, v, reg, safeClient, t.TempDir(), "nonexistent-typst-bin", nil)

	// 1. Missing secret -> fallback without contacting publisher.
	rvMissing, err := arch.FetchReaderView(ctx, userID, art.ID)
	if err != nil {
		t.Fatalf("FetchReaderView missing secret: %v", err)
	}
	if !rvMissing.FallbackToRSS || rvMissing.UsedAuthCookie || rvMissing.AuthExpired {
		t.Fatalf("unexpected missing-secret state: %+v", rvMissing)
	}
	if rvMissing.PlainText != "RSS summary fallback." {
		t.Fatalf("PlainText = %q, want RSS fallback", rvMissing.PlainText)
	}

	// 2. Store secret under scope="publisher", key_name="publisher.paywalled.cookie".
	env, err := v.Encrypt(userID, "publisher", "publisher.paywalled.cookie", 1, []byte("session=abc123"))
	if err != nil {
		t.Fatalf("vault.Encrypt: %v", err)
	}
	if _, err := database.UpsertVaultSecret(ctx, db.VaultSecretRecord{
		UserID:     userID,
		Scope:      "publisher",
		KeyName:    "publisher.paywalled.cookie",
		KeyVersion: env.KeyVersion,
		Nonce:      env.Nonce,
		Ciphertext: env.Ciphertext,
	}); err != nil {
		t.Fatalf("UpsertVaultSecret: %v", err)
	}

	rvOK, err := arch.FetchReaderView(ctx, userID, art.ID)
	if err != nil {
		t.Fatalf("FetchReaderView with cookie: %v", err)
	}
	if seenCookie != "session=abc123" {
		t.Errorf("Cookie header = %q, want %q", seenCookie, "session=abc123")
	}
	if !rvOK.UsedAuthCookie || rvOK.AuthExpired || rvOK.FallbackToRSS {
		t.Errorf("unexpected cookie success state: %+v", rvOK)
	}
	if !strings.Contains(rvOK.PlainText, "Subscriber-only full article body") {
		t.Errorf("PlainText = %q, want fetched article body", rvOK.PlainText)
	}

	cached, err := database.GetArticle(ctx, art.ID)
	if err != nil {
		t.Fatalf("GetArticle: %v", err)
	}
	if cached.BodyText == nil || !strings.Contains(*cached.BodyText, "Subscriber-only full article body") {
		t.Errorf("expected cached body_text updated, got %v", cached.BodyText)
	}

	// 3. HTTP 403 with cookie -> AuthExpired=true + FallbackToRSS=true.
	statusCode = http.StatusForbidden
	rv403, err := arch.FetchReaderView(ctx, userID, art.ID)
	if err != nil {
		t.Fatalf("FetchReaderView 403: %v", err)
	}
	if !rv403.UsedAuthCookie || !rv403.AuthExpired || !rv403.FallbackToRSS {
		t.Errorf("unexpected 403 state: %+v", rv403)
	}
}

func TestArchiveArticle_MarkdownBothTypstMissingAndDelete(t *testing.T) {
	ctx := context.Background()
	database, v, userID := setupTestDBAndVault(t)

	tinyPNG := makeTinyPNG(t)
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/image.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(tinyPNG)
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><head><title>Archive Test</title></head><body><article><h1>Archive Test</h1><p>Archived body content.</p><img src="` + srvURL + `/image.png" alt="Tiny"></article></body></html>`))
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	parsed, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	src, err := database.UpsertSource(ctx, db.Source{
		ID:          "src-arch",
		DisplayName: "Archive Press",
		Domain:      parsed.Hostname(),
		DefaultLean: "center",
	})
	if err != nil {
		t.Fatalf("UpsertSource: %v", err)
	}
	art := db.Article{
		ID:            "art-arch-1",
		SourceID:      src.ID,
		CanonicalURL:  srv.URL + "/post",
		Headline:      "Archive Test",
		LeadText:      "Lead text",
		ContentSHA256: "sha-arch-1",
		PublishedAt:   time.Date(2026, 6, 10, 9, 0, 0, 0, time.UTC).Unix(),
	}
	if _, err := database.InsertArticleIfNew(ctx, art); err != nil {
		t.Fatalf("InsertArticleIfNew: %v", err)
	}

	archiveRoot := t.TempDir()
	binDir := t.TempDir()
	stubTypst := filepath.Join(binDir, "typst")
	script := "#!/bin/sh\n" +
		"# stub: args are compile --root <dir> <in.typ> <out.pdf>\n" +
		"out=\"$5\"\n" +
		"printf '%%PDF-1.4\\nstub\\n' > \"$out\"\n"
	if err := os.WriteFile(stubTypst, []byte(script), 0o755); err != nil {
		t.Fatalf("write stub typst: %v", err)
	}

	var events []string
	safeClient := ingest.NewSafeHTTPClient(5*time.Second, []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")})
	arch := archive.NewArchiver(database, v, nil, safeClient, archiveRoot, stubTypst, func(ev string, _ any) {
		events = append(events, ev)
	})

	// 1. Markdown archive with localized PNG image.
	mdRec, err := arch.ArchiveArticle(ctx, userID, art.ID, "markdown")
	if err != nil {
		t.Fatalf("ArchiveArticle markdown: %v", err)
	}
	if mdRec.Status != "completed" || mdRec.MarkdownPath == nil || mdRec.PDFPath != nil {
		t.Fatalf("unexpected markdown archive record: %+v", mdRec)
	}
	fullMD, err := arch.ResolveSafePath(*mdRec.MarkdownPath)
	if err != nil {
		t.Fatalf("ResolveSafePath md: %v", err)
	}
	mdBytes, err := os.ReadFile(fullMD)
	if err != nil {
		t.Fatalf("ReadFile md: %v", err)
	}
	if !strings.Contains(string(mdBytes), "![Tiny](images/img-01.png)") {
		t.Errorf("article.md missing relative localized image:\n%s", string(mdBytes))
	}
	if mdRec.ContentSHA256 == nil || !strings.Contains(string(mdBytes), *mdRec.ContentSHA256) {
		t.Errorf("article.md missing matching content_sha256")
	}
	imgBytes, err := os.ReadFile(filepath.Join(filepath.Dir(fullMD), "images", "img-01.png"))
	if err != nil || !bytes.Equal(imgBytes, tinyPNG) {
		t.Fatalf("localized image mismatch: err=%v len=%d", err, len(imgBytes))
	}

	// 2. Both (markdown + stub Typst PDF) and verify temp .typ removed.
	bothRec, err := arch.ArchiveArticle(ctx, userID, art.ID, "both")
	if err != nil {
		t.Fatalf("ArchiveArticle both: %v", err)
	}
	if bothRec.Status != "completed" || bothRec.MarkdownPath == nil || bothRec.PDFPath == nil {
		t.Fatalf("unexpected both record: %+v", bothRec)
	}
	fullPDF, err := arch.ResolveSafePath(*bothRec.PDFPath)
	if err != nil {
		t.Fatalf("ResolveSafePath pdf: %v", err)
	}
	pdfBytes, err := os.ReadFile(fullPDF)
	if err != nil || !strings.HasPrefix(string(pdfBytes), "%PDF-1.4") {
		t.Fatalf("pdf output invalid: err=%v data=%q", err, string(pdfBytes))
	}
	typLeftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(fullPDF), "*.typ"))
	if len(typLeftovers) != 0 {
		t.Errorf("temp .typ files leaked: %v", typLeftovers)
	}
	if len(events) != 2 || events[0] != "archive.completed" || events[1] != "archive.completed" {
		t.Errorf("events = %v, want two archive.completed events", events)
	}

	// 3. DeleteArchive removes directory and DB row.
	archDir := filepath.Dir(fullMD)
	if err := arch.DeleteArchive(ctx, userID, mdRec.ID); err != nil {
		t.Fatalf("DeleteArchive: %v", err)
	}
	if _, err := os.Stat(archDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected archive dir removed, stat err = %v", err)
	}
	if _, err := database.GetArchive(ctx, userID, mdRec.ID); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("expected archive DB row deleted, err = %v", err)
	}

	// 4. Missing typst binary returns ErrTypstUnavailable and marks row failed.
	missingArch := archive.NewArchiver(database, v, nil, safeClient, archiveRoot, "definitely-missing-typst-binary-xyz", nil)
	failedRec, err := missingArch.ArchiveArticle(ctx, userID, art.ID, "pdf")
	if !errors.Is(err, archive.ErrTypstUnavailable) {
		t.Fatalf("expected ErrTypstUnavailable, got %v", err)
	}
	if failedRec.Status != "failed" || failedRec.ErrorMessage == nil {
		t.Fatalf("expected failed archive row with error message, got %+v", failedRec)
	}
}

func TestResolveSafePath(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	linkPath := filepath.Join(root, "escape-link")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	arch := archive.NewArchiver(nil, nil, nil, nil, root, "typst", nil)

	for _, bad := range []string{
		"",
		"   ",
		".",
		"..",
		"../../etc/passwd",
		"2026/01/../../../etc/passwd",
		"/etc/passwd",
		`2026\01\article.md`,
		"escape-link",
	} {
		if got, err := arch.ResolveSafePath(bad); err == nil {
			t.Errorf("ResolveSafePath(%q) succeeded with %q, want error", bad, got)
		}
	}

	okPath, err := arch.ResolveSafePath("2026/06/2026-06-10-story-12345678/article.md")
	if err != nil {
		t.Fatalf("ResolveSafePath valid path failed: %v", err)
	}
	if !strings.HasPrefix(okPath, root+string(filepath.Separator)) {
		t.Errorf("ResolveSafePath returned %q outside root %q", okPath, root)
	}
}

func TestCompilePDFWithRealTypst(t *testing.T) {
	typstBin, err := exec.LookPath("typst")
	if err != nil {
		t.Skip("typst binary not installed in PATH")
	}

	archDir := t.TempDir()
	imgDir := filepath.Join(archDir, "images")
	if err := os.MkdirAll(imgDir, 0o750); err != nil {
		t.Fatalf("mkdir images: %v", err)
	}
	if err := os.WriteFile(filepath.Join(imgDir, "img-01.png"), makeTinyPNG(t), 0o640); err != nil {
		t.Fatalf("write png: %v", err)
	}

	fact := 0.92
	localImages := map[string]string{
		"https://example.org/photo.png": "images/img-01.png",
	}
	blocks := []archive.ContentBlock{
		{Kind: "h2", Text: "Section with # * _ $ < > @ \\ [ ] ~ `chars`"},
		{Kind: "p", Text: "Body paragraph with $100, user@example.org, and [brackets]."},
		{Kind: "blockquote", Text: "A quoted statement with _underscores_ and *asterisks*."},
		{Kind: "li", Text: "First bullet item"},
		{Kind: "li", Text: "Second bullet item"},
		{Kind: "code", Text: "fmt.Println(\"hello\")\n// #comment"},
		{Kind: "img", URL: "https://example.org/photo.png", Alt: "Sample [alt] caption"},
	}

	// Rich metadata case
	richMeta := archive.ArchiveMetadata{
		Title:         "Typst Smoke Test #1: [Special] $Chars",
		SourceName:    "Example Press",
		Domain:        "example.org",
		Author:        "Jane Doe",
		CanonicalURL:  "https://example.org/story?a=1&b=2",
		PublishedAt:   "2026-12-18T12:00:00Z",
		ArchivedAt:    "2026-12-18T12:05:00Z",
		Lean:          "center",
		Factuality:    &fact,
		Ownership:     "Public Trust",
		ContentSHA256: "abcdef0123456789",
	}
	outPDF := filepath.Join(archDir, "rich.pdf")
	src := archive.RenderTypstSource(richMeta, blocks, localImages)
	if err := archive.CompilePDF(context.Background(), typstBin, archDir, src, outPDF); err != nil {
		t.Fatalf("CompilePDF(rich) failed: %v\nsource:\n%s", err, src)
	}
	data, err := os.ReadFile(outPDF)
	if err != nil {
		t.Fatalf("read rich.pdf: %v", err)
	}
	if !bytes.HasPrefix(data, []byte("%PDF-")) || len(data) < 512 {
		t.Fatalf("rich.pdf invalid: len=%d prefix=%q", len(data), string(data[:min(8, len(data))]))
	}

	// Minimal metadata case (no author, no factuality, no URL)
	minMeta := archive.ArchiveMetadata{Title: "Minimal Document"}
	minPDF := filepath.Join(archDir, "minimal.pdf")
	if err := archive.CompilePDF(context.Background(), typstBin, archDir, archive.RenderTypstSource(minMeta, blocks[:1], nil), minPDF); err != nil {
		t.Fatalf("CompilePDF(minimal) failed: %v", err)
	}
	minData, err := os.ReadFile(minPDF)
	if err != nil || !bytes.HasPrefix(minData, []byte("%PDF-")) || len(minData) < 256 {
		t.Fatalf("minimal.pdf invalid: err=%v len=%d", err, len(minData))
	}

	leftovers, _ := filepath.Glob(filepath.Join(archDir, "article-*.typ"))
	if len(leftovers) != 0 {
		t.Errorf("leftover temp typst files: %v", leftovers)
	}
}

func setupTestDBAndVault(t *testing.T) (*db.DB, *vault.Vault, string) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	database, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	userID, err := database.EnsureDefaultAdmin(ctx, "admin", nil)
	if err != nil {
		t.Fatalf("EnsureDefaultAdmin: %v", err)
	}

	key := make([]byte, vault.KeySize)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	v, err := vault.New(key)
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}
	return database, v, userID
}

func makeTinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 120, G: 180, B: 220, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}
