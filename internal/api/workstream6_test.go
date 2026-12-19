package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/newspaparr/newspaparr/internal/auth"
	"github.com/newspaparr/newspaparr/internal/db"
	"github.com/newspaparr/newspaparr/internal/vault"
)

func TestWorkstream6TOTPUsersOIDCAndSettings(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "ws6.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })

	adminID, err := d.EnsureDefaultAdmin(ctx, "admin", nil)
	if err != nil {
		t.Fatalf("EnsureDefaultAdmin: %v", err)
	}
	vlt, err := vault.New(bytes.Repeat([]byte{0x55}, vault.KeySize))
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}

	var oidcSrv *httptest.Server
	oidcSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"issuer":                 oidcSrv.URL,
				"authorization_endpoint": oidcSrv.URL + "/auth",
				"token_endpoint":         oidcSrv.URL + "/token",
				"userinfo_endpoint":      oidcSrv.URL + "/userinfo",
			})
		case "/token":
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "oidc-tok"})
		case "/userinfo":
			_ = json.NewEncoder(w).Encode(map[string]string{"sub": "oidc-1", "preferred_username": "sso-alice", "email": "alice@sso.example"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer oidcSrv.Close()

	oidcClient := auth.NewOIDCClient(auth.OIDCConfig{
		Issuer:      oidcSrv.URL,
		ClientID:    "newspaparr",
		RedirectURL: "http://localhost:8080/api/v1/auth/oidc/callback",
	}, oidcSrv.Client())

	srv := NewServer(Config{
		DB:                    d,
		AdminUserID:           adminID,
		Vault:                 vlt,
		OIDCClient:            oidcClient,
		MLEnabled:             true,
		MLEmbedModel:          "nomic-embed-text",
		MLChatModel:           "llama3.2",
		ProxyCount:            2,
		BrowserSidecarEnabled: true,
		RetentionDays:         30,
	})

	// 1. Health extension fields
	req := httptest.NewRequest("GET", "/api/v1/health", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ml_enabled":true`) || !strings.Contains(rec.Body.String(), `"proxy_count":2`) || !strings.Contains(rec.Body.String(), `"browser_sidecar_enabled":true`) {
		t.Fatalf("health unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Setup admin password
	req = httptest.NewRequest("POST", "/api/v1/auth/setup", strings.NewReader(`{"password":"admin-password-123"}`))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("auth setup: %d %s", rec.Code, rec.Body.String())
	}
	adminCookie := rec.Result().Cookies()[0]

	// 3. Enroll + verify TOTP 2FA
	req = httptest.NewRequest("POST", "/api/v1/auth/2fa/enroll", nil)
	req.AddCookie(adminCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("totp enroll: %d %s", rec.Code, rec.Body.String())
	}
	var enroll struct {
		Secret     string `json:"secret"`
		OTPAuthURI string `json:"otpauth_uri"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &enroll)
	code, err := auth.GenerateTOTPCode(enroll.Secret, time.Now().UTC())
	if err != nil {
		t.Fatalf("GenerateTOTPCode: %v", err)
	}

	req = httptest.NewRequest("POST", "/api/v1/auth/2fa/verify", strings.NewReader(fmt.Sprintf(`{"code":%q}`, code)))
	req.AddCookie(adminCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"totp_enabled":true`) {
		t.Fatalf("totp verify: %d %s", rec.Code, rec.Body.String())
	}

	// 4. Login without TOTP returns 401 totp_required:true; with code returns 200
	req = httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(`{"username":"admin","password":"admin-password-123"}`))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"totp_required":true`) {
		t.Fatalf("expected totp_required 401, got %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(fmt.Sprintf(`{"username":"admin","password":"admin-password-123","totp_code":%q}`, code)))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login with TOTP failed: %d %s", rec.Code, rec.Body.String())
	}

	// 5. Disable TOTP
	req = httptest.NewRequest("POST", "/api/v1/auth/2fa/disable", strings.NewReader(fmt.Sprintf(`{"code":%q}`, code)))
	req.AddCookie(adminCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"totp_enabled":false`) {
		t.Fatalf("totp disable: %d %s", rec.Code, rec.Body.String())
	}

	// 6. Admin-only multi-user CRUD + self-delete rejection + non-admin 403
	req = httptest.NewRequest("POST", "/api/v1/users", strings.NewReader(`{"username":"bob","email":"bob@example.org","password":"bob-password-123","role":"user"}`))
	req.AddCookie(adminCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create user bob: %d %s", rec.Code, rec.Body.String())
	}
	var bob userResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &bob)

	req = httptest.NewRequest("DELETE", "/api/v1/users/"+adminID, nil)
	req.AddCookie(adminCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("self-delete status = %d, want 400", rec.Code)
	}

	// Login as bob (role=user) -> GET /api/v1/users returns 403
	req = httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(`{"username":"bob","password":"bob-password-123"}`))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bob login: %d %s", rec.Code, rec.Body.String())
	}
	bobCookie := rec.Result().Cookies()[0]
	req = httptest.NewRequest("GET", "/api/v1/users", nil)
	req.AddCookie(bobCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin list users status = %d, want 403", rec.Code)
	}

	// Admin patches and deletes bob
	req = httptest.NewRequest("PATCH", "/api/v1/users/"+bob.ID, strings.NewReader(`{"is_active":false}`))
	req.AddCookie(adminCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"is_active":false`) {
		t.Fatalf("patch bob: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest("DELETE", "/api/v1/users/"+bob.ID, nil)
	req.AddCookie(adminCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete bob: %d", rec.Code)
	}

	// 7. Settings ml_headlines_enabled and retention_days
	req = httptest.NewRequest("PATCH", "/api/v1/settings", strings.NewReader(`{"ml_headlines_enabled":true,"retention_days":14}`))
	req.AddCookie(adminCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ml_headlines_enabled":true`) || !strings.Contains(rec.Body.String(), `"retention_days":14`) {
		t.Fatalf("settings ws6 patch: %d %s", rec.Code, rec.Body.String())
	}

	// 8. OIDC login redirect + callback session issuance
	req = httptest.NewRequest("GET", "/api/v1/auth/oidc/login", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || len(rec.Result().Cookies()) == 0 {
		t.Fatalf("oidc login: %d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	stateCookie := rec.Result().Cookies()[0]
	rawState, err := base64.RawURLEncoding.DecodeString(stateCookie.Value)
	if err != nil {
		t.Fatalf("decode state cookie: %v", err)
	}
	var savedState struct {
		State string `json:"state"`
	}
	_ = json.Unmarshal(rawState, &savedState)

	req = httptest.NewRequest("GET", "/api/v1/auth/oidc/callback?code=abc&state="+savedState.State, nil)
	req.AddCookie(stateCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/" || len(rec.Result().Cookies()) == 0 {
		t.Fatalf("oidc callback: %d loc=%q body=%s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
}
