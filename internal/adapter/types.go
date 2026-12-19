package adapter

// Manifest describes a declarative YAML publisher adapter (schema_version: 1).
type Manifest struct {
	SchemaVersion int                `yaml:"schema_version" json:"schema_version"`
	ID            string             `yaml:"id" json:"id"`
	Name          string             `yaml:"name" json:"name"`
	Homepage      string             `yaml:"homepage,omitempty" json:"homepage,omitempty"`
	Domains       []string           `yaml:"domains,omitempty" json:"domains,omitempty"`
	Language      string             `yaml:"language,omitempty" json:"language,omitempty"`
	IsWireService bool               `yaml:"is_wire_service" json:"is_wire_service"`
	Defaults      ManifestDefaults   `yaml:"defaults,omitempty" json:"defaults,omitempty"`
	RateLimit     ManifestRateLimit  `yaml:"rate_limit,omitempty" json:"rate_limit,omitempty"`
	Feeds         []ManifestFeed     `yaml:"feeds,omitempty" json:"feeds,omitempty"`
	Extraction    ManifestExtraction `yaml:"extraction,omitempty" json:"extraction,omitempty"`
	Auth          ManifestAuth       `yaml:"auth,omitempty" json:"auth,omitempty"`
}

// ManifestDefaults holds default outlet metadata defined by an adapter.
type ManifestDefaults struct {
	Lean        string   `yaml:"lean,omitempty" json:"lean,omitempty"`
	Factuality  *float64 `yaml:"factuality,omitempty" json:"factuality,omitempty"`
	Ownership   *string  `yaml:"ownership,omitempty" json:"ownership,omitempty"`
	FundingType *string  `yaml:"funding_type,omitempty" json:"funding_type,omitempty"`
	Country     *string  `yaml:"country,omitempty" json:"country,omitempty"`
}

// ManifestRateLimit configures polling politeness limits for an outlet.
type ManifestRateLimit struct {
	RequestsPerMinute int    `yaml:"requests_per_minute,omitempty" json:"requests_per_minute,omitempty"`
	Burst             int    `yaml:"burst,omitempty" json:"burst,omitempty"`
	MinPollInterval   string `yaml:"min_poll_interval,omitempty" json:"min_poll_interval,omitempty"`
	UserAgent         string `yaml:"user_agent,omitempty" json:"user_agent,omitempty"`
	RespectRetryAfter bool   `yaml:"respect_retry_after,omitempty" json:"respect_retry_after,omitempty"`
}

// ManifestFeed defines a public RSS/Atom/sitemap endpoint bundled with an adapter.
type ManifestFeed struct {
	ID           string `yaml:"id" json:"id"`
	Name         string `yaml:"name" json:"name"`
	URL          string `yaml:"url" json:"url"`
	Category     string `yaml:"category,omitempty" json:"category,omitempty"`
	PollInterval string `yaml:"poll_interval,omitempty" json:"poll_interval,omitempty"`
}

// ManifestExtraction configures background and on-demand article extraction.
type ManifestExtraction struct {
	Strategy         []string           `yaml:"strategy,omitempty" json:"strategy,omitempty"`
	BackgroundMode   string             `yaml:"background_mode,omitempty" json:"background_mode,omitempty"`
	OnDemandStrategy []string           `yaml:"on_demand_strategy,omitempty" json:"on_demand_strategy,omitempty"`
	Selectors        ManifestSelectors  `yaml:"selectors,omitempty" json:"selectors,omitempty"`
	URLCleanup       ManifestURLCleanup `yaml:"url_cleanup,omitempty" json:"url_cleanup,omitempty"`
}

// ManifestSelectors defines CSS selector fallbacks for article extraction.
type ManifestSelectors struct {
	Headline    []string `yaml:"headline,omitempty" json:"headline,omitempty"`
	Byline      []string `yaml:"byline,omitempty" json:"byline,omitempty"`
	PublishedAt []string `yaml:"published_at,omitempty" json:"published_at,omitempty"`
	Body        []string `yaml:"body,omitempty" json:"body,omitempty"`
	Remove      []string `yaml:"remove,omitempty" json:"remove,omitempty"`
}

// ManifestURLCleanup configures URL query parameter stripping rules.
type ManifestURLCleanup struct {
	StripQueryParams []string `yaml:"strip_query_params,omitempty" json:"strip_query_params,omitempty"`
}

// ManifestAuth configures optional on-demand credential lookup via the vault.
type ManifestAuth struct {
	Mode               string `yaml:"mode,omitempty" json:"mode,omitempty"`
	AuthCookieVaultKey string `yaml:"auth_cookie_vault_key,omitempty" json:"auth_cookie_vault_key,omitempty"`
	OnMissingSecret    string `yaml:"on_missing_secret,omitempty" json:"on_missing_secret,omitempty"`
	OnHTTP401403       string `yaml:"on_http_401_403,omitempty" json:"on_http_401_403,omitempty"`
}

// RatingPackManifest describes an imported or built-in YAML/JSON rating pack.
type RatingPackManifest struct {
	SchemaVersion int               `yaml:"schema_version" json:"schema_version"`
	PackID        string            `yaml:"pack_id" json:"pack_id"`
	Name          string            `yaml:"name" json:"name"`
	Version       string            `yaml:"version" json:"version"`
	License       string            `yaml:"license,omitempty" json:"license,omitempty"`
	Maintainer    string            `yaml:"maintainer,omitempty" json:"maintainer,omitempty"`
	Priority      int               `yaml:"priority" json:"priority"`
	Enabled       *bool             `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Disclaimer    string            `yaml:"disclaimer,omitempty" json:"disclaimer,omitempty"`
	Sources       []RatingPackEntry `yaml:"sources" json:"sources"`
}

// IsEnabled reports whether the rating pack participates in rating resolution.
// Packs without an explicit enabled flag default to true.
func (p RatingPackManifest) IsEnabled() bool {
	return p.Enabled == nil || *p.Enabled
}

// RatingPackEntry holds rating and ownership metadata for a single publisher domain.
type RatingPackEntry struct {
	Domain        string   `yaml:"domain" json:"domain"`
	DisplayName   string   `yaml:"display_name,omitempty" json:"display_name,omitempty"`
	Lean          string   `yaml:"lean,omitempty" json:"lean,omitempty"`
	Factuality    *float64 `yaml:"factuality,omitempty" json:"factuality,omitempty"`
	IsWireService *bool    `yaml:"is_wire_service,omitempty" json:"is_wire_service,omitempty"`
	Ownership     *string  `yaml:"ownership,omitempty" json:"ownership,omitempty"`
	FundingType   *string  `yaml:"funding_type,omitempty" json:"funding_type,omitempty"`
	SourceURL     string   `yaml:"source_url,omitempty" json:"source_url,omitempty"`
}

// ResolvedRating contains effective outlet metadata after applying precedence rules.
type ResolvedRating struct {
	SourceID      string            `json:"source_id"`
	DisplayName   string            `json:"display_name"`
	Domain        string            `json:"domain"`
	Lean          string            `json:"lean"`
	Factuality    *float64          `json:"factuality,omitempty"`
	Ownership     *string           `json:"ownership,omitempty"`
	FundingType   *string           `json:"funding_type,omitempty"`
	IsWireService bool              `json:"is_wire_service"`
	FieldSources  map[string]string `json:"field_sources"`
}
