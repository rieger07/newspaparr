package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ShoutrrrBases overrides default upstream API base URLs (useful with httptest.NewServer).
type ShoutrrrBases struct {
	Discord  string
	Telegram string
	Slack    string
	Pushover string
}

// SendShoutrrrURL dispatches msg using a Shoutrrr-compatible notification URL.
func SendShoutrrrURL(ctx context.Context, client *http.Client, rawURL string, msg AlertMessage) error {
	return SendShoutrrrURLWithBases(ctx, client, rawURL, msg, ShoutrrrBases{})
}

// SendShoutrrrURLWithBases dispatches msg using a Shoutrrr-compatible notification URL
// with configurable upstream base URLs for testing.
func SendShoutrrrURLWithBases(ctx context.Context, client *http.Client, rawURL string, msg AlertMessage, bases ShoutrrrBases) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("parse shoutrrr url: %w", err)
	}

	switch strings.ToLower(u.Scheme) {
	case "discord":
		return sendShoutrrrDiscord(ctx, client, u, msg, firstNonEmpty(bases.Discord, "https://discord.com"))
	case "telegram":
		return sendShoutrrrTelegram(ctx, client, u, msg, firstNonEmpty(bases.Telegram, "https://api.telegram.org"))
	case "slack":
		return sendShoutrrrSlack(ctx, client, u, msg, firstNonEmpty(bases.Slack, "https://hooks.slack.com"))
	case "gotify":
		return sendShoutrrrGotify(ctx, client, u, msg)
	case "pushover":
		return sendShoutrrrPushover(ctx, client, u, msg, firstNonEmpty(bases.Pushover, "https://api.pushover.net"))
	case "ntfy":
		return sendShoutrrrNtfy(ctx, client, u, msg)
	default:
		return fmt.Errorf("unsupported shoutrrr scheme %q", u.Scheme)
	}
}

func formatAlertText(msg AlertMessage) string {
	var parts []string
	if strings.TrimSpace(msg.Title) != "" {
		parts = append(parts, strings.TrimSpace(msg.Title))
	}
	if strings.TrimSpace(msg.Body) != "" {
		parts = append(parts, strings.TrimSpace(msg.Body))
	}
	if strings.TrimSpace(msg.URL) != "" {
		parts = append(parts, strings.TrimSpace(msg.URL))
	}
	return strings.Join(parts, "\n")
}

func sendShoutrrrDiscord(ctx context.Context, client *http.Client, u *url.URL, msg AlertMessage, base string) error {
	token := ""
	if u.User != nil {
		token = u.User.Username()
	}
	webhookID := strings.TrimSpace(u.Host)
	if token == "" || webhookID == "" {
		return errors.New("discord url must match discord://token@webhookid")
	}

	endpoint := fmt.Sprintf("%s/api/webhooks/%s/%s", strings.TrimRight(base, "/"), url.PathEscape(webhookID), url.PathEscape(token))
	payload, err := json.Marshal(map[string]any{
		"username": "Newspaparr",
		"content":  formatAlertText(msg),
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", defaultUserAgent)
	return doHTTPCheck(client, req, "shoutrrr/discord")
}

func sendShoutrrrTelegram(ctx context.Context, client *http.Client, u *url.URL, msg AlertMessage, base string) error {
	if u.User == nil {
		return errors.New("telegram url missing bot token")
	}
	token := u.User.Username()
	if pw, hasPW := u.User.Password(); hasPW {
		token += ":" + pw
	}
	if strings.TrimSpace(token) == "" {
		return errors.New("telegram url missing bot token")
	}

	chats := splitCommaList(u.Query().Get("chats"))
	if len(chats) == 0 {
		return errors.New("telegram url requires ?chats=chatID")
	}

	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", strings.TrimRight(base, "/"), token)
	text := formatAlertText(msg)
	for _, chatID := range chats {
		payload, err := json.Marshal(map[string]any{
			"chat_id": chatID,
			"text":    text,
		})
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", defaultUserAgent)
		if err := doHTTPCheck(client, req, "shoutrrr/telegram"); err != nil {
			return err
		}
	}
	return nil
}

func sendShoutrrrSlack(ctx context.Context, client *http.Client, u *url.URL, msg AlertMessage, base string) error {
	tokenA := strings.TrimSpace(u.Host)
	segs := splitNonEmpty(u.Path, "/")
	if tokenA == "" || len(segs) < 2 {
		return errors.New("slack url must match slack://tokenA/tokenB/tokenC")
	}
	tokenB, tokenC := segs[0], segs[1]

	endpoint := fmt.Sprintf("%s/services/%s/%s/%s",
		strings.TrimRight(base, "/"),
		url.PathEscape(tokenA),
		url.PathEscape(tokenB),
		url.PathEscape(tokenC),
	)
	payload, err := json.Marshal(map[string]any{
		"text": formatAlertText(msg),
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", defaultUserAgent)
	return doHTTPCheck(client, req, "shoutrrr/slack")
}

func sendShoutrrrGotify(ctx context.Context, client *http.Client, u *url.URL, msg AlertMessage) error {
	host := strings.TrimSpace(u.Host)
	segs := splitNonEmpty(u.Path, "/")
	if host == "" || len(segs) == 0 {
		return errors.New("gotify url must match gotify://host[:port]/token")
	}
	token := segs[len(segs)-1]
	prefix := ""
	if len(segs) > 1 {
		prefix = "/" + strings.Join(segs[:len(segs)-1], "/")
	}

	scheme := "https"
	if isTruthy(u.Query().Get("disabletls")) {
		scheme = "http"
	}

	endpoint := fmt.Sprintf("%s://%s%s/message?token=%s", scheme, host, prefix, url.QueryEscape(token))
	body := msg.Body
	if msg.URL != "" && !strings.Contains(body, msg.URL) {
		body = strings.TrimSpace(body + "\n" + msg.URL)
	}
	payload, err := json.Marshal(map[string]any{
		"title":    msg.Title,
		"message":  body,
		"priority": 5,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", defaultUserAgent)
	return doHTTPCheck(client, req, "shoutrrr/gotify")
}

func sendShoutrrrPushover(ctx context.Context, client *http.Client, u *url.URL, msg AlertMessage, base string) error {
	apiToken := ""
	if u.User != nil {
		apiToken, _ = u.User.Password()
	}
	userKey := strings.TrimSpace(u.Host)
	if apiToken == "" || userKey == "" {
		return errors.New("pushover url must match pushover://shoutrrr:apiToken@userKey/")
	}

	form := url.Values{}
	form.Set("token", apiToken)
	form.Set("user", userKey)
	form.Set("title", msg.Title)
	body := msg.Body
	if body == "" {
		body = msg.Title
	}
	form.Set("message", body)
	if msg.URL != "" {
		form.Set("url", msg.URL)
	}

	endpoint := strings.TrimRight(base, "/") + "/1/messages.json"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", defaultUserAgent)
	return doHTTPCheck(client, req, "shoutrrr/pushover")
}

func sendShoutrrrNtfy(ctx context.Context, client *http.Client, u *url.URL, msg AlertMessage) error {
	host := strings.TrimSpace(u.Host)
	topic := strings.Trim(u.Path, "/")
	if host == "" {
		return errors.New("ntfy url missing host")
	}

	q := u.Query()
	scheme := "https"
	if s := strings.ToLower(strings.TrimSpace(q.Get("scheme"))); s == "http" || s == "https" {
		scheme = s
	} else if isTruthy(q.Get("disabletls")) {
		scheme = "http"
	}

	cfg := map[string]any{
		"url":   scheme + "://" + host,
		"topic": topic,
	}
	if prio := strings.TrimSpace(q.Get("priority")); prio != "" {
		cfg["priority"] = prio
	}
	if tags := strings.TrimSpace(q.Get("tags")); tags != "" {
		cfg["tags"] = tags
	}

	secret := ""
	if u.User != nil {
		if pw, ok := u.User.Password(); ok && pw != "" {
			secret = pw
		} else if user := u.User.Username(); user != "" {
			secret = user
		}
	}

	return SendNtfy(ctx, client, cfg, secret, msg)
}

func splitNonEmpty(s, sep string) []string {
	parts := strings.Split(s, sep)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func isTruthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "yes", "true", "1":
		return true
	default:
		return false
	}
}
