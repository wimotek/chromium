import { WimotekOAuthClient } from './wimotek-oauth';

// 1. Initialize once with your wimotek/oauth application credentials
const oauth = new WimotekOAuthClient({
  issuer: 'https://auth.example.com',
  clientId: 'app_demo_01',
  clientSecret: process.env.OAUTH_CLIENT_SECRET!,
  redirectUri: 'https://app.example.com/callback',
});

// 2. Generate login URL + PKCE session (pass { prompt: 'login' } to force re-authentication / switch account)
const { url, state, verifier } = oauth.createAuthSession({ prompt: 'login' });

// 3. In GET /callback: verify state + PKCE S256 and retrieve verified OIDC userinfo
const { user, tokens } = await oauth.handleCallback({ code: 'AUTH_CODE', state, expectedState: state, verifier });
console.log('Signed in:', user.email, Boolean(tokens.id_token));

// 4. In GET /logout: clear local session first, then redirect to IdP end_session_endpoint
const logoutUrl = oauth.createLogoutUrl('https://app.example.com/');
console.log('Single Logout URL:', logoutUrl);
