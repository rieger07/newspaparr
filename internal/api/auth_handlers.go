package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/newspaparr/newspaparr/internal/auth"
	"github.com/newspaparr/newspaparr/internal/db"
)

const (
	sessionCookieName = "newspaparr_session"
	sessionTTLSeconds = 30 * 86400
)

type authContextKey struct{}

type authPrincipal struct {
	User   db.User
	Mode   string // "none", "session", "api_key", "proxy"
	Scopes []string
}

type authUserDTO struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

type authStatusDTO struct {
	AuthRequired  bool         `json:"auth_required"`
	Authenticated bool         `json:"authenticated"`
	Mode          string       `json:"mode"`
	OIDCEnabled   bool         `json:"oidc_enabled"`
	TOTPEnabled   bool         `json:"totp_enabled"`
	User          *authUserDTO `json:"user,omitempty"`
}

func (s *Server) currentUserID(r *http.Request) string {
	if p, ok := r.Context().Value(authContextKey{}).(authPrincipal); ok && p.User.ID != "" {
		return p.User.ID
	}
	return s.adminUserID
}

func isPublicAPIPath(path string) bool {
	switch path {
	case "/api/v1/health", "/api/v1/auth/status", "/api/v1/auth/login", "/api/v1/auth/setup",
		"/api/v1/auth/oidc/login", "/api/v1/auth/oidc/callback":
		return true
	default:
		return false
	}
}

func (s *Server) authRequired(ctx context.Context) (bool, db.User, error) {
	admin, err := s.db.GetUserByID(ctx, s.adminUserID)
	if err != nil {
		return true, db.User{}, err
	}
	required := (admin.PasswordHash != nil && *admin.PasswordHash != "") || s.authTrustProxyHeaders
	return required, admin, nil
}

func (s *Server) resolveAuth(r *http.Request) (principal authPrincipal, authReq bool, ok bool) {
	ctx := r.Context()
	req, admin, err := s.authRequired(ctx)
	if err != nil {
		return authPrincipal{}, true, false
	}

	// 1. Trusted reverse proxy Remote-User header.
	if s.authTrustProxyHeaders && len(s.trustedProxies) > 0 {
		if proxyUser, matched := auth.ExtractTrustedProxyUser(r, "Remote-User", s.trustedProxies); matched {
			u, err := s.db.GetUserByUsername(ctx, proxyUser)
			if err != nil {
				u = admin
			}
			return authPrincipal{User: u, Mode: "proxy", Scopes: []string{"read", "write"}}, req, true
		}
	}

	// 2. Scoped API key (Bearer token or X-Api-Key header).
	rawKey := extractAPIKey(r)
	if rawKey != "" {
		hash := sha256Hex(rawKey)
		now := time.Now().UTC().Unix()
		rec, err := s.db.GetAPIKeyByHash(ctx, hash, now)
		if err == nil {
			u, uerr := s.db.GetUserByID(ctx, rec.UserID)
			if uerr == nil && u.IsActive {
				var scopes []string
				_ = json.Unmarshal([]byte(rec.ScopesJSON), &scopes)
				if len(scopes) == 0 {
					scopes = []string{"read"}
				}
				_ = s.db.TouchAPIKey(ctx, rec.ID, now)
				return authPrincipal{User: u, Mode: "api_key", Scopes: scopes}, req, true
			}
		}
		return authPrincipal{}, req, false
	}

	// 3. Opaque session cookie.
	if cookie, err := r.Cookie(sessionCookieName); err == nil && strings.TrimSpace(cookie.Value) != "" {
		hash := sha256Hex(strings.TrimSpace(cookie.Value))
		now := time.Now().UTC().Unix()
		sess, err := s.db.GetSessionByHash(ctx, hash, now)
		if err == nil {
			u, uerr := s.db.GetUserByID(ctx, sess.UserID)
			if uerr == nil && u.IsActive {
				_ = s.db.TouchSession(ctx, hash, now)
				return authPrincipal{User: u, Mode: "session", Scopes: []string{"read", "write"}}, req, true
			}
		}
	}

	// 4. Open local mode (single-user before any password or proxy auth is enabled).
	if !req {
		return authPrincipal{User: admin, Mode: "none", Scopes: []string{"read", "write"}}, false, true
	}

	return authPrincipal{}, true, false
}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") || isPublicAPIPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}

		principal, _, ok := s.resolveAuth(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}

		if principal.Mode == "api_key" && !isReadOnlyMethod(r.Method) && !slices.Contains(principal.Scopes, "write") {
			writeError(w, http.StatusForbidden, "api key lacks write scope")
			return
		}

		ctx := context.WithValue(r.Context(), authContextKey{}, principal)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	principal, authReq, ok := s.resolveAuth(r)
	resp := authStatusDTO{
		AuthRequired:  authReq,
		Authenticated: ok,
		Mode:          "none",
		OIDCEnabled:   s.oidcClient != nil,
	}
	if ok {
		resp.Mode = principal.Mode
		resp.TOTPEnabled = principal.User.TOTPSecretRef != nil && *principal.User.TOTPSecretRef != ""
		resp.User = &authUserDTO{
			ID:       principal.User.ID,
			Username: principal.User.Username,
			Role:     principal.User.Role,
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAuthSetup(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	admin, err := s.db.GetUserByID(ctx, s.adminUserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if admin.PasswordHash != nil && *admin.PasswordHash != "" {
		writeError(w, http.StatusConflict, "admin password is already configured")
		return
	}

	var body struct {
		Password string `json:"password"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(body.Password) < 8 {
		writeError(w, http.StatusBadRequest, "password must be at least 8 characters")
		return
	}

	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.db.SetUserPasswordHash(ctx, admin.ID, hash); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.issueSessionCookie(w, r, admin.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, authStatusDTO{
		AuthRequired:  true,
		Authenticated: true,
		Mode:          "session",
		User: &authUserDTO{
			ID:       admin.ID,
			Username: admin.Username,
			Role:     admin.Role,
		},
	})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		TOTPCode string `json:"totp_code"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	u, err := s.db.GetUserByUsername(r.Context(), strings.TrimSpace(body.Username))
	if err != nil || !u.IsActive || u.PasswordHash == nil || *u.PasswordHash == "" {
		writeError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	ok, err := auth.VerifyPassword(body.Password, *u.PasswordHash)
	if err != nil || !ok {
		writeError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}

	totpEnabled := u.TOTPSecretRef != nil && *u.TOTPSecretRef != ""
	if totpEnabled {
		if strings.TrimSpace(body.TOTPCode) == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error":         "totp_required",
				"totp_required": true,
			})
			return
		}
		secret, err := s.loadTOTPSecret(r.Context(), u.ID, *u.TOTPSecretRef)
		if err != nil || !auth.VerifyTOTPCode(secret, body.TOTPCode, time.Now().UTC()) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error":         "invalid TOTP code",
				"totp_required": true,
			})
			return
		}
	}

	if err := s.issueSessionCookie(w, r, u.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, authStatusDTO{
		AuthRequired:  true,
		Authenticated: true,
		Mode:          "session",
		OIDCEnabled:   s.oidcClient != nil,
		TOTPEnabled:   totpEnabled,
		User: &authUserDTO{
			ID:       u.ID,
			Username: u.Username,
			Role:     u.Role,
		},
	})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookieName); err == nil && strings.TrimSpace(cookie.Value) != "" {
		_ = s.db.DeleteSession(r.Context(), sha256Hex(strings.TrimSpace(cookie.Value)))
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	p, ok := r.Context().Value(authContextKey{}).(authPrincipal)
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"id":       p.User.ID,
		"username": p.User.Username,
		"role":     p.User.Role,
		"mode":     p.Mode,
	})
}

func (s *Server) handleListAPIKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.db.ListAPIKeys(r.Context(), s.currentUserID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	type dto struct {
		ID         string   `json:"id"`
		Name       string   `json:"name"`
		KeyPrefix  string   `json:"key_prefix"`
		Scopes     []string `json:"scopes"`
		LastUsedAt *int64   `json:"last_used_at,omitempty"`
		ExpiresAt  *int64   `json:"expires_at,omitempty"`
		CreatedAt  int64    `json:"created_at"`
	}
	out := make([]dto, 0, len(keys))
	for _, k := range keys {
		var scopes []string
		_ = json.Unmarshal([]byte(k.ScopesJSON), &scopes)
		if scopes == nil {
			scopes = []string{"read"}
		}
		out = append(out, dto{
			ID:         k.ID,
			Name:       k.Name,
			KeyPrefix:  k.KeyPrefix,
			Scopes:     scopes,
			LastUsedAt: k.LastUsedAt,
			ExpiresAt:  k.ExpiresAt,
			CreatedAt:  k.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name   string   `json:"name"`
		Scopes []string `json:"scopes"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	scopes := normalizeScopes(body.Scopes)
	scopesJSON, _ := json.Marshal(scopes)

	gen, err := auth.GenerateAPIKey()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	rec, err := s.db.CreateAPIKey(r.Context(), db.APIKeyRecord{
		UserID:     s.currentUserID(r),
		Name:       name,
		KeyPrefix:  gen.Prefix,
		KeyHash:    gen.Hash,
		ScopesJSON: string(scopesJSON),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":         rec.ID,
		"name":       rec.Name,
		"key_prefix": rec.KeyPrefix,
		"plaintext":  gen.Plaintext,
		"scopes":     scopes,
		"created_at": rec.CreatedAt,
	})
}

func (s *Server) handleDeleteAPIKey(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.db.DeleteAPIKey(r.Context(), s.currentUserID(r), id); errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "api key not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) issueSessionCookie(w http.ResponseWriter, r *http.Request, userID string) error {
	raw := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return err
	}
	token := hex.EncodeToString(raw)
	now := time.Now().UTC().Unix()
	ua := r.UserAgent()
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	var uaPtr, ipPtr *string
	if ua != "" {
		uaPtr = &ua
	}
	if ip != "" {
		ipPtr = &ip
	}
	if err := s.db.CreateSession(r.Context(), db.Session{
		ID:         sha256Hex(token),
		UserID:     userID,
		UserAgent:  uaPtr,
		IPAddress:  ipPtr,
		ExpiresAt:  now + sessionTTLSeconds,
		CreatedAt:  now,
		LastSeenAt: now,
	}); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   sessionTTLSeconds,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil,
	})
	return nil
}

func extractAPIKey(r *http.Request) string {
	if hdr := strings.TrimSpace(r.Header.Get("X-Api-Key")); hdr != "" {
		return hdr
	}
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
		return strings.TrimSpace(authHdr[7:])
	}
	return ""
}

func isReadOnlyMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

func normalizeScopes(in []string) []string {
	if len(in) == 0 {
		return []string{"read"}
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.ToLower(strings.TrimSpace(s))
		if (s == "read" || s == "write") && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return []string{"read"}
	}
	return out
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
