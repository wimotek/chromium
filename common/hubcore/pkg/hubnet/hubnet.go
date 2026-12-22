package hubnet

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// HubAccessInfo describes the resolved public/internal access URLs for the Hub.
type HubAccessInfo struct {
	Scheme      string `json:"scheme"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	BaseURL     string `json:"base_url"`
	WSBaseURL   string `json:"ws_base_url"`
	BehindProxy bool   `json:"behind_proxy"`
}

// GetClientIP extracts the real client IP respecting Cloudflare and reverse proxy headers.
func GetClientIP(r *http.Request) string {
	if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
		return cf
	}
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		parts := strings.Split(xff, ",")
		if len(parts) > 0 && strings.TrimSpace(parts[0]) != "" {
			return strings.TrimSpace(parts[0])
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		return xri
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil {
		return strings.Trim(host, "[]")
	}
	return strings.Trim(strings.TrimSpace(r.RemoteAddr), "[]")
}

// ResolveHubAccessInfo determines the public HTTP/WS base URL from config overrides or incoming request headers.
func ResolveHubAccessInfo(r *http.Request, publicURLOverride string, sslEnabled bool, defaultPort int) HubAccessInfo {
	if override := strings.TrimRight(strings.TrimSpace(publicURLOverride), "/"); override != "" {
		scheme := "https"
		if strings.HasPrefix(strings.ToLower(override), "http://") {
			scheme = "http"
		}
		wsScheme := "wss"
		if scheme == "http" {
			wsScheme = "ws"
		}
		trimmed := strings.TrimPrefix(strings.TrimPrefix(override, "https://"), "http://")
		return HubAccessInfo{
			Scheme:      scheme,
			Host:        trimmed,
			Port:        defaultPort,
			BaseURL:     override,
			WSBaseURL:   wsScheme + "://" + trimmed,
			BehindProxy: true,
		}
	}

	proto := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")))
	behindProxy := proto != "" || r.Header.Get("X-Forwarded-Host") != "" || r.Header.Get("CF-Visitor") != ""
	if proto == "" {
		if sslEnabled || r.TLS != nil {
			proto = "https"
		} else {
			proto = "http"
		}
	}

	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = strings.TrimSpace(r.Host)
	}
	if host == "" {
		host = fmt.Sprintf("127.0.0.1:%d", defaultPort)
	}

	wsScheme := "ws"
	if proto == "https" {
		wsScheme = "wss"
	}
	baseURL := fmt.Sprintf("%s://%s", proto, host)
	return HubAccessInfo{
		Scheme:      proto,
		Host:        host,
		Port:        defaultPort,
		BaseURL:     baseURL,
		WSBaseURL:   fmt.Sprintf("%s://%s", wsScheme, host),
		BehindProxy: behindProxy,
	}
}

// ListenDualStack attempts to bind on the requested host:port, gracefully falling back to IPv4 if IPv6 is unavailable.
func ListenDualStack(host string, port int) (net.Listener, string, error) {
	if port <= 0 {
		port = 8000
	}
	cleanHost := strings.TrimSpace(host)
	if cleanHost == "" {
		cleanHost = "::"
	}
	addr := net.JoinHostPort(strings.Trim(cleanHost, "[]"), strconv.Itoa(port))
	ln, err := net.Listen("tcp", addr)
	if err == nil {
		return ln, addr, nil
	}
	if cleanHost == "::" {
		fallback := fmt.Sprintf("0.0.0.0:%d", port)
		ln4, err4 := net.Listen("tcp4", fallback)
		if err4 == nil {
			return ln4, fallback, nil
		}
	}
	return nil, addr, err
}

// EnsureSSLCertificates checks if certPath/keyPath exist; if not, generates a pure-Go ECDSA P-256 SAN self-signed cert.
func EnsureSSLCertificates(certPath, keyPath string, extraHosts ...string) error {
	if _, err := os.Stat(certPath); err == nil {
		if _, err2 := os.Stat(keyPath); err2 == nil {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(certPath), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o755); err != nil {
		return err
	}

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return err
	}

	dnsNames := []string{"localhost", "chromium-sync", "wimotek.local"}
	ipAddrs := []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}
	for _, h := range extraHosts {
		h = strings.TrimSpace(strings.Trim(h, "[]"))
		if h == "" {
			continue
		}
		if ip := net.ParseIP(h); ip != nil {
			ipAddrs = append(ipAddrs, ip)
		} else {
			dnsNames = append(dnsNames, h)
		}
	}

	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "Wimotek Chromium Sync Hub",
			Organization: []string{"Wimotek"},
		},
		NotBefore:             time.Now().Add(-5 * time.Minute),
		NotAfter:              time.Now().Add(3650 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dnsNames,
		IPAddresses:           ipAddrs,
	}

	derBytes, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes})
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	if err := os.WriteFile(certPath, certPEM, 0o644); err != nil {
		return err
	}
	return os.WriteFile(keyPath, keyPEM, 0o600)
}

func randIntn(max int) int {
	if max <= 1 {
		return 0
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return 0
	}
	return int(n.Int64())
}

// GenerateStrongCaptcha generates an anti-OCR 4-character alphanumeric CAPTCHA and returns (answer, dataURI).
func GenerateStrongCaptcha() (string, string) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	chars := make([]byte, 4)
	for i := range chars {
		chars[i] = alphabet[randIntn(len(alphabet))]
	}
	code := string(chars)

	palette := []string{"#0f172a", "#1e3a8a", "#065f46", "#7c2d12", "#4c1d95", "#991b1b"}
	var sb strings.Builder
	sb.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" width="140" height="44" viewBox="0 0 140 44">`)
	sb.WriteString(`<defs><linearGradient id="bg" x1="0" y1="0" x2="1" y2="1"><stop offset="0%" stop-color="#f1f5f9"/><stop offset="100%" stop-color="#e2e8f0"/></linearGradient></defs>`)
	sb.WriteString(`<rect width="140" height="44" rx="6" fill="url(#bg)"/>`)

	// Noise curves
	for i := 0; i < 4; i++ {
		x1 := randIntn(25)
		y1 := 6 + randIntn(32)
		cx := 40 + randIntn(60)
		cy := randIntn(44)
		x2 := 115 + randIntn(25)
		y2 := 6 + randIntn(32)
		color := palette[randIntn(len(palette))]
		sb.WriteString(fmt.Sprintf(`<path d="M%d %d Q%d %d %d %d" stroke="%s" stroke-width="1.4" stroke-opacity="0.35" fill="none"/>`, x1, y1, cx, cy, x2, y2, color))
	}

	// Noise dots
	for i := 0; i < 24; i++ {
		cx := 4 + randIntn(132)
		cy := 4 + randIntn(36)
		sb.WriteString(fmt.Sprintf(`<circle cx="%d" cy="%d" r="1.1" fill="#64748b" fill-opacity="0.45"/>`, cx, cy))
	}

	// Distorted characters
	for i, ch := range code {
		x := 18 + i*28 + randIntn(6)
		y := 29 + randIntn(7)
		rot := -22 + randIntn(45)
		color := palette[randIntn(len(palette))]
		sb.WriteString(fmt.Sprintf(
			`<text x="%d" y="%d" fill="%s" font-family="monospace,sans-serif" font-size="24" font-weight="800" transform="rotate(%d %d %d)">%c</text>`,
			x, y, color, rot, x, y, ch,
		))
	}
	sb.WriteString(`</svg>`)

	dataURI := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(sb.String()))
	return code, dataURI
}
