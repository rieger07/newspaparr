package db

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func openTestDB(t *testing.T) *DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	d, err := Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func TestOpenPragmasAndMigrationsIdempotent(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "test.db")

	d1, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("first Open() error: %v", err)
	}

	var mode string
	if err := d1.Write.QueryRowContext(ctx, "PRAGMA journal_mode;").Scan(&mode); err != nil {
		t.Fatalf("journal_mode query error: %v", err)
	}
	if mode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}

	var autoVacuum int
	if err := d1.Write.QueryRowContext(ctx, "PRAGMA auto_vacuum;").Scan(&autoVacuum); err != nil {
		t.Fatalf("auto_vacuum query error: %v", err)
	}
	if autoVacuum != 2 {
		t.Fatalf("auto_vacuum = %d, want 2 (INCREMENTAL)", autoVacuum)
	}

	// Verify Read pool enforces read-only mode.
	if _, err := d1.Read.ExecContext(ctx, "INSERT INTO users (id, username, created_at, updated_at) VALUES ('x','x',1,1)"); err == nil {
		t.Fatal("expected write on Read pool to fail")
	}

	if err := d1.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}

	// Re-open to verify migrations are idempotent.
	d2, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("second Open() error: %v", err)
	}
	defer d2.Close()

	st, err := d2.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats() error: %v", err)
	}
	if st.SchemaVersion != "0001_init.sql" {
		t.Fatalf("SchemaVersion = %q, want 0001_init.sql", st.SchemaVersion)
	}
}

func TestRepoCRUDAndFTS5Search(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	adminID, err := d.EnsureDefaultAdmin(ctx, "admin", nil)
	if err != nil {
		t.Fatalf("EnsureDefaultAdmin error: %v", err)
	}
	adminID2, err := d.EnsureDefaultAdmin(ctx, "other", nil)
	if err != nil || adminID2 != adminID {
		t.Fatalf("expected idempotent admin ID %q, got %q (err=%v)", adminID, adminID2, err)
	}

	factuality := 0.9
	src, err := d.UpsertSource(ctx, Source{
		DisplayName:       "Example Wire",
		Domain:            "example-wire.org",
		IsWireService:     true,
		DefaultLean:       "center",
		DefaultFactuality: &factuality,
	})
	if err != nil {
		t.Fatalf("UpsertSource error: %v", err)
	}

	if err := d.UpsertRatingPack(ctx, RatingPack{
		ID:          "pack-1",
		Name:        "Starter Pack",
		Version:     "1.0",
		Priority:    10,
		Enabled:     true,
		EntriesJSON: "{}",
	}); err != nil {
		t.Fatalf("UpsertRatingPack error: %v", err)
	}
	packs, err := d.ListRatingPacks(ctx)
	if err != nil || len(packs) != 1 {
		t.Fatalf("ListRatingPacks got %d packs, err=%v", len(packs), err)
	}

	lean := "lean_left"
	if err := d.UpsertRatingOverride(ctx, RatingOverride{
		UserID:   adminID,
		SourceID: src.ID,
		Lean:     &lean,
	}); err != nil {
		t.Fatalf("UpsertRatingOverride error: %v", err)
	}
	overrides, err := d.ListRatingOverrides(ctx, adminID)
	if err != nil || overrides[src.ID].Lean == nil || *overrides[src.ID].Lean != "lean_left" {
		t.Fatalf("ListRatingOverrides unexpected: %+v err=%v", overrides, err)
	}

	feed, err := d.CreateFeed(ctx, Feed{
		SourceID:            src.ID,
		Name:                "Top Stories",
		URL:                 "https://example-wire.org/rss.xml",
		Category:            "world",
		PollIntervalSeconds: 600,
		Enabled:             true,
	})
	if err != nil {
		t.Fatalf("CreateFeed error: %v", err)
	}

	guid := "guid-1"
	now := time.Now().UTC().Unix()
	inserted, err := d.InsertArticleIfNew(ctx, Article{
		SourceID:      src.ID,
		FeedID:        &feed.ID,
		CanonicalURL:  "https://example-wire.org/story-1",
		ExternalGUID:  &guid,
		URLSlugTokens: "central bank interest rates",
		Headline:      "Central Bank Holds Interest Rates Steady",
		LeadText:      "Policymakers cited cooling inflation across regional markets.",
		ContentSHA256: "sha1",
		PublishedAt:   now,
	})
	if err != nil || !inserted {
		t.Fatalf("first InsertArticleIfNew inserted=%v err=%v", inserted, err)
	}

	// Duplicate URL should be ignored.
	insertedDup, err := d.InsertArticleIfNew(ctx, Article{
		SourceID:      src.ID,
		FeedID:        &feed.ID,
		CanonicalURL:  "https://example-wire.org/story-1",
		ExternalGUID:  &guid,
		Headline:      "Duplicate",
		ContentSHA256: "sha1",
		PublishedAt:   now,
	})
	if err != nil || insertedDup {
		t.Fatalf("expected duplicate ignored, got inserted=%v err=%v", insertedDup, err)
	}

	// Search with punctuation must succeed and return the matching article.
	hits, err := d.SearchArticlesFTS(ctx, `interest-rates "steady"* +bank`, 10)
	if err != nil {
		t.Fatalf("SearchArticlesFTS error: %v", err)
	}
	if len(hits) != 1 || hits[0].Headline != "Central Bank Holds Interest Rates Steady" {
		t.Fatalf("unexpected FTS hits: %+v", hits)
	}

	// Punctuation-only query falls back to recent list without error.
	recent, err := d.SearchArticlesFTS(ctx, `---***`, 10)
	if err != nil || len(recent) != 1 {
		t.Fatalf("expected fallback recent list len 1, got %d err=%v", len(recent), err)
	}
}
