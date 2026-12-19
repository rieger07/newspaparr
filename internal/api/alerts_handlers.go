package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/newspaparr/newspaparr/internal/db"
	"github.com/newspaparr/newspaparr/internal/notify"
)

type alertChannelResponse struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	ChannelType string         `json:"channel_type"`
	Config      map[string]any `json:"config"`
	SecretRef   *string        `json:"secret_ref,omitempty"`
	Enabled     bool           `json:"enabled"`
	HasRSSToken bool           `json:"has_rss_token"`
	RSSToken    string         `json:"rss_token,omitempty"`
	FeedURL     string         `json:"feed_url,omitempty"`
	CreatedAt   int64          `json:"created_at"`
	UpdatedAt   int64          `json:"updated_at"`
}

type alertRuleResponse struct {
	ID                string              `json:"id"`
	Name              string              `json:"name"`
	Enabled           bool                `json:"enabled"`
	Criteria          notify.RuleCriteria `json:"criteria"`
	ChannelIDs        []string            `json:"channel_ids"`
	AutoArchive       bool                `json:"auto_archive"`
	AutoArchiveFormat string              `json:"auto_archive_format"`
	CooldownSeconds   int                 `json:"cooldown_seconds"`
	LastTriggeredAt   *int64              `json:"last_triggered_at,omitempty"`
	CreatedAt         int64               `json:"created_at"`
	UpdatedAt         int64               `json:"updated_at"`
}

func toAlertChannelResponse(ch db.NotificationChannel) alertChannelResponse {
	cfg := make(map[string]any)
	_ = json.Unmarshal([]byte(ch.ConfigJSON), &cfg)
	return alertChannelResponse{
		ID:          ch.ID,
		Name:        ch.Name,
		ChannelType: ch.ChannelType,
		Config:      cfg,
		SecretRef:   ch.SecretRef,
		Enabled:     ch.Enabled,
		HasRSSToken: ch.RSSTokenHash != nil && *ch.RSSTokenHash != "",
		CreatedAt:   ch.CreatedAt,
		UpdatedAt:   ch.UpdatedAt,
	}
}

func toAlertRuleResponse(r db.AlertRule) alertRuleResponse {
	crit, _ := notify.ParseCriteria(r.CriteriaJSON)
	if crit.Keywords == nil {
		crit.Keywords = []string{}
	}
	if crit.ExcludeKeywords == nil {
		crit.ExcludeKeywords = []string{}
	}
	if crit.Entities == nil {
		crit.Entities = []string{}
	}
	if crit.Categories == nil {
		crit.Categories = []string{}
	}
	if crit.SourceIDs == nil {
		crit.SourceIDs = []string{}
	}
	chIDs := parseJSONStringArray(r.ChannelIDsJSON)
	return alertRuleResponse{
		ID:                r.ID,
		Name:              r.Name,
		Enabled:           r.Enabled,
		Criteria:          crit,
		ChannelIDs:        chIDs,
		AutoArchive:       r.AutoArchive,
		AutoArchiveFormat: r.AutoArchiveFormat,
		CooldownSeconds:   r.CooldownSeconds,
		LastTriggeredAt:   r.LastTriggeredAt,
		CreatedAt:         r.CreatedAt,
		UpdatedAt:         r.UpdatedAt,
	}
}

func isValidChannelType(t string) bool {
	switch t {
	case "rss", "ntfy", "webhook", "smtp", "shoutrrr", "apprise":
		return true
	default:
		return false
	}
}

func (s *Server) handleListAlertChannels(w http.ResponseWriter, r *http.Request) {
	channels, err := s.db.ListNotificationChannels(r.Context(), s.currentUserID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]alertChannelResponse, 0, len(channels))
	for _, ch := range channels {
		out = append(out, toAlertChannelResponse(ch))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateAlertChannel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name        string         `json:"name"`
		ChannelType string         `json:"channel_type"`
		Config      map[string]any `json:"config"`
		SecretRef   *string        `json:"secret_ref"`
		Enabled     *bool          `json:"enabled"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	body.ChannelType = strings.ToLower(strings.TrimSpace(body.ChannelType))
	if body.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if !isValidChannelType(body.ChannelType) {
		writeError(w, http.StatusBadRequest, "invalid channel_type")
		return
	}
	if body.Config == nil {
		body.Config = map[string]any{}
	}
	cfgBytes, err := json.Marshal(body.Config)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid config object")
		return
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	var secretRef *string
	if body.SecretRef != nil && strings.TrimSpace(*body.SecretRef) != "" {
		v := strings.TrimSpace(*body.SecretRef)
		secretRef = &v
	}

	var rssToken, rssHash string
	var rssHashPtr *string
	if body.ChannelType == "rss" {
		rssToken, rssHash, err = notify.GenerateRSSToken()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		rssHashPtr = &rssHash
	}

	ch, err := s.db.CreateNotificationChannel(r.Context(), db.NotificationChannel{
		UserID:       s.currentUserID(r),
		Name:         body.Name,
		ChannelType:  body.ChannelType,
		ConfigJSON:   string(cfgBytes),
		SecretRef:    secretRef,
		RSSTokenHash: rssHashPtr,
		Enabled:      enabled,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	resp := toAlertChannelResponse(ch)
	if rssToken != "" {
		resp.RSSToken = rssToken
		resp.FeedURL = "/feeds/" + rssToken + ".xml"
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) handleUpdateAlertChannel(w http.ResponseWriter, r *http.Request) {
	userID := s.currentUserID(r)
	id := r.PathValue("id")
	cur, err := s.db.GetNotificationChannel(r.Context(), userID, id)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "channel not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var body struct {
		Name      *string        `json:"name"`
		Config    map[string]any `json:"config"`
		SecretRef *string        `json:"secret_ref"`
		Enabled   *bool          `json:"enabled"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Name != nil && strings.TrimSpace(*body.Name) != "" {
		cur.Name = strings.TrimSpace(*body.Name)
	}
	if body.Config != nil {
		cfgBytes, err := json.Marshal(body.Config)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid config object")
			return
		}
		cur.ConfigJSON = string(cfgBytes)
	}
	if body.SecretRef != nil {
		if trimmed := strings.TrimSpace(*body.SecretRef); trimmed == "" {
			cur.SecretRef = nil
		} else {
			cur.SecretRef = &trimmed
		}
	}
	if body.Enabled != nil {
		cur.Enabled = *body.Enabled
	}

	updated, err := s.db.UpdateNotificationChannel(r.Context(), cur)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toAlertChannelResponse(updated))
}

func (s *Server) handleDeleteAlertChannel(w http.ResponseWriter, r *http.Request) {
	if err := s.db.DeleteNotificationChannel(r.Context(), s.currentUserID(r), r.PathValue("id")); errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "channel not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTestAlertChannel(w http.ResponseWriter, r *http.Request) {
	if s.notifier == nil {
		writeError(w, http.StatusServiceUnavailable, "notifier not configured")
		return
	}
	err := s.notifier.TestChannel(r.Context(), s.currentUserID(r), r.PathValue("id"))
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "channel not found")
		return
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]string{"status": "failed", "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "sent"})
}

func (s *Server) handleListAlertRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.db.ListAlertRules(r.Context(), s.currentUserID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]alertRuleResponse, 0, len(rules))
	for _, rule := range rules {
		out = append(out, toAlertRuleResponse(rule))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateAlertRule(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name              string              `json:"name"`
		Enabled           *bool               `json:"enabled"`
		Criteria          notify.RuleCriteria `json:"criteria"`
		ChannelIDs        []string            `json:"channel_ids"`
		AutoArchive       bool                `json:"auto_archive"`
		AutoArchiveFormat string              `json:"auto_archive_format"`
		CooldownSeconds   *int                `json:"cooldown_seconds"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if body.Criteria.MatchMode == "" {
		body.Criteria.MatchMode = "any"
	}
	format := strings.ToLower(strings.TrimSpace(body.AutoArchiveFormat))
	if format == "" {
		format = "markdown"
	}
	if format != "markdown" && format != "pdf" && format != "both" {
		writeError(w, http.StatusBadRequest, "auto_archive_format must be markdown, pdf, or both")
		return
	}
	cooldown := 3600
	if body.CooldownSeconds != nil {
		if *body.CooldownSeconds < 0 {
			writeError(w, http.StatusBadRequest, "cooldown_seconds must be >= 0")
			return
		}
		cooldown = *body.CooldownSeconds
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	if body.ChannelIDs == nil {
		body.ChannelIDs = []string{}
	}

	critBytes, _ := json.Marshal(body.Criteria)
	chBytes, _ := json.Marshal(body.ChannelIDs)

	rule, err := s.db.CreateAlertRule(r.Context(), db.AlertRule{
		UserID:            s.currentUserID(r),
		Name:              body.Name,
		Enabled:           enabled,
		CriteriaJSON:      string(critBytes),
		ChannelIDsJSON:    string(chBytes),
		AutoArchive:       body.AutoArchive,
		AutoArchiveFormat: format,
		CooldownSeconds:   cooldown,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, toAlertRuleResponse(rule))
}

func (s *Server) handleUpdateAlertRule(w http.ResponseWriter, r *http.Request) {
	userID := s.currentUserID(r)
	cur, err := s.db.GetAlertRule(r.Context(), userID, r.PathValue("id"))
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "rule not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var body struct {
		Name              *string              `json:"name"`
		Enabled           *bool                `json:"enabled"`
		Criteria          *notify.RuleCriteria `json:"criteria"`
		ChannelIDs        *[]string            `json:"channel_ids"`
		AutoArchive       *bool                `json:"auto_archive"`
		AutoArchiveFormat *string              `json:"auto_archive_format"`
		CooldownSeconds   *int                 `json:"cooldown_seconds"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Name != nil && strings.TrimSpace(*body.Name) != "" {
		cur.Name = strings.TrimSpace(*body.Name)
	}
	if body.Enabled != nil {
		cur.Enabled = *body.Enabled
	}
	if body.Criteria != nil {
		if body.Criteria.MatchMode == "" {
			body.Criteria.MatchMode = "any"
		}
		b, _ := json.Marshal(body.Criteria)
		cur.CriteriaJSON = string(b)
	}
	if body.ChannelIDs != nil {
		b, _ := json.Marshal(*body.ChannelIDs)
		cur.ChannelIDsJSON = string(b)
	}
	if body.AutoArchive != nil {
		cur.AutoArchive = *body.AutoArchive
	}
	if body.AutoArchiveFormat != nil {
		f := strings.ToLower(strings.TrimSpace(*body.AutoArchiveFormat))
		if f != "markdown" && f != "pdf" && f != "both" {
			writeError(w, http.StatusBadRequest, "auto_archive_format must be markdown, pdf, or both")
			return
		}
		cur.AutoArchiveFormat = f
	}
	if body.CooldownSeconds != nil {
		if *body.CooldownSeconds < 0 {
			writeError(w, http.StatusBadRequest, "cooldown_seconds must be >= 0")
			return
		}
		cur.CooldownSeconds = *body.CooldownSeconds
	}

	updated, err := s.db.UpdateAlertRule(r.Context(), cur)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toAlertRuleResponse(updated))
}

func (s *Server) handleDeleteAlertRule(w http.ResponseWriter, r *http.Request) {
	if err := s.db.DeleteAlertRule(r.Context(), s.currentUserID(r), r.PathValue("id")); errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "rule not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListAlertDeliveries(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	items, err := s.db.ListAlertDeliveries(r.Context(), s.currentUserID(r), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleSendAlertDigest(w http.ResponseWriter, r *http.Request) {
	if s.notifier == nil {
		writeError(w, http.StatusServiceUnavailable, "notifier not configured")
		return
	}
	var body struct {
		ChannelIDs []string `json:"channel_ids"`
	}
	if r.ContentLength > 0 {
		if err := decodeJSONBody(r, &body); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	sent, failed, clustersIncluded, err := s.notifier.SendDigest(r.Context(), s.currentUserID(r), body.ChannelIDs, "manual")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{
		"sent":              sent,
		"failed":            failed,
		"clusters_included": clustersIncluded,
	})
}

func (s *Server) handleOutboundRSSFeed(w http.ResponseWriter, r *http.Request) {
	file := r.PathValue("file")
	if !strings.HasSuffix(file, ".xml") {
		writeError(w, http.StatusNotFound, "feed not found")
		return
	}
	token := strings.TrimSuffix(file, ".xml")
	if token == "" {
		writeError(w, http.StatusNotFound, "feed not found")
		return
	}
	ch, err := s.db.GetNotificationChannelByRSSTokenHash(r.Context(), sha256Hex(token))
	if err != nil {
		writeError(w, http.StatusNotFound, "feed not found")
		return
	}
	clusters, err := s.db.ListClustersForRSSChannel(r.Context(), ch.ID, 50)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	baseURL := scheme + "://" + r.Host
	xmlBytes, err := notify.RenderRSSFeed(ch.Name, baseURL, "Newspaparr alert feed", clusters, baseURL)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(xmlBytes)
}
