package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
)

// ErrNotFound is returned when a requested row does not exist.
var ErrNotFound = errors.New("record not found")

// EnsureDefaultAdmin seeds an initial admin user and preferences row if the users table is empty.
// It returns the active admin user ID.
func (d *DB) EnsureDefaultAdmin(ctx context.Context, username string, passwordHash *string) (string, error) {
	var existingID string
	err := d.Read.QueryRowContext(ctx, `SELECT id FROM users ORDER BY created_at ASC LIMIT 1`).Scan(&existingID)
	if err == nil {
		return existingID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("query existing user: %w", err)
	}

	now := time.Now().UTC().Unix()
	id := uuid.NewString()

	tx, err := d.Write.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO users (id, username, password_hash, role, is_active, created_at, updated_at)
		VALUES (?, ?, ?, 'admin', 1, ?, ?)`,
		id, username, passwordHash, now, now,
	); err != nil {
		_ = tx.Rollback()
		return "", fmt.Errorf("insert default admin: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO user_preferences (user_id, updated_at) VALUES (?, ?)`,
		id, now,
	); err != nil {
		_ = tx.Rollback()
		return "", fmt.Errorf("insert default preferences: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return id, nil
}

// UpsertSource inserts or updates a source record keyed by domain.
func (d *DB) UpsertSource(ctx context.Context, s Source) (Source, error) {
	now := time.Now().UTC().Unix()
	if s.ID == "" {
		s.ID = strings.ToLower(s.Domain)
	}
	if s.Language == "" {
		s.Language = "en"
	}
	if s.DefaultLean == "" {
		s.DefaultLean = "unknown"
	}
	if s.CreatedAt == 0 {
		s.CreatedAt = now
	}
	s.UpdatedAt = now

	_, err := d.Write.ExecContext(ctx, `
		INSERT INTO sources (
			id, adapter_id, display_name, domain, homepage_url, country, language,
			is_wire_service, default_lean, default_factuality, default_ownership, default_funding,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(domain) DO UPDATE SET
			adapter_id = COALESCE(excluded.adapter_id, sources.adapter_id),
			display_name = excluded.display_name,
			homepage_url = COALESCE(excluded.homepage_url, sources.homepage_url),
			country = COALESCE(excluded.country, sources.country),
			language = excluded.language,
			is_wire_service = excluded.is_wire_service,
			default_lean = excluded.default_lean,
			default_factuality = COALESCE(excluded.default_factuality, sources.default_factuality),
			default_ownership = COALESCE(excluded.default_ownership, sources.default_ownership),
			default_funding = COALESCE(excluded.default_funding, sources.default_funding),
			updated_at = excluded.updated_at`,
		s.ID, s.AdapterID, s.DisplayName, strings.ToLower(s.Domain), s.HomepageURL, s.Country, s.Language,
		boolToInt(s.IsWireService), s.DefaultLean, s.DefaultFactuality, s.DefaultOwnership, s.DefaultFunding,
		s.CreatedAt, s.UpdatedAt,
	)
	if err != nil {
		return Source{}, fmt.Errorf("upsert source %s: %w", s.Domain, err)
	}
	return d.GetSourceByDomain(ctx, s.Domain)
}

// ListSources returns all sources ordered by display name.
func (d *DB) ListSources(ctx context.Context) ([]Source, error) {
	rows, err := d.Read.QueryContext(ctx, `
		SELECT id, adapter_id, display_name, domain, homepage_url, country, language,
		       is_wire_service, default_lean, default_factuality, default_ownership, default_funding,
		       created_at, updated_at
		FROM sources ORDER BY display_name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Source
	for rows.Next() {
		s, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// GetSource returns a single source by ID.
func (d *DB) GetSource(ctx context.Context, id string) (Source, error) {
	row := d.Read.QueryRowContext(ctx, `
		SELECT id, adapter_id, display_name, domain, homepage_url, country, language,
		       is_wire_service, default_lean, default_factuality, default_ownership, default_funding,
		       created_at, updated_at
		FROM sources WHERE id = ?`, id)
	s, err := scanSource(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Source{}, ErrNotFound
	}
	return s, err
}

// GetSourceByDomain returns a single source by domain (case-insensitive).
func (d *DB) GetSourceByDomain(ctx context.Context, domain string) (Source, error) {
	row := d.Read.QueryRowContext(ctx, `
		SELECT id, adapter_id, display_name, domain, homepage_url, country, language,
		       is_wire_service, default_lean, default_factuality, default_ownership, default_funding,
		       created_at, updated_at
		FROM sources WHERE domain = ?`, strings.ToLower(domain))
	s, err := scanSource(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Source{}, ErrNotFound
	}
	return s, err
}

// UpsertRatingPack inserts or updates a rating pack.
func (d *DB) UpsertRatingPack(ctx context.Context, p RatingPack) error {
	now := time.Now().UTC().Unix()
	if p.ImportedAt == 0 {
		p.ImportedAt = now
	}
	p.UpdatedAt = now

	_, err := d.Write.ExecContext(ctx, `
		INSERT INTO rating_packs (
			id, name, version, license, maintainer, priority, enabled, entries_json, source_file, imported_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			version = excluded.version,
			license = excluded.license,
			maintainer = excluded.maintainer,
			priority = excluded.priority,
			enabled = excluded.enabled,
			entries_json = excluded.entries_json,
			source_file = excluded.source_file,
			updated_at = excluded.updated_at`,
		p.ID, p.Name, p.Version, p.License, p.Maintainer, p.Priority, boolToInt(p.Enabled), p.EntriesJSON, p.SourceFile, p.ImportedAt, p.UpdatedAt,
	)
	return err
}

// ListRatingPacks returns all rating packs ordered by priority DESC.
func (d *DB) ListRatingPacks(ctx context.Context) ([]RatingPack, error) {
	rows, err := d.Read.QueryContext(ctx, `
		SELECT id, name, version, license, maintainer, priority, enabled, entries_json, source_file, imported_at, updated_at
		FROM rating_packs ORDER BY priority DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []RatingPack
	for rows.Next() {
		var p RatingPack
		var enabled int
		if err := rows.Scan(&p.ID, &p.Name, &p.Version, &p.License, &p.Maintainer, &p.Priority, &enabled, &p.EntriesJSON, &p.SourceFile, &p.ImportedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.Enabled = enabled == 1
		out = append(out, p)
	}
	return out, rows.Err()
}

// SetRatingPackState updates enabled status and/or priority for a rating pack.
func (d *DB) SetRatingPackState(ctx context.Context, id string, enabled *bool, priority *int) error {
	now := time.Now().UTC().Unix()
	var curEnabled int
	var curPriority int
	err := d.Read.QueryRowContext(ctx, `SELECT enabled, priority FROM rating_packs WHERE id = ?`, id).Scan(&curEnabled, &curPriority)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if enabled != nil {
		curEnabled = boolToInt(*enabled)
	}
	if priority != nil {
		curPriority = *priority
	}
	_, err = d.Write.ExecContext(ctx, `UPDATE rating_packs SET enabled = ?, priority = ?, updated_at = ? WHERE id = ?`, curEnabled, curPriority, now, id)
	return err
}

// DeleteRatingPack deletes a rating pack by ID.
func (d *DB) DeleteRatingPack(ctx context.Context, id string) error {
	res, err := d.Write.ExecContext(ctx, `DELETE FROM rating_packs WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpsertRatingOverride saves a per-user metadata override for a source.
func (d *DB) UpsertRatingOverride(ctx context.Context, ov RatingOverride) error {
	now := time.Now().UTC().Unix()
	ov.UpdatedAt = now
	var isWire *int
	if ov.IsWireService != nil {
		v := boolToInt(*ov.IsWireService)
		isWire = &v
	}
	_, err := d.Write.ExecContext(ctx, `
		INSERT INTO source_rating_overrides (
			user_id, source_id, lean, factuality, ownership, funding_type, is_wire_service, notes, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id, source_id) DO UPDATE SET
			lean = excluded.lean,
			factuality = excluded.factuality,
			ownership = excluded.ownership,
			funding_type = excluded.funding_type,
			is_wire_service = excluded.is_wire_service,
			notes = excluded.notes,
			updated_at = excluded.updated_at`,
		ov.UserID, ov.SourceID, ov.Lean, ov.Factuality, ov.Ownership, ov.FundingType, isWire, ov.Notes, ov.UpdatedAt,
	)
	return err
}

// ListRatingOverrides returns all source overrides for a user keyed by source_id.
func (d *DB) ListRatingOverrides(ctx context.Context, userID string) (map[string]RatingOverride, error) {
	rows, err := d.Read.QueryContext(ctx, `
		SELECT user_id, source_id, lean, factuality, ownership, funding_type, is_wire_service, notes, updated_at
		FROM source_rating_overrides WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]RatingOverride)
	for rows.Next() {
		var ov RatingOverride
		var isWire sql.NullInt64
		if err := rows.Scan(&ov.UserID, &ov.SourceID, &ov.Lean, &ov.Factuality, &ov.Ownership, &ov.FundingType, &isWire, &ov.Notes, &ov.UpdatedAt); err != nil {
			return nil, err
		}
		if isWire.Valid {
			b := isWire.Int64 == 1
			ov.IsWireService = &b
		}
		out[ov.SourceID] = ov
	}
	return out, rows.Err()
}

// DeleteRatingOverride deletes a user's override for a source.
func (d *DB) DeleteRatingOverride(ctx context.Context, userID, sourceID string) error {
	res, err := d.Write.ExecContext(ctx, `DELETE FROM source_rating_overrides WHERE user_id = ? AND source_id = ?`, userID, sourceID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// CreateFeed inserts a new feed record.
func (d *DB) CreateFeed(ctx context.Context, f Feed) (Feed, error) {
	now := time.Now().UTC().Unix()
	if f.ID == "" {
		f.ID = uuid.NewString()
	}
	if f.FeedType == "" {
		f.FeedType = "rss"
	}
	if f.Category == "" {
		f.Category = "general"
	}
	if f.PollIntervalSeconds < 300 {
		f.PollIntervalSeconds = 1800
	}
	if f.NextPollAt == 0 {
		f.NextPollAt = now
	}
	f.CreatedAt = now
	f.UpdatedAt = now

	_, err := d.Write.ExecContext(ctx, `
		INSERT INTO feeds (
			id, source_id, name, url, feed_type, category, poll_interval_seconds, enabled,
			next_poll_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		f.ID, f.SourceID, f.Name, f.URL, f.FeedType, f.Category, f.PollIntervalSeconds, boolToInt(f.Enabled),
		f.NextPollAt, f.CreatedAt, f.UpdatedAt,
	)
	if err != nil {
		return Feed{}, err
	}
	return d.GetFeed(ctx, f.ID)
}

// ListFeeds returns all feeds ordered by category and name.
func (d *DB) ListFeeds(ctx context.Context) ([]Feed, error) {
	rows, err := d.Read.QueryContext(ctx, `
		SELECT id, source_id, name, url, feed_type, category, poll_interval_seconds, enabled,
		       etag, last_modified, last_checked_at, last_success_at, last_http_status,
		       consecutive_failures, next_poll_at, last_error, created_at, updated_at
		FROM feeds ORDER BY category ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Feed
	for rows.Next() {
		f, err := scanFeed(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// GetFeed retrieves a feed by ID.
func (d *DB) GetFeed(ctx context.Context, id string) (Feed, error) {
	row := d.Read.QueryRowContext(ctx, `
		SELECT id, source_id, name, url, feed_type, category, poll_interval_seconds, enabled,
		       etag, last_modified, last_checked_at, last_success_at, last_http_status,
		       consecutive_failures, next_poll_at, last_error, created_at, updated_at
		FROM feeds WHERE id = ?`, id)
	f, err := scanFeed(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Feed{}, ErrNotFound
	}
	return f, err
}

// GetFeedByURL retrieves a feed by exact URL.
func (d *DB) GetFeedByURL(ctx context.Context, url string) (Feed, error) {
	row := d.Read.QueryRowContext(ctx, `
		SELECT id, source_id, name, url, feed_type, category, poll_interval_seconds, enabled,
		       etag, last_modified, last_checked_at, last_success_at, last_http_status,
		       consecutive_failures, next_poll_at, last_error, created_at, updated_at
		FROM feeds WHERE url = ?`, url)
	f, err := scanFeed(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Feed{}, ErrNotFound
	}
	return f, err
}

// UpdateFeed updates editable feed fields.
func (d *DB) UpdateFeed(ctx context.Context, f Feed) (Feed, error) {
	if f.PollIntervalSeconds < 300 {
		f.PollIntervalSeconds = 300
	}
	now := time.Now().UTC().Unix()
	res, err := d.Write.ExecContext(ctx, `
		UPDATE feeds SET
			name = ?, category = ?, poll_interval_seconds = ?, enabled = ?, updated_at = ?
		WHERE id = ?`,
		f.Name, f.Category, f.PollIntervalSeconds, boolToInt(f.Enabled), now, f.ID,
	)
	if err != nil {
		return Feed{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return Feed{}, ErrNotFound
	}
	return d.GetFeed(ctx, f.ID)
}

// DeleteFeed deletes a feed by ID.
func (d *DB) DeleteFeed(ctx context.Context, id string) error {
	res, err := d.Write.ExecContext(ctx, `DELETE FROM feeds WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListDueFeeds returns enabled feeds whose next_poll_at is <= nowEpoch.
func (d *DB) ListDueFeeds(ctx context.Context, nowEpoch int64, limit int) ([]Feed, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := d.Read.QueryContext(ctx, `
		SELECT id, source_id, name, url, feed_type, category, poll_interval_seconds, enabled,
		       etag, last_modified, last_checked_at, last_success_at, last_http_status,
		       consecutive_failures, next_poll_at, last_error, created_at, updated_at
		FROM feeds
		WHERE enabled = 1 AND next_poll_at <= ?
		ORDER BY next_poll_at ASC
		LIMIT ?`, nowEpoch, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Feed
	for rows.Next() {
		f, err := scanFeed(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// UpdateFeedPollResult persists HTTP caching headers, error state, and next poll time.
func (d *DB) UpdateFeedPollResult(ctx context.Context, feedID string, res FeedPollResult) error {
	now := time.Now().UTC().Unix()
	_, err := d.Write.ExecContext(ctx, `
		UPDATE feeds SET
			etag = COALESCE(?, etag),
			last_modified = COALESCE(?, last_modified),
			last_checked_at = ?,
			last_success_at = COALESCE(?, last_success_at),
			last_http_status = ?,
			consecutive_failures = ?,
			next_poll_at = ?,
			last_error = ?,
			updated_at = ?
		WHERE id = ?`,
		res.ETag, res.LastModified, res.CheckedAt, res.SuccessAt, res.HTTPStatus,
		res.ConsecutiveFailures, res.NextPollAt, res.LastError, now, feedID,
	)
	return err
}

// InsertArticleIfNew inserts an article only if canonical_url and (feed_id, external_guid) are unseen.
// It returns inserted=true when a new row was written.
func (d *DB) InsertArticleIfNew(ctx context.Context, a Article) (bool, error) {
	if a.ID == "" {
		a.ID = uuid.NewString()
	}
	if a.CategoriesJSON == "" {
		a.CategoriesJSON = "[]"
	}
	if a.EntitiesJSON == "" {
		a.EntitiesJSON = "[]"
	}
	if a.FetchedAt == 0 {
		a.FetchedAt = time.Now().UTC().Unix()
	}
	if a.PublishedAt == 0 {
		a.PublishedAt = a.FetchedAt
	}

	res, err := d.Write.ExecContext(ctx, `
		INSERT OR IGNORE INTO articles (
			id, source_id, feed_id, cluster_id, canonical_url, external_guid, url_slug_tokens,
			headline, lead_text, body_text, byline, image_url, categories_json, entities_json,
			content_sha256, simhash, minhash_blob, is_wire_reprint, wire_parent_article_id,
			paywall_hint, published_at, fetched_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.SourceID, a.FeedID, a.ClusterID, a.CanonicalURL, a.ExternalGUID, a.URLSlugTokens,
		a.Headline, a.LeadText, a.BodyText, a.Byline, a.ImageURL, a.CategoriesJSON, a.EntitiesJSON,
		a.ContentSHA256, a.SimHash, a.MinHashBlob, boolToInt(a.IsWireReprint), a.WireParentArticleID,
		boolToInt(a.PaywallHint), a.PublishedAt, a.FetchedAt,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ListRecentArticles returns recently published articles with source display info.
func (d *DB) ListRecentArticles(ctx context.Context, limit int) ([]Article, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := d.Read.QueryContext(ctx, `
		SELECT a.id, a.source_id, a.feed_id, a.cluster_id, a.canonical_url, a.external_guid,
		       a.url_slug_tokens, a.headline, a.lead_text, a.body_text, a.byline, a.image_url,
		       a.categories_json, a.entities_json, a.content_sha256, a.simhash, a.minhash_blob,
		       a.is_wire_reprint, a.wire_parent_article_id, a.paywall_hint, a.published_at, a.fetched_at,
		       s.display_name, s.domain, 0.0
		FROM articles a
		JOIN sources s ON s.id = a.source_id
		ORDER BY a.published_at DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanArticles(rows)
}

// SearchArticlesFTS runs a BM25 full-text search against articles_fts using sanitized quoted tokens.
func (d *DB) SearchArticlesFTS(ctx context.Context, rawQuery string, limit int) ([]Article, error) {
	ftsQuery := sanitizeFTSQuery(rawQuery)
	if ftsQuery == "" {
		return d.ListRecentArticles(ctx, limit)
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := d.Read.QueryContext(ctx, `
		SELECT a.id, a.source_id, a.feed_id, a.cluster_id, a.canonical_url, a.external_guid,
		       a.url_slug_tokens, a.headline, a.lead_text, a.body_text, a.byline, a.image_url,
		       a.categories_json, a.entities_json, a.content_sha256, a.simhash, a.minhash_blob,
		       a.is_wire_reprint, a.wire_parent_article_id, a.paywall_hint, a.published_at, a.fetched_at,
		       s.display_name, s.domain,
		       bm25(articles_fts, 3.0, 1.0, 1.5, 2.0) AS rank
		FROM articles_fts
		JOIN articles a ON a.rowid = articles_fts.rowid
		JOIN sources s ON s.id = a.source_id
		WHERE articles_fts MATCH ?
		ORDER BY rank ASC, a.published_at DESC
		LIMIT ?`, ftsQuery, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanArticles(rows)
}

// Stats returns schema version and table counts for health checks.
func (d *DB) Stats(ctx context.Context) (DBStats, error) {
	var st DBStats
	_ = d.Read.QueryRowContext(ctx, `SELECT version FROM schema_migrations ORDER BY applied_at DESC, version DESC LIMIT 1`).Scan(&st.SchemaVersion)
	if err := d.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM sources`).Scan(&st.Sources); err != nil {
		return st, err
	}
	if err := d.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM feeds`).Scan(&st.Feeds); err != nil {
		return st, err
	}
	if err := d.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM articles`).Scan(&st.Articles); err != nil {
		return st, err
	}
	if err := d.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM clusters`).Scan(&st.Clusters); err != nil {
		return st, err
	}
	if err := d.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM rating_packs`).Scan(&st.RatingPacks); err != nil {
		return st, err
	}
	return st, nil
}

// sanitizeFTSQuery splits user input into alphanumeric tokens and double-quotes each token
// so FTS5 operators and punctuation never cause syntax errors.
func sanitizeFTSQuery(raw string) string {
	tokens := strings.FieldsFunc(raw, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if len(tokens) == 0 {
		return ""
	}
	quoted := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		quoted = append(quoted, `"`+strings.ReplaceAll(tok, `"`, `""`)+`"`)
	}
	return strings.Join(quoted, " ")
}

type scanner interface {
	Scan(dest ...any) error
}

func scanSource(sc scanner) (Source, error) {
	var s Source
	var isWire int
	err := sc.Scan(
		&s.ID, &s.AdapterID, &s.DisplayName, &s.Domain, &s.HomepageURL, &s.Country, &s.Language,
		&isWire, &s.DefaultLean, &s.DefaultFactuality, &s.DefaultOwnership, &s.DefaultFunding,
		&s.CreatedAt, &s.UpdatedAt,
	)
	s.IsWireService = isWire == 1
	return s, err
}

func scanFeed(sc scanner) (Feed, error) {
	var f Feed
	var enabled int
	err := sc.Scan(
		&f.ID, &f.SourceID, &f.Name, &f.URL, &f.FeedType, &f.Category, &f.PollIntervalSeconds, &enabled,
		&f.ETag, &f.LastModified, &f.LastCheckedAt, &f.LastSuccessAt, &f.LastHTTPStatus,
		&f.ConsecutiveFailures, &f.NextPollAt, &f.LastError, &f.CreatedAt, &f.UpdatedAt,
	)
	f.Enabled = enabled == 1
	return f, err
}

func scanArticles(rows *sql.Rows) ([]Article, error) {
	var out []Article
	for rows.Next() {
		a, err := scanSingleArticle(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
