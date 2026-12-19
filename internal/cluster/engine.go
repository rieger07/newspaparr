package cluster

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/newspaparr/newspaparr/internal/adapter"
	"github.com/newspaparr/newspaparr/internal/db"
)

const (
	ftsCandidateLimit    = 60
	windowCandidateLimit = 200
	defaultQueryTokens   = 12
)

// Engine performs deterministic Zero-ML article clustering, wire-reprint collapsing,
// and cluster recomputation serialized by an internal mutex.
type Engine struct {
	mu          sync.Mutex
	db          *db.DB
	adminUserID string
	opts        Options
	mlClient    *MLClient
	onEvent     func(eventType string, payload any)
}

// SetMLClient attaches or clears the optional OpenAI-compatible ML sidecar client.
func (e *Engine) SetMLClient(c *MLClient) {
	e.mu.Lock()
	e.mlClient = c
	e.mu.Unlock()
}

// NewEngine constructs a clustering engine backed by database.
// Zero-valued fields in opts fall back to DefaultOptions().
func NewEngine(database *db.DB, adminUserID string, opts Options, onEvent func(eventType string, payload any)) *Engine {
	def := DefaultOptions()
	if opts.WindowDuration <= 0 {
		opts.WindowDuration = def.WindowDuration
	}
	if opts.JoinThreshold <= 0 {
		opts.JoinThreshold = def.JoinThreshold
	}
	if opts.MaxSimHashHamming <= 0 {
		opts.MaxSimHashHamming = def.MaxSimHashHamming
	}
	if opts.MinReprintSimilarity <= 0 {
		opts.MinReprintSimilarity = def.MinReprintSimilarity
	}
	return &Engine{
		db:          database,
		adminUserID: adminUserID,
		opts:        opts,
		onEvent:     onEvent,
	}
}

// ClusterArticle fingerprints article, matches it against ±window FTS and wire-reprint
// candidates, attaches or creates a cluster, re-parents earlier reprints when a wire
// original arrives, recomputes cluster analytics, and emits "cluster.updated".
func (e *Engine) ClusterArticle(ctx context.Context, article db.Article) (db.Cluster, error) {
	e.mu.Lock()

	cleanHeadline := StripPublisherSuffix(article.Headline)
	lead := articleLead(article)
	rawText := articleText(article)
	entities := ExtractEntities(cleanHeadline, lead)
	entitiesJSON := marshalStringSlice(entities)

	var simHashPtr *int64
	simHash := ComputeSimHash(rawText)
	if len(Shingles(rawText, 3)) > 0 {
		sh := simHash
		simHashPtr = &sh
	}
	minHash := ComputeMinHash(rawText, defaultMinHashCount)

	inTokens := NormalizeTokens(cleanHeadline + " " + lead)
	inSlug := NormalizeTokens(article.URLSlugTokens)
	queryTokens := TopQueryTokens(cleanHeadline, lead, article.URLSlugTokens, entities, defaultQueryTokens)

	winSec := int64(e.opts.WindowDuration.Seconds())
	minPub := article.PublishedAt - winSec
	maxPub := article.PublishedAt + winSec

	ftsCands, err := e.db.SearchFTSCandidatesInWindow(ctx, queryTokens, minPub, maxPub, article.ID, ftsCandidateLimit)
	if err != nil {
		e.mu.Unlock()
		return db.Cluster{}, fmt.Errorf("search fts candidates: %w", err)
	}
	winArts, err := e.db.ListWindowArticles(ctx, minPub, maxPub, article.ID, windowCandidateLimit)
	if err != nil {
		e.mu.Unlock()
		return db.Cluster{}, fmt.Errorf("list window articles: %w", err)
	}

	ratings, err := e.ResolveRatingsMap(ctx)
	if err != nil {
		e.mu.Unlock()
		return db.Cluster{}, fmt.Errorf("resolve ratings: %w", err)
	}
	inRating := ratingFor(ratings, article)

	// Compute or load optional semantic embedding for caching and matching.
	var inEmbedding []float32
	embedModel := ""
	if e.mlClient != nil && e.mlClient.EmbedModel() != "" {
		embedModel = e.mlClient.EmbedModel()
		inEmbedding = e.getOrComputeEmbeddingLocked(ctx, article, lead, embedModel)
	}

	// Deduplicate candidate pool across FTS hits and window fallback for wire reprint checks.
	allByID := make(map[string]db.Article, len(ftsCands)+len(winArts))
	orderedCands := make([]db.Article, 0, len(ftsCands)+len(winArts))
	for _, fc := range ftsCands {
		if fc.Article.ClusterID == nil {
			continue
		}
		if _, ok := allByID[fc.Article.ID]; ok {
			continue
		}
		allByID[fc.Article.ID] = fc.Article
		orderedCands = append(orderedCands, fc.Article)
	}
	for _, wa := range winArts {
		if wa.ClusterID == nil {
			continue
		}
		if _, ok := allByID[wa.ID]; ok {
			continue
		}
		allByID[wa.ID] = wa
		orderedCands = append(orderedCands, wa)
	}

	wireMatches := make([]db.Article, 0)
	for _, cand := range orderedCands {
		candText := articleText(cand)
		candSH, candMH := candidateFingerprints(cand, candText)
		if IsWireReprint(rawText, simHash, minHash, candText, candSH, candMH, e.opts.MaxSimHashHamming, e.opts.MinReprintSimilarity) {
			wireMatches = append(wireMatches, cand)
		}
	}

	var (
		targetClusterID string
		isWireReprint   bool
		wireParentID    *string
		reparentWire    bool
	)

	if len(wireMatches) > 0 {
		parent := chooseWireParent(wireMatches, ratings)
		targetClusterID = *parent.ClusterID
		parentRating := ratingFor(ratings, parent)

		if inRating.IsWireService && !parentRating.IsWireService {
			// A wire-service original arrived after newspaper reprints were already clustered.
			isWireReprint = false
			wireParentID = nil
			reparentWire = true
		} else if inRating.IsWireService && parentRating.IsWireService && article.PublishedAt < parent.PublishedAt {
			// Earlier-timestamped wire original takes over as canonical parent.
			isWireReprint = false
			wireParentID = nil
			reparentWire = true
		} else {
			isWireReprint = true
			pid := parent.ID
			wireParentID = &pid
		}
	} else {
		bestClusterID, bestScore := e.scoreFTSCandidates(article.PublishedAt, inTokens, entities, inSlug, ftsCands)
		if bestClusterID != "" && bestScore >= e.opts.JoinThreshold {
			targetClusterID = bestClusterID
		} else {
			bestScore = 0
		}
		if len(inEmbedding) > 0 && embedModel != "" {
			semClusterID, semScore := e.scoreSemanticCandidatesLocked(ctx, article, inEmbedding, embedModel, minPub, maxPub, allByID)
			if semClusterID != "" && semScore >= semanticJoinThreshold && (targetClusterID == "" || semScore > bestScore) {
				targetClusterID = semClusterID
			}
		}
	}

	if targetClusterID == "" {
		targetClusterID = uuid.NewString()
		// Create cluster row before updating articles.cluster_id to satisfy foreign key constraints.
		if err := e.db.UpsertCluster(ctx, db.Cluster{
			ID:                targetClusterID,
			Headline:          article.Headline,
			HeadlineOrigin:    "deterministic",
			HeadlineArticleID: &article.ID,
			PrimaryCategory:   "general",
			EntitiesJSON:      entitiesJSON,
			KeywordsJSON:      "[]",
			FirstPublishedAt:  article.PublishedAt,
			LastPublishedAt:   article.PublishedAt,
		}); err != nil {
			e.mu.Unlock()
			return db.Cluster{}, fmt.Errorf("create cluster: %w", err)
		}
	}

	cid := targetClusterID
	if err := e.db.UpdateArticleClusterMetadata(ctx, article.ID, &cid, entitiesJSON, simHashPtr, minHash, isWireReprint, wireParentID); err != nil {
		e.mu.Unlock()
		return db.Cluster{}, fmt.Errorf("update article cluster metadata: %w", err)
	}

	if reparentWire {
		if err := e.reparentClusterReprintsLocked(ctx, targetClusterID, article, rawText, simHash, minHash, ratings); err != nil {
			e.mu.Unlock()
			return db.Cluster{}, fmt.Errorf("reparent wire reprints: %w", err)
		}
	}

	updated, err := e.recomputeClusterLocked(ctx, targetClusterID, ratings)
	e.mu.Unlock()
	if err != nil {
		return db.Cluster{}, err
	}

	e.emit("cluster.updated", updated)
	return updated, nil
}

// ClusterUnclustered clusters up to limit articles whose cluster_id is NULL.
func (e *Engine) ClusterUnclustered(ctx context.Context, limit int) (int, error) {
	arts, err := e.db.ListUnclusteredArticles(ctx, limit)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, a := range arts {
		if _, err := e.ClusterArticle(ctx, a); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

// RecomputeCluster recalculates headline, spectrum votes, blindspot, and scores for clusterID.
func (e *Engine) RecomputeCluster(ctx context.Context, clusterID string) (db.Cluster, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	ratings, err := e.ResolveRatingsMap(ctx)
	if err != nil {
		return db.Cluster{}, err
	}
	return e.recomputeClusterLocked(ctx, clusterID, ratings)
}

// RecomputeAllClusters recalculates analytics for every existing cluster row.
func (e *Engine) RecomputeAllClusters(ctx context.Context) (int, error) {
	ids, err := e.db.ListAllClusterIDs(ctx)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, id := range ids {
		if _, err := e.RecomputeCluster(ctx, id); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

// MergeClusters moves all articles from sourceIDs into targetID, deletes source clusters,
// recomputes targetID, and emits "cluster.updated".
func (e *Engine) MergeClusters(ctx context.Context, targetID string, sourceIDs []string) (db.Cluster, error) {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		return db.Cluster{}, errors.New("target cluster id is required")
	}

	seen := make(map[string]struct{}, len(sourceIDs))
	sources := make([]string, 0, len(sourceIDs))
	for _, sid := range sourceIDs {
		sid = strings.TrimSpace(sid)
		if sid == "" || sid == targetID {
			continue
		}
		if _, ok := seen[sid]; ok {
			continue
		}
		seen[sid] = struct{}{}
		sources = append(sources, sid)
	}
	if len(sources) == 0 {
		return db.Cluster{}, errors.New("at least one distinct source cluster id is required")
	}

	e.mu.Lock()
	if _, err := e.db.GetCluster(ctx, targetID); err != nil {
		e.mu.Unlock()
		return db.Cluster{}, err
	}
	for _, sid := range sources {
		if _, err := e.db.GetCluster(ctx, sid); err != nil {
			e.mu.Unlock()
			return db.Cluster{}, err
		}
	}

	for _, sid := range sources {
		if err := e.db.ReassignClusterArticles(ctx, sid, targetID); err != nil {
			e.mu.Unlock()
			return db.Cluster{}, fmt.Errorf("reassign cluster %s: %w", sid, err)
		}
		if err := e.db.DeleteCluster(ctx, sid); err != nil {
			e.mu.Unlock()
			return db.Cluster{}, fmt.Errorf("delete cluster %s: %w", sid, err)
		}
	}

	ratings, err := e.ResolveRatingsMap(ctx)
	if err != nil {
		e.mu.Unlock()
		return db.Cluster{}, err
	}
	updated, err := e.recomputeClusterLocked(ctx, targetID, ratings)
	e.mu.Unlock()
	if err != nil {
		return db.Cluster{}, err
	}

	e.emit("cluster.updated", updated)
	return updated, nil
}

// SplitCluster moves a non-empty proper subset of articleIDs out of clusterID into a new
// cluster, recomputes both clusters, and emits "cluster.updated" for each.
func (e *Engine) SplitCluster(ctx context.Context, clusterID string, articleIDs []string) (orig db.Cluster, created db.Cluster, err error) {
	clusterID = strings.TrimSpace(clusterID)
	if clusterID == "" {
		return db.Cluster{}, db.Cluster{}, errors.New("cluster id is required")
	}

	e.mu.Lock()
	if _, err := e.db.GetCluster(ctx, clusterID); err != nil {
		e.mu.Unlock()
		return db.Cluster{}, db.Cluster{}, err
	}
	arts, err := e.db.ListClusterArticles(ctx, clusterID)
	if err != nil {
		e.mu.Unlock()
		return db.Cluster{}, db.Cluster{}, err
	}

	memberByID := make(map[string]db.Article, len(arts))
	for _, a := range arts {
		memberByID[a.ID] = a
	}

	seen := make(map[string]struct{}, len(articleIDs))
	moveIDs := make([]string, 0, len(articleIDs))
	for _, aid := range articleIDs {
		aid = strings.TrimSpace(aid)
		if aid == "" {
			continue
		}
		if _, ok := memberByID[aid]; !ok {
			e.mu.Unlock()
			return db.Cluster{}, db.Cluster{}, fmt.Errorf("article %s does not belong to cluster %s", aid, clusterID)
		}
		if _, ok := seen[aid]; ok {
			continue
		}
		seen[aid] = struct{}{}
		moveIDs = append(moveIDs, aid)
	}
	if len(moveIDs) == 0 || len(moveIDs) >= len(arts) {
		e.mu.Unlock()
		return db.Cluster{}, db.Cluster{}, errors.New("split requires a non-empty proper subset of cluster articles")
	}

	newID := uuid.NewString()
	seed := memberByID[moveIDs[0]]
	if err := e.db.UpsertCluster(ctx, db.Cluster{
		ID:                newID,
		Headline:          seed.Headline,
		HeadlineOrigin:    "deterministic",
		HeadlineArticleID: &seed.ID,
		PrimaryCategory:   "general",
		EntitiesJSON:      "[]",
		KeywordsJSON:      "[]",
		FirstPublishedAt:  seed.PublishedAt,
		LastPublishedAt:   seed.PublishedAt,
	}); err != nil {
		e.mu.Unlock()
		return db.Cluster{}, db.Cluster{}, fmt.Errorf("create split cluster: %w", err)
	}

	for _, aid := range moveIDs {
		if err := e.db.SetArticleCluster(ctx, aid, newID); err != nil {
			e.mu.Unlock()
			return db.Cluster{}, db.Cluster{}, fmt.Errorf("move article %s: %w", aid, err)
		}
	}

	ratings, err := e.ResolveRatingsMap(ctx)
	if err != nil {
		e.mu.Unlock()
		return db.Cluster{}, db.Cluster{}, err
	}
	orig, err = e.recomputeClusterLocked(ctx, clusterID, ratings)
	if err != nil {
		e.mu.Unlock()
		return db.Cluster{}, db.Cluster{}, err
	}
	created, err = e.recomputeClusterLocked(ctx, newID, ratings)
	e.mu.Unlock()
	if err != nil {
		return db.Cluster{}, db.Cluster{}, err
	}

	e.emit("cluster.updated", orig)
	e.emit("cluster.updated", created)
	return orig, created, nil
}

// ResolveRatingsMap resolves effective outlet ratings across all sources using enabled
// rating packs ordered by priority DESC and the admin user's overrides.
func (e *Engine) ResolveRatingsMap(ctx context.Context) (map[string]adapter.ResolvedRating, error) {
	sources, err := e.db.ListSources(ctx)
	if err != nil {
		return nil, err
	}
	packRows, err := e.db.ListRatingPacks(ctx)
	if err != nil {
		return nil, err
	}
	manifests := make([]adapter.RatingPackManifest, 0, len(packRows))
	for _, row := range packRows {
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

	var overrides map[string]db.RatingOverride
	if strings.TrimSpace(e.adminUserID) != "" {
		overrides, err = e.db.ListRatingOverrides(ctx, e.adminUserID)
		if err != nil {
			return nil, err
		}
	}

	out := make(map[string]adapter.ResolvedRating, len(sources))
	for _, src := range sources {
		var ovPtr *db.RatingOverride
		if ov, ok := overrides[src.ID]; ok {
			ovCopy := ov
			ovPtr = &ovCopy
		}
		out[src.ID] = adapter.ResolveRating(src, manifests, ovPtr)
	}
	return out, nil
}

func (e *Engine) scoreFTSCandidates(inPub int64, inTokens, inEntities, inSlug []string, ftsCands []db.FTSCandidate) (string, float64) {
	var bestBM25 float64
	for _, fc := range ftsCands {
		if fc.Article.ClusterID == nil {
			continue
		}
		if fc.BM25 < bestBM25 {
			bestBM25 = fc.BM25
		}
	}

	bestByCluster := make(map[string]float64)
	for _, fc := range ftsCands {
		if fc.Article.ClusterID == nil {
			continue
		}
		cleanCandHeadline := StripPublisherSuffix(fc.Article.Headline)
		candLead := articleLead(fc.Article)
		candTokens := NormalizeTokens(cleanCandHeadline + " " + candLead)
		candEntities := parseStringSlice(fc.Article.EntitiesJSON)
		if len(candEntities) == 0 {
			candEntities = ExtractEntities(cleanCandHeadline, candLead)
		}
		candSlug := NormalizeTokens(fc.Article.URLSlugTokens)

		bm25Norm := 0.0
		if bestBM25 < 0 && fc.BM25 < 0 {
			bm25Norm = fc.BM25 / bestBM25
		}
		score := ScoreCandidate(inTokens, inEntities, inSlug, inPub, candTokens, candEntities, candSlug, fc.Article.PublishedAt, bm25Norm, e.opts.WindowDuration)
		cid := *fc.Article.ClusterID
		if score > bestByCluster[cid] {
			bestByCluster[cid] = score
		}
	}

	var bestClusterID string
	var bestScore float64
	for cid, score := range bestByCluster {
		if score > bestScore || (score == bestScore && (bestClusterID == "" || cid < bestClusterID)) {
			bestClusterID = cid
			bestScore = score
		}
	}
	return bestClusterID, bestScore
}

func (e *Engine) getOrComputeEmbeddingLocked(ctx context.Context, article db.Article, lead, modelID string) []float32 {
	if article.ContentSHA256 != "" {
		if vec, ok, err := e.db.GetEmbedding(ctx, article.ContentSHA256, modelID); err == nil && ok && len(vec) > 0 {
			return vec
		}
	}
	vec, err := e.mlClient.Embed(ctx, article.Headline+"\n"+lead)
	if err != nil || len(vec) == 0 {
		return nil
	}
	if article.ContentSHA256 != "" {
		_ = e.db.UpsertEmbedding(ctx, article.ContentSHA256, modelID, vec)
	}
	return vec
}

func (e *Engine) scoreSemanticCandidatesLocked(
	ctx context.Context,
	article db.Article,
	inVec []float32,
	modelID string,
	minPub, maxPub int64,
	allByID map[string]db.Article,
) (string, float64) {
	winEmbs, err := e.db.ListWindowEmbeddings(ctx, modelID, minPub, maxPub)
	if err != nil || len(winEmbs) == 0 {
		return "", 0
	}

	bestByCluster := make(map[string]float64)
	for candID, candVec := range winEmbs {
		if candID == article.ID {
			continue
		}
		cand, ok := allByID[candID]
		if !ok {
			fetched, fetchErr := e.db.GetArticle(ctx, candID)
			if fetchErr != nil {
				continue
			}
			cand = fetched
		}
		if cand.ClusterID == nil {
			continue
		}
		dtHours := math.Abs(float64(article.PublishedAt-cand.PublishedAt)) / 3600.0
		decay := 0.5 + 0.5*math.Exp(-dtHours/36.0)
		score := CosineSimilarity(inVec, candVec) * decay
		cid := *cand.ClusterID
		if score > bestByCluster[cid] {
			bestByCluster[cid] = score
		}
	}

	var bestClusterID string
	var bestScore float64
	for cid, score := range bestByCluster {
		if score > bestScore || (score == bestScore && (bestClusterID == "" || cid < bestClusterID)) {
			bestClusterID = cid
			bestScore = score
		}
	}
	return bestClusterID, bestScore
}

func (e *Engine) reparentClusterReprintsLocked(
	ctx context.Context,
	clusterID string,
	wireArticle db.Article,
	wireText string,
	wireSimHash int64,
	wireMinHash []byte,
	ratings map[string]adapter.ResolvedRating,
) error {
	arts, err := e.db.ListClusterArticles(ctx, clusterID)
	if err != nil {
		return err
	}

	reparent := make(map[string]bool)
	for _, ca := range arts {
		if ca.ID == wireArticle.ID {
			continue
		}
		caRating := ratingFor(ratings, ca)
		if caRating.IsWireService && ca.PublishedAt <= wireArticle.PublishedAt {
			continue
		}
		caText := articleText(ca)
		caSH, caMH := candidateFingerprints(ca, caText)
		if IsWireReprint(wireText, wireSimHash, wireMinHash, caText, caSH, caMH, e.opts.MaxSimHashHamming, e.opts.MinReprintSimilarity) {
			reparent[ca.ID] = true
		}
	}

	// Transitively re-parent articles whose wire_parent_article_id pointed to a re-parented newspaper.
	changed := true
	for changed {
		changed = false
		for _, ca := range arts {
			if ca.ID == wireArticle.ID || reparent[ca.ID] || ca.WireParentArticleID == nil {
				continue
			}
			if reparent[*ca.WireParentArticleID] {
				reparent[ca.ID] = true
				changed = true
			}
		}
	}

	parentID := wireArticle.ID
	for _, ca := range arts {
		if !reparent[ca.ID] {
			continue
		}
		cid := clusterID
		if err := e.db.UpdateArticleClusterMetadata(ctx, ca.ID, &cid, ca.EntitiesJSON, ca.SimHash, ca.MinHashBlob, true, &parentID); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) recomputeClusterLocked(ctx context.Context, clusterID string, ratings map[string]adapter.ResolvedRating) (db.Cluster, error) {
	existing, err := e.db.GetCluster(ctx, clusterID)
	if err != nil {
		return db.Cluster{}, err
	}
	arts, err := e.db.ListClusterArticles(ctx, clusterID)
	if err != nil {
		return db.Cluster{}, err
	}

	thresholds := BlindspotThresholds{MinSources: defaultMinBlindspotSrc, LowPct: 0.20, HighPct: 0.33}
	var mlHeadlinesEnabled bool
	if strings.TrimSpace(e.adminUserID) != "" {
		if prefs, prefErr := e.db.GetUserPreferences(ctx, e.adminUserID); prefErr == nil {
			thresholds = BlindspotThresholds{
				MinSources: prefs.BlindspotMinSources,
				LowPct:     prefs.BlindspotLowPct,
				HighPct:    prefs.BlindspotHighPct,
			}
			mlHeadlinesEnabled = prefs.MLHeadlinesEnabled
		} else {
			return db.Cluster{}, prefErr
		}
	}

	enriched := make([]EnrichedArticle, 0, len(arts))
	for _, a := range arts {
		enriched = append(enriched, EnrichedArticle{
			Article: a,
			Rating:  ratingFor(ratings, a),
		})
	}

	now := time.Now().UTC().Unix()
	analytics := ComputeAnalytics(enriched, thresholds, now)

	updated := db.Cluster{
		ID:                 clusterID,
		Headline:           analytics.Headline,
		HeadlineOrigin:     "deterministic",
		PrimaryCategory:    analytics.PrimaryCategory,
		EntitiesJSON:       marshalStringSlice(analytics.Entities),
		KeywordsJSON:       marshalStringSlice(analytics.Keywords),
		ArticleCount:       analytics.ArticleCount,
		CountedSourceCount: analytics.CountedSourceCount,
		WireReprintCount:   analytics.WireReprintCount,
		LeftCount:          analytics.LeftCount,
		LeanLeftCount:      analytics.LeanLeftCount,
		CenterCount:        analytics.CenterCount,
		LeanRightCount:     analytics.LeanRightCount,
		RightCount:         analytics.RightCount,
		UnknownCount:       analytics.UnknownCount,
		AvgFactuality:      analytics.AvgFactuality,
		BlindspotSide:      analytics.BlindspotSide,
		VelocityScore:      analytics.VelocityScore,
		TrendingScore:      analytics.TrendingScore,
		FirstPublishedAt:   analytics.FirstPublishedAt,
		LastPublishedAt:    analytics.LastPublishedAt,
		CreatedAt:          existing.CreatedAt,
	}
	if analytics.HeadlineArticleID != "" {
		hid := analytics.HeadlineArticleID
		updated.HeadlineArticleID = &hid
	}
	if existing.HeadlineOrigin == "manual" {
		updated.Headline = existing.Headline
		updated.HeadlineOrigin = existing.HeadlineOrigin
		updated.HeadlineArticleID = existing.HeadlineArticleID
	} else if e.mlClient != nil && e.mlClient.ChatModel() != "" && mlHeadlinesEnabled && analytics.CountedSourceCount >= 2 {
		headlines := collectDistinctNonReprintHeadlines(arts, maxSynthesisHeadlines)
		if len(headlines) > 0 {
			if synth, synthErr := e.mlClient.SynthesizeNeutralHeadline(ctx, headlines); synthErr == nil && synth != "" {
				updated.Headline = synth
				updated.HeadlineOrigin = "ml_synthesized"
			}
		}
	}
	if updated.Headline == "" {
		updated.Headline = existing.Headline
	}
	if updated.FirstPublishedAt == 0 {
		updated.FirstPublishedAt = existing.FirstPublishedAt
	}
	if updated.LastPublishedAt == 0 {
		updated.LastPublishedAt = existing.LastPublishedAt
	}

	if err := e.db.UpsertCluster(ctx, updated); err != nil {
		return db.Cluster{}, err
	}
	return e.db.GetCluster(ctx, clusterID)
}

func (e *Engine) emit(eventType string, payload any) {
	if e.onEvent != nil {
		e.onEvent(eventType, payload)
	}
}

func chooseWireParent(matches []db.Article, ratings map[string]adapter.ResolvedRating) db.Article {
	sorted := slices.Clone(matches)
	slices.SortFunc(sorted, func(a, b db.Article) int {
		aWire := ratingFor(ratings, a).IsWireService && !a.IsWireReprint
		bWire := ratingFor(ratings, b).IsWireService && !b.IsWireReprint
		if aWire != bWire {
			if aWire {
				return -1
			}
			return 1
		}
		if a.IsWireReprint != b.IsWireReprint {
			if !a.IsWireReprint {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(a.PublishedAt, b.PublishedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return sorted[0]
}

func ratingFor(ratings map[string]adapter.ResolvedRating, a db.Article) adapter.ResolvedRating {
	if r, ok := ratings[a.SourceID]; ok {
		return r
	}
	return adapter.ResolvedRating{
		SourceID:    a.SourceID,
		DisplayName: a.SourceName,
		Domain:      a.SourceDomain,
		Lean:        "unknown",
	}
}

func articleLead(a db.Article) string {
	if strings.TrimSpace(a.LeadText) != "" {
		return a.LeadText
	}
	if a.BodyText != nil {
		return *a.BodyText
	}
	return ""
}

func articleText(a db.Article) string {
	headline := StripWireDateline(StripPublisherSuffix(a.Headline))
	if a.BodyText != nil && strings.TrimSpace(*a.BodyText) != "" {
		return headline + "\n" + StripWireDateline(*a.BodyText)
	}
	return headline + "\n" + StripWireDateline(a.LeadText)
}

func candidateFingerprints(a db.Article, text string) (int64, []byte) {
	sh := ComputeSimHash(text)
	if a.SimHash != nil {
		sh = *a.SimHash
	}
	mh := a.MinHashBlob
	if len(mh) == 0 {
		mh = ComputeMinHash(text, defaultMinHashCount)
	}
	return sh, mh
}
