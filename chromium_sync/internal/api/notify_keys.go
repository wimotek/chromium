package api

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func (s *Server) handleListSSHKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.store.ListSSHKeys()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

func sanitizeKeyFilename(raw string) string {
	base := filepath.Base(strings.TrimSpace(raw))
	base = strings.ReplaceAll(base, "..", "")
	base = strings.ReplaceAll(base, "/", "")
	base = strings.ReplaceAll(base, "\\", "")
	return base
}

func (s *Server) handleUploadSSHKey(w http.ResponseWriter, r *http.Request) {
	var filename, remark string
	var content []byte

	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			writeError(w, http.StatusBadRequest, "Failed to parse multipart form")
			return
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			writeError(w, http.StatusBadRequest, "Missing file field")
			return
		}
		defer file.Close()
		filename = sanitizeKeyFilename(header.Filename)
		remark = strings.TrimSpace(r.FormValue("remark"))
		content, err = io.ReadAll(io.LimitReader(file, 512*1024))
		if err != nil {
			writeError(w, http.StatusBadRequest, "Failed to read key file")
			return
		}
	} else {
		var req struct {
			Filename string `json:"filename"`
			Remark   string `json:"remark"`
			Content  string `json:"content"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "Invalid JSON payload")
			return
		}
		filename = sanitizeKeyFilename(req.Filename)
		remark = strings.TrimSpace(req.Remark)
		content = []byte(req.Content)
	}

	if filename == "" || filename == "." || len(content) == 0 {
		writeError(w, http.StatusBadRequest, "Valid filename and key content are required")
		return
	}

	dest := filepath.Join(s.cfg.KeysDir, filename)
	if err := os.WriteFile(dest, content, 0o600); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.store.UpsertSSHKey(filename, remark, int64(len(content))); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success":  true,
		"filename": filename,
		"size":     len(content),
	})
}

func (s *Server) handleUpdateSSHKey(w http.ResponseWriter, r *http.Request) {
	filename := sanitizeKeyFilename(r.PathValue("filename"))
	if filename == "" || filename == "." {
		writeError(w, http.StatusBadRequest, "Invalid filename")
		return
	}
	var req struct {
		Remark string `json:"remark"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	if err := s.store.UpdateSSHKeyRemark(filename, req.Remark); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleDeleteSSHKey(w http.ResponseWriter, r *http.Request) {
	filename := sanitizeKeyFilename(r.PathValue("filename"))
	if filename == "" || filename == "." {
		writeError(w, http.StatusBadRequest, "Invalid filename")
		return
	}
	_ = os.Remove(filepath.Join(s.cfg.KeysDir, filename))
	_ = s.store.DeleteSSHKey(filename)
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleGetNotifySettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"email_enabled":      s.store.GetSettingDefault("notify_email_enabled", "0") == "1",
		"smtp_host":          s.store.GetSettingDefault("notify_smtp_host", ""),
		"smtp_port":          s.store.GetSettingDefault("notify_smtp_port", "465"),
		"smtp_user":          s.store.GetSettingDefault("notify_smtp_user", ""),
		"smtp_pass":          s.store.GetSettingDefault("notify_smtp_pass", ""),
		"email_to":           s.store.GetSettingDefault("notify_email_to", ""),
		"serverchan_enabled": s.store.GetSettingDefault("notify_serverchan_enabled", "0") == "1",
		"serverchan_key":     s.store.GetSettingDefault("notify_serverchan_key", ""),
		"notify_on_offline":  s.store.GetSettingDefault("notify_on_offline", "1") == "1",
		"notify_on_sync_fail": s.store.GetSettingDefault("notify_on_sync_fail", "1") == "1",
	})
}

func (s *Server) handleUpdateNotifySettings(w http.ResponseWriter, r *http.Request) {
	var req map[string]any
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	mapping := map[string]string{
		"email_enabled":       "notify_email_enabled",
		"smtp_host":           "notify_smtp_host",
		"smtp_port":           "notify_smtp_port",
		"smtp_user":           "notify_smtp_user",
		"smtp_pass":           "notify_smtp_pass",
		"email_to":            "notify_email_to",
		"serverchan_enabled":  "notify_serverchan_enabled",
		"serverchan_key":      "notify_serverchan_key",
		"notify_on_offline":   "notify_on_offline",
		"notify_on_sync_fail": "notify_on_sync_fail",
	}
	updates := make(map[string]string)
	for jsonKey, dbKey := range mapping {
		if val, ok := req[jsonKey]; ok && val != nil {
			switch v := val.(type) {
			case bool:
				if v {
					updates[dbKey] = "1"
				} else {
					updates[dbKey] = "0"
				}
			case string:
				updates[dbKey] = strings.TrimSpace(v)
			case float64:
				updates[dbKey] = strconv.Itoa(int(v))
			}
		}
	}
	_ = s.store.SetSettingsBatch(updates)
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleTestEmail(w http.ResponseWriter, r *http.Request) {
	if err := s.notify.SendEmail("Wimotek Chromium Sync 测试邮件", "这是一封来自 Go 原生 Chromium Sync Hub 的 SMTP 连通性测试邮件。"); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "测试邮件发送成功"})
}

func (s *Server) handleTestServerChan(w http.ResponseWriter, r *http.Request) {
	if err := s.notify.SendServerChan("Wimotek Chromium Sync 测试通知", "Go 原生 Chromium Sync Hub Server酱通知通道测试成功。"); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Server酱测试通知发送成功"})
}
