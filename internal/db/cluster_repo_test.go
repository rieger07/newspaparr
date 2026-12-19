package db

import (
	"context"
	"testing"
	"time"
)

func TestClusterRepoAndFTSOrWindow(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	adminID, err := d.EnsureDefaultAdmin(ctx, "admin", nil)
	if err != nil {
		t.Fatalf("EnsureDefaultAdmin: %v", err)
	}
	prefs, err := d.GetUserPreferences(ctx, adminID)
	if err != nil || prefs.BlindspotMinSources != 5 {
		t.Fatalf("GetUserPreferences unexpected: %+v err=%v", prefs, err)
	}
	prefs.BlindspotMinSources = 3
	prefs.BlindspotLowPct = 0.15
	prefs.BlindspotHighPct = 0.40
	prefs.MinFactuality = 0.6
	updatedPrefs, err := d.UpdateUserPreferences(ctx, prefs)
	if err != nil || updatedPrefs.BlindspotMinSources != 3 {
		t.Fatalf("UpdateUserPreferences unexpected: %+v err=%v", updatedPrefs, err)
	}

	s1, err := d.UpsertSource(ctx, Source{DisplayName: "Source One", Domain: "one.example", DefaultLean: "center"})
	if err != nil {
		t.Fatalf("UpsertSource s1: %v", err)
	}
	s2, err := d.UpsertSource(ctx, Source{DisplayName: "Source Two", Domain: "two.example", DefaultLean: "left"})
	if err != nil {
		t.Fatalf("UpsertSource s2: %v", err)
	}

	now := time.Now().UTC().Unix()
	avgFact := 0.85
	bsLeft := "left"
	if err := d.UpsertCluster(ctx, Cluster{
		ID:                 "c1",
		Headline:           "Trade Talks Resume",
		PrimaryCategory:    "world",
		ArticleCount:       2,
		CountedSourceCount: 2,
		LeftCount:          1,
		RightCount:         1,
		AvgFactuality:      &avgFact,
		BlindspotSide:      &bsLeft,
		TrendingScore:      9.5,
		FirstPublishedAt:   now - 3600,
		LastPublishedAt:    now - 600,
	}); err != nil {
		t.Fatalf("UpsertCluster c1: %v", err)
	}
	if err := d.UpsertCluster(ctx, Cluster{
		ID:                 "c2",
		Headline:           "Local Transit Upgrade",
		PrimaryCategory:    "local",
		ArticleCount:       1,
		CountedSourceCount: 1,
		CenterCount:        1,
		TrendingScore:      2.0,
		FirstPublishedAt:   now - 1000,
		LastPublishedAt:    now - 300,
	}); err != nil {
		t.Fatalf("UpsertCluster c2: %v", err)
	}

	c1ID := "c1"
	c2ID := "c2"
	_, _ = d.InsertArticleIfNew(ctx, Article{
		ID:            "a1",
		SourceID:      s1.ID,
		ClusterID:     &c1ID,
		CanonicalURL:  "https://one.example/trade",
		Headline:      "Tariff Negotiations Restart in Geneva",
		LeadText:      "Envoys discussed supply chains.",
		ContentSHA256: "h1",
		PublishedAt:   now - 3600,
	})
	_, _ = d.InsertArticleIfNew(ctx, Article{
		ID:            "a2",
		SourceID:      s2.ID,
		ClusterID:     &c2ID,
		CanonicalURL:  "https://two.example/transit",
		Headline:      "Subway Line Adds Evening Trains",
		LeadText:      "Commuters gain faster service.",
		ContentSHA256: "h2",
		PublishedAt:   now - 300,
	})

	// OR query must recall a1 even though "nonexistent" does not appear.
	cands, err := d.SearchFTSCandidatesInWindow(ctx, []string{"geneva", "nonexistent-term"}, now-7200, now+7200, "a-new", 10)
	if err != nil {
		t.Fatalf("SearchFTSCandidatesInWindow: %v", err)
	}
	if len(cands) != 1 || cands[0].Article.ID != "a1" {
		t.Fatalf("unexpected FTS OR candidates: %+v", cands)
	}

	// Faceted cluster filter.
	minFact := 0.8
	listed, err := d.ListClusters(ctx, ClusterFilter{
		Category:      "world",
		BlindspotMode: "left",
		LeanBucket:    "left",
		MinFactuality: &minFact,
		SourceID:      s1.ID,
		Query:         "Geneva",
		Sort:          "trending",
	})
	if err != nil || len(listed) != 1 || listed[0].ID != "c1" {
		t.Fatalf("ListClusters filtered unexpected: %+v err=%v", listed, err)
	}

	names, err := d.ListClusterSourceNames(ctx, []string{"c1", "c2"})
	if err != nil || len(names["c1"]) != 1 || names["c1"][0] != "Source One" {
		t.Fatalf("ListClusterSourceNames unexpected: %+v err=%v", names, err)
	}

	// Reassign and delete c2.
	if err := d.ReassignClusterArticles(ctx, "c2", "c1"); err != nil {
		t.Fatalf("ReassignClusterArticles: %v", err)
	}
	if err := d.DeleteCluster(ctx, "c2"); err != nil {
		t.Fatalf("DeleteCluster: %v", err)
	}
	c1Arts, err := d.ListClusterArticles(ctx, "c1")
	if err != nil || len(c1Arts) != 2 {
		t.Fatalf("expected 2 articles in c1 after reassign, got %d err=%v", len(c1Arts), err)
	}

	// UpdateArticleClusterMetadata persists simhash, minhash, and wire parent.
	sh := int64(123456)
	mh := []byte{1, 2, 3, 4}
	parent := "a1"
	if err := d.UpdateArticleClusterMetadata(ctx, "a2", &c1ID, `["geneva"]`, &sh, mh, true, &parent); err != nil {
		t.Fatalf("UpdateArticleClusterMetadata: %v", err)
	}
	gotA2, err := d.GetArticle(ctx, "a2")
	if err != nil || !gotA2.IsWireReprint || gotA2.WireParentArticleID == nil || *gotA2.WireParentArticleID != "a1" {
		t.Fatalf("GetArticle a2 unexpected: %+v err=%v", gotA2, err)
	}
}
