package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// GetUserByID retrieves a user record by primary key.
func (d *DB) GetUserByID(ctx context.Context, id string) (User, error) {
	row := d.Read.QueryRowContext(ctx, `
		SELECT id, username, email, password_hash, role, is_active, totp_secret_ref, created_at, updated_at
		FROM users WHERE id = ?`, id)
	return scanUser(row)
}

// GetUserByUsername retrieves a user record by username (case-insensitive).
func (d *DB) GetUserByUsername(ctx context.Context, username string) (User, error) {
	row := d.Read.QueryRowContext(ctx, `
		SELECT id, username, email, password_hash, role, is_active, totp_secret_ref, created_at, updated_at
		FROM users WHERE username = ?`, username)
	return scanUser(row)
}

// SetUserPasswordHash updates a user's Argon2id password hash.
func (d *DB) SetUserPasswordHash(ctx context.Context, userID, passwordHash string) error {
	now := time.Now().UTC().Unix()
	res, err := d.Write.ExecContext(ctx, `UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`, passwordHash, now, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanUser(sc scanner) (User, error) {
	var u User
	var active int
	err := sc.Scan(&u.ID, &u.Username, &u.Email, &u.PasswordHash, &u.Role, &active, &u.TOTPSecretRef, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	u.IsActive = active == 1
	return u, err
}

// CreateSession inserts a browser session row keyed by the SHA-256 hash of its opaque token.
func (d *DB) CreateSession(ctx context.Context, s Session) error {
	now := time.Now().UTC().Unix()
	if s.CreatedAt == 0 {
		s.CreatedAt = now
	}
	if s.LastSeenAt == 0 {
		s.LastSeenAt = now
	}
	_, err := d.Write.ExecContext(ctx, `
		INSERT INTO sessions (id, user_id, user_agent, ip_address, expires_at, created_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		s.ID, s.UserID, s.UserAgent, s.IPAddress, s.ExpiresAt, s.CreatedAt, s.LastSeenAt,
	)
	return err
}

// GetSessionByHash fetches an active session if it exists and has not expired.
func (d *DB) GetSessionByHash(ctx context.Context, hash string, nowEpoch int64) (Session, error) {
	var s Session
	err := d.Read.QueryRowContext(ctx, `
		SELECT id, user_id, user_agent, ip_address, expires_at, created_at, last_seen_at
		FROM sessions WHERE id = ? AND expires_at > ?`, hash, nowEpoch).
		Scan(&s.ID, &s.UserID, &s.UserAgent, &s.IPAddress, &s.ExpiresAt, &s.CreatedAt, &s.LastSeenAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	return s, err
}

// TouchSession updates last_seen_at for a session.
func (d *DB) TouchSession(ctx context.Context, hash string, nowEpoch int64) error {
	_, err := d.Write.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ? WHERE id = ?`, nowEpoch, hash)
	return err
}

// DeleteSession deletes a session by hash.
func (d *DB) DeleteSession(ctx context.Context, hash string) error {
	_, err := d.Write.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, hash)
	return err
}

// DeleteUserSessions revokes all sessions belonging to userID.
func (d *DB) DeleteUserSessions(ctx context.Context, userID string) error {
	_, err := d.Write.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

// CreateAPIKey inserts a new scoped API key record.
func (d *DB) CreateAPIKey(ctx context.Context, k APIKeyRecord) (APIKeyRecord, error) {
	now := time.Now().UTC().Unix()
	if k.ID == "" {
		k.ID = uuid.NewString()
	}
	if k.ScopesJSON == "" {
		k.ScopesJSON = `["read"]`
	}
	if k.CreatedAt == 0 {
		k.CreatedAt = now
	}
	_, err := d.Write.ExecContext(ctx, `
		INSERT INTO api_keys (id, user_id, name, key_prefix, key_hash, scopes_json, last_used_at, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		k.ID, k.UserID, k.Name, k.KeyPrefix, k.KeyHash, k.ScopesJSON, k.LastUsedAt, k.ExpiresAt, k.CreatedAt,
	)
	if err != nil {
		return APIKeyRecord{}, err
	}
	return k, nil
}

// ListAPIKeys returns API keys for userID without exposing key hashes.
func (d *DB) ListAPIKeys(ctx context.Context, userID string) ([]APIKeyRecord, error) {
	rows, err := d.Read.QueryContext(ctx, `
		SELECT id, user_id, name, key_prefix, scopes_json, last_used_at, expires_at, created_at
		FROM api_keys WHERE user_id = ? ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]APIKeyRecord, 0)
	for rows.Next() {
		var k APIKeyRecord
		if err := rows.Scan(&k.ID, &k.UserID, &k.Name, &k.KeyPrefix, &k.ScopesJSON, &k.LastUsedAt, &k.ExpiresAt, &k.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// GetAPIKeyByHash retrieves an API key by SHA-256 hash if not expired.
func (d *DB) GetAPIKeyByHash(ctx context.Context, hash string, nowEpoch int64) (APIKeyRecord, error) {
	var k APIKeyRecord
	err := d.Read.QueryRowContext(ctx, `
		SELECT id, user_id, name, key_prefix, key_hash, scopes_json, last_used_at, expires_at, created_at
		FROM api_keys
		WHERE key_hash = ? AND (expires_at IS NULL OR expires_at > ?)`, hash, nowEpoch).
		Scan(&k.ID, &k.UserID, &k.Name, &k.KeyPrefix, &k.KeyHash, &k.ScopesJSON, &k.LastUsedAt, &k.ExpiresAt, &k.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return APIKeyRecord{}, ErrNotFound
	}
	return k, err
}

// TouchAPIKey updates last_used_at for an API key.
func (d *DB) TouchAPIKey(ctx context.Context, id string, nowEpoch int64) error {
	_, err := d.Write.ExecContext(ctx, `UPDATE api_keys SET last_used_at = ? WHERE id = ?`, nowEpoch, id)
	return err
}

// DeleteAPIKey deletes an API key belonging to userID.
func (d *DB) DeleteAPIKey(ctx context.Context, userID, id string) error {
	res, err := d.Write.ExecContext(ctx, `DELETE FROM api_keys WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpsertVaultSecret inserts or rotates an encrypted credential envelope.
func (d *DB) UpsertVaultSecret(ctx context.Context, r VaultSecretRecord) (VaultSecretMeta, error) {
	now := time.Now().UTC().Unix()
	if r.ID == "" {
		r.ID = uuid.NewString()
	}
	if r.KeyVersion <= 0 {
		r.KeyVersion = 1
	}
	if r.CreatedAt == 0 {
		r.CreatedAt = now
	}
	r.UpdatedAt = now

	_, err := d.Write.ExecContext(ctx, `
		INSERT INTO vault_secrets (id, user_id, scope, key_name, nonce, ciphertext, key_version, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id, scope, key_name) DO UPDATE SET
			nonce = excluded.nonce,
			ciphertext = excluded.ciphertext,
			key_version = excluded.key_version,
			updated_at = excluded.updated_at`,
		r.ID, r.UserID, r.Scope, r.KeyName, r.Nonce, r.Ciphertext, r.KeyVersion, r.CreatedAt, r.UpdatedAt,
	)
	if err != nil {
		return VaultSecretMeta{}, err
	}
	rec, err := d.GetVaultSecret(ctx, r.UserID, r.Scope, r.KeyName)
	if err != nil {
		return VaultSecretMeta{}, err
	}
	return rec.VaultSecretMeta, nil
}

// ListVaultSecrets returns metadata only (no nonce or ciphertext) for userID.
func (d *DB) ListVaultSecrets(ctx context.Context, userID string) ([]VaultSecretMeta, error) {
	rows, err := d.Read.QueryContext(ctx, `
		SELECT id, scope, key_name, key_version, created_at, updated_at
		FROM vault_secrets WHERE user_id = ? ORDER BY scope ASC, key_name ASC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]VaultSecretMeta, 0)
	for rows.Next() {
		var m VaultSecretMeta
		if err := rows.Scan(&m.ID, &m.Scope, &m.KeyName, &m.KeyVersion, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// GetVaultSecret retrieves an encrypted secret envelope by user, scope, and key name.
func (d *DB) GetVaultSecret(ctx context.Context, userID, scope, keyName string) (VaultSecretRecord, error) {
	var r VaultSecretRecord
	err := d.Read.QueryRowContext(ctx, `
		SELECT id, user_id, scope, key_name, nonce, ciphertext, key_version, created_at, updated_at
		FROM vault_secrets WHERE user_id = ? AND scope = ? AND key_name = ?`, userID, scope, keyName).
		Scan(&r.ID, &r.UserID, &r.Scope, &r.KeyName, &r.Nonce, &r.Ciphertext, &r.KeyVersion, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return VaultSecretRecord{}, ErrNotFound
	}
	return r, err
}

// DeleteVaultSecret deletes an encrypted secret by user, scope, and key name.
func (d *DB) DeleteVaultSecret(ctx context.Context, userID, scope, keyName string) error {
	res, err := d.Write.ExecContext(ctx, `DELETE FROM vault_secrets WHERE user_id = ? AND scope = ? AND key_name = ?`, userID, scope, keyName)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetArticleState updates read and/or starred state for (userID, articleID).
func (d *DB) SetArticleState(ctx context.Context, userID, articleID string, isRead, isStarred *bool) (UserArticleState, error) {
	cur, err := d.GetArticleState(ctx, userID, articleID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return UserArticleState{}, err
	}
	now := time.Now().UTC().Unix()
	cur.UserID = userID
	cur.ArticleID = articleID
	cur.UpdatedAt = now
	if isRead != nil {
		cur.IsRead = *isRead
		if *isRead {
			cur.ReadAt = &now
		} else {
			cur.ReadAt = nil
		}
	}
	if isStarred != nil {
		cur.IsStarred = *isStarred
		if *isStarred {
			cur.StarredAt = &now
		} else {
			cur.StarredAt = nil
		}
	}

	_, err = d.Write.ExecContext(ctx, `
		INSERT INTO user_article_states (user_id, article_id, is_read, is_starred, read_at, starred_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id, article_id) DO UPDATE SET
			is_read = excluded.is_read,
			is_starred = excluded.is_starred,
			read_at = excluded.read_at,
			starred_at = excluded.starred_at,
			updated_at = excluded.updated_at`,
		cur.UserID, cur.ArticleID, boolToInt(cur.IsRead), boolToInt(cur.IsStarred), cur.ReadAt, cur.StarredAt, cur.UpdatedAt,
	)
	if err != nil {
		return UserArticleState{}, err
	}
	return cur, nil
}

// GetArticleState returns persisted read/star flags for one article, or zero state if unset.
func (d *DB) GetArticleState(ctx context.Context, userID, articleID string) (UserArticleState, error) {
	var s UserArticleState
	var readInt, starInt int
	err := d.Read.QueryRowContext(ctx, `
		SELECT user_id, article_id, is_read, is_starred, read_at, starred_at, updated_at
		FROM user_article_states WHERE user_id = ? AND article_id = ?`, userID, articleID).
		Scan(&s.UserID, &s.ArticleID, &readInt, &starInt, &s.ReadAt, &s.StarredAt, &s.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return UserArticleState{UserID: userID, ArticleID: articleID}, nil
	}
	s.IsRead = readInt == 1
	s.IsStarred = starInt == 1
	return s, err
}

// ListArticleStates returns a map of articleID -> UserArticleState for the requested article IDs.
func (d *DB) ListArticleStates(ctx context.Context, userID string, articleIDs []string) (map[string]UserArticleState, error) {
	out := make(map[string]UserArticleState, len(articleIDs))
	if len(articleIDs) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(articleIDs))
	args := make([]any, 0, len(articleIDs)+1)
	args = append(args, userID)
	for i, id := range articleIDs {
		placeholders[i] = "?"
		args = append(args, id)
	}
	query := fmt.Sprintf(`
		SELECT user_id, article_id, is_read, is_starred, read_at, starred_at, updated_at
		FROM user_article_states
		WHERE user_id = ? AND article_id IN (%s)`, strings.Join(placeholders, ","))
	rows, err := d.Read.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var s UserArticleState
		var readInt, starInt int
		if err := rows.Scan(&s.UserID, &s.ArticleID, &readInt, &starInt, &s.ReadAt, &s.StarredAt, &s.UpdatedAt); err != nil {
			return nil, err
		}
		s.IsRead = readInt == 1
		s.IsStarred = starInt == 1
		out[s.ArticleID] = s
	}
	return out, rows.Err()
}

// UpdateArticleBody caches extracted reader-mode plain text on the article row.
func (d *DB) UpdateArticleBody(ctx context.Context, articleID, bodyText string) error {
	_, err := d.Write.ExecContext(ctx, `UPDATE articles SET body_text = ? WHERE id = ?`, bodyText, articleID)
	return err
}

// CreateArchive inserts a new archive record.
func (d *DB) CreateArchive(ctx context.Context, a Archive) (Archive, error) {
	now := time.Now().UTC().Unix()
	if a.ID == "" {
		a.ID = uuid.NewString()
	}
	if a.Status == "" {
		a.Status = "pending"
	}
	if a.CreatedAt == 0 {
		a.CreatedAt = now
	}
	a.UpdatedAt = now
	_, err := d.Write.ExecContext(ctx, `
		INSERT INTO archives (
			id, user_id, article_id, format, status, markdown_path, pdf_path, assets_dir,
			total_bytes, content_sha256, remote_provider, remote_file_id, remote_synced_at,
			error_message, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.UserID, a.ArticleID, a.Format, a.Status, a.MarkdownPath, a.PDFPath, a.AssetsDir,
		a.TotalBytes, a.ContentSHA256, a.RemoteProvider, a.RemoteFileID, a.RemoteSyncedAt,
		a.ErrorMessage, a.CreatedAt, a.UpdatedAt,
	)
	if err != nil {
		return Archive{}, err
	}
	return d.GetArchive(ctx, a.UserID, a.ID)
}

// UpdateArchive updates archival output paths, status, digest, and error fields.
func (d *DB) UpdateArchive(ctx context.Context, a Archive) (Archive, error) {
	a.UpdatedAt = time.Now().UTC().Unix()
	res, err := d.Write.ExecContext(ctx, `
		UPDATE archives SET
			status = ?, markdown_path = ?, pdf_path = ?, assets_dir = ?, total_bytes = ?,
			content_sha256 = ?, remote_provider = ?, remote_file_id = ?, remote_synced_at = ?,
			error_message = ?, updated_at = ?
		WHERE id = ? AND user_id = ?`,
		a.Status, a.MarkdownPath, a.PDFPath, a.AssetsDir, a.TotalBytes,
		a.ContentSHA256, a.RemoteProvider, a.RemoteFileID, a.RemoteSyncedAt,
		a.ErrorMessage, a.UpdatedAt, a.ID, a.UserID,
	)
	if err != nil {
		return Archive{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return Archive{}, ErrNotFound
	}
	return d.GetArchive(ctx, a.UserID, a.ID)
}

// GetArchive retrieves a single archive owned by userID with article headline and source name.
func (d *DB) GetArchive(ctx context.Context, userID, archiveID string) (Archive, error) {
	row := d.Read.QueryRowContext(ctx, `
		SELECT ar.id, ar.user_id, ar.article_id, a.headline, s.display_name, ar.format, ar.status,
		       ar.markdown_path, ar.pdf_path, ar.assets_dir, ar.total_bytes, ar.content_sha256,
		       ar.remote_provider, ar.remote_file_id, ar.remote_synced_at, ar.error_message,
		       ar.created_at, ar.updated_at
		FROM archives ar
		JOIN articles a ON a.id = ar.article_id
		JOIN sources s ON s.id = a.source_id
		WHERE ar.id = ? AND ar.user_id = ?`, archiveID, userID)
	ar, err := scanArchive(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Archive{}, ErrNotFound
	}
	return ar, err
}

// ListArchives lists archives owned by userID newest first.
func (d *DB) ListArchives(ctx context.Context, userID string, limit int) ([]Archive, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	rows, err := d.Read.QueryContext(ctx, `
		SELECT ar.id, ar.user_id, ar.article_id, a.headline, s.display_name, ar.format, ar.status,
		       ar.markdown_path, ar.pdf_path, ar.assets_dir, ar.total_bytes, ar.content_sha256,
		       ar.remote_provider, ar.remote_file_id, ar.remote_synced_at, ar.error_message,
		       ar.created_at, ar.updated_at
		FROM archives ar
		JOIN articles a ON a.id = ar.article_id
		JOIN sources s ON s.id = a.source_id
		WHERE ar.user_id = ?
		ORDER BY ar.created_at DESC
		LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Archive, 0)
	for rows.Next() {
		ar, err := scanArchive(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ar)
	}
	return out, rows.Err()
}

// DeleteArchive deletes an archive record owned by userID.
func (d *DB) DeleteArchive(ctx context.Context, userID, archiveID string) error {
	res, err := d.Write.ExecContext(ctx, `DELETE FROM archives WHERE id = ? AND user_id = ?`, archiveID, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanArchive(sc scanner) (Archive, error) {
	var ar Archive
	err := sc.Scan(
		&ar.ID, &ar.UserID, &ar.ArticleID, &ar.ArticleHeadline, &ar.SourceName, &ar.Format, &ar.Status,
		&ar.MarkdownPath, &ar.PDFPath, &ar.AssetsDir, &ar.TotalBytes, &ar.ContentSHA256,
		&ar.RemoteProvider, &ar.RemoteFileID, &ar.RemoteSyncedAt, &ar.ErrorMessage,
		&ar.CreatedAt, &ar.UpdatedAt,
	)
	return ar, err
}

// EnqueueJob inserts a queued background job into SQLite.
func (d *DB) EnqueueJob(ctx context.Context, jobType, payloadJSON string, priority int, runAfter int64) (Job, error) {
	now := time.Now().UTC().Unix()
	if runAfter == 0 {
		runAfter = now
	}
	j := Job{
		ID:          uuid.NewString(),
		JobType:     jobType,
		PayloadJSON: payloadJSON,
		Status:      "queued",
		Priority:    priority,
		Attempts:    0,
		MaxAttempts: 5,
		RunAfter:    runAfter,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	_, err := d.Write.ExecContext(ctx, `
		INSERT INTO jobs (id, job_type, payload_json, status, priority, attempts, max_attempts, run_after, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		j.ID, j.JobType, j.PayloadJSON, j.Status, j.Priority, j.Attempts, j.MaxAttempts, j.RunAfter, j.CreatedAt, j.UpdatedAt,
	)
	return j, err
}

// ClaimNextJob atomically claims one ready job with a lease duration.
func (d *DB) ClaimNextJob(ctx context.Context, nowEpoch, leaseSeconds int64) (Job, bool, error) {
	tx, err := d.Write.BeginTx(ctx, nil)
	if err != nil {
		return Job{}, false, err
	}
	var j Job
	err = tx.QueryRowContext(ctx, `
		SELECT id, job_type, payload_json, status, priority, attempts, max_attempts, run_after, locked_until, last_error, created_at, updated_at
		FROM jobs
		WHERE (status = 'queued' AND run_after <= ?)
		   OR (status = 'running' AND locked_until IS NOT NULL AND locked_until < ?)
		ORDER BY priority DESC, run_after ASC
		LIMIT 1`, nowEpoch, nowEpoch).
		Scan(&j.ID, &j.JobType, &j.PayloadJSON, &j.Status, &j.Priority, &j.Attempts, &j.MaxAttempts, &j.RunAfter, &j.LockedUntil, &j.LastError, &j.CreatedAt, &j.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		_ = tx.Rollback()
		return Job{}, false, nil
	}
	if err != nil {
		_ = tx.Rollback()
		return Job{}, false, err
	}
	lease := nowEpoch + leaseSeconds
	j.Status = "running"
	j.Attempts++
	j.LockedUntil = &lease
	j.UpdatedAt = nowEpoch
	if _, err := tx.ExecContext(ctx, `
		UPDATE jobs SET status = 'running', attempts = ?, locked_until = ?, updated_at = ? WHERE id = ?`,
		j.Attempts, lease, nowEpoch, j.ID,
	); err != nil {
		_ = tx.Rollback()
		return Job{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Job{}, false, err
	}
	return j, true, nil
}

// CompleteJob marks a claimed job completed.
func (d *DB) CompleteJob(ctx context.Context, id string) error {
	now := time.Now().UTC().Unix()
	_, err := d.Write.ExecContext(ctx, `
		UPDATE jobs SET status = 'completed', locked_until = NULL, updated_at = ? WHERE id = ?`, now, id)
	return err
}

// FailJob marks a job failed (re-queued with backoff) or dead once max attempts are exhausted.
func (d *DB) FailJob(ctx context.Context, id, errMsg string, retryAt int64) error {
	now := time.Now().UTC().Unix()
	_, err := d.Write.ExecContext(ctx, `
		UPDATE jobs SET
			status = CASE WHEN attempts >= max_attempts THEN 'dead' ELSE 'queued' END,
			run_after = ?,
			locked_until = NULL,
			last_error = ?,
			updated_at = ?
		WHERE id = ?`, retryAt, errMsg, now, id)
	return err
}

// RunRetentionPrune deletes expired unstarred/unarchived articles, orphaned clusters,
// stale embeddings, expired sessions, old alert deliveries, and completed/dead jobs,
// then runs PRAGMA incremental_vacuum(200).
func (d *DB) RunRetentionPrune(ctx context.Context, cutoffEpoch, nowEpoch int64) (RetentionReport, error) {
	var report RetentionReport
	tx, err := d.Write.BeginTx(ctx, nil)
	if err != nil {
		return report, err
	}

	// 1. Clear wire_parent_article_id pointers referencing expiring articles.
	if _, err := tx.ExecContext(ctx, `
		UPDATE articles
		SET wire_parent_article_id = NULL
		WHERE wire_parent_article_id IN (
			SELECT a.id FROM articles a
			WHERE a.published_at < ?
			  AND NOT EXISTS (SELECT 1 FROM user_article_states s WHERE s.article_id = a.id AND s.is_starred = 1)
			  AND NOT EXISTS (SELECT 1 FROM archives ar WHERE ar.article_id = a.id)
		)`, cutoffEpoch); err != nil {
		_ = tx.Rollback()
		return report, fmt.Errorf("detach expiring wire parents: %w", err)
	}

	// 2. Delete expired unstarred, unarchived articles (trg_articles_ad cleans FTS5).
	res, err := tx.ExecContext(ctx, `
		DELETE FROM articles
		WHERE published_at < ?
		  AND NOT EXISTS (SELECT 1 FROM user_article_states s WHERE s.article_id = articles.id AND s.is_starred = 1)
		  AND NOT EXISTS (SELECT 1 FROM archives ar WHERE ar.article_id = articles.id)`, cutoffEpoch)
	if err != nil {
		_ = tx.Rollback()
		return report, fmt.Errorf("delete expired articles: %w", err)
	}
	report.ArticlesDeleted, _ = res.RowsAffected()

	// 3. Delete orphaned clusters with zero remaining articles.
	res, err = tx.ExecContext(ctx, `
		DELETE FROM clusters
		WHERE NOT EXISTS (SELECT 1 FROM articles a WHERE a.cluster_id = clusters.id)`)
	if err != nil {
		_ = tx.Rollback()
		return report, fmt.Errorf("delete orphaned clusters: %w", err)
	}
	report.ClustersDeleted, _ = res.RowsAffected()

	// 4. Delete stale cached embeddings.
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM article_embeddings
		WHERE NOT EXISTS (SELECT 1 FROM articles a WHERE a.content_sha256 = article_embeddings.content_sha256)`); err != nil {
		_ = tx.Rollback()
		return report, fmt.Errorf("delete stale embeddings: %w", err)
	}

	// 5. Delete expired sessions, old alert deliveries, and completed/dead jobs.
	res, err = tx.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, nowEpoch)
	if err != nil {
		_ = tx.Rollback()
		return report, fmt.Errorf("delete expired sessions: %w", err)
	}
	report.SessionsDeleted, _ = res.RowsAffected()

	if _, err := tx.ExecContext(ctx, `DELETE FROM alert_deliveries WHERE created_at < ?`, cutoffEpoch); err != nil {
		_ = tx.Rollback()
		return report, fmt.Errorf("delete old alert deliveries: %w", err)
	}

	res, err = tx.ExecContext(ctx, `DELETE FROM jobs WHERE status IN ('completed', 'dead') AND updated_at < ?`, cutoffEpoch)
	if err != nil {
		_ = tx.Rollback()
		return report, fmt.Errorf("delete old jobs: %w", err)
	}
	report.JobsDeleted, _ = res.RowsAffected()

	if err := tx.Commit(); err != nil {
		return report, err
	}

	// 6. Reclaim freed SQLite pages incrementally outside the transaction.
	_, _ = d.Write.ExecContext(ctx, `PRAGMA incremental_vacuum(200);`)
	return report, nil
}
