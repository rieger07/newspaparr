package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/newspaparr/newspaparr/adapters"
	"github.com/newspaparr/newspaparr/internal/adapter"
	"github.com/newspaparr/newspaparr/internal/archive"
	"github.com/newspaparr/newspaparr/internal/db"
	"github.com/newspaparr/newspaparr/internal/ingest"
	"github.com/newspaparr/newspaparr/internal/vault"
)

func TestAuthVaultReaderArchiveAndRetention(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	d, err := db.Open(ctx, filepath.Join(tmp, "ws4.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })

	adminID, err := d.EnsureDefaultAdmin(ctx, "admin", nil)
	if err != nil {
		t.Fatalf("EnsureDefaultAdmin: %v", err)
	}
	vlt, err := vault.New(bytes.Repeat([]byte{0x11}, vault.KeySize))
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}
	reg, err := adapter.LoadRegistry(adapters.FS, "")
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}

	var gotCookie string
	pubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCookie = r.Header.Get("Cookie")
		if gotCookie != "sub=valid" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body><section name="articleBody"><p>Authorized subscriber full text paragraph for testing reader mode and archival.</p></section></body></html>`))
	}))
	defer pubSrv.Close()

	client := ingest.NewSafeHTTPClient(5*time.Second, []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")})
	broker := NewBroker()
	arch := archive.NewArchiver(d, vlt, reg, client, filepath.Join(tmp, "archive"), "nonexistent-typst", broker.Publish)

	srv := NewServer(Config{
		DB:                    d,
		AdminUserID:           adminID,
		BuiltinAdaptersFS:     adapters.FS,
		Registry:              reg,
		Vault:                 vlt,
		Archiver:              arch,
		AuthTrustProxyHeaders: false,
		TrustedProxies:        []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
		RetentionDays:         30,
		Broker:                broker,
	})
	if err := srv.SyncAdapterSources(ctx); err != nil {
		t.Fatalf("SyncAdapterSources: %v", err)
	}

	// 1. Open local mode before password setup.
	req := httptest.NewRequest("GET", "/api/v1/auth/status", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mode":"none"`) {
		t.Fatalf("open auth status unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Setup admin password -> returns session cookie; second setup returns 409.
	req = httptest.NewRequest("POST", "/api/v1/auth/setup", strings.NewReader(`{"password":"strong-password-123"}`))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("auth setup status = %d body = %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest("POST", "/api/v1/auth/setup", strings.NewReader(`{"password":"another-password"}`))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("second auth setup status = %d, want 409", rec.Code)
	}

	// 3. Unauthenticated request is now rejected with 401.
	req = httptest.NewRequest("GET", "/api/v1/vault", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth vault status = %d, want 401", rec.Code)
	}

	// 4. Login returns cookie.
	req = httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(`{"username":"admin","password":"strong-password-123"}`))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || len(rec.Result().Cookies()) == 0 {
		t.Fatalf("login unexpected: %d cookies=%d body=%s", rec.Code, len(rec.Result().Cookies()), rec.Body.String())
	}
	sessCookie := rec.Result().Cookies()[0]

	// 5. Create read-only and read-write API keys.
	req = httptest.NewRequest("POST", "/api/v1/auth/api-keys", strings.NewReader(`{"name":"ro","scopes":["read"]}`))
	req.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create ro key: %d %s", rec.Code, rec.Body.String())
	}
	var roKey struct {
		Plaintext string `json:"plaintext"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &roKey)

	// Read-only key allows GET, rejects POST with 403.
	req = httptest.NewRequest("GET", "/api/v1/vault", nil)
	req.Header.Set("Authorization", "Bearer "+roKey.Plaintext)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ro key GET vault status = %d", rec.Code)
	}
	req = httptest.NewRequest("POST", "/api/v1/retention/run", nil)
	req.Header.Set("X-Api-Key", roKey.Plaintext)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("ro key POST status = %d, want 403", rec.Code)
	}

	// 6. Store publisher cookie in vault; verify GET never leaks secret.
	req = httptest.NewRequest("PUT", "/api/v1/vault/publisher/publisher.nyt.cookie", strings.NewReader(`{"value":"sub=valid"}`))
	req.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("vault PUT status = %d body = %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest("GET", "/api/v1/vault", nil)
	req.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "sub=valid") {
		t.Fatalf("vault GET leaked or failed: %d %s", rec.Code, rec.Body.String())
	}

	// 7. Insert NYT article pointing to mock paywall server; test reader-mode cookie auth + state.
	now := time.Now().UTC().Unix()
	_, _ = d.InsertArticleIfNew(ctx, db.Article{
		ID: "art-nyt", SourceID: "nytimes.com", CanonicalURL: pubSrv.URL + "/article",
		Headline: "Subscriber Story", LeadText: "RSS lead summary.", ContentSHA256: "n1", PublishedAt: now,
	})
	req = httptest.NewRequest("GET", "/api/v1/articles/art-nyt/reader", nil)
	req.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"used_auth_cookie":true`) || gotCookie != "sub=valid" {
		t.Fatalf("reader unexpected: %d cookie=%q body=%s", rec.Code, gotCookie, rec.Body.String())
	}

	req = httptest.NewRequest("POST", "/api/v1/articles/art-nyt/state", strings.NewReader(`{"is_read":true,"is_starred":true}`))
	req.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"is_starred":true`) {
		t.Fatalf("state unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// 8. Archive Markdown, download it, delete it.
	req = httptest.NewRequest("POST", "/api/v1/archives", strings.NewReader(`{"article_id":"art-nyt","format":"markdown"}`))
	req.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("archive create status = %d body = %s", rec.Code, rec.Body.String())
	}
	var ar db.Archive
	_ = json.Unmarshal(rec.Body.Bytes(), &ar)
	if ar.Status != "completed" {
		t.Fatalf("expected completed archive, got %+v", ar)
	}

	req = httptest.NewRequest("GET", "/api/v1/archives/"+ar.ID+"/download/markdown", nil)
	req.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Authorized subscriber full text") {
		t.Fatalf("archive download unexpected: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest("DELETE", "/api/v1/archives/"+ar.ID, nil)
	req.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("archive delete status = %d", rec.Code)
	}

	// 9. Run retention prune endpoint.
	req = httptest.NewRequest("POST", "/api/v1/retention/run", nil)
	req.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"articles_deleted"`) {
		t.Fatalf("retention endpoint unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// 10. Trusted proxy auth check (enabled server).
	proxySrv := NewServer(Config{
		DB:                    d,
		AdminUserID:           adminID,
		AuthTrustProxyHeaders: true,
		TrustedProxies:        []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
	})
	req = httptest.NewRequest("GET", "/api/v1/vault", nil)
	req.RemoteAddr = "10.1.2.3:4000"
	req.Header.Set("Remote-User", "admin")
	rec = httptest.NewRecorder()
	proxySrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("trusted proxy status = %d, want 200", rec.Code)
	}
	req = httptest.NewRequest("GET", "/api/v1/vault", nil)
	req.RemoteAddr = "203.0.113.5:4000"
	req.Header.Set("Remote-User", "admin")
	rec = httptest.NewRecorder()
	proxySrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("untrusted proxy status = %d, want 401", rec.Code)
	}
}
