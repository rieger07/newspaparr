package db

// User represents a row in the users table.
type User struct {
	ID            string
	Username      string
	Email         *string
	PasswordHash  *string
	Role          string
	IsActive      bool
	TOTPSecretRef *string
	CreatedAt     int64
	UpdatedAt     int64
}

// Source represents a news publisher outlet.
type Source struct {
	ID                string   `json:"id"`
	AdapterID         *string  `json:"adapter_id,omitempty"`
	DisplayName       string   `json:"display_name"`
	Domain            string   `json:"domain"`
	HomepageURL       *string  `json:"homepage_url,omitempty"`
	Country           *string  `json:"country,omitempty"`
	Language          string   `json:"language"`
	IsWireService     bool     `json:"is_wire_service"`
	DefaultLean       string   `json:"default_lean"`
	DefaultFactuality *float64 `json:"default_factuality,omitempty"`
	DefaultOwnership  *string  `json:"default_ownership,omitempty"`
	DefaultFunding    *string  `json:"default_funding,omitempty"`
	CreatedAt         int64    `json:"created_at"`
	UpdatedAt         int64    `json:"updated_at"`
}

// RatingPack represents an imported community or starter rating pack.
type RatingPack struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Version     string  `json:"version"`
	License     *string `json:"license,omitempty"`
	Maintainer  *string `json:"maintainer,omitempty"`
	Priority    int     `json:"priority"`
	Enabled     bool    `json:"enabled"`
	EntriesJSON string  `json:"entries_json"`
	SourceFile  *string `json:"source_file,omitempty"`
	ImportedAt  int64   `json:"imported_at"`
	UpdatedAt   int64   `json:"updated_at"`
}

// RatingOverride represents a user-scoped metadata override for a source.
type RatingOverride struct {
	UserID        string   `json:"user_id"`
	SourceID      string   `json:"source_id"`
	Lean          *string  `json:"lean,omitempty"`
	Factuality    *float64 `json:"factuality,omitempty"`
	Ownership     *string  `json:"ownership,omitempty"`
	FundingType   *string  `json:"funding_type,omitempty"`
	IsWireService *bool    `json:"is_wire_service,omitempty"`
	Notes         *string  `json:"notes,omitempty"`
	UpdatedAt     int64    `json:"updated_at"`
}

// Feed represents a subscribed RSS/Atom/sitemap endpoint.
type Feed struct {
	ID                  string  `json:"id"`
	SourceID            string  `json:"source_id"`
	Name                string  `json:"name"`
	URL                 string  `json:"url"`
	FeedType            string  `json:"feed_type"`
	Category            string  `json:"category"`
	PollIntervalSeconds int     `json:"poll_interval_seconds"`
	Enabled             bool    `json:"enabled"`
	ETag                *string `json:"etag,omitempty"`
	LastModified        *string `json:"last_modified,omitempty"`
	LastCheckedAt       *int64  `json:"last_checked_at,omitempty"`
	LastSuccessAt       *int64  `json:"last_success_at,omitempty"`
	LastHTTPStatus      *int    `json:"last_http_status,omitempty"`
	ConsecutiveFailures int     `json:"consecutive_failures"`
	NextPollAt          int64   `json:"next_poll_at"`
	LastError           *string `json:"last_error,omitempty"`
	CreatedAt           int64   `json:"created_at"`
	UpdatedAt           int64   `json:"updated_at"`
}

// FeedPollResult holds status fields persisted after polling a feed.
type FeedPollResult struct {
	CheckedAt           int64
	SuccessAt           *int64
	HTTPStatus          int
	ETag                *string
	LastModified        *string
	ConsecutiveFailures int
	NextPollAt          int64
	LastError           *string
}

// Article represents an ingested article record.
type Article struct {
	ID                  string  `json:"id"`
	SourceID            string  `json:"source_id"`
	FeedID              *string `json:"feed_id,omitempty"`
	ClusterID           *string `json:"cluster_id,omitempty"`
	CanonicalURL        string  `json:"canonical_url"`
	ExternalGUID        *string `json:"external_guid,omitempty"`
	URLSlugTokens       string  `json:"url_slug_tokens"`
	Headline            string  `json:"headline"`
	LeadText            string  `json:"lead_text"`
	BodyText            *string `json:"body_text,omitempty"`
	Byline              *string `json:"byline,omitempty"`
	ImageURL            *string `json:"image_url,omitempty"`
	CategoriesJSON      string  `json:"categories_json"`
	EntitiesJSON        string  `json:"entities_json"`
	ContentSHA256       string  `json:"content_sha256"`
	SimHash             *int64  `json:"simhash,omitempty"`
	MinHashBlob         []byte  `json:"-"`
	IsWireReprint       bool    `json:"is_wire_reprint"`
	WireParentArticleID *string `json:"wire_parent_article_id,omitempty"`
	PaywallHint         bool    `json:"paywall_hint"`
	PublishedAt         int64   `json:"published_at"`
	FetchedAt           int64   `json:"fetched_at"`
	SourceName          string  `json:"source_name,omitempty"`
	SourceDomain        string  `json:"source_domain,omitempty"`
	Rank                float64 `json:"rank,omitempty"`
}

// Cluster represents a canonical story cluster across one or more articles.
type Cluster struct {
	ID                 string   `json:"id"`
	Headline           string   `json:"headline"`
	HeadlineOrigin     string   `json:"headline_origin"`
	HeadlineArticleID  *string  `json:"headline_article_id,omitempty"`
	PrimaryCategory    string   `json:"primary_category"`
	EntitiesJSON       string   `json:"entities_json"`
	KeywordsJSON       string   `json:"keywords_json"`
	ArticleCount       int      `json:"article_count"`
	CountedSourceCount int      `json:"counted_source_count"`
	WireReprintCount   int      `json:"wire_reprint_count"`
	LeftCount          int      `json:"left_count"`
	LeanLeftCount      int      `json:"lean_left_count"`
	CenterCount        int      `json:"center_count"`
	LeanRightCount     int      `json:"lean_right_count"`
	RightCount         int      `json:"right_count"`
	UnknownCount       int      `json:"unknown_count"`
	AvgFactuality      *float64 `json:"avg_factuality,omitempty"`
	BlindspotSide      *string  `json:"blindspot_side,omitempty"`
	VelocityScore      float64  `json:"velocity_score"`
	TrendingScore      float64  `json:"trending_score"`
	FirstPublishedAt   int64    `json:"first_published_at"`
	LastPublishedAt    int64    `json:"last_published_at"`
	CreatedAt          int64    `json:"created_at"`
	UpdatedAt          int64    `json:"updated_at"`
}

// ClusterFilter specifies faceted query filters and sorting for listing clusters.
type ClusterFilter struct {
	Category      string
	BlindspotMode string // "", "true", "left", "right"
	LeanBucket    string // "", "left", "lean_left", "center", "lean_right", "right"
	MinFactuality *float64
	SourceID      string
	SinceEpoch    int64
	Query         string
	Sort          string // "trending", "recent", "sources"
	Limit         int
	Offset        int
}

// UserPreferences holds user-scoped Blindspot, filtering, quiet-hours, and digest settings.
type UserPreferences struct {
	UserID              string  `json:"user_id"`
	BlindspotMinSources int     `json:"blindspot_min_sources"`
	BlindspotLowPct     float64 `json:"blindspot_low_pct"`
	BlindspotHighPct    float64 `json:"blindspot_high_pct"`
	MinFactuality       float64 `json:"min_factuality"`
	QuietHoursJSON      *string `json:"quiet_hours_json,omitempty"`
	DigestScheduleJSON  *string `json:"digest_schedule_json,omitempty"`
	MLHeadlinesEnabled  bool    `json:"ml_headlines_enabled"`
	UpdatedAt           int64   `json:"updated_at"`
}

// NotificationChannel represents a user-configured alert delivery target.
type NotificationChannel struct {
	ID           string  `json:"id"`
	UserID       string  `json:"user_id"`
	Name         string  `json:"name"`
	ChannelType  string  `json:"channel_type"`
	ConfigJSON   string  `json:"config_json"`
	SecretRef    *string `json:"secret_ref,omitempty"`
	RSSTokenHash *string `json:"-"`
	Enabled      bool    `json:"enabled"`
	CreatedAt    int64   `json:"created_at"`
	UpdatedAt    int64   `json:"updated_at"`
}

// AlertRule defines criteria and targets for triggering cluster alerts.
type AlertRule struct {
	ID                string `json:"id"`
	UserID            string `json:"user_id"`
	Name              string `json:"name"`
	Enabled           bool   `json:"enabled"`
	CriteriaJSON      string `json:"criteria_json"`
	ChannelIDsJSON    string `json:"channel_ids_json"`
	AutoArchive       bool   `json:"auto_archive"`
	AutoArchiveFormat string `json:"auto_archive_format"`
	CooldownSeconds   int    `json:"cooldown_seconds"`
	LastTriggeredAt   *int64 `json:"last_triggered_at,omitempty"`
	CreatedAt         int64  `json:"created_at"`
	UpdatedAt         int64  `json:"updated_at"`
}

// AlertDelivery records an alert dispatch attempt or suppression result.
type AlertDelivery struct {
	ID              string  `json:"id"`
	UserID          string  `json:"user_id"`
	RuleID          *string `json:"rule_id,omitempty"`
	RuleName        *string `json:"rule_name,omitempty"`
	ChannelID       *string `json:"channel_id,omitempty"`
	ChannelName     *string `json:"channel_name,omitempty"`
	ClusterID       *string `json:"cluster_id,omitempty"`
	ClusterHeadline *string `json:"cluster_headline,omitempty"`
	DedupeKey       string  `json:"dedupe_key"`
	Status          string  `json:"status"`
	ErrorMessage    *string `json:"error_message,omitempty"`
	SentAt          *int64  `json:"sent_at,omitempty"`
	CreatedAt       int64   `json:"created_at"`
}

// FTSCandidate pairs an article with its raw SQLite FTS5 BM25 score (more negative = better match).
type FTSCandidate struct {
	Article Article
	BM25    float64
}

// DBStats reports lightweight row counts and schema version for health endpoints.
type DBStats struct {
	SchemaVersion string `json:"schema_version"`
	Sources       int    `json:"sources"`
	Feeds         int    `json:"feeds"`
	Articles      int    `json:"articles"`
	Clusters      int    `json:"clusters"`
	RatingPacks   int    `json:"rating_packs"`
}

// Session represents an authenticated opaque browser session.
type Session struct {
	ID         string
	UserID     string
	UserAgent  *string
	IPAddress  *string
	ExpiresAt  int64
	CreatedAt  int64
	LastSeenAt int64
}

// APIKeyRecord represents a scoped API key stored in SQLite (SHA-256 hash only).
type APIKeyRecord struct {
	ID         string  `json:"id"`
	UserID     string  `json:"user_id"`
	Name       string  `json:"name"`
	KeyPrefix  string  `json:"key_prefix"`
	KeyHash    string  `json:"-"`
	ScopesJSON string  `json:"scopes_json"`
	LastUsedAt *int64  `json:"last_used_at,omitempty"`
	ExpiresAt  *int64  `json:"expires_at,omitempty"`
	CreatedAt  int64   `json:"created_at"`
}

// VaultSecretMeta exposes non-sensitive metadata for an encrypted vault entry.
type VaultSecretMeta struct {
	ID         string `json:"id"`
	Scope      string `json:"scope"`
	KeyName    string `json:"key_name"`
	KeyVersion int    `json:"key_version"`
	CreatedAt  int64  `json:"created_at"`
	UpdatedAt  int64  `json:"updated_at"`
}

// VaultSecretRecord includes the encrypted AES-256-GCM envelope alongside metadata.
type VaultSecretRecord struct {
	VaultSecretMeta
	UserID     string
	Nonce      []byte
	Ciphertext []byte
}

// UserArticleState stores per-user read and starred flags for an article.
type UserArticleState struct {
	UserID    string `json:"user_id"`
	ArticleID string `json:"article_id"`
	IsRead    bool   `json:"is_read"`
	IsStarred bool   `json:"is_starred"`
	ReadAt    *int64 `json:"read_at,omitempty"`
	StarredAt *int64 `json:"starred_at,omitempty"`
	UpdatedAt int64  `json:"updated_at"`
}

// Archive represents a saved Markdown/PDF reader-mode snapshot.
type Archive struct {
	ID              string  `json:"id"`
	UserID          string  `json:"user_id"`
	ArticleID       string  `json:"article_id"`
	ArticleHeadline string  `json:"article_headline"`
	SourceName      string  `json:"source_name"`
	Format          string  `json:"format"`
	Status          string  `json:"status"`
	MarkdownPath    *string `json:"markdown_path,omitempty"`
	PDFPath         *string `json:"pdf_path,omitempty"`
	AssetsDir       *string `json:"assets_dir,omitempty"`
	TotalBytes      int64   `json:"total_bytes"`
	ContentSHA256   *string `json:"content_sha256,omitempty"`
	RemoteProvider  *string `json:"remote_provider,omitempty"`
	RemoteFileID    *string `json:"remote_file_id,omitempty"`
	RemoteSyncedAt  *int64  `json:"remote_synced_at,omitempty"`
	ErrorMessage    *string `json:"error_message,omitempty"`
	CreatedAt       int64   `json:"created_at"`
	UpdatedAt       int64   `json:"updated_at"`
}

// Job represents a persisted background task in the SQLite job queue.
type Job struct {
	ID          string
	JobType     string
	PayloadJSON string
	Status      string
	Priority    int
	Attempts    int
	MaxAttempts int
	RunAfter    int64
	LockedUntil *int64
	LastError   *string
	CreatedAt   int64
	UpdatedAt   int64
}

// RetentionReport summarizes rows removed by a retention pruning pass.
type RetentionReport struct {
	ArticlesDeleted int64 `json:"articles_deleted"`
	ClustersDeleted int64 `json:"clusters_deleted"`
	SessionsDeleted int64 `json:"sessions_deleted"`
	JobsDeleted     int64 `json:"jobs_deleted"`
}
