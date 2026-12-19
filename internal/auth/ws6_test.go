package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTOTPGenerateVerifyAndSkew(t *testing.T) {
	secret, err := GenerateTOTPSecret()
	if err != nil || len(secret) < 20 {
		t.Fatalf("GenerateTOTPSecret unexpected: %q err=%v", secret, err)
	}
	uri := BuildOTPAuthURI("Newspaparr", "admin", secret)
	if !strings.HasPrefix(uri, "otpauth://totp/") || !strings.Contains(uri, "secret="+secret) {
		t.Fatalf("unexpected otpauth URI: %s", uri)
	}

	now := time.Unix(1_700_000_000, 0).UTC()
	code, err := GenerateTOTPCode(secret, now)
	if err != nil || len(code) != 6 {
		t.Fatalf("GenerateTOTPCode unexpected: %q err=%v", code, err)
	}
	if !VerifyTOTPCode(secret, code, now) {
		t.Fatal("expected exact TOTP code valid")
	}
	if !VerifyTOTPCode(secret, code, now.Add(29*time.Second)) {
		t.Fatal("expected +/-1 step clock skew valid")
	}
	if VerifyTOTPCode(secret, code, now.Add(120*time.Second)) {
		t.Fatal("expected far-future code rejected")
	}
	if VerifyTOTPCode(secret, "00000", now) {
		t.Fatal("expected wrong-length code rejected")
	}
}

func TestOIDCDiscoveryAndPKCEExchange(t *testing.T) {
	var srv *httptest.Server
	var gotVerifier string
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"issuer":                 srv.URL,
				"authorization_endpoint": srv.URL + "/authorize",
				"token_endpoint":         srv.URL + "/token",
				"userinfo_endpoint":      srv.URL + "/userinfo",
			})
		case "/token":
			_ = r.ParseForm()
			gotVerifier = r.FormValue("code_verifier")
			if r.FormValue("code") != "code-123" || r.FormValue("client_id") != "np-client" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "tok-xyz"})
		case "/userinfo":
			if r.Header.Get("Authorization") != "Bearer tok-xyz" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{
				"sub":                "sub-42",
				"preferred_username": "alice",
				"email":              "alice@example.org",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewOIDCClient(OIDCConfig{
		Issuer:       srv.URL,
		ClientID:     "np-client",
		ClientSecret: "np-secret",
		RedirectURL:  "http://localhost:8080/api/v1/auth/oidc/callback",
	}, srv.Client())

	verifier, challenge, err := GeneratePKCE()
	if err != nil {
		t.Fatalf("GeneratePKCE: %v", err)
	}
	state, err := GenerateState()
	if err != nil {
		t.Fatalf("GenerateState: %v", err)
	}

	authURL, err := client.AuthURL(context.Background(), state, challenge)
	if err != nil || !strings.Contains(authURL, "code_challenge_method=S256") || !strings.Contains(authURL, "state="+state) {
		t.Fatalf("AuthURL unexpected: %q err=%v", authURL, err)
	}

	id, err := client.ExchangeAndUserInfo(context.Background(), "code-123", verifier)
	if err != nil {
		t.Fatalf("ExchangeAndUserInfo: %v", err)
	}
	if gotVerifier != verifier {
		t.Fatalf("code_verifier mismatch: got %q want %q", gotVerifier, verifier)
	}
	if id.Username != "alice" || id.Email != "alice@example.org" || id.Subject != "sub-42" {
		t.Fatalf("unexpected OIDCIdentity: %+v", id)
	}
}
