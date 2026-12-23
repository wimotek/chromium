package oidcauth

import (
	"testing"
)

func TestSanitizeReturnTo(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "/"},
		{"/dashboard?tab=nodes", "/dashboard?tab=nodes"},
		{"//evil.com/phish", "/"},
		{"https://evil.com", "/"},
		{"/foo\\bar", "/"},
		{"/ok\r\nSet-Cookie: bad=1", "/"},
		{"relative/path", "/"},
	}
	for _, tc := range cases {
		if got := SanitizeReturnTo(tc.in); got != tc.want {
			t.Fatalf("SanitizeReturnTo(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestPKCEAndNonceBinding(t *testing.T) {
	p := GeneratePKCE()
	if len(p.Verifier) < 32 || len(p.Challenge) < 32 {
		t.Fatalf("unexpected PKCE lengths: verifier=%d challenge=%d", len(p.Verifier), len(p.Challenge))
	}
	nonce := GenerateRandomToken(24)
	hash := HashSHA256Hex(nonce)
	if !VerifyNonceHash(nonce, hash) {
		t.Fatal("expected nonce hash verification to succeed")
	}
	if VerifyNonceHash("wrong", hash) {
		t.Fatal("expected mismatched nonce to fail")
	}
}

func TestSameOriginRedirect(t *testing.T) {
	if !isSameOriginRedirect("https://app.example.com/logout-done", "https://app.example.com/auth/callback") {
		t.Fatal("expected same-origin redirect to be allowed")
	}
	if isSameOriginRedirect("https://evil.example.net/", "https://app.example.com/auth/callback") {
		t.Fatal("expected cross-origin redirect to be rejected")
	}
}
