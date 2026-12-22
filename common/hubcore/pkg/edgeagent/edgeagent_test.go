package edgeagent

import (
	"testing"
	"time"
)

func TestIsPublicIP(t *testing.T) {
	cases := []struct {
		ip   string
		want bool
	}{
		{"8.8.8.8", true},
		{"1.1.1.1", true},
		{"2606:4700:4700::1111", true},
		{"[2606:4700:4700::1111]", true},
		{"127.0.0.1", false},
		{"::1", false},
		{"10.0.0.1", false},
		{"172.16.0.5", false},
		{"192.168.1.10", false},
		{"100.64.0.1", false},
		{"169.254.169.254", false},
		{"fe80::1", false},
		{"fc00::1", false},
		{"2001:db8::1", false},
		{"0.0.0.0", false},
		{"not-an-ip", false},
		{"", false},
	}

	for _, tc := range cases {
		if got := IsPublicIP(tc.ip); got != tc.want {
			t.Errorf("IsPublicIP(%q) = %v, want %v", tc.ip, got, tc.want)
		}
	}
}

func TestFormatAndSplitEndpoint(t *testing.T) {
	if got := FormatEndpoint("2001:4860:4860::8888", 9443); got != "[2001:4860:4860::8888]:9443" {
		t.Fatalf("unexpected ipv6 format: %s", got)
	}
	host, port := SplitEndpoint("wss://[2001:4860:4860::8888]:9443/ws", 9443)
	if host != "2001:4860:4860::8888" || port != 9443 {
		t.Fatalf("unexpected split result: host=%q port=%d", host, port)
	}
	host2, port2 := SplitEndpoint("203.0.113.10", 9222)
	if host2 != "203.0.113.10" || port2 != 9222 {
		t.Fatalf("unexpected fallback split: host=%q port=%d", host2, port2)
	}
}

func TestSessionTicketLifecycle(t *testing.T) {
	mgr := NewSessionTicketManager("super-secret-signing-key")
	ticket, err := mgr.Issue("node-uuid-123", 3600, 42)
	if err != nil {
		t.Fatalf("Issue failed: %v", err)
	}

	claims, err := mgr.VerifyForNode(ticket, "node-uuid-123")
	if err != nil {
		t.Fatalf("VerifyForNode failed: %v", err)
	}
	if claims.OwnerID != 42 || claims.NodeUUID != "node-uuid-123" {
		t.Fatalf("unexpected claims: %+v", claims)
	}

	if _, err := mgr.VerifyForNode(ticket, "wrong-uuid"); err == nil {
		t.Fatalf("expected mismatch error for wrong node UUID")
	}

	// Tampered signature must fail
	if _, err := mgr.Verify(ticket + "x"); err == nil {
		t.Fatalf("expected error for tampered ticket")
	}

	// Expired ticket check
	expiredTicket, err := mgr.Issue("node-uuid-123", 1)
	if err != nil {
		t.Fatalf("Issue short TTL failed: %v", err)
	}
	time.Sleep(1100 * time.Millisecond)
	if _, err := mgr.Verify(expiredTicket); err != ErrExpiredTicket {
		t.Fatalf("expected ErrExpiredTicket, got %v", err)
	}
}
