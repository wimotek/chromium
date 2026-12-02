import type { Locale, LoginThemeConfig, LoginThemeLayout, LoginThemeRadius, LoginThemeFont, LoginThemeSurface } from '../types';

export const DEFAULT_LOGIN_THEME: LoginThemeConfig = {
  layout: 'centered',
  surfaceMode: 'auto',
  brandTitle: 'wimotek/Oauth',
  brandSubtitle: '',
  heroTitle: 'One unified identity for every workspace.',
  heroSubtitle: 'Sign in once with Passkeys, Social OIDC, or Passwordless Email OTP — secured with RS256 and PKCE S256.',
  logoUrl: '',
  primaryColor: '#4F46E5',
  backgroundColor: '#F8FAFC',
  cardColor: '#FFFFFF',
  textColor: '#0F172A',
  borderRadius: 'rounded',
  fontFamily: 'sans',
  socialLayout: 'stack',
  footerText: 'wimotek/Oauth',
  customCss: '',
  cleanCardMode: false,
  oauthIdpOnly: false,
};

export interface LoginThemePreset {
  id: string;
  nameEn: string;
  nameZh: string;
  theme: LoginThemeConfig;
}

export const LOGIN_THEME_PRESETS: LoginThemePreset[] = [
  {
    id: 'wimotek_default',
    nameEn: 'Wimotek Crisp',
    nameZh: 'Wimotek 默认极简',
    theme: { ...DEFAULT_LOGIN_THEME },
  },
  {
    id: 'split_saas',
    nameEn: 'Split Brand Showcase',
    nameZh: '左右分栏品牌视觉',
    theme: {
      ...DEFAULT_LOGIN_THEME,
      layout: 'split_left',
      surfaceMode: 'light',
      primaryColor: '#4F46E5',
      backgroundColor: '#F1F5F9',
      cardColor: '#FFFFFF',
      textColor: '#0F172A',
      borderRadius: 'rounded',
      fontFamily: 'sans',
    },
  },
  {
    id: 'midnight_dev',
    nameEn: 'Midnight Developer',
    nameZh: '暗黑开发者风格',
    theme: {
      ...DEFAULT_LOGIN_THEME,
      layout: 'centered',
      surfaceMode: 'dark',
      primaryColor: '#6366F1',
      backgroundColor: '#090D16',
      cardColor: '#111827',
      textColor: '#F8FAFC',
      borderRadius: 'rounded',
      fontFamily: 'mono',
      socialLayout: 'grid',
    },
  },
  {
    id: 'emerald_enterprise',
    nameEn: 'Emerald Enterprise',
    nameZh: '商务翠绿分栏',
    theme: {
      ...DEFAULT_LOGIN_THEME,
      layout: 'split_right',
      surfaceMode: 'light',
      primaryColor: '#059669',
      backgroundColor: '#ECFDF5',
      cardColor: '#FFFFFF',
      textColor: '#064E3B',
      borderRadius: 'sharp',
      fontFamily: 'sans',
      heroTitle: 'Enterprise Access Portal',
      heroSubtitle: 'Zero-trust single sign-on with audited OIDC tokens and instant revocation.',
    },
  },
  {
    id: 'editorial_minimal',
    nameEn: 'Editorial Minimal',
    nameZh: '编辑风极简无框',
    theme: {
      ...DEFAULT_LOGIN_THEME,
      layout: 'minimal',
      surfaceMode: 'light',
      primaryColor: '#18181B',
      backgroundColor: '#FAFAF9',
      cardColor: '#FFFFFF',
      textColor: '#1C1917',
      borderRadius: 'pill',
      fontFamily: 'serif',
    },
  },
];

const VALID_LAYOUTS = new Set<LoginThemeLayout>(['centered', 'split_left', 'split_right', 'minimal']);
const VALID_SURFACES = new Set<LoginThemeSurface>(['auto', 'light', 'dark']);
const VALID_RADII = new Set<LoginThemeRadius>(['sharp', 'rounded', 'pill']);
const VALID_FONTS = new Set<LoginThemeFont>(['sans', 'serif', 'mono']);
const HEX_COLOR_RE = /^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$/;

export function isValidHexColor(value: unknown): value is string {
  return typeof value === 'string' && HEX_COLOR_RE.test(value.trim());
}

export function isSafeAssetUrl(value: unknown): boolean {
  if (typeof value !== 'string') return false;
  const trimmed = value.trim();
  if (!trimmed) return true; // empty = use default BrandMark
  if (trimmed.startsWith('/') && !trimmed.startsWith('//')) return true;
  try {
    const parsed = new URL(trimmed);
    return parsed.protocol === 'https:' || parsed.protocol === 'http:';
  } catch {
    return false;
  }
}

/**
 * Sanitizes scoped custom CSS so admins or AI assistants can fine-tune login styles
 * without introducing script execution, remote CSS imports, or tag-breakout injections.
 */
export function sanitizeCustomCss(raw: unknown): string {
  if (typeof raw !== 'string') return '';
  const stripped = raw
    .replace(/<\/?style[^>]*>/gi, '')
    .replace(/@import\b[^;]*;?/gi, '')
    .replace(/expression\s*\([^)]*\)/gi, '')
    .replace(/javascript\s*:/gi, '')
    .replace(/vbscript\s*:/gi, '')
    .replace(/behavior\s*:/gi, '')
    .replace(/url\s*\(\s*['"]?\s*(?:javascript|data:text\/html)/gi, 'url(about:blank');
  return stripped.slice(0, 4000).trim();
}

export function normalizeLoginTheme(input?: Partial<LoginThemeConfig> | null): LoginThemeConfig {
  const src = input && typeof input === 'object' ? input : {};
  return {
    layout: VALID_LAYOUTS.has(src.layout as LoginThemeLayout) ? (src.layout as LoginThemeLayout) : DEFAULT_LOGIN_THEME.layout,
    surfaceMode: VALID_SURFACES.has(src.surfaceMode as LoginThemeSurface)
      ? (src.surfaceMode as LoginThemeSurface)
      : DEFAULT_LOGIN_THEME.surfaceMode,
    brandTitle: typeof src.brandTitle === 'string' ? src.brandTitle.trim().slice(0, 80) : DEFAULT_LOGIN_THEME.brandTitle,
    brandSubtitle: typeof src.brandSubtitle === 'string' ? src.brandSubtitle.trim().slice(0, 160) : DEFAULT_LOGIN_THEME.brandSubtitle,
    heroTitle: typeof src.heroTitle === 'string' ? src.heroTitle.trim().slice(0, 120) : DEFAULT_LOGIN_THEME.heroTitle,
    heroSubtitle: typeof src.heroSubtitle === 'string' ? src.heroSubtitle.trim().slice(0, 240) : DEFAULT_LOGIN_THEME.heroSubtitle,
    logoUrl: isSafeAssetUrl(src.logoUrl) ? String(src.logoUrl || '').trim().slice(0, 400) : '',
    primaryColor: isValidHexColor(src.primaryColor) ? src.primaryColor.trim() : DEFAULT_LOGIN_THEME.primaryColor,
    backgroundColor: isValidHexColor(src.backgroundColor) ? src.backgroundColor.trim() : DEFAULT_LOGIN_THEME.backgroundColor,
    cardColor: isValidHexColor(src.cardColor) ? src.cardColor.trim() : DEFAULT_LOGIN_THEME.cardColor,
    textColor: isValidHexColor(src.textColor) ? src.textColor.trim() : DEFAULT_LOGIN_THEME.textColor,
    borderRadius: VALID_RADII.has(src.borderRadius as LoginThemeRadius)
      ? (src.borderRadius as LoginThemeRadius)
      : DEFAULT_LOGIN_THEME.borderRadius,
    fontFamily: VALID_FONTS.has(src.fontFamily as LoginThemeFont)
      ? (src.fontFamily as LoginThemeFont)
      : DEFAULT_LOGIN_THEME.fontFamily,
    socialLayout: src.socialLayout === 'grid' ? 'grid' : 'stack',
    footerText: typeof src.footerText === 'string' ? src.footerText.trim().slice(0, 80) : DEFAULT_LOGIN_THEME.footerText,
    customCss: sanitizeCustomCss(src.customCss),
    cleanCardMode: Boolean(src.cleanCardMode),
    oauthIdpOnly: Boolean(src.oauthIdpOnly),
  };
}

export function getRadiusClasses(radius: LoginThemeRadius): { card: string; control: string } {
  switch (radius) {
    case 'sharp':
      return { card: 'rounded-sm', control: 'rounded-sm' };
    case 'pill':
      return { card: 'rounded-3xl', control: 'rounded-full' };
    case 'rounded':
    default:
      return { card: 'rounded-xl', control: 'rounded-lg' };
  }
}

export function getFontFamilyClass(font: LoginThemeFont): string {
  switch (font) {
    case 'serif':
      return 'font-serif';
    case 'mono':
      return 'font-mono';
    case 'sans':
    default:
      return 'font-sans';
  }
}

export type AiLoginEntryMode = 'button_trigger' | 'oauth_idp_only';

function isLocalHostname(hostname: string): boolean {
  const h = hostname.trim().toLowerCase().replace(/^\[|\]$/g, '');
  return !h || h === 'localhost' || h === '127.0.0.1' || h === '::1' || h === '0.0.0.0' || h.endsWith('.localhost');
}

export function isNonLocalHttpUrl(urlStr?: string): boolean {
  const raw = (urlStr || '').trim();
  if (!raw) return false;
  try {
    const parsed = new URL(raw);
    return parsed.protocol === 'http:' && !isLocalHostname(parsed.hostname);
  } catch {
    return false;
  }
}

/**
 * Resolves the effective public Issuer URL for prompts, MCP configs, SDK snippets, and Callback URIs.
 * When accessed over HTTPS behind a reverse proxy that forwards plain HTTP internally (and may omit X-Forwarded-Proto),
 * automatically upgrades matching-host or localhost http:// issuers to the browser's https:// origin.
 */
export function resolveEffectiveIssuerUrl(issuerUrl?: string, browserOrigin?: string): string {
  const fallbackOrigin =
    (browserOrigin !== undefined ? browserOrigin : typeof window !== 'undefined' ? window.location.origin : '')
      .trim()
      .replace(/\/+$/, '');
  const rawIssuer = (issuerUrl || '').trim().replace(/\/+$/, '');

  if (!rawIssuer) {
    return fallbackOrigin || 'http://localhost:8080';
  }

  if (!fallbackOrigin) {
    return rawIssuer;
  }

  try {
    const parsedIssuer = new URL(rawIssuer);
    const parsedBrowser = new URL(fallbackOrigin);
    if (parsedBrowser.protocol === 'https:') {
      // If backend still reports localhost while browser is already on a public HTTPS domain, prefer browser origin.
      if (isLocalHostname(parsedIssuer.hostname) && !isLocalHostname(parsedBrowser.hostname)) {
        return fallbackOrigin;
      }
      // If backend reports http://<same-host> (typical HTTP reverse proxy), upgrade to browser's https:// origin.
      if (
        parsedIssuer.protocol === 'http:' &&
        parsedIssuer.hostname.toLowerCase() === parsedBrowser.hostname.toLowerCase()
      ) {
        parsedIssuer.protocol = 'https:';
        if (parsedBrowser.port) {
          parsedIssuer.port = parsedBrowser.port;
        } else if (parsedIssuer.port === '80' || parsedIssuer.port === '8080') {
          parsedIssuer.port = '';
        }
        return parsedIssuer.toString().replace(/\/+$/, '');
      }
    }
  } catch {
    // keep rawIssuer if parsing fails
  }

  return rawIssuer;
}

export interface IssuerMismatchInfo {
  browserOrigin: string;
  isBrowserPublic: boolean;
  hostMismatch: boolean;
  protocolMismatch: boolean;
  isNonLocalHttp: boolean;
  recommendedIssuer: string;
}

/**
 * Inspects whether the server-reported Issuer URL differs from the browser's current origin
 * (either stale domain saved in config.json or http:// behind an HTTPS reverse proxy).
 */
export function getIssuerMismatchInfo(serverIssuerUrl?: string, browserOrigin?: string): IssuerMismatchInfo {
  const cleanBrowser = (browserOrigin !== undefined ? browserOrigin : typeof window !== 'undefined' ? window.location.origin : '')
    .trim()
    .replace(/\/+$/, '');
  const cleanServer = (serverIssuerUrl || '').trim().replace(/\/+$/, '');
  const nonLocalHttp = isNonLocalHttpUrl(cleanServer);

  let isBrowserPublic = false;
  let hostMismatch = false;
  let protocolMismatch = false;
  let recommendedIssuer = nonLocalHttp ? cleanServer.replace(/^http:\/\//i, 'https://') : cleanServer;

  if (cleanBrowser) {
    try {
      const parsedBrowser = new URL(cleanBrowser);
      isBrowserPublic = !isLocalHostname(parsedBrowser.hostname);
      if (isBrowserPublic) {
        recommendedIssuer = cleanBrowser;
      }
      if (cleanServer) {
        const parsedServer = new URL(cleanServer);
        if (isBrowserPublic && parsedServer.hostname.toLowerCase() !== parsedBrowser.hostname.toLowerCase()) {
          hostMismatch = true;
        }
        if (
          parsedBrowser.protocol === 'https:' &&
          parsedServer.protocol === 'http:' &&
          parsedServer.hostname.toLowerCase() === parsedBrowser.hostname.toLowerCase()
        ) {
          protocolMismatch = true;
          recommendedIssuer = cleanBrowser;
        }
      }
    } catch {
      // ignore invalid URLs
    }
  }

  return {
    browserOrigin: cleanBrowser,
    isBrowserPublic,
    hostMismatch,
    protocolMismatch,
    isNonLocalHttp: nonLocalHttp,
    recommendedIssuer,
  };
}

export function buildAiThemeSyncPrompt(opts: {
  issuerUrl: string;
  clientId: string;
  appName: string;
  currentTheme: LoginThemeConfig;
  locale: Locale;
  oneTimeSubmitUrl?: string;
  oneTimeExpiresMinutes?: number;
}): string {
  const issuer = resolveEffectiveIssuerUrl(opts.issuerUrl);
  const isZh = opts.locale === 'zh-CN' || opts.locale === 'zh-TW';
  const ttlMin = opts.oneTimeExpiresMinutes || 30;

  if (isZh) {
    const authSection = opts.oneTimeSubmitUrl
      ? `- **一次性样式提交接口（用后即焚 · 推荐）**：\`POST ${opts.oneTimeSubmitUrl}\`
  - 权限范围：**仅限修改 \`${opts.clientId}\` 对应站点的登录页样式（即使该应用已上锁也可修改）**，无法读取或修改其他应用与用户数据。
  - 生命周期：**${ttlMin} 分钟内有效；样式提交成功（HTTP 200）后密钥立即自动销毁，不可再次使用**。
  - 无需额外 \`Authorization\` 请求头，直接 \`Content-Type: application/json\` 提交主题 JSON 即可。`
      : `- **样式更新接口 (PUT)**：\`PUT ${issuer}/api/applications/${opts.clientId}/theme\`
- **公开读取接口 (GET)**：\`GET ${issuer}/api/public/theme?client_id=${opts.clientId}\`
- **MCP Server 端点 (JSON-RPC 2.0)**：\`POST ${issuer}/api/mcp\`（支持 \`list_applications\` / \`get_login_theme\` / \`update_login_theme\`）
- **认证方式**：\`Authorization: Bearer $WIMOTEK_ADMIN_TOKEN\`（或使用控制台生成的「用后即焚一次性样式同步链接」）`;

    const submitCmd = opts.oneTimeSubmitUrl
      ? `curl -X POST "${opts.oneTimeSubmitUrl}" \\
  -H "Content-Type: application/json" \\
  -d '<你生成的主题 JSON>'`
      : `curl -X PUT "${issuer}/api/applications/${opts.clientId}/theme" \\
  -H "Authorization: Bearer $WIMOTEK_ADMIN_TOKEN" \\
  -H "Content-Type: application/json" \\
  -d '<你生成的主题 JSON>'`;

    return `# 任务 1：自动提取当前站点视觉风格并同步 wimotek/Oauth 托管登录页样式

你是一名资深前端设计工程师。请扫描我当前网站项目的视觉设计系统，生成与本站高度统一的登录页主题 JSON，并直接提交到 wimotek/Oauth 生效。

## 1. 目标应用与提交接口
- **Issuer 地址**：\`${issuer}\`
- **应用名称**：${opts.appName}
- **Client ID**：\`${opts.clientId}\`
${authSection}

## 2. 主题 JSON Schema（所有颜色必须为 \`#RRGGBB\` 十六进制）
\`\`\`json
{
  "layout": "centered | split_left | split_right | minimal",
  "surfaceMode": "auto | light | dark",
  "brandTitle": "站点品牌名（≤80字）",
  "brandSubtitle": "登录页副标题（留空则自动跟随多语言默认文案）",
  "heroTitle": "左右分栏模式下侧边品牌区主标题",
  "heroSubtitle": "左右分栏模式下侧边品牌区说明文案",
  "logoUrl": "https://你的网站域名/logo.svg（留空使用默认图标）",
  "primaryColor": "#4F46E5",
  "backgroundColor": "#F8FAFC",
  "cardColor": "#FFFFFF",
  "textColor": "#0F172A",
  "borderRadius": "sharp | rounded | pill",
  "fontFamily": "sans | serif | mono",
  "socialLayout": "stack | grid",
  "footerText": "底部品牌或版权标识",
  "customCss": "[data-wimotek-login-card] { box-shadow: 0 20px 50px rgba(0,0,0,0.08); }",
  "cleanCardMode": false,
  "oauthIdpOnly": false
}
\`\`\`

> 说明：将 \`oauthIdpOnly\` 设为 \`true\`（并可配合 \`cleanCardMode: true\`）时，托管登录页将隐藏第三方社交登录按钮，仅保留 wimotek/Oauth IdP 自身认证方式，便于业务系统实现「类似本地登录」的统一体验。

## 3. 执行步骤（请按顺序完成）
1. **提取设计 Token**：读取当前项目的 \`tailwind.config.*\`、全局 CSS 变量、首页组件配色、字体族、圆角与 Logo 路径。
2. **匹配排版策略**：后台/企业 SaaS 优先 \`split_left\`，工具/极简产品优先 \`centered\` 或 \`minimal\`，暗黑开发站将 \`surfaceMode\` 设为 \`dark\`。
3. **精细微调（可选）**：如需微调阴影、边框或背景纹理，将 CSS 写在 \`customCss\` 中并严格限定在 \`[data-wimotek-login-root]\` 或 \`[data-wimotek-login-card]\` 选择器下（禁止 \`@import\` 与内联脚本）。
4. **提交并验证**：构造完整 JSON 并执行下方命令提交（若当前环境支持终端执行，请直接执行并回报返回结果）：
\`\`\`bash
${submitCmd}
\`\`\`

## 4. 当前已保存的主题快照（参考）
\`\`\`json
${JSON.stringify(opts.currentTheme, null, 2)}
\`\`\``;
  }

  const authSectionEn = opts.oneTimeSubmitUrl
    ? `- **One-Time Style Submit Endpoint (Burn-After-Use · Recommended)**: \`POST ${opts.oneTimeSubmitUrl}\`
  - Scope: **Restricted strictly to updating the login theme of \`${opts.clientId}\` only (works even when the application is locked)**.
  - Lifecycle: **Expires in ${ttlMin} minutes and is permanently burned immediately after a successful HTTP 200 update**.
  - No extra \`Authorization\` header required; submit JSON directly with \`Content-Type: application/json\`.`
    : `- **Update Theme API**: \`PUT ${issuer}/api/applications/${opts.clientId}/theme\`
- **Public Read API**: \`GET ${issuer}/api/public/theme?client_id=${opts.clientId}\`
- **MCP Server Endpoint (JSON-RPC 2.0)**: \`POST ${issuer}/api/mcp\` (\`list_applications\`, \`get_login_theme\`, \`update_login_theme\`)
- **Auth Header**: \`Authorization: Bearer $WIMOTEK_ADMIN_TOKEN\` (or use a one-time burn-after-use link generated in the console)`;

  const submitCmdEn = opts.oneTimeSubmitUrl
    ? `curl -X POST "${opts.oneTimeSubmitUrl}" \\
  -H "Content-Type: application/json" \\
  -d '<GENERATED_THEME_JSON>'`
    : `curl -X PUT "${issuer}/api/applications/${opts.clientId}/theme" \\
  -H "Authorization: Bearer $WIMOTEK_ADMIN_TOKEN" \\
  -H "Content-Type: application/json" \\
  -d '<GENERATED_THEME_JSON>'`;

  return `# Task 1: Synchronize wimotek/Oauth Hosted Login Theme to Match This Website

Inspect this repository's visual design system (Tailwind config, CSS variables, brand colors, typography, radius, and logo), produce a matching theme JSON, and submit it to wimotek/Oauth.

## 1. Target Application & Endpoint
- **Issuer URL**: \`${issuer}\`
- **Application**: ${opts.appName}
- **Client ID**: \`${opts.clientId}\`
${authSectionEn}

## 2. Theme JSON Schema (all colors must be \`#RRGGBB\`)
\`\`\`json
{
  "layout": "centered | split_left | split_right | minimal",
  "surfaceMode": "auto | light | dark",
  "brandTitle": "Your Brand Name",
  "brandSubtitle": "Optional subtitle (leave blank for locale default)",
  "heroTitle": "Split-layout brand headline",
  "heroSubtitle": "Split-layout supporting copy",
  "logoUrl": "https://your-site.com/logo.svg",
  "primaryColor": "#4F46E5",
  "backgroundColor": "#F8FAFC",
  "cardColor": "#FFFFFF",
  "textColor": "#0F172A",
  "borderRadius": "sharp | rounded | pill",
  "fontFamily": "sans | serif | mono",
  "socialLayout": "stack | grid",
  "footerText": "Your Brand",
  "customCss": "[data-wimotek-login-card] { box-shadow: 0 20px 50px rgba(0,0,0,0.08); }",
  "cleanCardMode": false,
  "oauthIdpOnly": false
}
\`\`\`

> Note: Setting \`oauthIdpOnly\` to \`true\` (optionally paired with \`cleanCardMode: true\`) hides third-party social login buttons so only wimotek/Oauth IdP's own first-party authentication methods are displayed — ideal for achieving a seamless local-login-like experience.

## 3. Execution Steps
1. Extract brand colors, surface palette, border radius, typography, and logo URL from this codebase.
2. Choose the closest \`layout\` (\`split_left\` for SaaS/admin dashboards, \`centered\` or \`minimal\` for lightweight tools).
3. Scope any optional \`customCss\` under \`[data-wimotek-login-root]\` or \`[data-wimotek-login-card]\`.
4. Submit the JSON payload directly (run the command if your environment permits):
\`\`\`bash
${submitCmdEn}
\`\`\`

## 4. Current Theme Snapshot
\`\`\`json
${JSON.stringify(opts.currentTheme, null, 2)}
\`\`\``;
}

export function buildAiOAuthIdpOnlyPrompt(opts: {
  issuerUrl: string;
  clientId: string;
  appName: string;
  redirectUri: string;
  locale: Locale;
}): string {
  const issuer = resolveEffectiveIssuerUrl(opts.issuerUrl);
  const isZh = opts.locale === 'zh-CN' || opts.locale === 'zh-TW';

  if (isZh) {
    return `# 任务 3：使用「仅 OAuth IdP 登录」实现类似本地登录的效果（含安全与防缓存硬性规范）

你是一名资深全栈安全工程师。当前应用已在 wimotek/Oauth 托管登录页样式中开启 **仅 OAuth IdP 登录（\`oauthIdpOnly: true\`）**——该模式会隐藏第三方社交登录，仅保留统一身份认证中心自身的登录表单/Passkey/邮箱验证码。**这种方法可用于在业务系统中实现「类似本地登录」的无缝体验**（配合与本站视觉一致的托管主题及纯净卡片页，用户几乎无割裂感）。

请先识别当前项目的技术栈，并严格按照下方架构与安全注意事项完成对接：

## 1. 业务系统后台需配置的参数（仅需 4 项，其余全部自动发现）
在后台设置与 \`.env.example\` 中只暴露以下 4 项：
- \`OAUTH_ISSUER\`：\`${issuer}\`（自动请求 \`${issuer}/.well-known/openid-configuration\` 与 \`jwks_uri\` 并缓存）
- \`OAUTH_CLIENT_ID\`：\`${opts.clientId}\`
- \`OAUTH_CLIENT_SECRET\`：仅服务端环境变量/密文保存，**严禁暴露给前端**
- \`OAUTH_REDIRECT_URI\`：\`${opts.redirectUri}\`

## 2. 「类似本地登录」接入方式（推荐）
1. **托管页视觉统一**：确保 wimotek/Oauth 应用主题开启 \`oauthIdpOnly: true\`（有权限时可同时开启 \`cleanCardMode: true\` 去掉顶栏），并使用与本站一致的配色、圆角与 Logo。
2. **无缝入口（整页跳转或居中弹窗）**：
   - 未登录访问受保护页面或点击「登录」时，直接通过后端 \`/login\`（OIDC Authorization Code + PKCE \`S256\`）进入 wimotek/Oauth 托管登录页，或以独立小窗口（Popup）打开完成登录并安全回传。
   - 若业务系统存在历史本地账号，仍需按 \`user_oauth_identities(provider, provider_sub)\` 唯一索引完成老用户直登、首次登录绑定/注册及后台安全解绑（保留至少 1 种登录方式防锁死）。

## 3. 实现类似本地登录效果时必须严格遵守的 3 项安全注意事项（强制）
1. **OAuth 交接票据严格单次使用 + 90 秒自动失效 + 地址栏即时清理**
   - 当后端 \`/auth/callback\` 完成 OIDC 验签并需要向前端 SPA 或弹窗父页交接会话时，仅签发高熵随机的**一次性交接票据（Handoff Ticket）**，服务端以原子方式标记消费（**严格单次使用**），并在 **90 秒（TTL = 90s）**后自动失效销毁，防止重放攻击。
   - 前端兑换票据完成后，**必须立即使用 \`window.history.replaceState\` 从浏览器地址栏移除票据/授权码等敏感查询参数**（如 \`?ticket=...\` / \`?code=...\`），并配置 \`Referrer-Policy: no-referrer\`，避免票据残留在历史记录、Referer 或复制链接中被二次利用。
2. **跨窗口回传严格校验可信来源 + 会话令牌禁写入浏览器本地持久存储**
   - 若采用弹窗（Popup）实现类本地无刷新登录体验，跨窗口回传（\`window.postMessage\`）时**发送端必须指定精确的 \`targetOrigin\`（严禁使用 \`*\`）**，**接收端必须严格校验 \`event.origin\` 在可信源白名单内且 \`event.source\` 匹配预期窗口**，拒绝一切未知来源消息。
   - **会话令牌（Access Token / Session Token）仅保存在前端 JavaScript 内存状态与受保护 Cookie（\`HttpOnly; Secure; SameSite=Lax\`）中，严禁写入 \`localStorage\`、\`sessionStorage\` 或 \`IndexedDB\`**，防止 XSS 窃取持久化凭证。
3. **认证与回调全链路强制禁用代理及浏览器缓存**
   - 所有认证入口、回调、票据兑换、会话查询与登出接口（\`/login\`、\`/auth/callback\`、\`/api/auth/*\`、\`/oauth/*\`）服务端响应**必须强制下发防缓存响应头**：
     - \`Cache-Control: no-store, no-cache, must-revalidate, private\`
     - \`Pragma: no-cache\`
     - \`Expires: 0\`
     - \`Vary: Cookie, Authorization\`
   - 前端调用会话与票据兑换接口时同步指定 \`cache: 'no-store'\`；若前置有 Nginx / Cloudflare / 阿里云 ESA 等代理或 CDN，必须对认证与回调路径关闭缓存，**防止未登录状态（401/302）或旧会话响应被代理/浏览器缓存复用**导致登录死循环或串号。
4. **单点登出联动（\`post_logout_redirect_uri\`）与 \`prompt=login\` 防退出后自动重登**
   - 业务站 \`/logout\` 清除本地会话后，默认重定向至 \`\${end_session_endpoint}?post_logout_redirect_uri=\${encodeURIComponent(本站登录页或首页完整URL)}\`（同源于已注册 \`redirect_uri\`），同步销毁认证中心浏览器会话 Cookie，防止退出后再次点击登录又静默自动登录。
   - 业务站 \`/login\` 默认支持透传 \`prompt=login\`（或 \`max_age=0\`），用于「切换账号」或仅本地退出后下次强制重新认证。

## 4. 执行交付自检清单
- [ ] 已开启 \`oauthIdpOnly: true\` 并仅暴露 4 项 OAuth 配置（自动发现 OIDC 元数据与 JWKS，PKCE \`S256\` + \`state\` + \`nonce\`）。
- [ ] 交接票据严格单次消费、**90 秒**过期，前端兑换后立即 \`history.replaceState\` 清理地址栏。
- [ ] 跨窗口 \`postMessage\` 严格校验可信 \`origin\`，会话令牌仅存内存与 \`HttpOnly\` Cookie，**零写入 \`localStorage\` / \`sessionStorage\`**。
- [ ] 所有认证与回调接口均已强制返回 \`Cache-Control: no-store, no-cache, must-revalidate, private\` 等防缓存头并禁用代理缓存。
- [ ] \`/logout\` 已联动 \`end_session_endpoint\`（携带 \`post_logout_redirect_uri\`）且 \`/login\` 支持透传 \`prompt=login\`。`;
  }

  return `# Task 3: Use "OAuth IdP Only" Mode for a Native Local-Login-Like Experience (Security & Anti-Caching Spec)

You are a senior full-stack security engineer. This application enables **OAuth IdP Only (\`oauthIdpOnly: true\`)** on the wimotek/Oauth hosted login page, hiding third-party social buttons so only wimotek/Oauth IdP's first-party authentication methods appear. **This approach can be used to achieve a seamless, local-login-like user experience** (especially when combined with a brand-matched theme and Clean Card Page mode).

Detect the repository's tech stack and implement the integration following these mandatory rules:

## 1. Admin Configuration (Exactly 4 Parameters — Auto-Discover Everything Else)
Expose only these 4 settings in admin config and \`.env.example\`:
- \`OAUTH_ISSUER\`: \`${issuer}\` (auto-discover \`/.well-known/openid-configuration\` and \`jwks_uri\`)
- \`OAUTH_CLIENT_ID\`: \`${opts.clientId}\`
- \`OAUTH_CLIENT_SECRET\`: Server-side env/encrypted store only (**never expose to browsers**)
- \`OAUTH_REDIRECT_URI\`: \`${opts.redirectUri}\`

## 2. Delivering a Local-Login-Like Experience
1. Keep \`oauthIdpOnly: true\` (and \`cleanCardMode: true\` if authorized) with matching brand palette, radius, and logo.
2. Initiate OIDC Authorization Code + PKCE \`S256\` via backend \`/login\` (full-page redirect or centered popup) and maintain \`user_oauth_identities(provider, provider_sub)\` for returning login, first-time bind/register, and safe admin unlink.

## 3. Mandatory Security & Anti-Caching Precautions (3 Core Rules)
1. **Single-Use Handoff Ticket (90s TTL) + Immediate URL Cleanup**
   - When handing off an authenticated callback to an SPA or opener window, issue a high-entropy **one-time handoff ticket** that is atomically consumed on first exchange (**strictly single-use**) and **automatically expires after 90 seconds**.
   - Immediately after redeeming the ticket, clear any sensitive query parameters (\`ticket\`, \`code\`, \`state\`) from the browser address bar via \`window.history.replaceState\` and set \`Referrer-Policy: no-referrer\` to prevent reuse or leakage.
2. **Strict Cross-Window Origin Verification + No Browser Persistent Storage**
   - For popup / cross-window login callbacks (\`window.postMessage\`), **specify an exact \`targetOrigin\` (never \`*\`)** when posting and **strictly validate \`event.origin\` against a trusted allowlist** before accepting any payload.
   - Keep session tokens **strictly in memory and protected cookies (\`HttpOnly; Secure; SameSite=Lax\`)** — **never write tokens to \`localStorage\`, \`sessionStorage\`, or \`IndexedDB\`**.
3. **Disable Proxy & Browser Caching Across All Auth & Callback Endpoints**
   - Every auth, callback, ticket-exchange, session, and logout endpoint (\`/login\`, \`/auth/callback\`, \`/api/auth/*\`, \`/oauth/*\`) MUST emit:
     - \`Cache-Control: no-store, no-cache, must-revalidate, private\`
     - \`Pragma: no-cache\`
     - \`Expires: 0\`
     - \`Vary: Cookie, Authorization\`
   - Frontend auth fetches must pass \`cache: 'no-store'\`, and reverse proxies/CDNs (Nginx, Cloudflare, Alibaba Cloud ESA) must bypass cache on all auth/callback routes to prevent unauthenticated states from being cached and replayed.
4. **Single Logout (\`post_logout_redirect_uri\`) & \`prompt=login\` Support**
   - In \`/logout\`, clear local sessions/cookies first and redirect to \`\${end_session_endpoint}?post_logout_redirect_uri=\${encodeURIComponent(postLogoutUrl)}\` (origin matching a registered \`redirect_uri\`) so the IdP browser session is cleared and subsequent logins do not silently auto-login.
   - Support forwarding \`prompt=login\` (or \`max_age=0\`) in \`/login\` for "Switch Account" or forced re-authentication flows.

## 4. Delivery Checklist
- [ ] Exactly 4 admin OAuth settings with OIDC auto-discovery, PKCE \`S256\`, \`state\`, and \`nonce\`.
- [ ] Single-use handoff ticket expires in **90 seconds** and is stripped from the URL via \`history.replaceState\` immediately upon redemption.
- [ ] Cross-window \`postMessage\` enforces strict \`event.origin\` verification; tokens live only in memory and \`HttpOnly\` cookies (zero \`localStorage\`/\`sessionStorage\` writes).
- [ ] All auth and callback routes enforce \`Cache-Control: no-store, no-cache, must-revalidate, private\` and disable proxy/CDN caching.
- [ ] \`/logout\` redirects through \`end_session_endpoint\` with \`post_logout_redirect_uri\`, and \`/login\` supports \`prompt=login\`.`;
}

export function buildAiIntegrationPrompt(opts: {
  issuerUrl: string;
  clientId: string;
  appName: string;
  redirectUri: string;
  locale: Locale;
  loginEntryMode?: AiLoginEntryMode;
}): string {
  if (opts.loginEntryMode === 'oauth_idp_only') {
    return buildAiOAuthIdpOnlyPrompt({
      issuerUrl: opts.issuerUrl,
      clientId: opts.clientId,
      appName: opts.appName,
      redirectUri: opts.redirectUri,
      locale: opts.locale,
    });
  }
  const issuer = resolveEffectiveIssuerUrl(opts.issuerUrl);
  const isZh = opts.locale === 'zh-CN' || opts.locale === 'zh-TW';

  if (isZh) {
    return `# 任务 2：为当前项目完整集成 wimotek/Oauth 统一登录（OIDC 1.0 + PKCE S256）

你是一名资深全栈安全工程师。请先识别当前项目的技术栈（Next.js / React / Vue / Express / Go / Python / Java / PHP 等），再严格按以下规范落地 **wimotek/Oauth** 统一身份认证、后台配置、本地登录页统一认证入口以及新用户绑定/注册与解绑功能。

## 1. 业务系统后台需配置的参数（仅需 4 项，其余全部自动获取）
请在业务系统后台「认证设置 / OAuth 配置」与 \`.env.example\` 中**只暴露以下 4 个配置项**，不要让管理员手动填写其他 OIDC 端点：

| # | 环境变量 / 后台配置项 | 当前参考值 | 说明 |
| :- | :--- | :--- | :--- |
| 1 | \`OAUTH_ISSUER\`（认证中心地址） | \`${issuer}\` | **唯一需要填写的认证中心地址** |
| 2 | \`OAUTH_CLIENT_ID\`（应用 ID） | \`${opts.clientId}\` | 当前业务站对应的 Client ID（决定托管登录页主题） |
| 3 | \`OAUTH_CLIENT_SECRET\`（应用密钥） | 后台密文或环境变量读取 | **严禁硬编码到代码仓库或暴露给前端浏览器** |
| 4 | \`OAUTH_REDIRECT_URI\`（回调地址） | \`${opts.redirectUri}\` | 默认按当前站点域名拼接 \`/auth/callback\`，支持后台修改 |

> **自动发现规则（必须实现）**：
> 后端根据 \`OAUTH_ISSUER\` 自动请求 \`\${OAUTH_ISSUER}/.well-known/openid-configuration\`（例如 \`${issuer}/.well-known/openid-configuration\`）并缓存（如 1 小时），自动获取 \`authorization_endpoint\`、\`token_endpoint\`、\`userinfo_endpoint\`、\`jwks_uri\`、\`end_session_endpoint\`；RS256 验签公钥从 \`jwks_uri\` 自动拉取并按 \`kid\` 缓存；\`scope\` 默认 \`openid profile email\`、\`code_challenge_method=S256\`，均无需人工配置。

## 2. 在原本地登录页增加统一登录入口（保留原本地登录能力）
1. **保留业务系统原有的本地登录页与账号密码登录表单**，不在首页强制自动跳转。
2. 在**原本地登录页**（以及按需在导航栏登录入口）增加一个清晰的「使用统一认证登录 / SSO 登录」按钮或链接，用户点击后跳转 \`/login\` → \`\${authorization_endpoint}?client_id=${opts.clientId}&...\`；原本地账号仍可照常使用本地表单登录，两者无缝共存。
3. 未登录访问受保护页面时跳转至原本地登录页，并保存经过校验的站内相对路径 \`returnTo\`（严格校验以 \`/\` 开头且非 \`//\`，防止开放重定向），用户点击统一认证登录并在 \`/callback\` 校验通过后自动回跳 \`returnTo\`。

## 3. 新用户首次登录：绑定已有本地账号 / 注册新账号 & 后台解绑
请为本地用户建立第三方身份关联表（如 \`user_oauth_identities(id, user_id, provider, provider_sub, email, linked_at)\`，对 \`(provider, provider_sub)\` 建唯一索引），并在 \`/callback\` 验签拿到 \`sub\`、\`email\`、\`email_verified\`、\`name\` 后严格执行以下流程：

1. **已绑定老用户**：按 \`(provider, sub)\` 查到绑定记录 → 校验本地账号状态为 \`active\` → 直接签发本地会话并跳转 \`returnTo\`。
2. **首次登录新用户（未找到 \`sub\` 绑定）**：
   - 将已校验的 OIDC 身份摘要存入**服务端一次性临时缓存**（如 \`oauth_pending:<random_token>\`，10 分钟 TTL，严禁信任前端提交的 \`sub\` 或 \`email_verified\`），跳转至「账号绑定 / 注册引导页」，提供两个选项：
     - **绑定已有本地账号**：用户输入原有本地邮箱/用户名与本地密码，后端校验密码与账号状态通过后，写入 \`user_oauth_identities\` 关联、销毁临时凭证并签发本地会话（若 OIDC 邮箱已验证且命中本地已有邮箱，可默认选中「绑定已有账号」页签）。
     - **注册新本地账号**：自动预填 OIDC 返回的 \`name\` 与 \`email\`（可选允许设置本地备用密码）；若邮箱已被占用必须返回 \`409\` 并引导切换至「绑定已有本地账号」；新注册用户固定为普通角色（严禁提权为管理员），创建后写入 \`user_oauth_identities\`、销毁临时凭证并签发本地会话。
3. **后台解绑与用户管理**：
   - 在业务系统后台「用户管理」列表/详情中展示每个用户已绑定的 OIDC 账号（来源、\`provider_sub\`、邮箱、绑定时间），并提供**「解除绑定」**接口（如 \`DELETE /api/admin/users/:id/oauth-identities/:linkId\`）与操作按钮。
   - **防锁死校验**：解绑前后端必须检查该用户是否仍保留至少 1 种其他登录方式（本地密码、其他第三方绑定、Passkey 或邮箱验证码等）；若这是唯一登录入口则拒绝解绑（返回 \`400\` 提示先设置本地密码）。解绑后该用户再次通过 OIDC 登录将重新提示绑定或注册。

## 4. 安全与实现硬性要求
1. **PKCE S256 + CSRF 防护**：每次 \`/login\` 生成高熵随机 \`state\`、\`nonce\`、\`code_verifier\`，将三者存入 \`HttpOnly; SameSite=Lax\` Cookie 或服务端 Session（5 分钟 TTL），\`/callback\` 校验通过后立即消费销毁。
2. **ID Token 校验**：使用从 \`jwks_uri\` 获取的 RS256 公钥校验 \`id_token\` 签名、\`iss\`、\`aud === OAUTH_CLIENT_ID\`、\`exp\` 与 \`nonce\`，再调用 \`userinfo_endpoint\` 获取最新资料。
3. **单点登出联动与 \`prompt=login\` 防退出后自动重登（必须实现）**：
   - 实现 \`/logout\`：先清除业务站本地会话与 Cookie，再默认重定向至 \`\${end_session_endpoint}?post_logout_redirect_uri=\${encodeURIComponent(本站首页或登录页完整URL)}\`（域名需与已登记 \`redirect_uri\` 同源），同步清除认证中心浏览器会话，彻底避免退出后再次点击 OAuth 登录时触发静默 SSO 自动登录。
   - \`/login\` 支持透传 \`prompt=login\`（或 \`max_age=0\`），用于「切换账号」或仅本地退出后的下次强制重新认证。
   - \`/login\`、\`/auth/callback\`、\`/logout\` 响应返回 \`Cache-Control: no-store, no-cache, must-revalidate, private\`，并在反代/CDN（如阿里云 ESA / Cloudflare / Nginx）层跳过缓存。
4. **（可选）即时封禁 Webhook**：若业务需要即时踢下线，新增 \`POST /webhooks/oauth-events\`，使用 \`X-Wimotek-Signature-256\`（HMAC-SHA256 恒定时间比对）验签并在收到 \`user.banned\` 时清理该用户本地会话。

## 5. 执行交付清单（AI 完成前逐项自检）
- [ ] 已在后台设置与 \`.env.example\` 中提供上述 **4 个配置项**，其余 OIDC 端点与 JWKS 均通过 \`/.well-known/openid-configuration\` 自动拉取缓存。
- [ ] 已实现 \`/login\`（支持 \`prompt=login\`）、\`/callback\`、\`/logout\`（携带 \`post_logout_redirect_uri\` 跳转 \`end_session_endpoint\`）与 PKCE S256 校验。
- [ ] 已保留原本地登录页与表单，并在原本地登录页清晰增加统一认证登录按钮/链接。
- [ ] 首次 OIDC 登录的新用户可选择 **绑定已有本地账号** 或 **注册新账号**，且后台用户管理支持安全 **解绑**。
- [ ] 全程零硬编码密钥、所有重定向校验站内相对路径、新改动通过构建/类型检查。`;
  }

  return `# Task 2: Integrate wimotek/Oauth Unified SSO (OIDC 1.0 + PKCE S256)

You are a senior full-stack security engineer. Detect this repository's stack (Next.js / React / Vue / Express / Go / Python / Java / PHP) and implement **wimotek/Oauth** authentication, admin settings, a unified SSO button on the existing local login page, and first-time user bind/register + admin unlink cleanly.

## 1. Backend Admin Settings (Exactly 4 Configurable Parameters — Auto-Discover Everything Else)
Expose **only these 4 configuration parameters** in the app's admin settings and \`.env.example\`:

| # | Env / Admin Setting | Reference Value | Notes |
| :- | :--- | :--- | :--- |
| 1 | \`OAUTH_ISSUER\` | \`${issuer}\` | **The only OIDC URL admins need to enter** |
| 2 | \`OAUTH_CLIENT_ID\` | \`${opts.clientId}\` | OAuth Client ID (also selects the hosted login theme) |
| 3 | \`OAUTH_CLIENT_SECRET\` | Server env / encrypted DB | **Never hardcode in git or expose to browsers** |
| 4 | \`OAUTH_REDIRECT_URI\` | \`${opts.redirectUri}\` | Defaults to \`<origin>/auth/callback\`, editable in admin |

> **Mandatory OIDC Auto-Discovery**:
> Automatically fetch and cache \`\${OAUTH_ISSUER}/.well-known/openid-configuration\` (e.g., \`${issuer}/.well-known/openid-configuration\`) to resolve \`authorization_endpoint\`, \`token_endpoint\`, \`userinfo_endpoint\`, \`jwks_uri\`, and \`end_session_endpoint\`. Fetch RS256 public keys dynamically from \`jwks_uri\` by \`kid\`. Default \`scope\` to \`openid profile email\` and \`code_challenge_method=S256\`. Do **not** ask admins to manually configure individual endpoints.

## 2. Add Unified SSO Login Entry on the Existing Local Login Page
1. **Preserve the application's existing local login page and username/password form** without forcing an auto-redirect on the home page.
2. Add a clear **"Sign in with SSO / ${opts.appName}"** button or link directly on the **existing local login page** (and optionally in the header) pointing to \`/login\` -> \`\${authorization_endpoint}?client_id=${opts.clientId}&...\`, allowing existing local-password users and SSO users to coexist seamlessly.
3. Unauthenticated visits to protected routes redirect to the existing local login page while preserving a validated relative \`returnTo\` path (must start with \`/\` and not \`//\`) to redirect back after \`/callback\`.

## 3. First-Time OIDC Users: Bind Existing Local Account / Register New Account & Admin Unlink
Create an identity link table \`user_oauth_identities(id, user_id, provider, provider_sub, email, linked_at)\` with a unique index on \`(provider, provider_sub)\`. After \`/callback\` verifies the ID token and fetches \`sub\`, \`email\`, \`email_verified\`, \`name\`:

1. **Returning bound user**: Match \`(provider, sub)\` -> verify user status is \`active\` -> issue local session and redirect to \`returnTo\`.
2. **First-time OIDC user (no \`sub\` match)**:
   - Store the verified OIDC profile in a **server-side single-use cache entry** (\`oauth_pending:<random_token>\`, 10-minute TTL; never trust client-supplied \`sub\` or \`email_verified\`) and render an onboarding screen with two choices:
     - **Bind Existing Local Account**: Verify local email/username + local password -> insert \`user_oauth_identities\` link -> consume pending token -> issue local session (default to this tab if \`email_verified === true\` matches an existing local user).
     - **Register New Account**: Pre-fill \`name\` & \`email\` (optional local password); return \`409\` and switch to Bind if the email already exists; always create as standard non-admin role -> insert \`user_oauth_identities\` -> consume pending token -> issue local session.
3. **Admin Unlinking**:
   - Display each user's bound OIDC identities in Admin User Management with an **Unlink** action (\`DELETE /api/admin/users/:id/oauth-identities/:linkId\`).
   - **Lockout safeguard**: Refuse unlinking (HTTP \`400\`) if it would remove the user's sole remaining login method (must retain a local password, another identity, passkey, or email OTP). After unlinking, the next OIDC login prompts bind/register again.

## 4. Security & Verification Checklist
- [ ] Exactly **4 admin config parameters** exposed; all OIDC endpoints & JWKS auto-discovered from \`/.well-known/openid-configuration\`.
- [ ] Authorization Code + **PKCE (\`S256\`)** + random \`state\` & \`nonce\` stored in \`HttpOnly\` cookie/session (5m TTL, single-use).
- [ ] RS256 ID Token signature, \`iss\`, \`aud\`, \`exp\`, and \`nonce\` verified server-side.
- [ ] Existing local login page preserved with a clear SSO login button/link pointing to \`/login\` (supporting \`prompt=login\` / \`max_age=0\` for account switching or forced re-authentication).
- [ ] \`/logout\` clears local session/cookies and redirects to \`\${end_session_endpoint}?post_logout_redirect_uri=...\` so subsequent logins do not silently auto-login; auth/logout routes emit \`Cache-Control: no-store, no-cache, must-revalidate, private\` and bypass CDN/proxy cache.
- [ ] First-time OIDC bind/register flow and safe admin unlink implemented with zero hardcoded secrets.`;
}

export function buildAiCombinedHandoffMarkdown(opts: {
  issuerUrl: string;
  clientId: string;
  appName: string;
  redirectUri: string;
  currentTheme: LoginThemeConfig;
  locale: Locale;
  loginEntryMode?: AiLoginEntryMode;
  oneTimeSubmitUrl: string;
  expiresAtIso: string;
  expiresInMinutes?: number;
}): string {
  const isZh = opts.locale === 'zh-CN' || opts.locale === 'zh-TW';
  const prompt1 = buildAiThemeSyncPrompt({
    issuerUrl: opts.issuerUrl,
    clientId: opts.clientId,
    appName: opts.appName,
    currentTheme: opts.currentTheme,
    locale: opts.locale,
    oneTimeSubmitUrl: opts.oneTimeSubmitUrl,
    oneTimeExpiresMinutes: opts.expiresInMinutes || 30,
  });
  const effectiveEntryMode: AiLoginEntryMode =
    opts.loginEntryMode || (opts.currentTheme.oauthIdpOnly ? 'oauth_idp_only' : 'button_trigger');
  const prompt2 = buildAiIntegrationPrompt({
    issuerUrl: opts.issuerUrl,
    clientId: opts.clientId,
    appName: opts.appName,
    redirectUri: opts.redirectUri,
    locale: opts.locale,
    loginEntryMode: effectiveEntryMode,
  });

  if (isZh) {
    return `# wimotek/Oauth AI 一键对接与样式同步指令包（用后即焚）

> **目标应用**：\`${opts.appName}\` (\`client_id: ${opts.clientId}\`)
> **临时权限范围**：仅允许修改 \`${opts.clientId}\` 对应的托管登录页样式（无法访问其他站点、密钥或用户数据）
> **有效期至**：\`${opts.expiresAtIso}\`
> **用后即焚说明**：读取本链接不会消耗密钥；当你调用下方 \`POST ${opts.oneTimeSubmitUrl}\` 成功提交样式（HTTP 200）后，该临时密钥将**立即永久销毁**。

---

${prompt2}

---

${prompt1}
`;
  }

  return `# wimotek/Oauth AI Integration & Burn-After-Use Theme Sync Pack

> **Target Application**: \`${opts.appName}\` (\`client_id: ${opts.clientId}\`)
> **Scoped Permission**: Strictly limited to updating the hosted login theme for \`${opts.clientId}\` only
> **Expires At**: \`${opts.expiresAtIso}\`
> **Burn-After-Use**: Reading this document does NOT consume the token. As soon as you successfully submit the theme via \`POST ${opts.oneTimeSubmitUrl}\` (HTTP 200), the temporary token is **permanently burned**.

---

${prompt2}

---

${prompt1}
`;
}

const KNOWN_THEME_KEYS: ReadonlyArray<keyof LoginThemeConfig> = [
  'layout',
  'surfaceMode',
  'brandTitle',
  'brandSubtitle',
  'heroTitle',
  'heroSubtitle',
  'logoUrl',
  'primaryColor',
  'backgroundColor',
  'cardColor',
  'textColor',
  'borderRadius',
  'fontFamily',
  'socialLayout',
  'footerText',
  'customCss',
  'cleanCardMode',
  'oauthIdpOnly',
];

export type ThemeJsonImportResult =
  | { ok: true; theme: LoginThemeConfig; matchedKeys: string[] }
  | { ok: false; error: string };

/**
 * Parses a login theme JSON pasted from AI output, a saved `.json` file,
 * a Markdown ```json``` block, an API response (`{ theme: {...} }`),
 * or a `curl -d '{...}'` snippet, and normalizes/sanitizes all fields.
 */
export function parseImportedLoginThemeJson(raw: string, baseTheme?: LoginThemeConfig): ThemeJsonImportResult {
  const trimmed = (raw || '').trim();
  if (!trimmed) {
    return { ok: false, error: 'Please paste a theme JSON object or upload a .json file.' };
  }

  const candidates: string[] = [trimmed];

  // Extract fenced ```json ... ``` or ``` ... ``` block if present
  const fenceMatch = trimmed.match(/```(?:json)?\s*([\s\S]*?)```/i);
  if (fenceMatch && fenceMatch[1]) {
    candidates.unshift(fenceMatch[1].trim());
  }

  // Extract outermost { ... } block (handles curl -d '{...}' or surrounding prose)
  const firstBrace = trimmed.indexOf('{');
  const lastBrace = trimmed.lastIndexOf('}');
  if (firstBrace !== -1 && lastBrace > firstBrace) {
    candidates.push(trimmed.slice(firstBrace, lastBrace + 1));
  }

  let parsed: unknown = null;
  let parseSucceeded = false;
  for (const candidate of candidates) {
    try {
      parsed = JSON.parse(candidate);
      parseSucceeded = true;
      break;
    } catch {
      // try next extraction candidate
    }
  }

  if (!parseSucceeded || !parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    return { ok: false, error: 'Invalid JSON format. Expected a JSON object containing theme properties.' };
  }

  let obj = parsed as Record<string, unknown>;
  if (obj.theme && typeof obj.theme === 'object' && !Array.isArray(obj.theme)) {
    obj = obj.theme as Record<string, unknown>;
  } else if (obj.loginTheme && typeof obj.loginTheme === 'object' && !Array.isArray(obj.loginTheme)) {
    obj = obj.loginTheme as Record<string, unknown>;
  }

  const matchedKeys = KNOWN_THEME_KEYS.filter((k) => Object.prototype.hasOwnProperty.call(obj, k));
  if (matchedKeys.length === 0) {
    return {
      ok: false,
      error: 'No recognized LoginThemeConfig fields found (e.g. layout, primaryColor, backgroundColor, brandTitle).',
    };
  }

  const merged: Partial<LoginThemeConfig> = { ...(baseTheme || DEFAULT_LOGIN_THEME) };
  for (const key of matchedKeys) {
    const val = obj[key];
    if (key === 'cleanCardMode' && typeof val === 'boolean') {
      merged.cleanCardMode = val;
    } else if (key === 'oauthIdpOnly' && typeof val === 'boolean') {
      merged.oauthIdpOnly = val;
    } else if (typeof val === 'string') {
      (merged as Record<string, unknown>)[key] = val;
    }
  }

  return {
    ok: true,
    theme: normalizeLoginTheme(merged),
    matchedKeys,
  };
}

