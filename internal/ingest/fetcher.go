package ingest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/mmcdole/gofeed"
	"github.com/newspaparr/newspaparr/internal/db"
)

const (
	maxFeedBodyBytes = 10 << 20 // 10 MiB
	defaultUserAgent = "Newspaparr/1.0 (+self-hosted)"
	feedAcceptHeader = "application/rss+xml, application/atom+xml, application/xml, text/xml;q=0.9, */*;q=0.1"
)

// PollOutcome reports the result of polling a single feed.
type PollOutcome struct {
	FeedID        string `json:"feed_id"`
	HTTPStatus    int    `json:"http_status"`
	NotModified   bool   `json:"not_modified"`
	ItemsSeen     int    `json:"items_seen"`
	ItemsInserted int    `json:"items_inserted"`
	Error         string `json:"error,omitempty"`
}

// Fetcher polls RSS/Atom feeds with conditional requests, rate limiting, and deduplication.
type Fetcher struct {
	db         *db.DB
	client     *http.Client
	limiter    *DomainLimiter
	userAgent  string
	now        func() time.Time
	extraStrip []string
	onArticle  func(ctx context.Context, a db.Article)
}

// SetOnArticleInserted registers a callback invoked after each newly inserted article.
func (f *Fetcher) SetOnArticleInserted(fn func(ctx context.Context, a db.Article)) {
	f.onArticle = fn
}

// NewFetcher constructs a Fetcher. Nil client/limiter or empty userAgent use safe defaults.
func NewFetcher(database *db.DB, client *http.Client, limiter *DomainLimiter, userAgent string) *Fetcher {
	if client == nil {
		client = NewSafeHTTPClient(defaultHTTPTO, nil)
	}
	if limiter == nil {
		limiter = NewDomainLimiter()
	}
	if strings.TrimSpace(userAgent) == "" {
		userAgent = defaultUserAgent
	}
	return &Fetcher{
		db:        database,
		client:    client,
		limiter:   limiter,
		userAgent: userAgent,
		now:       time.Now,
	}
}

// PollFeed fetches one feed, updates caching/backoff state in SQLite, and inserts new articles.
func (f *Fetcher) PollFeed(ctx context.Context, feed db.Feed) (PollOutcome, error) {
	outcome := PollOutcome{FeedID: feed.ID}
	now := f.now().UTC()
	nowEpoch := now.Unix()
	baseInterval := time.Duration(feed.PollIntervalSeconds) * time.Second
	if baseInterval <= 0 {
		baseInterval = 30 * time.Minute
	}

	if err := ValidateURLScheme(feed.URL); err != nil {
		return f.recordFailure(ctx, feed, outcome, 0, "", baseInterval, now, err)
	}
	baseURL, err := url.Parse(feed.URL)
	if err != nil {
		return f.recordFailure(ctx, feed, outcome, 0, "", baseInterval, now, fmt.Errorf("parse feed url: %w", err))
	}

	if err := f.limiter.Wait(ctx, baseURL.Hostname()); err != nil {
		outcome.Error = err.Error()
		return outcome, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feed.URL, nil)
	if err != nil {
		return f.recordFailure(ctx, feed, outcome, 0, "", baseInterval, now, fmt.Errorf("build request: %w", err))
	}
	req.Header.Set("User-Agent", f.userAgent)
	req.Header.Set("Accept", feedAcceptHeader)
	if feed.ETag != nil && strings.TrimSpace(*feed.ETag) != "" {
		req.Header.Set("If-None-Match", *feed.ETag)
	}
	if feed.LastModified != nil && strings.TrimSpace(*feed.LastModified) != "" {
		req.Header.Set("If-Modified-Since", *feed.LastModified)
	}

	resp, err := f.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			outcome.Error = err.Error()
			return outcome, err
		}
		return f.recordFailure(ctx, feed, outcome, 0, "", baseInterval, now, fmt.Errorf("fetch feed: %w", err))
	}
	defer resp.Body.Close()

	outcome.HTTPStatus = resp.StatusCode
	etagPtr := headerPtr(resp.Header.Get("ETag"))
	lastModPtr := headerPtr(resp.Header.Get("Last-Modified"))

	if resp.StatusCode == http.StatusNotModified {
		outcome.NotModified = true
		if err := f.db.UpdateFeedPollResult(ctx, feed.ID, db.FeedPollResult{
			CheckedAt:           nowEpoch,
			SuccessAt:           &nowEpoch,
			HTTPStatus:          resp.StatusCode,
			ETag:                etagPtr,
			LastModified:        lastModPtr,
			ConsecutiveFailures: 0,
			NextPollAt:          now.Add(baseInterval).Unix(),
			LastError:           nil,
		}); err != nil {
			outcome.Error = err.Error()
			return outcome, fmt.Errorf("update feed poll result: %w", err)
		}
		return outcome, nil
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		retryAfter := resp.Header.Get("Retry-After")
		httpErr := fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable) && strings.TrimSpace(retryAfter) != "" {
			httpErr = fmt.Errorf("unexpected HTTP status %d (Retry-After: %s)", resp.StatusCode, strings.TrimSpace(retryAfter))
		}
		return f.recordFailure(ctx, feed, outcome, resp.StatusCode, retryAfter, baseInterval, now, httpErr)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFeedBodyBytes+1))
	if err != nil {
		return f.recordFailure(ctx, feed, outcome, resp.StatusCode, "", baseInterval, now, fmt.Errorf("read feed body: %w", err))
	}
	if int64(len(body)) > maxFeedBodyBytes {
		return f.recordFailure(ctx, feed, outcome, resp.StatusCode, "", baseInterval, now, fmt.Errorf("feed body exceeds %d byte limit", maxFeedBodyBytes))
	}

	parsedFeed, err := gofeed.NewParser().Parse(bytes.NewReader(body))
	if err != nil {
		return f.recordFailure(ctx, feed, outcome, resp.StatusCode, "", baseInterval, now, fmt.Errorf("parse feed: %w", err))
	}

	feedID := feed.ID
	for _, item := range parsedFeed.Items {
		outcome.ItemsSeen++
		itemURL, ok := resolveItemURL(baseURL, item)
		if !ok {
			continue
		}
		canonicalURL, slugTokens, err := CanonicalizeURL(itemURL, f.extraStrip)
		if err != nil {
			continue
		}

		headline := stripHTML(item.Title)
		if headline == "" {
			continue
		}
		rawLead := item.Description
		if strings.TrimSpace(rawLead) == "" {
			rawLead = item.Content
		}
		lead := stripHTML(rawLead)

		sum := sha256.Sum256([]byte(headline + "\n" + lead))
		contentHash := hex.EncodeToString(sum[:])

		var guidPtr *string
		if g := strings.TrimSpace(item.GUID); g != "" {
			guidPtr = &g
		}

		pubAt := nowEpoch
		if item.PublishedParsed != nil {
			pubAt = item.PublishedParsed.UTC().Unix()
		} else if item.UpdatedParsed != nil {
			pubAt = item.UpdatedParsed.UTC().Unix()
		}

		catsJSON := marshalCategories(item.Categories, feed.Category)

		articleID := uuid.NewString()
		article := db.Article{
			ID:             articleID,
			SourceID:       feed.SourceID,
			FeedID:         &feedID,
			CanonicalURL:   canonicalURL,
			ExternalGUID:   guidPtr,
			URLSlugTokens:  slugTokens,
			Headline:       headline,
			LeadText:       lead,
			Byline:         extractByline(item),
			ImageURL:       extractImageURL(baseURL, item),
			CategoriesJSON: catsJSON,
			EntitiesJSON:   "[]",
			ContentSHA256:  contentHash,
			PublishedAt:    pubAt,
			FetchedAt:      nowEpoch,
		}
		inserted, err := f.db.InsertArticleIfNew(ctx, article)
		if err != nil {
			outcome.Error = err.Error()
			return outcome, fmt.Errorf("insert article: %w", err)
		}
		if inserted {
			outcome.ItemsInserted++
			if f.onArticle != nil {
				f.onArticle(ctx, article)
			}
		}
	}

	if err := f.db.UpdateFeedPollResult(ctx, feed.ID, db.FeedPollResult{
		CheckedAt:           nowEpoch,
		SuccessAt:           &nowEpoch,
		HTTPStatus:          resp.StatusCode,
		ETag:                etagPtr,
		LastModified:        lastModPtr,
		ConsecutiveFailures: 0,
		NextPollAt:          now.Add(baseInterval).Unix(),
		LastError:           nil,
	}); err != nil {
		outcome.Error = err.Error()
		return outcome, fmt.Errorf("update feed poll result: %w", err)
	}

	return outcome, nil
}

func (f *Fetcher) recordFailure(
	ctx context.Context,
	feed db.Feed,
	outcome PollOutcome,
	httpStatus int,
	retryAfter string,
	baseInterval time.Duration,
	now time.Time,
	pollErr error,
) (PollOutcome, error) {
	outcome.HTTPStatus = httpStatus
	outcome.Error = pollErr.Error()
	failures := feed.ConsecutiveFailures + 1
	backoff := ComputeBackoff(failures, retryAfter, baseInterval, now)
	errMsg := pollErr.Error()

	_ = f.db.UpdateFeedPollResult(ctx, feed.ID, db.FeedPollResult{
		CheckedAt:           now.Unix(),
		SuccessAt:           nil,
		HTTPStatus:          httpStatus,
		ETag:                nil,
		LastModified:        nil,
		ConsecutiveFailures: failures,
		NextPollAt:          now.Add(backoff).Unix(),
		LastError:           &errMsg,
	})
	return outcome, pollErr
}

func headerPtr(val string) *string {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func resolveItemURL(baseURL *url.URL, item *gofeed.Item) (string, bool) {
	for _, candidate := range []string{item.Link, item.GUID} {
		raw := strings.TrimSpace(candidate)
		if raw == "" {
			continue
		}
		parsed, err := url.Parse(raw)
		if err != nil {
			continue
		}
		resolved := baseURL.ResolveReference(parsed).String()
		if ValidateURLScheme(resolved) == nil {
			return resolved, true
		}
	}
	return "", false
}

func extractByline(item *gofeed.Item) *string {
	if item.Author != nil {
		if name := strings.TrimSpace(item.Author.Name); name != "" {
			return &name
		}
	}
	for _, author := range item.Authors {
		if author != nil {
			if name := strings.TrimSpace(author.Name); name != "" {
				return &name
			}
		}
	}
	return nil
}

func extractImageURL(baseURL *url.URL, item *gofeed.Item) *string {
	if item.Image != nil {
		if resolved, ok := resolveValidURL(baseURL, item.Image.URL); ok {
			return &resolved
		}
	}
	for _, enc := range item.Enclosures {
		if enc != nil && strings.HasPrefix(strings.ToLower(strings.TrimSpace(enc.Type)), "image/") {
			if resolved, ok := resolveValidURL(baseURL, enc.URL); ok {
				return &resolved
			}
		}
	}
	return nil
}

func resolveValidURL(baseURL *url.URL, raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", false
	}
	resolved := baseURL.ResolveReference(parsed).String()
	if ValidateURLScheme(resolved) != nil {
		return "", false
	}
	return resolved, true
}

func marshalCategories(cats []string, fallback string) string {
	var clean []string
	for _, c := range cats {
		if trimmed := strings.TrimSpace(c); trimmed != "" {
			clean = append(clean, trimmed)
		}
	}
	if len(clean) == 0 && strings.TrimSpace(fallback) != "" {
		clean = []string{strings.TrimSpace(fallback)}
	}
	if len(clean) == 0 {
		return "[]"
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return "[]"
	}
	return string(b)
}

var blockTagSet = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true,
	"br": true, "dd": true, "div": true, "dl": true, "dt": true,
	"figcaption": true, "figure": true, "footer": true, "h1": true,
	"h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"header": true, "hr": true, "li": true, "main": true, "nav": true,
	"ol": true, "p": true, "pre": true, "section": true, "table": true,
	"td": true, "th": true, "tr": true, "ul": true,
}

func stripHTML(input string) string {
	if input == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(input))

	inSkip := ""
	for i := 0; i < len(input); {
		if input[i] != '<' {
			if inSkip == "" {
				b.WriteByte(input[i])
			}
			i++
			continue
		}

		if strings.HasPrefix(input[i:], "<!--") {
			end := strings.Index(input[i+4:], "-->")
			if end < 0 {
				break
			}
			i += 4 + end + 3
			continue
		}

		end := strings.IndexByte(input[i+1:], '>')
		if end < 0 {
			if inSkip == "" {
				b.WriteString(input[i:])
			}
			break
		}

		tagContent := strings.TrimSpace(input[i+1 : i+1+end])
		i += end + 2

		isClose := false
		if strings.HasPrefix(tagContent, "/") {
			isClose = true
			tagContent = strings.TrimSpace(tagContent[1:])
		}
		tagName := strings.ToLower(tagContent)
		if idx := strings.IndexAny(tagName, " \t\r\n/"); idx >= 0 {
			tagName = tagName[:idx]
		}

		if inSkip != "" {
			if isClose && tagName == inSkip {
				inSkip = ""
			}
			continue
		}
		if !isClose && (tagName == "script" || tagName == "style") {
			inSkip = tagName
			continue
		}
		if blockTagSet[tagName] {
			b.WriteByte(' ')
		}
	}

	unescaped := html.UnescapeString(b.String())
	return strings.Join(strings.Fields(unescaped), " ")
}
