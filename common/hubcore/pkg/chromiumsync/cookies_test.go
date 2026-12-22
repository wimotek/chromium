package chromiumsync

import (
	"testing"
	"time"
)

func TestSmartMergeAndDiff(t *testing.T) {
	c1 := Cookie{"name": "SID", "value": "old", "domain": ".example.com", "path": "/", "expires": float64(1800000000)}
	c2 := Cookie{"name": "SID", "value": "fresh", "domain": ".example.com", "path": "/", "expires": float64(1900000000)}
	c3 := Cookie{"name": "PREF", "value": "dark", "domain": ".google.com", "path": "/", "session": true}

	merged := SmartMergeCookies([]Cookie{c1, c3}, []Cookie{c2})
	if len(merged) != 2 {
		t.Fatalf("expected 2 merged cookies, got %d", len(merged))
	}
	if merged[0]["value"] != "fresh" {
		t.Fatalf("expected newer cookie value 'fresh', got %v", merged[0]["value"])
	}

	diff := ComputeCookieDiff(merged, []Cookie{c2})
	if len(diff) != 1 || diff[0]["name"] != "PREF" {
		t.Fatalf("expected only PREF in diff, got %+v", diff)
	}
}

func TestFilterDomainsAndCleanup(t *testing.T) {
	cookies := []Cookie{
		{"name": "A", "value": "1", "domain": ".google.com", "path": "/", "expires": float64(time.Now().Add(24 * time.Hour).Unix())},
		{"name": "B", "value": "2", "domain": "ads.tracker.io", "path": "/", "expires": float64(time.Now().Add(-10 * time.Second).Unix())},
		{"name": "S", "value": "3", "domain": ".github.com", "path": "/", "session": true},
	}

	wl := FilterCookiesByDomains(cookies, "whitelist", []string{"google.com"})
	if len(wl) != 1 || wl[0]["name"] != "A" {
		t.Fatalf("whitelist failed: %+v", wl)
	}

	bl := FilterCookiesByDomains(cookies, "blacklist", []string{"*.tracker.io"})
	if len(bl) != 2 {
		t.Fatalf("blacklist failed: %+v", bl)
	}

	policy := CookiePolicyConfig{
		CleanupEnabled: true,
		CleanupDomains: []string{"tracker.io"},
		CleanupSession: true,
	}
	targets := BuildCleanupTargets(cookies, policy)
	if len(targets) != 2 {
		t.Fatalf("expected 2 cleanup targets (expired tracker + session), got %d", len(targets))
	}
}
