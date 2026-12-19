package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// OIDCConfig configures an OpenID Connect Authorization Code + PKCE client.
type OIDCConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURL  string
}

// OIDCDiscovery holds subset of fields from /.well-known/openid-configuration.
type OIDCDiscovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	UserinfoEndpoint      string `json:"userinfo_endpoint"`
}

// OIDCIdentity represents normalized identity claims returned by the OIDC provider.
type OIDCIdentity struct {
	Subject  string
	Username string
	Email    string
}

// OIDCClient performs discovery, authorization URL construction, and PKCE token exchange.
type OIDCClient struct {
	cfg        OIDCConfig
	httpClient *http.Client
	mu         sync.Mutex
	discovery  *OIDCDiscovery
}

// NewOIDCClient creates an OIDCClient using httpClient (or a default timeout client if nil).
func NewOIDCClient(cfg OIDCConfig, httpClient *http.Client) *OIDCClient {
	cfg.Issuer = strings.TrimRight(strings.TrimSpace(cfg.Issuer), "/")
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &OIDCClient{
		cfg:        cfg,
		httpClient: httpClient,
	}
}

// GeneratePKCE creates a base64url-encoded verifier and S256 code challenge.
func GeneratePKCE() (verifier, challenge string, err error) {
	raw := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

// GenerateState generates a random URL-safe state parameter.
func GenerateState() (string, error) {
	raw := make([]byte, 24)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// Discover fetches and caches the issuer's OpenID Connect discovery document.
func (c *OIDCClient) Discover(ctx context.Context) (OIDCDiscovery, error) {
	c.mu.Lock()
	if c.discovery != nil {
		d := *c.discovery
		c.mu.Unlock()
		return d, nil
	}
	c.mu.Unlock()

	if c.cfg.Issuer == "" {
		return OIDCDiscovery{}, errors.New("oidc issuer is not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.Issuer+"/.well-known/openid-configuration", nil)
	if err != nil {
		return OIDCDiscovery{}, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return OIDCDiscovery{}, fmt.Errorf("oidc discovery request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return OIDCDiscovery{}, fmt.Errorf("oidc discovery returned HTTP %d", resp.StatusCode)
	}
	var doc OIDCDiscovery
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return OIDCDiscovery{}, fmt.Errorf("decode oidc discovery: %w", err)
	}
	if doc.AuthorizationEndpoint == "" || doc.TokenEndpoint == "" {
		return OIDCDiscovery{}, errors.New("oidc discovery missing required endpoints")
	}

	c.mu.Lock()
	c.discovery = &doc
	c.mu.Unlock()
	return doc, nil
}

// AuthURL builds the authorization redirect URL using PKCE S256.
func (c *OIDCClient) AuthURL(ctx context.Context, state, codeChallenge string) (string, error) {
	doc, err := c.Discover(ctx)
	if err != nil {
		return "", err
	}
	parsed, err := url.Parse(doc.AuthorizationEndpoint)
	if err != nil {
		return "", err
	}
	q := parsed.Query()
	q.Set("response_type", "code")
	q.Set("client_id", c.cfg.ClientID)
	q.Set("redirect_uri", c.cfg.RedirectURL)
	q.Set("scope", "openid profile email")
	q.Set("state", state)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	parsed.RawQuery = q.Encode()
	return parsed.String(), nil
}

// ExchangeAndUserInfo exchanges an authorization code with PKCE verifier and queries userinfo.
func (c *OIDCClient) ExchangeAndUserInfo(ctx context.Context, code, codeVerifier string) (OIDCIdentity, error) {
	doc, err := c.Discover(ctx)
	if err != nil {
		return OIDCIdentity{}, err
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", c.cfg.RedirectURL)
	form.Set("client_id", c.cfg.ClientID)
	if c.cfg.ClientSecret != "" {
		form.Set("client_secret", c.cfg.ClientSecret)
	}
	if codeVerifier != "" {
		form.Set("code_verifier", codeVerifier)
	}

	tokReq, err := http.NewRequestWithContext(ctx, http.MethodPost, doc.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return OIDCIdentity{}, err
	}
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokReq.Header.Set("Accept", "application/json")

	tokResp, err := c.httpClient.Do(tokReq)
	if err != nil {
		return OIDCIdentity{}, fmt.Errorf("oidc token exchange: %w", err)
	}
	defer tokResp.Body.Close()

	if tokResp.StatusCode != http.StatusOK {
		return OIDCIdentity{}, fmt.Errorf("oidc token exchange returned HTTP %d", tokResp.StatusCode)
	}
	var tokPayload struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(tokResp.Body, 1<<20)).Decode(&tokPayload); err != nil {
		return OIDCIdentity{}, fmt.Errorf("decode oidc token: %w", err)
	}
	if tokPayload.AccessToken == "" {
		return OIDCIdentity{}, errors.New("oidc token response missing access_token")
	}

	if doc.UserinfoEndpoint == "" {
		return OIDCIdentity{}, errors.New("oidc discovery missing userinfo_endpoint")
	}
	uiReq, err := http.NewRequestWithContext(ctx, http.MethodGet, doc.UserinfoEndpoint, nil)
	if err != nil {
		return OIDCIdentity{}, err
	}
	uiReq.Header.Set("Authorization", "Bearer "+tokPayload.AccessToken)
	uiReq.Header.Set("Accept", "application/json")

	uiResp, err := c.httpClient.Do(uiReq)
	if err != nil {
		return OIDCIdentity{}, fmt.Errorf("oidc userinfo request: %w", err)
	}
	defer uiResp.Body.Close()

	if uiResp.StatusCode != http.StatusOK {
		return OIDCIdentity{}, fmt.Errorf("oidc userinfo returned HTTP %d", uiResp.StatusCode)
	}
	var claims struct {
		Sub               string `json:"sub"`
		PreferredUsername string `json:"preferred_username"`
		Email             string `json:"email"`
		Name              string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(uiResp.Body, 1<<20)).Decode(&claims); err != nil {
		return OIDCIdentity{}, fmt.Errorf("decode oidc userinfo: %w", err)
	}

	username := strings.TrimSpace(claims.PreferredUsername)
	if username == "" {
		username = strings.TrimSpace(claims.Email)
	}
	if username == "" {
		username = strings.TrimSpace(claims.Sub)
	}
	if username == "" {
		return OIDCIdentity{}, errors.New("oidc userinfo missing identifier claims")
	}
	return OIDCIdentity{
		Subject:  claims.Sub,
		Username: username,
		Email:    claims.Email,
	}, nil
}
