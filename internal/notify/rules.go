package notify

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/newspaparr/newspaparr/internal/db"
)

// RuleCriteria defines the matching filters stored in alert_rules.criteria_json.
type RuleCriteria struct {
	Keywords        []string `json:"keywords"`
	ExcludeKeywords []string `json:"exclude_keywords"`
	MatchMode       string   `json:"match_mode"`
	Entities        []string `json:"entities"`
	Categories      []string `json:"categories"`
	SourceIDs       []string `json:"source_ids"`
	MinSources      int      `json:"min_sources"`
	MinVelocity     float64  `json:"min_velocity"`
	BlindspotOnly   bool     `json:"blindspot_only"`
	BlindspotSide   string   `json:"blindspot_side"`
}

// QuietHours defines a daily local-time window during which push/email/webhook alerts are suppressed.
type QuietHours struct {
	TZ    string `json:"tz"`
	Start string `json:"start"`
	End   string `json:"end"`
}

// DigestSchedule defines daily scheduled digest times and delivery targets for a user.
type DigestSchedule struct {
	TZ         string   `json:"tz"`
	Morning    string   `json:"morning"`
	Evening    string   `json:"evening"`
	ChannelIDs []string `json:"channel_ids"`
	Enabled    bool     `json:"enabled"`
}

// AlertMessage is the normalized notification payload passed to channel dispatchers.
type AlertMessage struct {
	Title         string    `json:"title"`
	Body          string    `json:"body"`
	URL           string    `json:"url"`
	Category      string    `json:"category"`
	ClusterID     string    `json:"cluster_id"`
	BlindspotSide string    `json:"blindspot_side"`
	SourceCount   int       `json:"source_count"`
	VelocityScore float64   `json:"velocity_score"`
	SentAt        time.Time `json:"sent_at"`
}

// ParseCriteria decodes and normalizes a JSON-encoded RuleCriteria document.
func ParseCriteria(rawJSON string) (RuleCriteria, error) {
	c := RuleCriteria{MatchMode: "any"}
	trimmed := strings.TrimSpace(rawJSON)
	if trimmed == "" || trimmed == "{}" {
		return c, nil
	}
	if err := json.Unmarshal([]byte(trimmed), &c); err != nil {
		return RuleCriteria{}, fmt.Errorf("parse rule criteria: %w", err)
	}

	c.MatchMode = strings.ToLower(strings.TrimSpace(c.MatchMode))
	if c.MatchMode == "" {
		c.MatchMode = "any"
	}
	if c.MatchMode != "any" && c.MatchMode != "all" {
		return RuleCriteria{}, fmt.Errorf("invalid match_mode %q: want \"any\" or \"all\"", c.MatchMode)
	}

	c.BlindspotSide = strings.ToLower(strings.TrimSpace(c.BlindspotSide))
	if c.BlindspotSide != "" && c.BlindspotSide != "left" && c.BlindspotSide != "right" {
		return RuleCriteria{}, fmt.Errorf("invalid blindspot_side %q: want \"\", \"left\", or \"right\"", c.BlindspotSide)
	}

	return c, nil
}

// MatchesCluster reports whether a cluster and its contributing source IDs satisfy c.
func MatchesCluster(c RuleCriteria, cl db.Cluster, clusterSourceIDs []string) bool {
	keywords := parseStringSliceJSON(cl.KeywordsJSON)
	entities := parseStringSliceJSON(cl.EntitiesJSON)

	// Build a lowercased searchable corpus from headline, keywords, and entities.
	var sb strings.Builder
	sb.WriteString(strings.ToLower(cl.Headline))
	for _, kw := range keywords {
		sb.WriteByte(' ')
		sb.WriteString(strings.ToLower(kw))
	}
	for _, ent := range entities {
		sb.WriteByte(' ')
		sb.WriteString(strings.ToLower(ent))
	}
	corpus := sb.String()

	// Exclude keywords take precedence over positive matches.
	for _, raw := range c.ExcludeKeywords {
		term := strings.ToLower(strings.TrimSpace(raw))
		if term != "" && strings.Contains(corpus, term) {
			return false
		}
	}

	// Positive keywords (any/all).
	posKeywords := normalizeTerms(c.Keywords)
	if len(posKeywords) > 0 {
		mode := strings.ToLower(strings.TrimSpace(c.MatchMode))
		if mode == "" {
			mode = "any"
		}
		if mode == "all" {
			for _, term := range posKeywords {
				if !strings.Contains(corpus, term) {
					return false
				}
			}
		} else {
			matched := false
			for _, term := range posKeywords {
				if strings.Contains(corpus, term) {
					matched = true
					break
				}
			}
			if !matched {
				return false
			}
		}
	}

	// Entities: at least one required entity must match cluster entities (case-insensitive).
	reqEntities := normalizeTerms(c.Entities)
	if len(reqEntities) > 0 {
		entSet := make(map[string]struct{}, len(entities))
		for _, ent := range entities {
			if norm := strings.ToLower(strings.TrimSpace(ent)); norm != "" {
				entSet[norm] = struct{}{}
			}
		}
		matched := false
		for _, req := range reqEntities {
			if _, ok := entSet[req]; ok {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}

	// Categories: cluster primary_category must match one of the listed categories.
	reqCategories := normalizeTerms(c.Categories)
	if len(reqCategories) > 0 {
		cat := strings.ToLower(strings.TrimSpace(cl.PrimaryCategory))
		matched := false
		for _, req := range reqCategories {
			if cat == req {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}

	// Source IDs: at least one cluster source must appear in SourceIDs.
	reqSources := normalizeTerms(c.SourceIDs)
	if len(reqSources) > 0 {
		srcSet := make(map[string]struct{}, len(clusterSourceIDs))
		for _, id := range clusterSourceIDs {
			if norm := strings.ToLower(strings.TrimSpace(id)); norm != "" {
				srcSet[norm] = struct{}{}
			}
		}
		matched := false
		for _, req := range reqSources {
			if _, ok := srcSet[req]; ok {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}

	// Minimum independent source count.
	if c.MinSources > 0 && cl.CountedSourceCount < c.MinSources {
		return false
	}

	// Minimum velocity score.
	if c.MinVelocity > 0 && cl.VelocityScore < c.MinVelocity {
		return false
	}

	// Blindspot constraints.
	bsSide := clusterBlindspotSide(cl)
	if c.BlindspotOnly && bsSide == "" {
		return false
	}
	if reqSide := strings.ToLower(strings.TrimSpace(c.BlindspotSide)); reqSide != "" && bsSide != reqSide {
		return false
	}

	return true
}

// BuildDedupeKey builds the tier- and blindspot-aware deduplication key for a cluster.
func BuildDedupeKey(cl db.Cluster) string {
	tier := cl.CountedSourceCount / 5
	if tier < 0 {
		tier = 0
	}
	side := clusterBlindspotSide(cl)
	if side == "" {
		side = "none"
	}
	return fmt.Sprintf("cluster:%s:tier:%d:bs:%s", cl.ID, tier, side)
}

// IsQuiet reports whether now falls within the configured QuietHours window.
// Invalid or empty windows return false. Unknown timezones fall back to UTC.
func IsQuiet(qh *QuietHours, now time.Time) bool {
	if qh == nil {
		return false
	}
	startMin, okStart := parseClockMinutes(qh.Start)
	endMin, okEnd := parseClockMinutes(qh.End)
	if !okStart || !okEnd || startMin == endMin {
		return false
	}

	loc := loadLocationOrUTC(qh.TZ)
	local := now.In(loc)
	curMin := local.Hour()*60 + local.Minute()

	if startMin < endMin {
		return curMin >= startMin && curMin < endMin
	}
	// Overnight wrap (e.g. 22:00 -> 07:00).
	return curMin >= startMin || curMin < endMin
}

func loadLocationOrUTC(tz string) *time.Location {
	tz = strings.TrimSpace(tz)
	if tz == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC
	}
	return loc
}

func parseClockMinutes(hhmm string) (int, bool) {
	hhmm = strings.TrimSpace(hhmm)
	hStr, mStr, ok := strings.Cut(hhmm, ":")
	if !ok || len(hStr) == 0 || len(mStr) == 0 {
		return 0, false
	}
	h, err := strconv.Atoi(hStr)
	if err != nil || h < 0 || h > 23 {
		return 0, false
	}
	m, err := strconv.Atoi(mStr)
	if err != nil || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

func clusterBlindspotSide(cl db.Cluster) string {
	if cl.BlindspotSide == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(*cl.BlindspotSide))
}

func parseStringSliceJSON(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

func normalizeTerms(terms []string) []string {
	if len(terms) == 0 {
		return nil
	}
	out := make([]string, 0, len(terms))
	for _, t := range terms {
		norm := strings.ToLower(strings.TrimSpace(t))
		if norm != "" {
			out = append(out, norm)
		}
	}
	return out
}
