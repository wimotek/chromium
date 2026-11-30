package wimotekoauth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Client is a zero-dependency OAuth 2.0 + OIDC PKCE (S256) client compatible with
// github.com/wimotek/oauth/sdk/go (offline single-file equivalent).
type Client struct {
	Issuer                string
	ClientID              string
	ClientSecret          string
	RedirectURI           string
	Scopes                []string
	AuthorizationEndpoint string
	TokenEndpoint         string
	UserinfoEndpoint      string
	EndSessionEndpoint    string
	HTTPClient            *http.Client

	mu        sync.RWMutex
	discovery *oidcEndpoints
}

// CallbackResult contains the exchanged OAuth tokens and normalized OIDC user claims.
type CallbackResult struct {
	AccessToken string         `json:"access_token"`
	IDToken     string         `json:"id_token,omitempty"`
	TokenType   string         `json:"token_type,omitempty"`
	ExpiresIn   int            `json:"expires_in,omitempty"`
	Scope       string         `json:"scope,omitempty"`
	User        map[string]any `json:"user"`
}

type oidcEndpoints struct {
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	UserinfoEndpoint      string `json:"userinfo_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	EndSessionEndpoint    string `json:"end_session_endpoint"`
}

// NormalizeIssuer trims whitespace and trailing slashes and validates http/https scheme.
func NormalizeIssuer(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", errors.New("oauth issuer is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", errors.New("oauth issuer must be a valid http(s) URL")
	}
	return u.Scheme + "://" + u.Host + strings.TrimRight(u.Path, "/"), nil
}

// ComputeCodeChallengeS256 returns BASE64URL-ENCODE(SHA256(verifier)) per RFC 7636.
func ComputeCodeChallengeS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func randomURLToken(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func (c *Client) resolveEndpoints(ctx context.Context) oidcEndpoints {
	issuer, err := NormalizeIssuer(c.Issuer)
	if err != nil {
		issuer = strings.TrimRight(strings.TrimSpace(c.Issuer), "/")
	}
	fallback := oidcEndpoints{
		AuthorizationEndpoint: issuer + "/oauth/authorize",
		TokenEndpoint:         issuer + "/oauth/token",
		UserinfoEndpoint:      issuer + "/oauth/userinfo",
		JWKSURI:               issuer + "/.well-known/jwks.json",
		EndSessionEndpoint:    issuer + "/oauth/logout",
	}
	// If server-to-server endpoints are explicitly overridden (e.g. internal Docker network URLs),
	// skip remote discovery on the public issuer to avoid container DNS lookup delays or failures.
	if c.TokenEndpoint != "" && c.UserinfoEndpoint != "" {
		return c.applyOverrides(fallback)
	}

	c.mu.RLock()
	cached := c.discovery
	c.mu.RUnlock()
	if cached != nil {
		return c.applyOverrides(*cached)
	}

	discCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(discCtx, http.MethodGet, issuer+"/.well-known/openid-configuration", nil)
	if err == nil {
		req.Header.Set("Accept", "application/json")
		resp, doErr := c.httpClient().Do(req)
		if doErr == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK && strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
				var doc oidcEndpoints
				if decErr := json.NewDecoder(io.LimitReader(resp.Body, 32*1024)).Decode(&doc); decErr == nil {
					if doc.AuthorizationEndpoint != "" {
						fallback.AuthorizationEndpoint = doc.AuthorizationEndpoint
					}
					if doc.TokenEndpoint != "" {
						fallback.TokenEndpoint = doc.TokenEndpoint
					}
					if doc.UserinfoEndpoint != "" {
						fallback.UserinfoEndpoint = doc.UserinfoEndpoint
					}
					if doc.JWKSURI != "" {
						fallback.JWKSURI = doc.JWKSURI
					}
					if doc.EndSessionEndpoint != "" {
						fallback.EndSessionEndpoint = doc.EndSessionEndpoint
					}
				}
			}
		}
	}

	c.mu.Lock()
	c.discovery = &fallback
	c.mu.Unlock()
	return c.applyOverrides(fallback)
}

func (c *Client) applyOverrides(ep oidcEndpoints) oidcEndpoints {
	if c.AuthorizationEndpoint != "" {
		ep.AuthorizationEndpoint = c.AuthorizationEndpoint
	}
	if c.TokenEndpoint != "" {
		ep.TokenEndpoint = c.TokenEndpoint
	}
	if c.UserinfoEndpoint != "" {
		ep.UserinfoEndpoint = c.UserinfoEndpoint
	}
	if c.EndSessionEndpoint != "" {
		ep.EndSessionEndpoint = c.EndSessionEndpoint
	}
	return ep
}

// BuildLogoutURL constructs the OIDC RP-Initiated Logout URL for the provider.
func (c *Client) BuildLogoutURL(ctx context.Context, postLogoutRedirectURI string) string {
	ep := c.resolveEndpoints(ctx)
	base := ep.EndSessionEndpoint
	if base == "" {
		return postLogoutRedirectURI
	}
	q := url.Values{}
	if c.ClientID != "" {
		q.Set("client_id", c.ClientID)
	}
	if postLogoutRedirectURI != "" {
		q.Set("post_logout_redirect_uri", postLogoutRedirectURI)
	}
	if len(q) == 0 {
		return base
	}
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	return base + sep + q.Encode()
}

// BuildLoginURL generates a PKCE S256 authorization URL along with CSRF state and verifier.
func (c *Client) BuildLoginURL() (loginURL, state, verifier string) {
	return c.BuildLoginURLWithParams(context.Background(), "", "")
}

// BuildLoginURLWithParams generates a PKCE S256 authorization URL using optional caller-supplied state & verifier.
func (c *Client) BuildLoginURLWithParams(ctx context.Context, state, verifier string) (string, string, string) {
	if strings.TrimSpace(state) == "" {
		state = randomURLToken(24)
	}
	if strings.TrimSpace(verifier) == "" {
		verifier = randomURLToken(32)
	}
	ep := c.resolveEndpoints(ctx)
	scopes := c.Scopes
	if len(scopes) == 0 {
		scopes = []string{"openid", "profile", "email"}
	}
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", c.ClientID)
	q.Set("redirect_uri", c.RedirectURI)
	q.Set("scope", strings.Join(scopes, " "))
	q.Set("state", state)
	q.Set("code_challenge", ComputeCodeChallengeS256(verifier))
	q.Set("code_challenge_method", "S256")
	q.Set("prompt", "select_account")
	sep := "?"
	if strings.Contains(ep.AuthorizationEndpoint, "?") {
		sep = "&"
	}
	return ep.AuthorizationEndpoint + sep + q.Encode(), state, verifier
}

// HandleCallback verifies CSRF state (constant-time), exchanges code + PKCE verifier, and fetches userinfo.
func (c *Client) HandleCallback(ctx context.Context, code, state, expectedState, verifier string) (*CallbackResult, error) {
	if strings.TrimSpace(code) == "" {
		return nil, errors.New("missing authorization code")
	}
	if expectedState == "" || state == "" || subtle.ConstantTimeCompare([]byte(state), []byte(expectedState)) != 1 {
		return nil, errors.New("invalid or mismatched OAuth state")
	}
	if strings.TrimSpace(verifier) == "" {
		return nil, errors.New("missing PKCE code_verifier")
	}

	ep := c.resolveEndpoints(ctx)
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", c.RedirectURI)
	form.Set("client_id", c.ClientID)
	form.Set("code_verifier", verifier)
	if c.ClientSecret != "" {
		form.Set("client_secret", c.ClientSecret)
	}

	tokenReq, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	tokenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokenReq.Header.Set("Accept", "application/json")

	tokenResp, err := c.httpClient().Do(tokenReq)
	if err != nil {
		errText := err.Error()
		if strings.Contains(errText, "no such host") || strings.Contains(errText, "127.0.0.11") {
			return nil, fmt.Errorf("token exchange request failed: %w (hint: Docker container DNS could not resolve the OAuth hostname; configure dns/extra_hosts in docker-compose or set internal Token/Userinfo endpoints in OAuth / SSO settings)", err)
		}
		return nil, fmt.Errorf("token exchange request failed: %w", err)
	}
	defer tokenResp.Body.Close()

	var tokenData struct {
		AccessToken      string `json:"access_token"`
		IDToken          string `json:"id_token"`
		TokenType        string `json:"token_type"`
		ExpiresIn        int    `json:"expires_in"`
		Scope            string `json:"scope"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if err := json.NewDecoder(io.LimitReader(tokenResp.Body, 64*1024)).Decode(&tokenData); err != nil {
		return nil, fmt.Errorf("failed to parse token response: %w", err)
	}
	if tokenResp.StatusCode >= 400 || tokenData.AccessToken == "" {
		msg := tokenData.ErrorDescription
		if msg == "" {
			msg = tokenData.Error
		}
		if msg == "" {
			msg = fmt.Sprintf("token exchange HTTP %d", tokenResp.StatusCode)
		}
		return nil, errors.New(msg)
	}

	userClaims := map[string]any{}
	if tokenData.IDToken != "" {
		if claims := decodeJWTPayloadUnsafe(tokenData.IDToken); claims != nil {
			for k, v := range claims {
				userClaims[k] = v
			}
		}
	}

	if ep.UserinfoEndpoint != "" {
		uiReq, err := http.NewRequestWithContext(ctx, http.MethodGet, ep.UserinfoEndpoint, nil)
		if err == nil {
			uiReq.Header.Set("Authorization", "Bearer "+tokenData.AccessToken)
			uiReq.Header.Set("Accept", "application/json")
			if uiResp, uiErr := c.httpClient().Do(uiReq); uiErr == nil {
				defer uiResp.Body.Close()
				if uiResp.StatusCode == http.StatusOK {
					var fetched map[string]any
					if decErr := json.NewDecoder(io.LimitReader(uiResp.Body, 64*1024)).Decode(&fetched); decErr == nil {
						for k, v := range fetched {
							userClaims[k] = v
						}
					}
				}
			}
		}
	}

	return &CallbackResult{
		AccessToken: tokenData.AccessToken,
		IDToken:     tokenData.IDToken,
		TokenType:   tokenData.TokenType,
		ExpiresIn:   tokenData.ExpiresIn,
		Scope:       tokenData.Scope,
		User:        userClaims,
	}, nil
}

func decodeJWTPayloadUnsafe(jwt string) map[string]any {
	parts := strings.Split(jwt, ".")
	if len(parts) < 2 {
		return nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

// SanitizeReturnTo validates a relative in-app returnTo URL to prevent open redirects and auth loops.
func SanitizeReturnTo(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.HasPrefix(s, "/\\") {
		return "/"
	}
	if strings.ContainsAny(s, "\r\n\x00") {
		return "/"
	}
	pathOnly := s
	if idx := strings.IndexAny(pathOnly, "?#"); idx >= 0 {
		pathOnly = pathOnly[:idx]
	}
	lower := strings.ToLower(pathOnly)
	if lower == "/login" || lower == "/logout" || lower == "/logged-out" || lower == "/callback" || lower == "/auth/callback" || strings.HasPrefix(lower, "/oauth/") {
		return "/"
	}
	return s
}

// IsSameHostURL returns true when targetURL resolves to the same host as selfOrigin (preventing self-redirect loops).
func IsSameHostURL(targetURL, selfOrigin string) bool {
	t := strings.TrimSpace(targetURL)
	o := strings.TrimSpace(selfOrigin)
	if t == "" || o == "" {
		return false
	}
	tu, err1 := url.Parse(t)
	ou, err2 := url.Parse(o)
	if err1 != nil || err2 != nil || tu.Host == "" || ou.Host == "" {
		return false
	}
	return strings.EqualFold(tu.Host, ou.Host)
}

// VerifyWebhookSignature validates X-Wimotek-Signature-256 (HMAC-SHA256) in constant time.
func VerifyWebhookSignature(rawBody []byte, signatureHeader, secret string) bool {
	sec := strings.TrimSpace(secret)
	sig := strings.TrimSpace(signatureHeader)
	if strings.HasPrefix(strings.ToLower(sig), "sha256=") {
		sig = strings.TrimSpace(sig[7:])
	}
	if sec == "" || sig == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(sec))
	mac.Write(rawBody)
	expected := hex.EncodeToString(mac.Sum(nil))
	return subtle.ConstantTimeCompare([]byte(strings.ToLower(sig)), []byte(expected)) == 1
}

