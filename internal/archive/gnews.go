package archive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	defaultGoogleNewsBaseURL = "https://news.google.com"
	maxGoogleNewsBodyBytes   = 5 << 20 // 5 MiB
	googleNewsUserAgent      = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

var (
	gnewsSigRe = regexp.MustCompile(`data-n-a-sg="([^"]+)"`)
	gnewsTsRe  = regexp.MustCompile(`data-n-a-ts="([^"]+)"`)
	gnewsURLRe = regexp.MustCompile(`https?://[^\s"\\]+`)
)

// isGoogleNewsArticleURL reports whether rawURL is a Google News RSS or article wrapper link.
func isGoogleNewsArticleURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	if !strings.EqualFold(u.Hostname(), "news.google.com") {
		return false
	}
	return strings.HasPrefix(u.Path, "/rss/articles/") || strings.HasPrefix(u.Path, "/articles/")
}

// resolveGoogleNewsURL resolves a Google News wrapper URL to the underlying publisher URL.
func resolveGoogleNewsURL(ctx context.Context, client *http.Client, baseURL, rawURL string) (string, error) {
	if client == nil {
		return "", errors.New("http client is required")
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = defaultGoogleNewsBaseURL
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", fmt.Errorf("parse google news url: %w", err)
	}
	pathTrimmed := strings.TrimRight(u.Path, "/")
	idx := strings.LastIndex(pathTrimmed, "/")
	if idx < 0 || idx+1 >= len(pathTrimmed) {
		return "", errors.New("google news url missing article id")
	}
	articleID := pathTrimmed[idx+1:]
	if articleID == "" {
		return "", errors.New("google news url missing article id")
	}

	pageReq, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/articles/"+url.PathEscape(articleID), nil)
	if err != nil {
		return "", fmt.Errorf("build google news page request: %w", err)
	}
	pageReq.Header.Set("User-Agent", googleNewsUserAgent)
	pageResp, err := client.Do(pageReq)
	if err != nil {
		return "", fmt.Errorf("fetch google news article page: %w", err)
	}
	pageBytes, readErr := io.ReadAll(io.LimitReader(pageResp.Body, maxGoogleNewsBodyBytes))
	_ = pageResp.Body.Close()
	if readErr != nil {
		return "", fmt.Errorf("read google news article page: %w", readErr)
	}
	if pageResp.StatusCode < 200 || pageResp.StatusCode >= 300 {
		return "", fmt.Errorf("google news article page returned status %d", pageResp.StatusCode)
	}

	pageHTML := string(pageBytes)
	sigMatch := gnewsSigRe.FindStringSubmatch(pageHTML)
	tsMatch := gnewsTsRe.FindStringSubmatch(pageHTML)
	if len(sigMatch) < 2 || len(tsMatch) < 2 {
		return "", errors.New("google news signature attributes not found")
	}
	tsVal, err := strconv.ParseInt(tsMatch[1], 10, 64)
	if err != nil {
		return "", fmt.Errorf("parse google news timestamp: %w", err)
	}

	innerReq := []any{
		"garturlreq",
		[]any{
			[]any{"X", "X", []any{"X", "X"}, nil, nil, 1, 1, "US:en", nil, 1, nil, nil, nil, nil, nil, 0, 1},
			"X",
			"X",
			1,
			[]any{1, 1, 1},
			1,
			1,
			nil,
			0,
			0,
			nil,
			0,
		},
		articleID,
		tsVal,
		sigMatch[1],
	}
	innerJSON, err := json.Marshal(innerReq)
	if err != nil {
		return "", fmt.Errorf("marshal google news inner request: %w", err)
	}
	outerReq := []any{[]any{[]any{"Fbv4je", string(innerJSON), nil, "generic"}}}
	outerJSON, err := json.Marshal(outerReq)
	if err != nil {
		return "", fmt.Errorf("marshal google news outer request: %w", err)
	}

	form := url.Values{}
	form.Set("f.req", string(outerJSON))

	batchReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/_/DotsSplashUi/data/batchexecute", strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("build google news batchexecute request: %w", err)
	}
	batchReq.Header.Set("Content-Type", "application/x-www-form-urlencoded;charset=UTF-8")
	batchReq.Header.Set("User-Agent", googleNewsUserAgent)

	batchResp, err := client.Do(batchReq)
	if err != nil {
		return "", fmt.Errorf("post google news batchexecute: %w", err)
	}
	batchBytes, readErr := io.ReadAll(io.LimitReader(batchResp.Body, maxGoogleNewsBodyBytes))
	_ = batchResp.Body.Close()
	if readErr != nil {
		return "", fmt.Errorf("read google news batchexecute response: %w", readErr)
	}
	if batchResp.StatusCode < 200 || batchResp.StatusCode >= 300 {
		return "", fmt.Errorf("google news batchexecute returned status %d", batchResp.StatusCode)
	}

	resolved := extractGoogleNewsPublisherURL(string(batchBytes))
	if resolved == "" {
		return "", errors.New("resolved publisher url not found in google news response")
	}
	return resolved, nil
}

func extractGoogleNewsPublisherURL(raw string) string {
	// Prefer structured JSON decoding of the batchexecute wrb.fr envelope.
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "[") {
			continue
		}
		var outer [][]json.RawMessage
		if err := json.Unmarshal([]byte(trimmed), &outer); err != nil {
			continue
		}
		for _, entry := range outer {
			if len(entry) < 3 {
				continue
			}
			var innerStr string
			if err := json.Unmarshal(entry[2], &innerStr); err != nil {
				continue
			}
			var inner []any
			if err := json.Unmarshal([]byte(innerStr), &inner); err != nil {
				continue
			}
			if len(inner) >= 2 {
				if tag, ok := inner[0].(string); ok && tag == "garturlres" {
					if candidate, ok := inner[1].(string); ok && isAllowedPublisherURL(candidate) {
						return candidate
					}
				}
			}
		}
	}

	// Fallback regex scan over the response body.
	for _, candidate := range gnewsURLRe.FindAllString(raw, -1) {
		if isAllowedPublisherURL(candidate) {
			return candidate
		}
	}
	return ""
}

func isAllowedPublisherURL(rawURL string) bool {
	if !isSafeHTTPURL(rawURL) {
		return false
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	return !strings.EqualFold(u.Hostname(), "news.google.com")
}
