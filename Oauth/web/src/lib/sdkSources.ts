export type SdkLang = 'python' | 'nodejs' | 'go' | 'java' | 'php';

export interface EmbeddedSdkSpec {
  id: SdkLang;
  label: string;
  fileName: string;
  path: string;
  dropInPath: string;
  packageHintEn: string;
  packageHintZh: string;
  source: string;
  lineCount: number;
}

const PYTHON_SDK_SOURCE = `"""Minimalist OIDC + PKCE (S256) SDK for wimotek/oauth (Python 3.9+ stdlib only)."""
from __future__ import annotations

import base64
import hashlib
import hmac
import json
import secrets
import urllib.parse
import urllib.request
from dataclasses import dataclass
from typing import Dict, Optional, Tuple


def _b64url(raw: bytes) -> str:
    return base64.urlsafe_b64encode(raw).rstrip(b"=").decode("ascii")


@dataclass
class WimotekOAuthClient:
    issuer: str
    client_id: str
    client_secret: str
    redirect_uri: str

    def build_login_url(
        self,
        scope: str = "openid profile email",
        prompt: Optional[str] = None,
        max_age: Optional[int] = None,
    ) -> Tuple[str, str, str]:
        """Returns (authorization_url, state, code_verifier). Pass prompt='login' to force re-authentication."""
        state = _b64url(secrets.token_bytes(16))
        verifier = _b64url(secrets.token_bytes(32))
        challenge = _b64url(hashlib.sha256(verifier.encode("ascii")).digest())

        query: Dict[str, str] = {
            "response_type": "code",
            "client_id": self.client_id,
            "redirect_uri": self.redirect_uri,
            "scope": scope,
            "state": state,
            "code_challenge": challenge,
            "code_challenge_method": "S256",
        }
        if prompt:
            query["prompt"] = prompt
        if max_age is not None:
            query["max_age"] = str(max_age)
        params = urllib.parse.urlencode(query)
        return f"{self.issuer.rstrip('/')}/oauth/authorize?{params}", state, verifier

    def build_logout_url(self, post_logout_redirect_uri: Optional[str] = None) -> str:
        """Builds the OIDC end_session_endpoint URL to clear the IdP session and redirect back."""
        base = f"{self.issuer.rstrip('/')}/oauth/logout"
        if post_logout_redirect_uri and post_logout_redirect_uri.strip():
            params = urllib.parse.urlencode({"post_logout_redirect_uri": post_logout_redirect_uri.strip()})
            return f"{base}?{params}"
        return base

    def handle_callback(self, code: str, received_state: str, expected_state: str, verifier: str) -> Dict:
        """Validates CSRF state, exchanges code with PKCE verifier, and fetches OIDC userinfo."""
        if not expected_state or not hmac.compare_digest(received_state, expected_state):
            raise ValueError("Invalid OAuth state parameter")

        token_body = urllib.parse.urlencode({
            "grant_type": "authorization_code",
            "code": code,
            "redirect_uri": self.redirect_uri,
            "client_id": self.client_id,
            "client_secret": self.client_secret,
            "code_verifier": verifier,
        }).encode("utf-8")

        token_req = urllib.request.Request(
            f"{self.issuer.rstrip('/')}/oauth/token",
            data=token_body,
            headers={"Content-Type": "application/x-www-form-urlencoded"},
        )
        with urllib.request.urlopen(token_req, timeout=10) as resp:
            tokens = json.loads(resp.read().decode("utf-8"))

        user_req = urllib.request.Request(
            f"{self.issuer.rstrip('/')}/oauth/userinfo",
            headers={"Authorization": f"Bearer {tokens['access_token']}"},
        )
        with urllib.request.urlopen(user_req, timeout=10) as resp:
            userinfo = json.loads(resp.read().decode("utf-8"))

        return {"tokens": tokens, "user": userinfo}`;

const NODEJS_SDK_SOURCE = `import crypto from 'node:crypto';

export interface WimotekOAuthConfig {
  issuer: string;
  clientId: string;
  clientSecret: string;
  redirectUri: string;
}

export interface AuthSessionOptions {
  scope?: string;
  /** Pass 'login' to force re-authentication (disables silent SSO auto-login) or 'none' for silent check */
  prompt?: 'login' | 'none' | string;
  /** Pass 0 to force fresh authentication */
  maxAge?: number;
}

const b64url = (buf: Buffer) =>
  buf.toString('base64').replace(/\\+/g, '-').replace(/\\//g, '_').replace(/=+$/, '');

export class WimotekOAuthClient {
  private readonly issuer: string;

  constructor(private readonly cfg: WimotekOAuthConfig) {
    this.issuer = cfg.issuer.replace(/\\/$/, '');
  }

  createAuthSession(scopeOrOptions: string | AuthSessionOptions = 'openid profile email') {
    const opts: AuthSessionOptions =
      typeof scopeOrOptions === 'string' ? { scope: scopeOrOptions } : scopeOrOptions;
    const scope = opts.scope || 'openid profile email';
    const state = b64url(crypto.randomBytes(16));
    const verifier = b64url(crypto.randomBytes(32));
    const challenge = b64url(crypto.createHash('sha256').update(verifier).digest());

    const url = new URL(\`\${this.issuer}/oauth/authorize\`);
    url.searchParams.set('response_type', 'code');
    url.searchParams.set('client_id', this.cfg.clientId);
    url.searchParams.set('redirect_uri', this.cfg.redirectUri);
    url.searchParams.set('scope', scope);
    url.searchParams.set('state', state);
    url.searchParams.set('code_challenge', challenge);
    url.searchParams.set('code_challenge_method', 'S256');
    if (opts.prompt) {
      url.searchParams.set('prompt', opts.prompt);
    }
    if (typeof opts.maxAge === 'number') {
      url.searchParams.set('max_age', String(opts.maxAge));
    }

    return { url: url.toString(), state, verifier };
  }

  /** Builds the IdP end_session_endpoint URL so logout clears the IdP session and redirects back. */
  createLogoutUrl(postLogoutRedirectUri?: string): string {
    const url = new URL(\`\${this.issuer}/oauth/logout\`);
    if (postLogoutRedirectUri && postLogoutRedirectUri.trim()) {
      url.searchParams.set('post_logout_redirect_uri', postLogoutRedirectUri.trim());
    }
    return url.toString();
  }

  async handleCallback(params: {
    code: string;
    state: string;
    expectedState: string;
    verifier: string;
  }) {
    const a = Buffer.from(params.state);
    const b = Buffer.from(params.expectedState);
    if (a.length !== b.length || !crypto.timingSafeEqual(a, b)) {
      throw new Error('OAuth state mismatch');
    }

    const tokenRes = await fetch(\`\${this.issuer}/oauth/token\`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
      body: new URLSearchParams({
        grant_type: 'authorization_code',
        code: params.code,
        redirect_uri: this.cfg.redirectUri,
        client_id: this.cfg.clientId,
        client_secret: this.cfg.clientSecret,
        code_verifier: params.verifier,
      }),
    });
    const tokens = await tokenRes.json();

    const userRes = await fetch(\`\${this.issuer}/oauth/userinfo\`, {
      headers: { Authorization: \`Bearer \${tokens.access_token}\` },
    });
    const user = await userRes.json();
    return { tokens, user };
  }
}`;

const GO_SDK_SOURCE = `package wimotekoauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

type Client struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURI  string
}

type LoginOptions struct {
	Scope  string // Defaults to "openid profile email"
	Prompt string // Optional: "login" forces re-authentication (prevents silent SSO), "none" checks silently
	MaxAge string // Optional: "0" forces fresh authentication
}

type AuthResult struct {
	AccessToken string         \`json:"access_token"\`
	IDToken     string         \`json:"id_token"\`
	User        map[string]any \`json:"user"\`
}

func randomURLSafe(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (c *Client) BuildLoginURL() (authURL, state, verifier string) {
	return c.BuildLoginURLWithOptions(LoginOptions{})
}

func (c *Client) BuildLoginURLWithOptions(opts LoginOptions) (authURL, state, verifier string) {
	state = randomURLSafe(16)
	verifier = randomURLSafe(32)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	scope := strings.TrimSpace(opts.Scope)
	if scope == "" {
		scope = "openid profile email"
	}

	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {c.ClientID},
		"redirect_uri":          {c.RedirectURI},
		"scope":                 {scope},
		"state":                 {state},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	if prompt := strings.TrimSpace(opts.Prompt); prompt != "" {
		q.Set("prompt", prompt)
	}
	if maxAge := strings.TrimSpace(opts.MaxAge); maxAge != "" {
		q.Set("max_age", maxAge)
	}
	return strings.TrimRight(c.Issuer, "/") + "/oauth/authorize?" + q.Encode(), state, verifier
}

// BuildLogoutURL builds the OIDC end_session_endpoint URL so logging out of your app
// also clears the IdP browser session cookie and redirects back to postLogoutRedirectURI.
func (c *Client) BuildLogoutURL(postLogoutRedirectURI string) string {
	base := strings.TrimRight(c.Issuer, "/") + "/oauth/logout"
	if target := strings.TrimSpace(postLogoutRedirectURI); target != "" {
		q := url.Values{"post_logout_redirect_uri": {target}}
		return base + "?" + q.Encode()
	}
	return base
}

func (c *Client) HandleCallback(ctx context.Context, code, state, expectedState, verifier string) (*AuthResult, error) {
	if subtle.ConstantTimeCompare([]byte(state), []byte(expectedState)) != 1 {
		return nil, errors.New("invalid OAuth state")
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {c.RedirectURI},
		"client_id":     {c.ClientID},
		"client_secret": {c.ClientSecret},
		"code_verifier": {verifier},
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.Issuer, "/")+"/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var tok struct {
		AccessToken string \`json:"access_token"\`
		IDToken     string \`json:"id_token"\`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tok); err != nil {
		return nil, err
	}

	uReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.Issuer, "/")+"/oauth/userinfo", nil)
	uReq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	uResp, err := http.DefaultClient.Do(uReq)
	if err != nil {
		return nil, err
	}
	defer uResp.Body.Close()

	var user map[string]any
	_ = json.NewDecoder(uResp.Body).Decode(&user)
	return &AuthResult{AccessToken: tok.AccessToken, IDToken: tok.IDToken, User: user}, nil
}`;

const JAVA_SDK_SOURCE = `package com.wimotek.oauth;

import java.net.URI;
import java.net.URLEncoder;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.SecureRandom;
import java.util.Base64;

public class WimotekOAuthClient {
    private final String issuer, clientId, clientSecret, redirectUri;
    private final HttpClient http = HttpClient.newHttpClient();

    public record AuthSession(String authUrl, String state, String codeVerifier) {}

    public WimotekOAuthClient(String issuer, String clientId, String clientSecret, String redirectUri) {
        this.issuer = issuer.replaceAll("/+$", "");
        this.clientId = clientId;
        this.clientSecret = clientSecret;
        this.redirectUri = redirectUri;
    }

    public AuthSession createAuthSession() throws Exception {
        return createAuthSession("openid profile email", null);
    }

    /** Pass prompt="login" to force re-authentication (disables silent SSO auto-login). */
    public AuthSession createAuthSession(String scope, String prompt) throws Exception {
        String state = randomUrlSafe(16);
        String verifier = randomUrlSafe(32);
        byte[] digest = MessageDigest.getInstance("SHA-256").digest(verifier.getBytes(StandardCharsets.US_ASCII));
        String challenge = Base64.getUrlEncoder().withoutPadding().encodeToString(digest);
        String resolvedScope = (scope == null || scope.isBlank()) ? "openid profile email" : scope;

        String url = issuer + "/oauth/authorize?response_type=code"
                + "&client_id=" + enc(clientId)
                + "&redirect_uri=" + enc(redirectUri)
                + "&scope=" + enc(resolvedScope)
                + "&state=" + enc(state)
                + "&code_challenge=" + enc(challenge)
                + "&code_challenge_method=S256";
        if (prompt != null && !prompt.isBlank()) {
            url += "&prompt=" + enc(prompt.trim());
        }
        return new AuthSession(url, state, verifier);
    }

    /** Builds the OIDC end_session_endpoint URL so logout clears the IdP session and redirects back. */
    public String buildLogoutUrl(String postLogoutRedirectUri) {
        String base = issuer + "/oauth/logout";
        if (postLogoutRedirectUri != null && !postLogoutRedirectUri.isBlank()) {
            return base + "?post_logout_redirect_uri=" + enc(postLogoutRedirectUri.trim());
        }
        return base;
    }

    public String exchangeCodeForUserInfo(String code, String state, String expectedState, String verifier) throws Exception {
        if (!MessageDigest.isEqual(state.getBytes(), expectedState.getBytes())) {
            throw new SecurityException("OAuth state mismatch");
        }
        String form = "grant_type=authorization_code&code=" + enc(code)
                + "&redirect_uri=" + enc(redirectUri)
                + "&client_id=" + enc(clientId)
                + "&client_secret=" + enc(clientSecret)
                + "&code_verifier=" + enc(verifier);

        HttpRequest tokenReq = HttpRequest.newBuilder(URI.create(issuer + "/oauth/token"))
                .header("Content-Type", "application/x-www-form-urlencoded")
                .POST(HttpRequest.BodyPublishers.ofString(form))
                .build();
        String tokenJson = http.send(tokenReq, HttpResponse.BodyHandlers.ofString()).body();
        String accessToken = tokenJson.replaceAll(".*\\"access_token\\"\\\\s*:\\\\s*\\"([^\\"]+)\\".*", "$1");

        HttpRequest userReq = HttpRequest.newBuilder(URI.create(issuer + "/oauth/userinfo"))
                .header("Authorization", "Bearer " + accessToken)
                .GET().build();
        return http.send(userReq, HttpResponse.BodyHandlers.ofString()).body();
    }

    private static String randomUrlSafe(int n) {
        byte[] b = new byte[n];
        new SecureRandom().nextBytes(b);
        return Base64.getUrlEncoder().withoutPadding().encodeToString(b);
    }

    private static String enc(String v) { return URLEncoder.encode(v, StandardCharsets.UTF_8); }
}`;

const PHP_SDK_SOURCE = `<?php
declare(strict_types=1);

final class WimotekOAuthClient
{
    public function __construct(
        private readonly string $issuer,
        private readonly string $clientId,
        private readonly string $clientSecret,
        private readonly string $redirectUri,
    ) {}

    /** Pass $prompt = 'login' to force re-authentication and bypass silent SSO. */
    public function createAuthSession(
        string $scope = 'openid profile email',
        ?string $prompt = null,
        ?int $maxAge = null,
    ): array {
        $state = $this->b64url(random_bytes(16));
        $verifier = $this->b64url(random_bytes(32));
        $challenge = $this->b64url(hash('sha256', $verifier, true));

        $params = [
            'response_type' => 'code',
            'client_id' => $this->clientId,
            'redirect_uri' => $this->redirectUri,
            'scope' => $scope,
            'state' => $state,
            'code_challenge' => $challenge,
            'code_challenge_method' => 'S256',
        ];
        if ($prompt !== null && trim($prompt) !== '') {
            $params['prompt'] = trim($prompt);
        }
        if ($maxAge !== null) {
            $params['max_age'] = (string) $maxAge;
        }
        $query = http_build_query($params);

        return [
            'url' => rtrim($this->issuer, '/') . '/oauth/authorize?' . $query,
            'state' => $state,
            'verifier' => $verifier,
        ];
    }

    /** Builds the OIDC end_session_endpoint URL so logout clears the IdP session and redirects back. */
    public function buildLogoutUrl(?string $postLogoutRedirectUri = null): string
    {
        $base = rtrim($this->issuer, '/') . '/oauth/logout';
        if ($postLogoutRedirectUri !== null && trim($postLogoutRedirectUri) !== '') {
            return $base . '?' . http_build_query(['post_logout_redirect_uri' => trim($postLogoutRedirectUri)]);
        }
        return $base;
    }

    public function handleCallback(string $code, string $state, string $expectedState, string $verifier): array
    {
        if (!hash_equals($expectedState, $state)) {
            throw new RuntimeException('Invalid OAuth state');
        }

        $ctx = stream_context_create(['http' => [
            'method' => 'POST',
            'header' => "Content-Type: application/x-www-form-urlencoded\\r\\n",
            'content' => http_build_query([
                'grant_type' => 'authorization_code',
                'code' => $code,
                'redirect_uri' => $this->redirectUri,
                'client_id' => $this->clientId,
                'client_secret' => $this->clientSecret,
                'code_verifier' => $verifier,
            ]),
        ]]);
        $tokens = json_decode(file_get_contents(rtrim($this->issuer, '/') . '/oauth/token', false, $ctx), true);

        $uCtx = stream_context_create(['http' => [
            'method' => 'GET',
            'header' => "Authorization: Bearer {$tokens['access_token']}\\r\\n",
        ]]);
        $user = json_decode(file_get_contents(rtrim($this->issuer, '/') . '/oauth/userinfo', false, $uCtx), true);

        return ['tokens' => $tokens, 'user' => $user];
    }

    private function b64url(string $raw): string
    {
        return rtrim(strtr(base64_encode($raw), '+/', '-_'), '=');
    }
}`;

function countLines(src: string): number {
  return src.split('\n').length;
}

export const EMBEDDED_SDKS: Record<SdkLang, EmbeddedSdkSpec> = {
  python: {
    id: 'python',
    label: 'Python',
    fileName: 'wimotek_oauth.py',
    path: 'Oauth/sdk/python/wimotek_oauth.py',
    dropInPath: 'wimotek_oauth.py',
    packageHintEn: 'Drop-in single file (Python 3.9+ stdlib only, zero pip packages). Supports PKCE S256, prompt=login, and post_logout_redirect_uri.',
    packageHintZh: '零第三方依赖单文件封装（仅用 Python 3.9+ 标准库）。原生支持 PKCE S256、prompt=login 强制重登与 post_logout_redirect_uri 单点登出。',
    source: PYTHON_SDK_SOURCE,
    lineCount: countLines(PYTHON_SDK_SOURCE),
  },
  nodejs: {
    id: 'nodejs',
    label: 'Node.js',
    fileName: 'wimotek-oauth.ts',
    path: 'Oauth/sdk/nodejs/wimotek-oauth.ts',
    dropInPath: './wimotek-oauth.ts',
    packageHintEn: 'Drop-in single file (Node.js 18+ built-in crypto & fetch, zero npm dependencies). Supports PKCE S256, prompt=login, and post_logout_redirect_uri.',
    packageHintZh: '零 npm 依赖单文件封装（仅用 Node.js 18+ 原生 crypto 与 fetch）。原生支持 PKCE S256、prompt=login 强制重登与 post_logout_redirect_uri 单点登出。',
    source: NODEJS_SDK_SOURCE,
    lineCount: countLines(NODEJS_SDK_SOURCE),
  },
  go: {
    id: 'go',
    label: 'Go',
    fileName: 'client.go',
    path: 'Oauth/sdk/go/client.go',
    dropInPath: 'pkg/wimotekoauth/client.go',
    packageHintEn: 'Supports Go Module auto-download (`go get github.com/wimotek/oauth/sdk/go@latest`) OR zero-dependency single-file copy. Built-in PKCE S256, prompt=login, and BuildLogoutURL (post_logout_redirect_uri).',
    packageHintZh: '支持 Go Module 自动下载（go get github.com/wimotek/oauth/sdk/go@latest）或离线单文件拷贝。内置 PKCE S256、prompt=login 强制重登与 BuildLogoutURL（post_logout_redirect_uri 单点登出）。',
    source: GO_SDK_SOURCE,
    lineCount: countLines(GO_SDK_SOURCE),
  },
  java: {
    id: 'java',
    label: 'Java',
    fileName: 'WimotekOAuthClient.java',
    path: 'Oauth/sdk/java/WimotekOAuthClient.java',
    dropInPath: 'src/main/java/com/wimotek/oauth/WimotekOAuthClient.java',
    packageHintEn: 'Drop-in single class (Java 17+ java.net.http only, zero Maven/Gradle dependencies). Supports PKCE S256, prompt=login, and buildLogoutUrl.',
    packageHintZh: '零外部依赖单文件封装（仅用 Java 17+ 标准库 java.net.http）。原生支持 PKCE S256、prompt=login 强制重登与 buildLogoutUrl 单点登出。',
    source: JAVA_SDK_SOURCE,
    lineCount: countLines(JAVA_SDK_SOURCE),
  },
  php: {
    id: 'php',
    label: 'PHP',
    fileName: 'WimotekOAuthClient.php',
    path: 'Oauth/sdk/php/WimotekOAuthClient.php',
    dropInPath: 'WimotekOAuthClient.php',
    packageHintEn: 'Drop-in single file (PHP 8.1+ stdlib only, zero Composer packages). Supports PKCE S256, prompt=login, and buildLogoutUrl.',
    packageHintZh: '零 Composer 依赖单文件封装（PHP 8.1+ 标准库）。原生支持 PKCE S256、prompt=login 强制重登与 buildLogoutUrl 单点登出。',
    source: PHP_SDK_SOURCE,
    lineCount: countLines(PHP_SDK_SOURCE),
  },
};

export const SDK_ORDER: SdkLang[] = ['python', 'nodejs', 'go', 'java', 'php'];
