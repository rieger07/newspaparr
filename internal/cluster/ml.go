package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/newspaparr/newspaparr/internal/db"
)

const (
	maxMLResponseBytes      = 4 << 20 // 4 MiB
	defaultMLTimeout        = 30 * time.Second
	maxSynthesizedRunes     = 180
	semanticJoinThreshold   = 0.78
	maxSynthesisHeadlines   = 10
	neutralHeadlineSysMsg   = "Write exactly one concise, strictly neutral, factual news headline synthesizing the source headlines. Do not add opinions, speculation, labels, quotes, markdown, or extra lines. Plain text only, under 160 characters."
)

// MLConfig configures an optional OpenAI-compatible ML sidecar endpoint.
type MLConfig struct {
	Endpoint   string
	EmbedModel string
	ChatModel  string
	APIKey     string
}

// MLClient calls an OpenAI-compatible HTTP endpoint for embeddings and neutral headlines.
type MLClient struct {
	cfg        MLConfig
	httpClient *http.Client
}

// NewMLClient constructs an MLClient with a trimmed endpoint URL and default HTTP client when nil.
func NewMLClient(cfg MLConfig, client *http.Client) *MLClient {
	cfg.Endpoint = strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	cfg.EmbedModel = strings.TrimSpace(cfg.EmbedModel)
	cfg.ChatModel = strings.TrimSpace(cfg.ChatModel)
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	if client == nil {
		client = &http.Client{Timeout: defaultMLTimeout}
	}
	return &MLClient{
		cfg:        cfg,
		httpClient: client,
	}
}

// EmbedModel returns the configured embedding model ID.
func (c *MLClient) EmbedModel() string {
	if c == nil {
		return ""
	}
	return c.cfg.EmbedModel
}

// ChatModel returns the configured chat completion model ID.
func (c *MLClient) ChatModel() string {
	if c == nil {
		return ""
	}
	return c.cfg.ChatModel
}

type embeddingsRequest struct {
	Model string `json:"model"`
	Input string `json:"input"`
}

type embeddingsResponse struct {
	Data []struct {
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
}

// Embed computes a dense embedding vector for text via POST <Endpoint>/embeddings.
func (c *MLClient) Embed(ctx context.Context, text string) ([]float32, error) {
	if c == nil || c.cfg.Endpoint == "" || c.cfg.EmbedModel == "" {
		return nil, errors.New("ml embeddings client is not configured")
	}
	reqBody := embeddingsRequest{
		Model: c.cfg.EmbedModel,
		Input: text,
	}
	var resp embeddingsResponse
	if err := c.postJSON(ctx, c.cfg.Endpoint+"/embeddings", reqBody, &resp); err != nil {
		return nil, err
	}
	if len(resp.Data) == 0 || len(resp.Data[0].Embedding) == 0 {
		return nil, errors.New("ml embeddings response contained no vector")
	}
	return resp.Data[0].Embedding, nil
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatCompletionsRequest struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Temperature float64       `json:"temperature"`
	MaxTokens   int           `json:"max_tokens"`
}

type chatCompletionsResponse struct {
	Choices []struct {
		Message chatMessage `json:"message"`
	} `json:"choices"`
}

// SynthesizeNeutralHeadline requests one concise neutral headline summarizing headlines.
func (c *MLClient) SynthesizeNeutralHeadline(ctx context.Context, headlines []string) (string, error) {
	if c == nil || c.cfg.Endpoint == "" || c.cfg.ChatModel == "" {
		return "", errors.New("ml chat client is not configured")
	}
	var b strings.Builder
	count := 0
	for _, h := range headlines {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		if count > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("- ")
		b.WriteString(h)
		count++
	}
	if count == 0 {
		return "", errors.New("no headlines provided for synthesis")
	}

	reqBody := chatCompletionsRequest{
		Model: c.cfg.ChatModel,
		Messages: []chatMessage{
			{Role: "system", Content: neutralHeadlineSysMsg},
			{Role: "user", Content: "Headlines:\n" + b.String()},
		},
		Temperature: 0.2,
		MaxTokens:   64,
	}
	var resp chatCompletionsResponse
	if err := c.postJSON(ctx, c.cfg.Endpoint+"/chat/completions", reqBody, &resp); err != nil {
		return "", err
	}
	if len(resp.Choices) == 0 {
		return "", errors.New("ml chat response contained no choices")
	}
	return sanitizeSynthesizedHeadline(resp.Choices[0].Message.Content), nil
}

func (c *MLClient) postJSON(ctx context.Context, url string, payload any, out any) error {
	rawReq, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal ml request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(rawReq))
	if err != nil {
		return fmt.Errorf("build ml request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("ml request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMLResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read ml response: %w", err)
	}
	if len(body) > maxMLResponseBytes {
		return fmt.Errorf("ml response exceeds %d bytes", maxMLResponseBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("ml endpoint returned status %d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decode ml response: %w", err)
	}
	return nil
}

// CosineSimilarity returns the cosine similarity of a and b, or 0 on mismatched lengths or zero norms.
func CosineSimilarity(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		av := float64(a[i])
		bv := float64(b[i])
		dot += av * bv
		normA += av * av
		normB += bv * bv
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

func sanitizeSynthesizedHeadline(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	s = strings.Join(strings.Fields(s), " ")
	for {
		trimmed := strings.TrimSpace(s)
		trimmed = strings.Trim(trimmed, "\"'`“”‘’")
		trimmed = strings.TrimSpace(trimmed)
		if trimmed == s {
			break
		}
		s = trimmed
	}
	if utf8.RuneCountInString(s) > maxSynthesizedRunes {
		runes := []rune(s)
		s = strings.TrimSpace(string(runes[:maxSynthesizedRunes]))
	}
	return s
}

func collectDistinctNonReprintHeadlines(arts []db.Article, limit int) []string {
	if limit <= 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(arts))
	out := make([]string, 0, min(limit, len(arts)))
	for _, a := range arts {
		if a.IsWireReprint {
			continue
		}
		h := strings.TrimSpace(a.Headline)
		if h == "" {
			continue
		}
		key := strings.ToLower(h)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, h)
		if len(out) >= limit {
			break
		}
	}
	return out
}
