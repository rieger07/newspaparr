package archive_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/newspaparr/newspaparr/internal/adapter"
	"github.com/newspaparr/newspaparr/internal/archive"
	"github.com/newspaparr/newspaparr/internal/db"
	"github.com/newspaparr/newspaparr/internal/ingest"
)

func TestBrowserSidecar_RenderHTML(t *testing.T) {
	var gotPath, gotMethod string
	var gotPayload struct {
		Cmd        string `json:"cmd"`
		URL        string `json:"url"`
		MaxTimeout int    `json:"maxTimeout"`
		Cookies    []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"cookies"`
	}
	status := http.StatusOK
	respBody := `{"status":"ok","message":"Challenge not detected!","solution":{"url":"https://news.example/story","status":200,"response":"<html><body><article><p>Rendered text</p></article></body></html>"}}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotMethod = r.Method
		_ = json.NewDecoder(r.Body).Decode(&gotPayload)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(respBody))
	}))
	defer srv.Close()

	// Trailing "/v1/" is normalized to avoid "/v1/v1".
	sidecar := archive.NewBrowserSidecar(srv.URL+"/v1/", nil)
	html, err := sidecar.RenderHTML(context.Background(), "https://news.example/story", "sid=xyz; theme=dark=1")
	if err != nil {
		t.Fatalf("RenderHTML success error: %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/v1" {
		t.Fatalf("request = %s %s, want POST /v1", gotMethod, gotPath)
	}
	if gotPayload.Cmd != "request.get" || gotPayload.URL != "https://news.example/story" || gotPayload.MaxTimeout != 60000 {
		t.Fatalf("payload = %+v, want cmd=request.get url/60000", gotPayload)
	}
	if len(gotPayload.Cookies) != 2 || gotPayload.Cookies[0].Name != "sid" || gotPayload.Cookies[0].Value != "xyz" || gotPayload.Cookies[1].Name != "theme" || gotPayload.Cookies[1].Value != "dark=1" {
		t.Fatalf("cookies = %+v, want sid=xyz and theme=dark=1", gotPayload.Cookies)
	}
	if !strings.Contains(html, "Rendered text") {
		t.Fatalf("html = %q, want rendered content", html)
	}

	// Non-2xx status code returns error even when JSON status is "ok".
	status = http.StatusBadGateway
	if _, err := sidecar.RenderHTML(context.Background(), "https://news.example/story", ""); err == nil {
		t.Fatal("expected error for HTTP 502")
	}

	// Non-ok FlareSolverr status returns error including status text when message is empty.
	status = http.StatusOK
	respBody = `{"status":"error","message":""}`
	if _, err := sidecar.RenderHTML(context.Background(), "https://news.example/story", ""); err == nil || !strings.Contains(err.Error(), `"error"`) {
		t.Fatalf("expected error containing status text, got %v", err)
	}

	// Non-ok FlareSolverr status with message includes message.
	respBody = `{"status":"error","message":"timeout exceeded"}`
	if _, err := sidecar.RenderHTML(context.Background(), "https://news.example/story", ""); err == nil || !strings.Contains(err.Error(), "timeout exceeded") {
		t.Fatalf("expected error containing message, got %v", err)
	}

	// Target error status in solution returns error.
	respBody = `{"status":"ok","solution":{"status":403,"response":"<html>blocked</html>"}}`
	if _, err := sidecar.RenderHTML(context.Background(), "https://news.example/story", ""); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("expected error for target 403, got %v", err)
	}

	// Empty html returns error.
	respBody = `{"status":"ok","solution":{"status":200,"response":"   "}}`
	if _, err := sidecar.RenderHTML(context.Background(), "https://news.example/story", ""); err == nil {
		t.Fatal("expected error for empty html")
	}

	// Invalid JSON returns error.
	respBody = `{invalid`
	if _, err := sidecar.RenderHTML(context.Background(), "https://news.example/story", ""); err == nil {
		t.Fatal("expected error for invalid JSON")
	}

	// Empty endpoint returns error.
	empty := archive.NewBrowserSidecar("", nil)
	if _, err := empty.RenderHTML(context.Background(), "https://news.example/story", ""); err == nil {
		t.Fatal("expected error for empty endpoint")
	}
}

func TestFetchReaderView_BrowserSidecarFallback(t *testing.T) {
	ctx := context.Background()
	database, v, userID := setupTestDBAndVault(t)

	originStatus := http.StatusOK
	originHTML := `<html><head><title>JS Shell</title></head><body><div id="app"></div></body></html>`
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(originStatus)
		_, _ = w.Write([]byte(originHTML))
	}))
	defer origin.Close()

	var sidecarCalls int
	var sidecarURL, sidecarCookie string
	sidecarStatus := http.StatusOK
	renderedFullBody := "This article body was rendered completely by the headless browser sidecar after client-side JavaScript finished hydrating all paragraphs and metadata."
	sidecarSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sidecarCalls++
		var req struct {
			Cmd     string `json:"cmd"`
			URL     string `json:"url"`
			Cookies []struct {
				Name  string `json:"name"`
				Value string `json:"value"`
			} `json:"cookies"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		sidecarURL = req.URL
		parts := make([]string, 0, len(req.Cookies))
		for _, c := range req.Cookies {
			parts = append(parts, c.Name+"="+c.Value)
		}
		sidecarCookie = strings.Join(parts, "; ")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(sidecarStatus)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "ok",
			"solution": map[string]any{
				"url":      req.URL,
				"status":   200,
				"response": `<html><body><article><p>` + renderedFullBody + `</p></article></body></html>`,
			},
		})
	}))
	defer sidecarSrv.Close()

	originURL, err := url.Parse(origin.URL)
	if err != nil {
		t.Fatal(err)
	}
	manifestYAML := `schema_version: 1
id: spa-news
name: SPA News
domains:
  - ` + originURL.Hostname() + `
extraction:
  selectors:
    body: ["article", "#app"]
auth:
  mode: on_demand_cookie
  auth_cookie_vault_key: "publisher.spa.cookie"
`
	reg, err := adapter.LoadRegistry(fstest.MapFS{"spa.yaml": {Data: []byte(manifestYAML)}}, "")
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}

	adapterID := "spa-news"
	src, err := database.UpsertSource(ctx, db.Source{
		ID:          "spa-news",
		AdapterID:   &adapterID,
		DisplayName: "SPA News",
		Domain:      originURL.Hostname(),
		DefaultLean: "center",
	})
	if err != nil {
		t.Fatalf("UpsertSource: %v", err)
	}

	env, err := v.Encrypt(userID, "publisher", "publisher.spa.cookie", 1, []byte("spa_session=tok1"))
	if err != nil {
		t.Fatalf("vault.Encrypt: %v", err)
	}
	if _, err := database.UpsertVaultSecret(ctx, db.VaultSecretRecord{
		UserID:     userID,
		Scope:      "publisher",
		KeyName:    "publisher.spa.cookie",
		KeyVersion: env.KeyVersion,
		Nonce:      env.Nonce,
		Ciphertext: env.Ciphertext,
	}); err != nil {
		t.Fatalf("UpsertVaultSecret: %v", err)
	}

	art := db.Article{
		ID:            "art-spa-1",
		SourceID:      src.ID,
		CanonicalURL:  origin.URL + "/spa-story",
		Headline:      "SPA Story",
		LeadText:      "RSS fallback lead.",
		ContentSHA256: "sha-spa-1",
		PublishedAt:   time.Date(2026, 6, 2, 10, 0, 0, 0, time.UTC).Unix(),
	}
	if _, err := database.InsertArticleIfNew(ctx, art); err != nil {
		t.Fatalf("InsertArticleIfNew: %v", err)
	}

	safeClient := ingest.NewSafeHTTPClient(5*time.Second, []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")})
	arch := archive.NewArchiver(database, v, reg, safeClient, t.TempDir(), "nonexistent-typst", nil)
	arch.SetBrowserSidecar(archive.NewBrowserSidecar(sidecarSrv.URL, sidecarSrv.Client()))

	// 1. JS-only empty shell (<120 chars) triggers sidecar fallback and extracts full body.
	rv, err := arch.FetchReaderView(ctx, userID, art.ID)
	if err != nil {
		t.Fatalf("FetchReaderView: %v", err)
	}
	if sidecarCalls != 1 {
		t.Fatalf("sidecarCalls = %d, want 1", sidecarCalls)
	}
	if sidecarURL != art.CanonicalURL || sidecarCookie != "spa_session=tok1" {
		t.Fatalf("sidecar got url=%q cookie=%q", sidecarURL, sidecarCookie)
	}
	if rv.FallbackToRSS {
		t.Fatalf("expected FallbackToRSS=false after browser render, got %+v", rv)
	}
	if !strings.Contains(rv.PlainText, renderedFullBody) {
		t.Fatalf("PlainText = %q, want rendered body", rv.PlainText)
	}

	// 2. Sparse initial HTML (<120 chars) falls back silently to initial extraction when sidecar fails.
	originHTML = `<html><body><article><p>Short static text.</p></article></body></html>`
	sidecarStatus = http.StatusInternalServerError
	rvErr, err := arch.FetchReaderView(ctx, userID, art.ID)
	if err != nil {
		t.Fatalf("FetchReaderView sidecar error: %v", err)
	}
	if sidecarCalls != 2 {
		t.Fatalf("sidecarCalls = %d, want 2", sidecarCalls)
	}
	if rvErr.FallbackToRSS || rvErr.PlainText != "Short static text." {
		t.Fatalf("unexpected fallback result: %+v", rvErr)
	}

	// 3. Substantial static HTML (>=120 chars) skips sidecar.
	originHTML = `<html><body><article><p>` + renderedFullBody + `</p></article></body></html>`
	rvLong, err := arch.FetchReaderView(ctx, userID, art.ID)
	if err != nil {
		t.Fatalf("FetchReaderView long html: %v", err)
	}
	if sidecarCalls != 2 {
		t.Fatalf("sidecarCalls = %d, want 2 (sidecar should be skipped)", sidecarCalls)
	}
	if !strings.Contains(rvLong.PlainText, renderedFullBody) {
		t.Fatalf("PlainText = %q, want static body", rvLong.PlainText)
	}

	// 4. Origin 503 challenge triggers sidecar fallback.
	originStatus = http.StatusServiceUnavailable
	originHTML = `<html><body>Checking your browser...</body></html>`
	sidecarStatus = http.StatusOK
	rvChallenge, err := arch.FetchReaderView(ctx, userID, art.ID)
	if err != nil {
		t.Fatalf("FetchReaderView 503 challenge: %v", err)
	}
	if sidecarCalls != 3 {
		t.Fatalf("sidecarCalls = %d, want 3 (sidecar should run on 503)", sidecarCalls)
	}
	if rvChallenge.FallbackToRSS || !strings.Contains(rvChallenge.PlainText, renderedFullBody) {
		t.Fatalf("unexpected 503 challenge result: %+v", rvChallenge)
	}
}
