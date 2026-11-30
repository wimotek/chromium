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
  if (!trimmed) return true;
  if (trimmed.startsWith('/') && !trimmed.startsWith('//')) return true;
  try {
    const parsed = new URL(trimmed);
    return parsed.protocol === 'https:' || parsed.protocol === 'http:';
  } catch {
    return false;
  }
}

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

export type AiLoginEntryMode = 'direct_redirect' | 'button_trigger';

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
      if (isLocalHostname(parsedIssuer.hostname) && !isLocalHostname(parsedBrowser.hostname)) {
        return fallbackOrigin;
      }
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
  "customCss": "[data-wimotek-login-card] { box-shadow: 0 20px 50px rgba(0,0,0,0.08); }"
}
\`\`\`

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
  "customCss": "[data-wimotek-login-card] { box-shadow: 0 20px 50px rgba(0,0,0,0.08); }"
}
\`\`\`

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

export function buildAiIntegrationPrompt(opts: {
  issuerUrl: string;
  clientId: string;
  appName: string;
  redirectUri: string;
  locale: Locale;
  loginEntryMode?: AiLoginEntryMode;
}): string {
  const issuer = resolveEffectiveIssuerUrl(opts.issuerUrl);
  const isZh = opts.locale === 'zh-CN' || opts.locale === 'zh-TW';
  const entryMode: AiLoginEntryMode = opts.loginEntryMode || 'direct_redirect';

  if (isZh) {
    const defaultModeLabel =
      entryMode === 'direct_redirect'
        ? '方式 A · 直接跳转统一登录页（`direct_redirect`）'
        : '方式 B · 在原本地登录页增加统一登录入口（`local_button`）';

    return `# 任务 2：为当前项目完整集成 wimotek/Oauth 统一登录（OIDC 1.0 + PKCE S256）

你是一名资深全栈安全工程师。请先识别当前项目的技术栈（Next.js / React / Vue / Express / Go / Python / Java / PHP 等），再严格按以下规范落地 **wimotek/Oauth** 统一身份认证、后台配置、入口模式切换以及新用户绑定/注册与解绑功能。

## 1. 业务系统后台需配置的参数（仅需 5 项，其余全部自动获取）
请在业务系统后台「认证设置 / OAuth 配置」与 \`.env.example\` 中**只暴露以下 5 个配置项**，不要让管理员手动填写其他 OIDC 端点：

| # | 环境变量 / 后台配置项 | 当前参考值 | 说明 |
| :- | :--- | :--- | :--- |
| 1 | \`OAUTH_ISSUER\`（认证中心地址） | \`${issuer}\` | **唯一需要填写的认证中心地址** |
| 2 | \`OAUTH_CLIENT_ID\`（应用 ID） | \`${opts.clientId}\` | 当前业务站对应的 Client ID（决定托管登录页主题） |
| 3 | \`OAUTH_CLIENT_SECRET\`（应用密钥） | 后台密文或环境变量读取 | **严禁硬编码到代码仓库或暴露给前端浏览器** |
| 4 | \`OAUTH_REDIRECT_URI\`（回调地址） | \`${opts.redirectUri}\` | 默认按当前站点域名拼接 \`/auth/callback\`，支持后台修改 |
| 5 | \`OAUTH_LOGIN_MODE\`（登录入口方式） | \`${entryMode === 'direct_redirect' ? 'direct_redirect' : 'local_button'}\` | 业务后台创建切换设置：**方式 A（直接跳转）** / **方式 B（原本地登录页加入口）** |

> **自动发现规则（必须实现）**：
> 后端根据 \`OAUTH_ISSUER\` 自动请求 \`\${OAUTH_ISSUER}/.well-known/openid-configuration\`（例如 \`${issuer}/.well-known/openid-configuration\`）并缓存（如 1 小时），自动获取 \`authorization_endpoint\`、\`token_endpoint\`、\`userinfo_endpoint\`、\`jwks_uri\`、\`end_session_endpoint\`；RS256 验签公钥从 \`jwks_uri\` 自动拉取并按 \`kid\` 缓存；\`scope\` 默认 \`openid profile email\`、\`code_challenge_method=S256\`，均无需人工配置。

## 2. 为被集成网站后台创建两种登录入口方式（方式 A / 方式 B 切换设置）
请在被集成的业务系统后台「认证设置」中**创建「登录入口方式」切换设置**（初始默认可设为 **${defaultModeLabel}**，由业务站管理员在后台自由选择并实时生效），两种方式均需完整实现：

- **方式 A · 直接跳转统一登录页（\`direct_redirect\`）**：
  1. **禁止生成多余的「点击登录」空白中间页**。未登录访问首页（\`/\`）或任意受保护页面时，服务端中间件 / 路由守卫直接 \`302\`（或前端 \`window.location.replace('/login')\`）发起 OIDC 授权并跳转至 \`\${authorization_endpoint}?client_id=${opts.clientId}&...\`。
  2. 自动跳转前保存原站内相对路径 \`returnTo\`（严格校验以 \`/\` 开头且非 \`//\`，防止开放重定向），回调成功后自动回跳。
  3. **防止重定向死循环**：用户主动点击退出登录后停留在静态 \`/logged-out\` 页（或 \`/callback\` 出错时停留在错误提示页），此时不自动跳转，仅提供「重新登录」链接。

- **方式 B · 在原本地登录页增加统一登录链接或按钮（\`local_button\`）**：
  1. **保留业务系统原有的本地登录页与账号密码登录表单**，不在首页强制跳转。
  2. 在**原本地登录页**（以及按需在导航栏登录入口）增加一个清晰的「使用统一认证登录 / SSO 登录」按钮或链接，用户点击后跳转 \`/login\` → \`\${authorization_endpoint}?client_id=${opts.clientId}&...\`；原本地账号仍可照常使用本地表单登录。
  3. 未登录访问受保护页面时跳转至原本地登录页（携带安全相对路径 \`returnTo\`），由用户自主选择本地登录或点击统一认证登录。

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
3. **登出联动**：实现 \`/logout\` 清除本地会话并按需跳转 \`end_session_endpoint\`。
4. **（可选）即时封禁 Webhook**：若业务需要即时踢下线，新增 \`POST /webhooks/oauth-events\`，使用 \`X-Wimotek-Signature-256\`（HMAC-SHA256 恒定时间比对）验签并在收到 \`user.banned\` 时清理该用户本地会话。

## 5. 执行交付清单（AI 完成前逐项自检）
- [ ] 已在后台设置与 \`.env.example\` 中提供上述 **5 个配置项**，其余 OIDC 端点与 JWKS 均通过 \`/.well-known/openid-configuration\` 自动拉取缓存。
- [ ] 已实现 \`/login\`、\`/callback\`、\`/logout\`、\`/logged-out\` 与 PKCE S256 校验。
- [ ] 后台设置可实时切换 **方式 A（直接跳转）** 与 **方式 B（原本地登录页增加统一登录按钮/链接）**。
- [ ] 首次 OIDC 登录的新用户可选择 **绑定已有本地账号** 或 **注册新账号**，且后台用户管理支持安全 **解绑**。
- [ ] 全程零硬编码密钥、所有重定向校验站内相对路径、新改动通过构建/类型检查。`;
  }

  const defaultModeLabelEn =
    entryMode === 'direct_redirect'
      ? 'Mode A · Direct Auto-Redirect (`direct_redirect`)'
      : 'Mode B · Add SSO Button/Link on Existing Local Login Page (`local_button`)';

  return `# Task 2: Integrate wimotek/Oauth Unified SSO (OIDC 1.0 + PKCE S256)

You are a senior full-stack security engineer. Detect this repository's stack (Next.js / React / Vue / Express / Go / Python / Java / PHP) and implement **wimotek/Oauth** authentication, admin settings, login-mode switching, and new-user bind/register + admin unlink cleanly.

## 1. Backend Admin Settings (Exactly 5 Configurable Parameters — Auto-Discover Everything Else)
Expose **only these 5 configuration parameters** in the app's admin settings and \`.env.example\`:

| # | Env / Admin Setting | Reference Value | Notes |
| :- | :--- | :--- | :--- |
| 1 | \`OAUTH_ISSUER\` | \`${issuer}\` | **The only OIDC URL admins need to enter** |
| 2 | \`OAUTH_CLIENT_ID\` | \`${opts.clientId}\` | OAuth Client ID (also selects the hosted login theme) |
| 3 | \`OAUTH_CLIENT_SECRET\` | Server env / encrypted DB | **Never hardcode in git or expose to browsers** |
| 4 | \`OAUTH_REDIRECT_URI\` | \`${opts.redirectUri}\` | Defaults to \`<origin>/auth/callback\`, editable in admin |
| 5 | \`OAUTH_LOGIN_MODE\` | \`${entryMode === 'direct_redirect' ? 'direct_redirect' : 'local_button'}\` | Admin toggle between **Mode A** and **Mode B** |

> **Mandatory OIDC Auto-Discovery**:
> Automatically fetch and cache \`\${OAUTH_ISSUER}/.well-known/openid-configuration\` (e.g., \`${issuer}/.well-known/openid-configuration\`) to resolve \`authorization_endpoint\`, \`token_endpoint\`, \`userinfo_endpoint\`, \`jwks_uri\`, and \`end_session_endpoint\`. Fetch RS256 public keys dynamically from \`jwks_uri\` by \`kid\`. Default \`scope\` to \`openid profile email\` and \`code_challenge_method=S256\`. Do **not** ask admins to manually configure individual endpoints.

## 2. Create Two Login Entry Modes in the Integrated Website's Admin Settings
Build a live **Login Entry Mode** selector in the integrated application's Admin Settings so site admins can freely switch between **Mode A** and **Mode B** at runtime (initial default: **${defaultModeLabelEn}**):

- **Mode A · Direct Auto-Redirect (\`direct_redirect\`)**:
  1. **Do NOT create an unnecessary blank splash page with only a single "Sign in" button.**
  2. When an unauthenticated visitor opens \`/\` or any protected route, immediately redirect (\`302\` or \`window.location.replace('/login')\`) to \`\${authorization_endpoint}?client_id=${opts.clientId}&...\`.
  3. Preserve a validated relative \`returnTo\` path (must start with \`/\` and not \`//\`) and restore it after \`/callback\`.
  4. Prevent redirect loops: after explicit \`/logout\` or on callback error, render a static \`/logged-out\` or error screen with a "Sign in again" link.

- **Mode B · Add SSO Button / Link on Existing Local Login Page (\`local_button\`)**:
  1. **Preserve the application's existing local login page and username/password form** without forcing an auto-redirect.
  2. Add a clear **"Sign in with SSO / ${opts.appName}"** button or link directly on the **existing local login page** (and optionally in the header) pointing to \`/login\` -> \`\${authorization_endpoint}?client_id=${opts.clientId}&...\`, allowing existing local-password users and SSO users to coexist seamlessly.
  3. Unauthenticated visits to protected routes redirect to the local login page with a validated relative \`returnTo\` path.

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
- [ ] Exactly **5 admin config parameters** exposed; all OIDC endpoints & JWKS auto-discovered from \`/.well-known/openid-configuration\`.
- [ ] Authorization Code + **PKCE (\`S256\`)** + random \`state\` & \`nonce\` stored in \`HttpOnly\` cookie/session (5m TTL, single-use).
- [ ] RS256 ID Token signature, \`iss\`, \`aud\`, \`exp\`, and \`nonce\` verified server-side.
- [ ] Admin settings switch seamlessly between **Mode A** and **Mode B** (existing local login page + SSO link/button).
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
  const prompt2 = buildAiIntegrationPrompt({
    issuerUrl: opts.issuerUrl,
    clientId: opts.clientId,
    appName: opts.appName,
    redirectUri: opts.redirectUri,
    locale: opts.locale,
    loginEntryMode: opts.loginEntryMode,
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

  const fenceMatch = trimmed.match(/```(?:json)?\s*([\s\S]*?)```/i);
  if (fenceMatch && fenceMatch[1]) {
    candidates.unshift(fenceMatch[1].trim());
  }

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
    if (typeof val === 'string') {
      (merged as Record<string, unknown>)[key] = val;
    }
  }

  return {
    ok: true,
    theme: normalizeLoginTheme(merged),
    matchedKeys,
  };
}

