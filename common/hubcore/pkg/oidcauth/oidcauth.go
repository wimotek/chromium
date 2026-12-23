package oidcauth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// ProviderWimotek is the canonical provider identifier stored in user_oauth_identities.
	ProviderWimotek = "wimotek"
	// DefaultIssuer is the default wimotek/Oauth issuer URL.
	DefaultIssuer = "https://auth.wimotek.com"
	// DefaultDiscoveryTTL caches OIDC discovery documents for 15 minutes.
	DefaultDiscoveryTTL = 15 * time.Minute
	// DefaultJWKSTTL caches JWKS public keys for 30 minutes.
	DefaultJWKSTTL = 30 * time.Minute
	// PendingProfileTTL keeps first-time OIDC profiles for 10 minutes (single-use).
	PendingProfileTTL = 10 * time.Minute
	// StateTTL keeps CSRF state + PKCE verifiers for 10 minutes (single-use).
	StateTTL = 10 * time.Minute
)

// Config holds strictly the 4 configurable OIDC parameters plus registration policy.
// All OIDC endpoints are auto-discovered from ${Issuer}/.well-known/openid-configuration.
type Config struct {
	Issuer                   string `json:"oauth_issuer"`
	ClientID                 string `json:"oauth_client_id"`
	ClientSecret             string `json:"oauth_client_secret,omitempty"`
	RedirectURI              string `json:"oauth_redirect_uri"`
	AllowNewUserRegistration bool   `json:"allow_new_user_registration"`
}

// PublicConfig exposes non-sensitive OIDC configuration to the browser/admin UI.
type PublicConfig struct {
	Enabled                  bool   `json:"enabled"`
	Provider                 string `json:"provider"`
	Issuer                   string `json:"oauth_issuer"`
	ClientID                 string `json:"oauth_client_id"`
	HasClientSecret          bool   `json:"has_client_secret"`
	RedirectURI              string `json:"oauth_redirect_uri"`
	AllowNewUserRegistration bool   `json:"allow_new_user_registration"`
	DiscoveryURL             string `json:"discovery_url"`
	DiscoveryCached          bool   `json:"discovery_cached"`
	EndSessionEndpoint       string `json:"end_session_endpoint,omitempty"`
}

// DiscoveryDocument represents the standard OIDC 1.0 discovery payload.
type DiscoveryDocument struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	UserinfoEndpoint      string `json:"userinfo_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	EndSessionEndpoint    string `json:"end_session_endpoint"`
}

// TokenResponse represents the OAuth 2.0 / OIDC token endpoint response.
type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	IDToken      string `json:"id_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

// Profile is the verified OIDC identity extracted from id_token and/or userinfo.
type Profile struct {
	Provider      string `json:"provider"`
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	Username      string `json:"username"`
	IDToken       string `json:"id_token,omitempty"`
}

// StatePayload is stored in the server-side cache keyed by CSRF state (single-use, 10m TTL).
type StatePayload struct {
	NonceHash    string `json:"nonce_hash"`
	OIDCNonce    string `json:"oidc_nonce"`
	CodeVerifier string `json:"code_verifier"`
	ReturnTo     string `json:"return_to"`
	CreatedAt    int64  `json:"created_at"`
}

// PendingLinkPayload stores a verified first-time OIDC profile for bind/register completion.
type PendingLinkPayload struct {
	Profile   Profile `json:"profile"`
	ReturnTo  string  `json:"return_to"`
	CreatedAt int64   `json:"created_at"`
}

// IdentityRecord maps to user_oauth_identities(id, user_id, provider, provider_sub, email, linked_at).
type IdentityRecord struct {
	ID          int64  `json:"id"`
	UserID      int64  `json:"user_id"`
	Provider    string `json:"provider"`
	ProviderSub string `json:"provider_sub"`
	Email       string `json:"email"`
	LinkedAt    string `json:"linked_at"`
}

// PKCEPair holds a generated S256 verifier and challenge.
type PKCEPair struct {
	Verifier  string
	Challenge string
}

type jwksDoc struct {
	Keys []jwkKey `json:"keys"`
}

type jwkKey struct {
	Kty string `json:"kty"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// Client handles OIDC auto-discovery, PKCE S256 authorization, RS256 ID token verification, and SLO.
type Client struct {
	mu           sync.RWMutex
	httpClient   *http.Client
	cfg          Config
	discovery    *DiscoveryDocument
	discoveryAt  time.Time
	discoveryTTL time.Duration
	jwksKeys     map[string]*rsa.PublicKey
	jwksAt       time.Time
	jwksTTL      time.Duration
}

// NewClient constructs an OIDC client initialized with the provided 4-param config.
func NewClient(cfg Config) *Client {
	cfg.Issuer = strings.TrimRight(strings.TrimSpace(cfg.Issuer), "/")
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.ClientSecret = strings.TrimSpace(cfg.ClientSecret)
	cfg.RedirectURI = strings.TrimSpace(cfg.RedirectURI)
	return &Client{
		httpClient:   &http.Client{Timeout: 10 * time.Second},
		cfg:          cfg,
		discoveryTTL: DefaultDiscoveryTTL,
		jwksTTL:      DefaultJWKSTTL,
		jwksKeys:     make(map[string]*rsa.PublicKey),
	}
}

// UpdateConfig hot-reloads the 4 OIDC parameters and invalidates discovery/JWKS caches if issuer changed.
func (c *Client) UpdateConfig(cfg Config) {
	cfg.Issuer = strings.TrimRight(strings.TrimSpace(cfg.Issuer), "/")
	cfg.ClientID = strings.TrimSpace(cfg.ClientID)
	cfg.ClientSecret = strings.TrimSpace(cfg.ClientSecret)
	cfg.RedirectURI = strings.TrimSpace(cfg.RedirectURI)
	c.mu.Lock()
	issuerChanged := c.cfg.Issuer != cfg.Issuer
	c.cfg = cfg
	if issuerChanged {
		c.discovery = nil
		c.discoveryAt = time.Time{}
		c.jwksKeys = make(map[string]*rsa.PublicKey)
		c.jwksAt = time.Time{}
	}
	c.mu.Unlock()
}

// Config returns a copy of the active config (server-side only).
func (c *Client) Config() Config {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cfg
}

// IsEnabled returns true when issuer, client_id, and redirect_uri are configured.
func (c *Client) IsEnabled() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cfg.Issuer != "" && c.cfg.ClientID != "" && c.cfg.RedirectURI != ""
}

// PublicConfig returns a safe, secret-redacted representation for API/UI responses.
func (c *Client) PublicConfig() PublicConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	discoveryURL := ""
	if c.cfg.Issuer != "" {
		discoveryURL = c.cfg.Issuer + "/.well-known/openid-configuration"
	}
	endSession := ""
	if c.discovery != nil {
		endSession = c.discovery.EndSessionEndpoint
	}
	return PublicConfig{
		Enabled:                  c.cfg.Issuer != "" && c.cfg.ClientID != "" && c.cfg.RedirectURI != "",
		Provider:                 ProviderWimotek,
		Issuer:                   c.cfg.Issuer,
		ClientID:                 c.cfg.ClientID,
		HasClientSecret:          c.cfg.ClientSecret != "",
		RedirectURI:              c.cfg.RedirectURI,
		AllowNewUserRegistration: c.cfg.AllowNewUserRegistration,
		DiscoveryURL:             discoveryURL,
		DiscoveryCached:          c.discovery != nil && time.Since(c.discoveryAt) < c.discoveryTTL,
		EndSessionEndpoint:       endSession,
	}
}

// Discover fetches and caches ${OAUTH_ISSUER}/.well-known/openid-configuration.
func (c *Client) Discover(ctx context.Context) (*DiscoveryDocument, error) {
	c.mu.RLock()
	issuer := c.cfg.Issuer
	cached := c.discovery
	cachedAt := c.discoveryAt
	ttl := c.discoveryTTL
	c.mu.RUnlock()

	if issuer == "" {
		return nil, errors.New("OAUTH_ISSUER is not configured")
	}
	if cached != nil && time.Since(cachedAt) < ttl {
		return cached, nil
	}

	u, err := url.Parse(issuer)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("invalid OAUTH_ISSUER scheme: %s", issuer)
	}

	discoveryURL := issuer + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discoveryURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if cached != nil {
			return cached, nil
		}
		return nil, fmt.Errorf("OIDC discovery failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		if cached != nil {
			return cached, nil
		}
		return nil, fmt.Errorf("OIDC discovery returned HTTP %d", resp.StatusCode)
	}

	var doc DiscoveryDocument
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&doc); err != nil {
		return nil, fmt.Errorf("OIDC discovery JSON parse error: %w", err)
	}
	if doc.AuthorizationEndpoint == "" || doc.TokenEndpoint == "" {
		return nil, errors.New("OIDC discovery missing authorization_endpoint or token_endpoint")
	}

	c.mu.Lock()
	c.discovery = &doc
	c.discoveryAt = time.Now()
	c.mu.Unlock()
	return &doc, nil
}

// TestDiscovery forces a fresh (non-cached) fetch of ${OAUTH_ISSUER}/.well-known/openid-configuration
// and validates that the provider returns usable OIDC endpoints.
func (c *Client) TestDiscovery(ctx context.Context) (*DiscoveryDocument, int64, error) {
	c.mu.RLock()
	issuer := c.cfg.Issuer
	c.mu.RUnlock()

	if issuer == "" {
		return nil, 0, errors.New("OAUTH_ISSUER 未配置")
	}
	u, err := url.Parse(issuer)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, 0, fmt.Errorf("OAUTH_ISSUER 格式无效: %s", issuer)
	}

	discoveryURL := issuer + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discoveryURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")

	start := time.Now()
	resp, err := c.httpClient.Do(req)
	latencyMs := time.Since(start).Milliseconds()
	if err != nil {
		return nil, latencyMs, fmt.Errorf("无法连接 OIDC 发现端点: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, latencyMs, fmt.Errorf("OIDC 发现端点返回 HTTP %d", resp.StatusCode)
	}

	var doc DiscoveryDocument
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&doc); err != nil {
		return nil, latencyMs, fmt.Errorf("OIDC 发现文档 JSON 解析失败: %w", err)
	}
	if doc.AuthorizationEndpoint == "" || doc.TokenEndpoint == "" {
		return nil, latencyMs, errors.New("OIDC 发现文档缺少 authorization_endpoint 或 token_endpoint")
	}
	return &doc, latencyMs, nil
}

// BuildAuthorizationURL constructs the PKCE S256 OIDC authorization redirect URL.
func (c *Client) BuildAuthorizationURL(ctx context.Context, state, oidcNonce, codeChallenge, prompt string, maxAgeZero bool) (string, error) {
	doc, err := c.Discover(ctx)
	if err != nil {
		return "", err
	}
	cfg := c.Config()
	if cfg.ClientID == "" || cfg.RedirectURI == "" {
		return "", errors.New("OAUTH_CLIENT_ID and OAUTH_REDIRECT_URI must be configured")
	}

	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", cfg.ClientID)
	q.Set("redirect_uri", cfg.RedirectURI)
	q.Set("scope", "openid profile email")
	q.Set("state", state)
	q.Set("nonce", oidcNonce)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	if prompt = strings.TrimSpace(prompt); prompt != "" {
		q.Set("prompt", prompt)
	}
	if maxAgeZero {
		q.Set("max_age", "0")
	}

	sep := "?"
	if strings.Contains(doc.AuthorizationEndpoint, "?") {
		sep = "&"
	}
	return doc.AuthorizationEndpoint + sep + q.Encode(), nil
}

// ExchangeCode exchanges an authorization code + PKCE verifier for tokens.
func (c *Client) ExchangeCode(ctx context.Context, code, codeVerifier string) (*TokenResponse, error) {
	doc, err := c.Discover(ctx)
	if err != nil {
		return nil, err
	}
	cfg := c.Config()
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", cfg.RedirectURI)
	form.Set("client_id", cfg.ClientID)
	if cfg.ClientSecret != "" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	if codeVerifier != "" {
		form.Set("code_verifier", codeVerifier)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, doc.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("token exchange failed: %w", err)
	}
	defer resp.Body.Close()

	var tr TokenResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&tr); err != nil {
		return nil, fmt.Errorf("invalid token response (HTTP %d): %w", resp.StatusCode, err)
	}
	if resp.StatusCode >= 400 || tr.Error != "" {
		msg := tr.ErrorDesc
		if msg == "" {
			msg = tr.Error
		}
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("OIDC token error: %s", msg)
	}
	return &tr, nil
}

// VerifyAndExtractProfile validates the RS256 ID token against JWKS and enriches from userinfo if needed.
func (c *Client) VerifyAndExtractProfile(ctx context.Context, tr *TokenResponse, expectedNonce string) (*Profile, error) {
	if tr == nil {
		return nil, errors.New("empty token response")
	}
	doc, err := c.Discover(ctx)
	if err != nil {
		return nil, err
	}

	profile := &Profile{
		Provider: ProviderWimotek,
		IDToken:  tr.IDToken,
	}

	if tr.IDToken != "" {
		claims, err := c.VerifyIDToken(ctx, tr.IDToken, doc, expectedNonce)
		if err != nil {
			return nil, fmt.Errorf("id_token verification failed: %w", err)
		}
		profile.Sub, _ = claims["sub"].(string)
		profile.Email, _ = claims["email"].(string)
		if ev, ok := claims["email_verified"].(bool); ok {
			profile.EmailVerified = ev
		}
		profile.Name, _ = claims["name"].(string)
		profile.Username, _ = claims["preferred_username"].(string)
	}

	// Enrich missing fields from userinfo endpoint when access_token is present
	if tr.AccessToken != "" && doc.UserinfoEndpoint != "" && (profile.Sub == "" || profile.Email == "") {
		ui, err := c.fetchUserInfo(ctx, doc.UserinfoEndpoint, tr.AccessToken)
		if err == nil {
			if profile.Sub == "" {
				profile.Sub, _ = ui["sub"].(string)
			}
			if profile.Email == "" {
				profile.Email, _ = ui["email"].(string)
			}
			if !profile.EmailVerified {
				if ev, ok := ui["email_verified"].(bool); ok {
					profile.EmailVerified = ev
				}
			}
			if profile.Name == "" {
				profile.Name, _ = ui["name"].(string)
			}
			if profile.Username == "" {
				profile.Username, _ = ui["preferred_username"].(string)
			}
		}
	}

	profile.Email = strings.ToLower(strings.TrimSpace(profile.Email))
	if profile.Sub == "" {
		return nil, errors.New("OIDC profile missing required sub claim")
	}
	if profile.Username == "" {
		if profile.Name != "" {
			profile.Username = profile.Name
		} else if profile.Email != "" {
			local, _, _ := strings.Cut(profile.Email, "@")
			profile.Username = local
		}
	}
	return profile, nil
}

func (c *Client) fetchUserInfo(ctx context.Context, endpoint, accessToken string) (map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("userinfo HTTP %d", resp.StatusCode)
	}
	var out map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// VerifyIDToken verifies an RS256 OIDC id_token signature, issuer, audience, expiry, and nonce.
func (c *Client) VerifyIDToken(ctx context.Context, idToken string, doc *DiscoveryDocument, expectedNonce string) (map[string]any, error) {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return nil, errors.New("malformed JWT")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("invalid JWT header: %w", err)
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return nil, err
	}
	if hdr.Alg != "RS256" {
		return nil, fmt.Errorf("unsupported id_token alg: %s (expected RS256)", hdr.Alg)
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("invalid JWT payload: %w", err)
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("invalid JWT signature: %w", err)
	}

	key, err := c.lookupRSAPublicKey(ctx, doc.JWKSURI, hdr.Kid)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sigBytes); err != nil {
		return nil, errors.New("RS256 signature verification failed")
	}

	var claims map[string]any
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, err
	}

	cfg := c.Config()
	if iss, _ := claims["iss"].(string); iss != "" && doc.Issuer != "" {
		if strings.TrimRight(iss, "/") != strings.TrimRight(doc.Issuer, "/") {
			return nil, fmt.Errorf("issuer mismatch: got %s", iss)
		}
	}
	if !audienceMatches(claims["aud"], cfg.ClientID) {
		return nil, errors.New("audience mismatch")
	}
	if expF, ok := claims["exp"].(float64); ok {
		if time.Now().Unix() > int64(expF)+60 {
			return nil, errors.New("id_token expired")
		}
	}
	if expectedNonce != "" {
		nonce, _ := claims["nonce"].(string)
		if subtle.ConstantTimeCompare([]byte(nonce), []byte(expectedNonce)) != 1 {
			return nil, errors.New("nonce mismatch")
		}
	}
	return claims, nil
}

func audienceMatches(aud any, clientID string) bool {
	if clientID == "" {
		return true
	}
	switch v := aud.(type) {
	case string:
		return v == clientID
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && s == clientID {
				return true
			}
		}
	}
	return false
}

func (c *Client) lookupRSAPublicKey(ctx context.Context, jwksURI, kid string) (*rsa.PublicKey, error) {
	if jwksURI == "" {
		return nil, errors.New("OIDC discovery missing jwks_uri")
	}
	c.mu.RLock()
	fresh := len(c.jwksKeys) > 0 && time.Since(c.jwksAt) < c.jwksTTL
	existing := c.jwksKeys[kid]
	if existing == nil && kid == "" && len(c.jwksKeys) == 1 {
		for _, k := range c.jwksKeys {
			existing = k
			break
		}
	}
	c.mu.RUnlock()
	if fresh && existing != nil {
		return existing, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURI, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("JWKS fetch failed: %w", err)
	}
	defer resp.Body.Close()

	var doc jwksDoc
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&doc); err != nil {
		return nil, fmt.Errorf("JWKS parse error: %w", err)
	}
	keys := make(map[string]*rsa.PublicKey)
	for _, k := range doc.Keys {
		if k.Kty != "RSA" || k.N == "" || k.E == "" {
			continue
		}
		pub, err := parseRSAPublicKey(k.N, k.E)
		if err != nil {
			continue
		}
		id := k.Kid
		if id == "" {
			id = "default"
		}
		keys[id] = pub
	}

	c.mu.Lock()
	c.jwksKeys = keys
	c.jwksAt = time.Now()
	c.mu.Unlock()

	if kid != "" {
		if pub, ok := keys[kid]; ok {
			return pub, nil
		}
		return nil, fmt.Errorf("JWKS key id %q not found", kid)
	}
	for _, pub := range keys {
		return pub, nil
	}
	return nil, errors.New("JWKS contains no RSA public keys")
}

func parseRSAPublicKey(nB64, eB64 string) (*rsa.PublicKey, error) {
	nb, err := base64.RawURLEncoding.DecodeString(nB64)
	if err != nil {
		return nil, err
	}
	eb, err := base64.RawURLEncoding.DecodeString(eB64)
	if err != nil {
		return nil, err
	}
	e := 0
	for _, b := range eb {
		e = (e << 8) | int(b)
	}
	if e <= 0 {
		return nil, errors.New("invalid RSA exponent")
	}
	return &rsa.PublicKey{
		N: new(big.Int).SetBytes(nb),
		E: e,
	}, nil
}

// BuildEndSessionURL builds the IdP Single Logout (SLO) redirect URL with same-origin safety.
func (c *Client) BuildEndSessionURL(ctx context.Context, postLogoutRedirectURI, idTokenHint string) string {
	doc, err := c.Discover(ctx)
	if err != nil || doc == nil || doc.EndSessionEndpoint == "" {
		return ""
	}
	q := url.Values{}
	if postLogoutRedirectURI != "" && isSameOriginRedirect(postLogoutRedirectURI, c.Config().RedirectURI) {
		q.Set("post_logout_redirect_uri", postLogoutRedirectURI)
	}
	if idTokenHint != "" {
		q.Set("id_token_hint", idTokenHint)
	}
	if encoded := q.Encode(); encoded != "" {
		sep := "?"
		if strings.Contains(doc.EndSessionEndpoint, "?") {
			sep = "&"
		}
		return doc.EndSessionEndpoint + sep + encoded
	}
	return doc.EndSessionEndpoint
}

func isSameOriginRedirect(candidate, registeredRedirect string) bool {
	cu, err1 := url.Parse(candidate)
	ru, err2 := url.Parse(registeredRedirect)
	if err1 != nil || err2 != nil || cu.Host == "" || ru.Host == "" {
		return false
	}
	return strings.EqualFold(cu.Scheme, ru.Scheme) && strings.EqualFold(cu.Host, ru.Host)
}

// GenerateRandomToken generates a URL-safe cryptographic random string.
func GenerateRandomToken(numBytes int) string {
	if numBytes <= 0 {
		numBytes = 32
	}
	b := make([]byte, numBytes)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// GeneratePKCE creates a PKCE S256 verifier and challenge pair.
func GeneratePKCE() PKCEPair {
	verifier := GenerateRandomToken(32)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	return PKCEPair{Verifier: verifier, Challenge: challenge}
}

// HashSHA256Hex returns the lowercase hex SHA-256 hash of input (for binding browser nonce cookie to state).
func HashSHA256Hex(v string) string {
	sum := sha256.Sum256([]byte(v))
	return fmt.Sprintf("%x", sum[:])
}

// VerifyNonceHash compares a cookie nonce value against a stored SHA-256 hex digest in constant time.
func VerifyNonceHash(cookieNonce, expectedHash string) bool {
	if cookieNonce == "" || expectedHash == "" {
		return false
	}
	actual := HashSHA256Hex(cookieNonce)
	return subtle.ConstantTimeCompare([]byte(actual), []byte(expectedHash)) == 1
}

// SanitizeReturnTo enforces relative returnTo paths (must start with '/' and not '//').
func SanitizeReturnTo(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.Contains(s, "\\") {
		return "/"
	}
	if strings.ContainsAny(s, "\r\n\t") {
		return "/"
	}
	return s
}

// SetNoStoreHeaders prevents browsers, proxies, and CDNs from caching OAuth auth paths.
func SetNoStoreHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, private")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
}
