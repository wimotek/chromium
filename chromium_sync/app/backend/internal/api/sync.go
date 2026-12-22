package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/wimotek/chromium-sync-hub/internal/store"
)

func (s *Server) handleListPolicies(w http.ResponseWriter, r *http.Request) {
	policies, err := s.store.ListSyncPolicies()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"policies": policies})
}

func (s *Server) handleCreatePolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name            string `json:"name"`
		Enabled         int    `json:"enabled"`
		IntervalMinutes int    `json:"interval_minutes"`
		SyncType        string `json:"sync_type"`
		SourceType      string `json:"source_type"`
		SourceID        int64  `json:"source_id"`
		SourceGroup     string `json:"source_group"`
		TargetType      string `json:"target_type"`
		TargetIDs       any    `json:"target_ids"`
		TargetGroup     string `json:"target_group"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid policy payload")
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "Policy name is required")
		return
	}
	tids := normalizeTargetIDs(req.TargetIDs)
	id, err := s.store.CreateSyncPolicy(store.SyncPolicy{
		Name:            req.Name,
		Enabled:         req.Enabled,
		IntervalMinutes: req.IntervalMinutes,
		SyncType:        req.SyncType,
		SourceType:      req.SourceType,
		SourceID:        req.SourceID,
		SourceGroup:     req.SourceGroup,
		TargetType:      req.TargetType,
		TargetIDs:       tids,
		TargetGroup:     req.TargetGroup,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.syncer.RescheduleAllPolicies()
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "id": id})
}

func (s *Server) handleUpdatePolicy(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid policy ID")
		return
	}
	var req struct {
		Name            string `json:"name"`
		Enabled         int    `json:"enabled"`
		IntervalMinutes int    `json:"interval_minutes"`
		SyncType        string `json:"sync_type"`
		SourceType      string `json:"source_type"`
		SourceID        int64  `json:"source_id"`
		SourceGroup     string `json:"source_group"`
		TargetType      string `json:"target_type"`
		TargetIDs       any    `json:"target_ids"`
		TargetGroup     string `json:"target_group"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid policy payload")
		return
	}
	err = s.store.UpdateSyncPolicy(store.SyncPolicy{
		ID:              id,
		Name:            req.Name,
		Enabled:         req.Enabled,
		IntervalMinutes: req.IntervalMinutes,
		SyncType:        req.SyncType,
		SourceType:      req.SourceType,
		SourceID:        req.SourceID,
		SourceGroup:     req.SourceGroup,
		TargetType:      req.TargetType,
		TargetIDs:       normalizeTargetIDs(req.TargetIDs),
		TargetGroup:     req.TargetGroup,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.syncer.RescheduleAllPolicies()
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleDeletePolicy(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid policy ID")
		return
	}
	if err := s.store.DeleteSyncPolicy(id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.syncer.RescheduleAllPolicies()
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleTogglePolicy(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid policy ID")
		return
	}
	p, err := s.store.GetSyncPolicy(id)
	if err != nil || p == nil {
		writeError(w, http.StatusNotFound, "Policy not found")
		return
	}
	if p.Enabled == 1 {
		p.Enabled = 0
	} else {
		p.Enabled = 1
	}
	_ = s.store.UpdateSyncPolicy(*p)
	s.syncer.RescheduleAllPolicies()
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "enabled": p.Enabled})
}

func (s *Server) handleRunPolicy(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid policy ID")
		return
	}
	ctx, cancel := s.withTimeout(r, 60*time.Second)
	defer cancel()
	res, err := s.syncer.ExecutePolicy(ctx, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetCookiePolicy(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.store.GetCookiePolicy())
}

func (s *Server) handleUpdateCookiePolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DomainMode        string   `json:"domain_mode"`
		DomainList        []string `json:"domain_list"`
		CleanupEnabled    bool     `json:"cleanup_enabled"`
		CleanupMaxAgeDays int      `json:"cleanup_max_age_days"`
		CleanupDomains    []string `json:"cleanup_domains"`
		CleanupKeywords   []string `json:"cleanup_keywords"`
		CleanupSession    bool     `json:"cleanup_session_only"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid cookie policy payload")
		return
	}
	dl, _ := json.Marshal(req.DomainList)
	cd, _ := json.Marshal(req.CleanupDomains)
	ck, _ := json.Marshal(req.CleanupKeywords)

	ce := "0"
	if req.CleanupEnabled {
		ce = "1"
	}
	cs := "0"
	if req.CleanupSession {
		cs = "1"
	}
	mode := req.DomainMode
	if mode != "blacklist" && mode != "whitelist" {
		mode = "all"
	}
	_ = s.store.SetSettingsBatch(map[string]string{
		"cookie_domain_mode":      mode,
		"cookie_domain_list":      string(dl),
		"cookie_cleanup_enabled":  ce,
		"cookie_cleanup_days":     strconv.Itoa(req.CleanupMaxAgeDays),
		"cookie_cleanup_domains":  string(cd),
		"cookie_cleanup_keywords": string(ck),
		"cookie_cleanup_session":  cs,
	})
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleCleanupNow(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.withTimeout(r, 60*time.Second)
	defer cancel()
	res, err := s.syncer.ExecuteGlobalCleanup(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleListSyncLogs(w http.ResponseWriter, r *http.Request) {
	limit := queryInt(r, "limit", 100)
	logs, err := s.store.ListSyncLogs(limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": logs})
}

func (s *Server) handleClearSyncLogs(w http.ResponseWriter, r *http.Request) {
	_ = s.store.ClearSyncLogs()
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func normalizeTargetIDs(raw any) string {
	switch v := raw.(type) {
	case string:
		if v == "" {
			return "[]"
		}
		return v
	case nil:
		return "[]"
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return "[]"
		}
		return string(b)
	}
}
