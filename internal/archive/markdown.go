package archive

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// RenderMarkdown formats an archived article with deterministic YAML frontmatter
// and clean Markdown body, rewriting localized image URLs to relative images/<file>.
func RenderMarkdown(meta ArchiveMetadata, blocks []ContentBlock, localImages map[string]string) string {
	var b strings.Builder

	// Deterministic YAML frontmatter in fixed key order.
	b.WriteString("---\n")
	writeYAMLString(&b, "title", meta.Title)
	writeYAMLString(&b, "source", meta.SourceName)
	writeYAMLString(&b, "domain", meta.Domain)
	writeYAMLString(&b, "author", meta.Author)
	writeYAMLString(&b, "canonical_url", meta.CanonicalURL)
	writeYAMLString(&b, "published_at", meta.PublishedAt)
	writeYAMLString(&b, "archived_at", meta.ArchivedAt)
	writeYAMLString(&b, "cluster_id", meta.ClusterID)
	writeYAMLString(&b, "lean", meta.Lean)
	if meta.Factuality != nil {
		b.WriteString("factuality: ")
		b.WriteString(strconv.FormatFloat(*meta.Factuality, 'f', -1, 64))
		b.WriteByte('\n')
	} else {
		b.WriteString("factuality: null\n")
	}
	writeYAMLString(&b, "ownership", meta.Ownership)
	writeYAMLString(&b, "content_sha256", meta.ContentSHA256)
	b.WriteString("---\n\n")

	var parts []string
	titleTrim := strings.TrimSpace(meta.Title)
	if titleTrim != "" {
		firstIsSameH1 := len(blocks) > 0 && blocks[0].Kind == "h1" && strings.TrimSpace(blocks[0].Text) == titleTrim
		if !firstIsSameH1 {
			parts = append(parts, "# "+titleTrim)
		}
	}

	var listItems []string
	flushList := func() {
		if len(listItems) > 0 {
			parts = append(parts, strings.Join(listItems, "\n"))
			listItems = listItems[:0]
		}
	}

	for _, blk := range blocks {
		if blk.Kind != "li" {
			flushList()
		}
		switch blk.Kind {
		case "h1":
			if t := strings.TrimSpace(blk.Text); t != "" {
				parts = append(parts, "# "+t)
			}
		case "h2":
			if t := strings.TrimSpace(blk.Text); t != "" {
				parts = append(parts, "## "+t)
			}
		case "h3":
			if t := strings.TrimSpace(blk.Text); t != "" {
				parts = append(parts, "### "+t)
			}
		case "h4":
			if t := strings.TrimSpace(blk.Text); t != "" {
				parts = append(parts, "#### "+t)
			}
		case "p":
			if t := strings.TrimSpace(blk.Text); t != "" {
				parts = append(parts, t)
			}
		case "blockquote":
			if t := strings.TrimSpace(blk.Text); t != "" {
				lines := strings.Split(t, "\n")
				for i, line := range lines {
					lines[i] = "> " + line
				}
				parts = append(parts, strings.Join(lines, "\n"))
			}
		case "li":
			if t := strings.TrimSpace(blk.Text); t != "" {
				listItems = append(listItems, "- "+t)
			}
		case "code":
			if strings.TrimSpace(blk.Text) != "" {
				fence := markdownCodeFence(blk.Text)
				parts = append(parts, fence+"\n"+blk.Text+"\n"+fence)
			}
		case "img":
			target := resolveLocalImageRef(blk.URL, localImages)
			if target == "" {
				if isSafeHTTPURL(blk.URL) {
					target = blk.URL
				} else {
					continue
				}
			}
			alt := strings.ReplaceAll(blk.Alt, "[", `\[`)
			alt = strings.ReplaceAll(alt, "]", `\]`)
			parts = append(parts, fmt.Sprintf("![%s](%s)", alt, target))
		}
	}
	flushList()

	if len(parts) > 0 {
		b.WriteString(strings.Join(parts, "\n\n"))
	}
	b.WriteByte('\n')
	return b.String()
}

func resolveLocalImageRef(remoteURL string, localImages map[string]string) string {
	if len(localImages) == 0 {
		return ""
	}
	local, ok := localImages[remoteURL]
	if !ok || strings.TrimSpace(local) == "" {
		return ""
	}
	base := filepath.Base(filepath.ToSlash(strings.TrimSpace(local)))
	if base == "" || base == "." || base == ".." {
		return ""
	}
	return "images/" + base
}

func markdownCodeFence(code string) string {
	maxRun := 0
	run := 0
	for i := 0; i < len(code); i++ {
		if code[i] == '`' {
			run++
			if run > maxRun {
				maxRun = run
			}
		} else {
			run = 0
		}
	}
	if maxRun < 3 {
		return "```"
	}
	return strings.Repeat("`", maxRun+1)
}

func writeYAMLString(b *strings.Builder, key, val string) {
	b.WriteString(key)
	b.WriteString(": ")
	b.WriteString(yamlDoubleQuote(val))
	b.WriteByte('\n')
}

// yamlDoubleQuote encodes s as a deterministic YAML 1.2 double-quoted string.
func yamlDoubleQuote(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
