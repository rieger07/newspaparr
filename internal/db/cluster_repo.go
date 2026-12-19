package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

const articleSelectCols = `
	a.id, a.source_id, a.feed_id, a.cluster_id, a.canonical_url, a.external_guid,
	a.url_slug_tokens, a.headline, a.lead_text, a.body_text, a.byline, a.image_url,
	a.categories_json, a.entities_json, a.content_sha256, a.simhash, a.minhash_blob,
	a.is_wire_reprint, a.wire_parent_article_id, a.paywall_hint, a.published_at, a.fetched_at,
	s.display_name, s.domain`

// GetUserPreferences returns persisted thresholds for userID, falling back to defaults if missing.
func (d *DB) GetUserPreferences(ctx context.Context, userID string) (UserPreferences, error) {
	var p UserPreferences
	var mlHeadlines int
	err := d.Read.QueryRowContext(ctx, `
		SELECT user_id, blindspot_min_sources, blindspot_low_pct, blindspot_high_pct, min_factuality,
		       quiet_hours_json, digest_schedule_json, ml_headlines_enabled, updated_at
		FROM user_preferences WHERE user_id = ?`, userID).
		Scan(&p.UserID, &p.BlindspotMinSources, &p.BlindspotLowPct, &p.BlindspotHighPct, &p.MinFactuality,
			&p.QuietHoursJSON, &p.DigestScheduleJSON, &mlHeadlines, &p.UpdatedAt)
	p.MLHeadlinesEnabled = mlHeadlines == 1
	if errors.Is(err, sql.ErrNoRows) {
		return UserPreferences{
			UserID:              userID,
			BlindspotMinSources: 5,
			BlindspotLowPct:     0.20,
			BlindspotHighPct:    0.33,
			MinFactuality:       0.0,
		}, nil
	}
	return p, err
}

// UpdateUserPreferences saves user-scoped Blindspot, factuality, quiet-hours, digest, and ML preferences.
func (d *DB) UpdateUserPreferences(ctx context.Context, p UserPreferences) (UserPreferences, error) {
	now := time.Now().UTC().Unix()
	p.UpdatedAt = now
	_, err := d.Write.ExecContext(ctx, `
		INSERT INTO user_preferences (
			user_id, blindspot_min_sources, blindspot_low_pct, blindspot_high_pct, min_factuality,
			quiet_hours_json, digest_schedule_json, ml_headlines_enabled, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			blindspot_min_sources = excluded.blindspot_min_sources,
			blindspot_low_pct = excluded.blindspot_low_pct,
			blindspot_high_pct = excluded.blindspot_high_pct,
			min_factuality = excluded.min_factuality,
			quiet_hours_json = excluded.quiet_hours_json,
			digest_schedule_json = excluded.digest_schedule_json,
			ml_headlines_enabled = excluded.ml_headlines_enabled,
			updated_at = excluded.updated_at`,
		p.UserID, p.BlindspotMinSources, p.BlindspotLowPct, p.BlindspotHighPct, p.MinFactuality,
		p.QuietHoursJSON, p.DigestScheduleJSON, boolToInt(p.MLHeadlinesEnabled), p.UpdatedAt,
	)
	if err != nil {
		return UserPreferences{}, err
	}
	return d.GetUserPreferences(ctx, p.UserID)
}

// GetArticle retrieves a single article by ID along with source name and domain.
func (d *DB) GetArticle(ctx context.Context, id string) (Article, error) {
	row := d.Read.QueryRowContext(ctx, `SELECT `+articleSelectCols+`, 0.0
		FROM articles a
		JOIN sources s ON s.id = a.source_id
		WHERE a.id = ?`, id)
	a, err := scanSingleArticle(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Article{}, ErrNotFound
	}
	return a, err
}

// UpdateArticleClusterMetadata persists clustering assignment, entities, and wire fingerprint fields.
func (d *DB) UpdateArticleClusterMetadata(
	ctx context.Context,
	articleID string,
	clusterID *string,
	entitiesJSON string,
	simhash *int64,
	minhashBlob []byte,
	isWireReprint bool,
	wireParentID *string,
) error {
	if entitiesJSON == "" {
		entitiesJSON = "[]"
	}
	res, err := d.Write.ExecContext(ctx, `
		UPDATE articles SET
			cluster_id = ?,
			entities_json = ?,
			simhash = ?,
			minhash_blob = ?,
			is_wire_reprint = ?,
			wire_parent_article_id = ?
		WHERE id = ?`,
		clusterID, entitiesJSON, simhash, minhashBlob, boolToInt(isWireReprint), wireParentID, articleID,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetArticleCluster reassigns one article to targetClusterID without altering its fingerprints.
func (d *DB) SetArticleCluster(ctx context.Context, articleID, clusterID string) error {
	res, err := d.Write.ExecContext(ctx, `UPDATE articles SET cluster_id = ? WHERE id = ?`, clusterID, articleID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListUnclusteredArticles returns articles without a cluster_id ordered oldest first.
func (d *DB) ListUnclusteredArticles(ctx context.Context, limit int) ([]Article, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := d.Read.QueryContext(ctx, `SELECT `+articleSelectCols+`, 0.0
		FROM articles a
		JOIN sources s ON s.id = a.source_id
		WHERE a.cluster_id IS NULL
		ORDER BY a.published_at ASC
		LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanArticles(rows)
}

// ListWindowArticles returns clustered articles published within [minPub, maxPub], excluding one ID.
func (d *DB) ListWindowArticles(ctx context.Context, minPub, maxPub int64, excludeArticleID string, limit int) ([]Article, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := d.Read.QueryContext(ctx, `SELECT `+articleSelectCols+`, 0.0
		FROM articles a
		JOIN sources s ON s.id = a.source_id
		WHERE a.published_at BETWEEN ? AND ?
		  AND a.id != ?
		  AND a.cluster_id IS NOT NULL
		ORDER BY a.published_at DESC
		LIMIT ?`, minPub, maxPub, excludeArticleID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanArticles(rows)
}

// SearchFTSCandidatesInWindow queries articles_fts using OR-joined sanitized tokens
// inside the given publication window and returns candidates ranked by BM25.
func (d *DB) SearchFTSCandidatesInWindow(ctx context.Context, tokens []string, minPub, maxPub int64, excludeArticleID string, limit int) ([]FTSCandidate, error) {
	ftsQuery := sanitizeFTSOrQuery(tokens)
	if ftsQuery == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 60
	}
	rows, err := d.Read.QueryContext(ctx, `SELECT `+articleSelectCols+`,
		bm25(articles_fts, 3.0, 1.0, 1.5, 2.0) AS rank
		FROM articles_fts
		JOIN articles a ON a.rowid = articles_fts.rowid
		JOIN sources s ON s.id = a.source_id
		WHERE articles_fts MATCH ?
		  AND a.published_at BETWEEN ? AND ?
		  AND a.id != ?
		  AND a.cluster_id IS NOT NULL
		ORDER BY rank ASC, a.published_at DESC
		LIMIT ?`, ftsQuery, minPub, maxPub, excludeArticleID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	arts, err := scanArticles(rows)
	if err != nil {
		return nil, err
	}
	out := make([]FTSCandidate, 0, len(arts))
	for _, a := range arts {
		out = append(out, FTSCandidate{Article: a, BM25: a.Rank})
	}
	return out, nil
}

// UpsertCluster inserts or updates a cluster row.
func (d *DB) UpsertCluster(ctx context.Context, c Cluster) error {
	now := time.Now().UTC().Unix()
	if c.HeadlineOrigin == "" {
		c.HeadlineOrigin = "deterministic"
	}
	if c.PrimaryCategory == "" {
		c.PrimaryCategory = "general"
	}
	if c.EntitiesJSON == "" {
		c.EntitiesJSON = "[]"
	}
	if c.KeywordsJSON == "" {
		c.KeywordsJSON = "[]"
	}
	if c.CreatedAt == 0 {
		c.CreatedAt = now
	}
	c.UpdatedAt = now

	_, err := d.Write.ExecContext(ctx, `
		INSERT INTO clusters (
			id, headline, headline_origin, headline_article_id, primary_category,
			entities_json, keywords_json, article_count, counted_source_count, wire_reprint_count,
			left_count, lean_left_count, center_count, lean_right_count, right_count, unknown_count,
			avg_factuality, blindspot_side, velocity_score, trending_score,
			first_published_at, last_published_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			headline = excluded.headline,
			headline_origin = excluded.headline_origin,
			headline_article_id = excluded.headline_article_id,
			primary_category = excluded.primary_category,
			entities_json = excluded.entities_json,
			keywords_json = excluded.keywords_json,
			article_count = excluded.article_count,
			counted_source_count = excluded.counted_source_count,
			wire_reprint_count = excluded.wire_reprint_count,
			left_count = excluded.left_count,
			lean_left_count = excluded.lean_left_count,
			center_count = excluded.center_count,
			lean_right_count = excluded.lean_right_count,
			right_count = excluded.right_count,
			unknown_count = excluded.unknown_count,
			avg_factuality = excluded.avg_factuality,
			blindspot_side = excluded.blindspot_side,
			velocity_score = excluded.velocity_score,
			trending_score = excluded.trending_score,
			first_published_at = excluded.first_published_at,
			last_published_at = excluded.last_published_at,
			updated_at = excluded.updated_at`,
		c.ID, c.Headline, c.HeadlineOrigin, c.HeadlineArticleID, c.PrimaryCategory,
		c.EntitiesJSON, c.KeywordsJSON, c.ArticleCount, c.CountedSourceCount, c.WireReprintCount,
		c.LeftCount, c.LeanLeftCount, c.CenterCount, c.LeanRightCount, c.RightCount, c.UnknownCount,
		c.AvgFactuality, c.BlindspotSide, c.VelocityScore, c.TrendingScore,
		c.FirstPublishedAt, c.LastPublishedAt, c.CreatedAt, c.UpdatedAt,
	)
	return err
}

// GetCluster returns a single cluster by ID.
func (d *DB) GetCluster(ctx context.Context, id string) (Cluster, error) {
	row := d.Read.QueryRowContext(ctx, `
		SELECT id, headline, headline_origin, headline_article_id, primary_category,
		       entities_json, keywords_json, article_count, counted_source_count, wire_reprint_count,
		       left_count, lean_left_count, center_count, lean_right_count, right_count, unknown_count,
		       avg_factuality, blindspot_side, velocity_score, trending_score,
		       first_published_at, last_published_at, created_at, updated_at
		FROM clusters WHERE id = ?`, id)
	c, err := scanCluster(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Cluster{}, ErrNotFound
	}
	return c, err
}

// DeleteCluster deletes a cluster row by ID.
func (d *DB) DeleteCluster(ctx context.Context, id string) error {
	res, err := d.Write.ExecContext(ctx, `DELETE FROM clusters WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListClusters queries clusters using faceted filters and sorting.
func (d *DB) ListClusters(ctx context.Context, f ClusterFilter) ([]Cluster, error) {
	where := make([]string, 0, 8)
	args := make([]any, 0, 12)

	if cat := strings.TrimSpace(strings.ToLower(f.Category)); cat != "" && cat != "all" {
		where = append(where, "LOWER(c.primary_category) = ?")
		args = append(args, cat)
	}
	switch strings.ToLower(strings.TrimSpace(f.BlindspotMode)) {
	case "true", "1", "any":
		where = append(where, "c.blindspot_side IS NOT NULL")
	case "left":
		where = append(where, "c.blindspot_side = 'left'")
	case "right":
		where = append(where, "c.blindspot_side = 'right'")
	}
	switch strings.ToLower(strings.TrimSpace(f.LeanBucket)) {
	case "left":
		where = append(where, "c.left_count > 0")
	case "lean_left":
		where = append(where, "c.lean_left_count > 0")
	case "center":
		where = append(where, "c.center_count > 0")
	case "lean_right":
		where = append(where, "c.lean_right_count > 0")
	case "right":
		where = append(where, "c.right_count > 0")
	}
	if f.MinFactuality != nil && *f.MinFactuality > 0 {
		where = append(where, "c.avg_factuality IS NOT NULL AND c.avg_factuality >= ?")
		args = append(args, *f.MinFactuality)
	}
	if f.SinceEpoch > 0 {
		where = append(where, "c.last_published_at >= ?")
		args = append(args, f.SinceEpoch)
	}
	if sid := strings.TrimSpace(f.SourceID); sid != "" {
		where = append(where, "EXISTS (SELECT 1 FROM articles a WHERE a.cluster_id = c.id AND a.source_id = ?)")
		args = append(args, sid)
	}
	if q := sanitizeFTSQuery(f.Query); q != "" {
		where = append(where, "EXISTS (SELECT 1 FROM articles_fts JOIN articles a ON a.rowid = articles_fts.rowid WHERE a.cluster_id = c.id AND articles_fts MATCH ?)")
		args = append(args, q)
	}

	sqlStr := `
		SELECT c.id, c.headline, c.headline_origin, c.headline_article_id, c.primary_category,
		       c.entities_json, c.keywords_json, c.article_count, c.counted_source_count, c.wire_reprint_count,
		       c.left_count, c.lean_left_count, c.center_count, c.lean_right_count, c.right_count, c.unknown_count,
		       c.avg_factuality, c.blindspot_side, c.velocity_score, c.trending_score,
		       c.first_published_at, c.last_published_at, c.created_at, c.updated_at
		FROM clusters c`
	if len(where) > 0 {
		sqlStr += " WHERE " + strings.Join(where, " AND ")
	}

	switch strings.ToLower(strings.TrimSpace(f.Sort)) {
	case "recent":
		sqlStr += " ORDER BY c.last_published_at DESC, c.trending_score DESC"
	case "sources":
		sqlStr += " ORDER BY c.counted_source_count DESC, c.last_published_at DESC"
	default:
		sqlStr += " ORDER BY c.trending_score DESC, c.last_published_at DESC"
	}

	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	sqlStr += " LIMIT ? OFFSET ?"
	args = append(args, limit, offset)

	rows, err := d.Read.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Cluster
	for rows.Next() {
		c, err := scanCluster(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListClusterArticles returns all articles assigned to clusterID ordered oldest first.
func (d *DB) ListClusterArticles(ctx context.Context, clusterID string) ([]Article, error) {
	rows, err := d.Read.QueryContext(ctx, `SELECT `+articleSelectCols+`, 0.0
		FROM articles a
		JOIN sources s ON s.id = a.source_id
		WHERE a.cluster_id = ?
		ORDER BY a.published_at ASC`, clusterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanArticles(rows)
}

// ListClusterSourceNames returns distinct source display names for each cluster ID.
func (d *DB) ListClusterSourceNames(ctx context.Context, clusterIDs []string) (map[string][]string, error) {
	out := make(map[string][]string, len(clusterIDs))
	if len(clusterIDs) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(clusterIDs))
	args := make([]any, len(clusterIDs))
	for i, id := range clusterIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	query := fmt.Sprintf(`
		SELECT DISTINCT a.cluster_id, s.display_name
		FROM articles a
		JOIN sources s ON s.id = a.source_id
		WHERE a.cluster_id IN (%s)
		ORDER BY a.is_wire_reprint ASC, s.display_name ASC`, strings.Join(placeholders, ","))
	rows, err := d.Read.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var cid, name string
		if err := rows.Scan(&cid, &name); err != nil {
			return nil, err
		}
		out[cid] = append(out[cid], name)
	}
	return out, rows.Err()
}

// ReassignClusterArticles moves all articles from fromClusterID into toClusterID.
func (d *DB) ReassignClusterArticles(ctx context.Context, fromClusterID, toClusterID string) error {
	_, err := d.Write.ExecContext(ctx, `UPDATE articles SET cluster_id = ? WHERE cluster_id = ?`, toClusterID, fromClusterID)
	return err
}

// ListAllClusterIDs returns IDs for all clusters ordered by most recent update.
func (d *DB) ListAllClusterIDs(ctx context.Context) ([]string, error) {
	rows, err := d.Read.QueryContext(ctx, `SELECT id FROM clusters ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func sanitizeFTSOrQuery(tokens []string) string {
	seen := make(map[string]struct{}, len(tokens))
	parts := make([]string, 0, len(tokens))
	for _, raw := range tokens {
		sub := strings.FieldsFunc(raw, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		})
		for _, tok := range sub {
			tok = strings.ToLower(strings.TrimSpace(tok))
			if tok == "" {
				continue
			}
			if _, ok := seen[tok]; ok {
				continue
			}
			seen[tok] = struct{}{}
			parts = append(parts, `"`+strings.ReplaceAll(tok, `"`, `""`)+`"`)
		}
	}
	return strings.Join(parts, " OR ")
}

func scanCluster(sc scanner) (Cluster, error) {
	var c Cluster
	err := sc.Scan(
		&c.ID, &c.Headline, &c.HeadlineOrigin, &c.HeadlineArticleID, &c.PrimaryCategory,
		&c.EntitiesJSON, &c.KeywordsJSON, &c.ArticleCount, &c.CountedSourceCount, &c.WireReprintCount,
		&c.LeftCount, &c.LeanLeftCount, &c.CenterCount, &c.LeanRightCount, &c.RightCount, &c.UnknownCount,
		&c.AvgFactuality, &c.BlindspotSide, &c.VelocityScore, &c.TrendingScore,
		&c.FirstPublishedAt, &c.LastPublishedAt, &c.CreatedAt, &c.UpdatedAt,
	)
	return c, err
}

func scanSingleArticle(sc scanner) (Article, error) {
	var a Article
	var isWire, paywall int
	err := sc.Scan(
		&a.ID, &a.SourceID, &a.FeedID, &a.ClusterID, &a.CanonicalURL, &a.ExternalGUID,
		&a.URLSlugTokens, &a.Headline, &a.LeadText, &a.BodyText, &a.Byline, &a.ImageURL,
		&a.CategoriesJSON, &a.EntitiesJSON, &a.ContentSHA256, &a.SimHash, &a.MinHashBlob,
		&isWire, &a.WireParentArticleID, &paywall, &a.PublishedAt, &a.FetchedAt,
		&a.SourceName, &a.SourceDomain, &a.Rank,
	)
	a.IsWireReprint = isWire == 1
	a.PaywallHint = paywall == 1
	return a, err
}
