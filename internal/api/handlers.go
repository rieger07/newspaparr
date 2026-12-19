package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/newspaparr/newspaparr/internal/adapter"
	"github.com/newspaparr/newspaparr/internal/db"
	"github.com/newspaparr/newspaparr/internal/ingest"
)

const (
	maxJSONBodyBytes = 2 << 20  // 2 MiB
	maxPackBodyBytes = 10 << 20 // 10 MiB
)

type sourceResponse struct {
	ID            string            `json:"id"`
	DisplayName   string            `json:"display_name"`
	Domain        string            `json:"domain"`
	HomepageURL   *string           `json:"homepage_url,omitempty"`
	IsWireService bool              `json:"is_wire_service"`
	Lean          string            `json:"lean"`
	Factuality    *float64          `json:"factuality,omitempty"`
	Ownership     *string           `json:"ownership,omitempty"`
	FundingType   *string           `json:"funding_type,omitempty"`
	FieldSources  map[string]string `json:"field_sources"`
}

type ratingPackResponse struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Version    string  `json:"version"`
	License    *string `json:"license,omitempty"`
	Maintainer *string `json:"maintainer,omitempty"`
	Priority   int     `json:"priority"`
	Enabled    bool    `json:"enabled"`
	SourceFile *string `json:"source_file,omitempty"`
	EntryCount int     `json:"entry_count"`
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	st, err := s.db.Stats(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":                  "ok",
		"schema_version":          st.SchemaVersion,
		"ml_enabled":              s.mlEnabled,
		"ml_embed_model":          s.mlEmbedModel,
		"ml_chat_model":           s.mlChatModel,
		"proxy_count":             s.proxyCount,
		"browser_sidecar_enabled": s.browserSidecarEnabled,
		"counts": map[string]int{
			"sources":      st.Sources,
			"feeds":        st.Feeds,
			"articles":     st.Articles,
			"clusters":     st.Clusters,
			"rating_packs": st.RatingPacks,
		},
	})
}

func (s *Server) loadPackManifests(ctx context.Context) ([]adapter.RatingPackManifest, error) {
	rows, err := s.db.ListRatingPacks(ctx)
	if err != nil {
		return nil, err
	}
	manifests := make([]adapter.RatingPackManifest, 0, len(rows))
	for _, row := range rows {
		var entries []adapter.RatingPackEntry
		if err := json.Unmarshal([]byte(row.EntriesJSON), &entries); err != nil {
			continue
		}
		enabled := row.Enabled
		manifests = append(manifests, adapter.RatingPackManifest{
			SchemaVersion: 1,
			PackID:        row.ID,
			Name:          row.Name,
			Version:       row.Version,
			Priority:      row.Priority,
			Enabled:       &enabled,
			Sources:       entries,
		})
	}
	return manifests, nil
}

func (s *Server) buildSourceResponse(ctx context.Context, src db.Source, packs []adapter.RatingPackManifest, overrides map[string]db.RatingOverride) sourceResponse {
	var ovPtr *db.RatingOverride
	if ov, ok := overrides[src.ID]; ok {
		ovCopy := ov
		ovPtr = &ovCopy
	}
	res := adapter.ResolveRating(src, packs, ovPtr)
	return sourceResponse{
		ID:            res.SourceID,
		DisplayName:   res.DisplayName,
		Domain:        res.Domain,
		HomepageURL:   src.HomepageURL,
		IsWireService: res.IsWireService,
		Lean:          res.Lean,
		Factuality:    res.Factuality,
		Ownership:     res.Ownership,
		FundingType:   res.FundingType,
		FieldSources:  res.FieldSources,
	}
}

func (s *Server) handleListSources(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sources, err := s.db.ListSources(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	packs, err := s.loadPackManifests(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	overrides, err := s.db.ListRatingOverrides(ctx, s.adminUserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	out := make([]sourceResponse, 0, len(sources))
	for _, src := range sources {
		out = append(out, s.buildSourceResponse(ctx, src, packs, overrides))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePutSourceOverride(w http.ResponseWriter, r *http.Request) {
	sourceID := r.PathValue("id")
	src, err := s.db.GetSource(r.Context(), sourceID)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "source not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var body struct {
		Lean          *string  `json:"lean"`
		Factuality    *float64 `json:"factuality"`
		Ownership     *string  `json:"ownership"`
		FundingType   *string  `json:"funding_type"`
		IsWireService *bool    `json:"is_wire_service"`
		Notes         *string  `json:"notes"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Lean != nil {
		switch *body.Lean {
		case "left", "lean_left", "center", "lean_right", "right", "unknown":
		default:
			writeError(w, http.StatusBadRequest, "invalid lean bucket")
			return
		}
	}
	if body.Factuality != nil && (*body.Factuality < 0 || *body.Factuality > 1) {
		writeError(w, http.StatusBadRequest, "factuality must be between 0.0 and 1.0")
		return
	}

	ov := db.RatingOverride{
		UserID:        s.adminUserID,
		SourceID:      src.ID,
		Lean:          body.Lean,
		Factuality:    body.Factuality,
		Ownership:     body.Ownership,
		FundingType:   body.FundingType,
		IsWireService: body.IsWireService,
		Notes:         body.Notes,
	}
	if err := s.db.UpsertRatingOverride(r.Context(), ov); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	packs, _ := s.loadPackManifests(r.Context())
	overrides, _ := s.db.ListRatingOverrides(r.Context(), s.adminUserID)
	resp := s.buildSourceResponse(r.Context(), src, packs, overrides)
	if s.clusterEngine != nil {
		_, _ = s.clusterEngine.RecomputeAllClusters(r.Context())
	}
	s.broker.Publish("source.updated", map[string]string{"source_id": src.ID})
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleDeleteSourceOverride(w http.ResponseWriter, r *http.Request) {
	sourceID := r.PathValue("id")
	if err := s.db.DeleteRatingOverride(r.Context(), s.adminUserID, sourceID); errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "override not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.clusterEngine != nil {
		_, _ = s.clusterEngine.RecomputeAllClusters(r.Context())
	}
	s.broker.Publish("source.updated", map[string]string{"source_id": sourceID})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListFeeds(w http.ResponseWriter, r *http.Request) {
	feeds, err := s.db.ListFeeds(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if feeds == nil {
		feeds = []db.Feed{}
	}
	writeJSON(w, http.StatusOK, feeds)
}

func (s *Server) ensureSourceForURL(ctx context.Context, feedURL, fallbackTitle, requestedSourceID string) (db.Source, error) {
	if requestedSourceID != "" {
		return s.db.GetSource(ctx, requestedSourceID)
	}
	parsed, err := url.Parse(feedURL)
	if err != nil {
		return db.Source{}, err
	}
	domain := strings.ToLower(strings.TrimPrefix(parsed.Hostname(), "www."))
	if domain == "" {
		return db.Source{}, errors.New("feed URL missing hostname")
	}

	if existing, err := s.db.GetSourceByDomain(ctx, domain); err == nil {
		return existing, nil
	}

	src := db.Source{
		ID:           domain,
		DisplayName:  fallbackTitle,
		Domain:       domain,
		HomepageURL:  ptrString(parsed.Scheme + "://" + parsed.Host),
		Language:     "en",
		DefaultLean:  "unknown",
	}
	if src.DisplayName == "" {
		src.DisplayName = domain
	}

	s.mu.RLock()
	reg := s.registry
	s.mu.RUnlock()
	if reg != nil {
		if m, ok := reg.MatchDomain(domain); ok {
			src.AdapterID = ptrString(m.ID)
			src.DisplayName = m.Name
			if m.Homepage != "" {
				src.HomepageURL = ptrString(m.Homepage)
			}
			src.IsWireService = m.IsWireService
			if m.Defaults.Lean != "" {
				src.DefaultLean = m.Defaults.Lean
			}
			src.DefaultFactuality = m.Defaults.Factuality
			src.DefaultOwnership = m.Defaults.Ownership
			src.DefaultFunding = m.Defaults.FundingType
			src.Country = m.Defaults.Country
		}
	}
	return s.db.UpsertSource(ctx, src)
}

func (s *Server) handleCreateFeed(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name                string `json:"name"`
		URL                 string `json:"url"`
		Category            string `json:"category"`
		SourceID            string `json:"source_id"`
		PollIntervalSeconds int    `json:"poll_interval_seconds"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	body.URL = strings.TrimSpace(body.URL)
	body.Name = strings.TrimSpace(body.Name)
	body.Category = strings.TrimSpace(strings.ToLower(body.Category))
	if body.URL == "" {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	if err := ingest.ValidateURLScheme(body.URL); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Name == "" {
		body.Name = body.URL
	}
	if body.Category == "" {
		body.Category = "general"
	}
	if body.PollIntervalSeconds == 0 {
		body.PollIntervalSeconds = 1800
	}

	src, err := s.ensureSourceForURL(r.Context(), body.URL, body.Name, body.SourceID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusBadRequest, "specified source_id not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	feed, err := s.db.CreateFeed(r.Context(), db.Feed{
		SourceID:            src.ID,
		Name:                body.Name,
		URL:                 body.URL,
		FeedType:            "rss",
		Category:            body.Category,
		PollIntervalSeconds: body.PollIntervalSeconds,
		Enabled:             true,
	})
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			writeError(w, http.StatusConflict, "feed URL already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, feed)
}

func (s *Server) handleUpdateFeed(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cur, err := s.db.GetFeed(r.Context(), id)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "feed not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var body struct {
		Name                *string `json:"name"`
		Category            *string `json:"category"`
		PollIntervalSeconds *int    `json:"poll_interval_seconds"`
		Enabled             *bool   `json:"enabled"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Name != nil && strings.TrimSpace(*body.Name) != "" {
		cur.Name = strings.TrimSpace(*body.Name)
	}
	if body.Category != nil && strings.TrimSpace(*body.Category) != "" {
		cur.Category = strings.TrimSpace(strings.ToLower(*body.Category))
	}
	if body.PollIntervalSeconds != nil {
		cur.PollIntervalSeconds = *body.PollIntervalSeconds
	}
	if body.Enabled != nil {
		cur.Enabled = *body.Enabled
	}

	updated, err := s.db.UpdateFeed(r.Context(), cur)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteFeed(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.db.DeleteFeed(r.Context(), id); errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "feed not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePollFeed(w http.ResponseWriter, r *http.Request) {
	if s.fetcher == nil {
		writeError(w, http.StatusServiceUnavailable, "fetcher not configured")
		return
	}
	id := r.PathValue("id")
	feed, err := s.db.GetFeed(r.Context(), id)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "feed not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	outcome, err := s.fetcher.PollFeed(r.Context(), feed)
	s.broker.Publish("feed.polled", outcome)
	if err != nil && outcome.Error == "" {
		outcome.Error = err.Error()
	}
	writeJSON(w, http.StatusOK, outcome)
}

func (s *Server) handleOPMLImport(w http.ResponseWriter, r *http.Request) {
	entries, err := ingest.ParseOPML(io.LimitReader(r.Body, maxPackBodyBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	imported := 0
	skipped := 0
	errs := make([]string, 0)

	for _, entry := range entries {
		if err := ingest.ValidateURLScheme(entry.XMLURL); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", entry.XMLURL, err))
			continue
		}
		if _, err := s.db.GetFeedByURL(r.Context(), entry.XMLURL); err == nil {
			skipped++
			continue
		}
		src, err := s.ensureSourceForURL(r.Context(), entry.XMLURL, entry.Title, "")
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", entry.XMLURL, err))
			continue
		}
		cat := strings.ToLower(strings.TrimSpace(entry.Category))
		if cat == "" {
			cat = "general"
		}
		title := entry.Title
		if title == "" {
			title = src.DisplayName
		}
		if _, err := s.db.CreateFeed(r.Context(), db.Feed{
			SourceID:            src.ID,
			Name:                title,
			URL:                 entry.XMLURL,
			FeedType:            "rss",
			Category:            cat,
			PollIntervalSeconds: 1800,
			Enabled:             true,
		}); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", entry.XMLURL, err))
			continue
		}
		imported++
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"imported": imported,
		"skipped":  skipped,
		"errors":   errs,
	})
}

func (s *Server) handleOPMLExport(w http.ResponseWriter, r *http.Request) {
	feeds, err := s.db.ListFeeds(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	items := make([]ingest.OPMLFeed, 0, len(feeds))
	for _, f := range feeds {
		items = append(items, ingest.OPMLFeed{
			Title:    f.Name,
			XMLURL:   f.URL,
			Category: f.Category,
		})
	}
	xmlBytes, err := ingest.ExportOPML("Newspaparr Feeds", items)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="newspaparr-feeds.opml"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(xmlBytes)
}

func (s *Server) handleListAdapters(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	reg := s.registry
	s.mu.RUnlock()
	if reg == nil {
		writeJSON(w, http.StatusOK, []*adapter.Manifest{})
		return
	}
	all := reg.All()
	if all == nil {
		all = []*adapter.Manifest{}
	}
	writeJSON(w, http.StatusOK, all)
}

func (s *Server) handleGetAdapter(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.RLock()
	reg := s.registry
	s.mu.RUnlock()
	if reg == nil {
		writeError(w, http.StatusNotFound, "adapter not found")
		return
	}
	m, ok := reg.Get(id)
	if !ok {
		writeError(w, http.StatusNotFound, "adapter not found")
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (s *Server) handleReloadAdapters(w http.ResponseWriter, r *http.Request) {
	reg, err := adapter.LoadRegistry(s.builtinAdapter, s.customAdapters)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.mu.Lock()
	s.registry = reg
	s.mu.Unlock()

	if err := s.SyncAdapterSources(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"reloaded": len(reg.All()),
	})
}

func (s *Server) handleListRatingPacks(w http.ResponseWriter, r *http.Request) {
	packs, err := s.db.ListRatingPacks(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]ratingPackResponse, 0, len(packs))
	for _, p := range packs {
		var entries []json.RawMessage
		_ = json.Unmarshal([]byte(p.EntriesJSON), &entries)
		out = append(out, ratingPackResponse{
			ID:         p.ID,
			Name:       p.Name,
			Version:    p.Version,
			License:    p.License,
			Maintainer: p.Maintainer,
			Priority:   p.Priority,
			Enabled:    p.Enabled,
			SourceFile: p.SourceFile,
			EntryCount: len(entries),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleImportRatingPack(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxPackBodyBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	manifest, err := adapter.ParseRatingPack(raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	entriesBytes, err := json.Marshal(manifest.Sources)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	sf := "ui-import"
	var lic, maint *string
	if manifest.License != "" {
		lic = ptrString(manifest.License)
	}
	if manifest.Maintainer != "" {
		maint = ptrString(manifest.Maintainer)
	}
	if err := s.db.UpsertRatingPack(r.Context(), db.RatingPack{
		ID:          manifest.PackID,
		Name:        manifest.Name,
		Version:     manifest.Version,
		License:     lic,
		Maintainer:  maint,
		Priority:    manifest.Priority,
		Enabled:     manifest.IsEnabled(),
		EntriesJSON: string(entriesBytes),
		SourceFile:  &sf,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.clusterEngine != nil {
		_, _ = s.clusterEngine.RecomputeAllClusters(r.Context())
	}
	s.broker.Publish("pack.updated", map[string]string{"pack_id": manifest.PackID})
	writeJSON(w, http.StatusCreated, ratingPackResponse{
		ID:         manifest.PackID,
		Name:       manifest.Name,
		Version:    manifest.Version,
		License:    lic,
		Maintainer: maint,
		Priority:   manifest.Priority,
		Enabled:    manifest.IsEnabled(),
		SourceFile: &sf,
		EntryCount: len(manifest.Sources),
	})
}

func (s *Server) handlePatchRatingPack(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Enabled  *bool `json:"enabled"`
		Priority *int  `json:"priority"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.db.SetRatingPackState(r.Context(), id, body.Enabled, body.Priority); errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "rating pack not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	packs, err := s.db.ListRatingPacks(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, p := range packs {
		if p.ID == id {
			var entries []json.RawMessage
			_ = json.Unmarshal([]byte(p.EntriesJSON), &entries)
			if s.clusterEngine != nil {
				_, _ = s.clusterEngine.RecomputeAllClusters(r.Context())
			}
			s.broker.Publish("pack.updated", map[string]string{"pack_id": id})
			writeJSON(w, http.StatusOK, ratingPackResponse{
				ID:         p.ID,
				Name:       p.Name,
				Version:    p.Version,
				License:    p.License,
				Maintainer: p.Maintainer,
				Priority:   p.Priority,
				Enabled:    p.Enabled,
				SourceFile: p.SourceFile,
				EntryCount: len(entries),
			})
			return
		}
	}
	writeError(w, http.StatusNotFound, "rating pack not found")
}

func (s *Server) handleDeleteRatingPack(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.db.DeleteRatingPack(r.Context(), id); errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "rating pack not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.clusterEngine != nil {
		_, _ = s.clusterEngine.RecomputeAllClusters(r.Context())
	}
	s.broker.Publish("pack.updated", map[string]string{"pack_id": id})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListArticles(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}

	var (
		articles []db.Article
		err      error
	)
	if q != "" {
		articles, err = s.db.SearchArticlesFTS(r.Context(), q, limit)
	} else {
		articles, err = s.db.ListRecentArticles(r.Context(), limit)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if articles == nil {
		articles = []db.Article{}
	}
	ids := make([]string, len(articles))
	for i, a := range articles {
		ids[i] = a.ID
	}
	states, _ := s.db.ListArticleStates(r.Context(), s.currentUserID(r), ids)

	type articleWithState struct {
		db.Article
		IsRead    bool `json:"is_read"`
		IsStarred bool `json:"is_starred"`
	}
	out := make([]articleWithState, 0, len(articles))
	for _, a := range articles {
		st := states[a.ID]
		out = append(out, articleWithState{
			Article:   a,
			IsRead:    st.IsRead,
			IsStarred: st.IsStarred,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func decodeJSONBody(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, maxJSONBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

func ptrString(s string) *string {
	return &s
}
