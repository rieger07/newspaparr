package archive

import (
	"encoding/json"
	stdhtml "html"
	"net/url"
	"strings"
	"unicode"

	"github.com/newspaparr/newspaparr/internal/adapter"
	"golang.org/x/net/html"
)

// ContentBlock represents a single sanitized structural element extracted from an article.
// Kind is one of: h1, h2, h3, h4, p, blockquote, li, code, img.
type ContentBlock struct {
	Kind string `json:"kind"`
	Text string `json:"text,omitempty"`
	URL  string `json:"url,omitempty"`
	Alt  string `json:"alt,omitempty"`
}

// ArchiveMetadata carries provenance and rating metadata rendered into Markdown and Typst archives.
type ArchiveMetadata struct {
	Title         string
	SourceName    string
	Domain        string
	Author        string
	CanonicalURL  string
	PublishedAt   string
	ArchivedAt    string
	ClusterID     string
	Lean          string
	Factuality    *float64
	Ownership     string
	ContentSHA256 string
}

// ExtractedArticle holds sanitized reader-mode content and metadata parsed from raw HTML.
type ExtractedArticle struct {
	Title       string
	Byline      string
	PublishedAt string
	Lead        string
	CleanHTML   string
	PlainText   string
	Blocks      []ContentBlock
	ImageURLs   []string
}

var defaultStripTags = map[string]struct{}{
	"script":   {},
	"style":    {},
	"noscript": {},
	"iframe":   {},
	"svg":      {},
	"form":     {},
	"nav":      {},
	"header":   {},
	"footer":   {},
	"aside":    {},
	"button":   {},
	"input":    {},
	"select":   {},
	"textarea": {},
	"canvas":   {},
	"template": {},
	"object":   {},
	"embed":    {},
	"applet":   {},
	"meta":     {},
	"link":     {},
}

var positiveClassHints = []string{
	"article", "body", "content", "entry", "main", "page", "post", "story", "text", "richtext",
}

var negativeClassHints = []string{
	"ad-", "ads-", "advert", "banner", "combx", "comment", "cookie", "footer", "footnote",
	"masthead", "menu", "meta", "nav", "newsletter", "outbrain", "paywall", "popup", "promo",
	"related", "scroll", "share", "sidebar", "social", "sponsor", "subscribe", "widget",
}

// ExtractFromHTML parses rawHTML with golang.org/x/net/html, extracts JSON-LD and
// OpenGraph metadata, strips boilerplate and adapter remove rules, selects the main
// container via adapter selectors or Readability-style paragraph density scoring, and
// emits strictly allowlisted CleanHTML, structured Blocks, PlainText, and deduplicated
// absolute http/https ImageURLs.
func ExtractFromHTML(rawHTML, baseURL string, sel *adapter.ManifestSelectors) ExtractedArticle {
	doc, err := html.Parse(strings.NewReader(rawHTML))
	if err != nil || doc == nil {
		return ExtractedArticle{}
	}

	var parsedBase *url.URL
	if trimmed := strings.TrimSpace(baseURL); trimmed != "" {
		if u, err := url.Parse(trimmed); err == nil && (isHTTPScheme(u.Scheme) && u.Host != "") {
			parsedBase = u
		}
	}

	meta := extractDocumentMetadata(doc, parsedBase, sel)

	// Strip non-content elements and adapter remove rules before body scoring.
	var removeSelectors []compiledSelector
	if sel != nil {
		removeSelectors = compileSelectors(sel.Remove)
	}
	stripUnwantedNodes(doc, removeSelectors)

	container := selectMainContainer(doc, sel)
	blocks, imgURLs := extractBlocks(container, parsedBase)

	if len(blocks) == 0 {
		fallbackText := normalizeText(collectNodeText(container))
		if fallbackText != "" {
			blocks = BlocksFromPlainText(fallbackText)
		}
	}

	// Append metadata images (JSON-LD / OpenGraph) deduplicated after body images.
	seenImgs := make(map[string]struct{}, len(imgURLs)+len(meta.images))
	for _, u := range imgURLs {
		seenImgs[u] = struct{}{}
	}
	for _, u := range meta.images {
		if _, exists := seenImgs[u]; exists {
			continue
		}
		seenImgs[u] = struct{}{}
		imgURLs = append(imgURLs, u)
	}

	title := meta.title
	if title == "" {
		for _, b := range blocks {
			if b.Kind == "h1" && b.Text != "" {
				title = b.Text
				break
			}
		}
	}
	if title == "" {
		title = meta.docTitle
	}

	lead := meta.description
	if lead == "" {
		for _, b := range blocks {
			if b.Kind == "p" && b.Text != "" {
				lead = b.Text
				break
			}
		}
	}

	return ExtractedArticle{
		Title:       title,
		Byline:      meta.byline,
		PublishedAt: meta.publishedAt,
		Lead:        lead,
		CleanHTML:   RenderCleanHTML(blocks),
		PlainText:   plainTextFromBlocks(blocks),
		Blocks:      blocks,
		ImageURLs:   imgURLs,
	}
}

// BlocksFromPlainText splits plain text on blank lines into paragraph ContentBlocks.
func BlocksFromPlainText(text string) []ContentBlock {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	chunks := strings.Split(normalized, "\n\n")
	blocks := make([]ContentBlock, 0, len(chunks))
	for _, chunk := range chunks {
		cleaned := normalizeText(chunk)
		if cleaned == "" {
			continue
		}
		blocks = append(blocks, ContentBlock{Kind: "p", Text: cleaned})
	}
	return blocks
}

// RenderCleanHTML reconstructs strictly allowlisted safe HTML directly from ContentBlocks.
func RenderCleanHTML(blocks []ContentBlock) string {
	var b strings.Builder
	inList := false
	closeList := func() {
		if inList {
			b.WriteString("</ul>\n")
			inList = false
		}
	}

	for _, blk := range blocks {
		if blk.Kind != "li" {
			closeList()
		}
		switch blk.Kind {
		case "h1", "h2", "h3", "h4", "p", "blockquote":
			if blk.Text == "" {
				continue
			}
			b.WriteByte('<')
			b.WriteString(blk.Kind)
			b.WriteByte('>')
			b.WriteString(stdhtml.EscapeString(blk.Text))
			b.WriteString("</")
			b.WriteString(blk.Kind)
			b.WriteString(">\n")
		case "li":
			if blk.Text == "" {
				continue
			}
			if !inList {
				b.WriteString("<ul>\n")
				inList = true
			}
			b.WriteString("<li>")
			b.WriteString(stdhtml.EscapeString(blk.Text))
			b.WriteString("</li>\n")
		case "code":
			if blk.Text == "" {
				continue
			}
			b.WriteString("<pre><code>")
			b.WriteString(stdhtml.EscapeString(blk.Text))
			b.WriteString("</code></pre>\n")
		case "img":
			if !isSafeHTTPURL(blk.URL) {
				continue
			}
			b.WriteString(`<figure><img src="`)
			b.WriteString(stdhtml.EscapeString(blk.URL))
			b.WriteString(`" alt="`)
			b.WriteString(stdhtml.EscapeString(blk.Alt))
			b.WriteString(`"></figure>` + "\n")
		}
	}
	closeList()
	return strings.TrimSpace(b.String())
}

func plainTextFromBlocks(blocks []ContentBlock) string {
	parts := make([]string, 0, len(blocks))
	for _, blk := range blocks {
		if blk.Kind == "img" {
			continue
		}
		txt := blk.Text
		if blk.Kind != "code" {
			txt = normalizeText(txt)
		} else {
			txt = strings.TrimSpace(txt)
		}
		if txt == "" {
			continue
		}
		parts = append(parts, txt)
	}
	return strings.Join(parts, "\n\n")
}

type docMetadata struct {
	title       string
	docTitle    string
	byline      string
	publishedAt string
	description string
	images      []string
}

func extractDocumentMetadata(doc *html.Node, base *url.URL, sel *adapter.ManifestSelectors) docMetadata {
	var meta docMetadata
	var jsonLDTitle, jsonLDByline, jsonLDPub, jsonLDDesc string
	var jsonLDImages []string
	var ogTitle, ogDesc, ogPub, metaAuthor string
	var ogImages []string
	var firstH1, firstTimeAttr string

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "title":
				if meta.docTitle == "" {
					meta.docTitle = normalizeText(collectNodeText(n))
				}
			case "h1":
				if firstH1 == "" {
					firstH1 = normalizeText(collectNodeText(n))
				}
			case "time":
				if firstTimeAttr == "" {
					firstTimeAttr = strings.TrimSpace(getAttr(n, "datetime"))
				}
			case "meta":
				prop := strings.ToLower(strings.TrimSpace(getAttr(n, "property")))
				name := strings.ToLower(strings.TrimSpace(getAttr(n, "name")))
				content := strings.TrimSpace(getAttr(n, "content"))
				key := prop
				if key == "" {
					key = name
				}
				if content != "" {
					switch key {
					case "og:title", "twitter:title":
						if ogTitle == "" {
							ogTitle = content
						}
					case "og:description", "description", "twitter:description":
						if ogDesc == "" {
							ogDesc = content
						}
					case "article:published_time", "og:article:published_time", "pubdate", "publishdate", "dc.date":
						if ogPub == "" {
							ogPub = content
						}
					case "article:author", "author", "byl":
						if metaAuthor == "" {
							metaAuthor = content
						}
					case "og:image", "twitter:image":
						if resolved := resolveSafeHTTPURL(content, base); resolved != "" {
							ogImages = append(ogImages, resolved)
						}
					}
				}
			case "script":
				scriptType := strings.ToLower(strings.TrimSpace(getAttr(n, "type")))
				if strings.Contains(scriptType, "ld+json") {
					raw := strings.TrimSpace(collectRawText(n))
					if raw != "" {
						ld := parseJSONLDArticle(raw, base)
						if jsonLDTitle == "" {
							jsonLDTitle = ld.title
						}
						if jsonLDByline == "" {
							jsonLDByline = ld.byline
						}
						if jsonLDPub == "" {
							jsonLDPub = ld.publishedAt
						}
						if jsonLDDesc == "" {
							jsonLDDesc = ld.description
						}
						jsonLDImages = append(jsonLDImages, ld.images...)
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	var selHeadline, selByline, selPub string
	if sel != nil {
		selHeadline = firstSelectorValue(doc, sel.Headline, false)
		selByline = firstSelectorValue(doc, sel.Byline, false)
		selPub = firstSelectorValue(doc, sel.PublishedAt, true)
	}

	meta.title = firstNonEmpty(selHeadline, jsonLDTitle, ogTitle, firstH1)
	meta.byline = firstNonEmpty(selByline, jsonLDByline, metaAuthor)
	meta.publishedAt = firstNonEmpty(selPub, jsonLDPub, ogPub, firstTimeAttr)
	meta.description = firstNonEmpty(jsonLDDesc, ogDesc)
	meta.images = append(meta.images, jsonLDImages...)
	meta.images = append(meta.images, ogImages...)
	return meta
}

func firstSelectorValue(doc *html.Node, rawSelectors []string, preferDatetime bool) string {
	compiled := compileSelectors(rawSelectors)
	for _, s := range compiled {
		nodes := findMatchingNodes(doc, s)
		for _, n := range nodes {
			if n.Data == "meta" {
				if val := strings.TrimSpace(getAttr(n, "content")); val != "" {
					return val
				}
				continue
			}
			if preferDatetime {
				if dt := strings.TrimSpace(getAttr(n, "datetime")); dt != "" {
					return dt
				}
			}
			if val := normalizeText(collectNodeText(n)); val != "" {
				return val
			}
		}
	}
	return ""
}

func parseJSONLDArticle(raw string, base *url.URL) docMetadata {
	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return docMetadata{}
	}
	var out docMetadata
	var visit func(any)
	visit = func(v any) {
		switch tv := v.(type) {
		case []any:
			for _, item := range tv {
				visit(item)
			}
		case map[string]any:
			if isArticleJSONLDType(tv["@type"]) {
				if out.title == "" {
					out.title = normalizeText(stringFromAny(tv["headline"]))
				}
				if out.description == "" {
					out.description = normalizeText(stringFromAny(tv["description"]))
				}
				if out.publishedAt == "" {
					out.publishedAt = firstNonEmpty(
						strings.TrimSpace(stringFromAny(tv["datePublished"])),
						strings.TrimSpace(stringFromAny(tv["dateCreated"])),
					)
				}
				if out.byline == "" {
					out.byline = extractJSONLDAuthors(tv["author"])
				}
				for _, img := range extractJSONLDImages(tv["image"], base) {
					out.images = append(out.images, img)
				}
			}
			if graph, ok := tv["@graph"]; ok {
				visit(graph)
			}
		}
	}
	visit(parsed)
	return out
}

func isArticleJSONLDType(raw any) bool {
	check := func(s string) bool {
		t := strings.ToLower(strings.TrimSpace(s))
		return t == "newsarticle" || t == "article" ||
			t == "reportagenewsarticle" || t == "opinionnewsarticle" ||
			t == "analysisnewsarticle" || t == "backgroundnewsarticle" ||
			t == "blogposting"
	}
	switch tv := raw.(type) {
	case string:
		return check(tv)
	case []any:
		for _, item := range tv {
			if s, ok := item.(string); ok && check(s) {
				return true
			}
		}
	}
	return false
}

func extractJSONLDAuthors(raw any) string {
	var names []string
	var collect func(any)
	collect = func(v any) {
		switch tv := v.(type) {
		case string:
			if n := normalizeText(tv); n != "" {
				names = append(names, n)
			}
		case map[string]any:
			if n := normalizeText(stringFromAny(tv["name"])); n != "" {
				names = append(names, n)
			}
		case []any:
			for _, item := range tv {
				collect(item)
			}
		}
	}
	collect(raw)
	return strings.Join(names, ", ")
}

func extractJSONLDImages(raw any, base *url.URL) []string {
	var urls []string
	var collect func(any)
	collect = func(v any) {
		switch tv := v.(type) {
		case string:
			if u := resolveSafeHTTPURL(tv, base); u != "" {
				urls = append(urls, u)
			}
		case map[string]any:
			if u := resolveSafeHTTPURL(stringFromAny(tv["url"]), base); u != "" {
				urls = append(urls, u)
			}
		case []any:
			for _, item := range tv {
				collect(item)
			}
		}
	}
	collect(raw)
	return urls
}

func stringFromAny(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func stripUnwantedNodes(root *html.Node, removeSelectors []compiledSelector) {
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		for c := n.FirstChild; c != nil; {
			next := c.NextSibling
			if shouldStripNode(c, removeSelectors) {
				n.RemoveChild(c)
				c = next
				continue
			}
			walk(c)
			c = next
		}
	}
	walk(root)
}

func shouldStripNode(n *html.Node, removeSelectors []compiledSelector) bool {
	if n.Type == html.CommentNode || n.Type == html.DoctypeNode {
		return true
	}
	if n.Type != html.ElementNode {
		return false
	}
	if n.Data == "html" || n.Data == "body" {
		return false
	}
	if _, banned := defaultStripTags[n.Data]; banned {
		return true
	}
	for _, s := range removeSelectors {
		if matchesSelector(n, s) {
			return true
		}
	}
	return false
}

func selectMainContainer(doc *html.Node, sel *adapter.ManifestSelectors) *html.Node {
	if sel != nil && len(sel.Body) > 0 {
		for _, cs := range compileSelectors(sel.Body) {
			matches := findMatchingNodes(doc, cs)
			var best *html.Node
			bestLen := 0
			for _, m := range matches {
				tLen := len(normalizeText(collectNodeText(m)))
				if tLen > bestLen {
					bestLen = tLen
					best = m
				}
			}
			if best != nil {
				return best
			}
		}
	}

	// Readability-style paragraph density scoring over article/main/section/div.
	var best *html.Node
	bestScore := 0.0
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "article", "main", "section", "div":
				score := scoreCandidateNode(n)
				if score > bestScore {
					bestScore = score
					best = n
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	if best != nil {
		return best
	}
	if body := findFirstElement(doc, "body"); body != nil {
		return body
	}
	return doc
}

func scoreCandidateNode(n *html.Node) float64 {
	var totalTextLen, pTextLen, linkTextLen, pCount, commas int
	var walk func(*html.Node, bool, bool)
	walk = func(cur *html.Node, inP, inA bool) {
		if cur.Type == html.TextNode {
			txt := normalizeText(cur.Data)
			l := len(txt)
			totalTextLen += l
			if inP {
				pTextLen += l
				commas += strings.Count(txt, ",")
			}
			if inA {
				linkTextLen += l
			}
			return
		}
		if cur.Type == html.ElementNode {
			nextInP := inP || cur.Data == "p"
			nextInA := inA || cur.Data == "a"
			if cur.Data == "p" {
				if len(normalizeText(collectNodeText(cur))) >= 20 {
					pCount++
				}
			}
			for c := cur.FirstChild; c != nil; c = c.NextSibling {
				walk(c, nextInP, nextInA)
			}
		}
	}
	walk(n, false, false)

	if totalTextLen == 0 || (pCount == 0 && pTextLen == 0) {
		return 0
	}

	base := 0.0
	switch n.Data {
	case "article":
		base += 25
	case "main":
		base += 15
	case "section":
		base += 5
	}

	classAndID := strings.ToLower(getAttr(n, "class") + " " + getAttr(n, "id"))
	for _, hint := range positiveClassHints {
		if strings.Contains(classAndID, hint) {
			base += 25
			break
		}
	}
	for _, hint := range negativeClassHints {
		if strings.Contains(classAndID, hint) {
			base -= 25
			break
		}
	}

	linkDensity := float64(linkTextLen) / float64(totalTextLen)
	contentScore := float64(pTextLen)/20.0 + float64(pCount)*5.0 + float64(commas)*2.0
	score := (base + contentScore) * (1.0 - min(linkDensity, 0.9))
	if linkDensity > 0.5 {
		score *= 0.2
	}
	// Slightly favor tighter containers over outer wrappers holding large non-paragraph boilerplate.
	if pTextLen > 0 && totalTextLen > pTextLen*4 {
		score *= 0.75
	}
	// Break exact ties lightly toward deeper containers with the same paragraph content.
	nonPRatio := float64(pTextLen) / float64(totalTextLen)
	score += nonPRatio * 2.0
	return score
}

func extractBlocks(root *html.Node, base *url.URL) ([]ContentBlock, []string) {
	var blocks []ContentBlock
	var imgURLs []string
	seenImgs := make(map[string]struct{})

	addImage := func(rawURL, alt string) {
		resolved := resolveSafeHTTPURL(rawURL, base)
		if resolved == "" {
			return
		}
		cleanAlt := normalizeText(alt)
		blocks = append(blocks, ContentBlock{Kind: "img", URL: resolved, Alt: cleanAlt})
		if _, ok := seenImgs[resolved]; !ok {
			seenImgs[resolved] = struct{}{}
			imgURLs = append(imgURLs, resolved)
		}
	}

	extractImgNode := func(n *html.Node) {
		if isTrackingPixel(n) {
			return
		}
		rawSrc := strings.TrimSpace(getAttr(n, "src"))
		if rawSrc == "" || strings.HasPrefix(strings.ToLower(rawSrc), "data:") {
			rawSrc = strings.TrimSpace(getAttr(n, "data-src"))
		}
		addImage(rawSrc, getAttr(n, "alt"))
	}

	var collectNestedImgs func(*html.Node)
	collectNestedImgs = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode {
				if c.Data == "img" {
					extractImgNode(c)
					continue
				}
				collectNestedImgs(c)
			}
		}
	}

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type != html.ElementNode {
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
			return
		}

		switch n.Data {
		case "h1", "h2", "h3", "h4", "h5", "h6":
			kind := n.Data
			if kind == "h5" || kind == "h6" {
				kind = "h4"
			}
			if txt := normalizeText(collectNodeText(n)); txt != "" {
				blocks = append(blocks, ContentBlock{Kind: kind, Text: txt})
			}
			collectNestedImgs(n)
			return
		case "p":
			if txt := normalizeText(collectNodeText(n)); txt != "" {
				blocks = append(blocks, ContentBlock{Kind: "p", Text: txt})
			}
			collectNestedImgs(n)
			return
		case "blockquote":
			if txt := normalizeText(collectNodeText(n)); txt != "" {
				blocks = append(blocks, ContentBlock{Kind: "blockquote", Text: txt})
			}
			collectNestedImgs(n)
			return
		case "li":
			if txt := normalizeListItemText(n); txt != "" {
				blocks = append(blocks, ContentBlock{Kind: "li", Text: txt})
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.ElementNode {
					if c.Data == "ul" || c.Data == "ol" {
						walk(c)
					} else if c.Data == "img" {
						extractImgNode(c)
					} else {
						collectNestedImgs(c)
					}
				}
			}
			return
		case "pre":
			codeTxt := strings.Trim(strings.ReplaceAll(collectRawText(n), "\r\n", "\n"), "\n")
			if strings.TrimSpace(codeTxt) != "" {
				blocks = append(blocks, ContentBlock{Kind: "code", Text: codeTxt})
			}
			return
		case "img":
			extractImgNode(n)
			return
		case "figure":
			var caption string
			var imgs []*html.Node
			var scanFig func(*html.Node)
			scanFig = func(cur *html.Node) {
				for c := cur.FirstChild; c != nil; c = c.NextSibling {
					if c.Type == html.ElementNode {
						if c.Data == "img" {
							imgs = append(imgs, c)
							continue
						}
						if c.Data == "figcaption" && caption == "" {
							caption = normalizeText(collectNodeText(c))
							continue
						}
						scanFig(c)
					}
				}
			}
			scanFig(n)
			if len(imgs) > 0 {
				for _, img := range imgs {
					if isTrackingPixel(img) {
						continue
					}
					rawSrc := strings.TrimSpace(getAttr(img, "src"))
					if rawSrc == "" || strings.HasPrefix(strings.ToLower(rawSrc), "data:") {
						rawSrc = strings.TrimSpace(getAttr(img, "data-src"))
					}
					alt := getAttr(img, "alt")
					if strings.TrimSpace(alt) == "" {
						alt = caption
					}
					addImage(rawSrc, alt)
				}
				return
			}
		}

		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return blocks, imgURLs
}

func isTrackingPixel(img *html.Node) bool {
	return strings.TrimSpace(getAttr(img, "width")) == "1" &&
		strings.TrimSpace(getAttr(img, "height")) == "1"
}

func findFirstElement(root *html.Node, tag string) *html.Node {
	if root.Type == html.ElementNode && root.Data == tag {
		return root
	}
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		if found := findFirstElement(c, tag); found != nil {
			return found
		}
	}
	return nil
}

func collectRawText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
			return
		}
		if cur.Type == html.ElementNode && cur.Data == "br" {
			b.WriteByte('\n')
			return
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func collectNodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
			return
		}
		if cur.Type == html.ElementNode {
			if cur.Data == "br" || isBlockBreakTag(cur.Data) {
				b.WriteByte(' ')
			}
			for c := cur.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
			if isBlockBreakTag(cur.Data) {
				b.WriteByte(' ')
			}
		}
	}
	walk(n)
	return b.String()
}

func normalizeListItemText(li *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
			return
		}
		if cur.Type == html.ElementNode {
			if cur.Data == "ul" || cur.Data == "ol" {
				return
			}
			if cur.Data == "br" || isBlockBreakTag(cur.Data) {
				b.WriteByte(' ')
			}
			for c := cur.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
		}
	}
	walk(li)
	return normalizeText(b.String())
}

func isBlockBreakTag(tag string) bool {
	switch tag {
	case "p", "div", "li", "h1", "h2", "h3", "h4", "h5", "h6", "blockquote", "tr":
		return true
	default:
		return false
	}
}

func normalizeText(s string) string {
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r)
	})
	return strings.Join(fields, " ")
}

func getAttr(n *html.Node, name string) string {
	target := strings.ToLower(name)
	for _, a := range n.Attr {
		if strings.ToLower(a.Key) == target {
			return a.Val
		}
	}
	return ""
}

func isHTTPScheme(scheme string) bool {
	s := strings.ToLower(scheme)
	return s == "http" || s == "https"
}

func isSafeHTTPURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	return isHTTPScheme(u.Scheme) && u.Host != ""
}

func resolveSafeHTTPURL(raw string, base *url.URL) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "vbscript:") {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	if !isHTTPScheme(u.Scheme) || u.Host == "" {
		return ""
	}
	u.Fragment = ""
	return u.String()
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

// --- Lightweight CSS selector matcher supporting tag, .class, #id, [attr='val'],
// tag.class, tag[attr='val'], and space-separated descendant combinators. ---

type attrMatcher struct {
	key      string
	op       string // "", "=", "*="
	val      string
	hasValue bool
}

type simpleSelector struct {
	tag     string
	id      string
	classes []string
	attrs   []attrMatcher
}

type compiledSelector struct {
	chain []simpleSelector
}

func compileSelectors(raw []string) []compiledSelector {
	out := make([]compiledSelector, 0, len(raw))
	for _, entry := range raw {
		for _, part := range splitSelectorList(entry) {
			tokens := splitDescendantTokens(part)
			if len(tokens) == 0 {
				continue
			}
			var chain []simpleSelector
			valid := true
			for _, tok := range tokens {
				ss, ok := parseSimpleSelector(tok)
				if !ok {
					valid = false
					break
				}
				chain = append(chain, ss)
			}
			if valid && len(chain) > 0 {
				out = append(out, compiledSelector{chain: chain})
			}
		}
	}
	return out
}

func splitSelectorList(s string) []string {
	var parts []string
	var cur strings.Builder
	var quote byte
	brackets := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			cur.WriteByte(ch)
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
			cur.WriteByte(ch)
		case '[':
			brackets++
			cur.WriteByte(ch)
		case ']':
			if brackets > 0 {
				brackets--
			}
			cur.WriteByte(ch)
		case ',':
			if brackets == 0 {
				if t := strings.TrimSpace(cur.String()); t != "" {
					parts = append(parts, t)
				}
				cur.Reset()
				continue
			}
			cur.WriteByte(ch)
		default:
			cur.WriteByte(ch)
		}
	}
	if t := strings.TrimSpace(cur.String()); t != "" {
		parts = append(parts, t)
	}
	return parts
}

func splitDescendantTokens(s string) []string {
	var tokens []string
	var cur strings.Builder
	var quote byte
	brackets := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			cur.WriteByte(ch)
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
			cur.WriteByte(ch)
		case '[':
			brackets++
			cur.WriteByte(ch)
		case ']':
			if brackets > 0 {
				brackets--
			}
			cur.WriteByte(ch)
		case ' ', '\t', '\n', '\r':
			if brackets == 0 {
				if cur.Len() > 0 {
					tokens = append(tokens, cur.String())
					cur.Reset()
				}
				continue
			}
			cur.WriteByte(ch)
		default:
			cur.WriteByte(ch)
		}
	}
	if cur.Len() > 0 {
		tokens = append(tokens, cur.String())
	}
	return tokens
}

func parseSimpleSelector(raw string) (simpleSelector, bool) {
	var ss simpleSelector
	i := 0
	n := len(raw)
	for i < n {
		switch raw[i] {
		case '.':
			i++
			start := i
			for i < n && raw[i] != '.' && raw[i] != '#' && raw[i] != '[' {
				i++
			}
			if i == start {
				return ss, false
			}
			ss.classes = append(ss.classes, raw[start:i])
		case '#':
			i++
			start := i
			for i < n && raw[i] != '.' && raw[i] != '#' && raw[i] != '[' {
				i++
			}
			if i == start {
				return ss, false
			}
			ss.id = raw[start:i]
		case '[':
			i++
			end := -1
			var quote byte
			for j := i; j < n; j++ {
				if quote != 0 {
					if raw[j] == quote {
						quote = 0
					}
					continue
				}
				if raw[j] == '\'' || raw[j] == '"' {
					quote = raw[j]
					continue
				}
				if raw[j] == ']' {
					end = j
					break
				}
			}
			if end == -1 {
				return ss, false
			}
			expr := strings.TrimSpace(raw[i:end])
			i = end + 1
			am, ok := parseAttrMatcher(expr)
			if !ok {
				return ss, false
			}
			ss.attrs = append(ss.attrs, am)
		default:
			start := i
			for i < n && raw[i] != '.' && raw[i] != '#' && raw[i] != '[' {
				i++
			}
			tag := strings.ToLower(strings.TrimSpace(raw[start:i]))
			if tag == "" || tag == "*" {
				continue
			}
			ss.tag = tag
		}
	}
	return ss, ss.tag != "" || ss.id != "" || len(ss.classes) > 0 || len(ss.attrs) > 0
}

func parseAttrMatcher(expr string) (attrMatcher, bool) {
	if expr == "" {
		return attrMatcher{}, false
	}
	if key, val, ok := strings.Cut(expr, "*="); ok {
		return attrMatcher{
			key:      strings.ToLower(strings.TrimSpace(key)),
			op:       "*=",
			val:      unquoteCSS(strings.TrimSpace(val)),
			hasValue: true,
		}, strings.TrimSpace(key) != ""
	}
	if key, val, ok := strings.Cut(expr, "="); ok {
		return attrMatcher{
			key:      strings.ToLower(strings.TrimSpace(key)),
			op:       "=",
			val:      unquoteCSS(strings.TrimSpace(val)),
			hasValue: true,
		}, strings.TrimSpace(key) != ""
	}
	return attrMatcher{key: strings.ToLower(expr)}, true
}

func unquoteCSS(s string) string {
	if len(s) >= 2 && ((s[0] == '\'' && s[len(s)-1] == '\'') || (s[0] == '"' && s[len(s)-1] == '"')) {
		return s[1 : len(s)-1]
	}
	return s
}

func matchesSelector(n *html.Node, sel compiledSelector) bool {
	if n == nil || n.Type != html.ElementNode || len(sel.chain) == 0 {
		return false
	}
	idx := len(sel.chain) - 1
	if !matchesSimple(n, sel.chain[idx]) {
		return false
	}
	idx--
	for anc := n.Parent; anc != nil && idx >= 0; anc = anc.Parent {
		if anc.Type == html.ElementNode && matchesSimple(anc, sel.chain[idx]) {
			idx--
		}
	}
	return idx < 0
}

func matchesSimple(n *html.Node, ss simpleSelector) bool {
	if ss.tag != "" && n.Data != ss.tag {
		return false
	}
	if ss.id != "" && getAttr(n, "id") != ss.id {
		return false
	}
	if len(ss.classes) > 0 {
		classSet := strings.Fields(getAttr(n, "class"))
		for _, want := range ss.classes {
			found := false
			for _, have := range classSet {
				if have == want {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
	}
	for _, am := range ss.attrs {
		val, exists := lookupAttr(n, am.key)
		if !exists {
			return false
		}
		if !am.hasValue {
			continue
		}
		switch am.op {
		case "=":
			if val != am.val {
				return false
			}
		case "*=":
			if !strings.Contains(val, am.val) {
				return false
			}
		}
	}
	return true
}

func lookupAttr(n *html.Node, lowerKey string) (string, bool) {
	for _, a := range n.Attr {
		if strings.ToLower(a.Key) == lowerKey {
			return a.Val, true
		}
	}
	return "", false
}

func findMatchingNodes(root *html.Node, sel compiledSelector) []*html.Node {
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && matchesSelector(n, sel) {
			out = append(out, n)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return out
}
