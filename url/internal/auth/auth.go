package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/wimotek/url/internal/config"
	"github.com/wimotek/url/internal/db"
)

type OAuthStateEntry struct {
	State        string
	CodeVerifier string
	ReturnTo     string
	RedirectURI  string
	ExpiresAt    time.Time
}

type OAuthUserInfo struct {
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	PreferredName string `json:"preferred_username"`
	IDToken       string `json:"-"`
}

type PendingOAuthEntry struct {
	Sub           string    `json:"sub"`
	Email         string    `json:"email"`
	EmailVerified bool      `json:"emailVerified"`
	Name          string    `json:"name"`
	ReturnTo      string    `json:"returnTo"`
	IDToken       string    `json:"-"`
	ExpiresAt     time.Time `json:"expiresAt"`
}

type oauthIDTokenEntry struct {
	IDToken   string
	ExpiresAt time.Time
}

// OAuthHandoffTicket is a single-use, short-lived (90s) server-side token used to hand off
// an authenticated OAuth session or pending onboarding state across reverse proxies / CDNs
// that may strip Set-Cookie headers on cross-site callback redirects.
type OAuthHandoffTicket struct {
	Kind         string // "session" or "pending"
	UserID       string
	Token        string
	MaxAgeSec    int
	PendingToken string
	ReturnTo     string
	ExpiresAt    time.Time
}

type OIDCDiscoveryDoc struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	UserinfoEndpoint      string `json:"userinfo_endpoint"`
	JwksURI               string `json:"jwks_uri"`
	EndSessionEndpoint    string `json:"end_session_endpoint"`
}

type cachedDiscovery struct {
	Doc       OIDCDiscoveryDoc
	ExpiresAt time.Time
}

type emailCodeEntry struct {
	Code      string
	SentAt    time.Time
	ExpiresAt time.Time
	Attempts  int
}

type Service struct {
	cfg            *config.Manager
	store          *db.Store
	rateMu         sync.Mutex
	loginAttempts  map[string][]time.Time
	redirAttempts  map[string][]time.Time
	oauthMu        sync.Mutex
	oauthStates    map[string]OAuthStateEntry
	discoveryMu    sync.RWMutex
	discoveryCache map[string]cachedDiscovery
	pendingMu      sync.Mutex
	pendingOAuth   map[string]PendingOAuthEntry
	handoffMu      sync.Mutex
	handoffTickets map[string]OAuthHandoffTicket
	idTokenMu      sync.Mutex
	oauthIDTokens  map[string]oauthIDTokenEntry
	emailCodeMu    sync.Mutex
	emailCodes     map[string]emailCodeEntry
	challengeMu    sync.Mutex
	usedChallenges map[string]time.Time
	revokeMu       sync.RWMutex
	revokedUsers   map[string]time.Time
	blockedCount   atomic.Int64
}

type SessionClaims struct {
	UserID   string `json:"uid"`
	Email    string `json:"email"`
	Role     string `json:"role"`
	IssuedAt int64  `json:"iat"`
	Expires  int64  `json:"exp"`
	Provider string `json:"prv"`
}

func NewService(cfg *config.Manager, store *db.Store) *Service {
	return &Service{
		cfg:            cfg,
		store:          store,
		loginAttempts:  make(map[string][]time.Time),
		redirAttempts:  make(map[string][]time.Time),
		oauthStates:    make(map[string]OAuthStateEntry),
		discoveryCache: make(map[string]cachedDiscovery),
		pendingOAuth:   make(map[string]PendingOAuthEntry),
		handoffTickets: make(map[string]OAuthHandoffTicket),
		oauthIDTokens:  make(map[string]oauthIDTokenEntry),
		emailCodes:     make(map[string]emailCodeEntry),
		usedChallenges: make(map[string]time.Time),
		revokedUsers:   make(map[string]time.Time),
	}
}

func HashPassword(plain string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(plain), bcrypt.DefaultCost)
	return string(b), err
}

func VerifyPassword(hash, plain string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(plain)) == nil
}

func (s *Service) RecordBlocked() {
	s.blockedCount.Add(1)
}

func (s *Service) BlockedCount() int64 {
	return s.blockedCount.Load()
}

// ValidateReturnTo strictly allows only same-origin relative paths starting with "/" and not "//".
func ValidateReturnTo(raw, fallback string) string {
	if fallback == "" {
		fallback = "/"
	}
	v := strings.TrimSpace(raw)
	if v == "" || !strings.HasPrefix(v, "/") || strings.HasPrefix(v, "//") || strings.ContainsAny(v, "\\\r\n") {
		return fallback
	}
	blocked := []string{"/logged-out", "/login", "/callback", "/auth/callback"}
	for _, b := range blocked {
		if v == b || strings.HasPrefix(v, b+"?") || strings.HasPrefix(v, b+"/") {
			return fallback
		}
	}
	return v
}

// RemainingLoginAttempts reports remaining attempts without consuming one.
func (s *Service) RemainingLoginAttempts(ip string, maxPerWindow int, window time.Duration) int {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	if maxPerWindow <= 0 {
		maxPerWindow = 5
	}
	cutoff := time.Now().Add(-window)
	prev := s.loginAttempts[ip]
	count := 0
	for _, ts := range prev {
		if ts.After(cutoff) {
			count++
		}
	}
	rem := maxPerWindow - count
	if rem < 0 {
		return 0
	}
	return rem
}

// AllowLoginAttempt enforces per-IP sliding window rate limiting against brute-force attacks.
func (s *Service) AllowLoginAttempt(ip string, maxPerWindow int, window time.Duration) (bool, int, int) {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()

	if maxPerWindow <= 0 {
		maxPerWindow = 5
	}
	now := time.Now()
	cutoff := now.Add(-window)
	prev := s.loginAttempts[ip]
	kept := prev[:0]
	for _, ts := range prev {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= maxPerWindow {
		s.loginAttempts[ip] = kept
		retrySec := int(time.Until(kept[0].Add(window)).Seconds())
		if retrySec < 1 {
			retrySec = 1
		}
		s.RecordBlocked()
		return false, 0, retrySec
	}
	kept = append(kept, now)
	s.loginAttempts[ip] = kept
	return true, maxPerWindow - len(kept), 0
}

// ResetLoginAttempts clears failed login history after successful login.
func (s *Service) ResetLoginAttempts(ip string) {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	delete(s.loginAttempts, ip)
}

// AllowRedirect enforces per-IP 1-minute sliding window rate limiting on short link resolution.
func (s *Service) AllowRedirect(ip string, maxPerMin int) bool {
	if maxPerMin <= 0 {
		return true
	}
	s.rateMu.Lock()
	defer s.rateMu.Unlock()

	now := time.Now()
	cutoff := now.Add(-time.Minute)
	prev := s.redirAttempts[ip]
	kept := prev[:0]
	for _, ts := range prev {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= maxPerMin {
		s.redirAttempts[ip] = kept
		s.RecordBlocked()
		return false
	}
	s.redirAttempts[ip] = append(kept, now)
	return true
}

// CreateBotChallenge generates a signed zero-dependency math challenge (HMAC-SHA256, 5-min TTL).
func (s *Service) CreateBotChallenge() (string, string) {
	a := cryptoRandInt(2, 11)
	b := cryptoRandInt(1, 9)
	ans := a + b
	nonce := RandomToken(8)
	exp := time.Now().Add(5 * time.Minute).Unix()
	payload := fmt.Sprintf("%s.%d.%d", nonce, ans, exp)
	mac := hmac.New(sha256.New, []byte(s.cfg.Get().SessionSecret))
	_, _ = mac.Write([]byte("bot:" + payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	token := base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + sig
	question := fmt.Sprintf("%d + %d = ?", a, b)
	return token, question
}

// VerifyBotChallenge validates the built-in signed challenge, replay protection, and honeypot field.
func (s *Service) VerifyBotChallenge(token, answer, honeypot string) error {
	if strings.TrimSpace(honeypot) != "" {
		s.RecordBlocked()
		return errors.New("bot traffic rejected")
	}
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 2 {
		s.RecordBlocked()
		return errors.New("请刷新并完成防机器人人机验证")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		s.RecordBlocked()
		return errors.New("人机验证令牌无效，请重试")
	}
	payload := string(raw)
	mac := hmac.New(sha256.New, []byte(s.cfg.Get().SessionSecret))
	_, _ = mac.Write([]byte("bot:" + payload))
	expectedSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(parts[1]), []byte(expectedSig)) {
		s.RecordBlocked()
		return errors.New("人机验证签名校验失败")
	}
	fields := strings.Split(payload, ".")
	if len(fields) != 3 {
		return errors.New("人机验证令牌格式无效")
	}
	nonce := fields[0]
	expectedAns, err1 := strconv.Atoi(fields[1])
	expUnix, err2 := strconv.ParseInt(fields[2], 10, 64)
	if err1 != nil || err2 != nil || time.Now().Unix() > expUnix {
		return errors.New("人机验证码已过期，请刷新重试")
	}

	s.challengeMu.Lock()
	now := time.Now()
	for k, t := range s.usedChallenges {
		if now.After(t) {
			delete(s.usedChallenges, k)
		}
	}
	if _, used := s.usedChallenges[nonce]; used {
		s.challengeMu.Unlock()
		return errors.New("人机验证码已使用，请刷新后重试")
	}
	s.usedChallenges[nonce] = time.Unix(expUnix, 0)
	s.challengeMu.Unlock()

	provided, err := strconv.Atoi(strings.TrimSpace(answer))
	if err != nil || provided != expectedAns {
		s.RecordBlocked()
		return errors.New("人机验证计算结果不正确，请重试")
	}
	return nil
}

// VerifyTurnstile verifies Cloudflare Turnstile response token on the server.
func (s *Service) VerifyTurnstile(ctx context.Context, token, remoteIP string) error {
	secret := s.cfg.Get().EffectiveTurnstileSecretKey()
	if secret == "" {
		return nil
	}
	if strings.TrimSpace(token) == "" {
		s.RecordBlocked()
		return errors.New("missing Cloudflare Turnstile verification token")
	}

	form := url.Values{}
	form.Set("secret", secret)
	form.Set("response", token)
	if remoteIP != "" {
		form.Set("remoteip", remoteIP)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://challenges.cloudflare.com/turnstile/v0/siteverify", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("turnstile siteverify request failed: %w", err)
	}
	defer resp.Body.Close()

	var body struct {
		Success bool `json:"success"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return err
	}
	if !body.Success {
		s.RecordBlocked()
		return errors.New("turnstile verification failed")
	}
	return nil
}

func (s *Service) SignToken(claims SessionClaims) (string, error) {
	if claims.IssuedAt == 0 {
		claims.IssuedAt = time.Now().Unix()
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, []byte(s.cfg.Get().SessionSecret))
	_, _ = mac.Write([]byte(enc))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return enc + "." + sig, nil
}

func (s *Service) VerifyToken(token string) (*SessionClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return nil, errors.New("invalid token structure")
	}
	mac := hmac.New(sha256.New, []byte(s.cfg.Get().SessionSecret))
	_, _ = mac.Write([]byte(parts[0]))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(parts[1]), []byte(expected)) {
		return nil, errors.New("invalid token signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, err
	}
	var claims SessionClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil, err
	}
	if claims.Expires < time.Now().Unix() {
		return nil, errors.New("session expired")
	}
	if s.IsRevoked(claims.UserID, claims.IssuedAt) {
		return nil, errors.New("session revoked")
	}
	return &claims, nil
}

func (s *Service) RevokeUser(userID string) {
	s.revokeMu.Lock()
	defer s.revokeMu.Unlock()
	s.revokedUsers[userID] = time.Now()
}

// ClearRevoked clears prior session revocation markers after a fresh verified authentication
// so immediate re-login within the same second is never rejected as revoked.
func (s *Service) ClearRevoked(userID string) {
	if strings.TrimSpace(userID) == "" {
		return
	}
	s.revokeMu.Lock()
	defer s.revokeMu.Unlock()
	delete(s.revokedUsers, userID)
}

func (s *Service) IsRevoked(userID string, issuedAt int64) bool {
	s.revokeMu.RLock()
	defer s.revokeMu.RUnlock()
	revokedAt, ok := s.revokedUsers[userID]
	if !ok {
		return false
	}
	return issuedAt <= revokedAt.Unix()
}

func isRetryableOIDCStatus(code int) bool {
	return code == http.StatusBadGateway ||
		code == http.StatusServiceUnavailable ||
		code == http.StatusGatewayTimeout ||
		code == 520 || code == 521 || code == 522 || code == 523 || code == 524 || code == 525 || code == 526
}

func formatOIDCHTTPError(stage string, status int) string {
	switch status {
	case 525:
		return fmt.Sprintf("%s返回 HTTP 525（CDN/ESA 与认证中心源站 SSL/TLS 握手失败，请检查认证中心源站 HTTPS 证书与 CDN 回源 SSL 模式）", stage)
	case 522:
		return fmt.Sprintf("%s返回 HTTP 522（CDN/ESA 连接认证中心源站超时，请稍后重试并检查源站连通性）", stage)
	default:
		return fmt.Sprintf("%s返回 HTTP %d", stage, status)
	}
}

func doOIDCRequestWithRetry(ctx context.Context, buildReq func() (*http.Request, error)) (*http.Response, []byte, error) {
	backoffs := []time.Duration{0, 350 * time.Millisecond, 800 * time.Millisecond}
	var lastResp *http.Response
	var lastBody []byte
	var lastErr error

	for attempt, wait := range backoffs {
		if wait > 0 {
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-time.After(wait):
			}
		}
		req, err := buildReq()
		if err != nil {
			return nil, nil, err
		}
		transport := &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			DisableKeepAlives:   attempt > 0, // force fresh TLS handshake on retry to recover from CDN/ESA 525/522
			TLSHandshakeTimeout: 8 * time.Second,
			TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		}
		client := &http.Client{Timeout: 10 * time.Second, Transport: transport}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		lastResp = resp
		lastBody = body
		lastErr = nil
		if !isRetryableOIDCStatus(resp.StatusCode) {
			return resp, body, nil
		}
	}
	return lastResp, lastBody, lastErr
}

func (s *Service) InvalidateDiscoveryCache() {
	s.discoveryMu.Lock()
	s.discoveryCache = make(map[string]cachedDiscovery)
	s.discoveryMu.Unlock()
}

// DiscoverOIDC fetches and caches ${OAUTH_ISSUER}/.well-known/openid-configuration (15-minute TTL).
func (s *Service) DiscoverOIDC(ctx context.Context, issuer string) (*OIDCDiscoveryDoc, error) {
	cleanIssuer := strings.TrimRight(strings.TrimSpace(issuer), "/")
	if cleanIssuer == "" {
		return nil, errors.New("OIDC Issuer URL 不能为空")
	}

	s.discoveryMu.RLock()
	if entry, ok := s.discoveryCache[cleanIssuer]; ok && time.Now().Before(entry.ExpiresAt) {
		doc := entry.Doc
		s.discoveryMu.RUnlock()
		return &doc, nil
	}
	s.discoveryMu.RUnlock()

	discURL := cleanIssuer + "/.well-known/openid-configuration"
	resp, body, err := doOIDCRequestWithRetry(ctx, func() (*http.Request, error) {
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, discURL, nil)
		if e != nil {
			return nil, e
		}
		req.Header.Set("Accept", "application/json")
		return req, nil
	})
	if err != nil {
		return nil, fmt.Errorf("无法访问 OIDC Discovery 端点 (%s): %w", discURL, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(formatOIDCHTTPError("OIDC Discovery 端点", resp.StatusCode))
	}
	var doc OIDCDiscoveryDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, errors.New("OIDC Discovery 响应 JSON 格式无效")
	}
	if strings.TrimSpace(doc.AuthorizationEndpoint) == "" {
		doc.AuthorizationEndpoint = cleanIssuer + "/oauth/authorize"
	}
	if strings.TrimSpace(doc.TokenEndpoint) == "" {
		doc.TokenEndpoint = cleanIssuer + "/oauth/token"
	}
	if strings.TrimSpace(doc.UserinfoEndpoint) == "" {
		doc.UserinfoEndpoint = cleanIssuer + "/oauth/userinfo"
	}
	if strings.TrimSpace(doc.Issuer) == "" {
		doc.Issuer = cleanIssuer
	}
	if strings.TrimSpace(doc.EndSessionEndpoint) == "" {
		doc.EndSessionEndpoint = cleanIssuer + "/oauth/logout"
	}

	s.discoveryMu.Lock()
	s.discoveryCache[cleanIssuer] = cachedDiscovery{
		Doc:       doc,
		ExpiresAt: time.Now().Add(15 * time.Minute),
	}
	s.discoveryMu.Unlock()
	return &doc, nil
}

// StartOAuthFlow creates an Authorization Code + PKCE (S256) request using OIDC Auto-Discovery.
func (s *Service) StartOAuthFlow(ctx context.Context, returnTo, redirectURI string) (authorizeURL, state, verifier string) {
	cfg := s.cfg.Get()
	if strings.TrimSpace(redirectURI) == "" {
		redirectURI = cfg.EffectiveOAuthRedirectURI()
	}
	safeReturn := ValidateReturnTo(returnTo, cfg.AdminPath)
	state = randomBase64URL(24)
	verifier = randomBase64URL(32)

	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	s.oauthMu.Lock()
	now := time.Now()
	for k, v := range s.oauthStates {
		if now.After(v.ExpiresAt) {
			delete(s.oauthStates, k)
		}
	}
	s.oauthStates[state] = OAuthStateEntry{
		State:        state,
		CodeVerifier: verifier,
		ReturnTo:     safeReturn,
		RedirectURI:  redirectURI,
		ExpiresAt:    now.Add(5 * time.Minute),
	}
	s.oauthMu.Unlock()

	issuer := cfg.EffectiveOAuthIssuer()
	authEndpoint := issuer + "/oauth/authorize"
	if doc, err := s.DiscoverOIDC(ctx, issuer); err == nil && strings.TrimSpace(doc.AuthorizationEndpoint) != "" {
		authEndpoint = doc.AuthorizationEndpoint
	}

	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", cfg.EffectiveOAuthClientID())
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", "openid profile email")
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	sep := "?"
	if strings.Contains(authEndpoint, "?") {
		sep = "&"
	}
	authorizeURL = authEndpoint + sep + q.Encode()
	return authorizeURL, state, verifier
}

func hashSessionKey(sessionToken string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(sessionToken)))
	return hex.EncodeToString(sum[:])
}

// StoreOAuthIDToken associates an OIDC id_token with a local session token (hashed key)
// so RP-Initiated Single Logout can supply id_token_hint without storing it in cookies.
func (s *Service) StoreOAuthIDToken(sessionToken, idToken string, ttl time.Duration) {
	st := strings.TrimSpace(sessionToken)
	it := strings.TrimSpace(idToken)
	if st == "" || it == "" {
		return
	}
	if ttl <= 0 {
		ttl = 12 * time.Hour
	}
	now := time.Now()
	s.idTokenMu.Lock()
	for k, v := range s.oauthIDTokens {
		if now.After(v.ExpiresAt) {
			delete(s.oauthIDTokens, k)
		}
	}
	s.oauthIDTokens[hashSessionKey(st)] = oauthIDTokenEntry{
		IDToken:   it,
		ExpiresAt: now.Add(ttl),
	}
	s.idTokenMu.Unlock()
}

// ConsumeOAuthIDToken retrieves and removes the stored OIDC id_token for the given session token.
func (s *Service) ConsumeOAuthIDToken(sessionToken string) string {
	st := strings.TrimSpace(sessionToken)
	if st == "" {
		return ""
	}
	key := hashSessionKey(st)
	s.idTokenMu.Lock()
	entry, ok := s.oauthIDTokens[key]
	delete(s.oauthIDTokens, key)
	s.idTokenMu.Unlock()
	if !ok || time.Now().After(entry.ExpiresAt) {
		return ""
	}
	return entry.IDToken
}

// BuildOAuthLogoutURL constructs an OIDC RP-Initiated Single Logout URL (end_session_endpoint)
// with client_id, post_logout_redirect_uri, and optional id_token_hint.
func (s *Service) BuildOAuthLogoutURL(ctx context.Context, postLogoutRedirectURI, idTokenHint string) string {
	cfg := s.cfg.Get()
	issuer := strings.TrimRight(strings.TrimSpace(cfg.EffectiveOAuthIssuer()), "/")
	issuerURL, err := url.Parse(issuer)
	if err != nil || issuerURL.Host == "" || (issuerURL.Scheme != "https" && issuerURL.Scheme != "http") {
		return ""
	}

	endSessionEndpoint := issuer + "/oauth/logout"
	if doc, err := s.DiscoverOIDC(ctx, issuer); err == nil && strings.TrimSpace(doc.EndSessionEndpoint) != "" {
		endSessionEndpoint = strings.TrimSpace(doc.EndSessionEndpoint)
	}

	parsedEnd, err := url.Parse(endSessionEndpoint)
	if err != nil || parsedEnd.Host == "" {
		return ""
	}
	if parsedEnd.Scheme != "https" && !(parsedEnd.Scheme == "http" && issuerURL.Scheme == "http") {
		return ""
	}
	if !strings.EqualFold(parsedEnd.Hostname(), issuerURL.Hostname()) {
		return ""
	}

	q := parsedEnd.Query()
	if cid := strings.TrimSpace(cfg.EffectiveOAuthClientID()); cid != "" {
		q.Set("client_id", cid)
	}
	if redir := strings.TrimSpace(postLogoutRedirectURI); redir != "" {
		if parsedRedir, rErr := url.Parse(redir); rErr == nil && parsedRedir.Host != "" && (parsedRedir.Scheme == "https" || parsedRedir.Scheme == "http") {
			q.Set("post_logout_redirect_uri", redir)
		}
	}
	if hint := strings.TrimSpace(idTokenHint); hint != "" {
		q.Set("id_token_hint", hint)
	}
	parsedEnd.RawQuery = q.Encode()
	return parsedEnd.String()
}

// CreatePendingOAuth stores a short-lived (10-minute) verified OAuth identity waiting for the user
// to either bind an existing local account or create a new local account.
func (s *Service) CreatePendingOAuth(entry PendingOAuthEntry) string {
	token := randomBase64URL(32)
	now := time.Now()
	entry.ExpiresAt = now.Add(10 * time.Minute)

	s.pendingMu.Lock()
	for k, v := range s.pendingOAuth {
		if now.After(v.ExpiresAt) {
			delete(s.pendingOAuth, k)
		}
	}
	s.pendingOAuth[token] = entry
	s.pendingMu.Unlock()
	return token
}

func (s *Service) PeekPendingOAuth(token string) (PendingOAuthEntry, bool) {
	if strings.TrimSpace(token) == "" {
		return PendingOAuthEntry{}, false
	}
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	entry, ok := s.pendingOAuth[token]
	if !ok || time.Now().After(entry.ExpiresAt) {
		delete(s.pendingOAuth, token)
		return PendingOAuthEntry{}, false
	}
	return entry, true
}

func (s *Service) DeletePendingOAuth(token string) {
	if strings.TrimSpace(token) == "" {
		return
	}
	s.pendingMu.Lock()
	delete(s.pendingOAuth, token)
	s.pendingMu.Unlock()
}

// CreateOAuthHandoffTicket issues a single-use 90-second ticket for resilient OAuth callback handoff.
func (s *Service) CreateOAuthHandoffTicket(entry OAuthHandoffTicket) string {
	ticket := randomBase64URL(32)
	now := time.Now()
	entry.ExpiresAt = now.Add(90 * time.Second)

	s.handoffMu.Lock()
	for k, v := range s.handoffTickets {
		if now.After(v.ExpiresAt) {
			delete(s.handoffTickets, k)
		}
	}
	s.handoffTickets[ticket] = entry
	s.handoffMu.Unlock()
	return ticket
}

// ConsumeOAuthHandoffTicket atomically validates and destroys a single-use OAuth handoff ticket.
func (s *Service) ConsumeOAuthHandoffTicket(ticket string) (OAuthHandoffTicket, bool) {
	t := strings.TrimSpace(ticket)
	if t == "" {
		return OAuthHandoffTicket{}, false
	}
	s.handoffMu.Lock()
	entry, ok := s.handoffTickets[t]
	delete(s.handoffTickets, t)
	s.handoffMu.Unlock()
	if !ok || time.Now().After(entry.ExpiresAt) {
		return OAuthHandoffTicket{}, false
	}
	return entry, true
}

// IssueEmailVerificationCode generates a 6-digit numeric verification code for registration (60s cooldown, 10m TTL).
func (s *Service) IssueEmailVerificationCode(email string) (string, int, error) {
	return s.IssueScopedEmailVerificationCode("register", email)
}

// VerifyEmailVerificationCode verifies and consumes a registration 6-digit verification code (max 5 attempts).
func (s *Service) VerifyEmailVerificationCode(email, provided string) error {
	return s.VerifyScopedEmailVerificationCode("register", email, provided)
}

// IssueScopedEmailVerificationCode generates a 6-digit code bound to a specific purpose/scope and target email.
func (s *Service) IssueScopedEmailVerificationCode(scope, email string) (string, int, error) {
	norm := strings.ToLower(strings.TrimSpace(email))
	if norm == "" || !strings.Contains(norm, "@") {
		return "", 0, errors.New("请输入有效的邮箱地址")
	}
	key := strings.TrimSpace(scope) + "|" + norm
	now := time.Now()
	s.emailCodeMu.Lock()
	defer s.emailCodeMu.Unlock()
	for k, v := range s.emailCodes {
		if now.After(v.ExpiresAt) {
			delete(s.emailCodes, k)
		}
	}
	if prev, ok := s.emailCodes[key]; ok {
		wait := int(60 - now.Sub(prev.SentAt).Seconds())
		if wait > 0 {
			return "", wait, fmt.Errorf("发送过于频繁，请 %d 秒后再试", wait)
		}
	}
	num := cryptoRandInt(0, 999999)
	code := fmt.Sprintf("%06d", num)
	s.emailCodes[key] = emailCodeEntry{
		Code:      code,
		SentAt:    now,
		ExpiresAt: now.Add(10 * time.Minute),
		Attempts:  0,
	}
	return code, 60, nil
}

// VerifyScopedEmailVerificationCode verifies and consumes a scoped 6-digit verification code (max 5 attempts).
func (s *Service) VerifyScopedEmailVerificationCode(scope, email, provided string) error {
	norm := strings.ToLower(strings.TrimSpace(email))
	clean := strings.TrimSpace(provided)
	if len(clean) != 6 {
		return errors.New("请输入 6 位邮箱验证码")
	}
	key := strings.TrimSpace(scope) + "|" + norm
	s.emailCodeMu.Lock()
	defer s.emailCodeMu.Unlock()
	entry, ok := s.emailCodes[key]
	if !ok || time.Now().After(entry.ExpiresAt) {
		delete(s.emailCodes, key)
		return errors.New("邮箱验证码不存在或已过期，请重新发送")
	}
	entry.Attempts++
	if !hmac.Equal([]byte(entry.Code), []byte(clean)) {
		if entry.Attempts >= 5 {
			delete(s.emailCodes, key)
			return errors.New("邮箱验证码错误次数过多，请重新获取")
		}
		s.emailCodes[key] = entry
		return errors.New("邮箱验证码不正确")
	}
	delete(s.emailCodes, key)
	return nil
}

// SendVerificationEmail sends the 6-digit verification code via configured SMTP server.
func (s *Service) SendVerificationEmail(toEmail, code string) error {
	cfg := s.cfg.Get()
	return s.SendEmailWithConfig(
		cfg.EffectiveSMTPHost(),
		cfg.SMTP.Port,
		cfg.EffectiveSMTPEncryption(),
		cfg.EffectiveSMTPUsername(),
		cfg.EffectiveSMTPPassword(),
		cfg.EffectiveSMTPFrom(),
		cfg.EffectiveSMTPFromName(),
		toEmail,
		"[wimotek/url] 邮箱验证码："+code,
		fmt.Sprintf("您好，您的 wimotek/url 一次性邮箱验证码为：%s\r\n验证码 10 分钟内有效，如非本人操作请忽略此邮件。", code),
	)
}

// SendTestEmail dispatches a real SMTP connectivity test email using either draft overrides or saved config.
func (s *Service) SendTestEmail(host string, port int, encryption, username, password, from, fromName, toEmail string) error {
	cfg := s.cfg.Get()
	if strings.TrimSpace(host) == "" {
		host = cfg.EffectiveSMTPHost()
	}
	if port <= 0 {
		port = cfg.SMTP.Port
	}
	if strings.TrimSpace(encryption) == "" {
		encryption = cfg.EffectiveSMTPEncryption()
	}
	if strings.TrimSpace(username) == "" {
		username = cfg.EffectiveSMTPUsername()
	}
	if strings.TrimSpace(password) == "" {
		password = cfg.EffectiveSMTPPassword()
	}
	if strings.TrimSpace(from) == "" {
		from = cfg.EffectiveSMTPFrom()
	}
	if strings.TrimSpace(fromName) == "" {
		fromName = cfg.EffectiveSMTPFromName()
	}
	return s.SendEmailWithConfig(
		host,
		port,
		encryption,
		username,
		password,
		from,
		fromName,
		toEmail,
		"[wimotek/url] SMTP 发信配置测试成功",
		"您好，这是一封来自 wimotek/url 管理后台的 SMTP 发信测试邮件。\r\n收到此邮件说明您的邮箱服务器、端口、加密方式与发信凭证均已配置正常。",
	)
}

func (s *Service) SendEmailWithConfig(host string, port int, encryption, username, password, from, fromName, toEmail, subject, body string) error {
	host = strings.TrimSpace(host)
	from = strings.TrimSpace(from)
	if host == "" || from == "" {
		return errors.New("SMTP 服务器地址和发件人邮箱不能为空")
	}
	if port <= 0 {
		if strings.EqualFold(encryption, "ssl") {
			port = 465
		} else {
			port = 587
		}
	}
	cleanHeader := func(v string) string {
		return strings.NewReplacer("\r", "", "\n", "").Replace(strings.TrimSpace(v))
	}
	safeTo := cleanHeader(toEmail)
	safeFrom := cleanHeader(from)
	safeFromName := cleanHeader(fromName)
	safeSubject := cleanHeader(subject)
	fromHeader := safeFrom
	if safeFromName != "" {
		fromHeader = fmt.Sprintf("%s <%s>", safeFromName, safeFrom)
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))

	msg := strings.Join([]string{
		"From: " + fromHeader,
		"To: " + safeTo,
		"Subject: " + safeSubject,
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
		"",
		body,
	}, "\r\n")

	var smtpAuth smtp.Auth
	if strings.TrimSpace(username) != "" || strings.TrimSpace(password) != "" {
		smtpAuth = smtp.PlainAuth("", strings.TrimSpace(username), strings.TrimSpace(password), host)
	}

	enc := strings.ToLower(strings.TrimSpace(encryption))
	if enc == "" {
		if port == 465 {
			enc = "ssl"
		} else {
			enc = "starttls"
		}
	}

	tlsCfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	var client *smtp.Client
	if enc == "ssl" || enc == "smtps" {
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 8 * time.Second}, "tcp", addr, tlsCfg)
		if err != nil {
			return err
		}
		c, err := smtp.NewClient(conn, host)
		if err != nil {
			_ = conn.Close()
			return err
		}
		client = c
	} else {
		conn, err := net.DialTimeout("tcp", addr, 8*time.Second)
		if err != nil {
			return err
		}
		c, err := smtp.NewClient(conn, host)
		if err != nil {
			_ = conn.Close()
			return err
		}
		client = c
		if enc == "starttls" {
			if ok, _ := client.Extension("STARTTLS"); ok {
				if err := client.StartTLS(tlsCfg); err != nil {
					_ = client.Close()
					return err
				}
			}
		}
	}
	defer client.Close()

	if smtpAuth != nil {
		if err := client.Auth(smtpAuth); err != nil {
			return err
		}
	}
	if err := client.Mail(safeFrom); err != nil {
		return err
	}
	if err := client.Rcpt(safeTo); err != nil {
		return err
	}
	wc, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := wc.Write([]byte(msg)); err != nil {
		_ = wc.Close()
		return err
	}
	if err := wc.Close(); err != nil {
		return err
	}
	return client.Quit()
}

// ConsumeOAuthState validates and immediately destroys the single-use PKCE state.
func (s *Service) ConsumeOAuthState(state, cookieState, cookieVerifier string) (OAuthStateEntry, error) {
	if state == "" {
		return OAuthStateEntry{}, errors.New("missing OAuth state parameter")
	}
	s.oauthMu.Lock()
	entry, ok := s.oauthStates[state]
	delete(s.oauthStates, state)
	s.oauthMu.Unlock()

	if !ok || time.Now().After(entry.ExpiresAt) {
		return OAuthStateEntry{}, errors.New("OAuth state expired or invalid (possible CSRF)")
	}
	if cookieState != "" && !hmac.Equal([]byte(cookieState), []byte(state)) {
		return OAuthStateEntry{}, errors.New("OAuth cookie state mismatch")
	}
	if cookieVerifier != "" && !hmac.Equal([]byte(cookieVerifier), []byte(entry.CodeVerifier)) {
		return OAuthStateEntry{}, errors.New("PKCE code_verifier mismatch")
	}
	return entry, nil
}

// ExchangeCodeAndUserInfo performs the PKCE S256 token exchange and fetches OIDC userinfo
// using auto-discovered endpoints and automatic retry for transient 52x / TLS handshake failures.
func (s *Service) ExchangeCodeAndUserInfo(ctx context.Context, code, verifier, redirectURI string) (*OAuthUserInfo, error) {
	cfg := s.cfg.Get()
	issuer := cfg.EffectiveOAuthIssuer()
	clientID := cfg.EffectiveOAuthClientID()
	clientSecret := cfg.EffectiveOAuthSecret()
	if clientSecret == "" {
		return nil, errors.New("OAUTH_CLIENT_SECRET 未配置")
	}

	tokenEndpoint := issuer + "/oauth/token"
	userinfoEndpoint := issuer + "/oauth/userinfo"
	if doc, err := s.DiscoverOIDC(ctx, issuer); err == nil {
		if strings.TrimSpace(doc.TokenEndpoint) != "" {
			tokenEndpoint = doc.TokenEndpoint
		}
		if strings.TrimSpace(doc.UserinfoEndpoint) != "" {
			userinfoEndpoint = doc.UserinfoEndpoint
		}
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)
	form.Set("code_verifier", verifier)
	encodedForm := form.Encode()

	resp, bodyBytes, err := doOIDCRequestWithRetry(ctx, func() (*http.Request, error) {
		req, e := http.NewRequestWithContext(ctx, http.MethodPost, tokenEndpoint, strings.NewReader(encodedForm))
		if e != nil {
			return nil, e
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		return req, nil
	})
	if err != nil {
		return nil, fmt.Errorf("换票请求失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errors.New(formatOIDCHTTPError("Token 换票接口", resp.StatusCode))
	}

	var tok struct {
		AccessToken string `json:"access_token"`
		IDToken     string `json:"id_token"`
	}
	if err := json.Unmarshal(bodyBytes, &tok); err != nil || tok.AccessToken == "" {
		return nil, errors.New("OAuth Token 响应缺少 access_token")
	}

	uiResp, uiBytes, err := doOIDCRequestWithRetry(ctx, func() (*http.Request, error) {
		uiReq, e := http.NewRequestWithContext(ctx, http.MethodGet, userinfoEndpoint, nil)
		if e != nil {
			return nil, e
		}
		uiReq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
		uiReq.Header.Set("Accept", "application/json")
		return uiReq, nil
	})
	if err != nil {
		return nil, fmt.Errorf("获取用户信息失败: %w", err)
	}
	if uiResp.StatusCode < 200 || uiResp.StatusCode >= 300 {
		return nil, errors.New(formatOIDCHTTPError("Userinfo 接口", uiResp.StatusCode))
	}

	var info OAuthUserInfo
	if err := json.Unmarshal(uiBytes, &info); err != nil {
		return nil, err
	}
	if strings.TrimSpace(info.Sub) == "" {
		return nil, errors.New("userinfo 响应缺少 sub 身份标识")
	}
	info.IDToken = strings.TrimSpace(tok.IDToken)
	return &info, nil
}

// VerifyWebhookSignature validates X-Wimotek-Signature-256 (HMAC-SHA256).
func VerifyWebhookSignature(body []byte, sigHeader, secret string) bool {
	if strings.TrimSpace(secret) == "" || strings.TrimSpace(sigHeader) == "" {
		return false
	}
	sig := strings.TrimPrefix(strings.TrimSpace(sigHeader), "sha256=")
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(strings.ToLower(sig)), []byte(strings.ToLower(expected)))
}

func RandomToken(bytesLen int) string {
	b := make([]byte, bytesLen)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randomBase64URL(bytesLen int) string {
	b := make([]byte, bytesLen)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func cryptoRandInt(minVal, maxVal int) int {
	if maxVal <= minVal {
		return minVal
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(maxVal-minVal+1)))
	if err != nil {
		return minVal
	}
	return minVal + int(n.Int64())
}
