package db

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
)

// CreateNotificationChannel inserts a new notification channel for a user.
func (d *DB) CreateNotificationChannel(ctx context.Context, ch NotificationChannel) (NotificationChannel, error) {
	now := time.Now().UTC().Unix()
	if ch.ID == "" {
		ch.ID = uuid.NewString()
	}
	if ch.ConfigJSON == "" {
		ch.ConfigJSON = "{}"
	}
	if ch.CreatedAt == 0 {
		ch.CreatedAt = now
	}
	ch.UpdatedAt = now

	_, err := d.Write.ExecContext(ctx, `
		INSERT INTO notification_channels (
			id, user_id, name, channel_type, config_json, secret_ref, rss_token_hash, enabled, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ch.ID, ch.UserID, ch.Name, ch.ChannelType, ch.ConfigJSON, ch.SecretRef, ch.RSSTokenHash,
		boolToInt(ch.Enabled), ch.CreatedAt, ch.UpdatedAt,
	)
	if err != nil {
		return NotificationChannel{}, err
	}
	return d.GetNotificationChannel(ctx, ch.UserID, ch.ID)
}

// ListNotificationChannels lists notification channels owned by userID ordered by name.
func (d *DB) ListNotificationChannels(ctx context.Context, userID string) ([]NotificationChannel, error) {
	rows, err := d.Read.QueryContext(ctx, `
		SELECT id, user_id, name, channel_type, config_json, secret_ref, rss_token_hash, enabled, created_at, updated_at
		FROM notification_channels
		WHERE user_id = ?
		ORDER BY name ASC, created_at ASC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]NotificationChannel, 0)
	for rows.Next() {
		ch, err := scanNotificationChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ch)
	}
	return out, rows.Err()
}

// GetNotificationChannel returns a notification channel owned by userID.
func (d *DB) GetNotificationChannel(ctx context.Context, userID, id string) (NotificationChannel, error) {
	row := d.Read.QueryRowContext(ctx, `
		SELECT id, user_id, name, channel_type, config_json, secret_ref, rss_token_hash, enabled, created_at, updated_at
		FROM notification_channels
		WHERE id = ? AND user_id = ?`, id, userID)
	ch, err := scanNotificationChannel(row)
	if errors.Is(err, sql.ErrNoRows) {
		return NotificationChannel{}, ErrNotFound
	}
	return ch, err
}

// GetNotificationChannelByRSSTokenHash looks up an enabled RSS channel by its SHA-256 token hash.
func (d *DB) GetNotificationChannelByRSSTokenHash(ctx context.Context, tokenHash string) (NotificationChannel, error) {
	row := d.Read.QueryRowContext(ctx, `
		SELECT id, user_id, name, channel_type, config_json, secret_ref, rss_token_hash, enabled, created_at, updated_at
		FROM notification_channels
		WHERE rss_token_hash = ? AND channel_type = 'rss' AND enabled = 1`, tokenHash)
	ch, err := scanNotificationChannel(row)
	if errors.Is(err, sql.ErrNoRows) {
		return NotificationChannel{}, ErrNotFound
	}
	return ch, err
}

// UpdateNotificationChannel updates mutable fields on a notification channel owned by userID.
func (d *DB) UpdateNotificationChannel(ctx context.Context, ch NotificationChannel) (NotificationChannel, error) {
	now := time.Now().UTC().Unix()
	if ch.ConfigJSON == "" {
		ch.ConfigJSON = "{}"
	}
	res, err := d.Write.ExecContext(ctx, `
		UPDATE notification_channels SET
			name = ?, config_json = ?, secret_ref = ?, enabled = ?, updated_at = ?
		WHERE id = ? AND user_id = ?`,
		ch.Name, ch.ConfigJSON, ch.SecretRef, boolToInt(ch.Enabled), now, ch.ID, ch.UserID,
	)
	if err != nil {
		return NotificationChannel{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return NotificationChannel{}, ErrNotFound
	}
	return d.GetNotificationChannel(ctx, ch.UserID, ch.ID)
}

// DeleteNotificationChannel deletes a notification channel owned by userID.
func (d *DB) DeleteNotificationChannel(ctx context.Context, userID, id string) error {
	res, err := d.Write.ExecContext(ctx, `DELETE FROM notification_channels WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanNotificationChannel(sc scanner) (NotificationChannel, error) {
	var ch NotificationChannel
	var enabled int
	err := sc.Scan(
		&ch.ID, &ch.UserID, &ch.Name, &ch.ChannelType, &ch.ConfigJSON,
		&ch.SecretRef, &ch.RSSTokenHash, &enabled, &ch.CreatedAt, &ch.UpdatedAt,
	)
	ch.Enabled = enabled == 1
	return ch, err
}

// CreateAlertRule inserts a new alert rule for a user.
func (d *DB) CreateAlertRule(ctx context.Context, r AlertRule) (AlertRule, error) {
	now := time.Now().UTC().Unix()
	if r.ID == "" {
		r.ID = uuid.NewString()
	}
	if r.CriteriaJSON == "" {
		r.CriteriaJSON = "{}"
	}
	if r.ChannelIDsJSON == "" {
		r.ChannelIDsJSON = "[]"
	}
	if r.AutoArchiveFormat == "" {
		r.AutoArchiveFormat = "markdown"
	}
	if r.CooldownSeconds < 0 {
		r.CooldownSeconds = 0
	}
	if r.CreatedAt == 0 {
		r.CreatedAt = now
	}
	r.UpdatedAt = now

	_, err := d.Write.ExecContext(ctx, `
		INSERT INTO alert_rules (
			id, user_id, name, enabled, criteria_json, channel_ids_json,
			auto_archive, auto_archive_format, cooldown_seconds, last_triggered_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.UserID, r.Name, boolToInt(r.Enabled), r.CriteriaJSON, r.ChannelIDsJSON,
		boolToInt(r.AutoArchive), r.AutoArchiveFormat, r.CooldownSeconds, r.LastTriggeredAt, r.CreatedAt, r.UpdatedAt,
	)
	if err != nil {
		return AlertRule{}, err
	}
	return d.GetAlertRule(ctx, r.UserID, r.ID)
}

// ListAlertRules returns all alert rules owned by userID ordered by name.
func (d *DB) ListAlertRules(ctx context.Context, userID string) ([]AlertRule, error) {
	rows, err := d.Read.QueryContext(ctx, `
		SELECT id, user_id, name, enabled, criteria_json, channel_ids_json,
		       auto_archive, auto_archive_format, cooldown_seconds, last_triggered_at, created_at, updated_at
		FROM alert_rules
		WHERE user_id = ?
		ORDER BY name ASC, created_at ASC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanAlertRules(rows)
}

// ListEnabledAlertRules returns all enabled alert rules across all users for event evaluation.
func (d *DB) ListEnabledAlertRules(ctx context.Context) ([]AlertRule, error) {
	rows, err := d.Read.QueryContext(ctx, `
		SELECT id, user_id, name, enabled, criteria_json, channel_ids_json,
		       auto_archive, auto_archive_format, cooldown_seconds, last_triggered_at, created_at, updated_at
		FROM alert_rules
		WHERE enabled = 1
		ORDER BY user_id ASC, created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanAlertRules(rows)
}

// GetAlertRule retrieves one alert rule owned by userID.
func (d *DB) GetAlertRule(ctx context.Context, userID, id string) (AlertRule, error) {
	row := d.Read.QueryRowContext(ctx, `
		SELECT id, user_id, name, enabled, criteria_json, channel_ids_json,
		       auto_archive, auto_archive_format, cooldown_seconds, last_triggered_at, created_at, updated_at
		FROM alert_rules
		WHERE id = ? AND user_id = ?`, id, userID)
	r, err := scanAlertRule(row)
	if errors.Is(err, sql.ErrNoRows) {
		return AlertRule{}, ErrNotFound
	}
	return r, err
}

// UpdateAlertRule updates editable fields on an alert rule owned by userID.
func (d *DB) UpdateAlertRule(ctx context.Context, r AlertRule) (AlertRule, error) {
	now := time.Now().UTC().Unix()
	if r.CriteriaJSON == "" {
		r.CriteriaJSON = "{}"
	}
	if r.ChannelIDsJSON == "" {
		r.ChannelIDsJSON = "[]"
	}
	if r.AutoArchiveFormat == "" {
		r.AutoArchiveFormat = "markdown"
	}
	if r.CooldownSeconds < 0 {
		r.CooldownSeconds = 0
	}
	res, err := d.Write.ExecContext(ctx, `
		UPDATE alert_rules SET
			name = ?, enabled = ?, criteria_json = ?, channel_ids_json = ?,
			auto_archive = ?, auto_archive_format = ?, cooldown_seconds = ?, updated_at = ?
		WHERE id = ? AND user_id = ?`,
		r.Name, boolToInt(r.Enabled), r.CriteriaJSON, r.ChannelIDsJSON,
		boolToInt(r.AutoArchive), r.AutoArchiveFormat, r.CooldownSeconds, now, r.ID, r.UserID,
	)
	if err != nil {
		return AlertRule{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return AlertRule{}, ErrNotFound
	}
	return d.GetAlertRule(ctx, r.UserID, r.ID)
}

// TouchAlertRuleTriggered updates last_triggered_at on an alert rule.
func (d *DB) TouchAlertRuleTriggered(ctx context.Context, ruleID string, triggeredAt int64) error {
	_, err := d.Write.ExecContext(ctx, `
		UPDATE alert_rules SET last_triggered_at = ?, updated_at = ? WHERE id = ?`,
		triggeredAt, triggeredAt, ruleID,
	)
	return err
}

// DeleteAlertRule deletes an alert rule owned by userID.
func (d *DB) DeleteAlertRule(ctx context.Context, userID, id string) error {
	res, err := d.Write.ExecContext(ctx, `DELETE FROM alert_rules WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanAlertRules(rows *sql.Rows) ([]AlertRule, error) {
	out := make([]AlertRule, 0)
	for rows.Next() {
		r, err := scanAlertRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func scanAlertRule(sc scanner) (AlertRule, error) {
	var r AlertRule
	var enabled, autoArch int
	err := sc.Scan(
		&r.ID, &r.UserID, &r.Name, &enabled, &r.CriteriaJSON, &r.ChannelIDsJSON,
		&autoArch, &r.AutoArchiveFormat, &r.CooldownSeconds, &r.LastTriggeredAt, &r.CreatedAt, &r.UpdatedAt,
	)
	r.Enabled = enabled == 1
	r.AutoArchive = autoArch == 1
	return r, err
}

// CreateAlertDelivery records an alert delivery attempt or suppression entry.
func (d *DB) CreateAlertDelivery(ctx context.Context, del AlertDelivery) (AlertDelivery, error) {
	now := time.Now().UTC().Unix()
	if del.ID == "" {
		del.ID = uuid.NewString()
	}
	if del.CreatedAt == 0 {
		del.CreatedAt = now
	}
	_, err := d.Write.ExecContext(ctx, `
		INSERT INTO alert_deliveries (
			id, user_id, rule_id, channel_id, cluster_id, dedupe_key, status, error_message, sent_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		del.ID, del.UserID, del.RuleID, del.ChannelID, del.ClusterID,
		del.DedupeKey, del.Status, del.ErrorMessage, del.SentAt, del.CreatedAt,
	)
	if err != nil {
		return AlertDelivery{}, err
	}
	return del, nil
}

// HasDeliveryByDedupeKey reports whether a sent or suppressed delivery already exists for (ruleID, dedupeKey).
func (d *DB) HasDeliveryByDedupeKey(ctx context.Context, ruleID, dedupeKey string) (bool, error) {
	var exists int
	err := d.Read.QueryRowContext(ctx, `
		SELECT 1 FROM alert_deliveries
		WHERE rule_id = ? AND dedupe_key = ? AND status IN ('sent', 'suppressed')
		LIMIT 1`, ruleID, dedupeKey).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// HasDigestDelivery reports whether a scheduled digest was already recorded for (userID, dedupeKey).
func (d *DB) HasDigestDelivery(ctx context.Context, userID, dedupeKey string) (bool, error) {
	var exists int
	err := d.Read.QueryRowContext(ctx, `
		SELECT 1 FROM alert_deliveries
		WHERE user_id = ? AND rule_id IS NULL AND dedupe_key = ? AND status IN ('sent', 'suppressed')
		LIMIT 1`, userID, dedupeKey).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// ListAlertDeliveries lists recent alert deliveries for userID enriched with rule, channel, and cluster labels.
func (d *DB) ListAlertDeliveries(ctx context.Context, userID string, limit int) ([]AlertDelivery, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := d.Read.QueryContext(ctx, `
		SELECT ad.id, ad.user_id, ad.rule_id, r.name, ad.channel_id, nc.name,
		       ad.cluster_id, c.headline, ad.dedupe_key, ad.status, ad.error_message,
		       ad.sent_at, ad.created_at
		FROM alert_deliveries ad
		LEFT JOIN alert_rules r ON r.id = ad.rule_id
		LEFT JOIN notification_channels nc ON nc.id = ad.channel_id
		LEFT JOIN clusters c ON c.id = ad.cluster_id
		WHERE ad.user_id = ?
		ORDER BY ad.created_at DESC
		LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]AlertDelivery, 0)
	for rows.Next() {
		var del AlertDelivery
		if err := rows.Scan(
			&del.ID, &del.UserID, &del.RuleID, &del.RuleName, &del.ChannelID, &del.ChannelName,
			&del.ClusterID, &del.ClusterHeadline, &del.DedupeKey, &del.Status, &del.ErrorMessage,
			&del.SentAt, &del.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, del)
	}
	return out, rows.Err()
}

// ListClustersForRSSChannel returns distinct clusters delivered to an RSS channel, newest first.
func (d *DB) ListClustersForRSSChannel(ctx context.Context, channelID string, limit int) ([]Cluster, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := d.Read.QueryContext(ctx, `
		SELECT c.id, c.headline, c.headline_origin, c.headline_article_id, c.primary_category,
		       c.entities_json, c.keywords_json, c.article_count, c.counted_source_count, c.wire_reprint_count,
		       c.left_count, c.lean_left_count, c.center_count, c.lean_right_count, c.right_count, c.unknown_count,
		       c.avg_factuality, c.blindspot_side, c.velocity_score, c.trending_score,
		       c.first_published_at, c.last_published_at, c.created_at, c.updated_at
		FROM clusters c
		JOIN (
			SELECT cluster_id, MAX(created_at) AS delivered_at
			FROM alert_deliveries
			WHERE channel_id = ? AND cluster_id IS NOT NULL AND status = 'sent'
			GROUP BY cluster_id
		) d ON d.cluster_id = c.id
		ORDER BY d.delivered_at DESC, c.last_published_at DESC
		LIMIT ?`, channelID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Cluster, 0)
	for rows.Next() {
		c, err := scanCluster(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
