package config

import (
	"net/netip"
	"path/filepath"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("NEWSPAPARR_CONFIG_DIR", filepath.Join(tmp, "config"))
	t.Setenv("NEWSPAPARR_ARCHIVE_DIR", filepath.Join(tmp, "archive"))
	t.Setenv("NEWSPAPARR_LISTEN_ADDR", "")
	t.Setenv("NEWSPAPARR_RETENTION_DAYS", "")
	t.Setenv("NEWSPAPARR_AUTH_TRUST_PROXY_HEADERS", "")
	t.Setenv("NEWSPAPARR_POLL_ENABLED", "")
	t.Setenv("NEWSPAPARR_TRUSTED_PROXIES", "")
	t.Setenv("NEWSPAPARR_ALLOW_PRIVATE_EGRESS", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.ListenAddr != ":8080" {
		t.Fatalf("ListenAddr = %q, want :8080", cfg.ListenAddr)
	}
	if cfg.RetentionDays != 30 {
		t.Fatalf("RetentionDays = %d, want 30", cfg.RetentionDays)
	}
	if !cfg.PollEnabled {
		t.Fatalf("PollEnabled = false, want true")
	}
	if cfg.AuthTrustProxyHeaders {
		t.Fatalf("AuthTrustProxyHeaders = true, want false")
	}
	if cfg.DBPath != filepath.Join(tmp, "config", "newspaparr.db") {
		t.Fatalf("DBPath = %q", cfg.DBPath)
	}
}

func TestLoadOverridesAndPrefixes(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("NEWSPAPARR_CONFIG_DIR", filepath.Join(tmp, "cfg"))
	t.Setenv("NEWSPAPARR_ARCHIVE_DIR", filepath.Join(tmp, "arc"))
	t.Setenv("NEWSPAPARR_LISTEN_ADDR", "127.0.0.1:9090")
	t.Setenv("NEWSPAPARR_RETENTION_DAYS", "14")
	t.Setenv("NEWSPAPARR_POLL_ENABLED", "false")
	t.Setenv("NEWSPAPARR_AUTH_TRUST_PROXY_HEADERS", "true")
	t.Setenv("NEWSPAPARR_TRUSTED_PROXIES", "10.0.0.1, 172.16.0.0/12")
	t.Setenv("NEWSPAPARR_ALLOW_PRIVATE_EGRESS", "192.168.1.10, ::1")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.ListenAddr != "127.0.0.1:9090" || cfg.RetentionDays != 14 || cfg.PollEnabled || !cfg.AuthTrustProxyHeaders {
		t.Fatalf("unexpected override values: %+v", cfg)
	}
	if len(cfg.TrustedProxies) != 2 {
		t.Fatalf("len(TrustedProxies) = %d, want 2", len(cfg.TrustedProxies))
	}
	if !cfg.TrustedProxies[0].Contains(netip.MustParseAddr("10.0.0.1")) {
		t.Fatalf("expected 10.0.0.1 match")
	}
	if !cfg.TrustedProxies[1].Contains(netip.MustParseAddr("172.20.5.5")) {
		t.Fatalf("expected 172.16.0.0/12 match")
	}
	if len(cfg.AllowPrivateEgress) != 2 {
		t.Fatalf("len(AllowPrivateEgress) = %d, want 2", len(cfg.AllowPrivateEgress))
	}
}

func TestParsePrefixesRejectsInvalid(t *testing.T) {
	cases := []string{"not-an-ip", "10.0.0.0/99", "999.1.1.1"}
	for _, tc := range cases {
		if _, err := ParsePrefixes(tc); err == nil {
			t.Errorf("ParsePrefixes(%q) expected error, got nil", tc)
		}
	}
}

func TestLoadRejectsInvalidRetention(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("NEWSPAPARR_CONFIG_DIR", filepath.Join(tmp, "cfg"))
	t.Setenv("NEWSPAPARR_ARCHIVE_DIR", filepath.Join(tmp, "arc"))
	t.Setenv("NEWSPAPARR_RETENTION_DAYS", "0")

	if _, err := Load(); err == nil {
		t.Fatal("expected error for retention days 0")
	}
}

func TestLoadWorkstream6OptionalEnv(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("NEWSPAPARR_CONFIG_DIR", filepath.Join(tmp, "cfg"))
	t.Setenv("NEWSPAPARR_ARCHIVE_DIR", filepath.Join(tmp, "arc"))
	t.Setenv("NEWSPAPARR_ML_ENDPOINT", "http://127.0.0.1:11434/v1/")
	t.Setenv("NEWSPAPARR_ML_EMBED_MODEL", "bge-small")
	t.Setenv("NEWSPAPARR_ML_CHAT_MODEL", "llama3.2")
	t.Setenv("NEWSPAPARR_ML_API_KEY", "sk-local")
	t.Setenv("NEWSPAPARR_OIDC_ISSUER", "https://sso.example.org/")
	t.Setenv("NEWSPAPARR_OIDC_CLIENT_ID", "newspaparr")
	t.Setenv("NEWSPAPARR_OIDC_CLIENT_SECRET", "oidc-secret")
	t.Setenv("NEWSPAPARR_OIDC_REDIRECT_URL", "http://localhost:8080/api/v1/auth/oidc/callback")
	t.Setenv("NEWSPAPARR_PROXY_URLS", "http://proxy1:8080, http://proxy2:8080")
	t.Setenv("NEWSPAPARR_BROWSER_SIDECAR_URL", "http://browser:3000/")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.MLEndpoint != "http://127.0.0.1:11434/v1" || cfg.MLEmbedModel != "bge-small" || cfg.MLChatModel != "llama3.2" || cfg.MLAPIKey != "sk-local" {
		t.Fatalf("unexpected ML config: %+v", cfg)
	}
	if cfg.OIDCIssuer != "https://sso.example.org" || cfg.OIDCClientID != "newspaparr" {
		t.Fatalf("unexpected OIDC config: %+v", cfg)
	}
	if len(cfg.ProxyURLs) != 2 || cfg.ProxyURLs[0] != "http://proxy1:8080" || cfg.ProxyURLs[1] != "http://proxy2:8080" {
		t.Fatalf("unexpected ProxyURLs: %+v", cfg.ProxyURLs)
	}
	if cfg.BrowserSidecarURL != "http://browser:3000" {
		t.Fatalf("unexpected BrowserSidecarURL: %q", cfg.BrowserSidecarURL)
	}
}
