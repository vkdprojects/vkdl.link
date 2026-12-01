package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vkdprojects/vkdl.link/internal/db"
	"github.com/vkdprojects/vkdl.link/internal/ident"
)

const maxRetentionDays = 36500 // 100 anos

// SponsorQuota é a cota padrão de uma chave de apoiador: até 200 GB guardados
// para sempre (nunca despejados).
const SponsorQuota int64 = 200 << 30

type keyView struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	RetentionDays int     `json:"retention_days"`
	CreatedAt     string  `json:"created_at"`
	RevokedAt     *string `json:"revoked_at"`
	Active        bool    `json:"active"`
	Sponsor       bool    `json:"sponsor"`
	QuotaBytes    int64   `json:"quota_bytes"` // 0 = sem limite
	UsedBytes     int64   `json:"used_bytes"`
}

func viewKey(k db.APIKey, used int64) keyView {
	v := keyView{ID: k.ID, Name: k.Name, RetentionDays: k.RetentionDays,
		CreatedAt: k.CreatedAt.UTC().Format(time.RFC3339), Active: k.Active(),
		Sponsor: k.Sponsor, QuotaBytes: k.QuotaBytes, UsedBytes: used}
	if k.RevokedAt != nil {
		t := k.RevokedAt.UTC().Format(time.RFC3339)
		v.RevokedAt = &t
	}
	return v
}

func (s *Server) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name          string `json:"name"`
		RetentionDays *int   `json:"retention_days"`
		Sponsor       bool   `json:"sponsor"`
		QuotaBytes    *int64 `json:"quota_bytes"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "JSON inválido. Esperado {\"name\":\"...\",\"retention_days\":30}.")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || utf8.RuneCountInString(req.Name) > 100 {
		writeError(w, http.StatusBadRequest, "bad_request", "\"name\" é obrigatório (até 100 caracteres).")
		return
	}
	days := 0
	if req.RetentionDays != nil {
		days = *req.RetentionDays
	}
	if days < 0 || days > maxRetentionDays {
		writeError(w, http.StatusBadRequest, "bad_request", "\"retention_days\" precisa estar entre 0 (para sempre) e 36500.")
		return
	}
	var quota int64
	if req.Sponsor {
		// apoiador: guardado para sempre, até a cota
		if days != 0 {
			writeError(w, http.StatusBadRequest, "bad_request", "Chave de apoiador guarda para sempre: \"retention_days\" deve ser 0 ou omitido.")
			return
		}
		quota = SponsorQuota
	}
	if req.QuotaBytes != nil {
		quota = *req.QuotaBytes
	}
	if quota < 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "\"quota_bytes\" não pode ser negativo (0 = sem limite).")
		return
	}
	secret := ident.NewAPIKey()
	k := db.APIKey{ID: ident.NewKeyID(), Name: req.Name, KeyHash: ident.HashSecret(secret),
		RetentionDays: days, CreatedAt: s.opt.Now().UTC(), Sponsor: req.Sponsor, QuotaBytes: quota}
	if err := s.db.CreateKey(r.Context(), k); err != nil {
		s.internal(w, "criando chave", err)
		return
	}
	s.log.Info("chave criada", "key_id", k.ID, "retention_days", days, "sponsor", k.Sponsor, "quota_bytes", k.QuotaBytes)
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":             k.ID,
		"name":           k.Name,
		"key":            secret, // mostrada só agora; guardamos apenas o hash
		"retention_days": k.RetentionDays,
		"sponsor":        k.Sponsor,
		"quota_bytes":    k.QuotaBytes,
		"created_at":     k.CreatedAt.Format(time.RFC3339),
	})
}

func (s *Server) handleListKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.db.ListKeys(r.Context())
	if err != nil {
		s.internal(w, "listando chaves", err)
		return
	}
	usage, err := s.db.KeysUsage(r.Context())
	if err != nil {
		s.internal(w, "listando uso das chaves", err)
		return
	}
	out := make([]keyView, 0, len(keys))
	for _, k := range keys {
		out = append(out, viewKey(k, usage[k.ID]))
	}
	// com o envio ao bucket em segundo plano: o que ainda está só no disco
	pendingFiles, pendingBytes := 0, int64(0)
	if p, ok := s.store.(interface{ Pending() (int, int64) }); ok {
		pendingFiles, pendingBytes = p.Pending()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pending_files": pendingFiles,
		"pending_bytes": pendingBytes, "keys": out})
}

func (s *Server) handleRevokeKey(w http.ResponseWriter, r *http.Request) {
	err := s.db.RevokeKey(r.Context(), r.PathValue("id"), s.opt.Now().UTC())
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Chave não encontrada.")
		return
	}
	if err != nil {
		s.internal(w, "revogando chave", err)
		return
	}
	s.log.Info("chave revogada", "key_id", r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	st, err := s.db.Stats(r.Context(), s.opt.Now())
	if err != nil {
		s.internal(w, "calculando estatísticas", err)
		return
	}
	var diskFree *int64
	if s.janitor.DiskFree != nil {
		if n, err := s.janitor.DiskFree(); err == nil {
			diskFree = &n
		}
	}
	// com o envio ao bucket em segundo plano: o que ainda está só no disco
	pendingFiles, pendingBytes := 0, int64(0)
	if p, ok := s.store.(interface{ Pending() (int, int64) }); ok {
		pendingFiles, pendingBytes = p.Pending()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pending_files":   pendingFiles,
		"pending_bytes":   pendingBytes,
		"files":           st.Files,
		"anon_files":      st.AnonFiles,
		"keyed_files":     st.KeyedFiles,
		"total_bytes":     st.TotalBytes,
		"max_storage":     s.janitor.MaxStorage,
		"min_free_disk":   s.janitor.MinFreeDisk,
		"disk_free":       diskFree,
		"evictable_files": st.EvictableFiles,
		"evictable_bytes": st.EvictableBytes,
		"active_keys":     st.ActiveKeys,
		"revoked_keys":    st.RevokedKeys,
		"max_upload":      s.opt.MaxUpload,
	})
}
