package api

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/newspaparr/newspaparr/internal/adapter"
	"github.com/newspaparr/newspaparr/internal/db"
	"github.com/newspaparr/newspaparr/internal/notify"
)

type spectrumPct struct {
	Left   int `json:"left"`
	Center int `json:"center"`
	Right  int `json:"right"`
}

type clusterSummaryResponse struct {
	ID                 string      `json:"id"`
	Headline           string      `json:"headline"`
	HeadlineOrigin     string      `json:"headline_origin"`
	HeadlineArticleID  *string     `json:"headline_article_id"`
	PrimaryCategory    string      `json:"primary_category"`
	Entities           []string    `json:"entities"`
	Keywords           []string    `json:"keywords"`
	ArticleCount       int         `json:"article_count"`
	CountedSourceCount int         `json:"counted_source_count"`
	WireReprintCount   int         `json:"wire_reprint_count"`
	LeftCount          int         `json:"left_count"`
	LeanLeftCount      int         `json:"lean_left_count"`
	CenterCount        int         `json:"center_count"`
	LeanRightCount     int         `json:"lean_right_count"`
	RightCount         int         `json:"right_count"`
	UnknownCount       int         `json:"unknown_count"`
	SpectrumPct        spectrumPct `json:"spectrum_pct"`
	AvgFactuality      *float64    `json:"avg_factuality"`
	BlindspotSide      *string     `json:"blindspot_side"`
	VelocityScore      float64     `json:"velocity_score"`
	TrendingScore      float64     `json:"trending_score"`
	FirstPublishedAt   int64       `json:"first_published_at"`
	LastPublishedAt    int64       `json:"last_published_at"`
	TopSources         []string    `json:"top_sources"`
}

type enrichedArticleResponse struct {
	ID                  string   `json:"id"`
	SourceID            string   `json:"source_id"`
	SourceName          string   `json:"source_name"`
	SourceDomain        string   `json:"source_domain"`
	Headline            string   `json:"headline"`
	LeadText            string   `json:"lead_text"`
	CanonicalURL        string   `json:"canonical_url"`
	Byline              *string  `json:"byline,omitempty"`
	ImageURL            *string  `json:"image_url,omitempty"`
	PublishedAt         int64    `json:"published_at"`
	IsWireReprint       bool     `json:"is_wire_reprint"`
	WireParentArticleID *string  `json:"wire_parent_article_id,omitempty"`
	PaywallHint         bool     `json:"paywall_hint"`
	Lean                string   `json:"lean"`
	Factuality          *float64 `json:"factuality,omitempty"`
	Ownership           *string  `json:"ownership,omitempty"`
	FundingType         *string  `json:"funding_type,omitempty"`
	IsWireService       bool     `json:"is_wire_service"`
	IsRead              bool     `json:"is_read"`
	IsStarred           bool     `json:"is_starred"`
}

type clusterBucketsResponse struct {
	Left      []enrichedArticleResponse `json:"left"`
	LeanLeft  []enrichedArticleResponse `json:"lean_left"`
	Center    []enrichedArticleResponse `json:"center"`
	LeanRight []enrichedArticleResponse `json:"lean_right"`
	Right     []enrichedArticleResponse `json:"right"`
	Unknown   []enrichedArticleResponse `json:"unknown"`
}

type clusterDetailResponse struct {
	Cluster      clusterSummaryResponse    `json:"cluster"`
	Articles     []enrichedArticleResponse `json:"articles"`
	Buckets      clusterBucketsResponse    `json:"buckets"`
	WireReprints []enrichedArticleResponse `json:"wire_reprints"`
}

type settingsResponse struct {
	BlindspotMinSources int                    `json:"blindspot_min_sources"`
	BlindspotLowPct     float64                `json:"blindspot_low_pct"`
	BlindspotHighPct    float64                `json:"blindspot_high_pct"`
	MinFactuality       float64                `json:"min_factuality"`
	MLHeadlinesEnabled  bool                   `json:"ml_headlines_enabled"`
	RetentionDays       int                    `json:"retention_days"`
	QuietHours          *notify.QuietHours     `json:"quiet_hours"`
	DigestSchedule      *notify.DigestSchedule `json:"digest_schedule"`
}

func toClusterSummary(c db.Cluster, topSources []string) clusterSummaryResponse {
	entities := parseJSONStringArray(c.EntitiesJSON)
	keywords := parseJSONStringArray(c.KeywordsJSON)
	if topSources == nil {
		topSources = []string{}
	}
	return clusterSummaryResponse{
		ID:                 c.ID,
		Headline:           c.Headline,
		HeadlineOrigin:     c.HeadlineOrigin,
		HeadlineArticleID:  c.HeadlineArticleID,
		PrimaryCategory:    c.PrimaryCategory,
		Entities:           entities,
		Keywords:           keywords,
		ArticleCount:       c.ArticleCount,
		CountedSourceCount: c.CountedSourceCount,
		WireReprintCount:   c.WireReprintCount,
		LeftCount:          c.LeftCount,
		LeanLeftCount:      c.LeanLeftCount,
		CenterCount:        c.CenterCount,
		LeanRightCount:     c.LeanRightCount,
		RightCount:         c.RightCount,
		UnknownCount:       c.UnknownCount,
		SpectrumPct:        computeSpectrumPct(c.LeftCount+c.LeanLeftCount, c.CenterCount, c.RightCount+c.LeanRightCount),
		AvgFactuality:      c.AvgFactuality,
		BlindspotSide:      c.BlindspotSide,
		VelocityScore:      c.VelocityScore,
		TrendingScore:      c.TrendingScore,
		FirstPublishedAt:   c.FirstPublishedAt,
		LastPublishedAt:    c.LastPublishedAt,
		TopSources:         topSources,
	}
}

func computeSpectrumPct(left, center, right int) spectrumPct {
	total := left + center + right
	if total <= 0 {
		return spectrumPct{}
	}
	l := int(math.Round(float64(left) * 100 / float64(total)))
	c := int(math.Round(float64(center) * 100 / float64(total)))
	r := 100 - l - c
	if r < 0 {
		r = 0
		if l >= c {
			l = 100 - c
		} else {
			c = 100 - l
		}
	}
	return spectrumPct{Left: l, Center: c, Right: r}
}

func parseJSONStringArray(raw string) []string {
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func (s *Server) handleListClusters(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var filter db.ClusterFilter
	filter.Category = q.Get("category")
	filter.BlindspotMode = q.Get("blindspot")
	filter.LeanBucket = q.Get("lean")
	filter.SourceID = q.Get("source_id")
	filter.Query = q.Get("q")
	filter.Sort = q.Get("sort")

	if rawMin := strings.TrimSpace(q.Get("min_factuality")); rawMin != "" {
		if val, err := strconv.ParseFloat(rawMin, 64); err == nil && val >= 0 && val <= 1 {
			filter.MinFactuality = &val
		}
	}
	if win := strings.ToLower(strings.TrimSpace(q.Get("window"))); win != "" && win != "all" {
		now := time.Now().UTC().Unix()
		switch win {
		case "1h":
			filter.SinceEpoch = now - 3600
		case "24h", "today":
			filter.SinceEpoch = now - 86400
		case "7d":
			filter.SinceEpoch = now - 7*86400
		case "30d":
			filter.SinceEpoch = now - 30*86400
		}
	}
	if rawLimit := q.Get("limit"); rawLimit != "" {
		if n, err := strconv.Atoi(rawLimit); err == nil {
			filter.Limit = n
		}
	}
	if rawOffset := q.Get("offset"); rawOffset != "" {
		if n, err := strconv.Atoi(rawOffset); err == nil {
			filter.Offset = n
		}
	}

	clusters, err := s.db.ListClusters(r.Context(), filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	ids := make([]string, len(clusters))
	for i, c := range clusters {
		ids[i] = c.ID
	}
	sourceNames, err := s.db.ListClusterSourceNames(r.Context(), ids)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	out := make([]clusterSummaryResponse, 0, len(clusters))
	for _, c := range clusters {
		names := sourceNames[c.ID]
		if len(names) > 5 {
			names = names[:5]
		}
		out = append(out, toClusterSummary(c, names))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetCluster(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("id")
	c, err := s.db.GetCluster(ctx, id)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "cluster not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	arts, err := s.db.ListClusterArticles(ctx, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	ratings, err := s.resolveRatingsMap(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	artIDs := make([]string, len(arts))
	for i, a := range arts {
		artIDs[i] = a.ID
	}
	states, _ := s.db.ListArticleStates(ctx, s.currentUserID(r), artIDs)

	enriched := make([]enrichedArticleResponse, 0, len(arts))
	buckets := clusterBucketsResponse{
		Left:      []enrichedArticleResponse{},
		LeanLeft:  []enrichedArticleResponse{},
		Center:    []enrichedArticleResponse{},
		LeanRight: []enrichedArticleResponse{},
		Right:     []enrichedArticleResponse{},
		Unknown:   []enrichedArticleResponse{},
	}
	wireReprints := []enrichedArticleResponse{}
	topSeen := make(map[string]struct{})
	topSources := []string{}

	for _, a := range arts {
		rating, ok := ratings[a.SourceID]
		if !ok {
			rating = adapter.ResolvedRating{
				SourceID:    a.SourceID,
				DisplayName: a.SourceName,
				Domain:      a.SourceDomain,
				Lean:        "unknown",
			}
		}
		item := enrichedArticleResponse{
			ID:                  a.ID,
			SourceID:            a.SourceID,
			SourceName:          a.SourceName,
			SourceDomain:        a.SourceDomain,
			Headline:            a.Headline,
			LeadText:            a.LeadText,
			CanonicalURL:        a.CanonicalURL,
			Byline:              a.Byline,
			ImageURL:            a.ImageURL,
			PublishedAt:         a.PublishedAt,
			IsWireReprint:       a.IsWireReprint,
			WireParentArticleID: a.WireParentArticleID,
			PaywallHint:         a.PaywallHint,
			Lean:                rating.Lean,
			Factuality:          rating.Factuality,
			Ownership:           rating.Ownership,
			FundingType:         rating.FundingType,
			IsWireService:       rating.IsWireService,
			IsRead:              states[a.ID].IsRead,
			IsStarred:           states[a.ID].IsStarred,
		}
		enriched = append(enriched, item)

		if _, seen := topSeen[a.SourceName]; !seen && len(topSources) < 5 && a.SourceName != "" {
			topSeen[a.SourceName] = struct{}{}
			topSources = append(topSources, a.SourceName)
		}

		if a.IsWireReprint {
			wireReprints = append(wireReprints, item)
			continue
		}

		switch rating.Lean {
		case "left":
			buckets.Left = append(buckets.Left, item)
		case "lean_left":
			buckets.LeanLeft = append(buckets.LeanLeft, item)
		case "center":
			buckets.Center = append(buckets.Center, item)
		case "lean_right":
			buckets.LeanRight = append(buckets.LeanRight, item)
		case "right":
			buckets.Right = append(buckets.Right, item)
		default:
			buckets.Unknown = append(buckets.Unknown, item)
		}
	}

	writeJSON(w, http.StatusOK, clusterDetailResponse{
		Cluster:      toClusterSummary(c, topSources),
		Articles:     enriched,
		Buckets:      buckets,
		WireReprints: wireReprints,
	})
}

func (s *Server) handleMergeClusters(w http.ResponseWriter, r *http.Request) {
	if s.clusterEngine == nil {
		writeError(w, http.StatusServiceUnavailable, "cluster engine not configured")
		return
	}
	var body struct {
		TargetClusterID  string   `json:"target_cluster_id"`
		SourceClusterIDs []string `json:"source_cluster_ids"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.TargetClusterID == "" || len(body.SourceClusterIDs) == 0 {
		writeError(w, http.StatusBadRequest, "target_cluster_id and source_cluster_ids are required")
		return
	}

	merged, err := s.clusterEngine.MergeClusters(r.Context(), body.TargetClusterID, body.SourceClusterIDs)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	names, _ := s.db.ListClusterSourceNames(r.Context(), []string{merged.ID})
	writeJSON(w, http.StatusOK, toClusterSummary(merged, names[merged.ID]))
}

func (s *Server) handleSplitCluster(w http.ResponseWriter, r *http.Request) {
	if s.clusterEngine == nil {
		writeError(w, http.StatusServiceUnavailable, "cluster engine not configured")
		return
	}
	clusterID := r.PathValue("id")
	var body struct {
		ArticleIDs []string `json:"article_ids"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(body.ArticleIDs) == 0 {
		writeError(w, http.StatusBadRequest, "article_ids is required")
		return
	}

	orig, created, err := s.clusterEngine.SplitCluster(r.Context(), clusterID, body.ArticleIDs)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	names, _ := s.db.ListClusterSourceNames(r.Context(), []string{orig.ID, created.ID})
	writeJSON(w, http.StatusOK, map[string]clusterSummaryResponse{
		"original": toClusterSummary(orig, names[orig.ID]),
		"created":  toClusterSummary(created, names[created.ID]),
	})
}

func (s *Server) handleRecomputeClusters(w http.ResponseWriter, r *http.Request) {
	if s.clusterEngine == nil {
		writeError(w, http.StatusServiceUnavailable, "cluster engine not configured")
		return
	}
	clustered, err := s.clusterEngine.ClusterUnclustered(r.Context(), 500)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	recomputed, err := s.clusterEngine.RecomputeAllClusters(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{
		"clustered":  clustered,
		"recomputed": recomputed,
	})
}

func (s *Server) buildSettingsResponse(p db.UserPreferences) settingsResponse {
	resp := settingsResponse{
		BlindspotMinSources: p.BlindspotMinSources,
		BlindspotLowPct:     p.BlindspotLowPct,
		BlindspotHighPct:    p.BlindspotHighPct,
		MinFactuality:       p.MinFactuality,
		MLHeadlinesEnabled:  p.MLHeadlinesEnabled,
		RetentionDays:       int(s.retentionDays.Load()),
	}
	if p.QuietHoursJSON != nil && strings.TrimSpace(*p.QuietHoursJSON) != "" {
		var qh notify.QuietHours
		if json.Unmarshal([]byte(*p.QuietHoursJSON), &qh) == nil {
			resp.QuietHours = &qh
		}
	}
	if p.DigestScheduleJSON != nil && strings.TrimSpace(*p.DigestScheduleJSON) != "" {
		var ds notify.DigestSchedule
		if json.Unmarshal([]byte(*p.DigestScheduleJSON), &ds) == nil {
			resp.DigestSchedule = &ds
		}
	}
	return resp
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	prefs, err := s.db.GetUserPreferences(r.Context(), s.currentUserID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.buildSettingsResponse(prefs))
}

func (s *Server) handlePatchSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	prefs, err := s.db.GetUserPreferences(ctx, s.currentUserID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var body struct {
		BlindspotMinSources *int            `json:"blindspot_min_sources"`
		BlindspotLowPct     *float64        `json:"blindspot_low_pct"`
		BlindspotHighPct    *float64        `json:"blindspot_high_pct"`
		MinFactuality       *float64        `json:"min_factuality"`
		MLHeadlinesEnabled  *bool           `json:"ml_headlines_enabled"`
		RetentionDays       *int            `json:"retention_days"`
		QuietHours          json.RawMessage `json:"quiet_hours"`
		DigestSchedule      json.RawMessage `json:"digest_schedule"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.BlindspotMinSources != nil {
		if *body.BlindspotMinSources < 2 {
			writeError(w, http.StatusBadRequest, "blindspot_min_sources must be >= 2")
			return
		}
		prefs.BlindspotMinSources = *body.BlindspotMinSources
	}
	if body.BlindspotLowPct != nil {
		if *body.BlindspotLowPct < 0 || *body.BlindspotLowPct > 0.5 {
			writeError(w, http.StatusBadRequest, "blindspot_low_pct must be between 0.0 and 0.5")
			return
		}
		prefs.BlindspotLowPct = *body.BlindspotLowPct
	}
	if body.BlindspotHighPct != nil {
		if *body.BlindspotHighPct < 0.1 || *body.BlindspotHighPct > 1.0 {
			writeError(w, http.StatusBadRequest, "blindspot_high_pct must be between 0.1 and 1.0")
			return
		}
		prefs.BlindspotHighPct = *body.BlindspotHighPct
	}
	if prefs.BlindspotLowPct >= prefs.BlindspotHighPct {
		writeError(w, http.StatusBadRequest, "blindspot_low_pct must be less than blindspot_high_pct")
		return
	}
	if body.MinFactuality != nil {
		if *body.MinFactuality < 0 || *body.MinFactuality > 1.0 {
			writeError(w, http.StatusBadRequest, "min_factuality must be between 0.0 and 1.0")
			return
		}
		prefs.MinFactuality = *body.MinFactuality
	}
	if body.MLHeadlinesEnabled != nil {
		prefs.MLHeadlinesEnabled = *body.MLHeadlinesEnabled
	}
	if body.RetentionDays != nil {
		if *body.RetentionDays < 1 {
			writeError(w, http.StatusBadRequest, "retention_days must be >= 1")
			return
		}
		s.retentionDays.Store(int64(*body.RetentionDays))
	}
	if len(body.QuietHours) > 0 {
		trimmed := strings.TrimSpace(string(body.QuietHours))
		if trimmed == "null" {
			prefs.QuietHoursJSON = nil
		} else {
			var qh notify.QuietHours
			if err := json.Unmarshal(body.QuietHours, &qh); err != nil {
				writeError(w, http.StatusBadRequest, "invalid quiet_hours object")
				return
			}
			b, _ := json.Marshal(qh)
			sVal := string(b)
			prefs.QuietHoursJSON = &sVal
		}
	}
	if len(body.DigestSchedule) > 0 {
		trimmed := strings.TrimSpace(string(body.DigestSchedule))
		if trimmed == "null" {
			prefs.DigestScheduleJSON = nil
		} else {
			var ds notify.DigestSchedule
			if err := json.Unmarshal(body.DigestSchedule, &ds); err != nil {
				writeError(w, http.StatusBadRequest, "invalid digest_schedule object")
				return
			}
			b, _ := json.Marshal(ds)
			sVal := string(b)
			prefs.DigestScheduleJSON = &sVal
		}
	}

	updated, err := s.db.UpdateUserPreferences(ctx, prefs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.clusterEngine != nil {
		_, _ = s.clusterEngine.RecomputeAllClusters(ctx)
	}
	writeJSON(w, http.StatusOK, s.buildSettingsResponse(updated))
}

func (s *Server) resolveRatingsMap(ctx context.Context) (map[string]adapter.ResolvedRating, error) {
	if s.clusterEngine != nil {
		return s.clusterEngine.ResolveRatingsMap(ctx)
	}
	sources, err := s.db.ListSources(ctx)
	if err != nil {
		return nil, err
	}
	packs, err := s.loadPackManifests(ctx)
	if err != nil {
		return nil, err
	}
	overrides, err := s.db.ListRatingOverrides(ctx, s.adminUserID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]adapter.ResolvedRating, len(sources))
	for _, src := range sources {
		var ov *db.RatingOverride
		if o, ok := overrides[src.ID]; ok {
			cp := o
			ov = &cp
		}
		out[src.ID] = adapter.ResolveRating(src, packs, ov)
	}
	return out, nil
}
