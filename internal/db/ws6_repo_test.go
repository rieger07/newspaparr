package db

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestWS6UsersTOTPAndEmbeddings(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	adminID, err := d.EnsureDefaultAdmin(ctx, "admin", nil)
	if err != nil {
		t.Fatalf("EnsureDefaultAdmin: %v", err)
	}

	// MLHeadlinesEnabled persistence
	prefs, err := d.GetUserPreferences(ctx, adminID)
	if err != nil || prefs.MLHeadlinesEnabled {
		t.Fatalf("expected MLHeadlinesEnabled=false default, got %+v err=%v", prefs, err)
	}
	prefs.MLHeadlinesEnabled = true
	updatedPrefs, err := d.UpdateUserPreferences(ctx, prefs)
	if err != nil || !updatedPrefs.MLHeadlinesEnabled {
		t.Fatalf("expected MLHeadlinesEnabled=true after update, got %+v err=%v", updatedPrefs, err)
	}

	// TOTP secret ref
	totpRef := "auth.totp.secret"
	if err := d.SetUserTOTPSecretRef(ctx, adminID, &totpRef); err != nil {
		t.Fatalf("SetUserTOTPSecretRef: %v", err)
	}
	gotAdmin, err := d.GetUserByID(ctx, adminID)
	if err != nil || gotAdmin.TOTPSecretRef == nil || *gotAdmin.TOTPSecretRef != totpRef {
		t.Fatalf("expected totp_secret_ref=%q, got %+v err=%v", totpRef, gotAdmin, err)
	}

	// Multi-user CRUD
	email := "bob@example.org"
	u2, err := d.CreateUser(ctx, User{
		Username: "bob",
		Email:    &email,
		Role:     "user",
		IsActive: true,
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	users, err := d.ListUsers(ctx)
	if err != nil || len(users) != 2 {
		t.Fatalf("ListUsers len=%d err=%v", len(users), err)
	}
	u2.Role = "admin"
	u2.IsActive = false
	u2, err = d.UpdateUser(ctx, u2)
	if err != nil || u2.Role != "admin" || u2.IsActive {
		t.Fatalf("UpdateUser unexpected: %+v err=%v", u2, err)
	}
	if err := d.DeleteUser(ctx, u2.ID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}

	// Float32 embeddings cache + window query
	src, _ := d.UpsertSource(ctx, Source{DisplayName: "Src", Domain: "emb.example"})
	cid := "cl-emb"
	now := time.Now().UTC().Unix()
	_ = d.UpsertCluster(ctx, Cluster{ID: cid, Headline: "Emb Story", FirstPublishedAt: now - 10, LastPublishedAt: now - 10})
	_, _ = d.InsertArticleIfNew(ctx, Article{
		ID: "art-emb", SourceID: src.ID, ClusterID: &cid, CanonicalURL: "https://emb.example/1",
		Headline: "Emb Story", ContentSHA256: "sha-emb-1", PublishedAt: now - 10,
	})

	vec := []float32{0.25, -0.5, 0.75, 1.0}
	if err := d.UpsertEmbedding(ctx, "sha-emb-1", "test-model", vec); err != nil {
		t.Fatalf("UpsertEmbedding: %v", err)
	}
	gotVec, ok, err := d.GetEmbedding(ctx, "sha-emb-1", "test-model")
	if err != nil || !ok || len(gotVec) != len(vec) {
		t.Fatalf("GetEmbedding unexpected: ok=%v len=%d err=%v", ok, len(gotVec), err)
	}
	for i := range vec {
		if math.Abs(float64(gotVec[i]-vec[i])) > 1e-6 {
			t.Fatalf("vec[%d] = %v, want %v", i, gotVec[i], vec[i])
		}
	}

	winMap, err := d.ListWindowEmbeddings(ctx, "test-model", now-100, now+100)
	if err != nil || len(winMap["art-emb"]) != 4 {
		t.Fatalf("ListWindowEmbeddings unexpected: %+v err=%v", winMap, err)
	}
	if _, ok, err := d.GetEmbedding(ctx, "missing", "test-model"); err != nil || ok {
		t.Fatalf("expected missing embedding ok=false err=nil, got ok=%v err=%v", ok, err)
	}
}
