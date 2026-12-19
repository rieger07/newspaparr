package archive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	defaultBrowserTimeout           = 25 * time.Second
	defaultBrowserRenderTimeout     = 15000
	maxBrowserRenderedResponseBytes = 10 << 20 // 10 MiB
)

// BrowserSidecar renders JavaScript-heavy pages through an external HTTP sidecar.
type BrowserSidecar struct {
	endpoint string
	client   *http.Client
}

type browserRenderRequest struct {
	URL       string `json:"url"`
	Cookie    string `json:"cookie"`
	TimeoutMS int    `json:"timeout_ms"`
}

type browserRenderResponse struct {
	HTML string `json:"html"`
}

// NewBrowserSidecar constructs a BrowserSidecar targeting endpoint.
// Trailing slashes are trimmed and nil clients default to a 25s timeout.
func NewBrowserSidecar(endpoint string, client *http.Client) *BrowserSidecar {
	if client == nil {
		client = &http.Client{Timeout: defaultBrowserTimeout}
	}
	return &BrowserSidecar{
		endpoint: strings.TrimRight(strings.TrimSpace(endpoint), "/"),
		client:   client,
	}
}

// RenderHTML sends a POST request to <endpoint>/render and returns the rendered HTML.
func (b *BrowserSidecar) RenderHTML(ctx context.Context, targetURL, cookie string) (string, error) {
	if b == nil || b.endpoint == "" {
		return "", errors.New("browser sidecar endpoint is not configured")
	}
	payload, err := json.Marshal(browserRenderRequest{
		URL:       targetURL,
		Cookie:    cookie,
		TimeoutMS: defaultBrowserRenderTimeout,
	})
	if err != nil {
		return "", fmt.Errorf("marshal render request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.endpoint+"/render", bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("build render request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := b.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("render request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("browser sidecar returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBrowserRenderedResponseBytes+1))
	if err != nil {
		return "", fmt.Errorf("read render response: %w", err)
	}
	if len(body) > maxBrowserRenderedResponseBytes {
		return "", fmt.Errorf("render response exceeded %d bytes", maxBrowserRenderedResponseBytes)
	}

	var decoded browserRenderResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return "", fmt.Errorf("decode render response: %w", err)
	}
	if strings.TrimSpace(decoded.HTML) == "" {
		return "", errors.New("browser sidecar returned empty html")
	}
	return decoded.HTML, nil
}
