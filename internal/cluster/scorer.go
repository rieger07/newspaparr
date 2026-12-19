package cluster

import (
	"cmp"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/newspaparr/newspaparr/internal/adapter"
	"github.com/newspaparr/newspaparr/internal/db"
)

const (
	weightEntity = 0.42
	weightToken  = 0.33
	weightBM25   = 0.10
	weightSlug   = 0.15

	defaultFactualityScore = 0.5
	defaultMinBlindspotSrc = 5
	maxClusterEntities     = 20
	maxClusterKeywords     = 15
)

// Options configures time windows, similarity thresholds, and wire-reprint matching.
type Options struct {
	WindowDuration       time.Duration
	JoinThreshold        float64
	MaxSimHashHamming    int
	MinReprintSimilarity float64
}

// DefaultOptions returns standard clustering defaults (48h window, 0.34 join, 6-bit Hamming, 0.75 MinHash).
func DefaultOptions() Options {
	return Options{
		WindowDuration:       48 * time.Hour,
		JoinThreshold:        0.34,
		MaxSimHashHamming:    6,
		MinReprintSimilarity: 0.75,
	}
}

// BlindspotThresholds configures minimum source count and spectrum percentage cutoffs.
type BlindspotThresholds struct {
	MinSources int
	LowPct     float64
	HighPct    float64
}

// EnrichedArticle pairs a persisted article row with its resolved outlet rating metadata.
type EnrichedArticle struct {
	Article db.Article
	Rating  adapter.ResolvedRating
}

// ClusterAnalytics holds derived metadata, deduplicated spectrum counts, and ranking scores.
type ClusterAnalytics struct {
	Headline           string
	HeadlineArticleID  string
	PrimaryCategory    string
	Entities           []string
	Keywords           []string
	ArticleCount       int
	CountedSourceCount int
	WireReprintCount   int
	LeftCount          int
	LeanLeftCount      int
	CenterCount        int
	LeanRightCount     int
	RightCount         int
	UnknownCount       int
	AvgFactuality      *float64
	BlindspotSide      *string
	VelocityScore      float64
	TrendingScore      float64
	FirstPublishedAt   int64
	LastPublishedAt    int64
}

// ScoreCandidate computes a composite story similarity score in [0, 1] between an incoming
// article and a candidate article, returning 0 if outside the time window or below overlap guards.
func ScoreCandidate(
	inTokens, inEntities, inSlug []string,
	inPub int64,
	candTokens, candEntities, candSlug []string,
	candPub int64,
	bm25Norm float64,
	window time.Duration,
) float64 {
	dt := inPub - candPub
	if dt < 0 {
		dt = -dt
	}
	if window > 0 && float64(dt) > window.Seconds() {
		return 0.0
	}
	tokOverlap := overlapCount(inTokens, candTokens)
	entOverlap := overlapCount(inEntities, candEntities)
	if tokOverlap < 2 {
		return 0.0
	}
	if tokOverlap == 2 && entOverlap == 0 {
		return 0.0
	}

	var score float64
	var weightSum float64
	if len(inEntities) > 0 && len(candEntities) > 0 {
		score += weightEntity * Jaccard(inEntities, candEntities)
		weightSum += weightEntity
	}
	if len(inTokens) > 0 && len(candTokens) > 0 {
		score += weightToken * Jaccard(inTokens, candTokens)
		weightSum += weightToken
	}
	if bm25Norm > 0 {
		clamped := math.Min(1.0, bm25Norm)
		bm25Support := math.Min(1.0, float64(tokOverlap)/4.0)
		score += weightBM25 * clamped * bm25Support
		weightSum += weightBM25
	}
	if len(inSlug) > 0 && len(candSlug) > 0 {
		score += weightSlug * Jaccard(inSlug, candSlug)
		weightSum += weightSlug
	}
	if weightSum == 0 {
		return 0.0
	}

	dtHours := float64(dt) / 3600.0
	decay := 0.45 + 0.55*math.Exp(-dtHours/36.0)
	return (score / weightSum) * decay
}

// SelectHeadline deterministically chooses the canonical cluster headline using precedence:
// 1) non-reprint center outlet -> highest factuality (nil -> 0.5), closest to median length, earliest published_at
// 2) non-reprint wire service -> highest factuality, closest to median length
// 3) any non-reprint article -> highest factuality, closest to median length, earliest published_at
// 4) fallback -> earliest article
func SelectHeadline(articles []EnrichedArticle) (headline string, articleID string) {
	if len(articles) == 0 {
		return "", ""
	}
	medianLen := computeMedianHeadlineLen(articles)

	var tier1, tier2, tier3 []EnrichedArticle
	for _, ea := range articles {
		if ea.Article.IsWireReprint {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(ea.Rating.Lean), "center") {
			tier1 = append(tier1, ea)
		}
		if ea.Rating.IsWireService {
			tier2 = append(tier2, ea)
		}
		tier3 = append(tier3, ea)
	}

	if len(tier1) > 0 {
		best := pickBestHeadline(tier1, medianLen)
		return best.Article.Headline, best.Article.ID
	}
	if len(tier2) > 0 {
		best := pickBestHeadline(tier2, medianLen)
		return best.Article.Headline, best.Article.ID
	}
	if len(tier3) > 0 {
		best := pickBestHeadline(tier3, medianLen)
		return best.Article.Headline, best.Article.ID
	}

	sorted := slices.Clone(articles)
	slices.SortFunc(sorted, func(a, b EnrichedArticle) int {
		if c := cmp.Compare(a.Article.PublishedAt, b.Article.PublishedAt); c != 0 {
			return c
		}
		return strings.Compare(a.Article.ID, b.Article.ID)
	})
	return sorted[0].Article.Headline, sorted[0].Article.ID
}

func computeMedianHeadlineLen(articles []EnrichedArticle) float64 {
	lengths := make([]int, len(articles))
	for i, ea := range articles {
		lengths[i] = utf8.RuneCountInString(strings.TrimSpace(ea.Article.Headline))
	}
	slices.Sort(lengths)
	n := len(lengths)
	if n%2 == 1 {
		return float64(lengths[n/2])
	}
	return float64(lengths[n/2-1]+lengths[n/2]) / 2.0
}

func pickBestHeadline(candidates []EnrichedArticle, medianLen float64) EnrichedArticle {
	sorted := slices.Clone(candidates)
	slices.SortFunc(sorted, func(a, b EnrichedArticle) int {
		fa := factualityOrDefault(a.Rating.Factuality)
		fb := factualityOrDefault(b.Rating.Factuality)
		if c := cmp.Compare(fb, fa); c != 0 {
			return c
		}
		da := math.Abs(float64(utf8.RuneCountInString(strings.TrimSpace(a.Article.Headline))) - medianLen)
		db := math.Abs(float64(utf8.RuneCountInString(strings.TrimSpace(b.Article.Headline))) - medianLen)
		if c := cmp.Compare(da, db); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Article.PublishedAt, b.Article.PublishedAt); c != 0 {
			return c
		}
		return strings.Compare(a.Article.ID, b.Article.ID)
	})
	return sorted[0]
}

func factualityOrDefault(v *float64) float64 {
	if v == nil {
		return defaultFactualityScore
	}
	return *v
}

// ComputeAnalytics computes cluster metadata, wire-collapsed spectrum vote counts,
// average factuality, blindspot side, velocity, and trending scores.
func ComputeAnalytics(articles []EnrichedArticle, thresholds BlindspotThresholds, nowEpoch int64) ClusterAnalytics {
	var out ClusterAnalytics
	out.Entities = []string{}
	out.Keywords = []string{}
	out.PrimaryCategory = "general"
	if len(articles) == 0 {
		return out
	}

	out.Headline, out.HeadlineArticleID = SelectHeadline(articles)
	out.ArticleCount = len(articles)

	byID := make(map[string]EnrichedArticle, len(articles))
	firstPub := articles[0].Article.PublishedAt
	lastPub := articles[0].Article.PublishedAt
	var originals, reprints []EnrichedArticle

	for _, ea := range articles {
		byID[ea.Article.ID] = ea
		if ea.Article.PublishedAt < firstPub {
			firstPub = ea.Article.PublishedAt
		}
		if ea.Article.PublishedAt > lastPub {
			lastPub = ea.Article.PublishedAt
		}
		if ea.Article.IsWireReprint {
			out.WireReprintCount++
			reprints = append(reprints, ea)
		} else {
			originals = append(originals, ea)
		}
	}
	out.FirstPublishedAt = firstPub
	out.LastPublishedAt = lastPub

	// Deterministic order for vote accounting: wire services first, then earliest published_at, then ID.
	sortByVoteOrder := func(list []EnrichedArticle) {
		slices.SortFunc(list, func(a, b EnrichedArticle) int {
			if a.Rating.IsWireService != b.Rating.IsWireService {
				if a.Rating.IsWireService {
					return -1
				}
				return 1
			}
			if c := cmp.Compare(a.Article.PublishedAt, b.Article.PublishedAt); c != 0 {
				return c
			}
			return strings.Compare(a.Article.ID, b.Article.ID)
		})
	}
	sortByVoteOrder(originals)
	sortByVoteOrder(reprints)

	countedSources := make(map[string]bool, len(articles))
	countedVotes := make([]EnrichedArticle, 0, len(articles))
	recordVote := func(ea EnrichedArticle) {
		countedVotes = append(countedVotes, ea)
		switch strings.ToLower(strings.TrimSpace(ea.Rating.Lean)) {
		case "left":
			out.LeftCount++
		case "lean_left":
			out.LeanLeftCount++
		case "center":
			out.CenterCount++
		case "lean_right":
			out.LeanRightCount++
		case "right":
			out.RightCount++
		default:
			out.UnknownCount++
		}
	}

	// 1. Non-reprint original reporting: 1 vote per unique source_id.
	for _, ea := range originals {
		if countedSources[ea.Article.SourceID] {
			continue
		}
		countedSources[ea.Article.SourceID] = true
		recordVote(ea)
	}

	// 2. Wire reprints: collapse reprints sharing a wire parent/group into 1 canonical vote,
	//    adding 0 extra votes if the parent wire source was already counted.
	groups := make(map[string][]EnrichedArticle)
	groupOrder := make([]string, 0)
	shaToGroup := make(map[string]string)
	simHashGroups := make([]struct {
		key string
		sh  int64
	}, 0)

	for _, ea := range reprints {
		var key string
		if ea.Article.WireParentArticleID != nil && strings.TrimSpace(*ea.Article.WireParentArticleID) != "" {
			rootID := resolveWireRoot(byID, strings.TrimSpace(*ea.Article.WireParentArticleID))
			key = "parent:" + rootID
		} else if ea.Article.ContentSHA256 != "" {
			if existing, ok := shaToGroup[ea.Article.ContentSHA256]; ok {
				key = existing
			}
		}
		if key == "" && ea.Article.SimHash != nil {
			for _, g := range simHashGroups {
				if HammingDistance(*ea.Article.SimHash, g.sh) <= DefaultOptions().MaxSimHashHamming {
					key = g.key
					break
				}
			}
		}
		if key == "" {
			key = "reprint:" + ea.Article.ID
		}
		if _, exists := groups[key]; !exists {
			groupOrder = append(groupOrder, key)
			if ea.Article.SimHash != nil {
				simHashGroups = append(simHashGroups, struct {
					key string
					sh  int64
				}{key: key, sh: *ea.Article.SimHash})
			}
		}
		if ea.Article.ContentSHA256 != "" {
			if _, ok := shaToGroup[ea.Article.ContentSHA256]; !ok {
				shaToGroup[ea.Article.ContentSHA256] = key
			}
		}
		groups[key] = append(groups[key], ea)
	}

	for _, key := range groupOrder {
		if strings.HasPrefix(key, "parent:") {
			rootID := strings.TrimPrefix(key, "parent:")
			if parent, ok := byID[rootID]; ok && countedSources[parent.Article.SourceID] {
				continue
			}
		}
		members := groups[key]
		rep := members[0]
		if strings.HasPrefix(key, "parent:") {
			rootID := strings.TrimPrefix(key, "parent:")
			if parent, ok := byID[rootID]; ok {
				rep = parent
			}
		}
		recordVote(rep)
	}

	out.CountedSourceCount = len(countedVotes)

	// Factuality average over counted votes with non-nil ratings.
	var factSum float64
	var factCount int
	for _, ea := range countedVotes {
		if ea.Rating.Factuality != nil {
			factSum += *ea.Rating.Factuality
			factCount++
		}
	}
	if factCount > 0 {
		avg := factSum / float64(factCount)
		out.AvgFactuality = &avg
	}

	// Blindspot detection over rated buckets only (excluding unknown).
	minSrc := thresholds.MinSources
	if minSrc <= 0 {
		minSrc = defaultMinBlindspotSrc
	}
	rated := out.LeftCount + out.LeanLeftCount + out.CenterCount + out.LeanRightCount + out.RightCount
	if rated >= minSrc && rated > 0 {
		leftPct := float64(out.LeftCount+out.LeanLeftCount) / float64(rated)
		rightPct := float64(out.RightCount+out.LeanRightCount) / float64(rated)
		leftBlindspot := leftPct <= thresholds.LowPct && rightPct >= thresholds.HighPct
		rightBlindspot := rightPct <= thresholds.LowPct && leftPct >= thresholds.HighPct
		if leftBlindspot && !rightBlindspot {
			side := "left"
			out.BlindspotSide = &side
		} else if rightBlindspot && !leftBlindspot {
			side := "right"
			out.BlindspotSide = &side
		}
	}

	// Velocity and Trending scores (independent counted votes only, unaffected by wire reprint floods).
	now := nowEpoch
	if now <= 0 {
		now = lastPub
	}
	var velocity float64
	for _, ea := range countedVotes {
		ageHours := math.Max(0.0, float64(now-ea.Article.PublishedAt)/3600.0)
		velocity += math.Exp(-ageHours / 6.0)
	}
	distinctBuckets := 0
	for _, c := range []int{out.LeftCount, out.LeanLeftCount, out.CenterCount, out.LeanRightCount, out.RightCount} {
		if c > 0 {
			distinctBuckets++
		}
	}
	clusterAgeHours := math.Max(0.0, float64(now-lastPub)/3600.0)
	recency := math.Exp(-clusterAgeHours / 24.0)
	diversityBonus := 1.0 + 0.15*float64(distinctBuckets)
	out.VelocityScore = velocity
	out.TrendingScore = (float64(out.CountedSourceCount) + 1.5*velocity) * diversityBonus * (0.1 + 0.9*recency)

	out.PrimaryCategory = pickPrimaryCategory(articles)
	out.Entities = topFrequentStrings(collectArticleEntities(articles), maxClusterEntities)
	out.Keywords = topFrequentStrings(collectHeadlineTokens(articles), maxClusterKeywords)
	return out
}

func resolveWireRoot(byID map[string]EnrichedArticle, startID string) string {
	cur := startID
	visited := map[string]bool{}
	for cur != "" && !visited[cur] {
		visited[cur] = true
		ea, ok := byID[cur]
		if !ok || ea.Article.WireParentArticleID == nil {
			return cur
		}
		next := strings.TrimSpace(*ea.Article.WireParentArticleID)
		if next == "" {
			return cur
		}
		cur = next
	}
	return startID
}

func pickPrimaryCategory(articles []EnrichedArticle) string {
	counts := make(map[string]int)
	for _, ea := range articles {
		for _, cat := range parseStringSlice(ea.Article.CategoriesJSON) {
			cat = strings.ToLower(strings.TrimSpace(cat))
			if cat == "" {
				continue
			}
			counts[cat]++
		}
	}
	if len(counts) == 0 {
		return "general"
	}
	// Prefer a specific category over "general" when present.
	if len(counts) > 1 {
		delete(counts, "general")
	}
	return pickTopKey(counts)
}

func collectArticleEntities(articles []EnrichedArticle) map[string]int {
	counts := make(map[string]int)
	for _, ea := range articles {
		seenInArt := make(map[string]struct{})
		for _, ent := range parseStringSlice(ea.Article.EntitiesJSON) {
			ent = strings.ToLower(strings.TrimSpace(ent))
			if ent == "" {
				continue
			}
			if _, ok := seenInArt[ent]; ok {
				continue
			}
			seenInArt[ent] = struct{}{}
			counts[ent]++
		}
	}
	return counts
}

func collectHeadlineTokens(articles []EnrichedArticle) map[string]int {
	counts := make(map[string]int)
	for _, ea := range articles {
		for _, tok := range NormalizeTokens(ea.Article.Headline) {
			counts[tok]++
		}
	}
	return counts
}

func topFrequentStrings(counts map[string]int, limit int) []string {
	if len(counts) == 0 || limit <= 0 {
		return []string{}
	}
	type kv struct {
		k string
		v int
	}
	items := make([]kv, 0, len(counts))
	for k, v := range counts {
		items = append(items, kv{k: k, v: v})
	}
	slices.SortFunc(items, func(a, b kv) int {
		if c := cmp.Compare(b.v, a.v); c != 0 {
			return c
		}
		return strings.Compare(a.k, b.k)
	})
	if len(items) > limit {
		items = items[:limit]
	}
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.k
	}
	return out
}

func pickTopKey(counts map[string]int) string {
	bestKey := "general"
	bestVal := -1
	for k, v := range counts {
		if v > bestVal || (v == bestVal && k < bestKey) {
			bestKey = k
			bestVal = v
		}
	}
	return bestKey
}

func parseStringSlice(raw string) []string {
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

func marshalStringSlice(items []string) string {
	if items == nil {
		items = []string{}
	}
	b, err := json.Marshal(items)
	if err != nil {
		return "[]"
	}
	return string(b)
}
