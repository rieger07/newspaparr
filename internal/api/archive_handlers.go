package api

import (
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/newspaparr/newspaparr/internal/archive"
	"github.com/newspaparr/newspaparr/internal/db"
)

func (s *Server) handleArticleReader(w http.ResponseWriter, r *http.Request) {
	if s.archiver == nil {
		writeError(w, http.StatusServiceUnavailable, "reader-mode archiver not configured")
		return
	}
	userID := s.currentUserID(r)
	articleID := r.PathValue("id")

	rv, err := s.archiver.FetchReaderView(r.Context(), userID, articleID)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "article not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	st, _ := s.db.GetArticleState(r.Context(), userID, articleID)
	writeJSON(w, http.StatusOK, map[string]any{
		"article_id":       rv.ArticleID,
		"title":            rv.Title,
		"byline":           rv.Byline,
		"published_at":     rv.PublishedAt,
		"canonical_url":    rv.CanonicalURL,
		"clean_html":       rv.CleanHTML,
		"plain_text":       rv.PlainText,
		"used_auth_cookie": rv.UsedAuthCookie,
		"auth_expired":     rv.AuthExpired,
		"fallback_to_rss":  rv.FallbackToRSS,
		"is_read":          st.IsRead,
		"is_starred":       st.IsStarred,
	})
}

func (s *Server) handleArticleState(w http.ResponseWriter, r *http.Request) {
	userID := s.currentUserID(r)
	articleID := r.PathValue("id")
	if _, err := s.db.GetArticle(r.Context(), articleID); errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "article not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var body struct {
		IsRead    *bool `json:"is_read"`
		IsStarred *bool `json:"is_starred"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	st, err := s.db.SetArticleState(r.Context(), userID, articleID, body.IsRead, body.IsStarred)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"article_id": st.ArticleID,
		"is_read":    st.IsRead,
		"is_starred": st.IsStarred,
		"read_at":    st.ReadAt,
		"starred_at": st.StarredAt,
	})
}

func (s *Server) handleListArchives(w http.ResponseWriter, r *http.Request) {
	items, err := s.db.ListArchives(r.Context(), s.currentUserID(r), 100)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCreateArchive(w http.ResponseWriter, r *http.Request) {
	if s.archiver == nil {
		writeError(w, http.StatusServiceUnavailable, "archiver not configured")
		return
	}
	var body struct {
		ArticleID string `json:"article_id"`
		Format    string `json:"format"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	body.ArticleID = strings.TrimSpace(body.ArticleID)
	body.Format = strings.ToLower(strings.TrimSpace(body.Format))
	if body.Format == "" {
		body.Format = "markdown"
	}
	if body.ArticleID == "" {
		writeError(w, http.StatusBadRequest, "article_id is required")
		return
	}
	if body.Format != "markdown" && body.Format != "pdf" && body.Format != "both" {
		writeError(w, http.StatusBadRequest, "format must be markdown, pdf, or both")
		return
	}

	ar, err := s.archiver.ArchiveArticle(r.Context(), s.currentUserID(r), body.ArticleID, body.Format)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "article not found")
		return
	}
	if err != nil && !errors.Is(err, archive.ErrTypstUnavailable) {
		if ar.ID != "" {
			writeJSON(w, http.StatusCreated, ar)
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, ar)
}

func (s *Server) handleGetArchive(w http.ResponseWriter, r *http.Request) {
	ar, err := s.db.GetArchive(r.Context(), s.currentUserID(r), r.PathValue("id"))
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "archive not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ar)
}

func (s *Server) handleDownloadArchive(w http.ResponseWriter, r *http.Request) {
	if s.archiver == nil {
		writeError(w, http.StatusServiceUnavailable, "archiver not configured")
		return
	}
	ar, err := s.db.GetArchive(r.Context(), s.currentUserID(r), r.PathValue("id"))
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "archive not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	format := strings.ToLower(strings.TrimSpace(r.PathValue("format")))
	var relPath *string
	var contentType, ext string
	switch format {
	case "markdown", "md":
		relPath = ar.MarkdownPath
		contentType = "text/markdown; charset=utf-8"
		ext = ".md"
	case "pdf":
		relPath = ar.PDFPath
		contentType = "application/pdf"
		ext = ".pdf"
	default:
		writeError(w, http.StatusBadRequest, "format must be markdown or pdf")
		return
	}
	if relPath == nil || *relPath == "" {
		writeError(w, http.StatusNotFound, "requested archive format not available")
		return
	}

	absPath, err := s.archiver.ResolveSafePath(*relPath)
	if err != nil {
		writeError(w, http.StatusForbidden, "invalid archive path")
		return
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		writeError(w, http.StatusNotFound, "archive file not found on disk")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", `attachment; filename="article-`+ar.ID[:min(8, len(ar.ID))]+ext+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleDeleteArchive(w http.ResponseWriter, r *http.Request) {
	if s.archiver == nil {
		writeError(w, http.StatusServiceUnavailable, "archiver not configured")
		return
	}
	if err := s.archiver.DeleteArchive(r.Context(), s.currentUserID(r), r.PathValue("id")); errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "archive not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRunRetention(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC().Unix()
	cutoff := now - int64(s.retentionDays)*86400
	report, err := s.db.RunRetentionPrune(r.Context(), cutoff, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, report)
}
