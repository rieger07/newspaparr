package ingest

import (
	"encoding/xml"
	"fmt"
	"io"
	"sort"
	"strings"
)

const maxOPMLBytes = 10 << 20

// OPMLFeed represents a single feed subscription entry imported from or exported to OPML.
type OPMLFeed struct {
	Title    string
	XMLURL   string
	HTMLURL  string
	Category string
}

type opmlDocument struct {
	XMLName xml.Name `xml:"opml"`
	Version string   `xml:"version,attr"`
	Head    opmlHead `xml:"head"`
	Body    opmlBody `xml:"body"`
}

type opmlHead struct {
	Title string `xml:"title,omitempty"`
}

type opmlBody struct {
	Outlines []opmlOutline `xml:"outline"`
}

type opmlOutline struct {
	Text     string        `xml:"text,attr"`
	Title    string        `xml:"title,attr,omitempty"`
	Type     string        `xml:"type,attr,omitempty"`
	XMLURL   string        `xml:"xmlUrl,attr,omitempty"`
	HTMLURL  string        `xml:"htmlUrl,attr,omitempty"`
	Category string        `xml:"category,attr,omitempty"`
	Outlines []opmlOutline `xml:"outline,omitempty"`
}

// ParseOPML parses an OPML 1.0/2.0 document, preserving nested category outline paths.
func ParseOPML(r io.Reader) ([]OPMLFeed, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxOPMLBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read opml: %w", err)
	}
	if int64(len(data)) > maxOPMLBytes {
		return nil, fmt.Errorf("opml exceeds %d byte limit", maxOPMLBytes)
	}

	var doc opmlDocument
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse opml xml: %w", err)
	}

	var feeds []OPMLFeed
	walkOutlines(doc.Body.Outlines, "", &feeds)
	return feeds, nil
}

func walkOutlines(outlines []opmlOutline, parentCategory string, feeds *[]OPMLFeed) {
	for _, o := range outlines {
		xmlURL := strings.TrimSpace(o.XMLURL)
		label := firstNonEmpty(strings.TrimSpace(o.Title), strings.TrimSpace(o.Text))
		folderLabel := firstNonEmpty(strings.TrimSpace(o.Text), strings.TrimSpace(o.Title))

		if xmlURL != "" {
			category := strings.TrimSpace(o.Category)
			if category == "" {
				category = parentCategory
			}
			*feeds = append(*feeds, OPMLFeed{
				Title:    firstNonEmpty(label, xmlURL),
				XMLURL:   xmlURL,
				HTMLURL:  strings.TrimSpace(o.HTMLURL),
				Category: category,
			})
		}

		if len(o.Outlines) > 0 {
			nextCategory := parentCategory
			if xmlURL == "" && folderLabel != "" {
				if nextCategory != "" {
					nextCategory += "/" + folderLabel
				} else {
					nextCategory = folderLabel
				}
			}
			walkOutlines(o.Outlines, nextCategory, feeds)
		}
	}
}

type opmlNode struct {
	name     string
	feeds    []OPMLFeed
	children map[string]*opmlNode
}

// ExportOPML serializes feeds as OPML 2.0 XML, nesting slash-delimited categories.
func ExportOPML(title string, feeds []OPMLFeed) ([]byte, error) {
	root := &opmlNode{children: make(map[string]*opmlNode)}
	for _, feed := range feeds {
		xmlURL := strings.TrimSpace(feed.XMLURL)
		if xmlURL == "" {
			continue
		}
		segments := splitCategoryPath(feed.Category)
		curr := root
		for _, seg := range segments {
			child, ok := curr.children[seg]
			if !ok {
				child = &opmlNode{
					name:     seg,
					children: make(map[string]*opmlNode),
				}
				curr.children[seg] = child
			}
			curr = child
		}
		curr.feeds = append(curr.feeds, OPMLFeed{
			Title:   firstNonEmpty(strings.TrimSpace(feed.Title), xmlURL),
			XMLURL:  xmlURL,
			HTMLURL: strings.TrimSpace(feed.HTMLURL),
		})
	}

	doc := opmlDocument{
		Version: "2.0",
		Head:    opmlHead{Title: strings.TrimSpace(title)},
		Body:    opmlBody{Outlines: buildOutlines(root)},
	}
	encoded, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal opml: %w", err)
	}
	return append([]byte(xml.Header), append(encoded, '\n')...), nil
}

func buildOutlines(node *opmlNode) []opmlOutline {
	var out []opmlOutline
	for _, f := range node.feeds {
		out = append(out, opmlOutline{
			Text:    f.Title,
			Title:   f.Title,
			Type:    "rss",
			XMLURL:  f.XMLURL,
			HTMLURL: f.HTMLURL,
		})
	}

	names := make([]string, 0, len(node.children))
	for name := range node.children {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		child := node.children[name]
		out = append(out, opmlOutline{
			Text:     name,
			Title:    name,
			Outlines: buildOutlines(child),
		})
	}
	return out
}

func splitCategoryPath(category string) []string {
	parts := strings.Split(category, "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
