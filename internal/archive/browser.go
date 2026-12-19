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
	defaultBrowserTimeout           = 65 * time.Second
	defaultBrowserRenderTimeout     = 60000    // ms
	maxBrowserRenderedResponseBytes = 10 << 20 // 10 MiB
)

// BrowserSidecar renders JavaScript-heavy pages through FlareSolverr.
type BrowserSidecar struct {
	endpoint string
	client   *http.Client
}

type flareSolverrCookie struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type flareSolverrRequest struct {
	Cmd        string               `json:"cmd"`
	URL        string               `json:"url"`
	MaxTimeout int                  `json:"maxTimeout"`
	Cookies    []flareSolverrCookie `json:"cookies,omitempty"`
}

type flareSolverrResponse struct {
	Status   string `json:"status"`
	Message  string `json:"message"`
	Solution struct {
		URL       string `json:"url"`
		Status    int    `json:"status"`
		Response  string `json:"response"`
		UserAgent string `json:"userAgent"`
	} `json:"solution"`
}

// NewBrowserSidecar constructs a BrowserSidecar targeting FlareSolverr (e.g., "http://localhost:8191").
// Trailing slashes and a trailing "/v1" are normalized, and nil clients default to a 65s timeout.
func NewBrowserSidecar(endpoint string, client *http.Client) *BrowserSidecar {
	if client == nil {
		client = &http.Client{Timeout: defaultBrowserTimeout}
	}
	clean := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	clean = strings.TrimSuffix(clean, "/v1")

	return &BrowserSidecar{
		endpoint: clean,
		client:   client,
	}
}

// RenderHTML sends a request.get command to <endpoint>/v1 and returns the rendered HTML.
func (b *BrowserSidecar) RenderHTML(ctx context.Context, targetURL, cookie string) (string, error) {
	if b == nil || b.endpoint == "" {
		return "", errors.New("browser sidecar endpoint is not configured")
	}

	payload, err := json.Marshal(flareSolverrRequest{
		Cmd:        "request.get",
		URL:        targetURL,
		MaxTimeout: defaultBrowserRenderTimeout,
		Cookies:    parseCookieHeader(cookie),
	})
	if err != nil {
		return "", fmt.Errorf("marshal render request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.endpoint+"/v1", bytes.NewReader(payload))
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

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBrowserRenderedResponseBytes+1))
	if err != nil {
		return "", fmt.Errorf("read render response: %w", err)
	}
	if len(body) > maxBrowserRenderedResponseBytes {
		return "", fmt.Errorf("render response exceeded %d bytes", maxBrowserRenderedResponseBytes)
	}

	var decoded flareSolverrResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", fmt.Errorf("flaresolverr returned status %d", resp.StatusCode)
		}
		return "", fmt.Errorf("decode render response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if decoded.Message != "" {
			return "", fmt.Errorf("flaresolverr error (%d): %s", resp.StatusCode, decoded.Message)
		}
		return "", fmt.Errorf("flaresolverr returned status %d", resp.StatusCode)
	}

	if decoded.Status != "ok" {
		if decoded.Message != "" {
			return "", fmt.Errorf("flaresolverr error (%d): %s", resp.StatusCode, decoded.Message)
		}
		return "", fmt.Errorf("flaresolverr returned status %q (http %d)", decoded.Status, resp.StatusCode)
	}

	if decoded.Solution.Status >= 400 {
		return "", fmt.Errorf("flaresolverr target returned status %d", decoded.Solution.Status)
	}

	if strings.TrimSpace(decoded.Solution.Response) == "" {
		return "", errors.New("flaresolverr returned empty html")
	}
	return decoded.Solution.Response, nil
}

// parseCookieHeader converts a raw "k1=v1; k2=v2" header string into FlareSolverr cookie objects.
func parseCookieHeader(raw string) []flareSolverrCookie {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ";")
	cookies := make([]flareSolverrCookie, 0, len(parts))
	for _, part := range parts {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || strings.TrimSpace(k) == "" {
			continue
		}
		cookies = append(cookies, flareSolverrCookie{
			Name:  strings.TrimSpace(k),
			Value: strings.TrimSpace(v),
		})
	}
	return cookies
}
