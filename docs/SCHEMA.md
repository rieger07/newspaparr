# Newspaparr SQLite Schema

Newspaparr uses SQLite exclusively (`journal_mode=WAL`, FTS5 BM25 search, and `auto_vacuum=INCREMENTAL`). Every user-scoped table includes `user_id` from P0 so multi-user support in P2 requires no destructive migrations.

---

## 1. Connection PRAGMAs

Apply `auto_vacuum = INCREMENTAL` before creating tables on a new database file. Apply all remaining PRAGMAs on every connection opened by the Go writer and reader pools.

```sql
PRAGMA auto_vacuum = INCREMENTAL;
PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA foreign_keys = ON;
PRAGMA busy_timeout = 5000;
PRAGMA temp_store = MEMORY;
```

---

## 2. Core DDL

### 2.1 Identity & Preferences

```sql
CREATE TABLE users (
    id              TEXT PRIMARY KEY,              -- UUIDv7 or ULID
    username        TEXT NOT NULL UNIQUE COLLATE NOCASE,
    email           TEXT UNIQUE COLLATE NOCASE,
    password_hash   TEXT,                          -- Argon2id PHC string; NULL if proxy/OIDC-only
    role            TEXT NOT NULL DEFAULT 'user' CHECK (role IN ('admin', 'user')),
    is_active       INTEGER NOT NULL DEFAULT 1 CHECK (is_active IN (0, 1)),
    totp_secret_ref TEXT,                          -- Optional P2 vault key reference
    created_at      INTEGER NOT NULL,              -- Unix epoch seconds (UTC)
    updated_at      INTEGER NOT NULL
);

CREATE TABLE sessions (
    id              TEXT PRIMARY KEY,              -- SHA-256 hash of opaque session token
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    user_agent      TEXT,
    ip_address      TEXT,
    expires_at      INTEGER NOT NULL,
    created_at      INTEGER NOT NULL,
    last_seen_at    INTEGER NOT NULL
);
CREATE INDEX idx_sessions_user ON sessions(user_id);
CREATE INDEX idx_sessions_expires ON sessions(expires_at);

CREATE TABLE api_keys (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    key_prefix      TEXT NOT NULL,                 -- First chars for display (e.g. np_live_a1b2)
    key_hash        TEXT NOT NULL UNIQUE,          -- SHA-256 hash of full API key
    scopes_json     TEXT NOT NULL DEFAULT '["read"]',
    last_used_at    INTEGER,
    expires_at      INTEGER,
    created_at      INTEGER NOT NULL
);
CREATE INDEX idx_api_keys_user ON api_keys(user_id);

CREATE TABLE user_preferences (
    user_id                 TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    blindspot_min_sources   INTEGER NOT NULL DEFAULT 5 CHECK (blindspot_min_sources >= 2),
    blindspot_low_pct       REAL NOT NULL DEFAULT 0.20 CHECK (blindspot_low_pct >= 0.0 AND blindspot_low_pct <= 0.5),
    blindspot_high_pct      REAL NOT NULL DEFAULT 0.33 CHECK (blindspot_high_pct >= 0.1 AND blindspot_high_pct <= 1.0),
    min_factuality          REAL NOT NULL DEFAULT 0.0 CHECK (min_factuality >= 0.0 AND min_factuality <= 1.0),
    followed_topics_json    TEXT NOT NULL DEFAULT '[]',
    muted_keywords_json     TEXT NOT NULL DEFAULT '[]',
    muted_source_ids_json   TEXT NOT NULL DEFAULT '[]',
    quiet_hours_json        TEXT,                  -- e.g. {"tz":"America/New_York","start":"22:00","end":"07:00"}
    digest_schedule_json    TEXT,                  -- e.g. {"morning":"07:30","evening":"18:30"}
    ml_headlines_enabled    INTEGER NOT NULL DEFAULT 0 CHECK (ml_headlines_enabled IN (0, 1)),
    updated_at              INTEGER NOT NULL
);
```

### 2.2 Sources, Rating Packs & Feeds

```sql
CREATE TABLE sources (
    id                  TEXT PRIMARY KEY,          -- Canonical slug (e.g. apnews.com)
    adapter_id          TEXT,                      -- Matching YAML adapter ID if present
    display_name        TEXT NOT NULL,
    domain              TEXT NOT NULL UNIQUE COLLATE NOCASE,
    homepage_url        TEXT,
    country             TEXT,
    language            TEXT NOT NULL DEFAULT 'en',
    is_wire_service     INTEGER NOT NULL DEFAULT 0 CHECK (is_wire_service IN (0, 1)),
    default_lean        TEXT NOT NULL DEFAULT 'unknown'
                        CHECK (default_lean IN ('left', 'lean_left', 'center', 'lean_right', 'right', 'unknown')),
    default_factuality  REAL CHECK (default_factuality IS NULL OR (default_factuality >= 0.0 AND default_factuality <= 1.0)),
    default_ownership   TEXT,
    default_funding     TEXT,
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL
);

CREATE TABLE rating_packs (
    id              TEXT PRIMARY KEY,              -- pack_id from YAML/JSON manifest
    name            TEXT NOT NULL,
    version         TEXT NOT NULL,
    license         TEXT,
    maintainer      TEXT,
    priority        INTEGER NOT NULL DEFAULT 10,   -- Higher priority wins on conflict
    enabled         INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    entries_json    TEXT NOT NULL,                 -- Normalized map of domain -> rating metadata
    source_file     TEXT,                          -- Path under /config/ratingpacks/ or 'ui-import'
    imported_at     INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);
CREATE INDEX idx_rating_packs_enabled_priority ON rating_packs(enabled, priority DESC);

CREATE TABLE source_rating_overrides (
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source_id       TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    lean            TEXT CHECK (lean IS NULL OR lean IN ('left', 'lean_left', 'center', 'lean_right', 'right', 'unknown')),
    factuality      REAL CHECK (factuality IS NULL OR (factuality >= 0.0 AND factuality <= 1.0)),
    ownership       TEXT,
    funding_type    TEXT,
    is_wire_service INTEGER CHECK (is_wire_service IS NULL OR is_wire_service IN (0, 1)),
    notes           TEXT,
    updated_at      INTEGER NOT NULL,
    PRIMARY KEY (user_id, source_id)
);

CREATE TABLE feeds (
    id                      TEXT PRIMARY KEY,
    source_id               TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    name                    TEXT NOT NULL,
    url                     TEXT NOT NULL UNIQUE,
    feed_type               TEXT NOT NULL DEFAULT 'rss' CHECK (feed_type IN ('rss', 'atom', 'sitemap')),
    category                TEXT NOT NULL DEFAULT 'general',
    poll_interval_seconds   INTEGER NOT NULL DEFAULT 1800 CHECK (poll_interval_seconds >= 300),
    enabled                 INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    etag                    TEXT,
    last_modified           TEXT,
    last_checked_at         INTEGER,
    last_success_at         INTEGER,
    last_http_status        INTEGER,
    consecutive_failures    INTEGER NOT NULL DEFAULT 0,
    next_poll_at            INTEGER NOT NULL,
    last_error              TEXT,
    created_at              INTEGER NOT NULL,
    updated_at              INTEGER NOT NULL
);
CREATE INDEX idx_feeds_next_poll ON feeds(enabled, next_poll_at);
CREATE INDEX idx_feeds_source ON feeds(source_id);
```

### 2.3 Clusters, Articles, FTS5 & Optional ML Embeddings

```sql
CREATE TABLE clusters (
    id                      TEXT PRIMARY KEY,
    headline                TEXT NOT NULL,
    headline_origin         TEXT NOT NULL DEFAULT 'deterministic'
                            CHECK (headline_origin IN ('deterministic', 'ml_synthesized', 'manual')),
    headline_article_id     TEXT,                  -- Source article used for deterministic headline
    primary_category        TEXT NOT NULL DEFAULT 'general',
    entities_json           TEXT NOT NULL DEFAULT '[]',
    keywords_json           TEXT NOT NULL DEFAULT '[]',
    article_count           INTEGER NOT NULL DEFAULT 0,
    counted_source_count    INTEGER NOT NULL DEFAULT 0, -- Unique original outlets + collapsed wire votes
    wire_reprint_count      INTEGER NOT NULL DEFAULT 0,
    left_count              INTEGER NOT NULL DEFAULT 0,
    lean_left_count         INTEGER NOT NULL DEFAULT 0,
    center_count            INTEGER NOT NULL DEFAULT 0,
    lean_right_count        INTEGER NOT NULL DEFAULT 0,
    right_count             INTEGER NOT NULL DEFAULT 0,
    unknown_count           INTEGER NOT NULL DEFAULT 0,
    avg_factuality          REAL,
    blindspot_side          TEXT CHECK (blindspot_side IS NULL OR blindspot_side IN ('left', 'right')),
    velocity_score          REAL NOT NULL DEFAULT 0.0,
    trending_score          REAL NOT NULL DEFAULT 0.0,
    first_published_at      INTEGER NOT NULL,
    last_published_at       INTEGER NOT NULL,
    created_at              INTEGER NOT NULL,
    updated_at              INTEGER NOT NULL
);
CREATE INDEX idx_clusters_trending ON clusters(trending_score DESC, last_published_at DESC);
CREATE INDEX idx_clusters_published ON clusters(last_published_at DESC);
CREATE INDEX idx_clusters_category_pub ON clusters(primary_category, last_published_at DESC);
CREATE INDEX idx_clusters_blindspot ON clusters(blindspot_side, last_published_at DESC)
    WHERE blindspot_side IS NOT NULL;

CREATE TABLE articles (
    id                      TEXT PRIMARY KEY,
    source_id               TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    feed_id                 TEXT REFERENCES feeds(id) ON DELETE SET NULL,
    cluster_id              TEXT REFERENCES clusters(id) ON DELETE SET NULL,
    canonical_url           TEXT NOT NULL UNIQUE,
    external_guid           TEXT,
    url_slug_tokens         TEXT NOT NULL DEFAULT '',
    headline                TEXT NOT NULL,
    lead_text               TEXT NOT NULL DEFAULT '',
    body_text               TEXT,                  -- Cached only when extracted on-demand or freely public
    byline                  TEXT,
    image_url               TEXT,
    categories_json         TEXT NOT NULL DEFAULT '[]',
    entities_json           TEXT NOT NULL DEFAULT '[]',
    content_sha256          TEXT NOT NULL,
    simhash                 INTEGER,               -- 64-bit signed SimHash for wire reprint detection
    minhash_blob            BLOB,                  -- Optional compact MinHash signature
    is_wire_reprint         INTEGER NOT NULL DEFAULT 0 CHECK (is_wire_reprint IN (0, 1)),
    wire_parent_article_id  TEXT REFERENCES articles(id) ON DELETE SET NULL,
    paywall_hint            INTEGER NOT NULL DEFAULT 0 CHECK (paywall_hint IN (0, 1)),
    published_at            INTEGER NOT NULL,
    fetched_at              INTEGER NOT NULL
);
CREATE INDEX idx_articles_cluster ON articles(cluster_id);
CREATE INDEX idx_articles_published ON articles(published_at DESC);
CREATE INDEX idx_articles_source_pub ON articles(source_id, published_at DESC);
CREATE INDEX idx_articles_simhash ON articles(simhash, published_at DESC) WHERE simhash IS NOT NULL;
CREATE INDEX idx_articles_wire_parent ON articles(wire_parent_article_id) WHERE wire_parent_article_id IS NOT NULL;
CREATE UNIQUE INDEX idx_articles_feed_guid ON articles(feed_id, external_guid)
    WHERE feed_id IS NOT NULL AND external_guid IS NOT NULL;

CREATE VIRTUAL TABLE articles_fts USING fts5(
    headline,
    lead_text,
    url_slug_tokens,
    entities_text,
    content='',
    content_rowid='rowid',
    tokenize='porter unicode61 remove_diacritics 2'
);

CREATE TRIGGER trg_articles_ai AFTER INSERT ON articles BEGIN
    INSERT INTO articles_fts(rowid, headline, lead_text, url_slug_tokens, entities_text)
    VALUES (new.rowid, new.headline, new.lead_text, new.url_slug_tokens, new.entities_json);
END;

CREATE TRIGGER trg_articles_ad AFTER DELETE ON articles BEGIN
    INSERT INTO articles_fts(articles_fts, rowid, headline, lead_text, url_slug_tokens, entities_text)
    VALUES ('delete', old.rowid, old.headline, old.lead_text, old.url_slug_tokens, old.entities_json);
END;

CREATE TRIGGER trg_articles_au AFTER UPDATE OF headline, lead_text, url_slug_tokens, entities_json ON articles BEGIN
    INSERT INTO articles_fts(articles_fts, rowid, headline, lead_text, url_slug_tokens, entities_text)
    VALUES ('delete', old.rowid, old.headline, old.lead_text, old.url_slug_tokens, old.entities_json);
    INSERT INTO articles_fts(rowid, headline, lead_text, url_slug_tokens, entities_text)
    VALUES (new.rowid, new.headline, new.lead_text, new.url_slug_tokens, new.entities_json);
END;

-- Optional P2 semantic embeddings (content-hash cached; used with sqlite-vec or in-memory cosine)
CREATE TABLE article_embeddings (
    content_sha256  TEXT NOT NULL,
    model_id        TEXT NOT NULL,
    dimensions      INTEGER NOT NULL,
    vector_f32      BLOB NOT NULL,                 -- Little-endian float32 array
    created_at      INTEGER NOT NULL,
    PRIMARY KEY (content_sha256, model_id)
);

CREATE TABLE user_article_states (
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    article_id      TEXT NOT NULL REFERENCES articles(id) ON DELETE CASCADE,
    is_read         INTEGER NOT NULL DEFAULT 0 CHECK (is_read IN (0, 1)),
    is_starred      INTEGER NOT NULL DEFAULT 0 CHECK (is_starred IN (0, 1)),
    read_at         INTEGER,
    starred_at      INTEGER,
    updated_at      INTEGER NOT NULL,
    PRIMARY KEY (user_id, article_id)
);
CREATE INDEX idx_user_article_states_starred ON user_article_states(user_id, is_starred)
    WHERE is_starred = 1;
CREATE INDEX idx_user_article_states_article ON user_article_states(article_id);
```

> **Implementation Note:** Because `articles_fts` uses contentless mode (`content=''`) to avoid duplicating full text on disk, all updates and deletes must rely on `trg_articles_au` and `trg_articles_ad` reading the exact indexed columns from `old.*`. Use `articles_fts` with `bm25(articles_fts, 3.0, 1.0, 1.5, 2.0)` to weight headlines and entities higher than lead prose.

### 2.4 Archival, Credential Vault, Alerts & Job Queue

```sql
CREATE TABLE archives (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    article_id      TEXT NOT NULL REFERENCES articles(id) ON DELETE RESTRICT,
    format          TEXT NOT NULL CHECK (format IN ('markdown', 'pdf', 'both')),
    status          TEXT NOT NULL DEFAULT 'pending'
                    CHECK (status IN ('pending', 'processing', 'completed', 'failed')),
    markdown_path   TEXT,                          -- Relative to /archive
    pdf_path        TEXT,                          -- Relative to /archive
    assets_dir      TEXT,                          -- Relative to /archive
    total_bytes     INTEGER NOT NULL DEFAULT 0,
    content_sha256  TEXT,
    remote_provider TEXT CHECK (remote_provider IS NULL OR remote_provider IN ('gdrive')),
    remote_file_id  TEXT,
    remote_synced_at INTEGER,
    error_message   TEXT,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);
CREATE INDEX idx_archives_user_created ON archives(user_id, created_at DESC);
CREATE INDEX idx_archives_article ON archives(article_id);

CREATE TABLE vault_secrets (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    scope           TEXT NOT NULL,                 -- e.g. 'publisher', 'gdrive', 'smtp', 'ml', 'notify'
    key_name        TEXT NOT NULL,                 -- e.g. 'publisher.nyt.cookie'
    nonce           BLOB NOT NULL,                 -- 12-byte random GCM nonce
    ciphertext      BLOB NOT NULL,                 -- Encrypted payload + 16-byte GCM tag
    key_version     INTEGER NOT NULL DEFAULT 1,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    UNIQUE (user_id, scope, key_name)
);

CREATE TABLE notification_channels (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    channel_type    TEXT NOT NULL
                    CHECK (channel_type IN ('rss', 'ntfy', 'webhook', 'smtp', 'shoutrrr', 'apprise', 'webpush')),
    config_json     TEXT NOT NULL,                 -- Non-secret settings (topic, target URL host, RSS token hash)
    secret_ref      TEXT,                          -- Reference to vault_secrets.key_name
    rss_token_hash  TEXT UNIQUE,                   -- SHA-256 hash for /feeds/{token}.xml outbound feeds
    enabled         INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);
CREATE INDEX idx_notification_channels_user ON notification_channels(user_id);

CREATE TABLE alert_rules (
    id                  TEXT PRIMARY KEY,
    user_id             TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name                TEXT NOT NULL,
    enabled             INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    criteria_json       TEXT NOT NULL,             -- Keywords, entities, source IDs, min_sources, blindspot, velocity
    channel_ids_json    TEXT NOT NULL DEFAULT '[]',
    auto_archive        INTEGER NOT NULL DEFAULT 0 CHECK (auto_archive IN (0, 1)),
    auto_archive_format TEXT NOT NULL DEFAULT 'markdown' CHECK (auto_archive_format IN ('markdown', 'pdf', 'both')),
    cooldown_seconds    INTEGER NOT NULL DEFAULT 3600,
    last_triggered_at   INTEGER,
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL
);
CREATE INDEX idx_alert_rules_user ON alert_rules(user_id);

CREATE TABLE alert_deliveries (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    rule_id         TEXT REFERENCES alert_rules(id) ON DELETE SET NULL,
    channel_id      TEXT REFERENCES notification_channels(id) ON DELETE SET NULL,
    cluster_id      TEXT REFERENCES clusters(id) ON DELETE SET NULL,
    dedupe_key      TEXT NOT NULL,                 -- Prevents repeat alerts without material upgrade
    status          TEXT NOT NULL CHECK (status IN ('pending', 'sent', 'suppressed', 'failed')),
    error_message   TEXT,
    sent_at         INTEGER,
    created_at      INTEGER NOT NULL
);
CREATE INDEX idx_alert_deliveries_dedupe ON alert_deliveries(rule_id, dedupe_key, created_at DESC);
CREATE INDEX idx_alert_deliveries_created ON alert_deliveries(created_at DESC);

CREATE TABLE jobs (
    id              TEXT PRIMARY KEY,
    job_type        TEXT NOT NULL,                 -- poll_feed, cluster_article, archive_export, gdrive_upload, notify_send, ml_embed, retention_prune
    payload_json    TEXT NOT NULL,
    status          TEXT NOT NULL DEFAULT 'queued'
                    CHECK (status IN ('queued', 'running', 'completed', 'failed', 'dead')),
    priority        INTEGER NOT NULL DEFAULT 0,
    attempts        INTEGER NOT NULL DEFAULT 0,
    max_attempts    INTEGER NOT NULL DEFAULT 5,
    run_after       INTEGER NOT NULL,
    locked_until    INTEGER,
    last_error      TEXT,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);
CREATE INDEX idx_jobs_claim ON jobs(status, run_after, priority DESC)
    WHERE status IN ('queued', 'running');
CREATE INDEX idx_jobs_cleanup ON jobs(status, updated_at)
    WHERE status IN ('completed', 'dead');
```

---

## 3. Retention Pruning Routine

Run once daily via the `retention_prune` job on `db.Write`. The `:cutoff_epoch` parameter equals `now - (retention_days * 86400)` (default 30 days). Starred articles and archived articles (plus their parent clusters and any `wire_parent_article_id` references held by retained articles) remain intact indefinitely.

Execute deletes in the order below to respect foreign keys and synchronize `articles_fts` via `trg_articles_ad`:

```sql
-- 1. Detach wire_parent_article_id on retained articles whose parent would otherwise expire
--    (or alternatively keep wire parents while referenced; here we clear the dangling pointer).
UPDATE articles
SET wire_parent_article_id = NULL
WHERE wire_parent_article_id IN (
    SELECT a.id
    FROM articles a
    WHERE a.published_at < 0
      AND NOT EXISTS (
          SELECT 1 FROM user_article_states s
          WHERE s.article_id = a.id AND s.is_starred = 1
      )
      AND NOT EXISTS (
          SELECT 1 FROM archives ar
          WHERE ar.article_id = a.id
      )
);

-- 2. Delete expired unstarred, unarchived articles (trg_articles_ad removes FTS5 entries).
DELETE FROM articles
WHERE published_at < 0
  AND NOT EXISTS (
      SELECT 1 FROM user_article_states s
      WHERE s.article_id = articles.id AND s.is_starred = 1
  )
  AND NOT EXISTS (
      SELECT 1 FROM archives ar
      WHERE ar.article_id = articles.id
  );

-- 3. Remove orphaned clusters that no longer have any attached articles.
DELETE FROM clusters
WHERE NOT EXISTS (
    SELECT 1 FROM articles a WHERE a.cluster_id = clusters.id
);

-- 4. Remove stale cached embeddings no longer referenced by any article.
DELETE FROM article_embeddings
WHERE NOT EXISTS (
    SELECT 1 FROM articles a WHERE a.content_sha256 = article_embeddings.content_sha256
);

-- 5. Prune expired sessions, old alert deliveries, and completed/dead jobs.
DELETE FROM sessions WHERE expires_at < 0;
DELETE FROM alert_deliveries WHERE created_at < 0;
DELETE FROM jobs WHERE status IN ('completed', 'dead') AND updated_at < 0;

-- 6. Reclaim freed pages incrementally without locking the database for a full VACUUM.
PRAGMA incremental_vacuum(200);
```

> **Parameter Note:** The example queries above use literal `0` as a placeholder so the entire script validates cleanly on an empty in-memory SQLite instance. Production Go code binds `:cutoff_epoch` (for `published_at`, `alert_deliveries.created_at`, `jobs.updated_at`) and `:now_epoch` (for `sessions.expires_at`).
