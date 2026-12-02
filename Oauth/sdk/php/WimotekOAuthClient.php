<?php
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
            'header' => "Content-Type: application/x-www-form-urlencoded\r\n",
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
            'header' => "Authorization: Bearer {$tokens['access_token']}\r\n",
        ]]);
        $user = json_decode(file_get_contents(rtrim($this->issuer, '/') . '/oauth/userinfo', false, $uCtx), true);

        return ['tokens' => $tokens, 'user' => $user];
    }

    private function b64url(string $raw): string
    {
        return rtrim(strtr(base64_encode($raw), '+/', '-_'), '=');
    }
}
