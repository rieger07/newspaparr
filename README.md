# Newspaparr

Self-hosted, extensible news aggregation, story clustering, media-bias comparison, and local archival platform modeled after the `*arr` ecosystem.

> **Project Status:** Workstreams 1–6 (P0–P2) implemented and tested. Includes the Go backend, SQLite WAL+FTS5 layer, hybrid YAML adapters, clean-room starter rating pack, SSRF-guarded RSS/OPML ingestor, Zero-ML clustering with SimHash/MinHash wire suppression and Blindspot analytics, optional OpenAI-compatible ML sidecar (embeddings cache + opt-in headline synthesis), single-user & multi-user Argon2id auth + API keys + trusted-proxy `Remote-User` + TOTP 2FA + OIDC PKCE SSO, AES-256-GCM vault, on-demand reader-mode with optional browser sidecar, Markdown + local image + Typst PDF archival, configurable retention pruning, proxy rotation pool, event-driven notification pipeline (outbound RSS/`ntfy`/webhook/SMTP/Apprise/Shoutrrr), and embedded React/Vite dashboard.

## Optional Extensions (Environment Variables)

- **ML Sidecar (OpenAI-compatible):** `NEWSPAPARR_ML_ENDPOINT`, `NEWSPAPARR_ML_EMBED_MODEL`, `NEWSPAPARR_ML_CHAT_MODEL`, `NEWSPAPARR_ML_API_KEY`
- **OIDC SSO (PKCE S256):** `NEWSPAPARR_OIDC_ISSUER`, `NEWSPAPARR_OIDC_CLIENT_ID`, `NEWSPAPARR_OIDC_CLIENT_SECRET`, `NEWSPAPARR_OIDC_REDIRECT_URL`
- **Resilience:** `NEWSPAPARR_PROXY_URLS` (comma-separated HTTP/HTTPS/SOCKS5 proxies with circuit breakers), `NEWSPAPARR_BROWSER_SIDECAR_URL`

## Quickstart

```sh
# Build the embedded frontend and Go binary
make build

# Run static checks and unit tests (with race detector)
make vet && make test

# Run locally (writes SQLite DB and auto-generated master.key to ./data/config)
./bin/newspaparr serve

# Or run via Docker Compose
docker compose up --build
```

## Core Design Pillars

- **Single-Container Modular Monolith:** One Go binary serving an embedded TypeScript/React (Vite) SPA via `go:embed`, backed by a single SQLite database (`WAL` + FTS5 BM25 + `auto_vacuum=INCREMENTAL`).
- **Zero-ML Default, Optional Local ML:** Runs on low-power NAS and SBC hardware using deterministic FTS5 BM25, entity/token/URL overlap, and SimHash/MinHash wire suppression. Optionally calls external OpenAI-compatible HTTP endpoints (Ollama, `llama.cpp` server, or an ONNX HTTP wrapper) for semantic embeddings and opt-in headline synthesis.
- **Hybrid Adapters & Clean-Room Metadata:** Combines declarative YAML publisher adapters with Web UI RSS/OPML management. Separates bias, factuality, and ownership metadata into importable rating packs with no bundled proprietary datasets.
- **Reader-Mode Archival:** Exports on-demand and rule-triggered snapshots to `/archive` as clean Markdown with local images and `typst`-rendered PDFs (no Chromium). Supports optional Google Drive upload using user-supplied credentials.
- **Encrypted Vault & Phased Auth:** Protects publisher cookies and tokens with AES-256-GCM. Ships single-user Argon2id auth, API keys, and trusted CIDR `Remote-User` proxy auth first; multi-user, 2FA, and native OIDC are scoped for P2.

## Documentation

- [Technical Specification](./docs/SPEC.md) — Locked design decisions, clustering/blindspot math, UI views, archival, notifications, retention, and phased roadmap.
- [System Architecture](./docs/ARCHITECTURE.md) — Container topology, Go package layout, SQLite writer/reader pool pattern, YAML adapter & rating-pack schemas, security controls, and REST/SSE API surface.
- [SQLite Schema](./docs/SCHEMA.md) — PRAGMAs, full DDL with FTS5 triggers, indexes, and retention pruning SQL.
- [License](./LICENSE) — Apache License 2.0.

## Legal Posture

Newspaparr is open-source, self-hosted software operated solely on user-controlled hardware. Maintainers operate no hosted scraping service or content redistribution platform. Users configure their own sources, rating packs, subscriptions, and rate limits, and remain responsible for complying with publisher Terms of Service and applicable law. Provided **AS IS** under the Apache License 2.0.
