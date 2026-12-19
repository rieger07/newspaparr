package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"net/smtp"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/newspaparr/newspaparr/internal/db"
	"github.com/newspaparr/newspaparr/internal/vault"
)

func strPtr(s string) *string { return &s }

func openTestDB(t *testing.T) *db.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	d, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func newTestVault(t *testing.T) *vault.Vault {
	t.Helper()
	key := make([]byte, vault.KeySize)
	for i := range key {
		key[i] = byte(i + 1)
	}
	v, err := vault.New(key)
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}
	return v
}

func storeSecret(t *testing.T, d *db.DB, v *vault.Vault, userID, scope, keyName, plaintext string) {
	t.Helper()
	env, err := v.Encrypt(userID, scope, keyName, 1, []byte(plaintext))
	if err != nil {
		t.Fatalf("vault.Encrypt: %v", err)
	}
	_, err = d.UpsertVaultSecret(context.Background(), db.VaultSecretRecord{
		VaultSecretMeta: db.VaultSecretMeta{
			Scope:      scope,
			KeyName:    keyName,
			KeyVersion: env.KeyVersion,
		},
		UserID:     userID,
		Nonce:      env.Nonce,
		Ciphertext: env.Ciphertext,
	})
	if err != nil {
		t.Fatalf("UpsertVaultSecret: %v", err)
	}
}

func TestParseAndMatchesCluster(t *testing.T) {
	left := "left"
	cl := db.Cluster{
		ID:                 "cl-1",
		Headline:           "Major Semiconductor Export Policy Announced",
		PrimaryCategory:    "technology",
		KeywordsJSON:       `["chips","supply chain"]`,
		EntitiesJSON:       `["TSMC","Department of Commerce"]`,
		CountedSourceCount: 6,
		VelocityScore:      3.5,
		BlindspotSide:      &left,
	}
	sources := []string{"src-reuters", "src-ap"}

	// Default match_mode ("any") + case-insensitive keyword match against headline & keywords.
	c, err := ParseCriteria(`{"keywords":["semiconductor","robotics"]}`)
	if err != nil {
		t.Fatalf("ParseCriteria: %v", err)
	}
	if c.MatchMode != "any" {
		t.Fatalf("default match_mode = %q, want any", c.MatchMode)
	}
	if !MatchesCluster(c, cl, sources) {
		t.Fatal("expected any keyword match")
	}

	// match_mode "all": one missing should fail, all present (across headline+keywords+entities) should pass.
	cAllMiss, _ := ParseCriteria(`{"keywords":["semiconductor","robotics"],"match_mode":"all"}`)
	if MatchesCluster(cAllMiss, cl, sources) {
		t.Fatal("expected all keyword match to fail when missing term")
	}
	cAllHit, _ := ParseCriteria(`{"keywords":["SEMICONDUCTOR","supply chain","tsmc"],"match_mode":"all"}`)
	if !MatchesCluster(cAllHit, cl, sources) {
		t.Fatal("expected all keyword match across headline+keywords+entities")
	}

	// Exclude keywords override positive match.
	cExcl, _ := ParseCriteria(`{"keywords":["semiconductor"],"exclude_keywords":["export"]}`)
	if MatchesCluster(cExcl, cl, sources) {
		t.Fatal("expected exclude_keywords to block match")
	}

	// Entities filter.
	if !MatchesCluster(RuleCriteria{Entities: []string{"tsmc"}}, cl, sources) {
		t.Fatal("expected entity match")
	}
	if MatchesCluster(RuleCriteria{Entities: []string{"nvidia"}}, cl, sources) {
		t.Fatal("expected entity mismatch")
	}

	// Categories filter.
	if !MatchesCluster(RuleCriteria{Categories: []string{"Technology"}}, cl, sources) {
		t.Fatal("expected category match")
	}
	if MatchesCluster(RuleCriteria{Categories: []string{"sports"}}, cl, sources) {
		t.Fatal("expected category mismatch")
	}

	// SourceIDs filter.
	if !MatchesCluster(RuleCriteria{SourceIDs: []string{"src-ap"}}, cl, sources) {
		t.Fatal("expected source_ids match")
	}
	if MatchesCluster(RuleCriteria{SourceIDs: []string{"src-other"}}, cl, sources) {
		t.Fatal("expected source_ids mismatch")
	}

	// MinSources & MinVelocity.
	if !MatchesCluster(RuleCriteria{MinSources: 6, MinVelocity: 3.5}, cl, sources) {
		t.Fatal("expected boundary min_sources/min_velocity match")
	}
	if MatchesCluster(RuleCriteria{MinSources: 7}, cl, sources) {
		t.Fatal("expected min_sources mismatch")
	}
	if MatchesCluster(RuleCriteria{MinVelocity: 3.6}, cl, sources) {
		t.Fatal("expected min_velocity mismatch")
	}

	// Blindspot flags.
	if !MatchesCluster(RuleCriteria{BlindspotOnly: true, BlindspotSide: "left"}, cl, sources) {
		t.Fatal("expected blindspot left match")
	}
	if MatchesCluster(RuleCriteria{BlindspotOnly: true, BlindspotSide: "right"}, cl, sources) {
		t.Fatal("expected blindspot right mismatch")
	}
	noBS := cl
	noBS.BlindspotSide = nil
	if MatchesCluster(RuleCriteria{BlindspotOnly: true}, noBS, sources) {
		t.Fatal("expected blindspot_only to reject non-blindspot cluster")
	}

	// Invalid criteria rejected.
	if _, err := ParseCriteria(`{"match_mode":"xor"}`); err == nil {
		t.Fatal("expected error for invalid match_mode")
	}
	if _, err := ParseCriteria(`{"blindspot_side":"center"}`); err == nil {
		t.Fatal("expected error for invalid blindspot_side")
	}

	// Dedupe key format.
	if got := BuildDedupeKey(cl); got != "cluster:cl-1:tier:1:bs:left" {
		t.Fatalf("BuildDedupeKey = %q, want cluster:cl-1:tier:1:bs:left", got)
	}
	if got := BuildDedupeKey(noBS); got != "cluster:cl-1:tier:1:bs:none" {
		t.Fatalf("BuildDedupeKey(noBS) = %q, want cluster:cl-1:tier:1:bs:none", got)
	}
}

func TestIsQuiet(t *testing.T) {
	// Same-day window in UTC: 09:00 -> 17:00
	sameDay := &QuietHours{TZ: "UTC", Start: "09:00", End: "17:00"}
	if !IsQuiet(sameDay, time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)) {
		t.Fatal("expected 09:00 to be inside 09:00-17:00")
	}
	if !IsQuiet(sameDay, time.Date(2026, 12, 19, 16, 59, 0, 0, time.UTC)) {
		t.Fatal("expected 16:59 to be inside 09:00-17:00")
	}
	if IsQuiet(sameDay, time.Date(2026, 12, 19, 17, 0, 0, 0, time.UTC)) {
		t.Fatal("expected 17:00 to be outside 09:00-17:00")
	}

	// Overnight wrap in America/New_York (EST = UTC-5 in December): 22:00 -> 07:00
	overnight := &QuietHours{TZ: "America/New_York", Start: "22:00", End: "07:00"}
	// 04:00 UTC == 23:00 EST (quiet)
	if !IsQuiet(overnight, time.Date(2026, 12, 19, 4, 0, 0, 0, time.UTC)) {
		t.Fatal("expected 23:00 EST (04:00 UTC) to be quiet")
	}
	// 11:30 UTC == 06:30 EST (quiet)
	if !IsQuiet(overnight, time.Date(2026, 12, 19, 11, 30, 0, 0, time.UTC)) {
		t.Fatal("expected 06:30 EST (11:30 UTC) to be quiet")
	}
	// 12:00 UTC == 07:00 EST (not quiet)
	if IsQuiet(overnight, time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)) {
		t.Fatal("expected 07:00 EST (12:00 UTC) not to be quiet")
	}
	// 20:00 UTC == 15:00 EST (not quiet)
	if IsQuiet(overnight, time.Date(2026, 12, 19, 20, 0, 0, 0, time.UTC)) {
		t.Fatal("expected 15:00 EST (20:00 UTC) not to be quiet")
	}

	// Nil / empty / invalid TZ fallback to UTC.
	if IsQuiet(nil, time.Now()) {
		t.Fatal("expected nil QuietHours to return false")
	}
	fallback := &QuietHours{TZ: "Not/A_Zone", Start: "01:00", End: "02:00"}
	if !IsQuiet(fallback, time.Date(2026, 12, 19, 1, 30, 0, 0, time.UTC)) {
		t.Fatal("expected invalid timezone to fall back to UTC")
	}
}

func TestGenerateRSSTokenAndRenderRSSFeed(t *testing.T) {
	tok, hash, err := GenerateRSSToken()
	if err != nil {
		t.Fatalf("GenerateRSSToken: %v", err)
	}
	if !strings.HasPrefix(tok, "np_rss_") || len(tok) != len("np_rss_")+32 {
		t.Fatalf("unexpected token format: %q", tok)
	}
	sum := sha256.Sum256([]byte(tok))
	if hash != hex.EncodeToString(sum[:]) {
		t.Fatalf("hash mismatch: got %q", hash)
	}

	pubTime := time.Date(2026, 12, 19, 10, 15, 0, 0, time.UTC)
	bs := "right"
	data, err := RenderRSSFeed("My Alerts", "https://news.example.com", "Alert feed", []db.Cluster{
		{
			ID:                 "cl-rss-1",
			Headline:           "Energy Grid Bill Passes Senate",
			PrimaryCategory:    "politics",
			ArticleCount:       7,
			CountedSourceCount: 5,
			LeftCount:          2,
			LeanLeftCount:      1,
			CenterCount:        2,
			LeanRightCount:     0,
			RightCount:         0,
			BlindspotSide:      &bs,
			VelocityScore:      2.4,
			LastPublishedAt:    pubTime.Unix(),
		},
	}, "https://news.example.com/")
	if err != nil {
		t.Fatalf("RenderRSSFeed: %v", err)
	}

	var parsed struct {
		Version string `xml:"version,attr"`
		Channel struct {
			Title string `xml:"title"`
			Items []struct {
				Title       string `xml:"title"`
				Link        string `xml:"link"`
				Description string `xml:"description"`
				GUID        string `xml:"guid"`
				PubDate     string `xml:"pubDate"`
				Category    string `xml:"category"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if err := xml.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("xml.Unmarshal RSS: %v\n%s", err, string(data))
	}
	if parsed.Version != "2.0" || parsed.Channel.Title != "My Alerts" || len(parsed.Channel.Items) != 1 {
		t.Fatalf("unexpected parsed RSS: %+v", parsed)
	}
	it := parsed.Channel.Items[0]
	if it.Title != "Energy Grid Bill Passes Senate" {
		t.Fatalf("item title = %q", it.Title)
	}
	if it.GUID != "newspaparr:cluster:cl-rss-1" {
		t.Fatalf("item guid = %q", it.GUID)
	}
	if it.PubDate != pubTime.Format(time.RFC1123Z) {
		t.Fatalf("item pubDate = %q, want %q", it.PubDate, pubTime.Format(time.RFC1123Z))
	}
	for _, want := range []string{"5 independent", "Left 2", "Center 2", "Blindspot: right"} {
		if !strings.Contains(it.Description, want) {
			t.Fatalf("description %q missing %q", it.Description, want)
		}
	}
}

func TestDispatchers(t *testing.T) {
	ctx := context.Background()
	msg := AlertMessage{
		Title:         "Alert Title",
		Body:          "Alert body text",
		URL:           "https://news.example.com/story/1",
		Category:      "world",
		ClusterID:     "cl-42",
		SourceCount:   5,
		VelocityScore: 1.8,
		SentAt:        time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC),
	}

	// SendNtfy
	t.Run("ntfy", func(t *testing.T) {
		var gotPath, gotAuth, gotTitle, gotPrio, gotTags, gotClick, gotBody string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			gotAuth = r.Header.Get("Authorization")
			gotTitle = r.Header.Get("Title")
			gotPrio = r.Header.Get("Priority")
			gotTags = r.Header.Get("Tags")
			gotClick = r.Header.Get("Click")
			b, _ := io.ReadAll(r.Body)
			gotBody = string(b)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		err := SendNtfy(ctx, srv.Client(), map[string]any{
			"url":      srv.URL,
			"topic":    "breaking",
			"priority": "high",
			"tags":     []any{"news", "alert"},
		}, "tok-secret", msg)
		if err != nil {
			t.Fatalf("SendNtfy: %v", err)
		}
		if gotPath != "/breaking" || gotAuth != "Bearer tok-secret" || gotTitle != msg.Title ||
			gotPrio != "high" || gotTags != "news,alert" || gotClick != msg.URL || !strings.Contains(gotBody, msg.Body) {
			t.Fatalf("unexpected ntfy request: path=%q auth=%q title=%q prio=%q tags=%q click=%q body=%q",
				gotPath, gotAuth, gotTitle, gotPrio, gotTags, gotClick, gotBody)
		}
	})

	// SendWebhook with HMAC-SHA256 verification
	t.Run("webhook", func(t *testing.T) {
		const secret = "whsec_test_123"
		var gotSig string
		var gotBody []byte
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotSig = r.Header.Get("X-Newspaparr-Signature")
			gotBody, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusNoContent)
		}))
		defer srv.Close()

		if err := SendWebhook(ctx, srv.Client(), map[string]any{"url": srv.URL}, secret, msg); err != nil {
			t.Fatalf("SendWebhook: %v", err)
		}
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(gotBody)
		wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		if gotSig != wantSig {
			t.Fatalf("signature = %q, want %q", gotSig, wantSig)
		}
		var decoded AlertMessage
		if err := json.Unmarshal(gotBody, &decoded); err != nil || decoded.ClusterID != "cl-42" {
			t.Fatalf("unexpected webhook JSON: %s err=%v", gotBody, err)
		}
	})

	// SendApprise
	t.Run("apprise", func(t *testing.T) {
		var gotAuth string
		var gotPayload map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			_ = json.NewDecoder(r.Body).Decode(&gotPayload)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		err := SendApprise(ctx, srv.Client(), map[string]any{
			"url":  srv.URL + "/notify",
			"urls": []string{"mailto://a@b.com", "ntfy://example.com/topic"},
		}, "app-key", msg)
		if err != nil {
			t.Fatalf("SendApprise: %v", err)
		}
		if gotAuth != "Bearer app-key" || gotPayload["title"] != msg.Title ||
			gotPayload["urls"] != "mailto://a@b.com,ntfy://example.com/topic" {
			t.Fatalf("unexpected apprise request: auth=%q payload=%+v", gotAuth, gotPayload)
		}
	})

	// SendSMTP
	t.Run("smtp", func(t *testing.T) {
		var gotAddr, gotFrom string
		var gotTo []string
		var gotMsg string
		var gotAuth smtp.Auth
		mockSend := func(addr string, a smtp.Auth, from string, to []string, raw []byte) error {
			gotAddr = addr
			gotAuth = a
			gotFrom = from
			gotTo = to
			gotMsg = string(raw)
			return nil
		}

		msgWithCRLF := msg
		msgWithCRLF.Title = "Injected\r\nBcc: evil@example.com"
		err := SendSMTP(map[string]any{
			"host":     "smtp.example.com",
			"port":     587,
			"username": "mailer",
			"from":     "alerts@example.com",
			"to":       "one@example.com, two@example.com",
		}, "pw123", msgWithCRLF, mockSend)
		if err != nil {
			t.Fatalf("SendSMTP: %v", err)
		}
		if gotAddr != "smtp.example.com:587" || gotAuth == nil || gotFrom != "alerts@example.com" || len(gotTo) != 2 {
			t.Fatalf("unexpected smtp params: addr=%q from=%q to=%v auth=%v", gotAddr, gotFrom, gotTo, gotAuth)
		}
		if strings.Contains(gotMsg, "\r\nBcc:") {
			t.Fatalf("CRLF injection was not stripped: %q", gotMsg)
		}
		if !strings.Contains(gotMsg, "MIME-Version: 1.0\r\n") || !strings.Contains(gotMsg, msg.Body) {
			t.Fatalf("unexpected RFC 5322 message: %q", gotMsg)
		}
	})
}

func TestShoutrrrURLs(t *testing.T) {
	ctx := context.Background()
	msg := AlertMessage{
		Title: "Breaking",
		Body:  "Story update",
		URL:   "https://news.example.com/1",
	}

	var mu sync.Mutex
	seen := make([]string, 0, 8)
	var telegramChats []string
	var pushoverForm url.Values

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, r.URL.RequestURI())
		if strings.HasPrefix(r.URL.Path, "/bot") {
			var p map[string]any
			_ = json.Unmarshal(body, &p)
			if cid, ok := p["chat_id"].(string); ok {
				telegramChats = append(telegramChats, cid)
			}
		}
		if r.URL.Path == "/1/messages.json" {
			pushoverForm, _ = url.ParseQuery(string(body))
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	bases := ShoutrrrBases{
		Discord:  srv.URL,
		Telegram: srv.URL,
		Slack:    srv.URL,
		Pushover: srv.URL,
	}
	u, _ := url.Parse(srv.URL)

	cases := []string{
		"discord://dtoken@123456",
		"telegram://12345:botsec@telegram?chats=111,222",
		"slack://tokA/tokB/tokC",
		"gotify://" + u.Host + "/gtoken?disabletls=yes",
		"pushover://shoutrrr:apiTok123@userKey456/",
		"ntfy://" + u.Host + "/alerts?scheme=http",
	}
	for _, raw := range cases {
		if err := SendShoutrrrURLWithBases(ctx, srv.Client(), raw, msg, bases); err != nil {
			t.Fatalf("SendShoutrrrURLWithBases(%s): %v", raw, err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(telegramChats) != 2 || telegramChats[0] != "111" || telegramChats[1] != "222" {
		t.Fatalf("telegram chats = %v", telegramChats)
	}
	if pushoverForm.Get("token") != "apiTok123" || pushoverForm.Get("user") != "userKey456" {
		t.Fatalf("pushover form = %v", pushoverForm)
	}
	for _, want := range []string{
		"/api/webhooks/123456/dtoken",
		"/bot12345:botsec/sendMessage",
		"/services/tokA/tokB/tokC",
		"/message?token=gtoken",
		"/1/messages.json",
		"/alerts",
	} {
		found := false
		for _, s := range seen {
			if s == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected request %q in %v", want, seen)
		}
	}
}

func TestEngineFullLifecycle(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	v := newTestVault(t)

	userID, err := d.EnsureDefaultAdmin(ctx, "admin", nil)
	if err != nil {
		t.Fatalf("EnsureDefaultAdmin: %v", err)
	}

	src, err := d.UpsertSource(ctx, db.Source{
		ID:          "src-1",
		DisplayName: "Example Wire",
		Domain:      "wire.example.com",
		DefaultLean: "center",
	})
	if err != nil {
		t.Fatalf("UpsertSource: %v", err)
	}

	var webhookHits atomic.Int32
	var lastSig string
	var sigMu sync.Mutex
	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webhookHits.Add(1)
		sigMu.Lock()
		lastSig = r.Header.Get("X-Newspaparr-Signature")
		sigMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer hookSrv.Close()

	// Store secret under prefix scope to verify vault scope fallback resolution.
	storeSecret(t, d, v, userID, "webhook", "signing", "my-wh-secret")

	whCh, err := d.CreateNotificationChannel(ctx, db.NotificationChannel{
		UserID:      userID,
		Name:        "Webhook",
		ChannelType: "webhook",
		ConfigJSON:  `{"url":"` + hookSrv.URL + `"}`,
		SecretRef:   strPtr("webhook.signing"),
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("CreateNotificationChannel webhook: %v", err)
	}
	_, rssHash, _ := GenerateRSSToken()
	rssCh, err := d.CreateNotificationChannel(ctx, db.NotificationChannel{
		UserID:       userID,
		Name:         "Alerts RSS",
		ChannelType:  "rss",
		ConfigJSON:   `{"title":"Alerts"}`,
		RSSTokenHash: &rssHash,
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("CreateNotificationChannel rss: %v", err)
	}

	rule, err := d.CreateAlertRule(ctx, db.AlertRule{
		UserID:            userID,
		Name:              "Chip Alerts",
		Enabled:           true,
		CriteriaJSON:      `{"keywords":["semiconductor"]}`,
		ChannelIDsJSON:    `["` + whCh.ID + `","` + rssCh.ID + `"]`,
		AutoArchive:       true,
		AutoArchiveFormat: "both",
		CooldownSeconds:   600,
	})
	if err != nil {
		t.Fatalf("CreateAlertRule: %v", err)
	}

	// Create cluster and linked article.
	baseNow := time.Date(2026, 12, 19, 14, 0, 0, 0, time.UTC)
	cl := db.Cluster{
		ID:                 "cl-life",
		Headline:           "Semiconductor Output Surges",
		PrimaryCategory:    "technology",
		ArticleCount:       3,
		CountedSourceCount: 3,
		FirstPublishedAt:   baseNow.Add(-1 * time.Hour).Unix(),
		LastPublishedAt:    baseNow.Add(-10 * time.Minute).Unix(),
	}
	if err := d.UpsertCluster(ctx, cl); err != nil {
		t.Fatalf("UpsertCluster: %v", err)
	}
	artID := "art-1"
	if _, err := d.InsertArticleIfNew(ctx, db.Article{
		ID:            artID,
		SourceID:      src.ID,
		ClusterID:     &cl.ID,
		CanonicalURL:  "https://wire.example.com/semiconductor-output",
		Headline:      cl.Headline,
		ContentSHA256: "sha-life-1",
		PublishedAt:   cl.LastPublishedAt,
		FetchedAt:     baseNow.Unix(),
	}); err != nil {
		t.Fatalf("InsertArticleIfNew: %v", err)
	}
	cl.HeadlineArticleID = &artID
	if err := d.UpsertCluster(ctx, cl); err != nil {
		t.Fatalf("UpsertCluster headline article: %v", err)
	}

	var archived []string
	var events []string
	currentTime := baseNow
	eng := NewEngine(
		d, v, hookSrv.Client(), nil,
		func(_ context.Context, uid, aid, format string) {
			archived = append(archived, uid+":"+aid+":"+format)
		},
		func(eventType string, _ any) {
			events = append(events, eventType)
		},
	)
	eng.now = func() time.Time { return currentTime }

	// 1. Initial match -> webhook + RSS sent, vault secret signed, auto-archive invoked, alert.fired emitted.
	if err := eng.EvaluateCluster(ctx, cl.ID); err != nil {
		t.Fatalf("EvaluateCluster initial: %v", err)
	}
	if webhookHits.Load() != 1 {
		t.Fatalf("webhook hits = %d, want 1", webhookHits.Load())
	}
	sigMu.Lock()
	if !strings.HasPrefix(lastSig, "sha256=") {
		t.Fatalf("expected signed webhook header, got %q", lastSig)
	}
	sigMu.Unlock()
	if len(archived) != 1 || archived[0] != userID+":art-1:both" {
		t.Fatalf("archived = %v", archived)
	}
	if len(events) != 1 || events[0] != "alert.fired" {
		t.Fatalf("events = %v", events)
	}

	// 2. Duplicate evaluation -> suppressed (even after cooldown).
	currentTime = baseNow.Add(15 * time.Minute)
	if err := eng.EvaluateCluster(ctx, cl.ID); err != nil {
		t.Fatalf("EvaluateCluster dup: %v", err)
	}
	if webhookHits.Load() != 1 {
		t.Fatalf("expected dup suppressed, webhook hits = %d", webhookHits.Load())
	}

	// 3. Material tier upgrade (counted_source_count 3 -> 5, tier 0 -> 1) blocked during cooldown.
	currentTime = baseNow.Add(2 * time.Minute)
	cl.CountedSourceCount = 5
	if err := d.UpsertCluster(ctx, cl); err != nil {
		t.Fatalf("UpsertCluster tier 1: %v", err)
	}
	if err := eng.EvaluateCluster(ctx, cl.ID); err != nil {
		t.Fatalf("EvaluateCluster cooldown: %v", err)
	}
	if webhookHits.Load() != 1 {
		t.Fatalf("expected cooldown block, webhook hits = %d", webhookHits.Load())
	}

	// 4. After cooldown expires -> tier 1 fires.
	currentTime = baseNow.Add(11 * time.Minute)
	if err := eng.EvaluateCluster(ctx, cl.ID); err != nil {
		t.Fatalf("EvaluateCluster tier 1 post-cooldown: %v", err)
	}
	if webhookHits.Load() != 2 {
		t.Fatalf("expected tier 1 to fire after cooldown, webhook hits = %d", webhookHits.Load())
	}

	// 5. Quiet hours suppression: webhook suppressed, RSS still recorded as sent.
	qhJSON := `{"tz":"UTC","start":"22:00","end":"07:00"}`
	prefs, _ := d.GetUserPreferences(ctx, userID)
	prefs.QuietHoursJSON = &qhJSON
	if _, err := d.UpdateUserPreferences(ctx, prefs); err != nil {
		t.Fatalf("UpdateUserPreferences: %v", err)
	}
	currentTime = time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC)
	cl.CountedSourceCount = 10 // tier 2
	if err := d.UpsertCluster(ctx, cl); err != nil {
		t.Fatalf("UpsertCluster tier 2: %v", err)
	}
	if err := eng.EvaluateCluster(ctx, cl.ID); err != nil {
		t.Fatalf("EvaluateCluster quiet hours: %v", err)
	}
	if webhookHits.Load() != 2 {
		t.Fatalf("expected webhook suppressed during quiet hours, hits = %d", webhookHits.Load())
	}

	deliveries, err := d.ListAlertDeliveries(ctx, userID, 50)
	if err != nil {
		t.Fatalf("ListAlertDeliveries: %v", err)
	}
	var sawTier2Suppressed, sawTier2RSSSent bool
	for _, del := range deliveries {
		if del.DedupeKey == "cluster:cl-life:tier:2:bs:none" && del.ChannelID != nil {
			if *del.ChannelID == whCh.ID && del.Status == "suppressed" {
				sawTier2Suppressed = true
			}
			if *del.ChannelID == rssCh.ID && del.Status == "sent" {
				sawTier2RSSSent = true
			}
		}
	}
	if !sawTier2Suppressed || !sawTier2RSSSent {
		t.Fatalf("expected tier 2 webhook suppressed and rss sent; suppressed=%v rssSent=%v deliveries=%+v",
			sawTier2Suppressed, sawTier2RSSSent, deliveries)
	}

	// Verify last_triggered_at updated.
	gotRule, err := d.GetAlertRule(ctx, userID, rule.ID)
	if err != nil || gotRule.LastTriggeredAt == nil || *gotRule.LastTriggeredAt != currentTime.Unix() {
		t.Fatalf("unexpected rule last_triggered_at: %+v err=%v", gotRule, err)
	}

	// 6. TestChannel works for webhook and rss.
	if err := eng.TestChannel(ctx, userID, whCh.ID); err != nil {
		t.Fatalf("TestChannel webhook: %v", err)
	}
	if err := eng.TestChannel(ctx, userID, rssCh.ID); err != nil {
		t.Fatalf("TestChannel rss: %v", err)
	}
	if webhookHits.Load() != 3 {
		t.Fatalf("expected test webhook hit, hits = %d", webhookHits.Load())
	}

	// 7. SendDigest includes recent cluster and records delivery.
	sent, failed, clustersIncluded, err := eng.SendDigest(ctx, userID, []string{whCh.ID, rssCh.ID}, "morning")
	if err != nil {
		t.Fatalf("SendDigest: %v", err)
	}
	if sent != 2 || failed != 0 || clustersIncluded != 1 {
		t.Fatalf("SendDigest = (sent=%d, failed=%d, clusters=%d), want (2, 0, 1)", sent, failed, clustersIncluded)
	}
	if webhookHits.Load() != 4 {
		t.Fatalf("expected digest webhook hit, hits = %d", webhookHits.Load())
	}

	// 8. checkScheduledDigests deduplicates the already-sent morning slot for the same day.
	dsJSON := `{"tz":"UTC","morning":"23:00","evening":"23:15","channel_ids":["` + whCh.ID + `"],"enabled":true}`
	prefs.DigestScheduleJSON = &dsJSON
	if _, err := d.UpdateUserPreferences(ctx, prefs); err != nil {
		t.Fatalf("UpdateUserPreferences digest: %v", err)
	}
	eng.checkScheduledDigests(ctx, currentTime)
	if webhookHits.Load() != 4 {
		t.Fatalf("expected morning digest dedupe, hits = %d", webhookHits.Load())
	}
	// Evening slot fires once.
	evening := time.Date(2026, 12, 19, 23, 15, 0, 0, time.UTC)
	eng.checkScheduledDigests(ctx, evening)
	eng.checkScheduledDigests(ctx, evening)
	if webhookHits.Load() != 5 {
		t.Fatalf("expected evening digest to fire once, hits = %d", webhookHits.Load())
	}
}
