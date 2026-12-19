# Newspaparr Technical Specification

**Project Name:** Newspaparr
**Status:** Architecture & Specification Locked (Pre-Implementation)
**License:** Apache License 2.0
**Deployment Model:** Self-hosted single-container modular monolith (`*arr` model)

---

## 1. Executive Summary & Design Pillars

Newspaparr is a self-hosted, extensible news aggregation, story clustering, media-bias comparison, and local archival platform inspired by the `*arr` media-automation ecosystem and multi-perspective news dashboards. It runs on user-controlled hardware—from low-power ARM/x86 NAS appliances and single-board computers to home servers—without cloud dependencies.

### Architectural Design Pillars

1. **Zero Cloud Lock-In & Local Execution:** All feed polling, clustering, indexing, credential storage, and archival run on user-owned hardware.
2. **Single-Container Modular Monolith:** Ship a single Go binary with an embedded TypeScript/React (Vite) SPA (`go:embed`) and SQLite storage inside one container. Optional external sidecars (ML inference, P2 headless browser) integrate strictly over HTTP.
3. **Zero-ML First, Optional Local ML:** Deliver deterministic lexical, entity, and metadata clustering in P0 using SQLite FTS5, SimHash/MinHash, and Jaccard overlap. Add optional semantic embeddings and headline synthesis via external OpenAI-compatible HTTP endpoints in P2.
4. **Clean-Room Extensibility:** Separate publisher scraping rules (declarative YAML adapters) and political-lean/factuality datasets (importable rating packs) from core application code. Never bundle proprietary rating datasets.
5. **Defensive Legal Posture:** Operate strictly as an open-source, self-hosted client utility. Users supply their own subscriptions, credentials, rating packs, and rate limits.

### Locked Architecture Decisions

| Decision Area | Locked Choice |
| :--- | :--- |
| Canonical Name & License | `Newspaparr` under Apache License 2.0 |
| Deployment Topology | Single-container modular monolith (`*arr` model); optional HTTP sidecars only |
| Backend & Frontend Stack | Go backend + embedded TypeScript/React (Vite) SPA; REST + SSE (no WebSockets) |
| Database | SQLite-only (`WAL`, FTS5 BM25, `auto_vacuum=INCREMENTAL`); optional `sqlite-vec` or in-memory cosine for P2 ML |
| Bias & Ownership Metadata | Open YAML/JSON schema + importable community packs + small clean-room starter pack using public ownership data |
| Ingestion & Paywalls | Background polling of public RSS/Atom + public Readability/JSON-LD; vault-stored cookies strictly on-demand for reader-mode/archival; proxy pools & browser sidecar deferred to P2 |
| Clustering & Wire Suppression | P0 Zero-ML: FTS5 BM25 ±48h window + composite entity/token/URL/temporal score + SimHash/MinHash wire collapsing; P2 optional OpenAI-compatible HTTP ML sidecar with SHA-256 cache |
| Cluster Headlines | Deterministic selection in Zero-ML mode (`center` + highest `factuality`, falling back to wire or highest-factuality median headline); opt-in LLM synthesis in ML mode |
| Spectrum & Blindspot Math | One vote per unique outlet for original reporting; verbatim wire reprints collapse into one canonical wire vote; default thresholds: `>= 5` counted sources, `<= 20%` one side, `>= 33%` opposite side |
| Archival & PDF | On-demand or rule-triggered only; Markdown + YAML frontmatter + local images in `/archive/YYYY/MM/<slug>/`; bundled `typst` binary for PDF (no Chromium); `/archive` primary target; optional Google Drive uploader (P1/P2) |
| Auth & Vault | `user_id` on user-scoped tables from P0; P0/P1 single-user Argon2id + API keys + trusted CIDR `Remote-User` + AES-256-GCM vault; P2 multi-user, TOTP/WebAuthn 2FA, native OIDC |
| Notifications | Native Go dispatchers for outbound RSS/Atom, `ntfy`, JSON webhooks, and SMTP digests; pure-Go Shoutrrr (+ optional Apprise URL) for Discord/Telegram/Slack/Matrix/Pushover/Gotify; P2 Web Push (VAPID) |
| Feed & Adapter Config | Hybrid: community/custom YAML adapters from `/config/adapters/` + built-in defaults; feeds, OPML import/export, and local overrides managed in Web UI (persisted in SQLite) |
| Data Retention | Configurable rolling TTL (default 30 days) pruning unstarred/unarchived articles and orphaned clusters + `PRAGMA incremental_vacuum`; starred and archived items retained indefinitely |

---

## 2. Container & Runtime Model

Newspaparr packages the HTTP API server, ingestion scheduler, clustering worker, archival worker, notification dispatcher, `typst` PDF binary, and embedded React/Vite static assets into one container image.

### Runtime Volumes

- `/config`: Stores the SQLite database (`newspaparr.db`, WAL/SHM files), auto-generated encryption master key (`master.key` with mode `0600` if no env var or secret is supplied), custom YAML adapters (`/config/adapters/`), and imported rating packs (`/config/ratingpacks/`).
- `/archive`: Primary destination for reader-mode Markdown bundles, localized images, and rendered PDF snapshots. Compatible with host bind mounts, NAS shares, `rclone`, and Syncthing.

### Transport & Real-Time Updates

- Serve the REST API and embedded SPA from a single configurable listen port (default `8080`).
- Stream live cluster updates, ingestion status, archive job progress, and alert events using Server-Sent Events (SSE) at `/api/v1/events`. WebSockets are not required.

### Optional External Sidecars (HTTP Only)

- **ML Inference Sidecar (P2):** Any OpenAI-compatible HTTP server exposing `/v1/embeddings` and optionally `/v1/chat/completions` (for example, Ollama, `llama.cpp` server, or an optional ONNX HTTP wrapper). The core container links no CUDA, Vulkan, Metal, or ONNX Runtime libraries.
- **Headless Browser Sidecar (P2):** Optional external rendering service called over HTTP only when a user enables dynamic DOM fallback for a specific adapter.

---

## 3. Ingestion, Hybrid Adapter Model & Paywall Policy

### Hybrid Feed & Adapter Management

Users manage discovery and parsing through two complementary layers:

1. **Declarative YAML Adapters:** Loaded from built-in defaults and `/config/adapters/*.yaml`. Adapters define extraction rules (CSS selectors, XPath, JSON-LD, OpenGraph), URL normalization rules, rate limits, wire-service flags, and optional vault key references for on-demand authenticated reads.
2. **Web UI & OPML Management:** Stored in SQLite. Users add, edit, pause, or delete RSS/Atom feeds, import/export OPML subscriptions, assign feeds to sources, and record local bias/factuality overrides without hand-writing YAML.

### Multi-Tier Polling Cadence

- **Breaking News / Top Stories Feeds:** Default 10-minute interval (configurable 5–15 minutes).
- **Section / Opinion / Deep-Dive Feeds:** Default 60-minute interval.
- **Sitemap Discovery (Optional):** Cron-scheduled XML sitemap sweeps for outlets with sparse RSS coverage.
- **Conditional HTTP Caching:** Always store and send `ETag` (`If-None-Match`) and `Last-Modified` (`If-Modified-Since`) headers. Honor `304 Not Modified` responses without re-parsing or writing duplicate records.
- **Polite Rate Limiting & Backoff:** Enforce per-domain token-bucket limits, jittered poll scheduling, and exponential backoff on HTTP `429` and `503` responses (honoring `Retry-After`).

### Fetch Strategy & Paywall Handling (NYT / WSJ Reference Pattern)

- **Background Polling:** Fetch only public RSS/Atom feeds and publicly accessible JSON-LD, OpenGraph, or Readability metadata needed for clustering (headline, lead/summary, canonical URL, author, timestamp, tags, image URL).
- **On-Demand Authenticated Fetch:** When a user explicitly opens reader-mode or triggers archival for a paywalled outlet (such as NYT or WSJ), look up that user's vault-stored session cookie via the adapter's `auth_cookie_vault_key` reference and perform a single rate-limited HTTP fetch using the adapter's selector chain.
- **Deferred Resilience Features (P2):** Proxy rotation pools (HTTP/SOCKS5) with circuit breakers and optional headless-browser sidecar fallback are deferred to P2.

---

## 4. Story Clustering, Wire Suppression, Neutral Headlines & Blindspot Analytics

### 4.1 Zero-ML Clustering Engine (P0 Default)

The baseline engine runs on CPU with negligible memory overhead on NAS and SBC hardware:

1. **Candidate Retrieval:** Normalize the incoming article title, lead, and URL slug. Extract top keywords and query `articles_fts` (SQLite FTS5 BM25) over articles published inside a sliding `±48h` window (`published_at`).
2. **Feature Extraction:**
   - Normalized stopword-filtered token set from headline and lead.
   - Rule-based entity tokens: capitalized proper-noun phrases, acronyms (`NATO`, `SEC`, `EU`), and significant numbers/currencies/dates.
   - Canonicalized URL path slug tokens (stripping dates, IDs, and tracking parameters).
3. **Composite Similarity Score:** Combine weighted normalized signals:
   - Normalized FTS5 BM25 rank
   - Entity / acronym / number Jaccard overlap
   - Headline + lead token Jaccard overlap
   - URL slug token overlap
   - Temporal decay factor favoring closer publication times within the `±48h` window
4. **Cluster Assignment:** Attach the article to the highest-scoring cluster exceeding the configurable join threshold. Otherwise create a new canonical cluster. Keep a manual split/merge override option in the API design for future UI correction.

### 4.2 Wire Syndication Suppression

To prevent verbatim reprints from inflating cluster size or skewing bias metrics:

- Compute 64-bit SimHash fingerprints (and optional MinHash signatures for longer public leads/bodies) over normalized lead/body text.
- Mark articles matching an existing wire-origin article (or earlier near-duplicate with Hamming distance below threshold) as `is_wire_reprint = 1` and link `wire_parent_article_id`.
- Preserve carrying outlets in the cluster detail view so users can inspect which publications ran the wire story.

### 4.3 Optional Quantized / Local ML Profile (P2)

Users with capable hosts can enable an external OpenAI-compatible HTTP endpoint:

- Compute dense embeddings over `headline + lead` via `POST /v1/embeddings`.
- Cache embeddings keyed by `SHA-256(normalized_text) + model_id` in `article_embeddings` to eliminate duplicate inference calls.
- Retrieve candidates using `sqlite-vec` (when loaded) or in-memory cosine similarity over the active 7-day window.
- Apply the same temporal decay and entity-overlap refinement step so distinct follow-up stories do not merge prematurely.
- Fall back gracefully to the Zero-ML engine when the sidecar is unreachable.

### 4.4 Cluster Headline Selection

- **Zero-ML Default (P0):** Deterministically pick an existing article headline within the cluster:
  1. Highest-`factuality` original article from a `center` outlet.
  2. Otherwise, the canonical wire-service headline (if present).
  3. Otherwise, the highest-`factuality` article whose headline length is closest to the cluster median (reducing sensational outliers).
- **Opt-In ML Synthesis (P2):** When an OpenAI-compatible chat endpoint is configured and explicitly enabled, generate a neutral synthesized headline using `POST /v1/chat/completions`, retaining the deterministic headline as fallback and tooltip source.

### 4.5 Political Spectrum Counts & Blindspot Formula

Bias ratings map to five canonical buckets: `left`, `lean_left`, `center`, `lean_right`, `right` (plus `unknown` for unrated sources, excluded from left/right denominator math).

- **Counting Rule:**
  - Count **1 vote per unique outlet** (`source_id`) for original reporting within a cluster (multiple articles from the same outlet count once).
  - Collapse all verbatim wire reprints linked to the same canonical wire story into **1 wire vote**, attributed to the originating wire service's bucket (typically `center` if rated).
- **Spectrum Percentages:**
  - `left_pct = (left + lean_left) / total_rated_votes`
  - `center_pct = center / total_rated_votes`
  - `right_pct = (right + lean_right) / total_rated_votes`
- **Default Configurable Blindspot Thresholds:**
  - Minimum counted sources: `total_rated_votes >= 5`
  - `Left Blindspot`: `left_pct <= 0.20` AND `right_pct >= 0.33`
  - `Right Blindspot`: `right_pct <= 0.20` AND `left_pct >= 0.33`
- **Factuality Weighting:** Display average/weighted factuality indicators per cluster and allow users to filter out low-factuality sources without erasing raw outlet counts.

---

## 5. Front-End Dashboard Specification

The embedded React/Vite SPA provides a responsive, low-clutter dashboard optimized for desktop and mobile viewports.

### 5.1 Trending / Hot Today Feed

- Ranks clusters by unique counted source volume, recent publication velocity, and freshness decay.
- **Story Cluster Card elements:**
  - Deterministic (or opt-in ML) neutral headline.
  - Unique counted source badge (with tooltip noting collapsed wire reprints).
  - Inline 3-segment spectrum distribution bar (`Left` / `Center` / `Right`).
  - Blindspot alert chip (`Left Blindspot` or `Right Blindspot`) when thresholds trigger.
  - Quick actions: open Source Bias Comparison view, open Reader Mode, Archive (Markdown/PDF), Star/Save, Mark Read.

### 5.2 Source Bias Comparison View

- Split-pane (desktop) / tabbed (mobile) view grouping participating articles into `Left`, `Lean Left`, `Center`, `Lean Right`, and `Right` columns (plus an `Unrated` drawer when applicable).
- Shows side-by-side headline framing, outlet lead paragraphs, publication timestamps, factuality badge, ownership/funding disclosure, and a collapsed list of outlets carrying identical wire reprints.
- Renders a chronological timeline showing how coverage developed across the cluster window.

### 5.3 Category & Faceted Filtering

- **Persistent Top-Bar Pills:** `All`, `World`, `Politics`, `Business & Markets`, `Technology`, `Science`, `Local`, plus user-defined categories.
- **Collapsible Faceted Filter Drawer:** Real-time filters for lean bucket, minimum factuality score (`0.0–1.0` / tiers), specific outlets, blindspot-only toggle, time window (`1h`, `24h`, `7d`, `30d`), and read/starred/archived state.

### 5.4 Configuration & Source Management Views

- Feed manager with OPML import/export and poll status diagnostics (`ETag`, last HTTP status, backoff timer).
- Adapter viewer/editor status listing loaded built-in and `/config/adapters/` YAML manifests.
- Rating Pack manager supporting YAML/JSON import, priority ordering, and per-source local overrides.
- Vault credential manager (write-only secret entry with masked preview), Alert rule builder, and Archive browser.

---

## 6. Reader-Mode Archival & Remote Sync

- **Trigger Policy:** Archive strictly on-demand (UI button / API call) or via explicit user-defined auto-archive rules (for example, starred items or matching topic alerts). Never auto-archive every ingested article by default.
- **Output Layout:** Write each archived snapshot under `/archive/YYYY/MM/<YYYY-MM-DD>-<slug>/`:
  - `article.md`: Clean Markdown with YAML frontmatter (title, outlet, author, canonical URL, published/archived timestamps, cluster ID, bias/factuality metadata at archive time, SHA-256 content hash).
  - `images/`: Locally downloaded, sanitized article images rewritten to relative Markdown links.
  - `article.pdf`: Clean reader-mode PDF rendered via the bundled `typst` binary using a built-in typographic template (no headless Chromium).
- **Remote Sync Strategy:**
  - `/archive` is the primary target and works directly with external NAS backup tools, `rclone`, or Syncthing.
  - Optional **Google Drive Uploader** (P1/P2): Offload archived folders to a user-specified Drive folder using either a user-supplied Service Account JSON key or user-managed OAuth2 credentials stored in the AES-256-GCM vault. Document the 7-day refresh-token expiry caveat for Google Cloud OAuth apps left in Testing mode.

---

## 7. Notification Pipeline

### Rule Engine & Burst Detection

- Evaluate user-defined alert rules on cluster creation, article attachment, and scheduled velocity ticks.
- Supported rule criteria: topic/keyword boolean match, tracked entities (people, orgs, tickers, locations), specific outlets, minimum counted source count, blindspot trigger, and velocity burst score (unique new outlets per rolling window).
- Apply suppression controls to avoid alert fatigue: deduplication per cluster + material-threshold upgrade, per-rule cooldown timers, quiet hours, and scheduled morning/evening briefing digests.

### Delivery Channels

| Tier | Channels | Implementation |
| :--- | :--- | :--- |
| Native Go (P1) | Outbound RSS/Atom feeds, `ntfy`, generic JSON webhooks, SMTP email digests | Built-in Go HTTP/SMTP/XML dispatchers with tokenized RSS URLs |
| Bundled Multi-Channel (P1/P2) | Discord, Telegram, Slack, Matrix, Pushover, Gotify | Pure-Go Shoutrrr integration + optional external Apprise HTTP endpoint |
| Deferred (P2) | Browser Web Push (VAPID) | Added after core alert engine stabilizes |

---

## 8. Authentication, Multi-User Path & Encrypted Credential Vault

### Phased Authentication

- **Schema Readiness (P0):** Include `user_id` on all user-scoped tables (`sessions`, `api_keys`, `user_preferences`, `user_article_states`, `archives`, `vault_secrets`, `alert_rules`, `notification_channels`, `source_rating_overrides`) from day one. Seed a default local admin user row.
- **P0/P1 Auth Modes:**
  - Single-user local admin login with **Argon2id** password hashing and opaque server-side sessions (`HttpOnly`, `SameSite=Lax`, `Secure` when HTTPS).
  - Scoped API keys (hashed at rest with SHA-256, prefix-displayable) for external scripts and `*arr` tooling.
  - Trusted reverse-proxy authentication (`Remote-User` header), honored **only** when the request source IP falls within an explicitly configured `TRUSTED_PROXIES` CIDR list.
- **P2 Auth Modes (Deferred):** Full multi-user accounts and registration controls, TOTP / WebAuthn 2FA, and native OIDC/OAuth2 SSO (Authentik, Authelia, Keycloak).

### Encrypted Credential Vault (AES-256-GCM)

- Encrypt publisher session cookies, Google Drive credentials, SMTP passwords, webhook tokens, and ML API keys in SQLite using **AES-256-GCM**.
- **Master Key Resolution Order:**
  1. `NEWSPAPARR_MASTER_KEY` environment variable (32-byte base64 or hex key).
  2. `NEWSPAPARR_MASTER_KEY_FILE` (Docker secret mount).
  3. Auto-generated random 32-byte key written once to `/config/master.key` with file mode `0600`.
- Secrets are write-only via API/UI (never returned in plaintext after storage).

---

## 9. Data Retention & Storage Lifecycle

- **Configurable Rolling TTL:** Default `30` days (`retention_days`, configurable per instance).
- **Protected Items:** Articles that are **starred** by any user or have at least one **archive** record are never deleted by automated retention sweeps. Clusters referenced by retained articles remain intact.
- **Cleanup Cycle:** Daily background job removes expired unstarred/unarchived rows in foreign-key-safe order (triggers keep `articles_fts` synchronized), removes orphaned empty clusters, prunes old `alert_deliveries` and completed `jobs`, and runs `PRAGMA incremental_vacuum` to reclaim freed SQLite pages without full DB rewrites.

---

## 10. Legal, Compliance & Licensing Posture

- **Open-Source License:** Released under **Apache License 2.0** (see [LICENSE](../LICENSE)), providing copyright and explicit patent grants with disclaimer preservation. No affiliation with or endorsement by any news publisher or bias-rating organization is implied.
- **Self-Hosted Client Execution:** Maintainers operate no hosted SaaS platform, central scraping proxy, or content redistribution service.
- **User Authorization & Fair Use:** Users choose which sources to configure, supply their own valid subscriptions/credentials for paywalled outlets, and agree to respect rate limits, `robots.txt`, and publisher Terms of Service. Local Markdown/PDF exports and Drive backups are intended for personal, non-commercial archival use.
- **Clean-Room Metadata Separation:** Core software contains no proprietary MBFC, AllSides, or Ad Fontes rating tables. Users supply or import third-party packs separately at their own discretion.
- **Warranty & Liability:** Provided "AS IS" without warranties regarding merchantability, non-infringement, or accuracy of automated clustering or bias/factuality labels.

---

## 11. Phased Engineering Roadmap

| Workstream | Priority | Deliverables |
| :--- | :--- | :--- |
| 1. Core DB, Config & Hybrid Adapter Engine | P0 | SQLite schema (`WAL`, FTS5, `auto_vacuum=INCREMENTAL`, `user_id` columns), YAML adapter loader, clean-room starter rating pack, HTTP fetcher (`ETag`/`Last-Modified`, token-bucket rate limiter, SSRF guard), feed/OPML CRUD. |
| 2. Zero-ML Clustering & Wire Suppression | P0 | FTS5 BM25 `±48h` candidate retrieval, entity/token/URL/temporal composite scorer, SimHash/MinHash wire collapsing, deterministic neutral headline selector, 5-bucket spectrum & Blindspot calculator. |
| 3. Embedded Dashboard & Core API | P1 | Go REST + SSE API, React/Vite SPA (`go:embed`), Trending/Hot Today feed with spectrum bars & Blindspot chips, 5-bucket Source Bias Comparison view, faceted filter drawer, feed/OPML/rating-pack UI. |
| 4. Auth, Credential Vault & Archival | P1 | Single-user Argon2id auth, API keys, trusted CIDR `Remote-User`, AES-256-GCM vault, on-demand/rule-based Markdown + local image exporter, bundled `typst` PDF renderer, optional Google Drive uploader. |
| 5. Notification Pipeline | P1/P2 | Alert rule engine, velocity burst detector, cooldowns/quiet hours/digests, native RSS/`ntfy`/webhook/SMTP dispatchers, Shoutrrr/Apprise integration (P2: Web Push VAPID). |
| 6. Retention Hardening & Optional Extensions | P2 | Retention TTL UI controls, optional OpenAI-compatible ML sidecar client (`/v1/embeddings`, `/v1/chat/completions`, `SHA-256` cache, `sqlite-vec`/in-memory cosine), multi-user + 2FA + native OIDC, proxy rotation & optional browser sidecar. |
