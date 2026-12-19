package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/newspaparr/newspaparr/internal/db"
)

func (s *Server) handleListVaultSecrets(w http.ResponseWriter, r *http.Request) {
	items, err := s.db.ListVaultSecrets(r.Context(), s.currentUserID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handlePutVaultSecret(w http.ResponseWriter, r *http.Request) {
	if s.vault == nil {
		writeError(w, http.StatusServiceUnavailable, "credential vault not configured")
		return
	}
	scope := strings.TrimSpace(r.PathValue("scope"))
	keyName := strings.TrimSpace(r.PathValue("key_name"))
	if scope == "" || keyName == "" {
		writeError(w, http.StatusBadRequest, "scope and key_name are required")
		return
	}

	var body struct {
		Value string `json:"value"`
	}
	if err := decodeJSONBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Value == "" {
		writeError(w, http.StatusBadRequest, "value must not be empty")
		return
	}

	userID := s.currentUserID(r)
	plaintext := []byte(body.Value)
	env, err := s.vault.Encrypt(userID, scope, keyName, 1, plaintext)
	for i := range plaintext {
		plaintext[i] = 0
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	meta, err := s.db.UpsertVaultSecret(r.Context(), db.VaultSecretRecord{
		UserID: userID,
		VaultSecretMeta: db.VaultSecretMeta{
			Scope:      scope,
			KeyName:    keyName,
			KeyVersion: env.KeyVersion,
		},
		Nonce:      env.Nonce,
		Ciphertext: env.Ciphertext,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, meta)
}

func (s *Server) handleDeleteVaultSecret(w http.ResponseWriter, r *http.Request) {
	scope := strings.TrimSpace(r.PathValue("scope"))
	keyName := strings.TrimSpace(r.PathValue("key_name"))
	if err := s.db.DeleteVaultSecret(r.Context(), s.currentUserID(r), scope, keyName); errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "secret not found")
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
