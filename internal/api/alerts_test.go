package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/newspaparr/newspaparr/internal/db"
	"github.com/newspaparr/newspaparr/internal/ingest"
	"github.com/newspaparr/newspaparr/internal/notify"
	"github.com/newspaparr/newspaparr/internal/vault"
)

func TestAlertsChannelsRulesRSSAndDigestAPI(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "alerts.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })

	adminID, err := d.EnsureDefaultAdmin(ctx, "admin", nil)
	if err != nil {
		t.Fatalf("EnsureDefaultAdmin: %v", err)
	}
	vlt, err := vault.New(bytes.Repeat([]byte{0x22}, vault.KeySize))
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}

	var (
		mu       sync.Mutex
		hookBody []byte
		hookSig  string
		hookHits int
	)
	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		hookBody = body
		hookSig = r.Header.Get("X-Newspaparr-Signature")
		hookHits++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer hookSrv.Close()

	client := ingest.NewSafeHTTPClient(5*time.Second, []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")})
	broker := NewBroker()
	notifier := notify.NewEngine(d, vlt, client, nil, nil, broker.Publish)

	srv := NewServer(Config{
		DB:          d,
		AdminUserID: adminID,
		Vault:       vlt,
		Notifier:    notifier,
		Broker:      broker,
	})

	// Store HMAC signing secret in vault.
	env, _ := vlt.Encrypt(adminID, "notify", "webhook.secret", 1, []byte("top-secret-hmac"))
	_, _ = d.UpsertVaultSecret(ctx, db.VaultSecretRecord{
		UserID: adminID,
		VaultSecretMeta: db.VaultSecretMeta{
			Scope: "notify", KeyName: "webhook.secret", KeyVersion: env.KeyVersion,
		},
		Nonce: env.Nonce, Ciphertext: env.Ciphertext,
	})

	// Create webhook channel
	req := httptest.NewRequest("POST", "/api/v1/alerts/channels", strings.NewReader(
		fmt.Sprintf(`{"name":"Local Hook","channel_type":"webhook","config":{"url":%q},"secret_ref":"webhook.secret"}`, hookSrv.URL),
	))
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create webhook channel: %d %s", rec.Code, rec.Body.String())
	}
	var hookCh alertChannelResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &hookCh)

	// Create RSS channel (one-time token)
	req = httptest.NewRequest("POST", "/api/v1/alerts/channels", strings.NewReader(`{"name":"Chip RSS","channel_type":"rss","config":{}}`))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create rss channel: %d %s", rec.Code, rec.Body.String())
	}
	var rssCh alertChannelResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &rssCh)
	if rssCh.RSSToken == "" || !strings.HasPrefix(rssCh.FeedURL, "/feeds/") || !strings.HasSuffix(rssCh.FeedURL, ".xml") {
		t.Fatalf("expected one-time RSS token and feed_url, got %+v", rssCh)
	}

	// Test webhook channel & verify HMAC-SHA256 signature
	req = httptest.NewRequest("POST", "/api/v1/alerts/channels/"+hookCh.ID+"/test", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"sent"`) {
		t.Fatalf("test channel unexpected: %d %s", rec.Code, rec.Body.String())
	}
	mu.Lock()
	mac := hmac.New(sha256.New, []byte("top-secret-hmac"))
	mac.Write(hookBody)
	wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if hookSig != wantSig || hookHits != 1 {
		mu.Unlock()
		t.Fatalf("HMAC mismatch or hits: got=%q want=%q hits=%d", hookSig, wantSig, hookHits)
	}
	mu.Unlock()

	// Create alert rule targeting both channels
	ruleBody := fmt.Sprintf(`{"name":"Semi Rule","criteria":{"keywords":["semiconductor"],"match_mode":"any"},"channel_ids":[%q,%q],"cooldown_seconds":0}`, hookCh.ID, rssCh.ID)
	req = httptest.NewRequest("POST", "/api/v1/alerts/rules", strings.NewReader(ruleBody))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create rule: %d %s", rec.Code, rec.Body.String())
	}
	var createdRule alertRuleResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &createdRule)

	// Insert matching cluster and evaluate
	now := time.Now().UTC().Unix()
	_ = d.UpsertCluster(ctx, db.Cluster{
		ID:                 "cl-semi",
		Headline:           "Semiconductor Supply Pact Signed",
		PrimaryCategory:    "technology",
		ArticleCount:       2,
		CountedSourceCount: 2,
		FirstPublishedAt:   now - 120,
		LastPublishedAt:    now - 60,
	})
	if err := notifier.EvaluateCluster(ctx, "cl-semi"); err != nil {
		t.Fatalf("EvaluateCluster: %v", err)
	}

	// Outbound RSS returns valid XML containing the cluster
	req = httptest.NewRequest("GET", rssCh.FeedURL, nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Semiconductor Supply Pact Signed") {
		t.Fatalf("outbound RSS unexpected: %d %s", rec.Code, rec.Body.String())
	}
	// Unknown token -> 404
	req = httptest.NewRequest("GET", "/feeds/np_rss_invalid.xml", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown RSS token status=%d, want 404", rec.Code)
	}
	// Disabled RSS channel -> 404
	req = httptest.NewRequest("PATCH", "/api/v1/alerts/channels/"+rssCh.ID, strings.NewReader(`{"enabled":false}`))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable rss channel status=%d", rec.Code)
	}
	req = httptest.NewRequest("GET", rssCh.FeedURL, nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("disabled RSS token status=%d, want 404", rec.Code)
	}

	// Deliveries audit log lists both sent deliveries
	req = httptest.NewRequest("GET", "/api/v1/alerts/deliveries?limit=20", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"sent"`) {
		t.Fatalf("deliveries unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// Manual digest send
	req = httptest.NewRequest("POST", "/api/v1/alerts/digest/send", strings.NewReader(fmt.Sprintf(`{"channel_ids":[%q]}`, hookCh.ID)))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"sent":1`) {
		t.Fatalf("digest send unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// Settings quiet_hours and digest_schedule persistence
	settingsPatch := fmt.Sprintf(`{"quiet_hours":{"tz":"UTC","start":"22:00","end":"07:00"},"digest_schedule":{"tz":"UTC","morning":"07:30","evening":"18:30","channel_ids":[%q],"enabled":true}}`, hookCh.ID)
	req = httptest.NewRequest("PATCH", "/api/v1/settings", strings.NewReader(settingsPatch))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"morning":"07:30"`) {
		t.Fatalf("settings patch unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// Delete rule & channels cleanly
	req = httptest.NewRequest("DELETE", "/api/v1/alerts/rules/"+createdRule.ID, nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete rule status=%d", rec.Code)
	}
	req = httptest.NewRequest("DELETE", "/api/v1/alerts/channels/"+hookCh.ID, nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete channel status=%d", rec.Code)
	}
}
