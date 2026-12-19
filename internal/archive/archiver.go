package archive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/newspaparr/newspaparr/internal/adapter"
	"github.com/newspaparr/newspaparr/internal/db"
	"github.com/newspaparr/newspaparr/internal/vault"
)

const (
	maxHTMLBytes     = 5 << 20 // 5 MiB
	maxImageBytes    = 5 << 20 // 5 MiB
	maxArchiveImages = 15
	defaultUserAgent = "Newspaparr/1.0 (+self-hosted)"
	maxRedirects     = 5
)

// ReaderView matches the GET /api/v1/articles/{id}/reader JSON payload.
type ReaderView struct {
	ArticleID      string  `json:"article_id"`
	Title          string  `json:"title"`
	Byline         *string `json:"byline,omitempty"`
	PublishedAt    int64   `json:"published_at"`
	CanonicalURL   string  `json:"canonical_url"`
	CleanHTML      string  `json:"clean_html"`
	PlainText      string  `json:"plain_text"`
	UsedAuthCookie bool    `json:"used_auth_cookie"`
	AuthExpired    bool    `json:"auth_expired"`
	FallbackToRSS  bool    `json:"fallback_to_rss"`
}

// Archiver fetches reader-mode views and saves Markdown/PDF article snapshots to disk.
type Archiver struct {
	db             *db.DB
	vault          *vault.Vault
	reg            *adapter.Registry
	httpClient     *http.Client
	browserSidecar *BrowserSidecar
	archiveRoot    string
	typstBin       string
	onEvent        func(string, any)
}

// NewArchiver constructs an Archiver backed by SQLite, the credential vault,
// adapter registry, an SSRF-safe HTTP client, and an archive root directory.
func NewArchiver(
	database *db.DB,
	v *vault.Vault,
	reg *adapter.Registry,
	httpClient *http.Client,
	archiveRoot string,
	typstBin string,
	onEvent func(string, any),
) *Archiver {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	root := strings.TrimSpace(archiveRoot)
	if root != "" {
		if abs, err := filepath.Abs(root); err == nil {
			root = abs
		}
	}
	return &Archiver{
		db:          database,
		vault:       v,
		reg:         reg,
		httpClient:  httpClient,
		archiveRoot: root,
		typstBin:    typstBin,
		onEvent:     onEvent,
	}
}

// SetBrowserSidecar configures an optional headless browser rendering sidecar
// used when static HTTP extraction yields sparse HTML.
func (a *Archiver) SetBrowserSidecar(b *BrowserSidecar) {
	a.browserSidecar = b
}

// FetchReaderView loads the article, fetches HTML (sending an on-demand vault cookie
// strictly for that request when configured by the outlet adapter), sanitizes the HTML,
// caches PlainText in SQLite, and falls back to RSS summary/cached body text on failure.
func (a *Archiver) FetchReaderView(ctx context.Context, userID, articleID string) (ReaderView, error) {
	rv, _, _, _, err := a.fetchArticleContent(ctx, userID, articleID)
	return rv, err
}

func (a *Archiver) fetchArticleContent(
	ctx context.Context,
	userID string,
	articleID string,
) (ReaderView, db.Article, db.Source, ExtractedArticle, error) {
	article, err := a.db.GetArticle(ctx, articleID)
	if err != nil {
		return ReaderView{}, db.Article{}, db.Source{}, ExtractedArticle{}, err
	}
	source, err := a.db.GetSource(ctx, article.SourceID)
	if err != nil {
		return ReaderView{}, article, db.Source{}, ExtractedArticle{}, err
	}

	manifest := a.matchManifest(source, article.CanonicalURL)

	fallbackText := strings.TrimSpace(article.LeadText)
	if article.BodyText != nil && strings.TrimSpace(*article.BodyText) != "" {
		fallbackText = strings.TrimSpace(*article.BodyText)
	}
	fallbackBlocks := BlocksFromPlainText(fallbackText)
	fallbackExtracted := ExtractedArticle{
		Title:     article.Headline,
		Byline:    derefString(article.Byline),
		Lead:      article.LeadText,
		Blocks:    fallbackBlocks,
		CleanHTML: RenderCleanHTML(fallbackBlocks),
		PlainText: fallbackText,
	}
	if article.ImageURL != nil && isSafeHTTPURL(*article.ImageURL) {
		fallbackExtracted.ImageURLs = []string{*article.ImageURL}
	}

	rv := ReaderView{
		ArticleID:    article.ID,
		Title:        article.Headline,
		Byline:       article.Byline,
		PublishedAt:  article.PublishedAt,
		CanonicalURL: article.CanonicalURL,
		CleanHTML:    fallbackExtracted.CleanHTML,
		PlainText:    fallbackExtracted.PlainText,
	}

	var cookieVal string
	var usedCookie bool
	userAgent := defaultUserAgent
	var sel *adapter.ManifestSelectors
	if manifest != nil {
		if strings.TrimSpace(manifest.RateLimit.UserAgent) != "" {
			userAgent = strings.TrimSpace(manifest.RateLimit.UserAgent)
		}
		selCopy := manifest.Extraction.Selectors
		sel = &selCopy

		if manifest.Auth.Mode == "on_demand_cookie" && strings.TrimSpace(manifest.Auth.AuthCookieVaultKey) != "" {
			val, found, err := a.loadPublisherCookie(ctx, userID, manifest.Auth.AuthCookieVaultKey)
			if err != nil || !found || val == "" {
				rv.FallbackToRSS = true
				return rv, article, source, fallbackExtracted, nil
			}
			cookieVal = val
			usedCookie = true
		}
	}

	targetURL := article.CanonicalURL
	if !isSafeHTTPURL(targetURL) {
		rv.FallbackToRSS = true
		return rv, article, source, fallbackExtracted, nil
	}
	if isGoogleNewsArticleURL(targetURL) {
		if resolved, resolveErr := resolveGoogleNewsURL(ctx, a.cloneClientForRequest(false), "", targetURL); resolveErr == nil && isSafeHTTPURL(resolved) {
			targetURL = resolved
			rv.CanonicalURL = resolved
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		rv.FallbackToRSS = true
		return rv, article, source, fallbackExtracted, nil
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8")
	req.Header.Set("User-Agent", userAgent)
	if usedCookie {
		req.Header.Set("Cookie", cookieVal)
	}

	client := a.cloneClientForRequest(usedCookie)
	resp, err := client.Do(req)
	if err != nil {
		rv.UsedAuthCookie = usedCookie
		rv.FallbackToRSS = true
		return rv, article, source, fallbackExtracted, nil
	}
	defer func() { _ = resp.Body.Close() }()

	shouldTryChallengeBypass := a.browserSidecar != nil &&
		((resp.StatusCode == http.StatusForbidden && !usedCookie) || resp.StatusCode == http.StatusServiceUnavailable)
	if shouldTryChallengeBypass {
		if renderedHTML, renderErr := a.browserSidecar.RenderHTML(ctx, targetURL, cookieVal); renderErr == nil {
			reExtracted := ExtractFromHTML(renderedHTML, targetURL, sel)
			if strings.TrimSpace(reExtracted.PlainText) != "" {
				rv.Title = firstNonEmpty(reExtracted.Title, rv.Title)
				if reExtracted.Byline != "" {
					byline := reExtracted.Byline
					rv.Byline = &byline
				}
				if parsedPub, ok := parsePublishedAt(reExtracted.PublishedAt); ok {
					rv.PublishedAt = parsedPub
				}
				rv.CleanHTML = reExtracted.CleanHTML
				rv.PlainText = reExtracted.PlainText
				rv.UsedAuthCookie = usedCookie
				rv.AuthExpired = false
				rv.FallbackToRSS = false
				_ = a.db.UpdateArticleBody(ctx, article.ID, reExtracted.PlainText)
				return rv, article, source, reExtracted, nil
			}
		}
	}

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		rv.UsedAuthCookie = usedCookie
		if usedCookie {
			rv.AuthExpired = true
		}
		rv.FallbackToRSS = true
		return rv, article, source, fallbackExtracted, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		rv.UsedAuthCookie = usedCookie
		rv.FallbackToRSS = true
		return rv, article, source, fallbackExtracted, nil
	}

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, maxHTMLBytes))
	if err != nil {
		rv.UsedAuthCookie = usedCookie
		rv.FallbackToRSS = true
		return rv, article, source, fallbackExtracted, nil
	}

	baseURL := targetURL
	if resp.Request != nil && resp.Request.URL != nil {
		baseURL = resp.Request.URL.String()
	}

	extracted := ExtractFromHTML(string(rawBody), baseURL, sel)
	if a.browserSidecar != nil && len(strings.TrimSpace(extracted.PlainText)) < 120 {
		if renderedHTML, renderErr := a.browserSidecar.RenderHTML(ctx, targetURL, cookieVal); renderErr == nil {
			reExtracted := ExtractFromHTML(renderedHTML, baseURL, sel)
			if strings.TrimSpace(reExtracted.PlainText) != "" {
				extracted = reExtracted
			}
		}
	}
	if strings.TrimSpace(extracted.PlainText) == "" {
		rv.UsedAuthCookie = usedCookie
		rv.FallbackToRSS = true
		return rv, article, source, fallbackExtracted, nil
	}

	if extracted.Title != "" {
		rv.Title = extracted.Title
	}
	if extracted.Byline != "" {
		byline := extracted.Byline
		rv.Byline = &byline
	}
	if parsedPub, ok := parsePublishedAt(extracted.PublishedAt); ok {
		rv.PublishedAt = parsedPub
	}
	rv.CleanHTML = extracted.CleanHTML
	rv.PlainText = extracted.PlainText
	rv.UsedAuthCookie = usedCookie
	rv.AuthExpired = false
	rv.FallbackToRSS = false

	_ = a.db.UpdateArticleBody(ctx, article.ID, extracted.PlainText)
	return rv, article, source, extracted, nil
}

// ArchiveArticle fetches reader-mode content, localizes up to 15 safe images,
// writes article.md and/or compiles article.pdf, records metadata in SQLite,
// and emits "archive.completed".
func (a *Archiver) ArchiveArticle(ctx context.Context, userID, articleID, format string) (db.Archive, error) {
	normFmt := strings.ToLower(strings.TrimSpace(format))
	switch normFmt {
	case "markdown", "pdf", "both":
	default:
		return db.Archive{}, fmt.Errorf("invalid archive format %q: must be markdown, pdf, or both", format)
	}
	if a.archiveRoot == "" {
		return db.Archive{}, errors.New("archive root directory is not configured")
	}

	// Verify article exists before inserting a processing row.
	if _, err := a.db.GetArticle(ctx, articleID); err != nil {
		return db.Archive{}, err
	}

	ar, err := a.db.CreateArchive(ctx, db.Archive{
		UserID:    userID,
		ArticleID: articleID,
		Format:    normFmt,
		Status:    "processing",
	})
	if err != nil {
		return db.Archive{}, err
	}

	fail := func(cause error) (db.Archive, error) {
		msg := cause.Error()
		ar.Status = "failed"
		ar.ErrorMessage = &msg
		updated, updErr := a.db.UpdateArchive(ctx, ar)
		if updErr != nil {
			return ar, cause
		}
		return updated, cause
	}

	rv, article, source, extracted, err := a.fetchArticleContent(ctx, userID, articleID)
	if err != nil {
		return fail(err)
	}

	now := time.Now().UTC()
	pubTime := now
	if rv.PublishedAt > 0 {
		pubTime = time.Unix(rv.PublishedAt, 0).UTC()
	}

	slug := slugify(rv.Title)
	id8 := shortID(ar.ID)
	relDir := filepath.ToSlash(filepath.Join(
		pubTime.Format("2006"),
		pubTime.Format("01"),
		fmt.Sprintf("%s-%s-%s", pubTime.Format("2006-01-02"), slug, id8),
	))

	archiveDir, err := a.ResolveSafePath(relDir)
	if err != nil {
		return fail(fmt.Errorf("resolve archive directory: %w", err))
	}
	if err := os.MkdirAll(archiveDir, 0o750); err != nil {
		return fail(fmt.Errorf("create archive directory: %w", err))
	}
	ar.AssetsDir = &relDir

	localImages := a.downloadImages(ctx, archiveDir, extracted.ImageURLs)

	rating := a.resolveSourceRating(ctx, userID, source)
	digest := sha256Hex(rv.PlainText)

	meta := ArchiveMetadata{
		Title:         rv.Title,
		SourceName:    source.DisplayName,
		Domain:        source.Domain,
		Author:        derefString(rv.Byline),
		CanonicalURL:  rv.CanonicalURL,
		PublishedAt:   pubTime.Format(time.RFC3339),
		ArchivedAt:    now.Format(time.RFC3339),
		ClusterID:     derefString(article.ClusterID),
		Lean:          rating.Lean,
		Factuality:    rating.Factuality,
		Ownership:     derefString(rating.Ownership),
		ContentSHA256: digest,
	}

	if normFmt == "markdown" || normFmt == "both" {
		md := RenderMarkdown(meta, extracted.Blocks, localImages)
		mdPath := filepath.Join(archiveDir, "article.md")
		if err := os.WriteFile(mdPath, []byte(md), 0o640); err != nil {
			return fail(fmt.Errorf("write markdown archive: %w", err))
		}
		relMD := relDir + "/article.md"
		ar.MarkdownPath = &relMD
	}

	if normFmt == "pdf" || normFmt == "both" {
		typSource := RenderTypstSource(meta, extracted.Blocks, localImages)
		pdfPath := filepath.Join(archiveDir, "article.pdf")
		if err := CompilePDF(ctx, a.typstBin, archiveDir, typSource, pdfPath); err != nil {
			return fail(fmt.Errorf("compile pdf archive: %w", err))
		}
		relPDF := relDir + "/article.pdf"
		ar.PDFPath = &relPDF
	}

	totalBytes, err := dirSizeBytes(archiveDir)
	if err != nil {
		return fail(fmt.Errorf("measure archive size: %w", err))
	}

	ar.Status = "completed"
	ar.TotalBytes = totalBytes
	ar.ContentSHA256 = &digest
	ar.ErrorMessage = nil

	updated, err := a.db.UpdateArchive(ctx, ar)
	if err != nil {
		return fail(err)
	}

	if a.onEvent != nil {
		a.onEvent("archive.completed", map[string]any{
			"archive_id": updated.ID,
			"article_id": updated.ArticleID,
			"format":     updated.Format,
			"status":     updated.Status,
		})
	}
	return updated, nil
}

// ResolveSafePath resolves relPath strictly inside archiveRoot, rejecting empty paths,
// absolute paths, backslashes, traversal sequences, and symlink escapes.
func (a *Archiver) ResolveSafePath(relPath string) (string, error) {
	if a.archiveRoot == "" {
		return "", errors.New("archive root is not configured")
	}
	if strings.TrimSpace(relPath) == "" {
		return "", errors.New("path is empty")
	}
	if strings.ContainsRune(relPath, '\x00') || strings.ContainsRune(relPath, '\\') {
		return "", errors.New("path contains forbidden characters")
	}
	if filepath.IsAbs(relPath) || strings.HasPrefix(relPath, "/") {
		return "", errors.New("absolute paths are not allowed")
	}

	absRoot, err := filepath.Abs(a.archiveRoot)
	if err != nil {
		return "", fmt.Errorf("resolve archive root: %w", err)
	}
	cleaned := filepath.Clean(relPath)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", errors.New("path escapes archive root")
	}

	target := filepath.Join(absRoot, cleaned)
	rel, err := filepath.Rel(absRoot, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("path escapes archive root")
	}

	// Verify symlink containment when both root and target already exist.
	if realRoot, err := filepath.EvalSymlinks(absRoot); err == nil {
		if realTarget, err := filepath.EvalSymlinks(target); err == nil {
			realRel, relErr := filepath.Rel(realRoot, realTarget)
			if relErr != nil || realRel == "." || realRel == ".." || strings.HasPrefix(realRel, ".."+string(filepath.Separator)) {
				return "", errors.New("path resolves outside archive root")
			}
		}
	}
	return target, nil
}

// DeleteArchive removes the archive directory (after validating containment in archiveRoot)
// and deletes the database record.
func (a *Archiver) DeleteArchive(ctx context.Context, userID, archiveID string) error {
	ar, err := a.db.GetArchive(ctx, userID, archiveID)
	if err != nil {
		return err
	}

	var dirRel string
	switch {
	case ar.AssetsDir != nil && strings.TrimSpace(*ar.AssetsDir) != "":
		dirRel = *ar.AssetsDir
	case ar.MarkdownPath != nil && strings.TrimSpace(*ar.MarkdownPath) != "":
		dirRel = filepath.ToSlash(filepath.Dir(*ar.MarkdownPath))
	case ar.PDFPath != nil && strings.TrimSpace(*ar.PDFPath) != "":
		dirRel = filepath.ToSlash(filepath.Dir(*ar.PDFPath))
	}

	if dirRel != "" {
		safeDir, err := a.ResolveSafePath(dirRel)
		if err != nil {
			return fmt.Errorf("validate archive dir for deletion: %w", err)
		}
		if err := os.RemoveAll(safeDir); err != nil {
			return fmt.Errorf("remove archive directory: %w", err)
		}
	}

	return a.db.DeleteArchive(ctx, userID, archiveID)
}

func (a *Archiver) matchManifest(src db.Source, canonicalURL string) *adapter.Manifest {
	if a.reg == nil {
		return nil
	}
	if src.AdapterID != nil && strings.TrimSpace(*src.AdapterID) != "" {
		if m, ok := a.reg.Get(*src.AdapterID); ok {
			return m
		}
	}
	if m, ok := a.reg.MatchDomain(src.Domain); ok {
		return m
	}
	if u, err := url.Parse(canonicalURL); err == nil && u.Hostname() != "" {
		if m, ok := a.reg.MatchDomain(u.Hostname()); ok {
			return m
		}
	}
	return nil
}

func (a *Archiver) loadPublisherCookie(ctx context.Context, userID, vaultKey string) (string, bool, error) {
	if a.vault == nil || a.db == nil {
		return "", false, nil
	}
	fullKey := strings.TrimSpace(vaultKey)
	if fullKey == "" {
		return "", false, nil
	}

	type candidate struct {
		scope   string
		keyName string
	}
	candidates := []candidate{{scope: "publisher", keyName: fullKey}}
	if prefix, rest, ok := strings.Cut(fullKey, "."); ok && prefix != "" {
		if prefix != "publisher" {
			candidates = append(candidates, candidate{scope: prefix, keyName: fullKey})
		}
		if rest != "" {
			candidates = append(candidates, candidate{scope: prefix, keyName: rest})
		}
	}

	for _, c := range candidates {
		rec, err := a.db.GetVaultSecret(ctx, userID, c.scope, c.keyName)
		if errors.Is(err, db.ErrNotFound) {
			continue
		}
		if err != nil {
			return "", false, err
		}
		plaintext, err := a.vault.Decrypt(rec.UserID, rec.Scope, rec.KeyName, vault.Envelope{
			Nonce:      rec.Nonce,
			Ciphertext: rec.Ciphertext,
			KeyVersion: rec.KeyVersion,
		})
		if err != nil {
			return "", false, err
		}
		val := strings.TrimSpace(string(plaintext))
		if val == "" {
			return "", false, nil
		}
		return val, true, nil
	}
	return "", false, nil
}

func (a *Archiver) cloneClientForRequest(stripCookieOnCrossHost bool) *http.Client {
	cp := *a.httpClient
	prevCheck := cp.CheckRedirect
	cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		if !isSafeHTTPURL(req.URL.String()) {
			return fmt.Errorf("redirect blocked: disallowed scheme %q", req.URL.Scheme)
		}
		if stripCookieOnCrossHost && len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
			req.Header.Del("Cookie")
		}
		if prevCheck != nil {
			return prevCheck(req, via)
		}
		return nil
	}
	return &cp
}

func (a *Archiver) downloadImages(ctx context.Context, archiveDir string, imageURLs []string) map[string]string {
	localImages := make(map[string]string)
	if len(imageURLs) == 0 {
		return localImages
	}

	imgDir := filepath.Join(archiveDir, "images")
	createdDir := false
	client := a.cloneClientForRequest(true)
	saved := 0

	for _, imgURL := range imageURLs {
		if saved >= maxArchiveImages {
			break
		}
		if !isSafeHTTPURL(imgURL) {
			continue
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, imgURL, nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", defaultUserAgent)
		req.Header.Set("Accept", "image/jpeg,image/png,image/webp,image/gif;q=0.9,*/*;q=0.1")

		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			_ = resp.Body.Close()
			continue
		}

		mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if err != nil {
			_ = resp.Body.Close()
			continue
		}
		ext, ok := allowedImageExt(mediaType)
		if !ok {
			_ = resp.Body.Close()
			continue
		}

		data, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes+1))
		_ = resp.Body.Close()
		if err != nil || len(data) == 0 || len(data) > maxImageBytes {
			continue
		}
		if !matchesImageMagic(mediaType, data) {
			continue
		}

		if !createdDir {
			if err := os.MkdirAll(imgDir, 0o750); err != nil {
				break
			}
			createdDir = true
		}

		saved++
		filename := fmt.Sprintf("img-%02d%s", saved, ext)
		if err := os.WriteFile(filepath.Join(imgDir, filename), data, 0o640); err != nil {
			saved--
			continue
		}
		localImages[imgURL] = filename
	}
	return localImages
}

func (a *Archiver) resolveSourceRating(ctx context.Context, userID string, src db.Source) adapter.ResolvedRating {
	var manifests []adapter.RatingPackManifest
	if rows, err := a.db.ListRatingPacks(ctx); err == nil {
		for _, row := range rows {
			var entries []adapter.RatingPackEntry
			if err := json.Unmarshal([]byte(row.EntriesJSON), &entries); err != nil {
				continue
			}
			enabled := row.Enabled
			manifests = append(manifests, adapter.RatingPackManifest{
				SchemaVersion: 1,
				PackID:        row.ID,
				Name:          row.Name,
				Version:       row.Version,
				Priority:      row.Priority,
				Enabled:       &enabled,
				Sources:       entries,
			})
		}
	}

	var ovPtr *db.RatingOverride
	if overrides, err := a.db.ListRatingOverrides(ctx, userID); err == nil {
		if ov, ok := overrides[src.ID]; ok {
			cp := ov
			ovPtr = &cp
		}
	}
	return adapter.ResolveRating(src, manifests, ovPtr)
}

func allowedImageExt(mediaType string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image/jpeg":
		return ".jpg", true
	case "image/png":
		return ".png", true
	case "image/webp":
		return ".webp", true
	case "image/gif":
		return ".gif", true
	default:
		return "", false
	}
}

func matchesImageMagic(mediaType string, data []byte) bool {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image/jpeg":
		return len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF
	case "image/png":
		return len(data) >= 8 &&
			data[0] == 0x89 && data[1] == 'P' && data[2] == 'N' && data[3] == 'G' &&
			data[4] == 0x0D && data[5] == 0x0A && data[6] == 0x1A && data[7] == 0x0A
	case "image/gif":
		return len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a")
	case "image/webp":
		return len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP"
	default:
		return false
	}
}

func parsePublishedAt(raw string) (int64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Unix(), true
		}
	}
	return 0, false
}

func slugify(s string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if unicode.IsSpace(r) || r == '-' || r == '_' || r == '/' {
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= 60 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "article"
	}
	return out
}

func shortID(id string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(id) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			if b.Len() == 8 {
				break
			}
		}
	}
	if b.Len() == 0 {
		return "snapshot"
	}
	return b.String()
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func dirSizeBytes(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	return total, err
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
