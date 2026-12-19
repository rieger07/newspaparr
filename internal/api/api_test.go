package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/newspaparr/newspaparr/adapters"
	"github.com/newspaparr/newspaparr/internal/adapter"
	"github.com/newspaparr/newspaparr/internal/db"
	"github.com/newspaparr/newspaparr/internal/ingest"
)

func newTestServer(t *testing.T) (*Server, *db.DB) {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatalf("db.Open error: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })

	adminID, err := d.EnsureDefaultAdmin(ctx, "admin", nil)
	if err != nil {
		t.Fatalf("EnsureDefaultAdmin error: %v", err)
	}
	reg, err := adapter.LoadRegistry(adapters.FS, "")
	if err != nil {
		t.Fatalf("LoadRegistry error: %v", err)
	}
	spa := fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte(`<!doctype html><html><body><div id="root"></div></body></html>`)},
	}

	srv := NewServer(Config{
		DB:                d,
		AdminUserID:       adminID,
		BuiltinAdaptersFS: adapters.FS,
		Registry:          reg,
		Fetcher:           ingest.NewFetcher(d, nil, nil, "test-agent"),
		Broker:            NewBroker(),
		SPAFS:             spa,
	})
	if err := srv.SyncAdapterSources(ctx); err != nil {
		t.Fatalf("SyncAdapterSources error: %v", err)
	}
	return srv, d
}

func TestAPIEndpointsAndSPA(t *testing.T) {
	srv, d := newTestServer(t)

	// Health
	req := httptest.NewRequest("GET", "/api/v1/health", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("health status = %d body = %s", rec.Code, rec.Body.String())
	}

	// Embedded SPA root
	req = httptest.NewRequest("GET", "/", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<div id="root">`) {
		t.Fatalf("SPA root unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// Adapters
	req = httptest.NewRequest("GET", "/api/v1/adapters", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"nyt"`) {
		t.Fatalf("adapters unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// Sources + Override
	req = httptest.NewRequest("PUT", "/api/v1/sources/nytimes.com/override", strings.NewReader(`{"lean":"lean_left","factuality":0.9}`))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"user_override"`) {
		t.Fatalf("override PUT unexpected: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest("DELETE", "/api/v1/sources/nytimes.com/override", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("override DELETE status = %d", rec.Code)
	}

	// Feeds CRUD
	req = httptest.NewRequest("POST", "/api/v1/feeds", strings.NewReader(`{"name":"Example Feed","url":"https://example.org/rss.xml","category":"tech"}`))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create feed status = %d body = %s", rec.Code, rec.Body.String())
	}
	var created db.Feed
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal feed: %v", err)
	}

	req = httptest.NewRequest("PATCH", "/api/v1/feeds/"+created.ID, strings.NewReader(`{"enabled":false}`))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Fatalf("patch feed unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// OPML Import & Export
	opml := `<?xml version="1.0"?><opml version="2.0"><head><title>Test</title></head><body><outline text="World"><outline text="Sample" xmlUrl="https://sample.example/feed.xml"/></outline></body></opml>`
	req = httptest.NewRequest("POST", "/api/v1/feeds/opml/import", strings.NewReader(opml))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"imported":1`) {
		t.Fatalf("opml import unexpected: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest("GET", "/api/v1/feeds/opml/export", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "sample.example/feed.xml") {
		t.Fatalf("opml export unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// Rating packs import / patch / delete
	packJSON := `{"schema_version":1,"pack_id":"test-pack","name":"Test Pack","version":"1.0","priority":20,"sources":[{"domain":"example.org","lean":"center"}]}`
	req = httptest.NewRequest("POST", "/api/v1/rating-packs/import", strings.NewReader(packJSON))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"entry_count":1`) {
		t.Fatalf("pack import unexpected: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest("PATCH", "/api/v1/rating-packs/test-pack", strings.NewReader(`{"priority":50,"enabled":false}`))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"priority":50`) {
		t.Fatalf("pack patch unexpected: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest("DELETE", "/api/v1/rating-packs/test-pack", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("pack delete status = %d", rec.Code)
	}

	// Articles FTS search
	_, err := d.InsertArticleIfNew(context.Background(), db.Article{
		SourceID:      "nytimes.com",
		CanonicalURL:  "https://nytimes.com/test-story",
		Headline:      "Quantum Chips Reach Milestone",
		LeadText:      "Researchers demonstrated lower error rates.",
		ContentSHA256: "abc",
		PublishedAt:   time.Now().UTC().Unix(),
	})
	if err != nil {
		t.Fatalf("insert article: %v", err)
	}
	req = httptest.NewRequest("GET", "/api/v1/articles?q=quantum", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Quantum Chips") {
		t.Fatalf("articles search unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// Delete created feed
	req = httptest.NewRequest("DELETE", "/api/v1/feeds/"+created.ID, nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete feed status = %d", rec.Code)
	}
}

func TestSSEEventDelivery(t *testing.T) {
	srv, _ := newTestServer(t)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/v1/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("SSE request error: %v", err)
	}
	defer resp.Body.Close()

	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("unexpected content-type: %q", ct)
	}

	// Publish after brief pause so subscription is active.
	go func() {
		time.Sleep(50 * time.Millisecond)
		srv.broker.Publish("feed.polled", map[string]int{"items_inserted": 2})
	}()

	buf := make([]byte, 512)
	var out bytes.Buffer
	for !strings.Contains(out.String(), "event: feed.polled") {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			out.Write(buf[:n])
		}
		if err != nil {
			t.Fatalf("did not receive SSE event before error: %v (got %q)", err, out.String())
		}
	}
}
