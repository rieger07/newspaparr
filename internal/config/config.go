package config

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config holds runtime settings loaded from NEWSPAPARR_* environment variables.
type Config struct {
	ListenAddr            string
	ConfigDir             string
	ArchiveDir            string
	AdaptersDir           string
	RatingPacksDir        string
	DBPath                string
	MasterKey             string
	MasterKeyFile         string
	AuthTrustProxyHeaders bool
	TrustedProxies        []netip.Prefix
	AllowPrivateEgress    []netip.Prefix
	RetentionDays         int
	LogLevel              string
	PollEnabled           bool
	AdminUsername         string
	AdminPassword         string
	MLEndpoint            string
	MLEmbedModel          string
	MLChatModel           string
	MLAPIKey              string
	OIDCIssuer            string
	OIDCClientID          string
	OIDCClientSecret      string
	OIDCRedirectURL       string
	ProxyURLs             []string
	BrowserSidecarURL     string
}

// Load reads environment variables, applies defaults, and ensures runtime directories exist.
func Load() (*Config, error) {
	configDir := envString("NEWSPAPARR_CONFIG_DIR", "./data/config")
	archiveDir := envString("NEWSPAPARR_ARCHIVE_DIR", "./data/archive")

	retentionDays, err := envInt("NEWSPAPARR_RETENTION_DAYS", 30)
	if err != nil {
		return nil, fmt.Errorf("NEWSPAPARR_RETENTION_DAYS: %w", err)
	}
	if retentionDays < 1 {
		return nil, fmt.Errorf("NEWSPAPARR_RETENTION_DAYS must be >= 1, got %d", retentionDays)
	}

	trustProxy, err := envBool("NEWSPAPARR_AUTH_TRUST_PROXY_HEADERS", false)
	if err != nil {
		return nil, fmt.Errorf("NEWSPAPARR_AUTH_TRUST_PROXY_HEADERS: %w", err)
	}

	pollEnabled, err := envBool("NEWSPAPARR_POLL_ENABLED", true)
	if err != nil {
		return nil, fmt.Errorf("NEWSPAPARR_POLL_ENABLED: %w", err)
	}

	trustedProxies, err := ParsePrefixes(os.Getenv("NEWSPAPARR_TRUSTED_PROXIES"))
	if err != nil {
		return nil, fmt.Errorf("NEWSPAPARR_TRUSTED_PROXIES: %w", err)
	}

	allowPrivate, err := ParsePrefixes(os.Getenv("NEWSPAPARR_ALLOW_PRIVATE_EGRESS"))
	if err != nil {
		return nil, fmt.Errorf("NEWSPAPARR_ALLOW_PRIVATE_EGRESS: %w", err)
	}

	cfg := &Config{
		ListenAddr:            envString("NEWSPAPARR_LISTEN_ADDR", ":8080"),
		ConfigDir:             configDir,
		ArchiveDir:            archiveDir,
		AdaptersDir:           envString("NEWSPAPARR_ADAPTERS_DIR", filepath.Join(configDir, "adapters")),
		RatingPacksDir:        envString("NEWSPAPARR_RATING_PACKS_DIR", filepath.Join(configDir, "ratingpacks")),
		DBPath:                envString("NEWSPAPARR_DB_PATH", filepath.Join(configDir, "newspaparr.db")),
		MasterKey:             strings.TrimSpace(os.Getenv("NEWSPAPARR_MASTER_KEY")),
		MasterKeyFile:         envString("NEWSPAPARR_MASTER_KEY_FILE", filepath.Join(configDir, "master.key")),
		AuthTrustProxyHeaders: trustProxy,
		TrustedProxies:        trustedProxies,
		AllowPrivateEgress:    allowPrivate,
		RetentionDays:         retentionDays,
		LogLevel:              strings.ToLower(envString("NEWSPAPARR_LOG_LEVEL", "info")),
		PollEnabled:           pollEnabled,
		AdminUsername:         envString("NEWSPAPARR_ADMIN_USERNAME", "admin"),
		AdminPassword:         os.Getenv("NEWSPAPARR_ADMIN_PASSWORD"),
		MLEndpoint:            strings.TrimRight(strings.TrimSpace(os.Getenv("NEWSPAPARR_ML_ENDPOINT")), "/"),
		MLEmbedModel:          envString("NEWSPAPARR_ML_EMBED_MODEL", "nomic-embed-text"),
		MLChatModel:           strings.TrimSpace(os.Getenv("NEWSPAPARR_ML_CHAT_MODEL")),
		MLAPIKey:              strings.TrimSpace(os.Getenv("NEWSPAPARR_ML_API_KEY")),
		OIDCIssuer:            strings.TrimRight(strings.TrimSpace(os.Getenv("NEWSPAPARR_OIDC_ISSUER")), "/"),
		OIDCClientID:          strings.TrimSpace(os.Getenv("NEWSPAPARR_OIDC_CLIENT_ID")),
		OIDCClientSecret:      strings.TrimSpace(os.Getenv("NEWSPAPARR_OIDC_CLIENT_SECRET")),
		OIDCRedirectURL:       strings.TrimSpace(os.Getenv("NEWSPAPARR_OIDC_REDIRECT_URL")),
		ProxyURLs:             parseCSV(os.Getenv("NEWSPAPARR_PROXY_URLS")),
		BrowserSidecarURL:     strings.TrimRight(strings.TrimSpace(os.Getenv("NEWSPAPARR_BROWSER_SIDECAR_URL")), "/"),
	}

	for _, dir := range []string{cfg.ConfigDir, cfg.ArchiveDir, cfg.AdaptersDir, cfg.RatingPacksDir, filepath.Dir(cfg.DBPath)} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, fmt.Errorf("create directory %s: %w", dir, err)
		}
	}

	return cfg, nil
}

// ParsePrefixes parses comma-separated CIDR blocks or single IP addresses.
func ParsePrefixes(raw string) ([]netip.Prefix, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}

	parts := strings.Split(trimmed, ",")
	out := make([]netip.Prefix, 0, len(parts))
	for _, p := range parts {
		token := strings.TrimSpace(p)
		if token == "" {
			continue
		}
		if strings.Contains(token, "/") {
			pfx, err := netip.ParsePrefix(token)
			if err != nil {
				return nil, fmt.Errorf("invalid CIDR %q: %w", token, err)
			}
			out = append(out, pfx.Masked())
			continue
		}
		addr, err := netip.ParseAddr(token)
		if err != nil {
			return nil, fmt.Errorf("invalid IP address %q: %w", token, err)
		}
		addr = addr.Unmap()
		out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return out, nil
}

func parseCSV(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	parts := strings.Split(trimmed, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if tok := strings.TrimSpace(p); tok != "" {
			out = append(out, tok)
		}
	}
	return out
}

func envString(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}

func envInt(key string, fallback int) (int, error) {
	v, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(v) == "" {
		return fallback, nil
	}
	return strconv.Atoi(strings.TrimSpace(v))
}

func envBool(key string, fallback bool) (bool, error) {
	v, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(v) == "" {
		return fallback, nil
	}
	return strconv.ParseBool(strings.TrimSpace(v))
}
