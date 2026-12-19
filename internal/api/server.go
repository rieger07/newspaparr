package api

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/netip"
	"path"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/newspaparr/newspaparr/internal/adapter"
	"github.com/newspaparr/newspaparr/internal/archive"
	"github.com/newspaparr/newspaparr/internal/auth"
	"github.com/newspaparr/newspaparr/internal/cluster"
	"github.com/newspaparr/newspaparr/internal/db"
	"github.com/newspaparr/newspaparr/internal/ingest"
	"github.com/newspaparr/newspaparr/internal/notify"
	"github.com/newspaparr/newspaparr/internal/vault"
)

// Server wires HTTP routes for the Newspaparr REST API, SSE stream, and embedded SPA.
type Server struct {
	db                    *db.DB
	adminUserID           string
	builtinAdapter        fs.FS
	customAdapters        string
	mu                    sync.RWMutex
	registry              *adapter.Registry
	fetcher               *ingest.Fetcher
	clusterEngine         *cluster.Engine
	notifier              *notify.Engine
	vault                 *vault.Vault
	archiver              *archive.Archiver
	oidcClient            *auth.OIDCClient
	authTrustProxyHeaders bool
	trustedProxies        []netip.Prefix
	mlEnabled             bool
	mlEmbedModel          string
	mlChatModel           string
	proxyCount            int
	browserSidecarEnabled bool
	retentionDays         atomic.Int64
	broker                *Broker
	spaFS                 fs.FS
	mux                   *http.ServeMux
}

// Config bundles dependencies for constructing a Server.
type Config struct {
	DB                    *db.DB
	AdminUserID           string
	BuiltinAdaptersFS     fs.FS
	CustomAdaptersDir     string
	Registry              *adapter.Registry
	Fetcher               *ingest.Fetcher
	ClusterEngine         *cluster.Engine
	Notifier              *notify.Engine
	Vault                 *vault.Vault
	Archiver              *archive.Archiver
	OIDCClient            *auth.OIDCClient
	AuthTrustProxyHeaders bool
	TrustedProxies        []netip.Prefix
	MLEnabled             bool
	MLEmbedModel          string
	MLChatModel           string
	ProxyCount            int
	BrowserSidecarEnabled bool
	RetentionDays         int
	Broker                *Broker
	SPAFS                 fs.FS
}

// NewServer builds the HTTP handler mux.
func NewServer(cfg Config) *Server {
	broker := cfg.Broker
	if broker == nil {
		broker = NewBroker()
	}
	retDays := cfg.RetentionDays
	if retDays <= 0 {
		retDays = 30
	}
	s := &Server{
		db:                    cfg.DB,
		adminUserID:           cfg.AdminUserID,
		builtinAdapter:        cfg.BuiltinAdaptersFS,
		customAdapters:        cfg.CustomAdaptersDir,
		registry:              cfg.Registry,
		fetcher:               cfg.Fetcher,
		clusterEngine:         cfg.ClusterEngine,
		notifier:              cfg.Notifier,
		vault:                 cfg.Vault,
		archiver:              cfg.Archiver,
		oidcClient:            cfg.OIDCClient,
		authTrustProxyHeaders: cfg.AuthTrustProxyHeaders,
		trustedProxies:        cfg.TrustedProxies,
		mlEnabled:             cfg.MLEnabled,
		mlEmbedModel:          cfg.MLEmbedModel,
		mlChatModel:           cfg.MLChatModel,
		proxyCount:            cfg.ProxyCount,
		browserSidecarEnabled: cfg.BrowserSidecarEnabled,
		broker:                broker,
		spaFS:                 cfg.SPAFS,
		mux:                   http.NewServeMux(),
	}
	s.retentionDays.Store(int64(retDays))
	s.registerRoutes()
	return s
}

// ServeHTTP delegates requests through auth middleware into the configured ServeMux.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.authMiddleware(s.mux).ServeHTTP(w, r)
}

// SyncAdapterSources upserts source rows for every manifest in the current registry.
func (s *Server) SyncAdapterSources(ctx context.Context) error {
	s.mu.RLock()
	reg := s.registry
	s.mu.RUnlock()
	if reg == nil {
		return nil
	}

	for _, m := range reg.All() {
		if len(m.Domains) == 0 {
			continue
		}
		domain := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(m.Domains[0]), "www."))
		if domain == "" {
			continue
		}
		adapterID := m.ID
		var homepage *string
		if m.Homepage != "" {
			hp := m.Homepage
			homepage = &hp
		}
		lang := m.Language
		if lang == "" {
			lang = "en"
		}
		lean := m.Defaults.Lean
		if lean == "" {
			lean = "unknown"
		}
		if _, err := s.db.UpsertSource(ctx, db.Source{
			ID:                domain,
			AdapterID:         &adapterID,
			DisplayName:       m.Name,
			Domain:            domain,
			HomepageURL:       homepage,
			Country:           m.Defaults.Country,
			Language:          lang,
			IsWireService:     m.IsWireService,
			DefaultLean:       lean,
			DefaultFactuality: m.Defaults.Factuality,
			DefaultOwnership:  m.Defaults.Ownership,
			DefaultFunding:    m.Defaults.FundingType,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /api/v1/health", s.handleHealth)

	s.mux.HandleFunc("GET /api/v1/auth/status", s.handleAuthStatus)
	s.mux.HandleFunc("POST /api/v1/auth/setup", s.handleAuthSetup)
	s.mux.HandleFunc("POST /api/v1/auth/login", s.handleAuthLogin)
	s.mux.HandleFunc("POST /api/v1/auth/logout", s.handleAuthLogout)
	s.mux.HandleFunc("GET /api/v1/auth/me", s.handleAuthMe)
	s.mux.HandleFunc("GET /api/v1/auth/api-keys", s.handleListAPIKeys)
	s.mux.HandleFunc("POST /api/v1/auth/api-keys", s.handleCreateAPIKey)
	s.mux.HandleFunc("DELETE /api/v1/auth/api-keys/{id}", s.handleDeleteAPIKey)

	s.mux.HandleFunc("POST /api/v1/auth/2fa/enroll", s.handleTOTPEnroll)
	s.mux.HandleFunc("POST /api/v1/auth/2fa/verify", s.handleTOTPVerify)
	s.mux.HandleFunc("POST /api/v1/auth/2fa/disable", s.handleTOTPDisable)

	s.mux.HandleFunc("GET /api/v1/auth/oidc/login", s.handleOIDCLogin)
	s.mux.HandleFunc("GET /api/v1/auth/oidc/callback", s.handleOIDCCallback)

	s.mux.HandleFunc("GET /api/v1/users", s.handleListUsers)
	s.mux.HandleFunc("POST /api/v1/users", s.handleCreateUser)
	s.mux.HandleFunc("PATCH /api/v1/users/{id}", s.handleUpdateUser)
	s.mux.HandleFunc("DELETE /api/v1/users/{id}", s.handleDeleteUser)

	s.mux.HandleFunc("GET /api/v1/vault", s.handleListVaultSecrets)
	s.mux.HandleFunc("PUT /api/v1/vault/{scope}/{key_name}", s.handlePutVaultSecret)
	s.mux.HandleFunc("DELETE /api/v1/vault/{scope}/{key_name}", s.handleDeleteVaultSecret)

	s.mux.HandleFunc("GET /api/v1/sources", s.handleListSources)
	s.mux.HandleFunc("PUT /api/v1/sources/{id}/override", s.handlePutSourceOverride)
	s.mux.HandleFunc("DELETE /api/v1/sources/{id}/override", s.handleDeleteSourceOverride)

	s.mux.HandleFunc("GET /api/v1/feeds", s.handleListFeeds)
	s.mux.HandleFunc("POST /api/v1/feeds", s.handleCreateFeed)
	s.mux.HandleFunc("PATCH /api/v1/feeds/{id}", s.handleUpdateFeed)
	s.mux.HandleFunc("DELETE /api/v1/feeds/{id}", s.handleDeleteFeed)
	s.mux.HandleFunc("POST /api/v1/feeds/{id}/poll", s.handlePollFeed)
	s.mux.HandleFunc("POST /api/v1/feeds/opml/import", s.handleOPMLImport)
	s.mux.HandleFunc("GET /api/v1/feeds/opml/export", s.handleOPMLExport)

	s.mux.HandleFunc("GET /api/v1/adapters", s.handleListAdapters)
	s.mux.HandleFunc("GET /api/v1/adapters/{id}", s.handleGetAdapter)
	s.mux.HandleFunc("POST /api/v1/adapters/reload", s.handleReloadAdapters)

	s.mux.HandleFunc("GET /api/v1/rating-packs", s.handleListRatingPacks)
	s.mux.HandleFunc("POST /api/v1/rating-packs/import", s.handleImportRatingPack)
	s.mux.HandleFunc("PATCH /api/v1/rating-packs/{id}", s.handlePatchRatingPack)
	s.mux.HandleFunc("DELETE /api/v1/rating-packs/{id}", s.handleDeleteRatingPack)

	s.mux.HandleFunc("GET /api/v1/clusters", s.handleListClusters)
	s.mux.HandleFunc("GET /api/v1/clusters/{id}", s.handleGetCluster)
	s.mux.HandleFunc("POST /api/v1/clusters/merge", s.handleMergeClusters)
	s.mux.HandleFunc("POST /api/v1/clusters/{id}/split", s.handleSplitCluster)
	s.mux.HandleFunc("POST /api/v1/clusters/recompute", s.handleRecomputeClusters)

	s.mux.HandleFunc("GET /api/v1/settings", s.handleGetSettings)
	s.mux.HandleFunc("PATCH /api/v1/settings", s.handlePatchSettings)

	s.mux.HandleFunc("GET /api/v1/articles", s.handleListArticles)
	s.mux.HandleFunc("GET /api/v1/articles/{id}/reader", s.handleArticleReader)
	s.mux.HandleFunc("POST /api/v1/articles/{id}/state", s.handleArticleState)

	s.mux.HandleFunc("GET /api/v1/archives", s.handleListArchives)
	s.mux.HandleFunc("POST /api/v1/archives", s.handleCreateArchive)
	s.mux.HandleFunc("GET /api/v1/archives/{id}", s.handleGetArchive)
	s.mux.HandleFunc("GET /api/v1/archives/{id}/download/{format}", s.handleDownloadArchive)
	s.mux.HandleFunc("DELETE /api/v1/archives/{id}", s.handleDeleteArchive)

	s.mux.HandleFunc("GET /api/v1/alerts/channels", s.handleListAlertChannels)
	s.mux.HandleFunc("POST /api/v1/alerts/channels", s.handleCreateAlertChannel)
	s.mux.HandleFunc("PATCH /api/v1/alerts/channels/{id}", s.handleUpdateAlertChannel)
	s.mux.HandleFunc("DELETE /api/v1/alerts/channels/{id}", s.handleDeleteAlertChannel)
	s.mux.HandleFunc("POST /api/v1/alerts/channels/{id}/test", s.handleTestAlertChannel)

	s.mux.HandleFunc("GET /api/v1/alerts/rules", s.handleListAlertRules)
	s.mux.HandleFunc("POST /api/v1/alerts/rules", s.handleCreateAlertRule)
	s.mux.HandleFunc("PATCH /api/v1/alerts/rules/{id}", s.handleUpdateAlertRule)
	s.mux.HandleFunc("DELETE /api/v1/alerts/rules/{id}", s.handleDeleteAlertRule)

	s.mux.HandleFunc("GET /api/v1/alerts/deliveries", s.handleListAlertDeliveries)
	s.mux.HandleFunc("POST /api/v1/alerts/digest/send", s.handleSendAlertDigest)

	s.mux.HandleFunc("GET /feeds/{file}", s.handleOutboundRSSFeed)

	s.mux.HandleFunc("POST /api/v1/retention/run", s.handleRunRetention)
	s.mux.Handle("GET /api/v1/events", s.broker)

	s.mux.HandleFunc("/", s.handleSPA)
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if s.spaFS == nil {
		writeJSON(w, http.StatusOK, map[string]string{"service": "newspaparr", "status": "ok"})
		return
	}

	reqPath := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if reqPath == "" {
		reqPath = "index.html"
	}
	if info, err := fs.Stat(s.spaFS, reqPath); err == nil && !info.IsDir() {
		http.FileServer(http.FS(s.spaFS)).ServeHTTP(w, r)
		return
	}

	indexBytes, err := fs.ReadFile(s.spaFS, "index.html")
	if err != nil {
		writeError(w, http.StatusNotFound, "frontend assets not available")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(indexBytes)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
