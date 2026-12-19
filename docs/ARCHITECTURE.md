# Newspaparr System Architecture

This document defines the component topology, package layout, SQLite concurrency model, declarative adapter and rating-pack schemas, archival pipeline, security controls, and HTTP/SSE API surface for Newspaparr.

---

## 1. System Topology

Newspaparr runs as a single container containing one Go binary, the embedded React/Vite SPA, and the `typst` binary. All optional compute and rendering extensions communicate strictly over HTTP.

```mermaid
flowchart TB
    Browser["Web Browser (React/Vite SPA)"] -->|"HTTP REST + SSE (/api/v1/*)"| Core
    Proxy["Reverse Proxy (Optional, Trusted CIDR)"] -->|"Remote-User header"| Core

    subgraph Container["Newspaparr Container (Single Modular Monolith)"]
        Core["API & SSE Server (internal/api)"]
        Auth["Auth & API Keys (internal/auth)"]
        Ingest["Scheduler & HTTP Fetcher (internal/ingest)"]
        Adapter["YAML Adapter & Rating Loader (internal/adapter)"]
        Cluster["Zero-ML Clustering & Wire Engine (internal/cluster)"]
        Archive["Markdown + Typst PDF Archiver (internal/archive)"]
        Vault["AES-256-GCM Vault (internal/vault)"]
        Notify["Alert Rules & Dispatchers (internal/notify)"]
        DBLayer["SQLite Repo (1 writer, N readers)"]
        Typst["typst CLI Binary"]
        SPA["Embedded SPA (go:embed)"]

        Core --> SPA
        Core --> Auth
        Core --> DBLayer
        Ingest --> Adapter
        Ingest --> Vault
        Ingest --> DBLayer
        Cluster --> DBLayer
        Archive --> Vault
        Archive --> Typst
        Archive --> DBLayer
        Notify --> Vault
        Notify --> DBLayer
    end

    DBLayer --> SQLite["/config/newspaparr.db (WAL + FTS5)"]
    Adapter --> ConfigVol["/config/adapters & /config/ratingpacks"]
    Vault --> MasterKey["/config/master.key (0600) or Env/Secret"]
    Archive --> ArchiveVol["/archive/YYYY/MM/slug (rclone/Syncthing)"]

    Ingest -->|"Public RSS/Atom, JSON-LD, On-Demand Cookie"| Pubs["News Publishers"]
    Cluster -.->|"Optional P2 HTTP /v1/embeddings & /v1/chat"| MLSidecar["ML Sidecar (Ollama / llama.cpp / ONNX)"]
    Ingest -.->|"Optional P2 HTTP render"| BrowserSidecar["Headless Browser Sidecar"]
    Archive -.->|"Optional P1/P2 Upload"| GDrive["Google Drive API"]
    Notify -->|"ntfy / Webhook / SMTP / Shoutrrr / Apprise"| Targets["Notification Targets"]
```

---

## 2. Planned Repository Layout

```text
newspaparr/
├── cmd/
│   └── newspaparr/          # Main entrypoint, CLI flags (serve, migrate, keygen, version)
├── internal/
│   ├── config/              # Env/YAML config loader, paths, trusted proxy CIDRs, retention settings
│   ├── db/                  # SQLite pools (writer/reader), migrations, sqlc/raw repos, job queue
│   ├── adapter/             # Declarative YAML adapter parser, rating pack loader, precedence resolver
│   ├── ingest/              # Scheduler, conditional HTTP fetcher, token-bucket limiter, SSRF guard, OPML
│   ├── cluster/             # FTS5 BM25 scorer, entity/token/URL matcher, SimHash/MinHash, blindspot, ML client
│   ├── archive/             # Go Readability wrapper, image localizer, Markdown writer, Typst runner, Drive sync
│   ├── vault/               # Master key resolver, AES-256-GCM envelope encrypt/decrypt
│   ├── notify/              # Rule engine, burst detector, RSS generator, ntfy/webhook/SMTP/Shoutrrr/Apprise
│   ├── auth/                # Argon2id password hashing, sessions, API keys, trusted CIDR Remote-User
│   └── api/                 # HTTP router, REST handlers, SSE broker, embedded SPA handler
├── web/                     # TypeScript + React (Vite) frontend compiled into embedded assets
├── adapters/                # Built-in declarative YAML publisher adapters
├── ratingpacks/             # Clean-room starter rating pack (public ownership disclosures)
├── docs/                    # SPEC.md, ARCHITECTURE.md, SCHEMA.md
├── LICENSE                  # Apache License 2.0
└── README.md
```

---

## 3. SQLite Concurrency Pattern

SQLite allows many concurrent readers alongside one writer in WAL mode. Go's `database/sql` pool must split read and write connections explicitly to avoid `SQLITE_BUSY` contention between polling workers, clustering, archival, and API requests.

- **Writer Pool (`db.Write`):**
  - Open with `SetMaxOpenConns(1)` and `SetMaxIdleConns(1)`.
  - Configure `_txlock=immediate` (driver-dependent) or wrap writes in explicit serialized transactions.
  - Execute all `INSERT`, `UPDATE`, `DELETE`, schema migrations, and `PRAGMA incremental_vacuum` operations exclusively through `db.Write`.
- **Reader Pool (`db.Read`):**
  - Open with `SetMaxOpenConns(max(4, runtime.NumCPU()))` and `mode=ro` (or `query_only=ON`).
  - Serve API queries, FTS5 searches, RSS generation, and SSE snapshot reads without blocking background writes.
- **Shared Connection PRAGMAs:** Enable `journal_mode=WAL`, `busy_timeout=5000`, `foreign_keys=ON`, `synchronous=NORMAL`, `auto_vacuum=INCREMENTAL`, and `temp_store=MEMORY` (see [SCHEMA.md](./SCHEMA.md)).
- **SQLite-Backed Job Queue:** Persist background jobs (on-demand archival, PDF rendering, Google Drive upload, notification retries, optional ML embedding batches, retention pruning) in the `jobs` table. Claim jobs atomically inside a short `db.Write` transaction using `status = 'queued'` and `run_after <= now`, with lease timestamps (`locked_until`) and exponential retry backoff.

---

## 4. Ingestion & Clustering Pipeline Flow

```mermaid
flowchart LR
    Poll["Scheduler Tick (5-60m)"] --> Fetch["Conditional HTTP GET (ETag / Last-Modified)"]
    Fetch -->|"304 Not Modified"| Touch["Update feed last_checked_at"]
    Fetch -->|"200 OK"| Parse["Parse RSS/Atom + JSON-LD/OG"]
    Parse --> DedupURL["Canonical URL & GUID Dedupe"]
    DedupURL --> Store["Insert Article (FTS5 trigger sync)"]
    Store --> Wire["SimHash / MinHash Wire Reprint Check"]
    Wire --> Cand["FTS5 BM25 Candidates (+-48h window)"]
    Cand --> Score["Composite Score (BM25 + Entities + Jaccard + Slug + Decay)"]
    Score -->|"optional P2"| ML["HTTP /v1/embeddings (SHA-256 cached)"]
    ML --> Refine["Temporal + Entity Refinement"]
    Score --> Assign["Attach to Cluster or Create New"]
    Refine --> Assign
    Assign --> Recompute["Recompute Headline, Spectrum Votes & Blindspot"]
    Recompute --> Events["Evaluate Alerts & Publish SSE Event"]
```

### Wire Suppression Rule

1. Normalize text: lowercase, strip HTML/boilerplate, remove common wire datelines (`WASHINGTON (AP) —`), collapse whitespace.
2. Compute a 64-bit SimHash over word shingles; store as `simhash` in `articles`.
3. Compare against articles in the same `±48h` window with Hamming distance `<= 6` (configurable; verify with MinHash or token Jaccard `>= 0.85` to avoid false collapses on short headlines).
4. Set `is_wire_reprint = 1` and `wire_parent_article_id` to the earliest canonical article (preferring sources flagged `is_wire_service = 1`).
5. During cluster vote aggregation, count each canonical wire group as **1 vote**, regardless of how many outlets reprinted it.

---

## 5. Declarative YAML Adapter Schema

Built-in adapters load first, followed by user or community YAML files in `/config/adapters/*.yaml` (matching `id` replaces built-in extraction rules). Feeds added in the Web UI inherit matching adapters by domain or explicit `adapter_id`.

### Example 1: Standard Public RSS + Readability Adapter

```yaml
schema_version: 1
id: example-public-news
name: Example Public News
homepage: https://news.example.org
domains:
  - news.example.org
  - www.example.org
language: en
is_wire_service: false

defaults:
  lean: center
  factuality: 0.85
  ownership: "Example Nonprofit Media Foundation"
  funding_type: nonprofit
  country: US

rate_limit:
  requests_per_minute: 12
  burst: 3
  min_poll_interval: 10m
  user_agent: "Newspaparr/1.0 (+self-hosted)"

feeds:
  - id: top-stories
    name: Top Stories
    url: https://news.example.org/rss/top.xml
    category: world
    poll_interval: 10m
  - id: technology
    name: Technology
    url: https://news.example.org/rss/tech.xml
    category: technology
    poll_interval: 30m

extraction:
  strategy:
    - json_ld
    - open_graph
    - readability
    - css
  selectors:
    headline: ["h1.article-headline", "meta[property='og:title']"]
    byline: [".byline-name", "a[rel='author']"]
    published_at: ["time[datetime]", "meta[property='article:published_time']"]
    body: ["article .story-body", "main article"]
    remove: [".newsletter-signup", ".related-stories", ".ad-slot", "aside"]
  url_cleanup:
    strip_query_params: ["utm_*", "ref", "fbclid", "gclid"]

auth:
  mode: none
```

### Example 2: Reference Paywalled Outlet Adapter (NYT Pattern)

Background polling reads only the public RSS feeds. `auth_cookie_vault_key` is read **strictly on-demand** when the user opens reader-mode or triggers archival.

```yaml
schema_version: 1
id: nyt
name: The New York Times
homepage: https://www.nytimes.com
domains:
  - nytimes.com
  - www.nytimes.com
language: en
is_wire_service: false

defaults:
  lean: unknown
  factuality: null
  ownership: "The New York Times Company (publicly traded; NYSE: NYT)"
  funding_type: public_company
  country: US

rate_limit:
  requests_per_minute: 6
  burst: 2
  min_poll_interval: 15m
  respect_retry_after: true

feeds:
  - id: home-page
    name: Home Page
    url: https://rss.nytimes.com/services/xml/rss/nyt/HomePage.xml
    category: world
    poll_interval: 15m
  - id: politics
    name: Politics
    url: https://rss.nytimes.com/services/xml/rss/nyt/Politics.xml
    category: politics
    poll_interval: 30m
  - id: business
    name: Business
    url: https://rss.nytimes.com/services/xml/rss/nyt/Business.xml
    category: business
    poll_interval: 30m

extraction:
  background_mode: rss_and_metadata_only
  on_demand_strategy:
    - json_ld
    - css
    - readability
  selectors:
    headline: ["h1[data-testid='headline']", "meta[property='og:title']"]
    byline: ["span.last-byline", "meta[name='byl']"]
    published_at: ["time[datetime]", "meta[property='article:published_time']"]
    body: ["section[name='articleBody']", "article"]
    remove: ["[data-testid='inline-message']", ".css-ad-slot", "footer"]
  url_cleanup:
    strip_query_params: ["smid", "smtyp", "unlocked_article_code", "utm_*"]

auth:
  mode: on_demand_cookie
  auth_cookie_vault_key: "publisher.nyt.cookie"
  on_missing_secret: "fallback_to_rss_summary"
  on_http_401_403: "fallback_to_rss_summary_and_flag_expired"
```

---

## 6. Rating Pack Schema & Precedence Rules

Core Newspaparr releases contain no proprietary MBFC, AllSides, or Ad Fontes rating tables. Users supply local overrides, import community YAML/JSON packs, or rely on a small clean-room starter pack with public ownership disclosures.

### Resolution Precedence (Highest to Lowest)

1. `user_override` — per-user local override saved in `source_rating_overrides` via the Web UI.
2. `active_rating_packs_by_priority` — enabled packs in `rating_packs`, ordered by `priority DESC` (higher integer wins).
3. `adapter_default` — `defaults` block defined inside the outlet's YAML adapter manifest.

Each field (`lean`, `factuality`, `ownership`, `funding_type`) resolves independently so a user can override `lean` while inheriting `ownership` from a pack.

### Clean-Room Rating Pack Example

```yaml
schema_version: 1
pack_id: example-clean-room-starter
name: Clean-Room Starter Ownership Pack (Illustrative)
version: 2026.1
license: CC0-1.0
maintainer: community
priority: 10
disclaimer: "Illustrative clean-room example; bias values are placeholders for user customization."

sources:
  - domain: apnews.com
    display_name: Associated Press
    lean: center
    factuality: null
    is_wire_service: true
    ownership: "Associated Press (member-owned nonprofit news cooperative)"
    funding_type: nonprofit_cooperative
    source_url: https://www.ap.org/about/

  - domain: reuters.com
    display_name: Reuters
    lean: center
    factuality: null
    is_wire_service: true
    ownership: "Thomson Reuters Corporation (publicly traded)"
    funding_type: public_company
    source_url: https://www.reuters.com/about-us/

  - domain: news.example.org
    display_name: Example Public News
    lean: center
    factuality: 0.85
    is_wire_service: false
    ownership: "Example Nonprofit Media Foundation"
    funding_type: nonprofit
    source_url: https://news.example.org/transparency
```

---

## 7. On-Demand Archival & Typst PDF Pipeline

Archival executes asynchronously via the SQLite `jobs` table so user actions return immediately and SSE streams completion events.

1. **Trigger:** User clicks Archive (`markdown`, `pdf`, or `both`) or an alert rule sets `auto_archive = true`.
2. **Fetch Content:**
   - Reuse cached HTML/text if already captured and fresh.
   - Otherwise execute a single rate-limited HTTP fetch respecting SSRF rules; if the adapter defines `auth_cookie_vault_key` and the user has a stored secret, attach the decrypted `Cookie` header strictly for this request.
3. **Extract Clean Article:** Apply the adapter's selector chain / JSON-LD extractor and fall back to Go Readability (`go-readability` or equivalent).
4. **Localize Images:** Download referenced images (enforcing max byte size, content-type allowlist `image/jpeg|png|webp|gif`, and SSRF egress guard) into `/archive/YYYY/MM/<YYYY-MM-DD>-<slug>/images/`. Rewrite image URLs to relative paths and drop tracking pixels (`1x1` or known tracker domains).
5. **Write Markdown + Frontmatter:** Emit `article.md` containing deterministic YAML frontmatter (title, outlet, author, canonical URL, `published_at`, `archived_at`, `cluster_id`, resolved `lean`/`factuality`, `content_sha256`) and sanitized Markdown body.
6. **Render PDF via Typst (when requested):** Transform structured article metadata, body blocks, and relative image paths into a temporary `.typ` document using the bundled Typst template and run:
   ```text
   typst compile --root <archive_dir> <temp.typ> <archive_dir>/article.pdf
   ```
   Enforce a bounded execution timeout and remove temporary `.typ` files after completion. Record output paths, byte sizes, and SHA-256 digest in the `archives` table.
7. **Optional Google Drive Sync (P1/P2):** If the user configures a Drive folder ID and vault-stored Service Account JSON or OAuth2 token, enqueue a follow-up `gdrive_upload` job. Store `remote_provider`, `remote_file_id`, and `remote_synced_at` in `archives`.

---

## 8. Security Controls

### 8.1 AES-256-GCM Credential Vault Envelope

Encrypt every secret in `vault_secrets` independently:

- **Key Derivation:** Load the 32-byte master key from `NEWSPAPARR_MASTER_KEY`, `NEWSPAPARR_MASTER_KEY_FILE`, or `/config/master.key` (`0600`). Optionally record `key_version` to enable zero-downtime key rotation.
- **Nonce:** Generate a fresh cryptographically random 96-bit (12-byte) nonce per encryption operation via `crypto/rand`. Never reuse a nonce under the same key.
- **Additional Authenticated Data (AAD):** Bind ciphertext to `user_id || ":" || scope || ":" || key_name || ":" || key_version` so database rows cannot be swapped across users or secret names.
- **Storage Format:** Store `nonce` (12 bytes), `ciphertext` (includes 16-byte GCM authentication tag), `key_version`, and `updated_at`. Zero sensitive plaintext byte slices immediately after use where practical.

### 8.2 SSRF Egress Protection

User-supplied feed URLs, OPML targets, webhook endpoints, image downloads, and custom adapter URLs pass through a custom Go `net.Dialer.Control` validator that checks resolved IP addresses **after DNS resolution** and before opening a TCP socket (also re-validated on every HTTP redirect hop):

- Block loopback (`127.0.0.0/8`, `::1/128`), link-local / cloud metadata (`169.254.0.0/16`, `fe80::/10`), multicast, unspecified (`0.0.0.0/8`, `::/128`), and RFC1918 private networks (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `fc00::/7`) by default.
- Require `http` or `https` schemes only.
- Provide an explicit instance-level `ALLOW_PRIVATE_EGRESS_CIDRS` env var so self-hosters can safely reach LAN services such as local `ntfy`, Ollama, Apprise, or internal RSS bridges without disabling SSRF protection globally.

### 8.3 Trusted Proxy `Remote-User` Validation

When `AUTH_TRUST_PROXY_HEADERS=true`:

- Parse `TRUSTED_PROXIES` (comma-separated CIDRs, default empty = disabled).
- Inspect `r.RemoteAddr` directly (never an unverified `X-Forwarded-For` entry).
- Accept the configured header (default `Remote-User`) **only** if `r.RemoteAddr` belongs to `TRUSTED_PROXIES`. Reject or ignore spoofed identity headers from untrusted clients.

---

## 9. HTTP REST & SSE API Surface

All `/api/v1/*` endpoints return JSON, enforce authentication (except `/api/v1/health` and `/api/v1/auth/login`), and scope user-owned resources by authenticated `user_id`.

| Prefix | Methods | Purpose |
| :--- | :--- | :--- |
| `/api/v1/health` | `GET` | Liveness/readiness check (DB status, schema version, ML sidecar state) |
| `/api/v1/auth` | `POST /login`, `POST /logout`, `GET /me`, `POST/DELETE /api-keys` | Session auth, Argon2id password change, scoped API key management (P2: `/oidc/*`, `/2fa/*`) |
| `/api/v1/clusters` | `GET`, `GET /{id}`, `POST /{id}/read`, `POST /merge`, `POST /{id}/split` | Trending feed, faceted filtering, 5-bucket bias comparison view, manual cluster curation |
| `/api/v1/articles` | `GET /{id}`, `GET /{id}/reader`, `POST /{id}/state` | Article metadata, on-demand reader-mode fetch, read/starred toggle |
| `/api/v1/sources` | `GET`, `POST`, `PATCH /{id}`, `PUT /{id}/override`, `DELETE /{id}/override` | Outlet list with resolved bias/factuality/ownership metadata and per-user overrides |
| `/api/v1/feeds` | `GET`, `POST`, `PATCH /{id}`, `DELETE /{id}`, `POST /{id}/poll`, `POST /opml/import`, `GET /opml/export` | Feed CRUD, manual poll trigger, poll diagnostics, OPML import/export |
| `/api/v1/adapters` | `GET`, `GET /{id}`, `POST /reload` | Inspect loaded built-in and `/config/adapters/` YAML manifests and reload disk changes |
| `/api/v1/rating-packs` | `GET`, `POST /import`, `PATCH /{id}`, `DELETE /{id}` | Import YAML/JSON rating packs, toggle enabled state, update priority order |
| `/api/v1/archives` | `GET`, `POST`, `GET /{id}`, `GET /{id}/download/{format}`, `DELETE /{id}`, `POST /{id}/sync` | List archives, trigger Markdown/PDF snapshot job, download local bundle, trigger optional Drive sync |
| `/api/v1/alerts` | `GET/POST/PATCH/DELETE /rules`, `GET/POST/PATCH/DELETE /channels`, `POST /channels/{id}/test`, `GET /deliveries` | Manage alert rules, notification channels (RSS/`ntfy`/webhook/SMTP/Shoutrrr/Apprise), test sends, delivery audit log |
| `/api/v1/vault` | `GET`, `PUT /{scope}/{key_name}`, `DELETE /{scope}/{key_name}` | List secret metadata (never plaintext), write/rotate/delete encrypted credentials |
| `/api/v1/settings` | `GET`, `PATCH` | User preferences (blindspot thresholds, spectrum filters, quiet hours, retention status) |
| `/api/v1/events` | `GET` (SSE) | Server-Sent Events stream (`cluster.updated`, `feed.polled`, `archive.completed`, `alert.fired`) |
| `/feeds/{token}.xml` | `GET` | Token-authenticated outbound RSS/Atom feed generated from alert rules or saved topics |
