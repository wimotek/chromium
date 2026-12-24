package geoip

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type ipv4Entry struct {
	net uint32
	idx uint16
}

type ipv6Entry struct {
	net [16]byte
	idx uint16
}

type geoIndex struct {
	codes     []string
	v4        [33][]ipv4Entry
	v6        [129][]ipv6Entry
	v4Count   int
	v6Count   int
	countries int
}

// Service manages geoip.dat lifecycle and fast longest-prefix-match IP country lookup.
type Service struct {
	mu       sync.RWMutex
	datPath  string
	loadedAt string
	fileSize int64
	loadErr  string
	index    *geoIndex
}

var allowedSources = []string{
	"https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/geoip.dat",
	"https://cdn.jsdelivr.net/gh/Loyalsoldier/v2ray-rules-dat@release/geoip.dat",
}

func NewService(datPath string) *Service {
	s := &Service{datPath: strings.TrimSpace(datPath)}
	if s.datPath == "" {
		s.datPath = "/app/geoip.dat"
	}
	s.reload()
	return s
}

func (s *Service) resolveReadablePath() string {
	candidates := []string{s.datPath, "/data/geoip.dat", "/app/geoip.dat"}
	seen := make(map[string]struct{}, len(candidates))
	for _, p := range candidates {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 0 {
			return p
		}
	}
	return ""
}

func (s *Service) reload() {
	path := s.resolveReadablePath()
	if path == "" {
		s.mu.Lock()
		s.fileSize = 0
		s.loadedAt = ""
		s.index = nil
		s.loadErr = "geoip.dat not found or empty"
		s.mu.Unlock()
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		s.mu.Lock()
		s.fileSize = 0
		s.loadedAt = ""
		s.index = nil
		s.loadErr = err.Error()
		s.mu.Unlock()
		return
	}
	idx, err := loadGeoIPDat(path)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.datPath = path
	s.fileSize = info.Size()
	if err != nil {
		s.index = nil
		s.loadedAt = ""
		s.loadErr = err.Error()
		return
	}
	s.index = idx
	s.loadedAt = info.ModTime().Format("2006-01-02 15:04:05")
	s.loadErr = ""
}

func (s *Service) Status() map[string]any {
	s.mu.RLock()
	hasIdx := s.index != nil
	path := s.datPath
	size := s.fileSize
	loadedAt := s.loadedAt
	loadErr := s.loadErr
	var countries, v4Count, v6Count int
	if s.index != nil {
		countries = s.index.countries
		v4Count = s.index.v4Count
		v6Count = s.index.v6Count
	}
	s.mu.RUnlock()

	return map[string]any{
		"path":            path,
		"exists":          size > 0,
		"loaded":          hasIdx,
		"size":            size,
		"loaded_at":       loadedAt,
		"country_count":   countries,
		"ipv4_cidr_count": v4Count,
		"ipv6_cidr_count": v6Count,
		"error":           loadErr,
	}
}

func isSafePublicHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
			return false
		}
	}
	return true
}

// Update downloads and validates geoip.dat from an optional safe custom URL or official mirrors.
func (s *Service) Update(customURL ...string) (map[string]any, error) {
	sources := make([]string, 0, len(allowedSources)+1)
	if len(customURL) > 0 && strings.TrimSpace(customURL[0]) != "" {
		u := strings.TrimSpace(customURL[0])
		if !isSafePublicHTTPURL(u) {
			return s.Status(), errors.New("自定义 GeoIP 镜像 URL 无效或指向受限地址")
		}
		sources = append(sources, u)
	}
	sources = append(sources, allowedSources...)

	client := &http.Client{Timeout: 45 * time.Second}
	var lastErr error
	for _, u := range sources {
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
		targetPath := s.targetWritePath()
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			resp.Body.Close()
			return s.Status(), err
		}
		tmp := targetPath + ".tmp"
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			resp.Body.Close()
			return s.Status(), err
		}
		n, copyErr := io.Copy(f, io.LimitReader(resp.Body, 48*1024*1024))
		resp.Body.Close()
		f.Close()
		if copyErr != nil || n == 0 {
			_ = os.Remove(tmp)
			if copyErr != nil {
				lastErr = copyErr
			} else {
				lastErr = fmt.Errorf("downloaded empty geoip.dat from %s", u)
			}
			continue
		}
		idx, parseErr := loadGeoIPDat(tmp)
		if parseErr != nil {
			_ = os.Remove(tmp)
			lastErr = fmt.Errorf("invalid geoip.dat from %s: %w", u, parseErr)
			continue
		}
		if err := os.Rename(tmp, targetPath); err != nil {
			_ = os.Remove(tmp)
			return s.Status(), err
		}
		info, _ := os.Stat(targetPath)
		s.mu.Lock()
		s.datPath = targetPath
		s.index = idx
		if info != nil {
			s.fileSize = info.Size()
			s.loadedAt = info.ModTime().Format("2006-01-02 15:04:05")
		} else {
			s.fileSize = n
			s.loadedAt = time.Now().Format("2006-01-02 15:04:05")
		}
		s.loadErr = ""
		s.mu.Unlock()
		return s.Status(), nil
	}
	if lastErr == nil {
		lastErr = errors.New("no geoip mirror available")
	}
	return s.Status(), lastErr
}

func (s *Service) targetWritePath() string {
	s.mu.RLock()
	p := strings.TrimSpace(s.datPath)
	s.mu.RUnlock()
	if p == "" {
		return "/app/geoip.dat"
	}
	return p
}

// LookupRegion returns an ISO-3166-1 alpha-2 country code from geoip.dat (e.g., US, HK, JP, SG, CN),
// "LAN" for private/loopback addresses, or "Global" when geoip.dat is missing or unmatched.
func (s *Service) LookupRegion(ipStr string) string {
	clean := strings.TrimSpace(strings.Trim(ipStr, "[]"))
	if clean == "" {
		return "Global"
	}
	addr, err := netip.ParseAddr(clean)
	if err != nil {
		return "Global"
	}
	addr = addr.Unmap()
	if addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() {
		return "LAN"
	}

	s.mu.RLock()
	idx := s.index
	s.mu.RUnlock()
	if idx == nil {
		return "Global"
	}

	if addr.Is4() {
		ip4 := binary.BigEndian.Uint32(addr.AsSlice())
		for p := 32; p >= 0; p-- {
			list := idx.v4[p]
			if len(list) == 0 {
				continue
			}
			masked := ip4 & prefixMaskV4(p)
			i := sort.Search(len(list), func(j int) bool { return list[j].net >= masked })
			if i < len(list) && list[i].net == masked {
				return idx.codes[list[i].idx]
			}
		}
		return "Global"
	}

	ip6 := addr.As16()
	for p := 128; p >= 0; p-- {
		list := idx.v6[p]
		if len(list) == 0 {
			continue
		}
		masked := maskIPv6(ip6, p)
		i := sort.Search(len(list), func(j int) bool { return bytes.Compare(list[j].net[:], masked[:]) >= 0 })
		if i < len(list) && list[i].net == masked {
			return idx.codes[list[i].idx]
		}
	}
	return "Global"
}

func isISOCountryCode(code string) bool {
	if len(code) != 2 {
		return false
	}
	return code[0] >= 'A' && code[0] <= 'Z' && code[1] >= 'A' && code[1] <= 'Z'
}

func prefixMaskV4(prefix int) uint32 {
	if prefix <= 0 {
		return 0
	}
	if prefix >= 32 {
		return 0xffffffff
	}
	return ^uint32(0) << uint(32-prefix)
}

func maskIPv6(ip [16]byte, prefix int) [16]byte {
	if prefix >= 128 {
		return ip
	}
	if prefix <= 0 {
		return [16]byte{}
	}
	var out [16]byte
	fullBytes := prefix / 8
	remBits := prefix % 8
	copy(out[:fullBytes], ip[:fullBytes])
	if remBits > 0 {
		mask := byte(0xff) << uint(8-remBits)
		out[fullBytes] = ip[fullBytes] & mask
	}
	return out
}

// --- Minimal zero-dependency protobuf decoder for v2ray/Loyalsoldier geoip.dat ---
// Schema:
//   message GeoIPList { repeated GeoIP entry = 1; }
//   message GeoIP     { string country_code = 1; repeated CIDR cidr = 2; bool reverse_match = 3; }
//   message CIDR      { bytes ip = 1; uint32 prefix = 2; }

func loadGeoIPDat(path string) (*geoIndex, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errors.New("geoip.dat is empty")
	}

	idx := &geoIndex{}
	pos := 0
	for pos < len(data) {
		fieldNum, wireType, n := readTag(data[pos:])
		if n <= 0 {
			return nil, errors.New("corrupt protobuf tag in GeoIPList")
		}
		pos += n
		if fieldNum == 1 && wireType == 2 {
			msg, m, ok := readBytes(data[pos:])
			if !ok {
				return nil, errors.New("truncated GeoIP entry")
			}
			pos += m
			if err := parseGeoIPEntry(msg, idx); err != nil {
				return nil, err
			}
		} else {
			skip, ok := skipField(data[pos:], wireType)
			if !ok {
				return nil, errors.New("corrupt protobuf field in GeoIPList")
			}
			pos += skip
		}
	}

	if idx.countries == 0 || (idx.v4Count == 0 && idx.v6Count == 0) {
		return nil, errors.New("geoip.dat contains no valid ISO country CIDR entries")
	}

	for p := 0; p <= 32; p++ {
		if len(idx.v4[p]) > 1 {
			list := idx.v4[p]
			sort.Slice(list, func(i, j int) bool { return list[i].net < list[j].net })
		}
	}
	for p := 0; p <= 128; p++ {
		if len(idx.v6[p]) > 1 {
			list := idx.v6[p]
			sort.Slice(list, func(i, j int) bool { return bytes.Compare(list[i].net[:], list[j].net[:]) < 0 })
		}
	}
	return idx, nil
}

func parseGeoIPEntry(msg []byte, idx *geoIndex) error {
	var code string
	var cidrs [][]byte
	pos := 0
	for pos < len(msg) {
		fieldNum, wireType, n := readTag(msg[pos:])
		if n <= 0 {
			return errors.New("corrupt protobuf tag in GeoIP")
		}
		pos += n
		switch {
		case fieldNum == 1 && wireType == 2:
			b, m, ok := readBytes(msg[pos:])
			if !ok {
				return errors.New("truncated country_code")
			}
			pos += m
			code = strings.ToUpper(strings.TrimSpace(string(b)))
		case fieldNum == 2 && wireType == 2:
			b, m, ok := readBytes(msg[pos:])
			if !ok {
				return errors.New("truncated CIDR entry")
			}
			pos += m
			cidrs = append(cidrs, b)
		default:
			skip, ok := skipField(msg[pos:], wireType)
			if !ok {
				return errors.New("corrupt protobuf field in GeoIP")
			}
			pos += skip
		}
	}

	// Skip non-country lists inside Loyalsoldier geoip.dat (e.g. PRIVATE, CLOUDFLARE, GOOGLE, TELEGRAM).
	if !isISOCountryCode(code) || len(cidrs) == 0 {
		return nil
	}
	if len(idx.codes) >= 65535 {
		return nil
	}
	codeIdx := uint16(len(idx.codes))
	idx.codes = append(idx.codes, code)
	idx.countries++

	for _, rawCIDR := range cidrs {
		ipBytes, prefix, ok := parseCIDR(rawCIDR)
		if !ok {
			continue
		}
		switch len(ipBytes) {
		case 4:
			if prefix > 32 {
				continue
			}
			ip4 := binary.BigEndian.Uint32(ipBytes) & prefixMaskV4(int(prefix))
			idx.v4[prefix] = append(idx.v4[prefix], ipv4Entry{net: ip4, idx: codeIdx})
			idx.v4Count++
		case 16:
			if prefix > 128 {
				continue
			}
			var ip6 [16]byte
			copy(ip6[:], ipBytes)
			ip6 = maskIPv6(ip6, int(prefix))
			idx.v6[prefix] = append(idx.v6[prefix], ipv6Entry{net: ip6, idx: codeIdx})
			idx.v6Count++
		}
	}
	return nil
}

func parseCIDR(msg []byte) ([]byte, uint32, bool) {
	var ipBytes []byte
	var prefix uint32
	pos := 0
	for pos < len(msg) {
		fieldNum, wireType, n := readTag(msg[pos:])
		if n <= 0 {
			return nil, 0, false
		}
		pos += n
		switch {
		case fieldNum == 1 && wireType == 2:
			b, m, ok := readBytes(msg[pos:])
			if !ok {
				return nil, 0, false
			}
			pos += m
			ipBytes = b
		case fieldNum == 2 && wireType == 0:
			v, m := binary.Uvarint(msg[pos:])
			if m <= 0 {
				return nil, 0, false
			}
			pos += m
			prefix = uint32(v)
		default:
			skip, ok := skipField(msg[pos:], wireType)
			if !ok {
				return nil, 0, false
			}
			pos += skip
		}
	}
	if len(ipBytes) != 4 && len(ipBytes) != 16 {
		return nil, 0, false
	}
	return ipBytes, prefix, true
}

func readTag(b []byte) (fieldNum uint64, wireType uint64, n int) {
	v, m := binary.Uvarint(b)
	if m <= 0 {
		return 0, 0, 0
	}
	return v >> 3, v & 0x7, m
}

func readBytes(b []byte) ([]byte, int, bool) {
	length, m := binary.Uvarint(b)
	if m <= 0 {
		return nil, 0, false
	}
	end := uint64(m) + length
	if end < uint64(m) || end > uint64(len(b)) {
		return nil, 0, false
	}
	return b[m:end], int(end), true
}

func skipField(b []byte, wireType uint64) (int, bool) {
	switch wireType {
	case 0: // varint
		_, m := binary.Uvarint(b)
		return m, m > 0
	case 1: // 64-bit
		if len(b) < 8 {
			return 0, false
		}
		return 8, true
	case 2: // length-delimited
		_, m, ok := readBytes(b)
		return m, ok
	case 5: // 32-bit
		if len(b) < 4 {
			return 0, false
		}
		return 4, true
	default:
		return 0, false
	}
}
