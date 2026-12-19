package cluster

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/newspaparr/newspaparr/internal/db"
)

func TestCosineSimilarity(t *testing.T) {
	cases := []struct {
		name string
		a, b []float32
		want float64
	}{
		{"identical", []float32{1, 2, 3}, []float32{1, 2, 3}, 1.0},
		{"scaled", []float32{1, 0, 0}, []float32{5, 0, 0}, 1.0},
		{"orthogonal", []float32{1, 0}, []float32{0, 1}, 0.0},
		{"opposite", []float32{1, 0}, []float32{-1, 0}, -1.0},
		{"mismatched", []float32{1, 2}, []float32{1, 2, 3}, 0.0},
		{"empty", nil, nil, 0.0},
		{"zero_norm", []float32{0, 0}, []float32{1, 2}, 0.0},
	}
	for _, tc := range cases {
		got := CosineSimilarity(tc.a, tc.b)
		if math.Abs(got-tc.want) > 1e-6 {
			t.Errorf("%s: CosineSimilarity = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestSanitizeSynthesizedHeadline(t *testing.T) {
	got := sanitizeSynthesizedHeadline("  \"Central bank\n\tholds benchmark rate\"\n")
	if got != "Central bank holds benchmark rate" {
		t.Fatalf("sanitizeSynthesizedHeadline = %q", got)
	}
	long := "\"" + strings.Repeat("é", 220) + "\""
	capped := sanitizeSynthesizedHeadline(long)
	if n := utf8.RuneCountInString(capped); n != 180 {
		t.Fatalf("capped rune length = %d, want 180", n)
	}
}

func TestEmbeddingCachingAndAuthHeader(t *testing.T) {
	ctx := context.Background()
	d, adminID := openClusterTestDB(t)

	var embedCalls atomic.Int32
	var gotAuth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		embedCalls.Add(1)
		gotAuth.Store(r.Header.Get("Authorization"))
		var req embeddingsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Model != "test-embed-v1" {
			http.Error(w, "unexpected model", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"embedding": []float32{0.6, 0.8, 0.0}},
			},
		})
	}))
	defer srv.Close()

	eng := NewEngine(d, adminID, DefaultOptions(), nil)
	eng.SetMLClient(NewMLClient(MLConfig{
		Endpoint:   srv.URL + "/v1",
		EmbedModel: "test-embed-v1",
		APIKey:     "secret-token",
	}, srv.Client()))

	src1, err := d.UpsertSource(ctx, db.Source{ID: "src-1", DisplayName: "One", Domain: "one.example", DefaultLean: "center"})
	if err != nil {
		t.Fatalf("UpsertSource src-1: %v", err)
	}
	src2, err := d.UpsertSource(ctx, db.Source{ID: "src-2", DisplayName: "Two", Domain: "two.example", DefaultLean: "left"})
	if err != nil {
		t.Fatalf("UpsertSource src-2: %v", err)
	}

	now := time.Now().UTC().Unix()
	a1 := db.Article{
		ID:            "cache-a1",
		SourceID:      src1.ID,
		CanonicalURL:  "https://one.example/a1",
		Headline:      "Alpha summit concludes in Zurich",
		LeadText:      "Delegates signed a trade accord.",
		ContentSHA256: "shared-sha-256",
		PublishedAt:   now - 600,
	}
	a2 := db.Article{
		ID:            "cache-a2",
		SourceID:      src2.ID,
		CanonicalURL:  "https://two.example/a2",
		Headline:      "Beta conference wraps up in Oslo",
		LeadText:      "Participants reviewed maritime policy.",
		ContentSHA256: "shared-sha-256",
		PublishedAt:   now - 300,
	}
	if _, err := d.InsertArticleIfNew(ctx, a1); err != nil {
		t.Fatalf("InsertArticleIfNew a1: %v", err)
	}
	if _, err := d.InsertArticleIfNew(ctx, a2); err != nil {
		t.Fatalf("InsertArticleIfNew a2: %v", err)
	}

	if _, err := eng.ClusterArticle(ctx, a1); err != nil {
		t.Fatalf("ClusterArticle a1: %v", err)
	}
	if _, err := eng.ClusterArticle(ctx, a2); err != nil {
		t.Fatalf("ClusterArticle a2: %v", err)
	}

	if got := embedCalls.Load(); got != 1 {
		t.Fatalf("embeddings HTTP calls = %d, want 1 (second should hit SQLite cache)", got)
	}
	if auth, _ := gotAuth.Load().(string); auth != "Bearer secret-token" {
		t.Fatalf("Authorization header = %q, want %q", auth, "Bearer secret-token")
	}
}

func TestSemanticClusteringLexicallyDisjointHeadlines(t *testing.T) {
	ctx := context.Background()
	d, adminID := openClusterTestDB(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			http.NotFound(w, r)
			return
		}
		var req embeddingsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// Return nearly identical vectors for the two lexically disjoint stories, orthogonal for unrelated.
		var vec []float32
		switch {
		case strings.Contains(req.Input, "Federal Reserve"):
			vec = []float32{0.99, 0.14, 0.0}
		case strings.Contains(req.Input, "monetary policymakers"):
			vec = []float32{0.98, 0.19, 0.0}
		default:
			vec = []float32{0.0, 0.0, 1.0}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"embedding": vec}},
		})
	}))
	defer srv.Close()

	eng := NewEngine(d, adminID, DefaultOptions(), nil)
	eng.SetMLClient(NewMLClient(MLConfig{
		Endpoint:   srv.URL + "/v1",
		EmbedModel: "embed-semantic",
	}, srv.Client()))

	s1, _ := d.UpsertSource(ctx, db.Source{ID: "s1", DisplayName: "Outlet One", Domain: "o1.example", DefaultLean: "center"})
	s2, _ := d.UpsertSource(ctx, db.Source{ID: "s2", DisplayName: "Outlet Two", Domain: "o2.example", DefaultLean: "lean_right"})
	s3, _ := d.UpsertSource(ctx, db.Source{ID: "s3", DisplayName: "Outlet Three", Domain: "o3.example", DefaultLean: "left"})

	now := time.Now().UTC().Unix()
	a1 := db.Article{
		ID:            "sem-1",
		SourceID:      s1.ID,
		CanonicalURL:  "https://o1.example/fed",
		Headline:      "Federal Reserve pauses interest rate hikes",
		LeadText:      "Central bank keeps benchmark borrowing costs steady.",
		ContentSHA256: "sem-sha-1",
		PublishedAt:   now - 3600,
	}
	a2 := db.Article{
		ID:            "sem-2",
		SourceID:      s2.ID,
		CanonicalURL:  "https://o2.example/money",
		Headline:      "US monetary policymakers freeze credit tightening",
		LeadText:      "Officials pause further adjustments after inflation eases.",
		ContentSHA256: "sem-sha-2",
		PublishedAt:   now - 1800,
	}
	a3 := db.Article{
		ID:            "sem-3",
		SourceID:      s3.ID,
		CanonicalURL:  "https://o3.example/tennis",
		Headline:      "Local teenager captures regional clay court trophy",
		LeadText:      "Final match lasted three grueling sets.",
		ContentSHA256: "sem-sha-3",
		PublishedAt:   now - 1200,
	}
	for _, a := range []db.Article{a1, a2, a3} {
		if _, err := d.InsertArticleIfNew(ctx, a); err != nil {
			t.Fatalf("InsertArticleIfNew %s: %v", a.ID, err)
		}
	}

	c1, err := eng.ClusterArticle(ctx, a1)
	if err != nil {
		t.Fatalf("ClusterArticle a1: %v", err)
	}
	c2, err := eng.ClusterArticle(ctx, a2)
	if err != nil {
		t.Fatalf("ClusterArticle a2: %v", err)
	}
	c3, err := eng.ClusterArticle(ctx, a3)
	if err != nil {
		t.Fatalf("ClusterArticle a3: %v", err)
	}

	if c1.ID != c2.ID {
		t.Fatalf("expected lexically disjoint semantic pair to share cluster: c1=%s c2=%s", c1.ID, c2.ID)
	}
	if c2.CountedSourceCount != 2 {
		t.Fatalf("CountedSourceCount = %d, want 2", c2.CountedSourceCount)
	}
	if c3.ID == c1.ID {
		t.Fatalf("unrelated article joined semantic cluster %s", c1.ID)
	}
}

func TestSidecarHTTP500FallsBackToZeroML(t *testing.T) {
	ctx := context.Background()
	d, adminID := openClusterTestDB(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "sidecar unavailable", http.StatusInternalServerError)
	}))
	defer srv.Close()

	_, err := d.UpdateUserPreferences(ctx, db.UserPreferences{
		UserID:              adminID,
		BlindspotMinSources: 5,
		BlindspotLowPct:     0.20,
		BlindspotHighPct:    0.33,
		MLHeadlinesEnabled:  true,
	})
	if err != nil {
		t.Fatalf("UpdateUserPreferences: %v", err)
	}

	eng := NewEngine(d, adminID, DefaultOptions(), nil)
	eng.SetMLClient(NewMLClient(MLConfig{
		Endpoint:   srv.URL + "/v1",
		EmbedModel: "embed-down",
		ChatModel:  "chat-down",
	}, srv.Client()))

	s1, _ := d.UpsertSource(ctx, db.Source{ID: "fb-1", DisplayName: "Fallback One", Domain: "fb1.example", DefaultLean: "center"})
	s2, _ := d.UpsertSource(ctx, db.Source{ID: "fb-2", DisplayName: "Fallback Two", Domain: "fb2.example", DefaultLean: "lean_left"})

	now := time.Now().UTC().Unix()
	a1 := db.Article{
		ID:            "fb-a1",
		SourceID:      s1.ID,
		CanonicalURL:  "https://fb1.example/budget",
		URLSlugTokens: "senate budget accord",
		Headline:      "Senate approves bipartisan budget accord",
		LeadText:      "Lawmakers passed the Senate bipartisan budget accord late Thursday.",
		ContentSHA256: "fb-sha-1",
		PublishedAt:   now - 600,
	}
	a2 := db.Article{
		ID:            "fb-a2",
		SourceID:      s2.ID,
		CanonicalURL:  "https://fb2.example/budget",
		URLSlugTokens: "senate budget accord",
		Headline:      "Senate passes bipartisan budget accord overnight",
		LeadText:      "A divided Senate approved the bipartisan budget accord after debate.",
		ContentSHA256: "fb-sha-2",
		PublishedAt:   now - 300,
	}
	for _, a := range []db.Article{a1, a2} {
		if _, err := d.InsertArticleIfNew(ctx, a); err != nil {
			t.Fatalf("InsertArticleIfNew %s: %v", a.ID, err)
		}
	}

	c1, err := eng.ClusterArticle(ctx, a1)
	if err != nil {
		t.Fatalf("ClusterArticle a1 failed on 500: %v", err)
	}
	c2, err := eng.ClusterArticle(ctx, a2)
	if err != nil {
		t.Fatalf("ClusterArticle a2 failed on 500: %v", err)
	}
	if c1.ID != c2.ID {
		t.Fatalf("expected Zero-ML lexical clustering to join a1 and a2: c1=%s c2=%s", c1.ID, c2.ID)
	}
	if c2.HeadlineOrigin != "deterministic" {
		t.Fatalf("HeadlineOrigin = %q, want deterministic", c2.HeadlineOrigin)
	}
}

func TestOptInMLSynthesizedHeadline(t *testing.T) {
	ctx := context.Background()
	d, adminID := openClusterTestDB(t)

	var chatCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			chatCalls.Add(1)
			var req chatCompletionsRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if req.Model != "neutral-chat" || len(req.Messages) != 2 || req.MaxTokens != 64 {
				http.Error(w, "unexpected chat request", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"message": map[string]any{"role": "assistant", "content": "\"Senate approves annual defense spending bill\"\n"}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	eng := NewEngine(d, adminID, DefaultOptions(), nil)
	eng.SetMLClient(NewMLClient(MLConfig{
		Endpoint:  srv.URL + "/v1",
		ChatModel: "neutral-chat",
	}, srv.Client()))

	s1, _ := d.UpsertSource(ctx, db.Source{ID: "mlh-1", DisplayName: "Source One", Domain: "mlh1.example", DefaultLean: "center"})
	s2, _ := d.UpsertSource(ctx, db.Source{ID: "mlh-2", DisplayName: "Source Two", Domain: "mlh2.example", DefaultLean: "right"})

	now := time.Now().UTC().Unix()
	a1 := db.Article{
		ID:            "mlh-a1",
		SourceID:      s1.ID,
		CanonicalURL:  "https://mlh1.example/defense",
		URLSlugTokens: "senate defense spending bill",
		Headline:      "Senate passes annual defense spending bill",
		LeadText:      "Pentagon budget clears upper chamber with broad support.",
		ContentSHA256: "mlh-sha-1",
		PublishedAt:   now - 600,
	}
	a2 := db.Article{
		ID:            "mlh-a2",
		SourceID:      s2.ID,
		CanonicalURL:  "https://mlh2.example/defense",
		URLSlugTokens: "senate defense spending bill",
		Headline:      "Lawmakers approve sweeping annual defense spending bill",
		LeadText:      "Upper chamber votes to fund Pentagon defense spending bill.",
		ContentSHA256: "mlh-sha-2",
		PublishedAt:   now - 300,
	}
	for _, a := range []db.Article{a1, a2} {
		if _, err := d.InsertArticleIfNew(ctx, a); err != nil {
			t.Fatalf("InsertArticleIfNew %s: %v", a.ID, err)
		}
	}

	// Default MLHeadlinesEnabled=false must not call chat endpoint.
	if _, err := eng.ClusterArticle(ctx, a1); err != nil {
		t.Fatalf("ClusterArticle a1: %v", err)
	}
	cOff, err := eng.ClusterArticle(ctx, a2)
	if err != nil {
		t.Fatalf("ClusterArticle a2: %v", err)
	}
	if chatCalls.Load() != 0 || cOff.HeadlineOrigin != "deterministic" {
		t.Fatalf("expected no ML headline call when disabled: calls=%d origin=%q", chatCalls.Load(), cOff.HeadlineOrigin)
	}

	// Enable MLHeadlinesEnabled=true and recompute.
	if _, err := d.UpdateUserPreferences(ctx, db.UserPreferences{
		UserID:              adminID,
		BlindspotMinSources: 5,
		BlindspotLowPct:     0.20,
		BlindspotHighPct:    0.33,
		MLHeadlinesEnabled:  true,
	}); err != nil {
		t.Fatalf("UpdateUserPreferences: %v", err)
	}

	cOn, err := eng.RecomputeCluster(ctx, cOff.ID)
	if err != nil {
		t.Fatalf("RecomputeCluster: %v", err)
	}
	if chatCalls.Load() != 1 {
		t.Fatalf("chatCalls = %d, want 1", chatCalls.Load())
	}
	if cOn.HeadlineOrigin != "ml_synthesized" {
		t.Fatalf("HeadlineOrigin = %q, want ml_synthesized", cOn.HeadlineOrigin)
	}
	if cOn.Headline != "Senate approves annual defense spending bill" {
		t.Fatalf("Headline = %q, want stripped synthesized headline", cOn.Headline)
	}

	// Manual headlines must not be overwritten.
	cManual := cOn
	cManual.Headline = "Editor curated headline"
	cManual.HeadlineOrigin = "manual"
	if err := d.UpsertCluster(ctx, cManual); err != nil {
		t.Fatalf("UpsertCluster manual: %v", err)
	}
	cAfterManual, err := eng.RecomputeCluster(ctx, cOn.ID)
	if err != nil {
		t.Fatalf("RecomputeCluster manual: %v", err)
	}
	if chatCalls.Load() != 1 || cAfterManual.HeadlineOrigin != "manual" || cAfterManual.Headline != "Editor curated headline" {
		t.Fatalf("manual headline overwritten: calls=%d origin=%q headline=%q", chatCalls.Load(), cAfterManual.HeadlineOrigin, cAfterManual.Headline)
	}
}
