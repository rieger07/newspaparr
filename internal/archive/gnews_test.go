package archive

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIsGoogleNewsArticleURL(t *testing.T) {
	cases := []struct {
		url  string
		want bool
	}{
		{"https://news.google.com/rss/articles/CBMiTest123?oc=5", true},
		{"https://news.google.com/articles/CBMiTest123", true},
		{"http://news.google.com/rss/articles/abc", true},
		{"https://news.google.com/search?q=apnews", false},
		{"https://apnews.com/article/test-story", false},
		{"https://www.reuters.com/world/test-story", false},
		{"ftp://news.google.com/rss/articles/abc", false},
		{"not-a-url", false},
	}
	for _, tc := range cases {
		if got := isGoogleNewsArticleURL(tc.url); got != tc.want {
			t.Errorf("isGoogleNewsArticleURL(%q) = %v, want %v", tc.url, got, tc.want)
		}
	}
}

func TestResolveGoogleNewsURL(t *testing.T) {
	const wantURL = "https://apnews.com/article/test-story"
	const articleID = "CBMiTestArticleID"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/articles/"+articleID:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><body><c-wiz data-n-a-sg="sig123" data-n-a-ts="1797654000"></c-wiz></body></html>`))
		case r.Method == http.MethodPost && r.URL.Path == "/_/DotsSplashUi/data/batchexecute":
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			freq := r.FormValue("f.req")
			if !strings.Contains(freq, articleID) || !strings.Contains(freq, "sig123") || !strings.Contains(freq, "1797654000") {
				http.Error(w, "missing expected payload fields", http.StatusBadRequest)
				return
			}
			innerBytes, _ := json.Marshal([]any{"garturlres", wantURL, 1})
			outerBytes, _ := json.Marshal([]any{[]any{"wrb.fr", "Fbv4je", string(innerBytes), nil, nil, nil, "generic"}})
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write([]byte(")]}'\n\n123\n" + string(outerBytes) + "\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	got, err := resolveGoogleNewsURL(
		context.Background(),
		srv.Client(),
		srv.URL,
		"https://news.google.com/rss/articles/"+articleID+"?oc=5",
	)
	if err != nil {
		t.Fatalf("resolveGoogleNewsURL error: %v", err)
	}
	if got != wantURL {
		t.Fatalf("resolveGoogleNewsURL = %q, want %q", got, wantURL)
	}
}
