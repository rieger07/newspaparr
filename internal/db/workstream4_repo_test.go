package db

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestWorkstream4ReposAndRetention(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	adminID, err := d.EnsureDefaultAdmin(ctx, "admin", nil)
	if err != nil {
		t.Fatalf("EnsureDefaultAdmin: %v", err)
	}
	if err := d.SetUserPasswordHash(ctx, adminID, "$argon2id$hash"); err != nil {
		t.Fatalf("SetUserPasswordHash: %v", err)
	}
	u, err := d.GetUserByUsername(ctx, "ADMIN")
	if err != nil || u.PasswordHash == nil || *u.PasswordHash != "$argon2id$hash" {
		t.Fatalf("GetUserByUsername unexpected: %+v err=%v", u, err)
	}

	now := time.Now().UTC().Unix()

	// Sessions
	if err := d.CreateSession(ctx, Session{ID: "sess-active", UserID: adminID, ExpiresAt: now + 3600}); err != nil {
		t.Fatalf("CreateSession active: %v", err)
	}
	if err := d.CreateSession(ctx, Session{ID: "sess-expired", UserID: adminID, ExpiresAt: now - 10}); err != nil {
		t.Fatalf("CreateSession expired: %v", err)
	}
	if _, err := d.GetSessionByHash(ctx, "sess-active", now); err != nil {
		t.Fatalf("expected active session found: %v", err)
	}
	if _, err := d.GetSessionByHash(ctx, "sess-expired", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected expired session ErrNotFound, got %v", err)
	}

	// API Keys
	k, err := d.CreateAPIKey(ctx, APIKeyRecord{UserID: adminID, Name: "cli", KeyPrefix: "np_live_123456", KeyHash: "hash1", ScopesJSON: `["read","write"]`})
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	keys, err := d.ListAPIKeys(ctx, adminID)
	if err != nil || len(keys) != 1 || keys[0].KeyHash != "" {
		t.Fatalf("ListAPIKeys unexpected: %+v err=%v", keys, err)
	}
	if _, err := d.GetAPIKeyByHash(ctx, "hash1", now); err != nil {
		t.Fatalf("GetAPIKeyByHash: %v", err)
	}
	if err := d.DeleteAPIKey(ctx, adminID, k.ID); err != nil {
		t.Fatalf("DeleteAPIKey: %v", err)
	}

	// Vault Secrets
	meta, err := d.UpsertVaultSecret(ctx, VaultSecretRecord{
		UserID: adminID,
		VaultSecretMeta: VaultSecretMeta{
			Scope: "publisher", KeyName: "publisher.nyt.cookie", KeyVersion: 1,
		},
		Nonce: []byte("123456789012"), Ciphertext: []byte("sealed"),
	})
	if err != nil || meta.KeyName != "publisher.nyt.cookie" {
		t.Fatalf("UpsertVaultSecret unexpected: %+v err=%v", meta, err)
	}
	listMeta, err := d.ListVaultSecrets(ctx, adminID)
	if err != nil || len(listMeta) != 1 {
		t.Fatalf("ListVaultSecrets unexpected: %+v err=%v", listMeta, err)
	}
	if err := d.DeleteVaultSecret(ctx, adminID, "publisher", "publisher.nyt.cookie"); err != nil {
		t.Fatalf("DeleteVaultSecret: %v", err)
	}

	// Jobs
	job, err := d.EnqueueJob(ctx, "archive_export", `{"id":"1"}`, 5, now-1)
	if err != nil {
		t.Fatalf("EnqueueJob: %v", err)
	}
	claimed, ok, err := d.ClaimNextJob(ctx, now, 60)
	if err != nil || !ok || claimed.ID != job.ID || claimed.Attempts != 1 {
		t.Fatalf("ClaimNextJob unexpected: %+v ok=%v err=%v", claimed, ok, err)
	}
	if err := d.FailJob(ctx, job.ID, "boom", now-1); err != nil {
		t.Fatalf("FailJob: %v", err)
	}
	if err := d.CompleteJob(ctx, job.ID); err != nil {
		t.Fatalf("CompleteJob: %v", err)
	}
	_, _ = d.Write.ExecContext(ctx, `UPDATE jobs SET updated_at = ? WHERE id = ?`, now-40*86400, job.ID)

	// Retention Pruning
	src, _ := d.UpsertSource(ctx, Source{DisplayName: "Src", Domain: "src.example"})
	oldPub := now - 40*86400
	cutoff := now - 30*86400

	cPrune, cKeep := "c-prune", "c-keep"
	_ = d.UpsertCluster(ctx, Cluster{ID: cPrune, Headline: "Old Unstarred", FirstPublishedAt: oldPub, LastPublishedAt: oldPub})
	_ = d.UpsertCluster(ctx, Cluster{ID: cKeep, Headline: "Kept Cluster", FirstPublishedAt: oldPub, LastPublishedAt: oldPub})

	_, _ = d.InsertArticleIfNew(ctx, Article{
		ID: "a-expire", SourceID: src.ID, ClusterID: &cPrune, CanonicalURL: "https://src.example/expire",
		Headline: "Obsolete Pruned Unicorn Story", ContentSHA256: "e1", PublishedAt: oldPub,
	})
	_, _ = d.InsertArticleIfNew(ctx, Article{
		ID: "a-starred", SourceID: src.ID, ClusterID: &cKeep, CanonicalURL: "https://src.example/starred",
		Headline: "Starred Forever Story", ContentSHA256: "e2", PublishedAt: oldPub,
	})
	_, _ = d.InsertArticleIfNew(ctx, Article{
		ID: "a-archived", SourceID: src.ID, ClusterID: &cKeep, CanonicalURL: "https://src.example/archived",
		Headline: "Archived Forever Story", ContentSHA256: "e3", PublishedAt: oldPub,
	})

	starTrue := true
	if _, err := d.SetArticleState(ctx, adminID, "a-starred", nil, &starTrue); err != nil {
		t.Fatalf("SetArticleState: %v", err)
	}
	ar, err := d.CreateArchive(ctx, Archive{UserID: adminID, ArticleID: "a-archived", Format: "markdown", Status: "completed"})
	if err != nil {
		t.Fatalf("CreateArchive: %v", err)
	}
	if _, err := d.ListArchives(ctx, adminID, 10); err != nil {
		t.Fatalf("ListArchives: %v", err)
	}

	report, err := d.RunRetentionPrune(ctx, cutoff, now)
	if err != nil {
		t.Fatalf("RunRetentionPrune: %v", err)
	}
	if report.ArticlesDeleted != 1 || report.ClustersDeleted != 1 || report.SessionsDeleted != 1 || report.JobsDeleted != 1 {
		t.Fatalf("unexpected retention report: %+v", report)
	}

	// Verify FTS5 no longer matches pruned article.
	hits, err := d.SearchArticlesFTS(ctx, "Unicorn", 10)
	if err != nil || len(hits) != 0 {
		t.Fatalf("expected pruned article removed from FTS5, got %+v err=%v", hits, err)
	}
	// Verify starred and archived articles survived.
	if _, err := d.GetArticle(ctx, "a-starred"); err != nil {
		t.Fatalf("starred article missing after prune: %v", err)
	}
	if _, err := d.GetArticle(ctx, "a-archived"); err != nil {
		t.Fatalf("archived article missing after prune: %v", err)
	}
	if _, err := d.GetCluster(ctx, cKeep); err != nil {
		t.Fatalf("kept cluster missing after prune: %v", err)
	}
	if _, err := d.GetCluster(ctx, cPrune); !errors.Is(err, ErrNotFound) {
		t.Fatalf("pruned cluster should be deleted, got %v", err)
	}
	if err := d.DeleteArchive(ctx, adminID, ar.ID); err != nil {
		t.Fatalf("DeleteArchive: %v", err)
	}
}
