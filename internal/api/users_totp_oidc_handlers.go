package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/newspaparr/newspaparr/internal/auth"
	"github.com/newspaparr/newspaparr/internal/db"
	"github.com/newspaparr/newspaparr/internal/vault"
)

const (
	totpVaultScope      = "auth"
	totpPendingKeyName  = "auth.totp.pending"
	totpActiveKeyName   = "auth.totp.secret"
	oidcStateCookieName = "newspaparr_oidc_state"
)

type userResponse struct {
	ID          string  `json:"id"`
	Username    string  `json:"username"`
	Email       *string `json:"email,omitempty"`
	Role        string  `json:"role"`
	IsActive    bool    `json:"is_active"`
	TOTPEnabled bool    `json:"totp_enabled"`
	CreatedAt   int64   `json:"created_at"`
	UpdatedAt   int64   `json:"updated_at"`
}

func toUserResponse(u db.User) userResponse {
	return userResponse{
		ID:          u.ID,
		Username:    u.Username,
		Email:       u.Email,
		Role:        u.Role,
		IsActive:    u.IsActive,
		TOTPEnabled: u.TOTPSecretRef != nil && *u.TOTPSecretRef != "",
		CreatedAt:   u.CreatedAt,
		UpdatedAt:   u.UpdatedAt,
	}
}

func (s *Server) storeTOTPSecret(ctx context.Context, userID, keyName, secret string) error {
	env, err := s.vault.Encrypt(userID, totpVaultScope, keyName, 1, []byte(secret))
	if err != nil {
		return err
	}
	_, err = s.db.UpsertVaultSecret(ctx, db.VaultSecretRecord{
		UserID: userID,
		VaultSecretMeta: db.VaultSecretMeta{
			Scope:      totpVaultScope,
			KeyName:    keyName,
			KeyVersion: env.KeyVersion,
		},
		Nonce:      env.Nonce,
		Ciphertext: env.Ciphertext,
	})
	return err
}

func (s *Server) loadTOTPSecret(ctx context.Context, userID, keyName string) (string, error) {
	if s.vault == nil {
		return "", errors.New("vault not configured")
	}
	rec, err := s.db.GetVaultSecret(ctx, userID, totpVaultScope, keyName)
	if err != nil {
		return "", err
	}
	pt, err := s.vault.Decrypt(userID, totpVaultScope, keyName, vault.Envelope{
		Nonce:      rec.Nonce,
		Ciphertext: rec.Ciphertext,
		KeyVersion: rec.KeyVersion,
	})
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

func (s *Server) handleTOTPEnroll(w http.ResponseWriter, r *http.Request) {
	if s.vault == nil {
		writeError(w, http.StatusServiceUnavailable, "credential vault not configured")
		return
	}
	userID := s.currentUserID(r)
	u, err := s.db.GetUserByID(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.storeTOTPSecret(r.Context(), userID, totpPendingKeyName, secret); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"secret":      secret,
		"otpauth_uri": auth.BuildOTPAuthURI("Newspaparr", u.Username, secret),
	})
}

func (s *Server) handleTOTPVerify(w http.ResponseWriter, r *http.Request) {
	if s.vault == nil {
		writeError(w, http.StatusServiceUnavailable, "credential vault not configured")
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	userID := s.currentUserID(r)
	secret, err := s.loadTOTPSecret(r.Context(), userID, totpPendingKeyName)
	if err != nil {
		writeError(w, http.StatusBadRequest, "no pending TOTP enrollment found")
		return
	}
	if !auth.VerifyTOTPCode(secret, body.Code, time.Now().UTC()) {
		writeError(w, http.StatusUnauthorized, "invalid TOTP verification code")
		return
	}
	if err := s.storeTOTPSecret(r.Context(), userID, totpActiveKeyName, secret); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.db.DeleteVaultSecret(r.Context(), userID, totpVaultScope, totpPendingKeyName)
	ref := totpActiveKeyName
	if err := s.db.SetUserTOTPSecretRef(r.Context(), userID, &ref); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"totp_enabled": true})
}

func (s *Server) handleTOTPDisable(w http.ResponseWriter, r *http.Request) {
	if s.vault == nil {
		writeError(w, http.StatusServiceUnavailable, "credential vault not configured")
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	userID := s.currentUserID(r)
	u, err := s.db.GetUserByID(r.Context(), userID)
	if err != nil || u.TOTPSecretRef == nil || *u.TOTPSecretRef == "" {
		writeError(w, http.StatusBadRequest, "TOTP is not enabled")
		return
	}
	secret, err := s.loadTOTPSecret(r.Context(), userID, *u.TOTPSecretRef)
	if err != nil || !auth.VerifyTOTPCode(secret, body.Code, time.Now().UTC()) {
		writeError(w, http.StatusUnauthorized, "invalid TOTP code")
		return
	}
	_ = s.db.DeleteVaultSecret(r.Context(), userID, totpVaultScope, *u.TOTPSecretRef)
	if err := s.db.SetUserTOTPSecretRef(r.Context(), userID, nil); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"totp_enabled": false})
}

func (s *Server) handleOIDCLogin(w http.ResponseWriter, r *http.Request) {
	if s.oidcClient == nil {
		writeError(w, http.StatusNotFound, "OIDC is not configured")
		return
	}
	state, err := auth.GenerateState()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	verifier, challenge, err := auth.GeneratePKCE()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	authURL, err := s.oidcClient.AuthURL(r.Context(), state, challenge)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	cookieJSON, _ := json.Marshal(map[string]string{"state": state, "verifier": verifier})
	http.SetCookie(w, &http.Cookie{
		Name:     oidcStateCookieName,
		Value:    base64.RawURLEncoding.EncodeToString(cookieJSON),
		Path:     "/api/v1/auth/oidc",
		MaxAge:   600,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil,
	})
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	if s.oidcClient == nil {
		writeError(w, http.StatusNotFound, "OIDC is not configured")
		return
	}
	stateCookie, err := r.Cookie(oidcStateCookieName)
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing OIDC state cookie")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     oidcStateCookieName,
		Value:    "",
		Path:     "/api/v1/auth/oidc",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil,
	})

	decoded, err := base64.RawURLEncoding.DecodeString(stateCookie.Value)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid OIDC state cookie")
		return
	}
	var saved struct {
		State    string `json:"state"`
		Verifier string `json:"verifier"`
	}
	if err := json.Unmarshal(decoded, &saved); err != nil {
		writeError(w, http.StatusBadRequest, "invalid OIDC state cookie")
		return
	}
	if r.URL.Query().Get("state") == "" || r.URL.Query().Get("state") != saved.State {
		writeError(w, http.StatusBadRequest, "OIDC state mismatch")
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		writeError(w, http.StatusBadRequest, "missing authorization code")
		return
	}

	identity, err := s.oidcClient.ExchangeAndUserInfo(r.Context(), code, saved.Verifier)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	u, err := s.db.GetUserByUsername(r.Context(), identity.Username)
	if errors.Is(err, db.ErrNotFound) {
		var emailPtr *string
		if identity.Email != "" {
			e := identity.Email
			emailPtr = &e
		}
		u, err = s.db.CreateUser(r.Context(), db.User{
			Username: identity.Username,
			Email:    emailPtr,
			Role:     "user",
			IsActive: true,
		})
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !u.IsActive {
		writeError(w, http.StatusForbidden, "account is disabled")
		return
	}
	if err := s.issueSessionCookie(w, r, u.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	if p, ok := r.Context().Value(authContextKey{}).(authPrincipal); ok {
		if p.User.Role != "admin" {
			writeError(w, http.StatusForbidden, "admin role required")
			return false
		}
		return true
	}
	u, err := s.db.GetUserByID(r.Context(), s.currentUserID(r))
	if err != nil || u.Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required")
		return false
	}
	return true
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	users, err := s.db.ListUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]userResponse, 0, len(users))
	for _, u := range users {
		out = append(out, toUserResponse(u))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var body struct {
		Username string  `json:"username"`
		Email    *string `json:"email"`
		Password string  `json:"password"`
		Role     string  `json:"role"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	username := strings.TrimSpace(body.Username)
	if username == "" {
		writeError(w, http.StatusBadRequest, "username is required")
		return
	}
	if len(body.Password) < 8 {
		writeError(w, http.StatusBadRequest, "password must be at least 8 characters")
		return
	}
	role := strings.ToLower(strings.TrimSpace(body.Role))
	if role == "" {
		role = "user"
	}
	if role != "admin" && role != "user" {
		writeError(w, http.StatusBadRequest, "role must be admin or user")
		return
	}

	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var emailPtr *string
	if body.Email != nil && strings.TrimSpace(*body.Email) != "" {
		e := strings.TrimSpace(*body.Email)
		emailPtr = &e
	}
	u, err := s.db.CreateUser(r.Context(), db.User{
		Username:     username,
		Email:        emailPtr,
		PasswordHash: &hash,
		Role:         role,
		IsActive:     true,
	})
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			writeError(w, http.StatusConflict, "username or email already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, toUserResponse(u))
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	targetID := r.PathValue("id")
	u, err := s.db.GetUserByID(r.Context(), targetID)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var body struct {
		Role     *string `json:"role"`
		IsActive *bool   `json:"is_active"`
		Password *string `json:"password"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Role != nil {
		role := strings.ToLower(strings.TrimSpace(*body.Role))
		if role != "admin" && role != "user" {
			writeError(w, http.StatusBadRequest, "role must be admin or user")
			return
		}
		u.Role = role
	}
	if body.IsActive != nil {
		u.IsActive = *body.IsActive
	}
	if body.Password != nil && *body.Password != "" {
		if len(*body.Password) < 8 {
			writeError(w, http.StatusBadRequest, "password must be at least 8 characters")
			return
		}
		h, err := auth.HashPassword(*body.Password)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		u.PasswordHash = &h
	}

	updated, err := s.db.UpdateUser(r.Context(), u)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toUserResponse(updated))
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	targetID := r.PathValue("id")
	if targetID == s.currentUserID(r) {
		writeError(w, http.StatusBadRequest, "cannot delete the currently authenticated user")
		return
	}
	if err := s.db.DeleteUser(r.Context(), targetID); errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "user not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
