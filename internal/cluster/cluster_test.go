package cluster

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/newspaparr/newspaparr/internal/adapter"
	"github.com/newspaparr/newspaparr/internal/db"
)

func openClusterTestDB(t *testing.T) (*db.DB, string) {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	adminID, err := d.EnsureDefaultAdmin(ctx, "admin", nil)
	if err != nil {
		t.Fatalf("EnsureDefaultAdmin: %v", err)
	}
	return d, adminID
}

func ptrFloat(v float64) *float64 { return &v }
func ptrStr(v string) *string     { return &v }

func TestStripWireDatelineAndTextHelpers(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"WASHINGTON (AP) — Lawmakers approved the budget.", "Lawmakers approved the budget."},
		{"LONDON, Dec 18 (Reuters) - Bank officials held rates.", "Bank officials held rates."},
		{"NEW YORK, December 18, 2026 (AP) — Markets rose sharply.", "Markets rose sharply."},
		{"GENEVA (AFP) – Negotiators drafted a treaty.", "Negotiators drafted a treaty."},
		{"WASHINGTON, D.C. (The Associated Press) — Hearing opened.", "Hearing opened."},
		{"BRUSSELS, Dec. 18 — Leaders reached a deal.", "Leaders reached a deal."},
		{"US-China trade talks resumed in Geneva.", "US-China trade talks resumed in Geneva."},
		{"Senate passed the bill (HR 1234) — officials cheered.", "Senate passed the bill (HR 1234) — officials cheered."},
	}
	for _, tc := range cases {
		if got := StripWireDateline(tc.in); got != tc.want {
			t.Errorf("StripWireDateline(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	ents := ExtractEntities(
		"WASHINGTON (AP) — The Federal Reserve held rates at 4.25% in 2026",
		"Bank of England and NATO officials reviewed a $1.5 billion package in Brussels.",
	)
	for _, want := range []string{"federal reserve", "4.25%", "2026", "bank of england", "nato", "$1.5b", "brussels"} {
		if !slices.Contains(ents, want) {
			t.Errorf("ExtractEntities missing %q; got %v", want, ents)
		}
	}
	if slices.Contains(ents, "4.25") || slices.Contains(ents, "1.5") {
		t.Errorf("ExtractEntities leaked masked numeric fragments: %v", ents)
	}

	// Ensure entity cap of 25.
	many := "Alpha One, Beta Two, Gamma Three, Delta Four, Epsilon Five, Zeta Six, Eta Seven, Theta Eight, " +
		"Iota Nine, Kappa Ten, Lambda Eleven, Mu Twelve, Nu Thirteen, Xi Fourteen, Omicron Fifteen, " +
		"Pi Sixteen, Rho Seventeen, Sigma Eighteen, Tau Nineteen, Upsilon Twenty, Phi Twentyone, " +
		"Chi Twentytwo, Psi Twentythree, Omega Twentyfour, Extra Twentyfive, Bonus Twentysix."
	if got := ExtractEntities("The Big Test", many); len(got) > 25 {
		t.Errorf("ExtractEntities exceeded cap 25: got %d (%v)", len(got), got)
	}

	if got := Jaccard([]string{"a", "b", "c"}, []string{"b", "c", "d"}); got != 0.5 {
		t.Errorf("Jaccard = %v, want 0.5", got)
	}

	q := TopQueryTokens("Senate approves defense bill", "Pentagon modernization plan", "senate-defense-bill", []string{"pentagon", "nato"}, 4)
	if len(q) != 4 || q[0] != "pentagon" || q[1] != "nato" {
		t.Errorf("TopQueryTokens unexpected: %v", q)
	}
}

func TestShinglesAndFingerprints(t *testing.T) {
	if got := Shingles("alpha beta gamma delta", 3); len(got) != 2 || got[0] != "alpha beta gamma" || got[1] != "beta gamma delta" {
		t.Errorf("Shingles k=3 unexpected: %v", got)
	}
	if got := Shingles("alpha beta", 3); len(got) != 1 || got[0] != "alpha beta" {
		t.Errorf("Shingles 2-gram fallback unexpected: %v", got)
	}
	if got := Shingles("alpha", 3); len(got) != 1 || got[0] != "alpha" {
		t.Errorf("Shingles unigram fallback unexpected: %v", got)
	}

	t1 := "WASHINGTON (AP) — Senate negotiators unveiled a bipartisan transportation funding agreement covering bridges, freight rail, and rural highways across twelve states."
	t2 := "NEW YORK, Dec 18 (Reuters) - Senate negotiators unveiled a bipartisan transportation funding agreement covering bridges, freight rail, and rural highways across twelve states."
	t3 := "Local robotics club wins regional championship trophy after autonomous drone completes obstacle course ahead of rival university engineering teams."

	sh1 := ComputeSimHash(t1)
	sh2 := ComputeSimHash(t2)
	sh3 := ComputeSimHash(t3)
	mh1 := ComputeMinHash(t1, 0)
	mh2 := ComputeMinHash(t2, 0)
	mh3 := ComputeMinHash(t3, 0)

	if len(mh1) != 128 {
		t.Fatalf("ComputeMinHash default length = %d, want 128", len(mh1))
	}
	if HammingDistance(sh1, sh2) != 0 {
		t.Errorf("expected identical SimHash after dateline strip, got distance %d", HammingDistance(sh1, sh2))
	}
	if MinHashSimilarity(mh1, mh2) != 1.0 {
		t.Errorf("expected MinHashSimilarity 1.0, got %v", MinHashSimilarity(mh1, mh2))
	}
	if !IsWireReprint(t1, sh1, mh1, t2, sh2, mh2, 6, 0.75) {
		t.Errorf("expected wire reprint match between t1 and t2")
	}
	if IsWireReprint(t1, sh1, mh1, t3, sh3, mh3, 6, 0.75) {
		t.Errorf("unexpected wire reprint match between unrelated texts")
	}

	shortA := "Stocks rise slightly on earnings"
	shortB := "Stocks rise slightly on earnings"
	if IsWireReprint(shortA, ComputeSimHash(shortA), ComputeMinHash(shortA, 32), shortB, ComputeSimHash(shortB), ComputeMinHash(shortB, 32), 6, 0.75) {
		t.Errorf("short text (<8 non-stopword tokens) must not match as wire reprint")
	}
}

func TestWireReprintCollapsingAndReparenting(t *testing.T) {
	ctx := context.Background()
	d, adminID := openClusterTestDB(t)

	var mu sync.Mutex
	var events []string
	eng := NewEngine(d, adminID, DefaultOptions(), func(eventType string, payload any) {
		mu.Lock()
		events = append(events, eventType)
		mu.Unlock()
	})

	// Seed AP wire service (center) and 10 newspapers (mixed partisan leans).
	ap, err := d.UpsertSource(ctx, db.Source{
		ID:                "ap",
		DisplayName:       "Associated Press",
		Domain:            "apnews.com",
		IsWireService:     true,
		DefaultLean:       "center",
		DefaultFactuality: ptrFloat(0.95),
	})
	if err != nil {
		t.Fatalf("UpsertSource ap: %v", err)
	}
	papers := make([]db.Source, 10)
	leans := []string{"left", "lean_left", "center", "lean_right", "right"}
	for i := 0; i < 10; i++ {
		s, err := d.UpsertSource(ctx, db.Source{
			ID:                fmt.Sprintf("paper-%d", i),
			DisplayName:       fmt.Sprintf("Daily Paper %d", i),
			Domain:            fmt.Sprintf("paper%d.example", i),
			IsWireService:     false,
			DefaultLean:       leans[i%len(leans)],
			DefaultFactuality: ptrFloat(0.75),
		})
		if err != nil {
			t.Fatalf("UpsertSource paper-%d: %v", i, err)
		}
		papers[i] = s
	}

	baseTime := time.Now().UTC().Unix() - 3600
	wireBody := "Senate negotiators unveiled a bipartisan transportation infrastructure agreement financing highway bridges, electric transit buses, freight rail corridors, and rural broadband expansion nationwide."

	// Newspapers arrive BEFORE the AP wire original.
	var lastCluster db.Cluster
	for i, p := range papers {
		body := fmt.Sprintf("WASHINGTON (AP) — %s", wireBody)
		if i%2 == 1 {
			body = fmt.Sprintf("WASHINGTON, Dec 18 (AP) - %s", wireBody)
		}
		art := db.Article{
			ID:            fmt.Sprintf("art-paper-%d", i),
			SourceID:      p.ID,
			CanonicalURL:  fmt.Sprintf("https://%s/infra-deal", p.Domain),
			URLSlugTokens: "senate bipartisan infrastructure deal",
			Headline:      "Senate unveils bipartisan infrastructure funding agreement",
			LeadText:      body,
			BodyText:      ptrStr(body),
			ContentSHA256: fmt.Sprintf("sha-paper-%d", i),
			PublishedAt:   baseTime + int64(i*60),
		}
		if _, err := d.InsertArticleIfNew(ctx, art); err != nil {
			t.Fatalf("InsertArticleIfNew %s: %v", art.ID, err)
		}
		lastCluster, err = eng.ClusterArticle(ctx, art)
		if err != nil {
			t.Fatalf("ClusterArticle %s: %v", art.ID, err)
		}
	}

	// Before AP arrives: 10 articles collapse to 1 vote (paper-0 anchor + 9 reprints).
	if lastCluster.ArticleCount != 10 || lastCluster.CountedSourceCount != 1 || lastCluster.WireReprintCount != 9 {
		t.Fatalf("before AP arrival unexpected counts: articles=%d counted=%d reprints=%d",
			lastCluster.ArticleCount, lastCluster.CountedSourceCount, lastCluster.WireReprintCount)
	}

	// Now AP wire original arrives with a later timestamp and must re-parent all 10 newspaper reprints.
	apBody := "WASHINGTON (AP) — " + wireBody
	apArt := db.Article{
		ID:            "art-ap",
		SourceID:      ap.ID,
		CanonicalURL:  "https://apnews.com/infra-deal",
		URLSlugTokens: "senate bipartisan infrastructure deal",
		Headline:      "AP: Senate unveils bipartisan infrastructure funding agreement",
		LeadText:      apBody,
		BodyText:      ptrStr(apBody),
		ContentSHA256: "sha-ap",
		PublishedAt:   baseTime + 1200,
	}
	if _, err := d.InsertArticleIfNew(ctx, apArt); err != nil {
		t.Fatalf("InsertArticleIfNew ap: %v", err)
	}
	finalCluster, err := eng.ClusterArticle(ctx, apArt)
	if err != nil {
		t.Fatalf("ClusterArticle ap: %v", err)
	}

	if finalCluster.ID != lastCluster.ID {
		t.Fatalf("AP original created separate cluster %s, want %s", finalCluster.ID, lastCluster.ID)
	}
	if finalCluster.ArticleCount != 11 {
		t.Fatalf("ArticleCount = %d, want 11", finalCluster.ArticleCount)
	}
	if finalCluster.CountedSourceCount != 1 {
		t.Fatalf("CountedSourceCount = %d, want 1 (10 AP reprints collapsed to 1 wire vote)", finalCluster.CountedSourceCount)
	}
	if finalCluster.WireReprintCount != 10 {
		t.Fatalf("WireReprintCount = %d, want 10", finalCluster.WireReprintCount)
	}
	if finalCluster.CenterCount != 1 || finalCluster.LeftCount != 0 || finalCluster.RightCount != 0 {
		t.Fatalf("unexpected spectrum counts after re-parenting: %+v", finalCluster)
	}
	if finalCluster.HeadlineArticleID == nil || *finalCluster.HeadlineArticleID != "art-ap" {
		t.Fatalf("expected AP headline selected after re-parenting, got %+v", finalCluster.HeadlineArticleID)
	}

	for i := 0; i < 10; i++ {
		got, err := d.GetArticle(ctx, fmt.Sprintf("art-paper-%d", i))
		if err != nil {
			t.Fatalf("GetArticle paper-%d: %v", i, err)
		}
		if !got.IsWireReprint || got.WireParentArticleID == nil || *got.WireParentArticleID != "art-ap" {
			t.Fatalf("paper-%d not re-parented to art-ap: reprint=%v parent=%v", i, got.IsWireReprint, got.WireParentArticleID)
		}
	}

	mu.Lock()
	eventCount := len(events)
	mu.Unlock()
	if eventCount != 11 {
		t.Fatalf("expected 11 cluster.updated events, got %d", eventCount)
	}
}

func TestPartisanClusteringAndNonMerging(t *testing.T) {
	ctx := context.Background()
	d, adminID := openClusterTestDB(t)
	eng := NewEngine(d, adminID, DefaultOptions(), nil)

	sLeft, _ := d.UpsertSource(ctx, db.Source{ID: "left1", DisplayName: "Left Daily", Domain: "left1.example", DefaultLean: "left"})
	sRight, _ := d.UpsertSource(ctx, db.Source{ID: "right1", DisplayName: "Right Tribune", Domain: "right1.example", DefaultLean: "right"})
	sCenter, _ := d.UpsertSource(ctx, db.Source{ID: "center1", DisplayName: "Center Wire", Domain: "center1.example", DefaultLean: "center"})

	now := time.Now().UTC().Unix()
	aLeft := db.Article{
		ID:            "p-left",
		SourceID:      sLeft.ID,
		CanonicalURL:  "https://left1.example/cbo-medicare",
		URLSlugTokens: "congressional budget office medicare tax bill",
		Headline:      "Critics warn GOP tax bill cuts Medicare coverage sharply",
		LeadText:      "A Congressional Budget Office review projected Medicare funding shifts affecting 12 million seniors in 2026.",
		ContentSHA256: "pl",
		PublishedAt:   now - 7200,
	}
	aRight := db.Article{
		ID:            "p-right",
		SourceID:      sRight.ID,
		CanonicalURL:  "https://right1.example/cbo-growth",
		URLSlugTokens: "congressional budget office medicare tax growth",
		Headline:      "Supporters cheer tax relief plan after CBO economic report",
		LeadText:      "The Congressional Budget Office assessed Medicare reforms and projected broad growth across 2026 budgets.",
		ContentSHA256: "pr",
		PublishedAt:   now - 3600,
	}
	aUnrelated := db.Article{
		ID:            "p-unrel",
		SourceID:      sCenter.ID,
		CanonicalURL:  "https://center1.example/lunar-probe",
		URLSlugTokens: "nasa lunar rover craters mission",
		Headline:      "NASA lunar rover photographs shadowed south pole craters",
		LeadText:      "Engineers confirmed solar panels deployed cleanly during the Antarctic relay test.",
		ContentSHA256: "pu",
		PublishedAt:   now - 1800,
	}
	aOld := db.Article{
		ID:            "p-old",
		SourceID:      sCenter.ID,
		CanonicalURL:  "https://center1.example/old-cbo-medicare",
		URLSlugTokens: "congressional budget office medicare tax bill",
		Headline:      "Critics warn GOP tax bill cuts Medicare coverage sharply",
		LeadText:      "A Congressional Budget Office review projected Medicare funding shifts affecting 12 million seniors in 2026.",
		ContentSHA256: "po",
		PublishedAt:   now - int64((72 * time.Hour).Seconds()),
	}

	for _, a := range []db.Article{aLeft, aRight, aUnrelated, aOld} {
		if _, err := d.InsertArticleIfNew(ctx, a); err != nil {
			t.Fatalf("InsertArticleIfNew %s: %v", a.ID, err)
		}
	}

	cLeft, err := eng.ClusterArticle(ctx, aLeft)
	if err != nil {
		t.Fatalf("ClusterArticle aLeft: %v", err)
	}
	cRight, err := eng.ClusterArticle(ctx, aRight)
	if err != nil {
		t.Fatalf("ClusterArticle aRight: %v", err)
	}
	cUnrel, err := eng.ClusterArticle(ctx, aUnrelated)
	if err != nil {
		t.Fatalf("ClusterArticle aUnrelated: %v", err)
	}
	cOld, err := eng.ClusterArticle(ctx, aOld)
	if err != nil {
		t.Fatalf("ClusterArticle aOld: %v", err)
	}

	if cLeft.ID != cRight.ID {
		t.Fatalf("expected partisan-framed stories within 48h to merge: left=%s right=%s", cLeft.ID, cRight.ID)
	}
	if cUnrel.ID == cLeft.ID {
		t.Fatalf("unrelated story must not merge into cluster %s", cLeft.ID)
	}
	if cOld.ID == cLeft.ID {
		t.Fatalf("story >48h apart must not merge into cluster %s", cLeft.ID)
	}
}

func TestSelectHeadlinePrecedence(t *testing.T) {
	now := time.Now().UTC().Unix()
	makeEA := func(id, headline, lean string, wire, reprint bool, fact *float64, pub int64) EnrichedArticle {
		return EnrichedArticle{
			Article: db.Article{ID: id, Headline: headline, IsWireReprint: reprint, PublishedAt: pub},
			Rating:  adapter.ResolvedRating{Lean: lean, IsWireService: wire, Factuality: fact},
		}
	}

	// Tier 1 beats Tier 2 and Tier 3; highest factuality wins, then median length, then earliest published_at.
	list := []EnrichedArticle{
		makeEA("reprint", "Center reprint headline with high factuality", "center", false, true, ptrFloat(0.99), now-500),
		makeEA("wire", "Wire service headline", "lean_left", true, false, ptrFloat(0.98), now-400),
		makeEA("center-low", "Center outlet headline of medium length", "center", false, false, ptrFloat(0.70), now-300),
		makeEA("center-nil", "Center outlet nil factuality", "center", false, false, nil, now-200),
		makeEA("center-high-late", "Center high factuality headline late", "center", false, false, ptrFloat(0.90), now-100),
		makeEA("center-high-early", "Center high factuality headline earl", "center", false, false, ptrFloat(0.90), now-250),
	}
	_, id := SelectHeadline(list)
	if id != "center-high-early" {
		t.Fatalf("Tier 1 SelectHeadline = %s, want center-high-early", id)
	}

	// Tier 2: no non-reprint center -> pick non-reprint wire service.
	tier2 := []EnrichedArticle{
		makeEA("non-wire", "Non-wire high factuality headline", "left", false, false, ptrFloat(0.99), now-300),
		makeEA("wire-a", "Wire headline", "unknown", true, false, ptrFloat(0.80), now-100),
	}
	if _, id := SelectHeadline(tier2); id != "wire-a" {
		t.Fatalf("Tier 2 SelectHeadline = %s, want wire-a", id)
	}

	// Tier 3: no center, no wire -> any non-reprint (nil factuality treated as 0.5).
	tier3 := []EnrichedArticle{
		makeEA("reprint-only", "Reprint headline", "right", false, true, ptrFloat(0.99), now-500),
		makeEA("orig-low", "Orig low", "left", false, false, ptrFloat(0.40), now-400),
		makeEA("orig-nil", "Orig nil", "left", false, false, nil, now-100),
	}
	if _, id := SelectHeadline(tier3); id != "orig-nil" {
		t.Fatalf("Tier 3 SelectHeadline = %s, want orig-nil", id)
	}

	// Tier 4: all reprints -> earliest published_at.
	tier4 := []EnrichedArticle{
		makeEA("r-late", "Late reprint", "center", false, true, ptrFloat(0.95), now-100),
		makeEA("r-early", "Early reprint", "right", false, true, ptrFloat(0.50), now-500),
	}
	if _, id := SelectHeadline(tier4); id != "r-early" {
		t.Fatalf("Tier 4 SelectHeadline = %s, want r-early", id)
	}
}

func TestBlindspotMath(t *testing.T) {
	now := time.Now().UTC().Unix()
	thresh := BlindspotThresholds{MinSources: 5, LowPct: 0.20, HighPct: 0.33}
	makeSet := func(leans []string) []EnrichedArticle {
		out := make([]EnrichedArticle, len(leans))
		for i, lean := range leans {
			out[i] = EnrichedArticle{
				Article: db.Article{ID: fmt.Sprintf("a-%d", i), SourceID: fmt.Sprintf("s-%d", i), Headline: "Test story", PublishedAt: now - int64(i*60)},
				Rating:  adapter.ResolvedRating{SourceID: fmt.Sprintf("s-%d", i), Lean: lean, Factuality: ptrFloat(0.8)},
			}
		}
		return out
	}

	// Left blindspot: 0 left/lean_left, 2 center, 3 right/lean_right.
	leftBS := ComputeAnalytics(makeSet([]string{"center", "center", "lean_right", "right", "right"}), thresh, now)
	if leftBS.BlindspotSide == nil || *leftBS.BlindspotSide != "left" {
		t.Fatalf("expected left blindspot, got %v", leftBS.BlindspotSide)
	}

	// Right blindspot: 2 left, 2 lean_left, 1 center, 0 right.
	rightBS := ComputeAnalytics(makeSet([]string{"left", "left", "lean_left", "lean_left", "center"}), thresh, now)
	if rightBS.BlindspotSide == nil || *rightBS.BlindspotSide != "right" {
		t.Fatalf("expected right blindspot, got %v", rightBS.BlindspotSide)
	}

	// Balanced: 1 of each bucket.
	balanced := ComputeAnalytics(makeSet([]string{"left", "lean_left", "center", "lean_right", "right"}), thresh, now)
	if balanced.BlindspotSide != nil {
		t.Fatalf("expected nil blindspot for balanced coverage, got %v", *balanced.BlindspotSide)
	}

	// <5 rated sources (4 right + 2 unknown must NOT trigger blindspot).
	tooFew := ComputeAnalytics(makeSet([]string{"right", "right", "right", "right", "unknown", "unknown"}), thresh, now)
	if tooFew.BlindspotSide != nil {
		t.Fatalf("expected nil blindspot with <5 rated sources, got %v", *tooFew.BlindspotSide)
	}
}

func TestMergeSplitAndConcurrentClusterArticle(t *testing.T) {
	ctx := context.Background()
	d, adminID := openClusterTestDB(t)
	eng := NewEngine(d, adminID, DefaultOptions(), nil)

	for i := 0; i < 6; i++ {
		_, err := d.UpsertSource(ctx, db.Source{
			ID:          fmt.Sprintf("src-%d", i),
			DisplayName: fmt.Sprintf("Outlet %d", i),
			Domain:      fmt.Sprintf("outlet%d.example", i),
			DefaultLean: "center",
		})
		if err != nil {
			t.Fatalf("UpsertSource: %v", err)
		}
	}

	now := time.Now().UTC().Unix()
	topics := []struct {
		id       string
		headline string
		lead     string
		slug     string
	}{
		{"m1", "Quantum chip achieves error correction milestone", "Researchers at Quantum Labs demonstrated 99.9% fidelity across qubits.", "quantum-chip-error-correction"},
		{"m2", "Marine sanctuary expands coral reef protections", "Biologists mapped Pacific reef zones under new fishing restrictions.", "marine-sanctuary-coral-reef"},
		{"m3", "High speed rail links Osaka and Fukuoka suburbs", "Commuters gain faster electric passenger trains starting summer.", "high-speed-rail-osaka-fukuoka"},
	}
	cids := make([]string, len(topics))
	for i, tp := range topics {
		art := db.Article{
			ID:            tp.id,
			SourceID:      fmt.Sprintf("src-%d", i),
			CanonicalURL:  fmt.Sprintf("https://outlet%d.example/%s", i, tp.slug),
			URLSlugTokens: tp.slug,
			Headline:      tp.headline,
			LeadText:      tp.lead,
			ContentSHA256: "sha-" + tp.id,
			PublishedAt:   now - int64(i*120),
		}
		if _, err := d.InsertArticleIfNew(ctx, art); err != nil {
			t.Fatalf("InsertArticleIfNew %s: %v", tp.id, err)
		}
		c, err := eng.ClusterArticle(ctx, art)
		if err != nil {
			t.Fatalf("ClusterArticle %s: %v", tp.id, err)
		}
		cids[i] = c.ID
	}

	merged, err := eng.MergeClusters(ctx, cids[0], []string{cids[1], cids[2]})
	if err != nil {
		t.Fatalf("MergeClusters: %v", err)
	}
	if merged.ArticleCount != 3 || merged.CountedSourceCount != 3 {
		t.Fatalf("merged counts unexpected: %+v", merged)
	}
	if _, err := d.GetCluster(ctx, cids[1]); err != db.ErrNotFound {
		t.Fatalf("expected merged source cluster cids[1] deleted, err=%v", err)
	}

	// Invalid split (all articles) must fail.
	if _, _, err := eng.SplitCluster(ctx, merged.ID, []string{"m1", "m2", "m3"}); err == nil {
		t.Fatalf("expected error splitting all articles out of cluster")
	}

	orig, created, err := eng.SplitCluster(ctx, merged.ID, []string{"m3"})
	if err != nil {
		t.Fatalf("SplitCluster: %v", err)
	}
	if orig.ArticleCount != 2 || created.ArticleCount != 1 {
		t.Fatalf("split counts unexpected: orig=%d created=%d", orig.ArticleCount, created.ArticleCount)
	}

	// Concurrent ClusterArticle calls under -race.
	var wg sync.WaitGroup
	errCh := make(chan error, 8)
	for i := 0; i < 8; i++ {
		art := db.Article{
			ID:            fmt.Sprintf("conc-%d", i),
			SourceID:      fmt.Sprintf("src-%d", i%6),
			CanonicalURL:  fmt.Sprintf("https://outlet%d.example/conc-story-%d", i%6, i),
			URLSlugTokens: fmt.Sprintf("summit energy grid %d", i),
			Headline:      fmt.Sprintf("Regional energy summit reviews grid battery upgrades item %d", i),
			LeadText:      "Transmission operators analyzed winter demand and clean storage capacity.",
			ContentSHA256: fmt.Sprintf("conc-sha-%d", i),
			PublishedAt:   now - int64(i*30),
		}
		if _, err := d.InsertArticleIfNew(ctx, art); err != nil {
			t.Fatalf("InsertArticleIfNew %s: %v", art.ID, err)
		}
		wg.Add(1)
		go func(a db.Article) {
			defer wg.Done()
			if _, err := eng.ClusterArticle(ctx, a); err != nil {
				errCh <- err
			}
		}(art)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent ClusterArticle failed: %v", err)
	}

	recomputed, err := eng.RecomputeAllClusters(ctx)
	if err != nil || recomputed == 0 {
		t.Fatalf("RecomputeAllClusters = %d, err=%v", recomputed, err)
	}
}

func TestStripPublisherSuffixAndUKNonMerging(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"Fuel sales and Grand Theft Auto drive up UK retail sales - Reuters", "Fuel sales and Grand Theft Auto drive up UK retail sales"},
		{"Burnham denies rift with King Charles III over plan to replace House of Lords - AP News", "Burnham denies rift with King Charles III over plan to replace House of Lords"},
		{"Senate passes bipartisan infrastructure package | The New York Times", "Senate passes bipartisan infrastructure package"},
		{"US-China trade talks resumed in Geneva", "US-China trade talks resumed in Geneva"},
	}
	for _, tc := range cases {
		if got := StripPublisherSuffix(tc.in); got != tc.want {
			t.Errorf("StripPublisherSuffix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	ctx := context.Background()
	d, adminID := openClusterTestDB(t)
	eng := NewEngine(d, adminID, DefaultOptions(), nil)

	_, _ = d.UpsertSource(ctx, db.Source{ID: "reuters.com", DisplayName: "Reuters", Domain: "reuters.com", DefaultLean: "center", IsWireService: true})
	_, _ = d.UpsertSource(ctx, db.Source{ID: "apnews.com", DisplayName: "Associated Press", Domain: "apnews.com", DefaultLean: "center", IsWireService: true})

	now := time.Now().UTC().Unix()
	stories := []db.Article{
		{
			ID:            "uk-retail",
			SourceID:      "reuters.com",
			CanonicalURL:  "https://reuters.com/uk-retail",
			Headline:      "Fuel sales and Grand Theft Auto drive up UK retail sales - Reuters",
			LeadText:      "Fuel sales and Grand Theft Auto drive up UK retail sales - Reuters",
			ContentSHA256: "uk-retail",
			PublishedAt:   now - 4000,
		},
		{
			ID:            "uk-deals",
			SourceID:      "reuters.com",
			CanonicalURL:  "https://reuters.com/uk-deals",
			Headline:      "UK dealmaking at highest since 2021 on multibillion-dollar foreign takeovers - Reuters",
			LeadText:      "UK dealmaking at highest since 2021 on multibillion-dollar foreign takeovers - Reuters",
			ContentSHA256: "uk-deals",
			PublishedAt:   now - 3000,
		},
		{
			ID:            "uk-meta",
			SourceID:      "reuters.com",
			CanonicalURL:  "https://reuters.com/uk-meta",
			Headline:      "Facebook-owner Meta's legal challenge against UK media regulator fails - Reuters",
			LeadText:      "Facebook-owner Meta's legal challenge against UK media regulator fails - Reuters",
			ContentSHA256: "uk-meta",
			PublishedAt:   now - 2000,
		},
		{
			ID:            "uk-lords-rift",
			SourceID:      "apnews.com",
			CanonicalURL:  "https://apnews.com/uk-lords-rift",
			Headline:      "Burnham denies rift with King Charles III over plan to replace House of Lords - AP News",
			LeadText:      "Burnham denies rift with King Charles III over plan to replace House of Lords - AP News",
			ContentSHA256: "uk-lords-rift",
			PublishedAt:   now - 1000,
		},
	}

	clusterIDs := make(map[string]string, len(stories))
	for _, a := range stories {
		if _, err := d.InsertArticleIfNew(ctx, a); err != nil {
			t.Fatalf("InsertArticleIfNew %s: %v", a.ID, err)
		}
		c, err := eng.ClusterArticle(ctx, a)
		if err != nil {
			t.Fatalf("ClusterArticle %s: %v", a.ID, err)
		}
		clusterIDs[a.ID] = c.ID
	}

	seen := make(map[string]string)
	for id, cid := range clusterIDs {
		if prev, dup := seen[cid]; dup {
			t.Fatalf("unrelated UK stories %s and %s merged into cluster %s", prev, id, cid)
		}
		seen[cid] = id
	}
}
