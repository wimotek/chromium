package handlers

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wimotek/url/internal/auth"
	"github.com/wimotek/url/internal/config"
)

func TestIsHTTPSRequestBehindMultiHopProxies(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string]string
		want    bool
	}{
		{"plain http", nil, false},
		{"single xfp https", map[string]string{"X-Forwarded-Proto": "https"}, true},
		{"multi-hop xfp https then http", map[string]string{"X-Forwarded-Proto": "https, http"}, true},
		{"multi-hop xfp http then https", map[string]string{"X-Forwarded-Proto": "http, https"}, false},
		{"x-forwarded-scheme", map[string]string{"X-Forwarded-Scheme": "https"}, true},
		{"forwarded header", map[string]string{"Forwarded": "for=1.2.3.4;proto=https;host=u.wimotek.com"}, true},
		{"cf-visitor", map[string]string{"CF-Visitor": `{"scheme":"https"}`}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://u.wimotek.com/auth/callback", nil)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			if got := isHTTPSRequest(req); got != tc.want {
				t.Fatalf("isHTTPSRequest() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestOAuthHandoffTicketSingleUseAndClearRevoked(t *testing.T) {
	cfgMgr := config.NewManager(filepath.Join(t.TempDir(), "config.json"))
	if _, err := cfgMgr.Load(); err != nil {
		t.Fatalf("load config: %v", err)
	}
	svc := auth.NewService(cfgMgr, nil)

	// Verify ClearRevoked allows immediate re-login within the same second
	svc.RevokeUser("usr_1")
	nowUnix := time.Now().Unix()
	if !svc.IsRevoked("usr_1", nowUnix) {
		t.Fatal("expected user to be revoked right after RevokeUser")
	}
	svc.ClearRevoked("usr_1")
	if svc.IsRevoked("usr_1", nowUnix) {
		t.Fatal("expected ClearRevoked to allow fresh login token issued in same second")
	}

	// Verify OAuthHandoffTicket is strictly single-use
	ticket := svc.CreateOAuthHandoffTicket(auth.OAuthHandoffTicket{
		Kind:      "session",
		UserID:    "usr_1",
		Token:     "tok_abc",
		MaxAgeSec: 3600,
		ReturnTo:  "/admin",
	})
	entry, ok := svc.ConsumeOAuthHandoffTicket(ticket)
	if !ok || entry.Kind != "session" || entry.Token != "tok_abc" {
		t.Fatalf("first consume failed: ok=%v entry=%+v", ok, entry)
	}
	if _, ok2 := svc.ConsumeOAuthHandoffTicket(ticket); ok2 {
		t.Fatal("second consume unexpectedly succeeded; ticket must be single-use")
	}
}

func TestRenderOAuthHandoffPageHeadersAndEscaping(t *testing.T) {
	rec := httptest.NewRecorder()
	renderOAuthHandoffPage(rec, "/admin", "ticket_123")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	cc := rec.Header().Get("Cache-Control")
	if !strings.Contains(cc, "no-store") || !strings.Contains(cc, "private") {
		t.Fatalf("Cache-Control = %q, want no-store & private", cc)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "/admin#oauth_ticket=ticket_123") {
		t.Fatalf("handoff HTML missing target hash: %s", body)
	}
}

func TestAppendQueryParam(t *testing.T) {
	if got := appendQueryParam("/admin", "oauth_bind", "1"); got != "/admin?oauth_bind=1" {
		t.Fatalf("got %q, want /admin?oauth_bind=1", got)
	}
	if got := appendQueryParam("/admin?tab=links", "oauth_bind", "1"); !strings.Contains(got, "oauth_bind=1") || !strings.Contains(got, "tab=links") {
		t.Fatalf("unexpected query append result: %q", got)
	}
}
