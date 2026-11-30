package api_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/wimotek/ca/internal/store"
)

func setupAdminToken(t *testing.T, srv http.Handler) string {
	t.Helper()
	body := `{"username":"admin","password":"StrongPassword123!","org_name":"Test PKI"}`
	req := httptest.NewRequest(http.MethodPost, "/api/auth/setup", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("setup failed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Token == "" {
		t.Fatalf("expected setup token, got %q (err=%v)", out.Token, err)
	}
	return out.Token
}

func TestDirectIdPConfigURLAndSocialUnlink(t *testing.T) {
	srv, st := buildProductionTestServer(t)
	token := setupAdminToken(t, srv)

	// 1. Verify /api/auth/oauth/providers returns all 4 providers with request-aware callback URLs
	provReq := httptest.NewRequest(http.MethodGet, "https://ca.example.com/api/auth/oauth/providers", nil)
	provReq.Header.Set("X-Forwarded-Proto", "https")
	provReq.Header.Set("X-Forwarded-Host", "ca.example.com")
	provRec := httptest.NewRecorder()
	srv.ServeHTTP(provRec, provReq)
	if provRec.Code != http.StatusOK {
		t.Fatalf("providers status=%d", provRec.Code)
	}
	var provBody struct {
		Providers []struct {
			Provider           string `json:"provider"`
			Configured         bool   `json:"configured"`
			CallbackURL        string `json:"callback_url"`
			DefaultCallbackURL string `json:"default_callback_url"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(provRec.Body.Bytes(), &provBody); err != nil {
		t.Fatalf("decode providers: %v", err)
	}
	if len(provBody.Providers) != 4 {
		t.Fatalf("expected 4 providers, got %d", len(provBody.Providers))
	}
	if provBody.Providers[0].CallbackURL != "https://ca.example.com/auth/callback" {
		t.Fatalf("unexpected wimotek default callback: %s", provBody.Providers[0].CallbackURL)
	}
	if provBody.Providers[1].CallbackURL != "https://ca.example.com/api/auth/oauth/microsoft/callback" {
		t.Fatalf("unexpected microsoft default callback: %s", provBody.Providers[1].CallbackURL)
	}

	// 2. Admin saves Microsoft Entra ID configuration (with encrypted secret & tenant ID)
	savePayload := `{"client_id":"ms-app-123","client_secret":"super-secret-ms-9999","tenant_id":"contoso.onmicrosoft.com"}`
	saveReq := httptest.NewRequest(http.MethodPut, "https://ca.example.com/api/admin/oauth/providers/microsoft", bytes.NewBufferString(savePayload))
	saveReq.Header.Set("Authorization", "Bearer "+token)
	saveReq.Header.Set("Content-Type", "application/json")
	saveReq.Header.Set("X-Forwarded-Proto", "https")
	saveReq.Header.Set("X-Forwarded-Host", "ca.example.com")
	saveRec := httptest.NewRecorder()
	srv.ServeHTTP(saveRec, saveReq)
	if saveRec.Code != http.StatusOK {
		t.Fatalf("save direct provider status=%d body=%s", saveRec.Code, saveRec.Body.String())
	}
	var saveResp struct {
		DirectProviders []struct {
			Provider           string `json:"provider"`
			ClientID           string `json:"client_id"`
			HasClientSecret    bool   `json:"has_client_secret"`
			ClientSecretMasked string `json:"client_secret_masked"`
			TenantID           string `json:"tenant_id"`
			Configured         bool   `json:"configured"`
			Source             string `json:"source"`
			DefaultCallbackURL string `json:"default_callback_url"`
		} `json:"direct_providers"`
	}
	if err := json.Unmarshal(saveRec.Body.Bytes(), &saveResp); err != nil {
		t.Fatalf("decode save response: %v", err)
	}
	var foundMS bool
	for _, dp := range saveResp.DirectProviders {
		if dp.Provider == "microsoft" {
			foundMS = true
			if !dp.Configured || dp.ClientID != "ms-app-123" || !dp.HasClientSecret || dp.ClientSecretMasked != "****9999" || dp.TenantID != "contoso.onmicrosoft.com" || dp.Source != "database" {
				t.Fatalf("unexpected microsoft config: %+v", dp)
			}
			if dp.DefaultCallbackURL != "https://ca.example.com/api/auth/oauth/microsoft/callback" {
				t.Fatalf("unexpected microsoft default callback url: %s", dp.DefaultCallbackURL)
			}
		}
	}
	if !foundMS {
		t.Fatalf("microsoft not returned in direct_providers")
	}

	// 3. Binding URL requires authentication when mode=bind
	unauthBindReq := httptest.NewRequest(http.MethodGet, "https://ca.example.com/api/auth/oauth/microsoft/url?mode=bind", nil)
	unauthBindRec := httptest.NewRecorder()
	srv.ServeHTTP(unauthBindRec, unauthBindReq)
	if unauthBindRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated bind, got %d", unauthBindRec.Code)
	}

	// 4. Authenticated bind URL succeeds and targets tenant authorize endpoint
	bindReq := httptest.NewRequest(http.MethodGet, "https://ca.example.com/api/auth/oauth/microsoft/url?mode=bind", nil)
	bindReq.Header.Set("Authorization", "Bearer "+token)
	bindReq.Header.Set("X-Forwarded-Proto", "https")
	bindReq.Header.Set("X-Forwarded-Host", "ca.example.com")
	bindRec := httptest.NewRecorder()
	srv.ServeHTTP(bindRec, bindReq)
	if bindRec.Code != http.StatusOK {
		t.Fatalf("bind url status=%d body=%s", bindRec.Code, bindRec.Body.String())
	}
	var bindOut struct {
		Configured bool   `json:"configured"`
		URL        string `json:"url"`
	}
	_ = json.Unmarshal(bindRec.Body.Bytes(), &bindOut)
	if !bindOut.Configured || !strings.Contains(bindOut.URL, "https://login.microsoftonline.com/contoso.onmicrosoft.com/oauth2/v2.0/authorize") {
		t.Fatalf("unexpected microsoft authorize URL: %+v", bindOut)
	}

	// 5. Persist linked social account, verify GET /api/profile returns it, then DELETE /api/profile/social/microsoft removes it
	if err := st.UpsertUserSocialAccount(context.Background(), store.SocialAccountRecord{
		Provider:    "microsoft",
		ProviderID:  "oid-42",
		Username:    "admin",
		Email:       "admin@contoso.com",
		DisplayName: "Admin User",
	}); err != nil {
		t.Fatalf("upsert social account: %v", err)
	}

	profReq := httptest.NewRequest(http.MethodGet, "/api/profile", nil)
	profReq.Header.Set("Authorization", "Bearer "+token)
	profRec := httptest.NewRecorder()
	srv.ServeHTTP(profRec, profReq)
	if profRec.Code != http.StatusOK {
		t.Fatalf("get profile status=%d", profRec.Code)
	}
	if !strings.Contains(profRec.Body.String(), "admin@contoso.com") {
		t.Fatalf("expected linked social account in profile, got %s", profRec.Body.String())
	}

	delReq := httptest.NewRequest(http.MethodDelete, "/api/profile/social/microsoft", nil)
	delReq.Header.Set("Authorization", "Bearer "+token)
	delRec := httptest.NewRecorder()
	srv.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("unlink social status=%d body=%s", delRec.Code, delRec.Body.String())
	}
	if strings.Contains(delRec.Body.String(), "admin@contoso.com") {
		t.Fatalf("expected microsoft account to be unlinked, got %s", delRec.Body.String())
	}
}

func TestWimotekOAuthMethodALoopGuardAndWebhook(t *testing.T) {
	t.Setenv("OAUTH_WEBHOOK_SECRET", "whsec_test_123456")
	srv, st := buildProductionTestServer(t)
	token := setupAdminToken(t, srv)

	// 1. Reject self-origin issuer to prevent redirect loops
	badPayload := `{"issuer":"https://ca.wimotek.com","client_id":"wimotek_1944d72443ae","client_secret":"secret-123"}`
	badReq := httptest.NewRequest(http.MethodPut, "https://ca.wimotek.com/api/admin/oauth/gateway", bytes.NewBufferString(badPayload))
	badReq.Header.Set("Authorization", "Bearer "+token)
	badReq.Header.Set("Content-Type", "application/json")
	badReq.Header.Set("X-Forwarded-Proto", "https")
	badReq.Header.Set("X-Forwarded-Host", "ca.wimotek.com")
	badRec := httptest.NewRecorder()
	srv.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for same-host issuer, got %d body=%s", badRec.Code, badRec.Body.String())
	}

	// 2. Save valid wimotek/OAuth gateway parameters and verify derived default endpoints
	goodPayload := `{"issuer":"https://auth.wimotek.com","client_id":"wimotek_1944d72443ae","client_secret":"secret-test-9999"}`
	goodReq := httptest.NewRequest(http.MethodPut, "https://ca.wimotek.com/api/admin/oauth/gateway", bytes.NewBufferString(goodPayload))
	goodReq.Header.Set("Authorization", "Bearer "+token)
	goodReq.Header.Set("Content-Type", "application/json")
	goodReq.Header.Set("X-Forwarded-Proto", "https")
	goodReq.Header.Set("X-Forwarded-Host", "ca.wimotek.com")
	goodRec := httptest.NewRecorder()
	srv.ServeHTTP(goodRec, goodReq)
	if goodRec.Code != http.StatusOK {
		t.Fatalf("save gateway status=%d body=%s", goodRec.Code, goodRec.Body.String())
	}
	var gwOut struct {
		Gateway struct {
			Configured                   bool   `json:"configured"`
			DefaultAuthorizationEndpoint string `json:"default_authorization_endpoint"`
			DefaultTokenEndpoint         string `json:"default_token_endpoint"`
			DefaultUserinfoEndpoint      string `json:"default_userinfo_endpoint"`
			JWKSUri                      string `json:"jwks_uri"`
			EndSessionEndpoint           string `json:"end_session_endpoint"`
		} `json:"gateway"`
	}
	if err := json.Unmarshal(goodRec.Body.Bytes(), &gwOut); err != nil {
		t.Fatalf("decode gateway response: %v", err)
	}
	if !gwOut.Gateway.Configured ||
		gwOut.Gateway.DefaultAuthorizationEndpoint != "https://auth.wimotek.com/oauth/authorize" ||
		gwOut.Gateway.DefaultTokenEndpoint != "https://auth.wimotek.com/oauth/token" ||
		gwOut.Gateway.DefaultUserinfoEndpoint != "https://auth.wimotek.com/oauth/userinfo" ||
		gwOut.Gateway.JWKSUri != "https://auth.wimotek.com/.well-known/jwks.json" ||
		gwOut.Gateway.EndSessionEndpoint != "https://auth.wimotek.com/oauth/logout" {
		t.Fatalf("unexpected gateway defaults: %+v", gwOut.Gateway)
	}

	// 3. Method A: unauthenticated GET / redirects 302 to /login
	rootReq := httptest.NewRequest(http.MethodGet, "https://ca.wimotek.com/", nil)
	rootReq.Header.Set("Accept", "text/html,application/xhtml+xml")
	rootReq.Header.Set("X-Forwarded-Proto", "https")
	rootReq.Header.Set("X-Forwarded-Host", "ca.wimotek.com")
	rootRec := httptest.NewRecorder()
	srv.ServeHTTP(rootRec, rootReq)
	if rootRec.Code != http.StatusFound || rootRec.Header().Get("Location") != "/login" {
		t.Fatalf("expected 302 -> /login, got %d loc=%q", rootRec.Code, rootRec.Header().Get("Location"))
	}

	// 4. Local login bypass (?auth=local) does NOT redirect to /login
	localReq := httptest.NewRequest(http.MethodGet, "https://ca.wimotek.com/?auth=local", nil)
	localReq.Header.Set("Accept", "text/html,application/xhtml+xml")
	localReq.Header.Set("X-Forwarded-Proto", "https")
	localReq.Header.Set("X-Forwarded-Host", "ca.wimotek.com")
	localRec := httptest.NewRecorder()
	srv.ServeHTTP(localRec, localReq)
	if localRec.Code == http.StatusFound {
		t.Fatalf("expected ?auth=local not to redirect, got 302 loc=%q", localRec.Header().Get("Location"))
	}

	// 4b. Pending onboarding query (?oauth_pending=...) does NOT redirect to /login
	pendingRootReq := httptest.NewRequest(http.MethodGet, "https://ca.wimotek.com/?oauth_pending=testtoken1234567890", nil)
	pendingRootReq.Header.Set("Accept", "text/html,application/xhtml+xml")
	pendingRootReq.Header.Set("X-Forwarded-Proto", "https")
	pendingRootReq.Header.Set("X-Forwarded-Host", "ca.wimotek.com")
	pendingRootRec := httptest.NewRecorder()
	srv.ServeHTTP(pendingRootRec, pendingRootReq)
	if pendingRootRec.Code == http.StatusFound {
		t.Fatalf("expected ?oauth_pending not to redirect, got 302 loc=%q", pendingRootRec.Header().Get("Location"))
	}

	// 5. /login?returnTo=/certs sets HttpOnly 300s cookies and redirects to auth.wimotek.com PKCE S256 with prompt=select_account
	loginReq := httptest.NewRequest(http.MethodGet, "https://ca.wimotek.com/login?returnTo=%2Fcerts", nil)
	loginReq.Header.Set("X-Forwarded-Proto", "https")
	loginReq.Header.Set("X-Forwarded-Host", "ca.wimotek.com")
	loginRec := httptest.NewRecorder()
	srv.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusFound {
		t.Fatalf("expected 302 on /login, got %d body=%s", loginRec.Code, loginRec.Body.String())
	}
	locURL, err := url.Parse(loginRec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("invalid redirect location: %v", err)
	}
	if locURL.Host != "auth.wimotek.com" || locURL.Path != "/oauth/authorize" {
		t.Fatalf("unexpected authorize destination: %s", locURL.String())
	}
	if locURL.Query().Get("client_id") != "wimotek_1944d72443ae" ||
		locURL.Query().Get("code_challenge_method") != "S256" ||
		locURL.Query().Get("prompt") != "select_account" ||
		locURL.Query().Get("redirect_uri") != "https://ca.wimotek.com/auth/callback" {
		t.Fatalf("missing required PKCE authorize params: %s", locURL.RawQuery)
	}
	seenCookies := map[string]*http.Cookie{}
	for _, c := range loginRec.Result().Cookies() {
		seenCookies[c.Name] = c
	}
	for _, name := range []string{"oauth_state", "oauth_verifier", "oauth_return_to"} {
		ck, ok := seenCookies[name]
		if !ok || !ck.HttpOnly || ck.MaxAge != 300 {
			t.Fatalf("expected HttpOnly MaxAge=300 cookie %s, got %+v", name, ck)
		}
	}

	// 6. /logout redirects to IdP end-session returning to /login; /logged-out redirects 302 -> /login
	logoutReq := httptest.NewRequest(http.MethodGet, "https://ca.wimotek.com/logout", nil)
	logoutReq.Header.Set("X-Forwarded-Proto", "https")
	logoutReq.Header.Set("X-Forwarded-Host", "ca.wimotek.com")
	logoutRec := httptest.NewRecorder()
	srv.ServeHTTP(logoutRec, logoutReq)
	if logoutRec.Code != http.StatusFound || !strings.Contains(logoutRec.Header().Get("Location"), "https://auth.wimotek.com/oauth/logout") || !strings.Contains(logoutRec.Header().Get("Location"), "%2Flogin") {
		t.Fatalf("unexpected /logout redirect: code=%d loc=%q", logoutRec.Code, logoutRec.Header().Get("Location"))
	}

	loggedOutReq := httptest.NewRequest(http.MethodGet, "https://ca.wimotek.com/logged-out", nil)
	loggedOutReq.Header.Set("X-Forwarded-Proto", "https")
	loggedOutReq.Header.Set("X-Forwarded-Host", "ca.wimotek.com")
	loggedOutRec := httptest.NewRecorder()
	srv.ServeHTTP(loggedOutRec, loggedOutReq)
	if loggedOutRec.Code != http.StatusFound || loggedOutRec.Header().Get("Location") != "/login" {
		t.Fatalf("expected /logged-out to redirect 302 -> /login, got code=%d loc=%q", loggedOutRec.Code, loggedOutRec.Header().Get("Location"))
	}

	// 7. /callback error stays on error page (400) with no auto-redirect
	cbErrReq := httptest.NewRequest(http.MethodGet, "https://ca.wimotek.com/callback?error=access_denied&error_description=Cancelled", nil)
	cbErrRec := httptest.NewRecorder()
	srv.ServeHTTP(cbErrRec, cbErrReq)
	if cbErrRec.Code != http.StatusBadRequest || !strings.Contains(cbErrRec.Body.String(), "Cancelled") {
		t.Fatalf("expected 400 error page on callback failure, got %d body=%s", cbErrRec.Code, cbErrRec.Body.String())
	}

	// 8. /oauth/authorize hitting CA host breaks redirect loop -> /?auth=local
	loopReq := httptest.NewRequest(http.MethodGet, "https://ca.wimotek.com/oauth/authorize", nil)
	loopRec := httptest.NewRecorder()
	srv.ServeHTTP(loopRec, loopReq)
	if loopRec.Code != http.StatusFound || !strings.Contains(loopRec.Header().Get("Location"), "auth=local") {
		t.Fatalf("expected /oauth/* loop guard redirect to auth=local, got %d loc=%q", loopRec.Code, loopRec.Header().Get("Location"))
	}

	// 9. POST /webhooks/oauth-events verifies X-Wimotek-Signature-256 and disables banned user immediately
	if err := st.UpsertUserSocialAccount(context.Background(), store.SocialAccountRecord{
		Provider:    "wimotek",
		ProviderID:  "sub_admin_ban_test",
		Username:    "admin",
		Email:       "admin@wimotek.com",
		DisplayName: "Admin",
	}); err != nil {
		t.Fatalf("link social account: %v", err)
	}
	whBody := `{"event":"user.banned","sub":"sub_admin_ban_test"}`

	// Reject bad signature
	badWhReq := httptest.NewRequest(http.MethodPost, "/webhooks/oauth-events", bytes.NewBufferString(whBody))
	badWhReq.Header.Set("X-Wimotek-Signature-256", "sha256="+strings.Repeat("0", 64))
	badWhRec := httptest.NewRecorder()
	srv.ServeHTTP(badWhRec, badWhReq)
	if badWhRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad webhook signature, got %d", badWhRec.Code)
	}

	// Accept valid HMAC-SHA256 signature and revoke session
	mac := hmac.New(sha256.New, []byte("whsec_test_123456"))
	_, _ = mac.Write([]byte(whBody))
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	whReq := httptest.NewRequest(http.MethodPost, "/webhooks/oauth-events", bytes.NewBufferString(whBody))
	whReq.Header.Set("X-Wimotek-Signature-256", sig)
	whRec := httptest.NewRecorder()
	srv.ServeHTTP(whRec, whReq)
	if whRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid webhook, got %d body=%s", whRec.Code, whRec.Body.String())
	}

	// Previously issued session token for banned user must now be rejected with 401
	profReq := httptest.NewRequest(http.MethodGet, "/api/profile", nil)
	profReq.Header.Set("Authorization", "Bearer "+token)
	profRec := httptest.NewRecorder()
	srv.ServeHTTP(profRec, profReq)
	if profRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected banned user session to be rejected with 401, got %d", profRec.Code)
	}
}

func TestWimotekOAuthFirstTimeOnboardingBindAndCreate(t *testing.T) {
	srv, st := buildProductionTestServer(t)
	adminToken := setupAdminToken(t, srv)

	// Give local admin an email matching the mock OAuth user to verify NO silent email auto-matching happens!
	adminRec, err := st.GetUser(context.Background(), "admin")
	if err != nil || adminRec == nil {
		t.Fatalf("load admin: %v", err)
	}
	adminRec.Email = "admin@wimotek.test"
	if err := st.UpsertUser(context.Background(), *adminRec); err != nil {
		t.Fatalf("update admin email: %v", err)
	}

	currentUser := map[string]any{
		"sub":                "sub_first_user_001",
		"email":              "admin@wimotek.test",
		"email_verified":     true,
		"name":               "First OAuth User",
		"preferred_username": "firstuser",
	}

	mockIdP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			base := "http://" + r.Host
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 base,
				"authorization_endpoint": base + "/oauth/authorize",
				"token_endpoint":         base + "/oauth/token",
				"userinfo_endpoint":      base + "/oauth/userinfo",
				"end_session_endpoint":   base + "/oauth/logout",
			})
		case "/oauth/token":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "mock_access_tok",
				"token_type":   "Bearer",
			})
		case "/oauth/userinfo":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(currentUser)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockIdP.Close()

	// Configure wimotek/OAuth gateway pointing at mockIdP
	gwBody, _ := json.Marshal(map[string]any{
		"issuer":        mockIdP.URL,
		"client_id":     "wimotek_test_client",
		"client_secret": "wimotek_test_secret",
	})
	gwReq := httptest.NewRequest(http.MethodPut, "https://ca.wimotek.com/api/admin/oauth/gateway", bytes.NewReader(gwBody))
	gwReq.Header.Set("Authorization", "Bearer "+adminToken)
	gwReq.Header.Set("Content-Type", "application/json")
	gwReq.Header.Set("X-Forwarded-Proto", "https")
	gwReq.Header.Set("X-Forwarded-Host", "ca.wimotek.com")
	gwRec := httptest.NewRecorder()
	srv.ServeHTTP(gwRec, gwReq)
	if gwRec.Code != http.StatusOK {
		t.Fatalf("configure gateway: status=%d body=%s", gwRec.Code, gwRec.Body.String())
	}

	runCallback := func() *httptest.ResponseRecorder {
		loginReq := httptest.NewRequest(http.MethodGet, "https://ca.wimotek.com/login", nil)
		loginReq.Header.Set("X-Forwarded-Proto", "https")
		loginReq.Header.Set("X-Forwarded-Host", "ca.wimotek.com")
		loginRec := httptest.NewRecorder()
		srv.ServeHTTP(loginRec, loginReq)
		if loginRec.Code != http.StatusFound {
			t.Fatalf("/login expected 302, got %d", loginRec.Code)
		}
		loc, err := url.Parse(loginRec.Header().Get("Location"))
		if err != nil {
			t.Fatalf("parse login location: %v", err)
		}
		if loc.Query().Get("prompt") != "select_account" {
			t.Fatalf("expected prompt=select_account, got %q", loc.RawQuery)
		}
		state := loc.Query().Get("state")

		cbReq := httptest.NewRequest(http.MethodGet, "https://ca.wimotek.com/auth/callback?code=mock_code&state="+url.QueryEscape(state), nil)
		cbReq.Header.Set("X-Forwarded-Proto", "https")
		cbReq.Header.Set("X-Forwarded-Host", "ca.wimotek.com")
		for _, ck := range loginRec.Result().Cookies() {
			cbReq.AddCookie(ck)
		}
		cbRec := httptest.NewRecorder()
		srv.ServeHTTP(cbRec, cbReq)
		return cbRec
	}

	extractPendingToken := func(html string) string {
		re := regexp.MustCompile(`"pending_token":"([^"]+)"`)
		m := re.FindStringSubmatch(html)
		if len(m) != 2 {
			t.Fatalf("expected pending_token in onboarding HTML, got: %s", html)
		}
		return m[1]
	}

	// 1. Unbound user (even with matching verified email!) MUST trigger OAUTH_ONBOARDING_REQUIRED
	cbRec1 := runCallback()
	if cbRec1.Code != http.StatusOK || !strings.Contains(cbRec1.Body.String(), `"type":"OAUTH_ONBOARDING_REQUIRED"`) {
		t.Fatalf("expected OAUTH_ONBOARDING_REQUIRED, got status=%d body=%s", cbRec1.Code, cbRec1.Body.String())
	}
	pendingTok := extractPendingToken(cbRec1.Body.String())

	// 2. GET /api/auth/oauth/pending returns display metadata without leaking provider_id
	pendReq := httptest.NewRequest(http.MethodGet, "/api/auth/oauth/pending?token="+url.QueryEscape(pendingTok), nil)
	pendRec := httptest.NewRecorder()
	srv.ServeHTTP(pendRec, pendReq)
	if pendRec.Code != http.StatusOK {
		t.Fatalf("get pending expected 200, got %d body=%s", pendRec.Code, pendRec.Body.String())
	}
	if strings.Contains(pendRec.Body.String(), "sub_first_user_001") {
		t.Fatalf("pending endpoint must not leak provider_id: %s", pendRec.Body.String())
	}

	// 3. Bind with wrong password must be rejected (401)
	badBindReq := httptest.NewRequest(http.MethodPost, "/api/auth/oauth/onboarding/bind", bytes.NewBufferString(
		`{"pending_token":"`+pendingTok+`","username":"admin","password":"WrongPassword999!"}`,
	))
	badBindReq.Header.Set("Content-Type", "application/json")
	badBindRec := httptest.NewRecorder()
	srv.ServeHTTP(badBindRec, badBindReq)
	if badBindRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong local password, got %d body=%s", badBindRec.Code, badBindRec.Body.String())
	}

	// 4. Bind with correct local password succeeds, binds identity, and consumes pending token
	goodBindReq := httptest.NewRequest(http.MethodPost, "/api/auth/oauth/onboarding/bind", bytes.NewBufferString(
		`{"pending_token":"`+pendingTok+`","username":"admin","password":"StrongPassword123!"}`,
	))
	goodBindReq.Header.Set("Content-Type", "application/json")
	goodBindRec := httptest.NewRecorder()
	srv.ServeHTTP(goodBindRec, goodBindReq)
	if goodBindRec.Code != http.StatusOK || !strings.Contains(goodBindRec.Body.String(), `"username":"admin"`) {
		t.Fatalf("expected 200 on valid local bind, got %d body=%s", goodBindRec.Code, goodBindRec.Body.String())
	}

	// Reusing pending token must fail
	reuseReq := httptest.NewRequest(http.MethodGet, "/api/auth/oauth/pending?token="+url.QueryEscape(pendingTok), nil)
	reuseRec := httptest.NewRecorder()
	srv.ServeHTTP(reuseRec, reuseReq)
	if reuseRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for consumed pending token, got %d", reuseRec.Code)
	}

	// 5. Subsequent OAuth callback for now-bound identity signs in directly without onboarding
	cbRecBound := runCallback()
	if cbRecBound.Code != http.StatusOK || !strings.Contains(cbRecBound.Body.String(), `"type":"OAUTH_AUTH_SUCCESS"`) {
		t.Fatalf("expected OAUTH_AUTH_SUCCESS for bound user, got status=%d body=%s", cbRecBound.Code, cbRecBound.Body.String())
	}

	// 6. Second unbound OAuth user creates new local account with custom nickname and empty optional password
	currentUser = map[string]any{
		"sub":                "sub_second_user_002",
		"email":              "newbie@wimotek.test",
		"email_verified":     true,
		"name":               "Original Name",
		"preferred_username": "newbie",
	}
	cbRec2 := runCallback()
	pendingTok2 := extractPendingToken(cbRec2.Body.String())

	createReq := httptest.NewRequest(http.MethodPost, "/api/auth/oauth/onboarding/create", bytes.NewBufferString(
		`{"pending_token":"`+pendingTok2+`","username":"custom_newbie","display_name":"My Custom Nickname","password":""}`,
	))
	createReq.Header.Set("Content-Type", "application/json")
	createRec := httptest.NewRecorder()
	srv.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusOK || !strings.Contains(createRec.Body.String(), `"username":"custom_newbie"`) || !strings.Contains(createRec.Body.String(), `"full_name":"My Custom Nickname"`) {
		t.Fatalf("expected 200 on onboarding create, got %d body=%s", createRec.Code, createRec.Body.String())
	}

	// Verify created user has role=standard and empty password hash (OAuth-only)
	createdUser, err := st.GetUser(context.Background(), "custom_newbie")
	if err != nil || createdUser == nil {
		t.Fatalf("expected created user in store, got err=%v", err)
	}
	if createdUser.Role != store.RoleStandard || createdUser.PasswordHash != "" || createdUser.FullName != "My Custom Nickname" {
		t.Fatalf("unexpected created user record: %+v", createdUser)
	}

	// 7. Third unbound OAuth user creates local account WITH optional local password
	currentUser = map[string]any{
		"sub":                "sub_third_user_003",
		"email":              "hybrid@wimotek.test",
		"email_verified":     true,
		"name":               "Hybrid User",
		"preferred_username": "hybrid",
	}
	cbRec3 := runCallback()
	pendingTok3 := extractPendingToken(cbRec3.Body.String())

	createReq3 := httptest.NewRequest(http.MethodPost, "/api/auth/oauth/onboarding/create", bytes.NewBufferString(
		`{"pending_token":"`+pendingTok3+`","username":"hybrid_user","display_name":"Hybrid Nick","password":"LocalPassword123!"}`,
	))
	createReq3.Header.Set("Content-Type", "application/json")
	createRec3 := httptest.NewRecorder()
	srv.ServeHTTP(createRec3, createReq3)
	if createRec3.Code != http.StatusOK {
		t.Fatalf("expected 200 on onboarding create with password, got %d body=%s", createRec3.Code, createRec3.Body.String())
	}
	hybridUser, err := st.GetUser(context.Background(), "hybrid_user")
	if err != nil || hybridUser == nil || hybridUser.PasswordHash == "" {
		t.Fatalf("expected bcrypt password hash on hybrid user, got %+v err=%v", hybridUser, err)
	}
}
