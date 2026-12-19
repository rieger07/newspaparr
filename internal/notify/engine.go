package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/newspaparr/newspaparr/internal/db"
	"github.com/newspaparr/newspaparr/internal/vault"
)

// Engine evaluates alert rules against clusters, dispatches notifications,
// enforces deduplication/cooldown/quiet hours, and runs scheduled digests.
type Engine struct {
	db            *db.DB
	vault         *vault.Vault
	httpClient    *http.Client
	smtpSend      SMTPSendFunc
	onAutoArchive func(ctx context.Context, userID, articleID, format string)
	onEvent       func(eventType string, payload any)
	now           func() time.Time
}

// NewEngine creates a new notification Engine.
func NewEngine(
	database *db.DB,
	v *vault.Vault,
	client *http.Client,
	smtpSend SMTPSendFunc,
	onAutoArchive func(ctx context.Context, userID, articleID, format string),
	onEvent func(eventType string, payload any),
) *Engine {
	if client == nil {
		client = &http.Client{Timeout: defaultHTTPTimeout}
	}
	return &Engine{
		db:            database,
		vault:         v,
		httpClient:    client,
		smtpSend:      smtpSend,
		onAutoArchive: onAutoArchive,
		onEvent:       onEvent,
		now:           func() time.Time { return time.Now().UTC() },
	}
}

// EvaluateCluster evaluates all enabled alert rules against clusterID.
func (e *Engine) EvaluateCluster(ctx context.Context, clusterID string) error {
	cl, err := e.db.GetCluster(ctx, clusterID)
	if err != nil {
		return fmt.Errorf("load cluster %s: %w", clusterID, err)
	}

	articles, err := e.db.ListClusterArticles(ctx, clusterID)
	if err != nil {
		return fmt.Errorf("list cluster articles %s: %w", clusterID, err)
	}

	sourceSet := make(map[string]struct{}, len(articles))
	sourceIDs := make([]string, 0, len(articles))
	var headlineArticleID, headlineURL string
	if cl.HeadlineArticleID != nil {
		headlineArticleID = strings.TrimSpace(*cl.HeadlineArticleID)
	}
	for _, a := range articles {
		if a.SourceID != "" {
			if _, seen := sourceSet[a.SourceID]; !seen {
				sourceSet[a.SourceID] = struct{}{}
				sourceIDs = append(sourceIDs, a.SourceID)
			}
		}
		if headlineArticleID == "" {
			headlineArticleID = a.ID
		}
		if headlineURL == "" && a.ID == headlineArticleID {
			headlineURL = a.CanonicalURL
		}
	}
	if headlineURL == "" && len(articles) > 0 {
		headlineURL = articles[0].CanonicalURL
	}

	rules, err := e.db.ListEnabledAlertRules(ctx)
	if err != nil {
		return fmt.Errorf("list enabled alert rules: %w", err)
	}
	if len(rules) == 0 {
		return nil
	}

	now := e.now().UTC()
	nowUnix := now.Unix()
	dedupeKey := BuildDedupeKey(cl)
	bsSide := clusterBlindspotSide(cl)

	msg := AlertMessage{
		Title:         cl.Headline,
		Body:          formatClusterSummary(cl),
		URL:           headlineURL,
		Category:      cl.PrimaryCategory,
		ClusterID:     cl.ID,
		BlindspotSide: bsSide,
		SourceCount:   cl.CountedSourceCount,
		VelocityScore: cl.VelocityScore,
		SentAt:        now,
	}

	quietCache := make(map[string]*QuietHours)
	channelCache := make(map[string]map[string]db.NotificationChannel)

	for _, rule := range rules {
		criteria, err := ParseCriteria(rule.CriteriaJSON)
		if err != nil {
			continue
		}
		if !MatchesCluster(criteria, cl, sourceIDs) {
			continue
		}

		// Respect per-rule cooldown window.
		if rule.CooldownSeconds > 0 && rule.LastTriggeredAt != nil {
			if nowUnix-*rule.LastTriggeredAt < int64(rule.CooldownSeconds) {
				continue
			}
		}

		// Deduplicate per (rule, cluster tier + blindspot side).
		dup, err := e.db.HasDeliveryByDedupeKey(ctx, rule.ID, dedupeKey)
		if err != nil {
			return fmt.Errorf("check dedupe for rule %s: %w", rule.ID, err)
		}
		if dup {
			continue
		}

		// Load user quiet hours (cached).
		qh, cached := quietCache[rule.UserID]
		if !cached {
			prefs, err := e.db.GetUserPreferences(ctx, rule.UserID)
			if err == nil && prefs.QuietHoursJSON != nil && strings.TrimSpace(*prefs.QuietHoursJSON) != "" {
				var parsed QuietHours
				if json.Unmarshal([]byte(*prefs.QuietHoursJSON), &parsed) == nil {
					qh = &parsed
				}
			}
			quietCache[rule.UserID] = qh
		}
		quiet := IsQuiet(qh, now)

		// Load user channels (cached).
		userChans, ok := channelCache[rule.UserID]
		if !ok {
			chList, err := e.db.ListNotificationChannels(ctx, rule.UserID)
			if err != nil {
				return fmt.Errorf("list channels for user %s: %w", rule.UserID, err)
			}
			userChans = make(map[string]db.NotificationChannel, len(chList))
			for _, ch := range chList {
				userChans[ch.ID] = ch
			}
			channelCache[rule.UserID] = userChans
		}

		targetIDs := parseStringSliceJSON(rule.ChannelIDsJSON)
		anySent := false
		anyRecorded := false

		for _, chID := range targetIDs {
			ch, exists := userChans[chID]
			if !exists || !ch.Enabled {
				continue
			}

			del := db.AlertDelivery{
				UserID:    rule.UserID,
				RuleID:    ptrString(rule.ID),
				ChannelID: ptrString(ch.ID),
				ClusterID: ptrString(cl.ID),
				DedupeKey: dedupeKey,
				CreatedAt: nowUnix,
			}

			if ch.ChannelType == "rss" {
				// RSS feeds are pull-based and always recorded as sent even during quiet hours.
				del.Status = "sent"
				del.SentAt = ptrInt64(nowUnix)
				if _, err := e.db.CreateAlertDelivery(ctx, del); err != nil {
					return fmt.Errorf("record rss delivery: %w", err)
				}
				anySent = true
				anyRecorded = true
				continue
			}

			if quiet {
				del.Status = "suppressed"
				del.ErrorMessage = ptrString("suppressed by quiet hours")
				if _, err := e.db.CreateAlertDelivery(ctx, del); err != nil {
					return fmt.Errorf("record suppressed delivery: %w", err)
				}
				anyRecorded = true
				continue
			}

			secret, err := e.resolveSecret(ctx, rule.UserID, ch.ChannelType, ch.SecretRef)
			if err == nil {
				err = e.dispatchChannel(ctx, ch, secret, msg)
			}
			if err != nil {
				del.Status = "failed"
				del.ErrorMessage = ptrString(err.Error())
				_, _ = e.db.CreateAlertDelivery(ctx, del)
				continue
			}

			del.Status = "sent"
			del.SentAt = ptrInt64(nowUnix)
			if _, err := e.db.CreateAlertDelivery(ctx, del); err != nil {
				return fmt.Errorf("record sent delivery: %w", err)
			}
			anySent = true
			anyRecorded = true
		}

		if anySent || anyRecorded {
			_ = e.db.TouchAlertRuleTriggered(ctx, rule.ID, nowUnix)
		}
		if anySent {
			if rule.AutoArchive && headlineArticleID != "" && e.onAutoArchive != nil {
				e.onAutoArchive(ctx, rule.UserID, headlineArticleID, rule.AutoArchiveFormat)
			}
			if e.onEvent != nil {
				e.onEvent("alert.fired", map[string]any{
					"rule_id":    rule.ID,
					"rule_name":  rule.Name,
					"user_id":    rule.UserID,
					"cluster_id": cl.ID,
					"headline":   cl.Headline,
					"dedupe_key": dedupeKey,
					"sent_at":    nowUnix,
				})
			}
		}
	}

	return nil
}

// TestChannel dispatches a synthetic test message through the user's channel.
func (e *Engine) TestChannel(ctx context.Context, userID, channelID string) error {
	ch, err := e.db.GetNotificationChannel(ctx, userID, channelID)
	if err != nil {
		return err
	}
	if ch.ChannelType == "rss" {
		return nil
	}

	secret, err := e.resolveSecret(ctx, userID, ch.ChannelType, ch.SecretRef)
	if err != nil {
		return err
	}

	msg := AlertMessage{
		Title:  "Newspaparr test notification",
		Body:   fmt.Sprintf("Channel %q (%s) is configured correctly.", ch.Name, ch.ChannelType),
		SentAt: e.now().UTC(),
	}
	return e.dispatchChannel(ctx, ch, secret, msg)
}

// SendDigest composes a digest from recent top clusters and dispatches it to channelIDs
// (or all enabled channels owned by userID when channelIDs is empty).
func (e *Engine) SendDigest(ctx context.Context, userID string, channelIDs []string, label string) (sent, failed, clustersIncluded int, err error) {
	now := e.now().UTC()
	cleanLabel := strings.ToLower(strings.TrimSpace(label))
	dedupeKey := fmt.Sprintf("digest:manual:%d", now.Unix())
	if cleanLabel != "" {
		dedupeKey = fmt.Sprintf("digest:%s:%s", now.Format("2006-01-02"), cleanLabel)
	}
	return e.sendDigestWithKey(ctx, userID, channelIDs, label, dedupeKey)
}

func (e *Engine) sendDigestWithKey(ctx context.Context, userID string, channelIDs []string, label, dedupeKey string) (sent, failed, clustersIncluded int, err error) {
	now := e.now().UTC()
	since := now.Add(-24 * time.Hour).Unix()

	clusters, err := e.db.ListClusters(ctx, db.ClusterFilter{
		SinceEpoch: since,
		Sort:       "trending",
		Limit:      10,
	})
	if err != nil {
		return 0, 0, 0, fmt.Errorf("list digest clusters: %w", err)
	}
	clustersIncluded = len(clusters)

	title := "Newspaparr Digest"
	if strings.TrimSpace(label) != "" {
		l := strings.TrimSpace(label)
		title = fmt.Sprintf("Newspaparr %s%s Digest", strings.ToUpper(l[:1]), l[1:])
	}

	var body strings.Builder
	if len(clusters) == 0 {
		body.WriteString("No new story clusters in the last 24 hours.")
	} else {
		fmt.Fprintf(&body, "Top %d story clusters from the last 24 hours:\n", len(clusters))
		for i, cl := range clusters {
			line := fmt.Sprintf("%d. %s (%d sources", i+1, cl.Headline, cl.CountedSourceCount)
			if bs := clusterBlindspotSide(cl); bs != "" {
				line += ", blindspot: " + bs
			}
			line += ")"
			body.WriteString("\n" + line)
		}
	}

	msg := AlertMessage{
		Title:       title,
		Body:        body.String(),
		SourceCount: clustersIncluded,
		SentAt:      now,
	}

	allChans, err := e.db.ListNotificationChannels(ctx, userID)
	if err != nil {
		return 0, 0, clustersIncluded, fmt.Errorf("list user channels: %w", err)
	}

	targets := make([]db.NotificationChannel, 0, len(allChans))
	if len(channelIDs) == 0 {
		for _, ch := range allChans {
			if ch.Enabled {
				targets = append(targets, ch)
			}
		}
	} else {
		byID := make(map[string]db.NotificationChannel, len(allChans))
		for _, ch := range allChans {
			byID[ch.ID] = ch
		}
		for _, id := range channelIDs {
			if ch, ok := byID[id]; ok && ch.Enabled {
				targets = append(targets, ch)
			}
		}
	}

	nowUnix := now.Unix()
	for _, ch := range targets {
		del := db.AlertDelivery{
			UserID:    userID,
			ChannelID: ptrString(ch.ID),
			DedupeKey: dedupeKey,
			CreatedAt: nowUnix,
		}

		if ch.ChannelType == "rss" {
			del.Status = "sent"
			del.SentAt = ptrInt64(nowUnix)
			_, _ = e.db.CreateAlertDelivery(ctx, del)
			sent++
			continue
		}

		secret, derr := e.resolveSecret(ctx, userID, ch.ChannelType, ch.SecretRef)
		if derr == nil {
			derr = e.dispatchChannel(ctx, ch, secret, msg)
		}
		if derr != nil {
			del.Status = "failed"
			del.ErrorMessage = ptrString(derr.Error())
			_, _ = e.db.CreateAlertDelivery(ctx, del)
			failed++
			continue
		}

		del.Status = "sent"
		del.SentAt = ptrInt64(nowUnix)
		_, _ = e.db.CreateAlertDelivery(ctx, del)
		sent++
	}

	return sent, failed, clustersIncluded, nil
}

// RunDigestLoop polls user_preferences.digest_schedule_json once per minute and
// triggers scheduled morning/evening digests with daily deduplication.
func (e *Engine) RunDigestLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	e.checkScheduledDigests(ctx, e.now().UTC())
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.checkScheduledDigests(ctx, e.now().UTC())
		}
	}
}

func (e *Engine) checkScheduledDigests(ctx context.Context, now time.Time) {
	rows, err := e.db.Read.QueryContext(ctx, `
		SELECT user_id, digest_schedule_json
		FROM user_preferences
		WHERE digest_schedule_json IS NOT NULL AND digest_schedule_json != ''`)
	if err != nil {
		return
	}
	type prefRow struct {
		userID string
		raw    string
	}
	var prefs []prefRow
	for rows.Next() {
		var r prefRow
		if err := rows.Scan(&r.userID, &r.raw); err == nil {
			prefs = append(prefs, r)
		}
	}
	_ = rows.Close()

	for _, p := range prefs {
		var ds DigestSchedule
		if err := json.Unmarshal([]byte(p.raw), &ds); err != nil || !ds.Enabled {
			continue
		}
		loc := loadLocationOrUTC(ds.TZ)
		local := now.In(loc)
		hhmm := local.Format("15:04")
		dateStr := local.Format("2006-01-02")

		slots := []struct {
			name string
			at   string
		}{
			{name: "morning", at: strings.TrimSpace(ds.Morning)},
			{name: "evening", at: strings.TrimSpace(ds.Evening)},
		}
		for _, slot := range slots {
			if slot.at == "" || hhmm != slot.at {
				continue
			}
			dedupeKey := fmt.Sprintf("digest:%s:%s", dateStr, slot.name)
			exists, err := e.db.HasDigestDelivery(ctx, p.userID, dedupeKey)
			if err != nil || exists {
				continue
			}
			_, _, _, _ = e.sendDigestWithKey(ctx, p.userID, ds.ChannelIDs, slot.name, dedupeKey)
		}
	}
}

func (e *Engine) dispatchChannel(ctx context.Context, ch db.NotificationChannel, secret string, msg AlertMessage) error {
	var cfg map[string]any
	trimmed := strings.TrimSpace(ch.ConfigJSON)
	if trimmed != "" && trimmed != "{}" {
		if err := json.Unmarshal([]byte(trimmed), &cfg); err != nil {
			return fmt.Errorf("parse channel config: %w", err)
		}
	}

	switch strings.ToLower(strings.TrimSpace(ch.ChannelType)) {
	case "ntfy":
		return SendNtfy(ctx, e.httpClient, cfg, secret, msg)
	case "webhook":
		return SendWebhook(ctx, e.httpClient, cfg, secret, msg)
	case "smtp":
		return SendSMTP(cfg, secret, msg, e.smtpSend)
	case "apprise":
		return SendApprise(ctx, e.httpClient, cfg, secret, msg)
	case "shoutrrr":
		rawURL := firstNonEmpty(cfgString(cfg, "shoutrrr_url"), cfgString(cfg, "url"))
		if rawURL == "" && secret != "" {
			rawURL = secret
		}
		if rawURL == "" {
			return errors.New("shoutrrr_url is required")
		}
		return SendShoutrrrURL(ctx, e.httpClient, rawURL, msg)
	default:
		return fmt.Errorf("unsupported channel_type %q", ch.ChannelType)
	}
}

func (e *Engine) resolveSecret(ctx context.Context, userID, channelType string, secretRef *string) (string, error) {
	if secretRef == nil {
		return "", nil
	}
	fullKey := strings.TrimSpace(*secretRef)
	if fullKey == "" {
		return "", nil
	}
	if e.db == nil || e.vault == nil {
		return "", errors.New("vault is not configured")
	}

	type candidate struct {
		scope   string
		keyName string
	}
	seen := make(map[candidate]struct{})
	candidates := make([]candidate, 0, 6)
	add := func(scope, keyName string) {
		scope = strings.TrimSpace(scope)
		keyName = strings.TrimSpace(keyName)
		if scope == "" || keyName == "" {
			return
		}
		c := candidate{scope: scope, keyName: keyName}
		if _, ok := seen[c]; !ok {
			seen[c] = struct{}{}
			candidates = append(candidates, c)
		}
	}

	prefix, rest, hasPrefix := strings.Cut(fullKey, ".")
	add(channelType, fullKey)
	add("notify", fullKey)
	add("smtp", fullKey)
	if hasPrefix {
		add(prefix, fullKey)
		if rest != "" {
			add(prefix, rest)
		}
	}

	for _, c := range candidates {
		rec, err := e.db.GetVaultSecret(ctx, userID, c.scope, c.keyName)
		if errors.Is(err, db.ErrNotFound) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("load vault secret %q: %w", fullKey, err)
		}
		plaintext, err := e.vault.Decrypt(rec.UserID, rec.Scope, rec.KeyName, vault.Envelope{
			Nonce:      rec.Nonce,
			Ciphertext: rec.Ciphertext,
			KeyVersion: rec.KeyVersion,
		})
		if err != nil {
			return "", fmt.Errorf("decrypt vault secret %q: %w", fullKey, err)
		}
		return strings.TrimSpace(string(plaintext)), nil
	}

	return "", fmt.Errorf("vault secret %q not found", fullKey)
}

func ptrString(s string) *string { return &s }
func ptrInt64(n int64) *int64    { return &n }
