package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/newspaparr/newspaparr/adapters"
	"github.com/newspaparr/newspaparr/internal/adapter"
	"github.com/newspaparr/newspaparr/internal/api"
	"github.com/newspaparr/newspaparr/internal/archive"
	"github.com/newspaparr/newspaparr/internal/auth"
	"github.com/newspaparr/newspaparr/internal/cluster"
	"github.com/newspaparr/newspaparr/internal/config"
	"github.com/newspaparr/newspaparr/internal/db"
	"github.com/newspaparr/newspaparr/internal/ingest"
	"github.com/newspaparr/newspaparr/internal/vault"
	"github.com/newspaparr/newspaparr/ratingpacks"
	"github.com/newspaparr/newspaparr/web"
)

const version = "0.1.0-dev"

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}

	switch cmd {
	case "version":
		fmt.Println("newspaparr", version)
		return
	case "migrate":
		if err := runMigrate(); err != nil {
			fmt.Fprintf(os.Stderr, "migrate failed: %v\n", err)
			os.Exit(1)
		}
		return
	case "serve":
		if err := runServe(); err != nil {
			fmt.Fprintf(os.Stderr, "server failed: %v\n", err)
			os.Exit(1)
		}
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q (expected: serve, migrate, version)\n", cmd)
		os.Exit(2)
	}
}

func runMigrate() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	database, err := db.Open(context.Background(), cfg.DBPath)
	if err != nil {
		return err
	}
	defer database.Close()

	st, err := database.Stats(context.Background())
	if err != nil {
		return err
	}
	fmt.Printf("migrated %s to schema %s\n", database.Path(), st.SchemaVersion)
	return nil
}

func runServe() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: parseLogLevel(cfg.LogLevel)}))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	database, err := db.Open(ctx, cfg.DBPath)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer database.Close()

	var passwordHash *string
	if cfg.AdminPassword != "" {
		h, err := auth.HashPassword(cfg.AdminPassword)
		if err != nil {
			return fmt.Errorf("hash admin password: %w", err)
		}
		passwordHash = &h
	}
	adminID, err := database.EnsureDefaultAdmin(ctx, cfg.AdminUsername, passwordHash)
	if err != nil {
		return fmt.Errorf("ensure default admin: %w", err)
	}

	masterKey, err := vault.LoadOrCreateMasterKey(cfg.MasterKey, cfg.MasterKeyFile)
	if err != nil {
		return fmt.Errorf("initialize master key: %w", err)
	}
	vlt, err := vault.New(masterKey)
	if err != nil {
		return fmt.Errorf("initialize vault: %w", err)
	}

	reg, err := adapter.LoadRegistry(adapters.FS, cfg.AdaptersDir)
	if err != nil {
		return fmt.Errorf("load adapters: %w", err)
	}

	if err := seedRatingPacks(ctx, database, cfg.RatingPacksDir); err != nil {
		return fmt.Errorf("seed rating packs: %w", err)
	}

	httpClient := ingest.NewSafeHTTPClient(20*time.Second, cfg.AllowPrivateEgress)
	limiter := ingest.NewDomainLimiter()
	for _, m := range reg.All() {
		if m.RateLimit.RequestsPerMinute > 0 {
			burst := m.RateLimit.Burst
			if burst <= 0 {
				burst = 2
			}
			for _, domain := range m.Domains {
				limiter.SetDomainLimit(domain, float64(m.RateLimit.RequestsPerMinute), burst)
			}
		}
	}
	fetcher := ingest.NewFetcher(database, httpClient, limiter, "Newspaparr/0.1 (+self-hosted)")
	broker := api.NewBroker()

	clusterEngine := cluster.NewEngine(database, adminID, cluster.DefaultOptions(), func(eventType string, payload any) {
		broker.Publish(eventType, payload)
	})
	fetcher.SetOnArticleInserted(func(ctx context.Context, a db.Article) {
		if _, err := clusterEngine.ClusterArticle(ctx, a); err != nil {
			logger.Warn("cluster article failed", "article_id", a.ID, "error", err)
		}
	})

	archiver := archive.NewArchiver(database, vlt, reg, httpClient, cfg.ArchiveDir, "typst", func(eventType string, payload any) {
		broker.Publish(eventType, payload)
	})

	spaFS, err := web.DistFS()
	if err != nil {
		logger.Warn("embedded SPA assets unavailable", "error", err)
	}

	srv := api.NewServer(api.Config{
		DB:                    database,
		AdminUserID:           adminID,
		BuiltinAdaptersFS:     adapters.FS,
		CustomAdaptersDir:     cfg.AdaptersDir,
		Registry:              reg,
		Fetcher:               fetcher,
		ClusterEngine:         clusterEngine,
		Vault:                 vlt,
		Archiver:              archiver,
		AuthTrustProxyHeaders: cfg.AuthTrustProxyHeaders,
		TrustedProxies:        cfg.TrustedProxies,
		RetentionDays:         cfg.RetentionDays,
		Broker:                broker,
		SPAFS:                 spaFS,
	})
	if err := srv.SyncAdapterSources(ctx); err != nil {
		return fmt.Errorf("sync adapter sources: %w", err)
	}
	if n, err := clusterEngine.ClusterUnclustered(ctx, 500); err != nil {
		logger.Warn("startup clustering catch-up failed", "error", err)
	} else if n > 0 {
		logger.Info("startup clustering catch-up complete", "clustered", n)
	}

	go runRetentionLoop(ctx, database, cfg.RetentionDays, logger)

	if cfg.PollEnabled {
		scheduler := ingest.NewScheduler(database, fetcher, 30*time.Second, 4, func(eventType string, payload any) {
			broker.Publish(eventType, payload)
		})
		go scheduler.Run(ctx)
		logger.Info("ingestion scheduler started")
	} else {
		logger.Info("ingestion scheduler disabled")
	}

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("server listening", "addr", cfg.ListenAddr, "db", database.Path())
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutting down gracefully")
	case err := <-errCh:
		return err
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return httpServer.Shutdown(shutdownCtx)
}

func seedRatingPacks(ctx context.Context, database *db.DB, customDir string) error {
	packs, err := adapter.LoadRatingPacks(ratingpacks.FS, customDir)
	if err != nil {
		return err
	}
	existing, err := database.ListRatingPacks(ctx)
	if err != nil {
		return err
	}
	seen := make(map[string]struct{}, len(existing))
	for _, p := range existing {
		seen[p.ID] = struct{}{}
	}
	for _, p := range packs {
		if _, ok := seen[p.PackID]; ok {
			continue
		}
		entriesJSON, err := json.Marshal(p.Sources)
		if err != nil {
			return err
		}
		var lic, maint *string
		if p.License != "" {
			v := p.License
			lic = &v
		}
		if p.Maintainer != "" {
			v := p.Maintainer
			maint = &v
		}
		sf := "builtin"
		if err := database.UpsertRatingPack(ctx, db.RatingPack{
			ID:          p.PackID,
			Name:        p.Name,
			Version:     p.Version,
			License:     lic,
			Maintainer:  maint,
			Priority:    p.Priority,
			Enabled:     p.IsEnabled(),
			EntriesJSON: string(entriesJSON),
			SourceFile:  &sf,
		}); err != nil {
			return err
		}
	}
	return nil
}

func runRetentionLoop(ctx context.Context, database *db.DB, retentionDays int, logger *slog.Logger) {
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now().UTC().Unix()
			cutoff := now - int64(retentionDays)*86400
			report, err := database.RunRetentionPrune(ctx, cutoff, now)
			if err != nil {
				logger.Warn("retention prune failed", "error", err)
				continue
			}
			logger.Info("retention prune completed",
				"articles_deleted", report.ArticlesDeleted,
				"clusters_deleted", report.ClustersDeleted,
				"sessions_deleted", report.SessionsDeleted,
				"jobs_deleted", report.JobsDeleted,
			)
		}
	}
}

func parseLogLevel(lvl string) slog.Level {
	switch lvl {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
