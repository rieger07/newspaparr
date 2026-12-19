package db

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ListUsers returns all users ordered by creation time.
func (d *DB) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := d.Read.QueryContext(ctx, `
		SELECT id, username, email, password_hash, role, is_active, totp_secret_ref, created_at, updated_at
		FROM users ORDER BY created_at ASC, username ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]User, 0)
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// CreateUser inserts a new user row and initializes default user_preferences.
func (d *DB) CreateUser(ctx context.Context, u User) (User, error) {
	now := time.Now().UTC().Unix()
	if u.ID == "" {
		u.ID = uuid.NewString()
	}
	u.Username = strings.TrimSpace(u.Username)
	if u.Role != "admin" {
		u.Role = "user"
	}
	if u.CreatedAt == 0 {
		u.CreatedAt = now
	}
	u.UpdatedAt = now

	tx, err := d.Write.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO users (id, username, email, password_hash, role, is_active, totp_secret_ref, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.ID, u.Username, u.Email, u.PasswordHash, u.Role, boolToInt(u.IsActive), u.TOTPSecretRef, u.CreatedAt, u.UpdatedAt,
	); err != nil {
		_ = tx.Rollback()
		return User{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO user_preferences (user_id, updated_at) VALUES (?, ?)`,
		u.ID, now,
	); err != nil {
		_ = tx.Rollback()
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return d.GetUserByID(ctx, u.ID)
}

// UpdateUser updates role, active flag, and optionally password_hash for a user.
func (d *DB) UpdateUser(ctx context.Context, u User) (User, error) {
	now := time.Now().UTC().Unix()
	if u.Role != "admin" {
		u.Role = "user"
	}
	res, err := d.Write.ExecContext(ctx, `
		UPDATE users SET role = ?, is_active = ?, password_hash = ?, updated_at = ?
		WHERE id = ?`,
		u.Role, boolToInt(u.IsActive), u.PasswordHash, now, u.ID,
	)
	if err != nil {
		return User{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return User{}, ErrNotFound
	}
	return d.GetUserByID(ctx, u.ID)
}

// DeleteUser removes a user and cascades owned rows via foreign keys.
func (d *DB) DeleteUser(ctx context.Context, id string) error {
	res, err := d.Write.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetUserTOTPSecretRef sets or clears totp_secret_ref on a user record.
func (d *DB) SetUserTOTPSecretRef(ctx context.Context, userID string, ref *string) error {
	now := time.Now().UTC().Unix()
	res, err := d.Write.ExecContext(ctx, `UPDATE users SET totp_secret_ref = ?, updated_at = ? WHERE id = ?`, ref, now, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// EncodeFloat32s serializes a float32 slice as little-endian bytes.
func EncodeFloat32s(vec []float32) []byte {
	buf := make([]byte, len(vec)*4)
	for i, v := range vec {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
	}
	return buf
}

// DecodeFloat32s deserializes little-endian bytes into a float32 slice.
func DecodeFloat32s(raw []byte) []float32 {
	if len(raw) == 0 || len(raw)%4 != 0 {
		return nil
	}
	out := make([]float32, len(raw)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
	}
	return out
}

// GetEmbedding returns a cached embedding vector for (contentSHA256, modelID).
func (d *DB) GetEmbedding(ctx context.Context, contentSHA256, modelID string) ([]float32, bool, error) {
	var raw []byte
	err := d.Read.QueryRowContext(ctx, `
		SELECT vector_f32 FROM article_embeddings WHERE content_sha256 = ? AND model_id = ?`,
		contentSHA256, modelID).Scan(&raw)
	if errors.Is(err, ErrNotFound) || (err != nil && err.Error() == "sql: no rows in result set") {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	vec := DecodeFloat32s(raw)
	if len(vec) == 0 {
		return nil, false, nil
	}
	return vec, true, nil
}

// UpsertEmbedding stores a content-hash-keyed embedding vector in SQLite.
func (d *DB) UpsertEmbedding(ctx context.Context, contentSHA256, modelID string, vec []float32) error {
	if len(vec) == 0 {
		return nil
	}
	now := time.Now().UTC().Unix()
	raw := EncodeFloat32s(vec)
	_, err := d.Write.ExecContext(ctx, `
		INSERT INTO article_embeddings (content_sha256, model_id, dimensions, vector_f32, created_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(content_sha256, model_id) DO UPDATE SET
			dimensions = excluded.dimensions,
			vector_f32 = excluded.vector_f32,
			created_at = excluded.created_at`,
		contentSHA256, modelID, len(vec), raw, now,
	)
	return err
}

// ListWindowEmbeddings returns cached embeddings keyed by article_id for clustered articles in [minPub, maxPub].
func (d *DB) ListWindowEmbeddings(ctx context.Context, modelID string, minPub, maxPub int64) (map[string][]float32, error) {
	rows, err := d.Read.QueryContext(ctx, `
		SELECT a.id, e.vector_f32
		FROM articles a
		JOIN article_embeddings e ON e.content_sha256 = a.content_sha256 AND e.model_id = ?
		WHERE a.published_at BETWEEN ? AND ? AND a.cluster_id IS NOT NULL`,
		modelID, minPub, maxPub)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string][]float32)
	for rows.Next() {
		var articleID string
		var raw []byte
		if err := rows.Scan(&articleID, &raw); err != nil {
			return nil, err
		}
		if vec := DecodeFloat32s(raw); len(vec) > 0 {
			out[articleID] = vec
		}
	}
	return out, rows.Err()
}
