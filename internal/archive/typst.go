package archive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ErrTypstUnavailable is returned when the configured Typst binary cannot be found.
var ErrTypstUnavailable = errors.New("typst binary not found in PATH")

const typstCompileTimeout = 30 * time.Second

// EscapeTypst escapes characters that carry markup or code meaning in Typst content mode.
func EscapeTypst(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '#', '*', '_', '$', '<', '>', '@', '\\', '[', ']', '~', '`':
			b.WriteByte('\\')
			b.WriteByte(s[i])
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// RenderTypstSource renders a print-friendly Typst document using escaped metadata
// and content blocks, referencing localized images inside archiveDir/images/.
func RenderTypstSource(meta ArchiveMetadata, blocks []ContentBlock, localImages map[string]string) string {
	var b strings.Builder

	b.WriteString(`#set document(title: "`)
	b.WriteString(escapeTypstString(meta.Title))
	b.WriteString(`", author: "`)
	b.WriteString(escapeTypstString(meta.Author))
	b.WriteString("\")\n")
	b.WriteString("#set page(paper: \"us-letter\", margin: (x: 0.9in, y: 0.9in), numbering: \"1\")\n")
	b.WriteString("#set text(size: 10.5pt)\n")
	b.WriteString("#set par(justify: false, leading: 0.65em)\n\n")

	if title := strings.TrimSpace(meta.Title); title != "" {
		b.WriteString("#text(size: 20pt, weight: \"bold\")[")
		b.WriteString(EscapeTypst(title))
		b.WriteString("]\n\n")
	}

	var metaLines []string
	if meta.SourceName != "" {
		src := meta.SourceName
		if meta.Domain != "" {
			src += " (" + meta.Domain + ")"
		}
		metaLines = append(metaLines, "Source: "+EscapeTypst(src))
	}
	if meta.Author != "" {
		metaLines = append(metaLines, "Author: "+EscapeTypst(meta.Author))
	}
	if meta.PublishedAt != "" {
		metaLines = append(metaLines, "Published: "+EscapeTypst(meta.PublishedAt))
	}
	if meta.ArchivedAt != "" {
		metaLines = append(metaLines, "Archived: "+EscapeTypst(meta.ArchivedAt))
	}
	if meta.Lean != "" || meta.Factuality != nil {
		parts := []string{}
		if meta.Lean != "" {
			parts = append(parts, "Lean: "+EscapeTypst(meta.Lean))
		}
		if meta.Factuality != nil {
			parts = append(parts, "Factuality: "+EscapeTypst(strconv.FormatFloat(*meta.Factuality, 'f', -1, 64)))
		}
		metaLines = append(metaLines, strings.Join(parts, " | "))
	}
	if meta.Ownership != "" {
		metaLines = append(metaLines, "Ownership: "+EscapeTypst(meta.Ownership))
	}
	if meta.CanonicalURL != "" {
		metaLines = append(metaLines, "URL: "+EscapeTypst(meta.CanonicalURL))
	}
	if meta.ContentSHA256 != "" {
		metaLines = append(metaLines, "SHA-256: "+EscapeTypst(meta.ContentSHA256))
	}
	if len(metaLines) > 0 {
		b.WriteString("#text(size: 9pt, fill: luma(80))[\n")
		b.WriteString(strings.Join(metaLines, " \\\n"))
		b.WriteString("\n]\n\n")
	}
	b.WriteString("#line(length: 100%, stroke: 0.5pt + luma(160))\n\n")

	titleTrim := strings.TrimSpace(meta.Title)
	for i, blk := range blocks {
		if i == 0 && blk.Kind == "h1" && titleTrim != "" && strings.TrimSpace(blk.Text) == titleTrim {
			continue
		}
		switch blk.Kind {
		case "h1":
			if t := strings.TrimSpace(blk.Text); t != "" {
				b.WriteString("= ")
				b.WriteString(EscapeTypst(t))
				b.WriteString("\n\n")
			}
		case "h2":
			if t := strings.TrimSpace(blk.Text); t != "" {
				b.WriteString("== ")
				b.WriteString(EscapeTypst(t))
				b.WriteString("\n\n")
			}
		case "h3":
			if t := strings.TrimSpace(blk.Text); t != "" {
				b.WriteString("=== ")
				b.WriteString(EscapeTypst(t))
				b.WriteString("\n\n")
			}
		case "h4":
			if t := strings.TrimSpace(blk.Text); t != "" {
				b.WriteString("==== ")
				b.WriteString(EscapeTypst(t))
				b.WriteString("\n\n")
			}
		case "p":
			if t := strings.TrimSpace(blk.Text); t != "" {
				b.WriteString(EscapeTypst(t))
				b.WriteString("\n\n")
			}
		case "blockquote":
			if t := strings.TrimSpace(blk.Text); t != "" {
				b.WriteString("#quote(block: true)[")
				b.WriteString(EscapeTypst(t))
				b.WriteString("]\n\n")
			}
		case "li":
			if t := strings.TrimSpace(blk.Text); t != "" {
				b.WriteString("- ")
				b.WriteString(EscapeTypst(t))
				b.WriteString("\n")
			}
		case "code":
			if strings.TrimSpace(blk.Text) != "" {
				b.WriteString(`#raw("`)
				b.WriteString(escapeTypstString(blk.Text))
				b.WriteString(`", block: true)`)
				b.WriteString("\n\n")
			}
		case "img":
			ref := resolveLocalImageRef(blk.URL, localImages)
			if ref == "" {
				continue
			}
			if alt := strings.TrimSpace(blk.Alt); alt != "" {
				b.WriteString(`#figure(image("`)
				b.WriteString(escapeTypstString(ref))
				b.WriteString(`", width: 90%, alt: "`)
				b.WriteString(escapeTypstString(alt))
				b.WriteString(`"), caption: [`)
				b.WriteString(EscapeTypst(alt))
				b.WriteString("])\n\n")
			} else {
				b.WriteString(`#image("`)
				b.WriteString(escapeTypstString(ref))
				b.WriteString(`", width: 90%)`)
				b.WriteString("\n\n")
			}
		}
	}

	return b.String()
}

// CompilePDF compiles typSource into outPDFPath using typstBin with --root set to archiveDir.
// It writes a temporary .typ file inside archiveDir and always removes it before returning.
func CompilePDF(ctx context.Context, typstBin, archiveDir, typSource, outPDFPath string) error {
	bin := strings.TrimSpace(typstBin)
	if bin == "" {
		bin = "typst"
	}

	var resolvedBin string
	if !filepath.IsAbs(bin) {
		looked, err := exec.LookPath(bin)
		if err != nil {
			return ErrTypstUnavailable
		}
		resolvedBin = looked
	} else {
		if _, err := os.Stat(bin); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return ErrTypstUnavailable
			}
			return fmt.Errorf("stat typst binary: %w", err)
		}
		resolvedBin = bin
	}

	tmpFile, err := os.CreateTemp(archiveDir, "article-*.typ")
	if err != nil {
		return fmt.Errorf("create temp typst source: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer func() {
		_ = os.Remove(tmpPath)
	}()

	if _, err := tmpFile.WriteString(typSource); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write temp typst source: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp typst source: %w", err)
	}

	runCtx, cancel := context.WithTimeout(ctx, typstCompileTimeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, resolvedBin, "compile", "--root", archiveDir, tmpPath, outPDFPath)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(output.String())
		if msg != "" {
			return fmt.Errorf("typst compile failed: %w: %s", err, msg)
		}
		return fmt.Errorf("typst compile failed: %w", err)
	}
	return nil
}

func escapeTypstString(s string) string {
	var b strings.Builder
	b.Grow(len(s))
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
			b.WriteRune(r)
		}
	}
	return b.String()
}
