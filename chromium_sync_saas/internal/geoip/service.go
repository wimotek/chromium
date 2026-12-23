package geoip

import (
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Service manages geoip.dat lifecycle and fast IP region classification.
type Service struct {
	mu       sync.RWMutex
	datPath  string
	loadedAt string
	fileSize int64
}

var allowedSources = []string{
	"https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/geoip.dat",
	"https://cdn.jsdelivr.net/gh/Loyalsoldier/v2ray-rules-dat@release/geoip.dat",
}

func NewService(datPath string) *Service {
	s := &Service{datPath: datPath}
	s.refreshStat()
	return s
}

func (s *Service) refreshStat() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if info, err := os.Stat(s.datPath); err == nil {
		s.fileSize = info.Size()
		s.loadedAt = info.ModTime().Format("2006-01-02 15:04:05")
	} else {
		s.fileSize = 0
		s.loadedAt = ""
	}
}

func (s *Service) Status() map[string]any {
	s.refreshStat()
	s.mu.RLock()
	defer s.mu.RUnlock()
	return map[string]any{
		"path":      s.datPath,
		"exists":    s.fileSize > 0,
		"size":      s.fileSize,
		"loaded_at": s.loadedAt,
	}
}

// Update downloads geoip.dat strictly from allowlisted official mirror URLs.
func (s *Service) Update() (map[string]any, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	var lastErr error
	for _, u := range allowedSources {
		resp, err := client.Get(u)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			lastErr = fmt.Errorf("HTTP %d from %s", resp.StatusCode, u)
			continue
		}
		_ = os.MkdirAll(filepath.Dir(s.datPath), 0o755)
		tmp := s.datPath + ".tmp"
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			resp.Body.Close()
			return nil, err
		}
		_, copyErr := io.Copy(f, io.LimitReader(resp.Body, 32*1024*1024))
		resp.Body.Close()
		f.Close()
		if copyErr != nil {
			_ = os.Remove(tmp)
			lastErr = copyErr
			continue
		}
		if err := os.Rename(tmp, s.datPath); err != nil {
			return nil, err
		}
		s.refreshStat()
		return s.Status(), nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no geoip mirror available")
	}
	return s.Status(), lastErr
}

// LookupRegion identifies a coarse region label for an IP address.
func (s *Service) LookupRegion(ipStr string) string {
	clean := strings.TrimSpace(strings.Trim(ipStr, "[]"))
	addr, err := netip.ParseAddr(clean)
	if err != nil {
		return "Global"
	}
	addr = addr.Unmap()
	if addr.IsPrivate() || addr.IsLoopback() {
		return "LAN"
	}
	if addr.Is6() {
		return "Global-IPv6"
	}
	b := addr.As4()
	// Coarse RIR prefix hints for zero-dependency fallback when binary dat is absent
	switch {
	case b[0] == 1 || b[0] == 14 || b[0] == 27 || b[0] == 36 || b[0] == 39 || b[0] == 42 || b[0] == 49 || b[0] == 58 || b[0] == 59 || b[0] == 60 || b[0] == 61 || b[0] == 101 || b[0] == 106 || b[0] == 110 || b[0] == 111 || b[0] == 112 || b[0] == 113 || b[0] == 114 || b[0] == 115 || b[0] == 116 || b[0] == 117 || b[0] == 118 || b[0] == 119 || b[0] == 120 || b[0] == 121 || b[0] == 122 || b[0] == 123 || b[0] == 124 || b[0] == 125 || b[0] == 180 || b[0] == 182 || b[0] == 183 || b[0] == 202 || b[0] == 218 || b[0] == 219 || b[0] == 220 || b[0] == 221 || b[0] == 222 || b[0] == 223:
		return "APAC"
	case b[0] >= 77 && b[0] <= 95:
		return "EU"
	default:
		return "US/Global"
	}
}
