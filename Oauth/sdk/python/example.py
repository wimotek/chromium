# Minimal integration example using Flask/FastAPI + wimotek_oauth
import os
from wimotek_oauth import WimotekOAuthClient

auth = WimotekOAuthClient(
    issuer="https://auth.example.com",
    client_id="app_demo_01",
    client_secret=os.environ["OAUTH_CLIENT_SECRET"],
    redirect_uri="https://app.example.com/callback",
)

# Step 1: Redirect user to unified login page (pass prompt="login" to force re-auth / switch account)
login_url, state, verifier = auth.build_login_url(prompt="login")

# Step 2: Inside your /callback handler, verify state + PKCE and get user profile
result = auth.handle_callback(code="AUTH_CODE", received_state=state, expected_state=state, verifier=verifier)
print("Authenticated user:", result["user"]["email"])

# Step 3: Inside /logout, clear local session first and redirect to IdP end_session_endpoint
logout_url = auth.build_logout_url(post_logout_redirect_uri="https://app.example.com/")
print("Single Logout URL:", logout_url)
