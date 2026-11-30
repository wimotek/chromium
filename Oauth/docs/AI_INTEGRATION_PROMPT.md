# wimotek/Oauth AI 一键对接与登录页样式同步指南

本文档汇总了面向 Cursor、Claude Code、Codex、Windsurf 等 AI 编程助手的标准化集成规范与**用后即焚一次性对接链接**说明。

---

## 0. 推荐方式：一次性 AI 对接与样式同步链接（用后即焚）

无需向 AI 暴露长期管理员密钥（`$WIMOTEK_ADMIN_TOKEN`）：

1. 登录 `wimotek/Oauth` 后台 → 进入 **「登录页预览 & 主题工坊」→「AI 提示词 & API」**。
2. 选择目标应用后直接点击 **「生成用后即焚 AI 链接」**（方式 A / 方式 B 切换开关会由 AI 直接创建在被集成网站的后台中）。
3. 后台将生成临时链接 `https://<your-issuer>/api/ai/handoff/wmk_tmp_<random>`（默认 30 分钟有效）：
   - **读取全部提示词**：AI 访问 `GET /api/ai/handoff/<token>` 即可直接读取完整的 Markdown 提示词（含下方任务 2 与任务 1 以及当前主题快照），读取不会消耗密钥，且绝不泄露 `client_secret`。
   - **提交站点样式（用后即焚）**：AI 提取当前站点视觉风格后，向 `POST /api/ai/handoff/<token>/theme`（或 `PUT /api/applications/<client_id>/theme` 携带 `Authorization: Bearer <token>`）提交主题 JSON。
   - **最小权限与上锁支持**：该临时密钥**仅限修改对应 `client_id` 的登录页样式（即使该应用处于上锁状态也可通过本一次性密钥修改）**，无法访问其他应用、用户、连接器或安全策略接口；样式提交成功（`200 OK`）后密钥**立即自动销毁**，再次访问返回 `410 Gone`。

---

## 1. 业务系统后台需配置的参数（仅需 5 项，其余全部自动获取）

接入 `wimotek/Oauth` 的业务系统在后台「认证设置」与 `.env.example` 中**只需要提供以下 5 个配置项**：

| # | 环境变量 / 后台配置项 | 说明 |
| :- | :--- | :--- |
| 1 | `OAUTH_ISSUER` | **唯一需要填写的认证中心地址**（例如 `https://auth.example.com`） |
| 2 | `OAUTH_CLIENT_ID` | 当前业务站对应的 OAuth Client ID（同时决定托管登录页主题） |
| 3 | `OAUTH_CLIENT_SECRET` | 应用密钥（仅存服务端环境变量或密文库，严禁硬编码或暴露给前端） |
| 4 | `OAUTH_REDIRECT_URI` | 业务系统回调地址（默认 `<当前域名>/auth/callback`，后台可调） |
| 5 | `OAUTH_LOGIN_MODE` | 登录入口方式开关：`direct_redirect`（方式 A）或 `local_button`（方式 B） |

> **OIDC 自动发现（无需人工配置其他端点）**：  
> 后端根据 `OAUTH_ISSUER` 自动请求 `${OAUTH_ISSUER}/.well-known/openid-configuration` 并缓存，自动获取 `authorization_endpoint`、`token_endpoint`、`userinfo_endpoint`、`jwks_uri`、`end_session_endpoint`；RS256 验签公钥从 `jwks_uri` 自动拉取并按 `kid` 缓存；`scope` 默认 `openid profile email`、`code_challenge_method=S256`。

---

## 2. 两种登录入口方式（后台提供实时切换）

业务系统后台需提供 **方式 A / 方式 B** 切换开关，两种模式均需完整实现：

- **方式 A · 直接跳转统一登录页（`direct_redirect`）**：
  - 未登录访问首页或受保护路由时直接 `302` / 守卫跳转至 `${authorization_endpoint}?client_id=...`，**禁止生成多余的空白「点击登录」中间页**。
  - 跳转前保存已校验的站内相对路径 `returnTo`（必须以 `/` 开头且非 `//`），并在 `/logged-out` 与错误页停止自动跳转防止死循环。
- **方式 B · 在原本地登录页增加统一登录链接或按钮（`local_button`）**：
  - **保留业务系统原有的本地登录页与账号密码表单**，不强制自动跳转。
  - 在原本地登录页（及按需在导航栏）增加清晰的「使用统一认证登录 / SSO 登录」按钮或链接，让原本地账号与统一认证无缝共存。

---

## 3. 新用户首次登录：绑定已有本地账号 / 注册新账号 & 后台解绑

1. **身份关联表**：建立 `user_oauth_identities(id, user_id, provider, provider_sub, email, linked_at)`，对 `(provider, provider_sub)` 建立唯一索引。
2. **首次 OIDC 登录引导**：
   - 回调验签成功后若未查到 `(provider, sub)` 绑定，将已校验的 OIDC 资料写入服务端一次性临时缓存（10 分钟 TTL），引导用户选择：
     - **绑定已有本地账号**：校验本地账号密码与账号状态后写入关联、销毁临时凭证并登录。
     - **注册新本地账号**：预填 `name` 与 `email`（邮箱已存在返回 `409` 并提示切换至绑定），新注册用户固定为普通角色。
3. **后台解绑与防锁死**：
   - 在业务系统后台「用户管理」展示已绑定的 OIDC 身份并提供 **解除绑定** 接口与按钮；解绑前后端校验用户仍保留至少 1 种其他登录方式（否则返回 `400` 拒绝解绑）。解绑后下次 OIDC 登录将重新进入绑定/注册引导。

---

## 4. 长期 Admin Token 与 MCP（可选高级方式）

如需在 CI/CD 或支持 MCP 的 IDE 中管理多个应用，可在后台「安全策略 → Admin API Tokens」签发 `wmk_pat_...` 令牌并连接 `POST https://<your-issuer>/api/mcp`（支持 `list_applications`、`get_login_theme`、`update_login_theme` 工具）。
