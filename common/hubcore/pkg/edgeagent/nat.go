package edgeagent

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ProbeRequest describes candidate endpoints reported by an Edge Node.
type ProbeRequest struct {
	PublicIPv4 string
	PublicIPv6 string
	WSSPort    int
	Timeout    time.Duration
}

// ProbeResult captures the concurrent IPv4/IPv6 reachability decision.
type ProbeResult struct {
	NetworkMode         string `json:"network_mode"`
	IPv4Reachable       bool   `json:"ipv4_reachable"`
	IPv6Reachable       bool   `json:"ipv6_reachable"`
	RecommendedEndpoint string `json:"recommended_endpoint"`
	Reason              string `json:"reason"`
	IPv4LatencyMs       int64  `json:"ipv4_latency_ms,omitempty"`
	IPv6LatencyMs       int64  `json:"ipv6_latency_ms,omitempty"`
}

var (
	// RFC 6598 Carrier-Grade NAT (100.64.0.0/10)
	cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")
	// RFC 2544 Benchmark testing (198.18.0.0/15)
	benchmarkPrefix = netip.MustParsePrefix("198.18.0.0/15")
	// RFC 192.0.0.0/24 IETF Protocol Assignments
	ietfPrefix = netip.MustParsePrefix("192.0.0.0/24")
	// RFC 5737 Documentation networks
	docNet1 = netip.MustParsePrefix("192.0.2.0/24")
	docNet2 = netip.MustParsePrefix("198.51.100.0/24")
	docNet3 = netip.MustParsePrefix("203.0.113.0/24")
	// RFC 3849 IPv6 Documentation
	docNet6 = netip.MustParsePrefix("2001:db8::/32")
	// 240.0.0.0/4 Reserved for future use
	reservedV4 = netip.MustParsePrefix("240.0.0.0/4")
)

// IsPublicIP validates that ipStr is a globally routable IPv4 or IPv6 address.
// It rejects loopback, private RFC1918, ULA, link-local, CGNAT, multicast,
// documentation, and unspecified ranges to prevent SSRF probing from Hub.
func IsPublicIP(ipStr string) bool {
	cleaned := strings.TrimSpace(strings.Trim(ipStr, "[]"))
	if cleaned == "" {
		return false
	}
	addr, err := netip.ParseAddr(cleaned)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	if !addr.IsValid() ||
		addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() {
		return false
	}
	if addr.Is4() {
		if cgnatPrefix.Contains(addr) ||
			benchmarkPrefix.Contains(addr) ||
			ietfPrefix.Contains(addr) ||
			docNet1.Contains(addr) ||
			docNet2.Contains(addr) ||
			docNet3.Contains(addr) ||
			reservedV4.Contains(addr) {
			return false
		}
	} else if addr.Is6() {
		if docNet6.Contains(addr) {
			return false
		}
	}
	return true
}

// FormatEndpoint joins host and port following RFC 2732 bracket rules for IPv6.
func FormatEndpoint(host string, port int) string {
	clean := strings.TrimSpace(strings.Trim(host, "[]"))
	if clean == "" {
		return ""
	}
	return net.JoinHostPort(clean, strconv.Itoa(port))
}

// SplitEndpoint parses "host:port" or "[ipv6]:port" with a fallback default port.
func SplitEndpoint(endpoint string, defaultPort int) (string, int) {
	trimmed := strings.TrimSpace(endpoint)
	if trimmed == "" {
		return "", defaultPort
	}
	// Strip scheme if accidentally passed
	for _, prefix := range []string{"wss://", "ws://", "https://", "http://"} {
		if strings.HasPrefix(strings.ToLower(trimmed), prefix) {
			trimmed = trimmed[len(prefix):]
			if slash := strings.IndexByte(trimmed, '/'); slash >= 0 {
				trimmed = trimmed[:slash]
			}
			break
		}
	}
	host, portStr, err := net.SplitHostPort(trimmed)
	if err == nil {
		if p, convErr := strconv.Atoi(portStr); convErr == nil && p > 0 && p <= 65535 {
			return strings.Trim(host, "[]"), p
		}
		return strings.Trim(host, "[]"), defaultPort
	}
	return strings.Trim(trimmed, "[]"), defaultPort
}

func probeTCP(ctx context.Context, network, ip string, port int, timeout time.Duration) (bool, int64) {
	if !IsPublicIP(ip) || port <= 0 || port > 65535 {
		return false, 0
	}
	addr := FormatEndpoint(ip, port)
	dialer := &net.Dialer{Timeout: timeout}
	start := time.Now()
	conn, err := dialer.DialContext(ctx, network, addr)
	if err != nil {
		return false, 0
	}
	_ = conn.Close()
	return true, time.Since(start).Milliseconds()
}

// DetectNetworkMode concurrently probes the node's public IPv4 and IPv6 WSS ports.
// Preference order: public IPv4 -> public IPv6 -> reverse WSS tunnel.
func DetectNetworkMode(ctx context.Context, req ProbeRequest) ProbeResult {
	port := req.WSSPort
	if port <= 0 {
		port = 9443
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}

	var (
		wg         sync.WaitGroup
		v4OK, v6OK bool
		v4Ms, v6Ms int64
	)

	if strings.TrimSpace(req.PublicIPv4) != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v4OK, v4Ms = probeTCP(ctx, "tcp4", req.PublicIPv4, port, timeout)
		}()
	}

	if strings.TrimSpace(req.PublicIPv6) != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v6OK, v6Ms = probeTCP(ctx, "tcp6", req.PublicIPv6, port, timeout)
		}()
	}

	wg.Wait()

	res := ProbeResult{
		IPv4Reachable: v4OK,
		IPv6Reachable: v6OK,
		IPv4LatencyMs: v4Ms,
		IPv6LatencyMs: v6Ms,
	}

	switch {
	case v4OK:
		res.NetworkMode = "public_wss"
		res.RecommendedEndpoint = FormatEndpoint(req.PublicIPv4, port)
		res.Reason = fmt.Sprintf("Public IPv4 %s:%d reachable (%dms)", req.PublicIPv4, port, v4Ms)
	case v6OK:
		res.NetworkMode = "public_wss"
		res.RecommendedEndpoint = FormatEndpoint(req.PublicIPv6, port)
		res.Reason = fmt.Sprintf("Public IPv6 [%s]:%d reachable (%dms)", strings.Trim(req.PublicIPv6, "[]"), port, v6Ms)
	default:
		res.NetworkMode = "reverse"
		res.RecommendedEndpoint = ""
		res.Reason = "Neither public IPv4 nor IPv6 WSS port is directly reachable; fallback to outbound reverse WSS tunnel"
	}

	return res
}
