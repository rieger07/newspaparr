package ingest

import (
	"net/url"
	"path"
	"sort"
	"strings"
	"unicode"
)

var defaultStripPatterns = []string{
	"utm_*",
	"fbclid",
	"gclid",
	"ref",
	"mc_cid",
	"mc_eid",
}

var commonSlugExtensions = []string{
	".html",
	".htm",
	".php",
	".aspx",
	".asp",
	".xml",
}

// CanonicalizeURL normalizes a URL by stripping fragments and tracking query parameters,
// sorting remaining query parameters, and extracting lowercase non-numeric slug tokens.
func CanonicalizeURL(rawURL string, extraStrip []string) (canonical string, slugTokens string, err error) {
	if err := ValidateURLScheme(rawURL); err != nil {
		return "", "", err
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", "", err
	}

	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	if (u.Scheme == "http" && u.Port() == "80") || (u.Scheme == "https" && u.Port() == "443") {
		host := u.Hostname()
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		u.Host = host
	}

	u.Fragment = ""
	u.RawFragment = ""

	if len(u.Path) > 1 {
		u.Path = strings.TrimRight(u.Path, "/")
	}
	if u.Path == "" {
		u.RawPath = ""
	}

	patterns := make([]string, 0, len(defaultStripPatterns)+len(extraStrip))
	for _, p := range defaultStripPatterns {
		patterns = append(patterns, strings.ToLower(strings.TrimSpace(p)))
	}
	for _, p := range extraStrip {
		if trimmed := strings.ToLower(strings.TrimSpace(p)); trimmed != "" {
			patterns = append(patterns, trimmed)
		}
	}

	if u.RawQuery != "" {
		q := u.Query()
		for k := range q {
			if shouldStripParam(strings.ToLower(k), patterns) {
				delete(q, k)
				continue
			}
			sort.Strings(q[k])
		}
		if len(q) == 0 {
			u.RawQuery = ""
			u.ForceQuery = false
		} else {
			u.RawQuery = q.Encode()
		}
	} else {
		u.ForceQuery = false
	}

	slugTokens = extractSlugTokens(u.Path)
	return u.String(), slugTokens, nil
}

func shouldStripParam(key string, patterns []string) bool {
	for _, pattern := range patterns {
		if key == pattern {
			return true
		}
		matched, err := path.Match(pattern, key)
		if err == nil && matched {
			return true
		}
	}
	return false
}

func extractSlugTokens(rawPath string) string {
	decoded, err := url.PathUnescape(rawPath)
	if err != nil {
		decoded = rawPath
	}
	lower := strings.ToLower(decoded)
	for _, ext := range commonSlugExtensions {
		if strings.HasSuffix(lower, ext) {
			lower = strings.TrimSuffix(lower, ext)
			break
		}
	}

	parts := strings.FieldsFunc(lower, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	tokens := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" || isAllDigits(part) {
			continue
		}
		tokens = append(tokens, part)
	}
	return strings.Join(tokens, " ")
}

func isAllDigits(s string) bool {
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return len(s) > 0
}
