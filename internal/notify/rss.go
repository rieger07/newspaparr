package notify

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/newspaparr/newspaparr/internal/db"
)

type rssDocument struct {
	XMLName xml.Name   `xml:"rss"`
	Version string     `xml:"version,attr"`
	Channel rssChannel `xml:"channel"`
}

type rssChannel struct {
	Title         string    `xml:"title"`
	Link          string    `xml:"link"`
	Description   string    `xml:"description"`
	LastBuildDate string    `xml:"lastBuildDate,omitempty"`
	Items         []rssItem `xml:"item"`
}

type rssItem struct {
	Title       string  `xml:"title"`
	Link        string  `xml:"link,omitempty"`
	Description string  `xml:"description"`
	Category    string  `xml:"category,omitempty"`
	GUID        rssGUID `xml:"guid"`
	PubDate     string  `xml:"pubDate"`
}

type rssGUID struct {
	IsPermaLink bool   `xml:"isPermaLink,attr"`
	Value       string `xml:",chardata"`
}

// GenerateRSSToken creates a random token formatted as np_rss_<32-hex> and returns
// both the plaintext token (to show once) and its lowercase SHA-256 hex digest.
func GenerateRSSToken() (plaintext, sha256Hex string, err error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("generate rss token: %w", err)
	}
	plaintext = "np_rss_" + hex.EncodeToString(buf)
	sum := sha256.Sum256([]byte(plaintext))
	sha256Hex = hex.EncodeToString(sum[:])
	return plaintext, sha256Hex, nil
}

// RenderRSSFeed serializes alert clusters as a valid RSS 2.0 XML document.
func RenderRSSFeed(title, link, description string, clusters []db.Cluster, baseURL string) ([]byte, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.TrimSpace(title) == "" {
		title = "Newspaparr Alerts"
	}
	if strings.TrimSpace(link) == "" {
		link = base
	}
	if strings.TrimSpace(description) == "" {
		description = "Personalized story cluster alerts from Newspaparr"
	}

	var newest int64
	items := make([]rssItem, 0, len(clusters))
	for _, cl := range clusters {
		pubEpoch := clusterPubEpoch(cl)
		if pubEpoch > newest {
			newest = pubEpoch
		}

		itemLink := link
		if base != "" {
			itemLink = base + "/?cluster=" + url.QueryEscape(cl.ID)
		}

		items = append(items, rssItem{
			Title:       cl.Headline,
			Link:        itemLink,
			Description: formatClusterSummary(cl),
			Category:    cl.PrimaryCategory,
			GUID: rssGUID{
				IsPermaLink: false,
				Value:       "newspaparr:cluster:" + cl.ID,
			},
			PubDate: time.Unix(pubEpoch, 0).UTC().Format(time.RFC1123Z),
		})
	}

	doc := rssDocument{
		Version: "2.0",
		Channel: rssChannel{
			Title:       title,
			Link:        link,
			Description: description,
			Items:       items,
		},
	}
	if newest > 0 {
		doc.Channel.LastBuildDate = time.Unix(newest, 0).UTC().Format(time.RFC1123Z)
	}

	body, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal rss feed: %w", err)
	}
	out := make([]byte, 0, len(xml.Header)+len(body)+1)
	out = append(out, xml.Header...)
	out = append(out, body...)
	out = append(out, '\n')
	return out, nil
}

func clusterPubEpoch(cl db.Cluster) int64 {
	switch {
	case cl.LastPublishedAt > 0:
		return cl.LastPublishedAt
	case cl.FirstPublishedAt > 0:
		return cl.FirstPublishedAt
	case cl.UpdatedAt > 0:
		return cl.UpdatedAt
	case cl.CreatedAt > 0:
		return cl.CreatedAt
	default:
		return time.Now().UTC().Unix()
	}
}

func formatClusterSummary(cl db.Cluster) string {
	var parts []string
	parts = append(parts, fmt.Sprintf("Sources: %d independent (%d articles)", cl.CountedSourceCount, cl.ArticleCount))
	spectrum := fmt.Sprintf(
		"Spectrum: Left %d, Lean Left %d, Center %d, Lean Right %d, Right %d",
		cl.LeftCount, cl.LeanLeftCount, cl.CenterCount, cl.LeanRightCount, cl.RightCount,
	)
	if cl.UnknownCount > 0 {
		spectrum += fmt.Sprintf(", Unknown %d", cl.UnknownCount)
	}
	parts = append(parts, spectrum)
	if side := clusterBlindspotSide(cl); side != "" {
		parts = append(parts, fmt.Sprintf("Blindspot: %s", side))
	}
	if cl.VelocityScore > 0 {
		parts = append(parts, fmt.Sprintf("Velocity: %.2f", cl.VelocityScore))
	}
	return strings.Join(parts, " | ")
}
