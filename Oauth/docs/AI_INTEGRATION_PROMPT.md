# wimotek/Oauth AI 一键对接与登录页样式同步指南

本文档汇总了面向 Cursor、Claude Code、Codex、Windsurf 等 AI 编程助手的标准化集成规范与**用后即焚一次性对接链接**说明。

---

## 0. 推荐方式：一次性 AI 对接与样式同步链接（用后即焚）

无需向 AI 暴露长期管理员密钥（`$WIMOTEK_ADMIN_TOKEN`）：

1. 登录 `wimotek/Oauth` 后台 → 进入 **「登录页预览 & 主题工坊」→「AI 提示词 & API」**。
2. 选择目标应用后直接点击 **「生成用后即焚 AI 链接」**。
3. 后台将生成临时链接 `https://<your-issuer>/api/ai/handoff/wmk_tmp_<random>`（默认 30 分钟有效）：
   - **读取全部提示词**：AI 访问 `GET /api/ai/handoff/<token>` 即可直接读取完整的 Markdown 提示词（含下方任务 2 与任务 1 以及当前主题快照），读取不会消耗密钥，且绝不泄露 `client_secret`。
   - **提交站点样式（用后即焚）**：AI 提取当前站点视觉风格后，向 `POST /api/ai/handoff/<token>/theme`（或 `PUT /api/applications/<client_id>/theme` 携带 `Authorization: Bearer <token>`）提交主题 JSON。
   - **最小权限与上锁支持**：该临时密钥**仅限修改对应 `client_id` 的登录页样式（即使该应用处于上锁状态也可通过本一次性密钥修改）**，无法访问其他应用、用户、连接器或安全策略接口；样式提交成功（`200 OK`）后密钥**立即自动销毁**，再次访问返回 `410 Gone`。

---

## 1. 业务系统后台需配置的参数（仅需 4 项，其余全部自动获取）

接入 `wimotek/Oauth` 的业务系统在后台「认证设置」与 `.env.example` 中**只需要提供以下 4 个配置项**：

| # | 环境变量 / 后台配置项 | 说明 |
| :- | :--- | :--- |
| 1 | `OAUTH_ISSUER` | **唯一需要填写的认证中心地址**（例如 `https://auth.example.com`） |
| 2 | `OAUTH_CLIENT_ID` | 当前业务站对应的 OAuth Client ID（同时决定托管登录页主题） |
| 3 | `OAUTH_CLIENT_SECRET` | 应用密钥（仅存服务端环境变量或密文库，严禁硬编码或暴露给前端） |
| 4 | `OAUTH_REDIRECT_URI` | 业务系统回调地址（默认 `<当前域名>/auth/callback`，后台可调） |

> **OIDC 自动发现（无需人工配置其他端点）**：  
> 后端根据 `OAUTH_ISSUER` 自动请求 `${OAUTH_ISSUER}/.well-known/openid-configuration` 并缓存，自动获取 `authorization_endpoint`、`token_endpoint`、`userinfo_endpoint`、`jwks_uri`、`end_session_endpoint`；RS256 验签公钥从 `jwks_uri` 自动拉取并按 `kid` 缓存；`scope` 默认 `openid profile email`、`code_challenge_method=S256`。

---

## 2. 登录入口集成方式（在原本地登录页增加统一登录入口）

- **保留业务系统原有的本地登录页与账号密码表单**，不强制首页自动跳转。
- 在原本地登录页（及按需在导航栏）增加清晰的「使用统一认证登录 / SSO 登录」按钮或链接，点击后发起 OIDC 授权并跳转至 `${authorization_endpoint}?client_id=...`，让原本地账号与统一认证无缝共存。
- 未登录访问受保护页面时跳转至原本地登录页，并保存已校验的站内相对路径 `returnTo`（必须以 `/` 开头且非 `//`），回调成功后自动回跳。

### 2.1 可选模式：仅 OAuth IdP 登录（用于实现类似本地登录的效果）与核心安全注意事项

在「登录页预览 & 主题工坊」开启 **`仅 OAuth IdP 登录`（`oauthIdpOnly: true`）** 后，托管登录页将隐藏所有第三方社交登录按钮，仅保留一方 OAuth IdP 登录能力（密码、Passkey、邮箱验证码、设备码等）。业务系统配合主题样式同步与弹窗/无缝回跳，即可实现**类似本地原生登录的效果**。落地此模式时**必须严格遵守以下 3 项安全与防缓存规范**：

1. **一次性交接票据（90 秒失效 + 地址栏立即清除）**：OAuth 交接票据必须严格单次使用（服务端原子消费，首次兑换即刻销毁）并在 **90 秒**后自动失效；前端兑换完成后立即调用 `window.history.replaceState` 从地址栏清除票据参数（并设置 `Referrer-Policy: no-referrer`），严禁在 URL 中暴露原始令牌或残留票据。
2. **跨窗口回传严格校验可信来源 + 禁本地持久存储**：跨窗口登录回传（`postMessage`）必须严格校验可信来源（校验 `event.origin === EXPECTED_ORIGIN` 与 `event.source === popupRef`，发送端禁用 `"*"`）；会话令牌**仅允许保存在内存与受保护 Cookie（`HttpOnly; Secure; SameSite=Lax`）中，严禁写入 `localStorage` / `sessionStorage` / `IndexedDB`**。
3. **所有认证与回调接口全链路禁用缓存**：所有认证、会话查询与回调接口（`/login`、`/auth/callback`、`/api/auth/*`、`/logout` 等）必须返回 `Cache-Control: no-store, no-cache, must-revalidate, private`、`Pragma: no-cache`、`Expires: 0`、`Vary: Cookie, Authorization`，反向代理/CDN（如阿里云 ESA / Cloudflare / Nginx）显式跳过缓存且前端请求携带 `cache: 'no-store'`，防止未登录状态被代理或浏览器缓存复用。
4. **单点登出联动（`post_logout_redirect_uri`）与 `prompt=login` 防退出后自动重登**：
   - 业务站 `/logout` 清除本地 Session/Cookie 后，默认重定向至 `${end_session_endpoint}?post_logout_redirect_uri=${encodeURIComponent(本站首页或登录页完整URL)}`（域名需与已登记的 `redirect_uri` 同源），同步清除认证中心浏览器会话 Cookie，防止用户退出后再次点击 OAuth 登录时触发静默 SSO 自动重登。
   - 业务站 `/login` 支持透传 `prompt=login`（或 `max_age=0`），用于「切换账号」或仅本地退出后的下次强制重新认证。

---

## 3. 新用户首次登录：新用户注册开关（默认开启）、绑定已有本地账号 / 注册新账号 & 后台解绑

1. **身份关联表与新用户注册开关**：
   - 建立 `user_oauth_identities(id, user_id, provider, provider_sub, email, linked_at)`，对 `(provider, provider_sub)` 建立唯一索引。
   - 在业务系统后台「认证设置 / OAuth 配置」中提供**「允许新用户注册」开关（默认开启）**。
2. **首次 OIDC 登录引导**：
   - 回调验签成功后若未查到 `(provider, sub)` 绑定，将已校验的 OIDC 资料写入服务端一次性临时缓存（10 分钟 TTL），并根据后台开关分流：
   - **当「允许新用户注册」开启时（默认）**：引导用户选择：
     - **绑定已有本地账号**：校验本地账号密码与账号状态后写入关联、销毁临时凭证并登录。
     - **注册新本地账号**：预填 `name` 与 `email`（邮箱已存在返回 `409` 并提示切换至绑定），新注册用户固定为普通角色。
   - **当「允许新用户注册」关闭时**：
     - 新用户登录后**直接引导至「绑定已有本地账号」页面，不能注册新账号**（前端隐藏/禁用注册入口并提示联系管理员开通本地账号）。
     - **后端必须强制校验开关**：注册接口在开关关闭时直接拒绝创建新账号并返回 HTTP `403`（如 `registration_disabled`），防止绕过前端直接注册。
3. **后台解绑与防锁死**：
   - 在业务系统后台「用户管理」展示已绑定的 OIDC 身份并提供 **解除绑定** 接口与按钮；解绑前后端校验用户仍保留至少 1 种其他登录方式（否则返回 `400` 拒绝解绑）。解绑后下次 OIDC 登录将按当前「允许新用户注册」开关状态重新进入引导（开关关闭时仅可绑定已有本地账号，不能注册新账号）。

---

## 4. 长期 Admin Token 与 MCP（可选高级方式）

如需在 CI/CD 或支持 MCP 的 IDE 中管理多个应用，可在后台「安全策略 → Admin API Tokens」签发 `wmk_pat_...` 令牌并连接 `POST https://<your-issuer>/api/mcp`（支持 `list_applications`、`get_login_theme`、`update_login_theme` 工具）。
