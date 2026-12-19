package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultUserAgent   = "Newspaparr/1.0"
	maxErrorBodyBytes  = 512
	defaultHTTPTimeout = 15 * time.Second
)

// SMTPSendFunc matches net/smtp.SendMail for dependency injection in tests.
type SMTPSendFunc func(addr string, a smtp.Auth, from string, to []string, msg []byte) error

// SendNtfy sends a notification via an ntfy HTTP endpoint.
func SendNtfy(ctx context.Context, client *http.Client, cfg map[string]any, secret string, msg AlertMessage) error {
	baseURL := firstNonEmpty(cfgString(cfg, "url"), cfgString(cfg, "server"), cfgString(cfg, "base_url"))
	if baseURL == "" {
		return errors.New("ntfy url is required")
	}
	topic := cfgString(cfg, "topic")
	endpoint := strings.TrimRight(baseURL, "/")
	if topic != "" {
		endpoint += "/" + url.PathEscape(strings.Trim(topic, "/"))
	}

	body := msg.Body
	if body == "" {
		body = msg.Title
	}
	if msg.URL != "" && !strings.Contains(body, msg.URL) {
		body = strings.TrimSpace(body + "\n" + msg.URL)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return fmt.Errorf("build ntfy request: %w", err)
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	req.Header.Set("User-Agent", defaultUserAgent)

	if title := sanitizeHeader(msg.Title); title != "" {
		req.Header.Set("Title", title)
	}
	if prio := sanitizeHeader(cfgString(cfg, "priority")); prio != "" {
		req.Header.Set("Priority", prio)
	}
	if tags := cfgStringList(cfg, "tags"); len(tags) > 0 {
		req.Header.Set("Tags", sanitizeHeader(strings.Join(tags, ",")))
	}
	if click := sanitizeHeader(msg.URL); click != "" {
		req.Header.Set("Click", click)
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+sanitizeHeader(secret))
	}

	return doHTTPCheck(client, req, "ntfy")
}

// SendWebhook posts a JSON alert payload and signs the raw body with HMAC-SHA256 when secret is set.
func SendWebhook(ctx context.Context, client *http.Client, cfg map[string]any, secret string, msg AlertMessage) error {
	targetURL := cfgString(cfg, "url")
	if targetURL == "" {
		return errors.New("webhook url is required")
	}
	parsed, err := url.Parse(targetURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("invalid webhook url %q", targetURL)
	}

	if msg.SentAt.IsZero() {
		msg.SentAt = time.Now().UTC()
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshal webhook payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build webhook request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", defaultUserAgent)
	if secret != "" {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(payload)
		req.Header.Set("X-Newspaparr-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}

	return doHTTPCheck(client, req, "webhook")
}

// SendSMTP formats and transmits an RFC 5322 plain-text email alert.
func SendSMTP(cfg map[string]any, password string, msg AlertMessage, sendFn SMTPSendFunc) error {
	host := cfgString(cfg, "host")
	if host == "" {
		return errors.New("smtp host is required")
	}
	port := cfgInt(cfg, "port", 587)
	from := sanitizeHeader(cfgString(cfg, "from"))
	if from == "" {
		return errors.New("smtp from address is required")
	}
	rawTo := cfgStringList(cfg, "to")
	to := make([]string, 0, len(rawTo))
	for _, addr := range rawTo {
		clean := sanitizeHeader(addr)
		if clean != "" {
			to = append(to, clean)
		}
	}
	if len(to) == 0 {
		return errors.New("smtp recipient address is required")
	}

	username := cfgString(cfg, "username")
	var auth smtp.Auth
	if username != "" || password != "" {
		authUser := username
		if authUser == "" {
			authUser = from
		}
		auth = smtp.PlainAuth("", authUser, password, host)
	}

	sentAt := msg.SentAt
	if sentAt.IsZero() {
		sentAt = time.Now().UTC()
	}

	body := msg.Body
	if msg.URL != "" && !strings.Contains(body, msg.URL) {
		body = strings.TrimSpace(body + "\n\n" + msg.URL)
	}

	var buf strings.Builder
	buf.WriteString("From: " + from + "\r\n")
	buf.WriteString("To: " + strings.Join(to, ", ") + "\r\n")
	buf.WriteString("Subject: " + sanitizeHeader(msg.Title) + "\r\n")
	buf.WriteString("Date: " + sentAt.UTC().Format(time.RFC1123Z) + "\r\n")
	buf.WriteString("MIME-Version: 1.0\r\n")
	buf.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	buf.WriteString("\r\n")
	buf.WriteString(strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n"))
	buf.WriteString("\r\n")

	if sendFn == nil {
		sendFn = smtp.SendMail
	}
	addr := fmt.Sprintf("%s:%d", host, port)
	if err := sendFn(addr, auth, from, to, []byte(buf.String())); err != nil {
		return fmt.Errorf("smtp send: %w", err)
	}
	return nil
}

// SendApprise posts a JSON notification payload to an Apprise HTTP API endpoint.
func SendApprise(ctx context.Context, client *http.Client, cfg map[string]any, secret string, msg AlertMessage) error {
	endpoint := firstNonEmpty(cfgString(cfg, "url"), cfgString(cfg, "apprise_url"), cfgString(cfg, "endpoint"))
	if endpoint == "" {
		return errors.New("apprise url is required")
	}

	body := msg.Body
	if msg.URL != "" && !strings.Contains(body, msg.URL) {
		body = strings.TrimSpace(body + "\n" + msg.URL)
	}

	payloadMap := map[string]any{
		"title":  msg.Title,
		"body":   body,
		"type":   firstNonEmpty(cfgString(cfg, "type"), "info"),
		"format": firstNonEmpty(cfgString(cfg, "format"), "text"),
	}
	if urls := cfgStringList(cfg, "urls"); len(urls) > 0 {
		payloadMap["urls"] = strings.Join(urls, ",")
	}
	if tag := cfgString(cfg, "tag"); tag != "" {
		payloadMap["tag"] = tag
	}

	payload, err := json.Marshal(payloadMap)
	if err != nil {
		return fmt.Errorf("marshal apprise payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build apprise request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", defaultUserAgent)
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+sanitizeHeader(secret))
	}

	return doHTTPCheck(client, req, "apprise")
}

func doHTTPCheck(client *http.Client, req *http.Request, label string) error {
	if client == nil {
		client = &http.Client{Timeout: defaultHTTPTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%s request failed: %w", label, err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(respBody))
		if snippet != "" {
			return fmt.Errorf("%s returned HTTP %d: %s", label, resp.StatusCode, snippet)
		}
		return fmt.Errorf("%s returned HTTP %d", label, resp.StatusCode)
	}
	return nil
}

func sanitizeHeader(v string) string {
	v = strings.ReplaceAll(v, "\r", " ")
	v = strings.ReplaceAll(v, "\n", " ")
	return strings.TrimSpace(v)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func cfgString(cfg map[string]any, key string) string {
	if cfg == nil {
		return ""
	}
	v, ok := cfg[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case fmt.Stringer:
		return strings.TrimSpace(t.String())
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int:
		return strconv.Itoa(t)
	default:
		return ""
	}
}

func cfgInt(cfg map[string]any, key string, fallback int) int {
	if cfg == nil {
		return fallback
	}
	v, ok := cfg[key]
	if !ok || v == nil {
		return fallback
	}
	switch t := v.(type) {
	case int:
		return t
	case int64:
		return int(t)
	case float64:
		return int(t)
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(t))
		if err == nil {
			return n
		}
	}
	return fallback
}

func cfgStringList(cfg map[string]any, key string) []string {
	if cfg == nil {
		return nil
	}
	v, ok := cfg[key]
	if !ok || v == nil {
		return nil
	}
	switch t := v.(type) {
	case string:
		return splitCommaList(t)
	case []string:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s := strings.TrimSpace(item); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s, ok := item.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					out = append(out, trimmed)
				}
			}
		}
		return out
	default:
		return nil
	}
}

func splitCommaList(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}
