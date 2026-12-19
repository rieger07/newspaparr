package db

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestNotifyRepoAndPreferencesJSON(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	adminID, err := d.EnsureDefaultAdmin(ctx, "admin", nil)
	if err != nil {
		t.Fatalf("EnsureDefaultAdmin: %v", err)
	}

	// QuietHours & DigestSchedule persistence
	qh := `{"tz":"America/New_York","start":"22:00","end":"07:00"}`
	ds := `{"tz":"America/New_York","morning":"07:30","evening":"18:30","channel_ids":[],"enabled":true}`
	prefs, err := d.GetUserPreferences(ctx, adminID)
	if err != nil {
		t.Fatalf("GetUserPreferences: %v", err)
	}
	prefs.QuietHoursJSON = &qh
	prefs.DigestScheduleJSON = &ds
	updatedPrefs, err := d.UpdateUserPreferences(ctx, prefs)
	if err != nil {
		t.Fatalf("UpdateUserPreferences: %v", err)
	}
	if updatedPrefs.QuietHoursJSON == nil || *updatedPrefs.QuietHoursJSON != qh {
		t.Fatalf("QuietHoursJSON = %v, want %q", updatedPrefs.QuietHoursJSON, qh)
	}
	if updatedPrefs.DigestScheduleJSON == nil || *updatedPrefs.DigestScheduleJSON != ds {
		t.Fatalf("DigestScheduleJSON = %v, want %q", updatedPrefs.DigestScheduleJSON, ds)
	}

	// Channels CRUD + RSS token lookup
	tokHash := "rss-sha256-hash"
	rssCh, err := d.CreateNotificationChannel(ctx, NotificationChannel{
		UserID:       adminID,
		Name:         "Breaking RSS",
		ChannelType:  "rss",
		ConfigJSON:   `{"title":"Breaking Alerts"}`,
		RSSTokenHash: &tokHash,
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("CreateNotificationChannel rss: %v", err)
	}
	foundRSS, err := d.GetNotificationChannelByRSSTokenHash(ctx, tokHash)
	if err != nil || foundRSS.ID != rssCh.ID {
		t.Fatalf("GetNotificationChannelByRSSTokenHash unexpected: %+v err=%v", foundRSS, err)
	}

	// Disabling hides channel from token lookup
	rssCh.Enabled = false
	if _, err := d.UpdateNotificationChannel(ctx, rssCh); err != nil {
		t.Fatalf("UpdateNotificationChannel disable: %v", err)
	}
	if _, err := d.GetNotificationChannelByRSSTokenHash(ctx, tokHash); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected disabled RSS channel ErrNotFound, got %v", err)
	}
	rssCh.Enabled = true
	if _, err := d.UpdateNotificationChannel(ctx, rssCh); err != nil {
		t.Fatalf("UpdateNotificationChannel enable: %v", err)
	}

	channels, err := d.ListNotificationChannels(ctx, adminID)
	if err != nil || len(channels) != 1 {
		t.Fatalf("ListNotificationChannels len=%d err=%v", len(channels), err)
	}

	// Alert Rules CRUD + trigger timestamp
	rule, err := d.CreateAlertRule(ctx, AlertRule{
		UserID:            adminID,
		Name:              "Chip News",
		Enabled:           true,
		CriteriaJSON:      `{"keywords":["semiconductor"]}`,
		ChannelIDsJSON:    `["` + rssCh.ID + `"]`,
		AutoArchive:       true,
		AutoArchiveFormat: "markdown",
		CooldownSeconds:   1800,
	})
	if err != nil {
		t.Fatalf("CreateAlertRule: %v", err)
	}
	enabledRules, err := d.ListEnabledAlertRules(ctx)
	if err != nil || len(enabledRules) != 1 {
		t.Fatalf("ListEnabledAlertRules len=%d err=%v", len(enabledRules), err)
	}
	now := time.Now().UTC().Unix()
	if err := d.TouchAlertRuleTriggered(ctx, rule.ID, now); err != nil {
		t.Fatalf("TouchAlertRuleTriggered: %v", err)
	}
	gotRule, err := d.GetAlertRule(ctx, adminID, rule.ID)
	if err != nil || gotRule.LastTriggeredAt == nil || *gotRule.LastTriggeredAt != now {
		t.Fatalf("expected last_triggered_at=%d, got %+v err=%v", now, gotRule, err)
	}

	// Cluster + Deliveries + Dedupe + RSS cluster query
	_ = d.UpsertCluster(ctx, Cluster{
		ID:               "cl-1",
		Headline:         "New Semiconductor Fab Announced",
		PrimaryCategory:  "technology",
		ArticleCount:     3,
		FirstPublishedAt: now - 300,
		LastPublishedAt:  now - 60,
	})
	_, err = d.CreateAlertDelivery(ctx, AlertDelivery{
		UserID:    adminID,
		RuleID:    &rule.ID,
		ChannelID: &rssCh.ID,
		ClusterID: ptrStr("cl-1"),
		DedupeKey: "cluster:cl-1:tier:0:bs:none",
		Status:    "sent",
		SentAt:    &now,
		CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("CreateAlertDelivery: %v", err)
	}
	dup, err := d.HasDeliveryByDedupeKey(ctx, rule.ID, "cluster:cl-1:tier:0:bs:none")
	if err != nil || !dup {
		t.Fatalf("expected dedupe hit=true, got %v err=%v", dup, err)
	}
	miss, err := d.HasDeliveryByDedupeKey(ctx, rule.ID, "cluster:cl-1:tier:1:bs:none")
	if err != nil || miss {
		t.Fatalf("expected dedupe hit=false, got %v err=%v", miss, err)
	}

	// Digest dedupe
	_, err = d.CreateAlertDelivery(ctx, AlertDelivery{
		UserID:    adminID,
		ChannelID: &rssCh.ID,
		DedupeKey: "digest:2026-12-18:morning",
		Status:    "sent",
		SentAt:    &now,
		CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("CreateAlertDelivery digest: %v", err)
	}
	hasDigest, err := d.HasDigestDelivery(ctx, adminID, "digest:2026-12-18:morning")
	if err != nil || !hasDigest {
		t.Fatalf("expected digest dedupe true, got %v err=%v", hasDigest, err)
	}

	// RSS clusters query returns only cluster-linked sent deliveries
	rssClusters, err := d.ListClustersForRSSChannel(ctx, rssCh.ID, 10)
	if err != nil || len(rssClusters) != 1 || rssClusters[0].ID != "cl-1" {
		t.Fatalf("ListClustersForRSSChannel unexpected: %+v err=%v", rssClusters, err)
	}

	// Enriched delivery log includes rule/channel/cluster names
	deliveries, err := d.ListAlertDeliveries(ctx, adminID, 10)
	if err != nil || len(deliveries) != 2 {
		t.Fatalf("ListAlertDeliveries len=%d err=%v", len(deliveries), err)
	}
	var sawEnriched bool
	for _, del := range deliveries {
		if del.RuleName != nil && *del.RuleName == "Chip News" &&
			del.ChannelName != nil && *del.ChannelName == "Breaking RSS" &&
			del.ClusterHeadline != nil && *del.ClusterHeadline == "New Semiconductor Fab Announced" {
			sawEnriched = true
		}
	}
	if !sawEnriched {
		t.Fatalf("expected enriched delivery metadata, got %+v", deliveries)
	}

	// Delete rule & channel cleanly
	if err := d.DeleteAlertRule(ctx, adminID, rule.ID); err != nil {
		t.Fatalf("DeleteAlertRule: %v", err)
	}
	if err := d.DeleteNotificationChannel(ctx, adminID, rssCh.ID); err != nil {
		t.Fatalf("DeleteNotificationChannel: %v", err)
	}
}

func ptrStr(s string) *string { return &s }
