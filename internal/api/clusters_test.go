package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/newspaparr/newspaparr/adapters"
	"github.com/newspaparr/newspaparr/internal/adapter"
	"github.com/newspaparr/newspaparr/internal/cluster"
	"github.com/newspaparr/newspaparr/internal/db"
)

func newClusterTestServer(t *testing.T) (*Server, *db.DB, *cluster.Engine) {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "clusters.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })

	adminID, err := d.EnsureDefaultAdmin(ctx, "admin", nil)
	if err != nil {
		t.Fatalf("EnsureDefaultAdmin: %v", err)
	}
	reg, _ := adapter.LoadRegistry(adapters.FS, "")
	broker := NewBroker()
	eng := cluster.NewEngine(d, adminID, cluster.DefaultOptions(), broker.Publish)

	srv := NewServer(Config{
		DB:                d,
		AdminUserID:       adminID,
		BuiltinAdaptersFS: adapters.FS,
		Registry:          reg,
		ClusterEngine:     eng,
		Broker:            broker,
	})
	return srv, d, eng
}

func TestClustersAndSettingsAPI(t *testing.T) {
	ctx := context.Background()
	srv, d, eng := newClusterTestServer(t)

	fact := 0.9
	sAP, _ := d.UpsertSource(ctx, db.Source{ID: "apnews.com", DisplayName: "Associated Press", Domain: "apnews.com", IsWireService: true, DefaultLean: "center", DefaultFactuality: &fact})
	sLeft, _ := d.UpsertSource(ctx, db.Source{ID: "left.example", DisplayName: "Left Daily", Domain: "left.example", DefaultLean: "left", DefaultFactuality: &fact})
	sRight1, _ := d.UpsertSource(ctx, db.Source{ID: "r1.example", DisplayName: "Right One", Domain: "r1.example", DefaultLean: "right", DefaultFactuality: &fact})
	sRight2, _ := d.UpsertSource(ctx, db.Source{ID: "r2.example", DisplayName: "Right Two", Domain: "r2.example", DefaultLean: "lean_right", DefaultFactuality: &fact})
	sCenter, _ := d.UpsertSource(ctx, db.Source{ID: "c1.example", DisplayName: "Center Dispatch", Domain: "c1.example", DefaultLean: "center", DefaultFactuality: &fact})

	now := time.Now().UTC().Unix()
	wireBody := "WASHINGTON (AP) — The Federal Reserve held its benchmark interest rate steady on Wednesday while signaling caution on inflation across major U.S. markets."

	// Insert unclustered articles first to verify POST /api/v1/clusters/recompute.
	_, _ = d.InsertArticleIfNew(ctx, db.Article{
		ID: "a-ap", SourceID: sAP.ID, CanonicalURL: "https://apnews.com/fed-rates",
		URLSlugTokens: "federal reserve interest rate steady",
		Headline:      "Federal Reserve Holds Benchmark Interest Rate Steady",
		LeadText:      wireBody, CategoriesJSON: `["business"]`, ContentSHA256: "h1", PublishedAt: now - 1000,
	})
	_, _ = d.InsertArticleIfNew(ctx, db.Article{
		ID: "a-reprint", SourceID: sLeft.ID, CanonicalURL: "https://left.example/ap-fed-rates",
		URLSlugTokens: "federal reserve interest rate steady",
		Headline:      "Federal Reserve Holds Benchmark Interest Rate Steady",
		LeadText:      wireBody, CategoriesJSON: `["business"]`, ContentSHA256: "h2", PublishedAt: now - 900,
	})
	_, _ = d.InsertArticleIfNew(ctx, db.Article{
		ID: "a-r1", SourceID: sRight1.ID, CanonicalURL: "https://r1.example/fed-holds",
		URLSlugTokens: "federal reserve benchmark rate inflation",
		Headline:      "Federal Reserve Keeps Rates High Amid Inflation Concerns",
		LeadText:      "The Federal Reserve held its benchmark interest rate steady citing persistent inflation pressures.",
		CategoriesJSON: `["business"]`, ContentSHA256: "h3", PublishedAt: now - 800,
	})
	_, _ = d.InsertArticleIfNew(ctx, db.Article{
		ID: "a-r2", SourceID: sRight2.ID, CanonicalURL: "https://r2.example/fed-caution",
		URLSlugTokens: "federal reserve benchmark interest rate",
		Headline:      "Federal Reserve Signals Caution as Benchmark Interest Rate Holds",
		LeadText:      "Markets watched the Federal Reserve after benchmark interest rates stayed steady amid inflation.",
		CategoriesJSON: `["business"]`, ContentSHA256: "h4", PublishedAt: now - 700,
	})
	_, _ = d.InsertArticleIfNew(ctx, db.Article{
		ID: "a-other", SourceID: sCenter.ID, CanonicalURL: "https://c1.example/mars-rover",
		URLSlugTokens: "nasa mars rover discovers minerals",
		Headline:      "NASA Mars Rover Discovers Ancient Clay Minerals",
		LeadText:      "Planetary scientists analyzed core samples gathered in Jezero Crater.",
		CategoriesJSON: `["science"]`, ContentSHA256: "h5", PublishedAt: now - 500,
	})

	// Recompute clusters all 5 articles.
	req := httptest.NewRequest("POST", "/api/v1/clusters/recompute", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"clustered":5`) {
		t.Fatalf("recompute unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// List clusters: expect 2 clusters (Fed story + Mars story).
	req = httptest.NewRequest("GET", "/api/v1/clusters?sort=sources", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list clusters status = %d", rec.Code)
	}
	var list []clusterSummaryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("unmarshal clusters: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 clusters, got %d: %+v", len(list), list)
	}
	fedCluster := list[0]
	marsCluster := list[1]
	if fedCluster.WireReprintCount != 1 {
		t.Fatalf("expected 1 wire reprint on Fed cluster, got %d", fedCluster.WireReprintCount)
	}
	if fedCluster.CountedSourceCount != 3 {
		t.Fatalf("expected 3 counted sources (AP wire + r1 + r2), got %d", fedCluster.CountedSourceCount)
	}

	// Lower Blindspot min_sources via PATCH /api/v1/settings -> Fed cluster (0 left, 1 center, 2 right) becomes Left Blindspot.
	req = httptest.NewRequest("PATCH", "/api/v1/settings", strings.NewReader(`{"blindspot_min_sources":3,"blindspot_low_pct":0.20,"blindspot_high_pct":0.33}`))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch settings status = %d body = %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest("GET", "/api/v1/clusters?blindspot=left", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	var bsList []clusterSummaryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &bsList); err != nil || len(bsList) != 1 || bsList[0].ID != fedCluster.ID {
		t.Fatalf("expected Fed cluster in left blindspot filter, got %+v err=%v", bsList, err)
	}

	// Cluster detail separates buckets and wire_reprints.
	req = httptest.NewRequest("GET", "/api/v1/clusters/"+fedCluster.ID, nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("get cluster status = %d", rec.Code)
	}
	var detail clusterDetailResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("unmarshal detail: %v", err)
	}
	if len(detail.WireReprints) != 1 || detail.WireReprints[0].ID != "a-reprint" {
		t.Fatalf("expected a-reprint in wire_reprints, got %+v", detail.WireReprints)
	}
	if len(detail.Buckets.Center) != 1 || len(detail.Buckets.Right) != 1 || len(detail.Buckets.LeanRight) != 1 {
		t.Fatalf("unexpected bucket counts: %+v", detail.Buckets)
	}

	// Split out a-r2 from Fed cluster.
	req = httptest.NewRequest("POST", fmt.Sprintf("/api/v1/clusters/%s/split", fedCluster.ID), strings.NewReader(`{"article_ids":["a-r2"]}`))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("split status = %d body = %s", rec.Code, rec.Body.String())
	}
	var splitResp map[string]clusterSummaryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &splitResp); err != nil {
		t.Fatalf("unmarshal split: %v", err)
	}
	if splitResp["created"].ArticleCount != 1 {
		t.Fatalf("expected split created article_count=1, got %d", splitResp["created"].ArticleCount)
	}

	// Merge split cluster back into Fed cluster (and leave marsCluster alone).
	mergeBody := fmt.Sprintf(`{"target_cluster_id":%q,"source_cluster_ids":[%q]}`, fedCluster.ID, splitResp["created"].ID)
	req = httptest.NewRequest("POST", "/api/v1/clusters/merge", strings.NewReader(mergeBody))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("merge status = %d body = %s", rec.Code, rec.Body.String())
	}

	_ = eng
	// Verify GET /api/v1/settings returns persisted thresholds.
	req = httptest.NewRequest("GET", "/api/v1/settings", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"blindspot_min_sources":3`) {
		t.Fatalf("get settings unexpected: %d %s", rec.Code, rec.Body.String())
	}
	_ = marsCluster
}
