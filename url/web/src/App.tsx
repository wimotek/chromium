import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import {
  Activity,
  AlertTriangle,
  ChevronDown,
  ChevronRight,
  Code2,
  Cpu,
  Eye,
  EyeOff,
  FileCode2,
  Globe,
  Globe2,
  Link2,
  Lock,
  LogOut,
  Mail,
  Pencil,
  Plug,
  RotateCcw,
  Save,
  Send,
  Settings,
  ShieldCheck,
  SlidersHorizontal,
  Unplug,
  UserCheck,
  UserPlus,
  Users,
  X,
} from 'lucide-react';
import {
  AntiBotCaptcha,
  EMPTY_ANTIBOT_SOLUTION,
  type AntiBotChallengePayload,
  type AntiBotSolution,
} from './components/AntiBotCaptcha';
import { DomainsPanel, type ProductionDomain } from './components/DomainsPanel';
import { UsersPanel, type ProductionTierPolicy, type ProductionUser } from './components/UsersPanel';
import { ApiMcpPanel, type ProductionApiKey } from './components/ApiMcpPanel';
import { useToastSetter } from './lib/toast';
import { setInMemoryAuthToken } from './lib/authFetch';
import {
  AuditBackupPanel,
  type ProductionAuditLog,
  type ProductionBackupFile,
  type ProductionCronTask,
} from './components/AuditBackupPanel';
import {
  LinksPanel,
  type ProductionLinkGroup,
  type ProductionShortLink,
  type ProductionUserQuota,
} from './components/LinksPanel';

interface SetupStatus {
  initialized: boolean;
  locked: boolean;
  oauth_active: boolean;
  oauth_auto_redirect: boolean;
  oauth_login_mode?: 'direct_redirect' | 'local_button';
  oauth_issuer_url: string;
  oauth_client_id: string;
  admin_path: string;
  antibot_mode: 'builtin' | 'turnstile' | 'off';
  turnstile_site_key: string;
  allow_registration?: boolean;
  require_email_verification?: boolean;
  smtp_configured?: boolean;
}

interface AuthUser {
  id: string;
  email: string;
  name: string;
  role: 'super_admin' | 'admin' | 'member';
  tier: string;
  status: string;
  auth_provider: string;
  email_verified?: boolean;
  emailVerified?: boolean;
  oauthBound?: boolean;
  hasLocalPassword?: boolean;
  apiMcpAccess?: 'inherit' | 'enabled' | 'disabled';
  canUseApiMcp?: boolean;
}

interface PendingOAuth {
  sub: string;
  email: string;
  name: string;
  existingLocalAccount: boolean;
  allowRegistration: boolean;
}

interface ReferrerSite {
  host: string;
  channel: string;
  clicks: number;
  uniqueVisitors: number;
  share: number;
}

interface ClickLog {
  id: string;
  slug?: string;
  domain?: string;
  referrerHost: string;
  referrerUrl: string;
  channel: string;
  countryCode: string;
  region: string;
  device: string;
  redirectCode?: number;
  timestamp: string;
}

interface InterstitialConfig {
  preset: 'safety_gate' | 'branded_countdown' | 'minimal_fast' | 'promo_wechat';
  countdown_seconds: number;
  brand_name: string;
  headline: string;
  subtitle: string;
  cta_text: string;
  safety_tip: string;
  primary_color: string;
  show_target_url: boolean;
  show_security_badge: boolean;
  show_wechat_tip: boolean;
  use_custom_html: boolean;
  custom_html: string;
}

interface InvalidInterstitialConfig {
  enabled: boolean;
  preset: 'maintenance_clean' | 'service_alert' | 'minimal_notice' | 'brand_recovery';
  brand_name: string;
  headline: string;
  subtitle: string;
  status_note: string;
  retry_text: string;
  support_contact: string;
  primary_color: string;
  show_error_reason: boolean;
  show_target_url: boolean;
  show_direct_link: boolean;
  use_custom_html: boolean;
  custom_html: string;
}

interface SettingsState {
  issuerUrl: string;
  adminPath: string;
  rootRedirectEnabled: boolean;
  rootRedirectUrl: string;
  oauthEnabled: boolean;
  oauthConfigured: boolean;
  oauthSecretHint?: string;
  oauthWebhookSecretConfigured?: boolean;
  oauthAutoRedirect: boolean;
  oauthLoginMode?: 'direct_redirect' | 'local_button';
  oauthIssuerUrl: string;
  oauthClientId: string;
  oauthRedirectUri: string;
  antiBotMode: 'builtin' | 'turnstile' | 'off';
  turnstileSiteKey: string;
  loginRateLimitMax: number;
  loginRateLimitWindowMin: number;
  redirectRateLimitPerMin: number;
  blockedRequestsCount: number;
  allowRegistration?: boolean;
  smtpHost?: string;
  smtpPort?: number;
  smtpEncryption?: 'starttls' | 'ssl' | 'none';
  smtpUsername?: string;
  smtpFrom?: string;
  smtpFromName?: string;
  smtpPasswordConfigured?: boolean;
  smtpConfigured?: boolean;
  seoIndexNowKey?: string;
  autoHealthCheckEnabled?: boolean;
  autoCheckOnCreate?: boolean;
  healthCheckTimeoutSec?: number;
  invalidInterstitial?: InvalidInterstitialConfig;
}

const SMTP_PRESETS: {
  id: string;
  label: string;
  host: string;
  port: number;
  encryption: 'starttls' | 'ssl' | 'none';
  hint: string;
}[] = [
  { id: 'qq', label: 'QQ 邮箱', host: 'smtp.qq.com', port: 465, encryption: 'ssl', hint: '请使用 QQ 邮箱设置中生成的 16 位授权码作为密码' },
  { id: '163', label: '网易 163', host: 'smtp.163.com', port: 465, encryption: 'ssl', hint: '请在网易邮箱 POP3/SMTP 设置中开启并获取授权密码' },
  { id: 'exmail', label: '腾讯企业邮', host: 'smtp.exmail.qq.com', port: 465, encryption: 'ssl', hint: '支持企业域名发信，需在成员安全设置中开启客户端专用密码' },
  { id: 'aliyun', label: '阿里企业邮', host: 'smtp.qiye.aliyun.com', port: 465, encryption: 'ssl', hint: '发件人地址需与登录账号一致' },
  { id: 'gmail', label: 'Gmail', host: 'smtp.gmail.com', port: 587, encryption: 'starttls', hint: '请使用 Google 账号「应用专用密码 (App Password)」' },
  { id: 'resend', label: 'Resend', host: 'smtp.resend.com', port: 465, encryption: 'ssl', hint: '账号填写 resend，密码填写 Resend API Key' },
];

type Tab = 'links' | 'analytics' | 'domains' | 'interstitial' | 'users' | 'api_mcp' | 'audit_cron' | 'settings';

const PRESETS: { id: InterstitialConfig['preset']; label: string; desc: string; defaults: Partial<InterstitialConfig> }[] = [
  {
    id: 'safety_gate',
    label: '安全外链确认页（知乎/GitHub）',
    desc: '提示离开本站并展示目标域名与 HTTPS 安全标识',
    defaults: {
      countdown_seconds: 3,
      headline: '您即将离开当前站点，前往外部链接',
      subtitle: '请确认目标网站域名可信，谨防钓鱼与账号风险。',
      cta_text: '继续前往目标网站',
      safety_tip: '安全提示：目标链接已通过协议校验，请勿在陌生页面输入敏感密码。',
      primary_color: '#2563EB',
      show_target_url: true,
      show_security_badge: true,
      show_wechat_tip: false,
    },
  },
  {
    id: 'branded_countdown',
    label: '品牌倒计时过渡页',
    desc: '品牌标题 + 动态进度条倒计时自动跳转',
    defaults: {
      countdown_seconds: 4,
      headline: '正在为您安全跳转至目标页面',
      subtitle: '精选链接高速直达，马上呈现完整内容。',
      cta_text: '立即前往',
      safety_tip: '由 wimotek/url 提供企业级短链安全加速服务。',
      primary_color: '#2563EB',
      show_target_url: true,
      show_security_badge: true,
      show_wechat_tip: false,
    },
  },
  {
    id: 'minimal_fast',
    label: '极简高速跳转页（Linear 风格）',
    desc: '清爽无冗余，1-2 秒自动直达目标页面',
    defaults: {
      countdown_seconds: 2,
      headline: '正在跳转…',
      subtitle: '如果浏览器未自动跳转，请点击下方按钮。',
      cta_text: '手动跳转',
      safety_tip: '',
      primary_color: '#0F172A',
      show_target_url: true,
      show_security_badge: false,
      show_wechat_tip: false,
    },
  },
  {
    id: 'promo_wechat',
    label: '微信防拦截 / 公告引导页',
    desc: '展示微信右上角在默认浏览器打开引导与活动公告',
    defaults: {
      countdown_seconds: 5,
      headline: '专属内容已准备就绪',
      subtitle: '如在微信内无法直接打开，请点击右上角选择“在默认浏览器中打开”。',
      cta_text: '立即打开链接',
      safety_tip: '公告：点击下方按钮即可直达官方页面。',
      primary_color: '#059669',
      show_target_url: true,
      show_security_badge: true,
      show_wechat_tip: true,
    },
  },
];

function escapeHtml(raw: string): string {
  return raw
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function buildPreviewHtml(cfg: InterstitialConfig): string {
  const color = /^#[0-9a-fA-F]{6}$/.test(cfg.primary_color) ? cfg.primary_color : '#2563EB';
  const targetUrl = 'https://wimotek.com/docs/short-links';
  const targetHost = 'wimotek.com';
  const base =
    cfg.use_custom_html && cfg.custom_html.trim()
      ? cfg.custom_html
      : `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"/><style>body{margin:0;min-height:100vh;display:flex;flex-direction:column;align-items:center;justify-content:center;padding:24px;font-family:system-ui,-apple-system,sans-serif;background:#f8fafc;color:#0f172a}.wx{width:100%;max-width:440px;margin-bottom:12px;padding:10px 14px;border-radius:10px;background:#0f172a;color:#fff;font-size:12px}.card{width:100%;max-width:440px;background:#fff;border:1px solid #e2e8f0;border-radius:12px;padding:28px;box-shadow:0 12px 30px rgba(15,23,42,.06)}.top{display:flex;justify-content:space-between;align-items:center;margin-bottom:16px;font-size:13px;font-weight:700}.badge{font-size:11px;color:#047857;background:#ecfdf5;border:1px solid #a7f3d0;padding:2px 8px;border-radius:6px}h1{margin:0 0 8px;font-size:18px}p{margin:0 0 16px;font-size:13px;color:#475569;line-height:1.6}.dest{padding:11px 12px;border-radius:8px;background:#f8fafc;border:1px solid #e2e8f0;font-family:monospace;font-size:12px;margin-bottom:14px;word-break:break-all}.tip{padding:10px 12px;border-radius:8px;background:#fffbeb;border:1px solid #fde68a;color:#92400e;font-size:12px;margin-bottom:16px}.btn{display:block;width:100%;box-sizing:border-box;text-align:center;padding:10px 16px;border-radius:8px;background:{{PRIMARY_COLOR}};color:#fff;text-decoration:none;font-size:13px;font-weight:600}</style></head><body>{{WECHAT_TIP_BLOCK}}<div class="card"><div class="top"><span>{{BRAND_NAME}}</span>{{SECURITY_BADGE}}</div><h1>{{HEADLINE}}</h1><p>{{SUBTITLE}}</p>{{TARGET_URL_BLOCK}}{{SAFETY_TIP_BLOCK}}<a class="btn" href="{{TARGET_URL}}">{{CTA_TEXT}} ({{COUNTDOWN}}s)</a></div></body></html>`;

  return base
    .replaceAll('{{BRAND_NAME}}', escapeHtml(cfg.brand_name))
    .replaceAll('{{TITLE}}', escapeHtml('目标页面示例'))
    .replaceAll('{{HEADLINE}}', escapeHtml(cfg.headline))
    .replaceAll('{{SUBTITLE}}', escapeHtml(cfg.subtitle))
    .replaceAll('{{CTA_TEXT}}', escapeHtml(cfg.cta_text))
    .replaceAll('{{SAFETY_TIP}}', escapeHtml(cfg.safety_tip))
    .replaceAll('{{TARGET_URL}}', escapeHtml(targetUrl))
    .replaceAll('{{TARGET_HOST}}', escapeHtml(targetHost))
    .replaceAll('{{SHORT_URL}}', escapeHtml('https://u.wimotek.com/demo'))
    .replaceAll('{{COUNTDOWN}}', String(cfg.countdown_seconds))
    .replaceAll('{{PRIMARY_COLOR}}', color)
    .replaceAll('{{SECURITY_BADGE}}', cfg.show_security_badge ? '<span class="badge">HTTPS 安全校验通过</span>' : '')
    .replaceAll('{{TARGET_URL_BLOCK}}', cfg.show_target_url ? `<div class="dest"><strong>${targetHost}</strong><br/>${targetUrl}</div>` : '')
    .replaceAll('{{SAFETY_TIP_BLOCK}}', cfg.safety_tip ? `<div class="tip">${escapeHtml(cfg.safety_tip)}</div>` : '')
    .replaceAll('{{WECHAT_TIP_BLOCK}}', cfg.show_wechat_tip ? '<div class="wx">如在微信内无法直接打开，请点击右上角选择“在默认浏览器中打开” ↗</div>' : '')
    .replaceAll('{{COUNTDOWN_SCRIPT}}', '');
}

const INVALID_PRESETS: {
  id: InvalidInterstitialConfig['preset'];
  label: string;
  desc: string;
  defaults: Partial<InvalidInterstitialConfig>;
}[] = [
  {
    id: 'maintenance_clean',
    label: '待恢复提示页（默认标准）',
    desc: '清晰告知目标网址暂时异常，支持重试与查看错误原因',
    defaults: {
      headline: '目标网址暂时无法访问，正在等待恢复',
      subtitle: '系统已检测到该短链指向的目标站点当前存在访问异常（如域名解析失败、连接超时或服务故障），为避免您的浏览器长时间卡顿，已自动拦截并展示此提示页。',
      status_note: '状态：目标站点待恢复 · 系统会自动定期复检，恢复后短链将自动恢复正常跳转。',
      retry_text: '重新尝试访问',
      support_contact: '如需协助，请联系链接发布者或站点管理员。',
      primary_color: '#D97706',
      show_error_reason: true,
      show_target_url: true,
      show_direct_link: true,
    },
  },
  {
    id: 'service_alert',
    label: '服务维护告警页（高对比）',
    desc: '醒目状态横幅 + 诊断详情卡片，适合技术团队与运维通告',
    defaults: {
      headline: '目标服务暂时不可用（待恢复）',
      subtitle: '目标页面当前无法正常响应请求。我们已自动标记该链接并持续监控可用性，待目标站点恢复后将自动重新启用。',
      status_note: '可用性检测异常 · 自动保护已启用（避免浏览器 60s+ 超时白屏）',
      retry_text: '刷新检测状态',
      support_contact: '技术支持：请稍后再试或联系管理员核实目标服务状态。',
      primary_color: '#DC2626',
      show_error_reason: true,
      show_target_url: true,
      show_direct_link: false,
    },
  },
  {
    id: 'minimal_notice',
    label: '极简失效提示页',
    desc: '轻量克制排版，只保留核心说明与重试按钮',
    defaults: {
      headline: '页面暂时无法打开',
      subtitle: '目标网址当前访问异常，请稍后再试。',
      status_note: '待恢复',
      retry_text: '重试',
      support_contact: '',
      primary_color: '#0F172A',
      show_error_reason: false,
      show_target_url: true,
      show_direct_link: false,
    },
  },
  {
    id: 'brand_recovery',
    label: '品牌公告 / 临时替换引导页',
    desc: '适合营销活动过期、官网维护或通知访客联系官方客服',
    defaults: {
      headline: '当前活动页面维护中，敬请期待恢复',
      subtitle: '您访问的链接目标页面暂时不可用，我们正在尽快处理并恢复服务。感谢您的理解与耐心等待。',
      status_note: '温馨提示：您可以收藏此短链，待目标页面恢复后即可直接访问。',
      retry_text: '再次检查',
      support_contact: '官方客服：support@wimotek.com',
      primary_color: '#2563EB',
      show_error_reason: false,
      show_target_url: true,
      show_direct_link: true,
    },
  },
];

function buildInvalidPreviewHtml(cfg: InvalidInterstitialConfig): string {
  const color = /^#[0-9a-fA-F]{6}$/.test(cfg.primary_color) ? cfg.primary_color : '#D97706';
  const targetUrl = 'https://expired-campaign.example.invalid/autumn';
  const targetHost = 'expired-campaign.example.invalid';
  const errorReason = '域名解析失败 (NXDOMAIN)';
  const checkedAt = '2026-11-28 18:45:00';
  const base =
    cfg.use_custom_html && cfg.custom_html.trim()
      ? cfg.custom_html
      : `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"/><style>body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;padding:24px;font-family:system-ui,-apple-system,sans-serif;background:#f8fafc;color:#0f172a}.card{width:100%;max-width:460px;background:#fff;border:1px solid #e2e8f0;border-radius:12px;padding:28px;box-shadow:0 12px 30px rgba(15,23,42,.06)}.top{display:flex;justify-content:space-between;align-items:center;margin-bottom:16px;font-size:13px;font-weight:700}.badge{font-size:11px;color:#b45309;background:#fffbeb;border:1px solid #fde68a;padding:2px 8px;border-radius:6px}h1{margin:0 0 8px;font-size:18px;line-height:1.4}p{margin:0 0 14px;font-size:13px;color:#475569;line-height:1.65}.note{padding:10px 12px;border-radius:8px;background:#fffbeb;border:1px solid #fde68a;color:#92400e;font-size:12px;margin-bottom:12px}.err{padding:10px 12px;border-radius:8px;background:#fef2f2;border:1px solid #fecaca;color:#991b1b;font-size:12px;font-family:monospace;margin-bottom:12px}.dest{padding:10px 12px;border-radius:8px;background:#f8fafc;border:1px solid #e2e8f0;font-family:monospace;font-size:12px;margin-bottom:14px;word-break:break-all;color:#334155}.actions{display:flex;flex-wrap:wrap;gap:8px}.btn{flex:1;min-width:140px;display:inline-block;text-align:center;padding:10px 16px;border-radius:8px;background:{{PRIMARY_COLOR}};color:#fff;text-decoration:none;font-size:13px;font-weight:600}.btn-sec{flex:1;min-width:140px;display:inline-block;text-align:center;padding:10px 16px;border-radius:8px;border:1px solid #cbd5e1;color:#334155;text-decoration:none;font-size:13px;font-weight:600}.foot{margin-top:16px;padding-top:12px;border-top:1px solid #f1f5f9;font-size:11px;color:#64748b}</style></head><body><div class="card"><div class="top"><span>{{BRAND_NAME}}</span><span class="badge">目标异常 · 待恢复</span></div><h1>{{HEADLINE}}</h1><p>{{SUBTITLE}}</p>{{STATUS_NOTE_BLOCK}}{{ERROR_REASON_BLOCK}}{{TARGET_URL_BLOCK}}<div class="actions"><a class="btn" href="javascript:void(0)">{{RETRY_TEXT}}</a>{{DIRECT_LINK_BUTTON}}</div>{{SUPPORT_CONTACT_BLOCK}}</div></body></html>`;

  return base
    .replaceAll('{{BRAND_NAME}}', escapeHtml(cfg.brand_name))
    .replaceAll('{{TITLE}}', escapeHtml('秋季活动页'))
    .replaceAll('{{HEADLINE}}', escapeHtml(cfg.headline))
    .replaceAll('{{SUBTITLE}}', escapeHtml(cfg.subtitle))
    .replaceAll('{{STATUS_NOTE}}', escapeHtml(cfg.status_note))
    .replaceAll('{{RETRY_TEXT}}', escapeHtml(cfg.retry_text))
    .replaceAll('{{SUPPORT_CONTACT}}', escapeHtml(cfg.support_contact))
    .replaceAll('{{TARGET_URL}}', escapeHtml(targetUrl))
    .replaceAll('{{TARGET_HOST}}', escapeHtml(targetHost))
    .replaceAll('{{SHORT_URL}}', escapeHtml('https://u.wimotek.com/autumn-promo'))
    .replaceAll('{{ERROR_REASON}}', escapeHtml(errorReason))
    .replaceAll('{{CHECKED_AT}}', escapeHtml(checkedAt))
    .replaceAll('{{PRIMARY_COLOR}}', color)
    .replaceAll('{{STATUS_NOTE_BLOCK}}', cfg.status_note ? `<div class="note">${escapeHtml(cfg.status_note)}</div>` : '')
    .replaceAll('{{ERROR_REASON_BLOCK}}', cfg.show_error_reason ? `<div class="err">检测原因：${escapeHtml(errorReason)} · 检测时间：${escapeHtml(checkedAt)}</div>` : '')
    .replaceAll('{{TARGET_URL_BLOCK}}', cfg.show_target_url ? `<div class="dest"><strong>${escapeHtml(targetHost)}</strong><br/>${escapeHtml(targetUrl)}</div>` : '')
    .replaceAll('{{DIRECT_LINK_BUTTON}}', cfg.show_direct_link ? `<a class="btn-sec" href="${escapeHtml(targetUrl)}" rel="noopener noreferrer">仍尝试直接打开原网址</a>` : '')
    .replaceAll('{{SUPPORT_CONTACT_BLOCK}}', cfg.support_contact ? `<div class="foot">${escapeHtml(cfg.support_contact)}</div>` : '');
}

/**
 * Pure Production Frontend Entry (Zero Simulation / Demo Code).
 * Connects directly to the embedded Go backend APIs.
 */
export default function App() {
  const [status, setStatus] = useState<SetupStatus | null>(null);
  const [user, setUser] = useState<AuthUser | null>(null);
  const [authChecked, setAuthChecked] = useState(false);
  const [activeTab, setActiveTab] = useState<Tab>('links');
  const [authMode, setAuthMode] = useState<'login' | 'register'>('login');

  // Pending OAuth onboarding state (bind existing local account or create new local account)
  const [pendingOAuth, setPendingOAuth] = useState<PendingOAuth | null>(null);
  const [oauthOnboardTab, setOauthOnboardTab] = useState<'bind' | 'register'>('register');
  const [oauthBindEmail, setOauthBindEmail] = useState('');
  const [oauthBindPassword, setOauthBindPassword] = useState('');
  const [oauthRegNickname, setOauthRegNickname] = useState('');
  const [oauthRegPassword, setOauthRegPassword] = useState('');
  const [oauthTrustDays, setOauthTrustDays] = useState<0 | 7 | 14 | 30>(14);
  const [oauthOnboardBusy, setOauthOnboardBusy] = useState(false);
  const [oauthOnboardError, setOauthOnboardError] = useState('');

  // Setup wizard states
  const [driver, setDriver] = useState<'sqlite3' | 'mysql'>('sqlite3');
  const [dsn, setDsn] = useState('/data/wimotek_url.db');
  const [redisEnabled, setRedisEnabled] = useState(false);
  const [redisAddr, setRedisAddr] = useState('127.0.0.1:6379');
  const [issuerUrl, setIssuerUrl] = useState(window.location.origin);
  const [adminPath, setAdminPath] = useState('/admin');
  const [adminEmail, setAdminEmail] = useState('');
  const [adminPassword, setAdminPassword] = useState('');
  const [feedback, setFeedback] = useState('');

  // Login + Registration + Trust Device + 4-Layer Anti-AI CAPTCHA states
  const pendingOAuthTokenRef = useRef('');
  const [loginEmail, setLoginEmail] = useState('');
  const [loginPassword, setLoginPassword] = useState('');
  const [trustDeviceDays, setTrustDeviceDays] = useState<0 | 7 | 14 | 30>(14);
  const [regNickname, setRegNickname] = useState('');
  const [regEmail, setRegEmail] = useState('');
  const [regCode, setRegCode] = useState('');
  const [regPassword, setRegPassword] = useState('');
  const [regConfirmPassword, setRegConfirmPassword] = useState('');
  const [codeSending, setCodeSending] = useState(false);
  const [codeCooldown, setCodeCooldown] = useState(0);
  const [codeHint, setCodeHint] = useState('');
  const [challenge, setChallenge] = useState<AntiBotChallengePayload | null>(null);
  const [captchaSolution, setCaptchaSolution] = useState<AntiBotSolution>(EMPTY_ANTIBOT_SOLUTION);
  const [honeypot, setHoneypot] = useState('');
  const [loginBusy, setLoginBusy] = useState(false);
  const [loginError, setLoginError] = useState('');

  // Account profile, email-change & password-change modal (accessible to all logged-in users)
  const [editNicknameOpen, setEditNicknameOpen] = useState(false);
  const [profileTab, setProfileTab] = useState<'profile' | 'email' | 'password'>('profile');
  const [myNickname, setMyNickname] = useState('');
  const [myNicknameSaving, setMyNicknameSaving] = useState(false);
  const [myNicknameError, setMyNicknameError] = useState('');
  const [myNicknameSuccess, setMyNicknameSuccess] = useState('');
  const [newEmailInput, setNewEmailInput] = useState('');
  const [currentPasswordInput, setCurrentPasswordInput] = useState('');
  const [changeEmailCode, setChangeEmailCode] = useState('');
  const [changeEmailCodeSending, setChangeEmailCodeSending] = useState(false);
  const [changeEmailCooldown, setChangeEmailCooldown] = useState(0);
  const [changeEmailHint, setChangeEmailHint] = useState('');
  const [changeEmailSaving, setChangeEmailSaving] = useState(false);
  const [changeEmailError, setChangeEmailError] = useState('');
  const [changeEmailSuccess, setChangeEmailSuccess] = useState('');
  const [pwdCurrentInput, setPwdCurrentInput] = useState('');
  const [pwdNewInput, setPwdNewInput] = useState('');
  const [pwdConfirmInput, setPwdConfirmInput] = useState('');
  const [pwdSaving, setPwdSaving] = useState(false);
  const [pwdError, setPwdError] = useState('');
  const [pwdSuccess, setPwdSuccess] = useState('');

  // Workspace states
  const [links, setLinks] = useState<ProductionShortLink[]>([]);
  const [groups, setGroups] = useState<ProductionLinkGroup[]>([]);
  const [currentUserQuota, setCurrentUserQuota] = useState<ProductionUserQuota | null>(null);
  const [domains, setDomains] = useState<ProductionDomain[]>([]);
  const [usersList, setUsersList] = useState<ProductionUser[]>([]);
  const [tierPolicies, setTierPolicies] = useState<ProductionTierPolicy[]>([]);
  const [apiKeys, setApiKeys] = useState<ProductionApiKey[]>([]);
  const [auditData, setAuditData] = useState<{
    auditLogs: ProductionAuditLog[];
    backups: ProductionBackupFile[];
    cronTasks: ProductionCronTask[];
    auditRetentionDays: number;
    backupRetentionCount: number;
    dbDriver: string;
  }>({
    auditLogs: [],
    backups: [],
    cronTasks: [],
    auditRetentionDays: 30,
    backupRetentionCount: 7,
    dbDriver: 'sqlite3',
  });

  // Analytics state
  const [analytics, setAnalytics] = useState<{
    totalClicks: number;
    uniqueVisitors: number;
    activeLinks: number;
    geoBreakdown: { countryCode: string; region: string; clicks: number }[];
    referrerSites: ReferrerSite[];
    recentClicks: ClickLog[];
  } | null>(null);

  // Interstitial editors state (307 + Invalid URL recovery)
  const [interstitialMode, setInterstitialMode] = useState<'307' | 'invalid'>('307');
  const [interstitial, setInterstitial] = useState<InterstitialConfig | null>(null);
  const setInterstitialMsg = useToastSetter('auto');
  const [invalidInterstitial, setInvalidInterstitial] = useState<InvalidInterstitialConfig | null>(null);
  const setInvalidMsg = useToastSetter('auto');

  // Settings state
  const [settings, setSettings] = useState<SettingsState | null>(null);
  const [oauthClientSecret, setOauthClientSecret] = useState('');
  const [showClientSecret, setShowClientSecret] = useState(false);
  const [oauthWebhookSecret, setOauthWebhookSecret] = useState('');
  const [showWebhookSecret, setShowWebhookSecret] = useState(false);
  const [smtpPassword, setSmtpPassword] = useState('');
  const [showSmtpPassword, setShowSmtpPassword] = useState(false);
  const [smtpTestEmail, setSmtpTestEmail] = useState('');
  const [smtpTesting, setSmtpTesting] = useState(false);
  const setSmtpTestMsg = useToastSetter('success');
  const setSmtpTestErr = useToastSetter('error');
  const [smtpPresetHint, setSmtpPresetHint] = useState('');
  const [showOAuthAdvanced, setShowOAuthAdvanced] = useState(false);
  const setSettingsMsg = useToastSetter('auto');
  const [oauthConnecting, setOauthConnecting] = useState(false);
  const setOauthConnectError = useToastSetter('error');
  const setOauthConnectMsg = useToastSetter('success');

  const isAdmin = user?.role === 'super_admin' || user?.role === 'admin';
  const canUseApiMcp = isAdmin || Boolean(user?.canUseApiMcp);

  const loadChallenge = useCallback(async () => {
    const controller = new AbortController();
    const timer = window.setTimeout(() => controller.abort(), 10000);
    try {
      const res = await fetch('/api/auth/challenge', { cache: 'no-store', signal: controller.signal });
      if (!res.ok) return;
      const d = await res.json();
      setChallenge({
        antiBotMode: d.antiBotMode || 'builtin',
        turnstileSiteKey: d.turnstileSiteKey || '',
        challengeToken: d.challengeToken || '',
        captchaSvgDataUri: d.captchaSvgDataUri || '',
        powSalt: d.powSalt || '',
        powDifficulty: typeof d.powDifficulty === 'number' ? d.powDifficulty : 16,
        requireSlider: Boolean(d.requireSlider),
        sliderTarget: typeof d.sliderTarget === 'number' ? d.sliderTarget : 60,
        expiresInSec: typeof d.expiresInSec === 'number' ? d.expiresInSec : 120,
        remainingAttempts: typeof d.remainingAttempts === 'number' ? d.remainingAttempts : 5,
        loginRateLimitMax: typeof d.loginRateLimitMax === 'number' ? d.loginRateLimitMax : 5,
      });
      setCaptchaSolution(EMPTY_ANTIBOT_SOLUTION);
    } catch {
      // ignore timeout or transient network error
    } finally {
      window.clearTimeout(timer);
    }
  }, []);

  const loadWorkspace = useCallback(async () => {
    const opts: RequestInit = { credentials: 'include', cache: 'no-store' };
    const requests = [
      fetch('/api/links', opts),
      fetch('/api/analytics', opts),
      isAdmin ? fetch('/api/interstitial', opts) : Promise.resolve(null),
      isAdmin ? fetch('/api/invalid-interstitial', opts) : Promise.resolve(null),
      isAdmin ? fetch('/api/settings', opts) : Promise.resolve(null),
      fetch('/api/domains', opts),
      canUseApiMcp ? fetch('/api/apikeys', opts) : Promise.resolve(null),
      isAdmin ? fetch('/api/users', opts) : Promise.resolve(null),
      isAdmin ? fetch('/api/audit-cron', opts) : Promise.resolve(null),
    ];
    const [lRes, aRes, iRes, invRes, sRes, dRes, kRes, uRes, acRes] = await Promise.all(requests);
    if (lRes && lRes.ok) {
      const d = await lRes.json();
      setLinks(d.links || []);
      setGroups(d.groups || []);
      setCurrentUserQuota(d.currentUserQuota || null);
    }
    if (aRes && aRes.ok) {
      setAnalytics(await aRes.json());
    }
    if (iRes && iRes.ok) {
      const d = await iRes.json();
      if (d.interstitial) setInterstitial(d.interstitial);
    }
    if (invRes && invRes.ok) {
      const d = await invRes.json();
      if (d.invalidInterstitial) setInvalidInterstitial(d.invalidInterstitial);
    }
    if (sRes && sRes.ok) {
      const d = await sRes.json();
      setSettings(d);
      if (d.invalidInterstitial) {
        setInvalidInterstitial((prev) => prev || d.invalidInterstitial);
      }
    }
    if (dRes && dRes.ok) {
      const d = await dRes.json();
      setDomains(d.domains || []);
    }
    if (kRes && kRes.ok) {
      const d = await kRes.json();
      setApiKeys(d.apiKeys || []);
    } else if (!canUseApiMcp) {
      setApiKeys([]);
    }
    if (uRes && uRes.ok) {
      const d = await uRes.json();
      setUsersList(d.users || []);
      if (Array.isArray(d.tierPolicies)) {
        setTierPolicies(d.tierPolicies);
      }
    }
    if (acRes && acRes.ok) {
      const d = await acRes.json();
      setAuditData({
        auditLogs: d.auditLogs || [],
        backups: d.backups || [],
        cronTasks: d.cronTasks || [],
        auditRetentionDays: d.auditRetentionDays ?? 30,
        backupRetentionCount: d.backupRetentionCount ?? 7,
        dbDriver: d.dbDriver || 'sqlite3',
      });
    }
  }, [isAdmin, canUseApiMcp]);

  useEffect(() => {
    let active = true;

    const applyPendingPayload = (raw: Record<string, unknown>, pendingToken?: string) => {
      if (pendingToken) {
        pendingOAuthTokenRef.current = pendingToken;
      }
      const allowReg = Boolean(raw.allowRegistration);
      const emailStr = typeof raw.email === 'string' ? raw.email : '';
      const nameStr = typeof raw.name === 'string' ? raw.name : '';
      const p: PendingOAuth = {
        sub: typeof raw.sub === 'string' ? raw.sub : '',
        email: emailStr,
        name: nameStr,
        existingLocalAccount: Boolean(raw.existingLocalAccount),
        allowRegistration: allowReg,
      };
      setPendingOAuth(p);
      setOauthBindEmail(p.email);
      setOauthRegNickname(p.name || p.email.split('@')[0] || '新用户');
      setOauthOnboardTab(p.existingLocalAccount || !allowReg ? 'bind' : 'register');
    };

    const extractOAuthTicketFromHash = (): string => {
      const rawHash = window.location.hash.replace(/^#/, '');
      if (!rawHash) return '';
      const params = new URLSearchParams(rawHash);
      const ticket = (params.get('oauth_ticket') || '').trim();
      if (ticket) {
        params.delete('oauth_ticket');
        const nextHash = params.toString();
        window.history.replaceState(
          null,
          '',
          window.location.pathname + window.location.search + (nextHash ? `#${nextHash}` : ''),
        );
      }
      return ticket;
    };

    const bootstrapAuth = async () => {
      const oauthTicket = extractOAuthTicketFromHash();
      const statusPromise = fetch('/api/setup/status', { cache: 'no-store' }).then((r) => r.json()).catch(() => null);

      if (oauthTicket) {
        const [st, ex] = await Promise.all([
          statusPromise,
          fetch('/api/auth/oauth/exchange', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            credentials: 'include',
            cache: 'no-store',
            body: JSON.stringify({ ticket: oauthTicket }),
          })
            .then((r) => (r.ok ? r.json() : null))
            .catch(() => null),
        ]);
        if (!active) return;
        if (st) setStatus(st);
        if (ex?.kind === 'session' && ex.user) {
          if (typeof ex.token === 'string' && ex.token) {
            setInMemoryAuthToken(ex.token);
          }
          setUser(ex.user);
          setAuthChecked(true);
          return;
        }
        if (ex?.kind === 'pending' && ex.pending) {
          applyPendingPayload(ex.pending, typeof ex.pendingToken === 'string' ? ex.pendingToken : '');
          setAuthChecked(true);
          return;
        }
      }

      const [st, me, pend] = await Promise.all([
        statusPromise,
        fetch('/api/auth/me', { credentials: 'include', cache: 'no-store' }).then((r) => r.json()).catch(() => null),
        fetch('/api/auth/oauth/pending', { credentials: 'include', cache: 'no-store' }).then((r) => r.json()).catch(() => null),
      ]);
      if (!active) return;
      if (st) setStatus(st);
      if (me?.authenticated && me.user) {
        if (typeof me.token === 'string' && me.token) {
          setInMemoryAuthToken(me.token);
        }
        if (typeof me.adminPath === 'string' && me.adminPath) {
          setStatus((prev) => (prev ? { ...prev, admin_path: me.adminPath } : prev));
        }
        setUser(me.user);
      } else if (pend?.pending) {
        const raw = typeof pend.pending === 'object' ? pend.pending : pend;
        applyPendingPayload(raw);
      }
      setAuthChecked(true);
    };

    void bootstrapAuth();
    return () => {
      active = false;
    };
  }, []);

  useEffect(() => {
    if (codeCooldown <= 0) return;
    const t = window.setTimeout(() => setCodeCooldown((v) => Math.max(0, v - 1)), 1000);
    return () => window.clearTimeout(t);
  }, [codeCooldown]);

  useEffect(() => {
    if (changeEmailCooldown <= 0) return;
    const t = window.setTimeout(() => setChangeEmailCooldown((v) => Math.max(0, v - 1)), 1000);
    return () => window.clearTimeout(t);
  }, [changeEmailCooldown]);

  useEffect(() => {
    if (!user) return;
    const adminOnlyTabs: Tab[] = ['domains', 'interstitial', 'users', 'audit_cron', 'settings'];
    if ((!isAdmin && adminOnlyTabs.includes(activeTab)) || (activeTab === 'api_mcp' && !canUseApiMcp)) {
      setActiveTab('links');
    }
  }, [user, isAdmin, canUseApiMcp, activeTab]);

  useEffect(() => {
    if (user) {
      loadWorkspace();
    } else if (status?.initialized && authChecked && !pendingOAuth) {
      loadChallenge();
    }
  }, [user, status, authChecked, pendingOAuth, loadChallenge, loadWorkspace]);

  const previewHtml = useMemo(() => (interstitial ? buildPreviewHtml(interstitial) : ''), [interstitial]);
  const invalidPreviewHtml = useMemo(
    () => (invalidInterstitial ? buildInvalidPreviewHtml(invalidInterstitial) : ''),
    [invalidInterstitial],
  );

  async function handleTestDb() {
    setFeedback('正在测试数据库连接...');
    const res = await fetch('/api/setup/test-db', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ driver, dsn }),
    });
    const body = await res.json();
    setFeedback(body.ok ? '数据库连接成功！' : `连接失败: ${body.error}`);
  }

  async function handleCompleteSetup(e: FormEvent) {
    e.preventDefault();
    setFeedback('正在初始化系统...');
    const res = await fetch('/api/setup/complete', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        database: { driver, dsn },
        redis: { enabled: redisEnabled, addr: redisAddr, db: 0 },
        issuer_url: issuerUrl,
        admin_path: adminPath,
        admin_email: adminEmail,
        admin_password: adminPassword,
      }),
    });
    const body = await res.json();
    if (res.ok && body.ok) {
      window.location.replace(body.admin_path || '/admin');
    } else {
      setFeedback(body.error || '初始化失败');
    }
  }

  async function handleLocalLogin(e: FormEvent) {
    e.preventDefault();
    if (status?.antibot_mode !== 'off') {
      if (!captchaSolution.powReady) {
        setLoginError('SHA-256 算力校验尚未完成，请稍候 1 秒后再试。');
        return;
      }
      if (captchaSolution.captchaCode.trim().length < 6) {
        setLoginError('请输入图形验证码中的 6 位字符。');
        return;
      }
      if (challenge?.requireSlider && !captchaSolution.sliderAligned) {
        setLoginError('请拖动滑块对齐至蓝色目标槽位。');
        return;
      }
    }
    setLoginBusy(true);
    setLoginError('');
    const controller = new AbortController();
    const timer = window.setTimeout(() => controller.abort(), 15000);
    try {
      const res = await fetch('/api/auth/login', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        signal: controller.signal,
        body: JSON.stringify({
          email: loginEmail,
          password: loginPassword,
          challengeToken: challenge?.challengeToken || '',
          captchaCode: captchaSolution.captchaCode.trim().toUpperCase(),
          powNonce: captchaSolution.powNonce,
          sliderPosition: captchaSolution.sliderPosition,
          sliderDurationMs: captchaSolution.sliderDurationMs,
          sliderTrail: captchaSolution.sliderTrail,
          website: honeypot,
          trustDeviceDays,
        }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setLoginError(body.error || `登录失败 (HTTP ${res.status})`);
        void loadChallenge();
        return;
      }
      if (typeof body.token === 'string' && body.token) {
        setInMemoryAuthToken(body.token);
      }
      if (typeof body.adminPath === 'string' && body.adminPath) {
        setStatus((prev) => (prev ? { ...prev, admin_path: body.adminPath } : prev));
      }
      if (body.user) {
        setUser(body.user);
      }
    } catch (err) {
      if (err instanceof DOMException && err.name === 'AbortError') {
        setLoginError('登录验证超时（15 秒未响应），请重试或检查后端服务状态。');
      } else {
        setLoginError('无法连接认证服务，请检查网络。');
      }
    } finally {
      window.clearTimeout(timer);
      setLoginBusy(false);
    }
  }

  async function handleSendVerificationCode() {
    if (!regEmail.trim() || !regEmail.includes('@')) {
      setLoginError('请先填写有效的邮箱地址。');
      return;
    }
    setCodeSending(true);
    setLoginError('');
    setCodeHint('');
    try {
      const res = await fetch('/api/auth/send-verification-code', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ email: regEmail.trim() }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setLoginError(body.error || '发送验证码失败');
        return;
      }
      setCodeCooldown(typeof body.cooldown === 'number' ? body.cooldown : 60);
      setCodeHint(body.message || '验证码已发送至您的邮箱，10 分钟内有效。');
    } finally {
      setCodeSending(false);
    }
  }

  async function handleLocalRegister(e: FormEvent) {
    e.preventDefault();
    setLoginError('');
    if (!regNickname.trim()) {
      setLoginError('请输入用户昵称。');
      return;
    }
    if (regPassword.length < 8) {
      setLoginError('密码长度至少需要 8 位。');
      return;
    }
    if (regPassword !== regConfirmPassword) {
      setLoginError('两次输入的密码不一致。');
      return;
    }
    if (status?.require_email_verification && regCode.trim().length < 6) {
      setLoginError('请输入发送到邮箱的 6 位验证码。');
      return;
    }
    if (status?.antibot_mode !== 'off') {
      if (!captchaSolution.powReady) {
        setLoginError('SHA-256 算力校验尚未完成，请稍候 1 秒后再试。');
        return;
      }
      if (captchaSolution.captchaCode.trim().length < 6) {
        setLoginError('请输入图形验证码中的 6 位字符。');
        return;
      }
      if (challenge?.requireSlider && !captchaSolution.sliderAligned) {
        setLoginError('请拖动滑块对齐至蓝色目标槽位。');
        return;
      }
    }
    setLoginBusy(true);
    try {
      const res = await fetch('/api/auth/register', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({
          name: regNickname.trim(),
          email: regEmail.trim(),
          password: regPassword,
          verificationCode: regCode.trim(),
          challengeToken: challenge?.challengeToken || '',
          captchaCode: captchaSolution.captchaCode.trim().toUpperCase(),
          powNonce: captchaSolution.powNonce,
          sliderPosition: captchaSolution.sliderPosition,
          sliderDurationMs: captchaSolution.sliderDurationMs,
          sliderTrail: captchaSolution.sliderTrail,
          website: honeypot,
          trustDeviceDays,
        }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setLoginError(body.error || '注册失败');
        void loadChallenge();
        return;
      }
      if (typeof body.token === 'string' && body.token) {
        setInMemoryAuthToken(body.token);
      }
      if (body.user) {
        setUser(body.user);
      }
    } finally {
      setLoginBusy(false);
    }
  }

  async function handleOAuthBind(e: FormEvent) {
    e.preventDefault();
    setOauthOnboardBusy(true);
    setOauthOnboardError('');
    try {
      const headers: Record<string, string> = { 'Content-Type': 'application/json' };
      if (pendingOAuthTokenRef.current) {
        headers['X-OAuth-Pending-Token'] = pendingOAuthTokenRef.current;
      }
      const res = await fetch('/api/auth/oauth/bind', {
        method: 'POST',
        headers,
        credentials: 'include',
        body: JSON.stringify({
          email: oauthBindEmail.trim(),
          password: oauthBindPassword,
          trustDeviceDays: oauthTrustDays,
        }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setOauthOnboardError(body.error || '绑定本地账号失败');
        return;
      }
      pendingOAuthTokenRef.current = '';
      setPendingOAuth(null);
      window.history.replaceState({}, '', status?.admin_path || '/admin');
      if (typeof body.token === 'string' && body.token) {
        setInMemoryAuthToken(body.token);
      }
      if (body.user) setUser(body.user);
    } finally {
      setOauthOnboardBusy(false);
    }
  }

  async function handleOAuthRegister(e: FormEvent) {
    e.preventDefault();
    if (!oauthRegNickname.trim()) {
      setOauthOnboardError('请输入用户昵称。');
      return;
    }
    if (oauthRegPassword && oauthRegPassword.length < 8) {
      setOauthOnboardError('可选本地密码若填写则至少需要 8 位。');
      return;
    }
    setOauthOnboardBusy(true);
    setOauthOnboardError('');
    try {
      const headers: Record<string, string> = { 'Content-Type': 'application/json' };
      if (pendingOAuthTokenRef.current) {
        headers['X-OAuth-Pending-Token'] = pendingOAuthTokenRef.current;
      }
      const res = await fetch('/api/auth/oauth/register', {
        method: 'POST',
        headers,
        credentials: 'include',
        body: JSON.stringify({
          name: oauthRegNickname.trim(),
          password: oauthRegPassword,
          trustDeviceDays: oauthTrustDays,
        }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setOauthOnboardError(body.error || '创建本地账号失败');
        return;
      }
      pendingOAuthTokenRef.current = '';
      setPendingOAuth(null);
      window.history.replaceState({}, '', status?.admin_path || '/admin');
      if (typeof body.token === 'string' && body.token) {
        setInMemoryAuthToken(body.token);
      }
      if (body.user) setUser(body.user);
    } finally {
      setOauthOnboardBusy(false);
    }
  }

  async function handleOAuthCancel() {
    const headers: Record<string, string> = {};
    if (pendingOAuthTokenRef.current) {
      headers['X-OAuth-Pending-Token'] = pendingOAuthTokenRef.current;
    }
    await fetch('/api/auth/oauth/cancel', { method: 'POST', headers, credentials: 'include' }).catch(() => {});
    pendingOAuthTokenRef.current = '';
    setPendingOAuth(null);
    setOauthOnboardError('');
    window.history.replaceState({}, '', '/');
    void loadChallenge();
  }

  useEffect(() => {
    if (!isAdmin && ['domains', 'interstitial', 'users', 'audit_cron', 'settings'].includes(activeTab)) {
      setActiveTab('links');
    }
  }, [isAdmin, activeTab]);

  useEffect(() => {
    if (changeEmailCooldown <= 0) return;
    const timer = window.setInterval(() => {
      setChangeEmailCooldown((prev) => (prev <= 1 ? 0 : prev - 1));
    }, 1000);
    return () => window.clearInterval(timer);
  }, [changeEmailCooldown]);

  async function handleSaveMyNickname(e: FormEvent) {
    e.preventDefault();
    const trimmed = myNickname.trim();
    if (!trimmed || trimmed.length > 40) {
      setMyNicknameError('昵称长度需在 1 到 40 个字符之间。');
      return;
    }
    setMyNicknameSaving(true);
    setMyNicknameError('');
    setMyNicknameSuccess('');
    try {
      const res = await fetch('/api/auth/profile', {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({ name: trimmed }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setMyNicknameError(body.error || '更新昵称失败');
        return;
      }
      setUser((prev) => (prev ? { ...prev, name: body.user?.name || trimmed } : prev));
      setMyNicknameSuccess('昵称已更新。');
      await loadWorkspace();
    } finally {
      setMyNicknameSaving(false);
    }
  }

  async function handleSendEmailChangeCode() {
    const email = newEmailInput.trim().toLowerCase();
    if (!email || !email.includes('@')) {
      setChangeEmailError('请先输入有效的新邮箱地址。');
      return;
    }
    setChangeEmailCodeSending(true);
    setChangeEmailError('');
    setChangeEmailHint('');
    try {
      const res = await fetch('/api/auth/send-email-change-code', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({ newEmail: email }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setChangeEmailError(body.error || '发送验证码失败');
        if (typeof body.cooldownSeconds === 'number' && body.cooldownSeconds > 0) {
          setChangeEmailCooldown(body.cooldownSeconds);
        }
        return;
      }
      setChangeEmailCooldown(typeof body.cooldownSeconds === 'number' ? body.cooldownSeconds : 60);
      setChangeEmailHint(body.message || '6 位验证码已发送至新邮箱，10 分钟内有效。');
    } finally {
      setChangeEmailCodeSending(false);
    }
  }

  async function handleChangeEmail(e: FormEvent) {
    e.preventDefault();
    const email = newEmailInput.trim().toLowerCase();
    if (!email || !email.includes('@')) {
      setChangeEmailError('请输入有效的新邮箱地址。');
      return;
    }
    setChangeEmailSaving(true);
    setChangeEmailError('');
    setChangeEmailSuccess('');
    try {
      const res = await fetch('/api/auth/change-email', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({
          newEmail: email,
          currentPassword: currentPasswordInput,
          emailCode: changeEmailCode.trim(),
        }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setChangeEmailError(body.error || '修改邮箱失败');
        return;
      }
      if (typeof body.token === 'string' && body.token) {
        setInMemoryAuthToken(body.token);
      }
      if (body.user) {
        setUser(body.user);
      } else {
        setUser((prev) => (prev ? { ...prev, email, emailVerified: true } : prev));
      }
      setCurrentPasswordInput('');
      setChangeEmailCode('');
      setNewEmailInput('');
      setChangeEmailHint('');
      setChangeEmailSuccess(body.message || '邮箱已修改成功，wimotek/Oauth 绑定不受影响。');
      await loadWorkspace();
    } finally {
      setChangeEmailSaving(false);
    }
  }

  async function handleChangePassword(e: FormEvent) {
    e.preventDefault();
    setPwdError('');
    setPwdSuccess('');
    if (user?.hasLocalPassword !== false && !pwdCurrentInput.trim()) {
      setPwdError('请输入当前登录密码。');
      return;
    }
    if (pwdNewInput.length < 8 || pwdNewInput.length > 128) {
      setPwdError('新密码长度需在 8～128 位之间。');
      return;
    }
    if (pwdNewInput !== pwdConfirmInput) {
      setPwdError('两次输入的新密码不一致。');
      return;
    }
    setPwdSaving(true);
    try {
      const res = await fetch('/api/auth/change-password', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({
          currentPassword: pwdCurrentInput,
          newPassword: pwdNewInput,
        }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setPwdError(body.error || '修改密码失败');
        return;
      }
      if (typeof body.token === 'string' && body.token) {
        setInMemoryAuthToken(body.token);
      }
      if (body.user) setUser(body.user);
      setPwdCurrentInput('');
      setPwdNewInput('');
      setPwdConfirmInput('');
      setPwdSuccess(body.message || '登录密码已更新成功。');
    } finally {
      setPwdSaving(false);
    }
  }

  async function handleSendTestSmtp() {
    if (!settings || !isAdmin) return;
    setSmtpTesting(true);
    setSmtpTestMsg('');
    setSmtpTestErr('');
    try {
      const res = await fetch('/api/settings/test-smtp', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({
          toEmail: (smtpTestEmail || user?.email || '').trim(),
          smtpHost: settings.smtpHost || '',
          smtpPort: settings.smtpPort ?? 587,
          smtpEncryption: settings.smtpEncryption || 'starttls',
          smtpUsername: settings.smtpUsername || '',
          smtpPassword: smtpPassword.trim() || undefined,
          smtpFrom: settings.smtpFrom || '',
          smtpFromName: settings.smtpFromName || '',
        }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setSmtpTestErr(body.error || '测试邮件发送失败');
        return;
      }
      setSmtpTestMsg(body.message || '测试邮件发送成功！');
    } finally {
      setSmtpTesting(false);
    }
  }

  async function handleLogout() {
    const res = await fetch('/logout', { method: 'POST', credentials: 'include' }).catch(() => null);
    setInMemoryAuthToken('');
    pendingOAuthTokenRef.current = '';
    const body = res ? await res.json().catch(() => ({})) : {};
    const redirectTarget = typeof body?.redirect === 'string' ? body.redirect.trim() : '';
    if (body?.oauth_slo && /^https?:\/\//i.test(redirectTarget)) {
      window.location.assign(redirectTarget);
      return;
    }
    if (redirectTarget === '/logged-out') {
      window.location.assign('/logged-out');
      return;
    }
    const logoutPath = settings?.adminPath || status?.admin_path || window.location.pathname || '/';
    setUser(null);
    setPendingOAuth(null);
    setAuthMode('login');
    setLoginError('');
    window.history.replaceState({}, '', logoutPath);
    // Refresh setup status so registration / login-mode toggle changes are reflected immediately
    fetch('/api/setup/status', { cache: 'no-store' })
      .then((r) => r.json())
      .then((st) => {
        if (st) setStatus((prev) => ({ ...st, admin_path: st.admin_path || prev?.admin_path || '' }));
      })
      .catch(() => {});
    void loadChallenge();
  }

  async function handleSaveInterstitial(e: FormEvent) {
    e.preventDefault();
    if (!interstitial || !isAdmin) return;
    setInterstitialMsg('');
    const res = await fetch('/api/interstitial', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      credentials: 'include',
      body: JSON.stringify(interstitial),
    });
    if (res.ok) {
      setInterstitialMsg('307 本地中间页模板已保存并生效。');
    } else {
      const b = await res.json().catch(() => ({}));
      setInterstitialMsg(b.error || '保存失败');
    }
  }

  async function handleSaveInvalidInterstitial(e: FormEvent) {
    e.preventDefault();
    if (!invalidInterstitial || !isAdmin) return;
    setInvalidMsg('');
    const res = await fetch('/api/invalid-interstitial', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      credentials: 'include',
      body: JSON.stringify(invalidInterstitial),
    });
    if (res.ok) {
      setInvalidMsg('失效网址自动提示中间页模板已保存并生效。');
    } else {
      const b = await res.json().catch(() => ({}));
      setInvalidMsg(b.error || '保存失败');
    }
  }

  async function handleConnectOAuth() {
    if (!settings || !isAdmin) return;
    setOauthConnecting(true);
    setOauthConnectError('');
    setOauthConnectMsg('');
    try {
      const loginMode = settings.oauthLoginMode === 'direct_redirect' ? 'direct_redirect' : 'local_button';
      const payload: Record<string, unknown> = {
        oauthIssuerUrl: settings.oauthIssuerUrl,
        oauthClientId: settings.oauthClientId,
        oauthRedirectUri: settings.oauthRedirectUri,
        oauthLoginMode: loginMode,
        oauthAutoRedirect: loginMode === 'direct_redirect',
      };
      if (oauthClientSecret.trim()) {
        payload.oauthClientSecret = oauthClientSecret.trim();
      }
      if (oauthWebhookSecret.trim()) {
        payload.oauthWebhookSecret = oauthWebhookSecret.trim();
      }
      const res = await fetch('/api/oauth/connect', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify(payload),
      });
      const b = await res.json().catch(() => ({}));
      if (!res.ok) {
        setOauthConnectError(b.error || '连接 OAuth 失败');
        return;
      }
      setOauthClientSecret('');
      setOauthWebhookSecret('');
      setOauthConnectMsg(b.message || '已连接并启用 wimotek/Oauth。');
      await loadWorkspace();
    } finally {
      setOauthConnecting(false);
    }
  }

  async function handleDisconnectOAuth() {
    if (!isAdmin) return;
    setOauthConnecting(true);
    setOauthConnectError('');
    setOauthConnectMsg('');
    try {
      const res = await fetch('/api/oauth/disconnect', {
        method: 'POST',
        credentials: 'include',
      });
      const b = await res.json().catch(() => ({}));
      if (!res.ok) {
        setOauthConnectError(b.error || '断开连接失败');
        return;
      }
      setOauthConnectMsg(b.message || '已断开 wimotek/Oauth 连接。');
      await loadWorkspace();
    } finally {
      setOauthConnecting(false);
    }
  }

  async function handleSaveSettings(e: FormEvent) {
    e.preventDefault();
    if (!settings || !isAdmin) return;
    setSettingsMsg('');
    const {
      oauthEnabled: _ignoreOAuthEnabled,
      invalidInterstitial: _ignoreInvalidInterstitial,
      smtpConfigured: _ignoreSmtpConfigured,
      smtpPasswordConfigured: _ignoreSmtpPwdCfg,
      allowRegistration: _ignoreAllowRegistration,
      ...restSettings
    } = settings;
    const loginMode = settings.oauthLoginMode === 'direct_redirect' ? 'direct_redirect' : 'local_button';
    const payload: Record<string, unknown> = {
      ...restSettings,
      oauthLoginMode: loginMode,
      oauthAutoRedirect: loginMode === 'direct_redirect',
    };
    if (oauthClientSecret.trim()) {
      payload.oauthClientSecret = oauthClientSecret.trim();
    }
    if (oauthWebhookSecret.trim()) {
      payload.oauthWebhookSecret = oauthWebhookSecret.trim();
    }
    if (smtpPassword.trim()) {
      payload.smtpPassword = smtpPassword.trim();
    }
    const prevAdminPath = status?.admin_path || '';
    const res = await fetch('/api/settings', {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      credentials: 'include',
      body: JSON.stringify(payload),
    });
    const b = await res.json().catch(() => ({}));
    if (res.ok) {
      setOauthClientSecret('');
      setOauthWebhookSecret('');
      setSmtpPassword('');
      const nextAdminPath = typeof b.adminPath === 'string' && b.adminPath ? b.adminPath : settings.adminPath;
      if (nextAdminPath) {
        setStatus((prev) => (prev ? { ...prev, admin_path: nextAdminPath } : prev));
      }
      if (nextAdminPath && prevAdminPath && nextAdminPath !== prevAdminPath) {
        try {
          window.history.replaceState({}, '', nextAdminPath);
        } catch {
          // ignore
        }
        setSettingsMsg(`系统配置已保存。管理后台入口已更新为 ${nextAdminPath}（原入口 ${prevAdminPath} 将返回 404，启动日志亦会打印备查）。`);
      } else {
        setSettingsMsg('系统配置已保存。');
      }
      await loadWorkspace();
    } else {
      setSettingsMsg(b.error || '保存失败');
    }
  }

  if (!status || !authChecked) {
    return <div className="min-h-screen flex items-center justify-center text-sm text-slate-500">Loading wimotek/url...</div>;
  }

  // 1. Setup Wizard (First-Run)
  if (!status.initialized) {
    return (
      <main className="min-h-screen flex items-center justify-center p-6 bg-slate-50 dark:bg-slate-950">
        <form onSubmit={handleCompleteSetup} className="w-full max-w-xl bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-[10px] p-6 space-y-5">
          <div className="flex items-center gap-3">
            <img src="/logo.svg" alt="wimotek/url" className="w-9 h-9" />
            <div>
              <h1 className="text-lg font-semibold">wimotek/url 初始化安装向导</h1>
              <p className="text-xs text-slate-500">配置数据库、缓存、管理入口与超级管理员（首次登录默认使用本地登录，避免 OAuth 未配置导致循环跳转）。</p>
            </div>
          </div>

          <div className="grid grid-cols-1 gap-4 text-sm">
            <label className="block space-y-1">
              <span className="font-medium">数据库引擎</span>
              <select
                value={driver}
                onChange={(e) => {
                  const val = e.target.value as 'sqlite3' | 'mysql';
                  setDriver(val);
                  setDsn(val === 'sqlite3' ? '/data/wimotek_url.db' : 'user:pass@tcp(127.0.0.1:3306)/wimotek_url');
                }}
                className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
              >
                <option value="sqlite3">SQLite3 (WAL + 并发写锁)</option>
                <option value="mysql">MySQL 8.0+</option>
              </select>
            </label>

            <label className="block space-y-1">
              <span className="font-medium">数据库 DSN</span>
              <input value={dsn} onChange={(e) => setDsn(e.target.value)} className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent font-mono text-xs" />
            </label>

            <button type="button" onClick={handleTestDb} className="justify-self-start px-3.5 py-2 text-xs font-medium rounded-lg border border-slate-300 dark:border-slate-700 hover:bg-slate-100 dark:hover:bg-slate-800">
              测试数据库连接
            </button>

            <label className="flex items-center gap-2 text-xs">
              <input type="checkbox" checked={redisEnabled} onChange={(e) => setRedisEnabled(e.target.checked)} />
              <span>启用 Redis 缓存（不勾选将自动使用内置 SQL 缓存）</span>
            </label>
            {redisEnabled && (
              <input value={redisAddr} onChange={(e) => setRedisAddr(e.target.value)} placeholder="127.0.0.1:6379" className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent font-mono text-xs" />
            )}

            <label className="block space-y-1">
              <span className="font-medium">站点外部访问地址 (Issuer URL)</span>
              <input value={issuerUrl} onChange={(e) => setIssuerUrl(e.target.value)} className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent" />
            </label>

            <label className="block space-y-1">
              <span className="font-medium">受保护的管理入口路径</span>
              <input value={adminPath} onChange={(e) => setAdminPath(e.target.value)} className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent font-mono text-xs" />
            </label>

            <label className="block space-y-1">
              <span className="font-medium">超级管理员邮箱</span>
              <input type="email" required value={adminEmail} onChange={(e) => setAdminEmail(e.target.value)} className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent" />
            </label>

            <label className="block space-y-1">
              <span className="font-medium">超级管理员密码（至少 8 位）</span>
              <input type="password" required minLength={8} value={adminPassword} onChange={(e) => setAdminPassword(e.target.value)} className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent" />
            </label>
          </div>

          {feedback && <p className="text-xs text-blue-600 dark:text-blue-400">{feedback}</p>}

          <button type="submit" className="w-full py-2.5 px-4 rounded-lg bg-blue-600 hover:bg-blue-700 text-white text-sm font-medium">
            初始化并锁定安装向导
          </button>
        </form>
      </main>
    );
  }

  // 2. OAuth First-Time Onboarding (Bind Existing Local Account OR Create New Local Account)
  if (!user && pendingOAuth) {
    return (
      <main className="min-h-screen flex items-center justify-center p-6 bg-slate-50 dark:bg-slate-950">
        <div className="w-full max-w-md bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-[10px] p-6 space-y-5">
          <div className="flex items-center gap-3">
            <img src="/logo.svg" alt="wimotek/url" className="w-9 h-9" />
            <div>
              <h1 className="text-base font-semibold">wimotek/Oauth 首次登录引导</h1>
              <p className="text-xs text-slate-500">该 OAuth 账号尚未关联本地账户，请选择绑定或新建</p>
            </div>
          </div>

          <div className="p-3 rounded-lg bg-blue-50/70 dark:bg-blue-950/30 border border-blue-200 dark:border-blue-900/60 text-xs space-y-0.5">
            <div className="flex items-center justify-between gap-2">
              <span className="font-semibold text-slate-900 dark:text-slate-100">{pendingOAuth.name || 'OAuth 用户'}</span>
              <span className="px-1.5 py-0.5 rounded bg-blue-600 text-white text-[10px] font-medium">wimotek/Oauth 已验证</span>
            </div>
            <div className="font-mono text-slate-600 dark:text-slate-300">{pendingOAuth.email}</div>
            {pendingOAuth.existingLocalAccount && (
              <p className="text-[11px] text-amber-700 dark:text-amber-300 pt-1">
                检测到系统内已存在同邮箱本地账号，请优先输入本地密码完成安全绑定。
              </p>
            )}
          </div>

          {!pendingOAuth.allowRegistration && (
            <div className="p-3 rounded-lg bg-amber-50 dark:bg-amber-950/30 border border-amber-200 dark:border-amber-900/60 text-amber-800 dark:text-amber-300 text-xs">
              管理员已关闭所有新用户注册，当前仅支持绑定已有本地账号。
            </div>
          )}

          {pendingOAuth.allowRegistration && (
            <div className="grid grid-cols-2 gap-1.5 p-1 rounded-lg bg-slate-100 dark:bg-slate-800 text-xs">
              <button
                type="button"
                onClick={() => {
                  setOauthOnboardTab('bind');
                  setOauthOnboardError('');
                }}
                className={`py-1.5 rounded-md font-medium inline-flex items-center justify-center gap-1 ${
                  oauthOnboardTab === 'bind'
                    ? 'bg-white dark:bg-slate-900 text-slate-900 dark:text-white shadow-sm'
                    : 'text-slate-600 dark:text-slate-400'
                }`}
              >
                <UserCheck className="w-3.5 h-3.5" />
                绑定已有本地账号
              </button>
              <button
                type="button"
                onClick={() => {
                  setOauthOnboardTab('register');
                  setOauthOnboardError('');
                }}
                className={`py-1.5 rounded-md font-medium inline-flex items-center justify-center gap-1 ${
                  oauthOnboardTab === 'register'
                    ? 'bg-white dark:bg-slate-900 text-slate-900 dark:text-white shadow-sm'
                    : 'text-slate-600 dark:text-slate-400'
                }`}
              >
                <UserPlus className="w-3.5 h-3.5" />
                新建本地账号
              </button>
            </div>
          )}

          {oauthOnboardTab === 'bind' || !pendingOAuth.allowRegistration ? (
            <form onSubmit={handleOAuthBind} className="space-y-3.5 text-xs">
              <label className="block space-y-1">
                <span className="font-medium">已有本地账号邮箱</span>
                <input
                  type="email"
                  required
                  value={oauthBindEmail}
                  onChange={(e) => setOauthBindEmail(e.target.value)}
                  className="w-full px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                />
              </label>
              <label className="block space-y-1">
                <span className="font-medium">本地账号密码（验证归属权）</span>
                <input
                  type="password"
                  required
                  value={oauthBindPassword}
                  onChange={(e) => setOauthBindPassword(e.target.value)}
                  placeholder="输入该本地账号的登录密码"
                  className="w-full px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                />
              </label>
              <label className="block space-y-1">
                <span className="font-medium">信任此设备</span>
                <select
                  value={oauthTrustDays}
                  onChange={(e) => setOauthTrustDays(Number(e.target.value) as 0 | 7 | 14 | 30)}
                  className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                >
                  <option value={0}>不信任（仅本次浏览器会话）</option>
                  <option value={7}>信任此设备 7 天</option>
                  <option value={14}>信任此设备 14 天</option>
                  <option value={30}>信任此设备 30 天</option>
                </select>
              </label>
              {oauthOnboardError && (
                <div className="p-2.5 rounded-lg bg-red-50 dark:bg-red-950/40 border border-red-200 dark:border-red-900 text-red-700 dark:text-red-300">
                  {oauthOnboardError}
                </div>
              )}
              <button
                type="submit"
                disabled={oauthOnboardBusy}
                className="w-full py-2.5 px-4 rounded-lg bg-blue-600 hover:bg-blue-700 disabled:opacity-60 text-white text-sm font-medium"
              >
                {oauthOnboardBusy ? '绑定中...' : '确认绑定并登录'}
              </button>
            </form>
          ) : (
            <form onSubmit={handleOAuthRegister} className="space-y-3.5 text-xs">
              <label className="block space-y-1">
                <span className="font-medium">用户昵称（将显示于后台右上角）</span>
                <input
                  type="text"
                  required
                  maxLength={40}
                  value={oauthRegNickname}
                  onChange={(e) => setOauthRegNickname(e.target.value)}
                  placeholder="设置您的显示昵称"
                  className="w-full px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                />
              </label>
              <label className="block space-y-1">
                <span className="font-medium">邮箱地址（已通过 OAuth 验证）</span>
                <input
                  type="email"
                  readOnly
                  value={pendingOAuth.email}
                  className="w-full px-3 py-2 text-sm rounded-lg border border-slate-200 dark:border-slate-800 bg-slate-50 dark:bg-slate-950 text-slate-500 font-mono"
                />
              </label>
              <label className="block space-y-1">
                <span className="font-medium">可选：设置本地登录密码（留空则仅用 OAuth 登录）</span>
                <input
                  type="password"
                  minLength={8}
                  value={oauthRegPassword}
                  onChange={(e) => setOauthRegPassword(e.target.value)}
                  placeholder="可选，至少 8 位"
                  className="w-full px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                />
              </label>
              <label className="block space-y-1">
                <span className="font-medium">信任此设备</span>
                <select
                  value={oauthTrustDays}
                  onChange={(e) => setOauthTrustDays(Number(e.target.value) as 0 | 7 | 14 | 30)}
                  className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                >
                  <option value={0}>不信任（仅本次浏览器会话）</option>
                  <option value={7}>信任此设备 7 天</option>
                  <option value={14}>信任此设备 14 天</option>
                  <option value={30}>信任此设备 30 天</option>
                </select>
              </label>
              {oauthOnboardError && (
                <div className="p-2.5 rounded-lg bg-red-50 dark:bg-red-950/40 border border-red-200 dark:border-red-900 text-red-700 dark:text-red-300">
                  {oauthOnboardError}
                </div>
              )}
              <button
                type="submit"
                disabled={oauthOnboardBusy}
                className="w-full py-2.5 px-4 rounded-lg bg-blue-600 hover:bg-blue-700 disabled:opacity-60 text-white text-sm font-medium"
              >
                {oauthOnboardBusy ? '创建中...' : '新建本地账号并进入后台'}
              </button>
            </form>
          )}

          <button
            type="button"
            onClick={handleOAuthCancel}
            className="w-full py-2 px-4 rounded-lg border border-slate-300 dark:border-slate-700 text-xs font-medium text-slate-600 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800"
          >
            取消并返回登录页
          </button>
        </div>
      </main>
    );
  }

  // 3. Local Sign-In / Self-Registration Form (Direct Landing — No Auto-Redirect Loop & No /logged-out Page)
  if (!user) {
    const canRegister = Boolean(status.allow_registration);
    const isRegisterMode = canRegister && authMode === 'register';

    return (
      <main className="min-h-screen flex items-center justify-center p-6 bg-slate-50 dark:bg-slate-950">
        <form
          onSubmit={isRegisterMode ? handleLocalRegister : handleLocalLogin}
          className="w-full max-w-md bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-[10px] p-6 space-y-4"
        >
          <div className="flex items-center gap-3">
            <img src="/logo.svg" alt="wimotek/url" className="w-9 h-9" />
            <div>
              <h1 className="text-lg font-semibold">wimotek/url</h1>
              <p className="text-xs text-slate-500">
                {isRegisterMode
                  ? '注册新用户账号（支持昵称与邮箱验证）'
                  : status.oauth_active
                    ? '本地账号登录或使用 wimotek/Oauth 统一认证'
                    : '账号登录（可在后台配置 wimotek/Oauth）'}
              </p>
            </div>
          </div>

          <input
            type="text"
            name="website"
            tabIndex={-1}
            autoComplete="off"
            value={honeypot}
            onChange={(e) => setHoneypot(e.target.value)}
            className="hidden"
            aria-hidden="true"
          />

          {isRegisterMode ? (
            <>
              <label className="block space-y-1 text-xs">
                <span className="font-medium">用户昵称</span>
                <input
                  type="text"
                  required
                  maxLength={40}
                  value={regNickname}
                  onChange={(e) => setRegNickname(e.target.value)}
                  placeholder="设置您的显示昵称（展示在后台右上角）"
                  className="w-full px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                />
              </label>

              <label className="block space-y-1 text-xs">
                <span className="font-medium">邮箱地址</span>
                <input
                  type="email"
                  required
                  value={regEmail}
                  onChange={(e) => setRegEmail(e.target.value)}
                  placeholder="name@example.com"
                  className="w-full px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                />
              </label>

              <div className="space-y-1 text-xs">
                <span className="font-medium block">邮箱验证码（6 位数字，注册必填）</span>
                <div className="flex gap-2">
                  <input
                    type="text"
                    required
                    maxLength={6}
                    value={regCode}
                    onChange={(e) => setRegCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
                    placeholder="输入 6 位验证码"
                    className="flex-1 px-3 py-2 text-sm font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                  <button
                    type="button"
                    disabled={codeSending || codeCooldown > 0}
                    onClick={handleSendVerificationCode}
                    className="px-3 py-2 rounded-lg border border-blue-600 text-blue-600 dark:text-blue-400 hover:bg-blue-50 dark:hover:bg-blue-950/30 font-medium whitespace-nowrap disabled:opacity-50"
                  >
                    {codeCooldown > 0 ? `${codeCooldown}s 后重发` : codeSending ? '发送中...' : '发送验证码'}
                  </button>
                </div>
                {codeHint && <p className="text-emerald-600 dark:text-emerald-400 text-[11px]">{codeHint}</p>}
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 text-xs">
                <label className="block space-y-1">
                  <span className="font-medium">登录密码（至少 8 位）</span>
                  <input
                    type="password"
                    required
                    minLength={8}
                    autoComplete="new-password"
                    value={regPassword}
                    onChange={(e) => setRegPassword(e.target.value)}
                    className="w-full px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>
                <label className="block space-y-1">
                  <span className="font-medium">确认密码</span>
                  <input
                    type="password"
                    required
                    minLength={8}
                    autoComplete="new-password"
                    value={regConfirmPassword}
                    onChange={(e) => setRegConfirmPassword(e.target.value)}
                    className="w-full px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>
              </div>
            </>
          ) : (
            <>
              <label className="block space-y-1 text-xs">
                <span className="font-medium">邮箱地址</span>
                <input
                  type="email"
                  required
                  value={loginEmail}
                  onChange={(e) => setLoginEmail(e.target.value)}
                  className="w-full px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                />
              </label>

              <label className="block space-y-1 text-xs">
                <span className="font-medium">密码</span>
                <input
                  type="password"
                  required
                  value={loginPassword}
                  onChange={(e) => setLoginPassword(e.target.value)}
                  className="w-full px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                />
              </label>
            </>
          )}

          {/* Trust This Device Selector */}
          <label className="flex items-center justify-between gap-3 text-xs pt-0.5">
            <span className="font-medium text-slate-700 dark:text-slate-300">信任此设备</span>
            <select
              value={trustDeviceDays}
              onChange={(e) => setTrustDeviceDays(Number(e.target.value) as 0 | 7 | 14 | 30)}
              className="px-2.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent text-xs"
            >
              <option value={0}>不信任（仅本次浏览器会话）</option>
              <option value={7}>7 天免重复登录</option>
              <option value={14}>14 天免重复登录</option>
              <option value={30}>30 天免重复登录</option>
            </select>
          </label>

          {/* 4-Layer High-Strength Anti-AI CAPTCHA & Rate-Limit Protection */}
          <div className="p-3.5 rounded-lg border border-slate-200 dark:border-slate-800 bg-slate-50 dark:bg-slate-950 space-y-2.5">
            <div className="flex items-center justify-between text-xs">
              <span className="font-medium inline-flex items-center gap-1.5 text-slate-700 dark:text-slate-200">
                <ShieldCheck className="w-3.5 h-3.5 text-blue-600" />
                高强度防AI四重验证
              </span>
              <span className="font-mono text-[11px] text-slate-500">
                剩余尝试 {challenge?.remainingAttempts ?? 5}/{challenge?.loginRateLimitMax ?? 5}
              </span>
            </div>
            {status.antibot_mode !== 'off' && challenge && (
              <AntiBotCaptcha
                challenge={challenge}
                solution={captchaSolution}
                onChange={setCaptchaSolution}
                onRefresh={loadChallenge}
              />
            )}
          </div>

          {loginError && (
            <div className="p-2.5 rounded-lg bg-red-50 dark:bg-red-950/40 border border-red-200 dark:border-red-900 text-xs text-red-700 dark:text-red-300">
              {loginError}
            </div>
          )}

          <button
            type="submit"
            disabled={loginBusy}
            className="w-full py-2.5 px-4 rounded-lg bg-blue-600 hover:bg-blue-700 disabled:opacity-60 text-white text-sm font-medium"
          >
            {loginBusy ? (isRegisterMode ? '注册中...' : '验证登录中...') : isRegisterMode ? '注册并登录' : '登录后台'}
          </button>

          {!isRegisterMode && status.oauth_active && (
            <a
              href={status.admin_path ? `/login?returnTo=${encodeURIComponent(status.admin_path)}` : '/login'}
              className="block w-full text-center py-2 px-4 rounded-lg border border-slate-300 dark:border-slate-700 text-xs font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800"
            >
              使用 wimotek/Oauth 统一登录 (SSO)
            </a>
          )}

          {canRegister && (
            <div className="pt-1 text-center text-xs text-slate-500">
              {isRegisterMode ? (
                <button
                  type="button"
                  onClick={() => {
                    setAuthMode('login');
                    setLoginError('');
                    void loadChallenge();
                  }}
                  className="text-blue-600 dark:text-blue-400 hover:underline font-medium"
                >
                  已有账号？返回登录
                </button>
              ) : (
                <button
                  type="button"
                  onClick={() => {
                    setAuthMode('register');
                    setLoginError('');
                    void loadChallenge();
                  }}
                  className="text-blue-600 dark:text-blue-400 hover:underline font-medium"
                >
                  还没有账号？立即注册
                </button>
              )}
            </div>
          )}
        </form>
      </main>
    );
  }

  // 5. Authenticated Production Dashboard
  return (
    <div className="min-h-screen bg-[#F8FAFC] dark:bg-[#090D16] text-slate-900 dark:text-slate-100 flex flex-col">
      <header className="h-14 px-4 sm:px-6 bg-white dark:bg-[#111827] border-b border-slate-200 dark:border-slate-800 flex items-center justify-between gap-4">
        <div className="flex items-center gap-3 min-w-0 flex-1">
          <img src="/logo.svg" alt="wimotek/url" className="w-7 h-7 shrink-0" />
          <span className="font-semibold text-sm shrink-0">wimotek/url</span>
          <nav className="flex items-center gap-1 ml-2 text-xs overflow-x-auto no-scrollbar">
            {[
              { id: 'links' as Tab, label: '短链管理', icon: Link2, visible: true },
              { id: 'analytics' as Tab, label: '统计与来源', icon: Globe2, visible: true },
              { id: 'domains' as Tab, label: '多域名与 SEO', icon: Globe, visible: isAdmin },
              { id: 'interstitial' as Tab, label: '中间页模板', icon: FileCode2, visible: isAdmin },
              { id: 'users' as Tab, label: '用户管理', icon: Users, visible: isAdmin },
              { id: 'api_mcp' as Tab, label: 'API 与 MCP', icon: Cpu, visible: canUseApiMcp },
              { id: 'audit_cron' as Tab, label: '审计与备份', icon: Activity, visible: isAdmin },
              { id: 'settings' as Tab, label: '系统 / OAuth', icon: Settings, visible: isAdmin },
            ]
              .filter((item) => item.visible)
              .map((item) => {
                const Icon = item.icon;
                return (
                  <button
                    key={item.id}
                    type="button"
                    onClick={() => setActiveTab(item.id)}
                    className={`inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg font-medium whitespace-nowrap ${
                      activeTab === item.id
                        ? 'bg-blue-600/10 text-blue-700 dark:text-blue-300'
                        : 'text-slate-600 dark:text-slate-400 hover:bg-slate-100 dark:hover:bg-slate-800'
                    }`}
                  >
                    <Icon className="w-3.5 h-3.5" />
                    {item.label}
                  </button>
                );
              })}
          </nav>
        </div>

        <div className="flex items-center gap-2.5 text-xs shrink-0">
          <button
            type="button"
            onClick={() => {
              setProfileTab('profile');
              setMyNickname(user.name || '');
              setMyNicknameError('');
              setMyNicknameSuccess('');
              setNewEmailInput('');
              setCurrentPasswordInput('');
              setChangeEmailCode('');
              setChangeEmailError('');
              setChangeEmailSuccess('');
              setChangeEmailHint('');
              setPwdCurrentInput('');
              setPwdNewInput('');
              setPwdConfirmInput('');
              setPwdError('');
              setPwdSuccess('');
              setEditNicknameOpen(true);
            }}
            title={`当前账号：${user.email}（点击进入个人账号设置）`}
            className="inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 hover:bg-slate-50 dark:hover:bg-slate-800/70 text-slate-800 dark:text-slate-100"
          >
            <span className="font-semibold max-w-[140px] truncate">{user.name || user.email}</span>
            {isAdmin && <span className="hidden md:inline text-[11px] font-mono text-slate-500">({user.role})</span>}
            <Pencil className="w-3 h-3 text-slate-400" />
          </button>
          <button
            type="button"
            onClick={handleLogout}
            className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 hover:text-red-600"
          >
            <LogOut className="w-3.5 h-3.5" />
            退出
          </button>
        </div>
      </header>

      <main className="flex-1 w-full px-4 sm:px-6 lg:px-8 py-5 sm:py-6 space-y-6">
        {/* Links Management (Full Parity: Groups, Quotas, Advanced Fields, Health Check & Batch Actions) */}
        {activeTab === 'links' && (
          <LinksPanel
            links={links}
            groups={groups}
            domains={domains}
            issuerUrl={settings?.issuerUrl || ''}
            currentUserQuota={currentUserQuota}
            isAdmin={isAdmin}
            onRefresh={loadWorkspace}
          />
        )}

        {/* Analytics & Referring Websites */}
        {activeTab === 'analytics' && analytics && (
          <div className="space-y-6">
            <div className="grid grid-cols-3 gap-4">
              <div className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-4">
                <div className="text-xs text-slate-500">总点击量</div>
                <div className="text-2xl font-semibold font-mono mt-1">{analytics.totalClicks}</div>
              </div>
              <div className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-4">
                <div className="text-xs text-slate-500">独立访客 (UV)</div>
                <div className="text-2xl font-semibold font-mono mt-1">{analytics.uniqueVisitors}</div>
              </div>
              <div className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-4">
                <div className="text-xs text-slate-500">有效短链</div>
                <div className="text-2xl font-semibold font-mono mt-1">{analytics.activeLinks}</div>
              </div>
            </div>

            <section className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-3 text-xs">
              <h2 className="text-sm font-semibold">来源网站统计 (Referring Websites)</h2>
              {analytics.referrerSites.length === 0 ? (
                <p className="text-slate-500">暂无来源网站点击数据。</p>
              ) : (
                <div className="space-y-2.5">
                  {analytics.referrerSites.map((s) => (
                    <div key={s.host} className="space-y-1">
                      <div className="flex justify-between">
                        <span className="font-mono font-semibold">{s.host} <span className="font-sans font-normal text-slate-400">· {s.channel}</span></span>
                        <span className="font-mono">{s.clicks} ({s.uniqueVisitors} UV · {s.share}%)</span>
                      </div>
                      <div className="h-1.5 bg-slate-100 dark:bg-slate-800 rounded-full overflow-hidden">
                        <div className="h-full bg-blue-600" style={{ width: `${Math.max(3, s.share)}%` }} />
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </section>

            <section className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] overflow-x-auto text-xs">
              <div className="px-5 py-3.5 border-b border-slate-200 dark:border-slate-800 font-semibold text-sm">最近访问来源明细</div>
              <table className="w-full text-left border-collapse">
                <thead>
                  <tr className="border-b border-slate-200 dark:border-slate-800 bg-slate-50 dark:bg-slate-900/50 text-slate-500">
                    <th className="py-2.5 px-4">时间</th>
                    <th className="py-2.5 px-3">短链</th>
                    <th className="py-2.5 px-3">来源网站 / URL</th>
                    <th className="py-2.5 px-3">GeoIP</th>
                    <th className="py-2.5 px-4 text-right">终端</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-200 dark:divide-slate-800">
                  {analytics.recentClicks.map((c) => (
                    <tr key={c.id}>
                      <td className="py-2.5 px-4 font-mono text-slate-500 whitespace-nowrap">{c.timestamp.replace('T', ' ').slice(0, 19)}</td>
                      <td className="py-2.5 px-3 font-mono text-blue-600">/{c.slug}</td>
                      <td className="py-2.5 px-3">
                        <div className="font-mono font-medium">{c.referrerHost}</div>
                        {c.referrerUrl && <div className="text-[11px] font-mono text-slate-400 truncate max-w-xs">{c.referrerUrl}</div>}
                      </td>
                      <td className="py-2.5 px-3">{c.countryCode} · {c.region}</td>
                      <td className="py-2.5 px-4 text-right">{c.device}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </section>
          </div>
        )}

        {/* Multi-Domain Management & SEO (Admin-Only) */}
        {activeTab === 'domains' && isAdmin && (
          <DomainsPanel
            domains={domains}
            seoIndexNowKey={settings?.seoIndexNowKey || ''}
            isAdmin={isAdmin}
            onRefresh={loadWorkspace}
          />
        )}

        {/* Users, RBAC & Quota Tiers (Admin-Only) */}
        {activeTab === 'users' && isAdmin && (
          <UsersPanel
            users={usersList}
            tierPolicies={tierPolicies}
            allowRegistration={Boolean(settings?.allowRegistration)}
            currentUserId={user.id}
            onRefresh={loadWorkspace}
          />
        )}

        {/* REST API Keys & MCP Server (Tier / Per-User Gated) */}
        {activeTab === 'api_mcp' && canUseApiMcp && (
          <ApiMcpPanel
            apiKeys={apiKeys}
            issuerUrl={settings?.issuerUrl || window.location.origin}
            isAdmin={isAdmin}
            onRefresh={loadWorkspace}
          />
        )}

        {/* Audit Logs & Scheduled Database Backups (Admin-Only) */}
        {activeTab === 'audit_cron' && isAdmin && (
          <AuditBackupPanel
            auditLogs={auditData.auditLogs}
            backups={auditData.backups}
            cronTasks={auditData.cronTasks}
            auditRetentionDays={auditData.auditRetentionDays}
            backupRetentionCount={auditData.backupRetentionCount}
            dbDriver={auditData.dbDriver}
            onRefresh={loadWorkspace}
          />
        )}

        {/* Dual-Mode Interstitial Online Template Editor (Admin-Only) */}
        {activeTab === 'interstitial' && isAdmin && (interstitial || invalidInterstitial) && (
          <div className="space-y-5">
            {/* Mode Switcher */}
            <div className="flex flex-wrap items-center gap-2 border-b border-slate-200 dark:border-slate-800 pb-3 text-xs">
              <button
                type="button"
                onClick={() => setInterstitialMode('307')}
                className={`inline-flex items-center gap-1.5 px-3.5 py-2 rounded-lg font-medium border ${
                  interstitialMode === '307'
                    ? 'border-blue-600 bg-blue-600 text-white'
                    : 'border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] text-slate-600 dark:text-slate-300'
                }`}
              >
                <FileCode2 className="w-3.5 h-3.5" />
                307 安全过渡中间页模板
              </button>
              <button
                type="button"
                onClick={() => setInterstitialMode('invalid')}
                className={`inline-flex items-center gap-1.5 px-3.5 py-2 rounded-lg font-medium border ${
                  interstitialMode === 'invalid'
                    ? 'border-amber-600 bg-amber-600 text-white'
                    : 'border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] text-slate-600 dark:text-slate-300'
                }`}
              >
                <AlertTriangle className="w-3.5 h-3.5" />
                失效网址自动提示中间页（待恢复模板）
                {invalidInterstitial && (
                  <span
                    className={`ml-1 px-1.5 py-0.5 rounded text-[10px] font-semibold ${
                      interstitialMode === 'invalid'
                        ? 'bg-white/20 text-white'
                        : invalidInterstitial.enabled
                          ? 'bg-emerald-50 text-emerald-700 dark:bg-emerald-950/40 dark:text-emerald-300'
                          : 'bg-slate-100 text-slate-500 dark:bg-slate-800'
                    }`}
                  >
                    {invalidInterstitial.enabled ? '已启用' : '已关闭'}
                  </span>
                )}
              </button>
            </div>

            {interstitialMode === '307' && interstitial && (
              <>
                <div className="grid grid-cols-1 md:grid-cols-4 gap-3 text-xs">
                  {PRESETS.map((p) => (
                    <button
                      key={p.id}
                      type="button"
                      disabled={!isAdmin}
                      onClick={() => setInterstitial((prev) => (prev ? { ...prev, preset: p.id, ...p.defaults } : prev))}
                      className={`text-left p-3.5 rounded-[10px] border bg-white dark:bg-[#111827] space-y-1 ${
                        interstitial.preset === p.id ? 'border-blue-600' : 'border-slate-200 dark:border-slate-800'
                      }`}
                    >
                      <div className="font-semibold">{p.label}</div>
                      <div className="text-[11px] text-slate-500">{p.desc}</div>
                    </button>
                  ))}
                </div>

                <div className="grid grid-cols-1 lg:grid-cols-12 gap-6">
                  <form onSubmit={handleSaveInterstitial} className="lg:col-span-6 bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-3 text-xs">
                    <div className="flex items-center justify-between">
                      <span className="font-semibold text-sm">307 中间页模板配置</span>
                      {isAdmin && (
                        <button type="submit" className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-lg bg-blue-600 text-white font-medium">
                          <Save className="w-3.5 h-3.5" />
                          保存模板
                        </button>
                      )}
                    </div>
                    <div className="grid grid-cols-3 gap-2">
                      <label className="space-y-1">
                        <span>倒计时(秒)</span>
                        <input type="number" min={0} max={15} disabled={!isAdmin} value={interstitial.countdown_seconds} onChange={(e) => setInterstitial({ ...interstitial, countdown_seconds: Number(e.target.value) })} className="w-full px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
                      </label>
                      <label className="space-y-1">
                        <span>品牌名称</span>
                        <input disabled={!isAdmin} value={interstitial.brand_name} onChange={(e) => setInterstitial({ ...interstitial, brand_name: e.target.value })} className="w-full px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                      </label>
                      <label className="space-y-1">
                        <span>主色调</span>
                        <input disabled={!isAdmin} value={interstitial.primary_color} onChange={(e) => setInterstitial({ ...interstitial, primary_color: e.target.value })} className="w-full px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
                      </label>
                    </div>
                    <label className="block space-y-1">
                      <span>主标题</span>
                      <input disabled={!isAdmin} value={interstitial.headline} onChange={(e) => setInterstitial({ ...interstitial, headline: e.target.value })} className="w-full px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                    </label>
                    <label className="block space-y-1">
                      <span>副标题</span>
                      <input disabled={!isAdmin} value={interstitial.subtitle} onChange={(e) => setInterstitial({ ...interstitial, subtitle: e.target.value })} className="w-full px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                    </label>
                    <label className="block space-y-1">
                      <span>安全提示 / 公告</span>
                      <input disabled={!isAdmin} value={interstitial.safety_tip} onChange={(e) => setInterstitial({ ...interstitial, safety_tip: e.target.value })} className="w-full px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                    </label>
                    <label className="inline-flex items-center gap-2 pt-1">
                      <input type="checkbox" disabled={!isAdmin} checked={interstitial.use_custom_html} onChange={(e) => setInterstitial({ ...interstitial, use_custom_html: e.target.checked })} />
                      <Code2 className="w-3.5 h-3.5 text-blue-600" />
                      <span>启用自定义 HTML 模板源码</span>
                    </label>
                    {interstitial.use_custom_html && (
                      <textarea
                        rows={10}
                        disabled={!isAdmin}
                        value={interstitial.custom_html}
                        onChange={(e) => setInterstitial({ ...interstitial, custom_html: e.target.value })}
                        placeholder="支持 {{BRAND_NAME}}, {{HEADLINE}}, {{SUBTITLE}}, {{TARGET_URL}}, {{TARGET_HOST}}, {{CTA_TEXT}}, {{COUNTDOWN}}"
                        className="w-full p-3 font-mono text-[11px] rounded-lg bg-slate-950 text-slate-100 border border-slate-700"
                      />
                    )}
                  </form>

                  <section className="lg:col-span-6 bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] overflow-hidden">
                    <div className="px-4 py-3 border-b border-slate-200 dark:border-slate-800 text-xs font-semibold flex items-center gap-2">
                      <Eye className="w-4 h-4 text-blue-600" />
                      307 中间页实时沙箱预览
                    </div>
                    <iframe title="307 Preview" sandbox="allow-scripts" srcDoc={previewHtml} className="w-full h-[460px] bg-white" />
                  </section>
                </div>
              </>
            )}

            {interstitialMode === 'invalid' && invalidInterstitial && (
              <>
                <div className="rounded-[10px] border border-amber-200 dark:border-amber-900/60 bg-amber-50/60 dark:bg-amber-950/20 px-4 py-3 flex flex-wrap items-center justify-between gap-3 text-xs">
                  <label className="flex items-start gap-2.5 cursor-pointer">
                    <input
                      type="checkbox"
                      disabled={!isAdmin}
                      checked={invalidInterstitial.enabled}
                      onChange={(e) => setInvalidInterstitial({ ...invalidInterstitial, enabled: e.target.checked })}
                      className="mt-0.5"
                    />
                    <span>
                      <strong className="block text-slate-900 dark:text-slate-100">
                        检测到失效短链时，自动转向此「待恢复」本地提示中间页（HTTP 503）
                      </strong>
                      <span className="block text-slate-600 dark:text-slate-400 mt-0.5">
                        开启后，任何被标记为「无效网址」的短链都会秒开本页提示目标站点访问异常待恢复，避免访客浏览器长时间卡顿超时；访客仍可点击重试或（如允许）直接访问原网址（?force=1）。
                      </span>
                    </span>
                  </label>
                </div>

                <div className="grid grid-cols-1 md:grid-cols-4 gap-3 text-xs">
                  {INVALID_PRESETS.map((p) => (
                    <button
                      key={p.id}
                      type="button"
                      disabled={!isAdmin}
                      onClick={() =>
                        setInvalidInterstitial((prev) =>
                          prev ? { ...prev, preset: p.id, use_custom_html: false, ...p.defaults } : prev,
                        )
                      }
                      className={`text-left p-3.5 rounded-[10px] border bg-white dark:bg-[#111827] space-y-1 ${
                        invalidInterstitial.preset === p.id ? 'border-amber-600' : 'border-slate-200 dark:border-slate-800'
                      }`}
                    >
                      <div className="font-semibold">{p.label}</div>
                      <div className="text-[11px] text-slate-500">{p.desc}</div>
                    </button>
                  ))}
                </div>

                <div className="grid grid-cols-1 lg:grid-cols-12 gap-6">
                  <form onSubmit={handleSaveInvalidInterstitial} className="lg:col-span-6 bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-3 text-xs">
                    <div className="flex items-center justify-between gap-2">
                      <span className="font-semibold text-sm">失效网址提示中间页配置</span>
                      <div className="flex items-center gap-2">
                        {isAdmin && (
                          <button
                            type="button"
                            onClick={() => {
                              const preset = INVALID_PRESETS.find((x) => x.id === invalidInterstitial.preset) || INVALID_PRESETS[0];
                              setInvalidInterstitial((prev) =>
                                prev ? { ...prev, ...preset.defaults, use_custom_html: false } : prev,
                              );
                            }}
                            className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 text-slate-600 dark:text-slate-300"
                          >
                            <RotateCcw className="w-3.5 h-3.5" />
                            恢复预设
                          </button>
                        )}
                        {isAdmin && (
                          <button type="submit" className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-lg bg-amber-600 hover:bg-amber-700 text-white font-medium">
                            <Save className="w-3.5 h-3.5" />
                            保存失效页模板
                          </button>
                        )}
                      </div>
                    </div>

                    <div className="grid grid-cols-2 gap-2">
                      <label className="space-y-1">
                        <span>品牌名称</span>
                        <input disabled={!isAdmin} value={invalidInterstitial.brand_name} onChange={(e) => setInvalidInterstitial({ ...invalidInterstitial, brand_name: e.target.value })} className="w-full px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                      </label>
                      <label className="space-y-1">
                        <span>主色调</span>
                        <input disabled={!isAdmin} value={invalidInterstitial.primary_color} onChange={(e) => setInvalidInterstitial({ ...invalidInterstitial, primary_color: e.target.value })} className="w-full px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
                      </label>
                    </div>
                    <label className="block space-y-1">
                      <span>主标题（提示目标网址异常）</span>
                      <input disabled={!isAdmin} value={invalidInterstitial.headline} onChange={(e) => setInvalidInterstitial({ ...invalidInterstitial, headline: e.target.value })} className="w-full px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                    </label>
                    <label className="block space-y-1">
                      <span>详细说明文案</span>
                      <textarea rows={2} disabled={!isAdmin} value={invalidInterstitial.subtitle} onChange={(e) => setInvalidInterstitial({ ...invalidInterstitial, subtitle: e.target.value })} className="w-full px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                    </label>
                    <label className="block space-y-1">
                      <span>待恢复状态提示栏</span>
                      <input disabled={!isAdmin} value={invalidInterstitial.status_note} onChange={(e) => setInvalidInterstitial({ ...invalidInterstitial, status_note: e.target.value })} className="w-full px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                    </label>
                    <div className="grid grid-cols-2 gap-2">
                      <label className="space-y-1">
                        <span>重试按钮文案</span>
                        <input disabled={!isAdmin} value={invalidInterstitial.retry_text} onChange={(e) => setInvalidInterstitial({ ...invalidInterstitial, retry_text: e.target.value })} className="w-full px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                      </label>
                      <label className="space-y-1">
                        <span>底部联系 / 客服提示</span>
                        <input disabled={!isAdmin} value={invalidInterstitial.support_contact} onChange={(e) => setInvalidInterstitial({ ...invalidInterstitial, support_contact: e.target.value })} className="w-full px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                      </label>
                    </div>

                    <div className="flex flex-wrap gap-4 pt-1">
                      <label className="inline-flex items-center gap-1.5">
                        <input type="checkbox" disabled={!isAdmin} checked={invalidInterstitial.show_error_reason} onChange={(e) => setInvalidInterstitial({ ...invalidInterstitial, show_error_reason: e.target.checked })} />
                        <span>展示诊断原因与检测时间</span>
                      </label>
                      <label className="inline-flex items-center gap-1.5">
                        <input type="checkbox" disabled={!isAdmin} checked={invalidInterstitial.show_target_url} onChange={(e) => setInvalidInterstitial({ ...invalidInterstitial, show_target_url: e.target.checked })} />
                        <span>展示目标网址</span>
                      </label>
                      <label className="inline-flex items-center gap-1.5">
                        <input type="checkbox" disabled={!isAdmin} checked={invalidInterstitial.show_direct_link} onChange={(e) => setInvalidInterstitial({ ...invalidInterstitial, show_direct_link: e.target.checked })} />
                        <span>允许访客点击“仍直接打开原网址”</span>
                      </label>
                    </div>

                    <label className="inline-flex items-center gap-2 pt-1">
                      <input type="checkbox" disabled={!isAdmin} checked={invalidInterstitial.use_custom_html} onChange={(e) => setInvalidInterstitial({ ...invalidInterstitial, use_custom_html: e.target.checked })} />
                      <Code2 className="w-3.5 h-3.5 text-amber-600" />
                      <span>启用自定义 HTML 模板源码</span>
                    </label>
                    {invalidInterstitial.use_custom_html && (
                      <textarea
                        rows={10}
                        disabled={!isAdmin}
                        value={invalidInterstitial.custom_html}
                        onChange={(e) => setInvalidInterstitial({ ...invalidInterstitial, custom_html: e.target.value })}
                        placeholder="支持 {{BRAND_NAME}}, {{HEADLINE}}, {{SUBTITLE}}, {{STATUS_NOTE}}, {{RETRY_TEXT}}, {{SUPPORT_CONTACT}}, {{TARGET_URL}}, {{TARGET_HOST}}, {{ERROR_REASON}}, {{CHECKED_AT}}"
                        className="w-full p-3 font-mono text-[11px] rounded-lg bg-slate-950 text-slate-100 border border-slate-700"
                      />
                    )}
                  </form>

                  <section className="lg:col-span-6 bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] overflow-hidden">
                    <div className="px-4 py-3 border-b border-slate-200 dark:border-slate-800 text-xs font-semibold flex items-center justify-between gap-2">
                      <span className="inline-flex items-center gap-2">
                        <Eye className="w-4 h-4 text-amber-600" />
                        失效网址提示页实时沙箱预览
                      </span>
                      <span className="font-mono text-[11px] text-slate-400">HTTP 503 · noindex</span>
                    </div>
                    <iframe title="Invalid Link Interstitial Preview" sandbox="allow-scripts" srcDoc={invalidPreviewHtml} className="w-full h-[500px] bg-white" />
                  </section>
                </div>
              </>
            )}
          </div>
        )}

        {/* Settings: Reorganized into Clean Sections (Admin-Only) */}
        {activeTab === 'settings' && isAdmin && settings && (
          <form onSubmit={handleSaveSettings} className="space-y-6 text-xs">
            {/* Unified Top Action Bar */}
            <div className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] px-5 py-4 flex flex-wrap items-center justify-between gap-4">
              <div>
                <h2 className="text-sm font-semibold">系统设置与 OAuth 集成</h2>
                <p className="text-slate-500 mt-0.5">
                  OAuth 状态:{' '}
                  <strong className={settings.oauthEnabled ? 'text-emerald-600' : 'text-amber-600'}>
                    {settings.oauthEnabled
                      ? `已连接并启用 (${settings.oauthSecretHint || '••••'})`
                      : '未连接 · 未启用'}
                  </strong>{' '}
                  · 已拦截异常请求: {settings.blockedRequestsCount}
                </p>
              </div>
              <div className="flex items-center gap-3">
                {isAdmin && (
                  <button type="submit" className="px-4 py-2 rounded-lg bg-blue-600 hover:bg-blue-700 text-white font-medium whitespace-nowrap shrink-0">
                    保存配置
                  </button>
                )}
              </div>
            </div>

            {/* Section 1: System Basics & Root Path Routing */}
            <section className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-4">
              <div className="flex items-center gap-2 border-b border-slate-200 dark:border-slate-800 pb-3">
                <Globe className="w-4 h-4 text-blue-600 shrink-0" />
                <div>
                  <h3 className="text-sm font-semibold">系统基础与路由设置</h3>
                  <p className="text-slate-500">管理后台入口路径与站点根路径 `/` 的 301 跳转规则。</p>
                </div>
              </div>

              <div className="rounded-lg border border-slate-200 dark:border-slate-800 bg-slate-50/50 dark:bg-slate-900/40 p-4 space-y-3">
                <label className="flex items-start gap-2.5 cursor-pointer">
                  <input
                    type="checkbox"
                    disabled={!isAdmin}
                    checked={settings.rootRedirectEnabled}
                    onChange={(e) => setSettings({ ...settings, rootRedirectEnabled: e.target.checked })}
                    className="mt-0.5"
                  />
                  <span>
                    <strong className="block text-slate-900 dark:text-slate-100">根路径 `/` 固定 HTTP 301 永久跳转</strong>
                    <span className="block text-slate-500 mt-0.5">
                      {settings.rootRedirectEnabled
                        ? `已启用：访问 / 固定返回 HTTP 301 至下方目标网址（管理后台请通过 ${settings.adminPath || '/admin'} 进入）。`
                        : '未启用：访问 `/` 将展示默认入口页；勾选后可配置 301 跳转目标网址。'}
                    </span>
                  </span>
                </label>

                {settings.rootRedirectEnabled && (
                  <label className="block space-y-1 pl-6 pt-1">
                    <span className="text-slate-600 dark:text-slate-400 font-medium">根路径 `/` 301 跳转目标网址</span>
                    <input
                      type="url"
                      required
                      disabled={!isAdmin}
                      value={settings.rootRedirectUrl}
                      onChange={(e) => setSettings({ ...settings, rootRedirectUrl: e.target.value })}
                      placeholder="https://wimotek.com"
                      className="w-full px-3 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-950"
                    />
                  </label>
                )}
              </div>

              <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
                <label className="space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">自定义管理后台入口路径</span>
                  <input
                    disabled={!isAdmin}
                    value={settings.adminPath}
                    onChange={(e) => setSettings({ ...settings, adminPath: e.target.value })}
                    placeholder="/admin"
                    className="w-full px-3 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                  <span className="block text-[11px] text-slate-500">
                    修改后旧入口（如 /admin）将立即返回 404，仅新路径可进入管理后台；服务启动日志亦会打印当前入口路径备查。
                  </span>
                </label>
              </div>
            </section>

            {/* Section 2: wimotek/Oauth Unified Authentication */}
            <section className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-4">
              <div className="flex items-center gap-2 border-b border-slate-200 dark:border-slate-800 pb-3">
                <Lock className="w-4 h-4 text-blue-600 shrink-0" />
                <div>
                  <h3 className="text-sm font-semibold">wimotek/Oauth 统一身份认证 (OIDC PKCE S256)</h3>
                  <p className="text-slate-500">配置 OIDC 参数后，点击「连接 OAuth」校验通过才会启用。</p>
                </div>
              </div>

              {/* Dedicated OAuth Connect / Disconnect Status Bar */}
              <div
                className={`p-3.5 rounded-lg border flex flex-wrap items-center justify-between gap-3 ${
                  settings.oauthEnabled
                    ? 'border-emerald-200 dark:border-emerald-900/60 bg-emerald-50/60 dark:bg-emerald-950/20'
                    : 'border-slate-200 dark:border-slate-800 bg-slate-50 dark:bg-slate-900/50'
                }`}
              >
                <div className="space-y-0.5 min-w-0">
                  <div className="font-semibold flex items-center gap-2">
                    <span className={`inline-block w-2 h-2 rounded-full ${settings.oauthEnabled ? 'bg-emerald-500' : 'bg-slate-400'}`} />
                    {settings.oauthEnabled ? 'wimotek/Oauth 已连接 · 启用状态' : 'wimotek/Oauth 未连接 · 未启用'}
                  </div>
                  <p className="text-slate-500">
                    {settings.oauthEnabled
                      ? `当前已连接 ${settings.oauthIssuerUrl} (Client ID: ${settings.oauthClientId})。`
                      : '填写 Issuer URL、Client ID、Client Secret 与 Callback 回调地址后，点击右侧「连接 OAuth」校验通过才会启用。'}
                  </p>
                </div>
                {isAdmin && (
                  <div className="flex items-center gap-2 shrink-0">
                    {settings.oauthEnabled ? (
                      <>
                        <button
                          type="button"
                          disabled={oauthConnecting}
                          onClick={handleConnectOAuth}
                          className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 font-medium"
                        >
                          <Plug className="w-3.5 h-3.5" />
                          {oauthConnecting ? '校验中...' : '重新连接'}
                        </button>
                        <button
                          type="button"
                          disabled={oauthConnecting}
                          onClick={handleDisconnectOAuth}
                          className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border border-red-300 dark:border-red-900/70 bg-white dark:bg-slate-900 text-red-600 font-medium"
                        >
                          <Unplug className="w-3.5 h-3.5" />
                          断开连接
                        </button>
                      </>
                    ) : (
                      <button
                        type="button"
                        disabled={oauthConnecting}
                        onClick={handleConnectOAuth}
                        className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-lg bg-emerald-600 hover:bg-emerald-700 text-white font-medium"
                      >
                        <Plug className="w-3.5 h-3.5" />
                        {oauthConnecting ? '正在连接...' : '连接 OAuth'}
                      </button>
                    )}
                  </div>
                )}
              </div>

              {/* Core OAuth Fields (Callback placed directly outside Advanced) */}
              <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
                <label className="space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">OIDC Issuer URL</span>
                  <input
                    disabled={!isAdmin}
                    value={settings.oauthIssuerUrl}
                    onChange={(e) => setSettings({ ...settings, oauthIssuerUrl: e.target.value })}
                    className="w-full px-3 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>

                <label className="space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">OIDC Client ID (PKCE S256)</span>
                  <input
                    disabled={!isAdmin}
                    value={settings.oauthClientId}
                    onChange={(e) => setSettings({ ...settings, oauthClientId: e.target.value })}
                    className="w-full px-3 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>

                <div className="space-y-1">
                  <label htmlFor="prod-oauth-secret" className="text-slate-600 dark:text-slate-400 block">
                    OAuth Client Secret（留空保持已配置密钥不变）
                  </label>
                  <div className="relative">
                    <input
                      id="prod-oauth-secret"
                      type={showClientSecret ? 'text' : 'password'}
                      autoComplete="new-password"
                      disabled={!isAdmin}
                      value={oauthClientSecret}
                      onChange={(e) => setOauthClientSecret(e.target.value)}
                      placeholder={settings.oauthConfigured ? `已配置 (${settings.oauthSecretHint || '••••'})，输入新密钥可覆盖` : '输入 OAuth Client Secret'}
                      className="w-full px-3 py-2 pr-9 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                    />
                    <button
                      type="button"
                      onClick={() => setShowClientSecret((v) => !v)}
                      aria-label={showClientSecret ? '隐藏 Client Secret' : '显示 Client Secret'}
                      className="absolute right-2.5 top-1/2 -translate-y-1/2 text-slate-400 hover:text-slate-700"
                    >
                      {showClientSecret ? <EyeOff className="w-4 h-4" /> : <Eye className="w-4 h-4" />}
                    </button>
                  </div>
                </div>

                <label className="space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">OAuth Callback URL (Redirect URI)</span>
                  <input
                    disabled={!isAdmin}
                    value={settings.oauthRedirectUri}
                    onChange={(e) => setSettings({ ...settings, oauthRedirectUri: e.target.value })}
                    placeholder="https://wimotek.com/auth/callback"
                    className="w-full px-3 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>

                <label className="space-y-1 md:col-span-2">
                  <span className="text-slate-600 dark:text-slate-400">
                    登录入口模式 (<span className="font-mono">OAUTH_LOGIN_MODE</span> · 实时切换)
                  </span>
                  <select
                    disabled={!isAdmin}
                    value={settings.oauthLoginMode || (settings.oauthAutoRedirect ? 'direct_redirect' : 'local_button')}
                    onChange={(e) => {
                      const nextMode = e.target.value === 'direct_redirect' ? 'direct_redirect' : 'local_button';
                      setSettings({
                        ...settings,
                        oauthLoginMode: nextMode,
                        oauthAutoRedirect: nextMode === 'direct_redirect',
                      });
                    }}
                    className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  >
                    <option value="local_button">模式 B (local_button)：本地登录页 + wimotek/Oauth 按钮（退出直接回到登录页）</option>
                    <option value="direct_redirect">模式 A (direct_redirect)：未登录直接跳转 wimotek/Oauth（退出进入静态 /logged-out 防死循环）</option>
                  </select>
                  <p className="text-[11px] text-slate-500">
                    只需配置以上 5 项参数，授权/令牌/用户信息/JWKS 端点全部由 <span className="font-mono">/.well-known/openid-configuration</span> 自动发现并缓存，内置瞬断（522/525）自动重建连接重试。
                  </p>
                </label>
              </div>

              {/* Collapsible Advanced OAuth Section (Hidden by Default) */}
              <div className="rounded-lg border border-slate-200 dark:border-slate-800 overflow-hidden">
                <button
                  type="button"
                  onClick={() => setShowOAuthAdvanced((v) => !v)}
                  aria-expanded={showOAuthAdvanced}
                  className="w-full px-4 py-2.5 bg-slate-50 dark:bg-slate-900/50 hover:bg-slate-100 dark:hover:bg-slate-800/60 flex items-center justify-between gap-2 text-left"
                >
                  <span className="inline-flex items-center gap-2 font-semibold text-slate-800 dark:text-slate-200">
                    {showOAuthAdvanced ? <ChevronDown className="w-4 h-4 text-slate-500" /> : <ChevronRight className="w-4 h-4 text-slate-500" />}
                    <SlidersHorizontal className="w-3.5 h-3.5 text-blue-600" />
                    高级配置 (Advanced · Discovery 端点 / 封禁事件 Webhook)
                  </span>
                  <span className="text-[11px] text-slate-500">可选高级能力，默认折叠</span>
                </button>

                {showOAuthAdvanced && (
                  <div className="p-4 space-y-4 border-t border-slate-200 dark:border-slate-800">
                    <div className="p-3 rounded-lg bg-slate-50 dark:bg-slate-900/60 border border-slate-200 dark:border-slate-800 grid grid-cols-1 md:grid-cols-2 gap-1.5 text-[11px] font-mono text-slate-600 dark:text-slate-300">
                      <div>Discovery: {settings.oauthIssuerUrl.replace(/\/+$/, '')}/.well-known/openid-configuration</div>
                      <div>JWKS (RS256): {settings.oauthIssuerUrl.replace(/\/+$/, '')}/.well-known/jwks.json</div>
                      <div>Authorize: {settings.oauthIssuerUrl.replace(/\/+$/, '')}/oauth/authorize</div>
                      <div>Token: {settings.oauthIssuerUrl.replace(/\/+$/, '')}/oauth/token</div>
                      <div>Userinfo: {settings.oauthIssuerUrl.replace(/\/+$/, '')}/oauth/userinfo</div>
                      <div>Event Webhook: POST /webhooks/oauth-events</div>
                    </div>

                    <div className="space-y-1.5">
                      <label htmlFor="prod-webhook-secret" className="block font-medium text-slate-700 dark:text-slate-300">
                        OAuth 封禁同步 Webhook 签名密钥（可选）
                      </label>
                      <p className="text-[11px] text-slate-500">
                        用途：校验 wimotek/Oauth 认证中心主动推送给本服务的用户封禁通知（POST /webhooks/oauth-events 的 user.banned 事件，请求头 X-Wimotek-Signature-256），以便立即踢下线。未启用 Webhook 推送时留空即可（留空默认复用 Client Secret）。
                      </p>
                      <div className="relative max-w-xl">
                        <input
                          id="prod-webhook-secret"
                          type={showWebhookSecret ? 'text' : 'password'}
                          autoComplete="new-password"
                          disabled={!isAdmin}
                          value={oauthWebhookSecret}
                          onChange={(e) => setOauthWebhookSecret(e.target.value)}
                          placeholder={settings.oauthWebhookSecretConfigured ? '已配置签名密钥，留空保持不变' : '可选：留空默认复用 Client Secret'}
                          className="w-full px-3 py-2 pr-9 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                        />
                        <button
                          type="button"
                          onClick={() => setShowWebhookSecret((v) => !v)}
                          aria-label={showWebhookSecret ? '隐藏 Webhook Secret' : '显示 Webhook Secret'}
                          className="absolute right-2.5 top-1/2 -translate-y-1/2 text-slate-400 hover:text-slate-700"
                        >
                          {showWebhookSecret ? <EyeOff className="w-4 h-4" /> : <Eye className="w-4 h-4" />}
                        </button>
                      </div>
                    </div>
                  </div>
                )}
              </div>
            </section>

            {/* Section 3: Anti-Bot Verification & Rate-Limit Protection */}
            <section className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-200 dark:border-slate-800 pb-3">
                <div className="flex items-center gap-2">
                  <ShieldCheck className="w-4 h-4 text-blue-600 shrink-0" />
                  <div>
                    <h3 className="text-sm font-semibold">防机器人与防刷限流保护</h3>
                    <p className="text-slate-500">统一配置本地登录防机器人校验模式与防爆破 / 短链防刷阈值。</p>
                  </div>
                </div>
                <span className="font-mono text-slate-500">已拦截异常请求: {settings.blockedRequestsCount}</span>
              </div>

              <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
                <label className="space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">防机器人校验模式</span>
                  <select
                    disabled={!isAdmin}
                    value={settings.antiBotMode}
                    onChange={(e) => setSettings({ ...settings, antiBotMode: e.target.value as SettingsState['antiBotMode'] })}
                    className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  >
                    <option value="builtin">内置防AI验证（矢量扭曲图形 + SHA-256 算力 + 失败触发滑块 + IP绑定）</option>
                    <option value="turnstile">Cloudflare Turnstile</option>
                    <option value="off">仅 IP 限流</option>
                  </select>
                </label>

                {settings.antiBotMode === 'turnstile' && (
                  <label className="space-y-1">
                    <span className="text-slate-600 dark:text-slate-400">Cloudflare Turnstile Site Key</span>
                    <input
                      disabled={!isAdmin}
                      value={settings.turnstileSiteKey || ''}
                      onChange={(e) => setSettings({ ...settings, turnstileSiteKey: e.target.value })}
                      placeholder="0x4AAAAAAA..."
                      className="w-full px-3 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                    />
                  </label>
                )}
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
                <label className="space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">登录最大失败次数</span>
                  <input
                    type="number"
                    min={3}
                    max={50}
                    disabled={!isAdmin}
                    value={settings.loginRateLimitMax}
                    onChange={(e) => setSettings({ ...settings, loginRateLimitMax: Number(e.target.value) })}
                    className="w-full px-3 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>
                <label className="space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">登录封禁窗口 (分)</span>
                  <input
                    type="number"
                    min={1}
                    max={120}
                    disabled={!isAdmin}
                    value={settings.loginRateLimitWindowMin}
                    onChange={(e) => setSettings({ ...settings, loginRateLimitWindowMin: Number(e.target.value) })}
                    className="w-full px-3 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>
                <label className="space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">短链防刷限流 (次/分/IP)</span>
                  <input
                    type="number"
                    min={10}
                    max={10000}
                    disabled={!isAdmin}
                    value={settings.redirectRateLimitPerMin}
                    onChange={(e) => setSettings({ ...settings, redirectRateLimitPerMin: Number(e.target.value) })}
                    className="w-full px-3 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>
              </div>
            </section>

            {/* Section 4: Automatic URL Health Check (Anti-Stall & Invalid Marking) */}
            <section className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-4">
              <div className="flex items-center gap-2 border-b border-slate-200 dark:border-slate-800 pb-3">
                <Activity className="w-4 h-4 text-amber-600 shrink-0" />
                <div>
                  <h3 className="text-sm font-semibold">自动失效网址检测（防卡顿 / 自动标记）</h3>
                  <p className="text-slate-500">
                    使用 SSRF 安全探测 + 快速超时自动巡检目标网址（忽略 SSL/TLS 证书校验，兼容自签名证书与面板端口），发现死链、DNS 解析失败或超时站点后标记为「无效网址」，并自动转向待恢复中间页。
                  </p>
                </div>
              </div>

              <div className="grid grid-cols-1 md:grid-cols-3 gap-4 items-start">
                <label className="flex items-start gap-2.5 p-3 rounded-lg border border-slate-200 dark:border-slate-800 cursor-pointer">
                  <input
                    type="checkbox"
                    disabled={!isAdmin}
                    checked={settings.autoHealthCheckEnabled ?? true}
                    onChange={(e) => setSettings({ ...settings, autoHealthCheckEnabled: e.target.checked })}
                    className="mt-0.5"
                  />
                  <span>
                    <strong className="block text-slate-900 dark:text-slate-100">启用定时巡检任务</strong>
                    <span className="block text-slate-500 mt-0.5">配合 Cron 定时巡检所有短链有效性</span>
                  </span>
                </label>

                <label className="flex items-start gap-2.5 p-3 rounded-lg border border-slate-200 dark:border-slate-800 cursor-pointer">
                  <input
                    type="checkbox"
                    disabled={!isAdmin}
                    checked={settings.autoCheckOnCreate ?? true}
                    onChange={(e) => setSettings({ ...settings, autoCheckOnCreate: e.target.checked })}
                    className="mt-0.5"
                  />
                  <span>
                    <strong className="block text-slate-900 dark:text-slate-100">创建 / 修改时自动检测</strong>
                    <span className="block text-slate-500 mt-0.5">新增或更新目标网址后后台异步探测</span>
                  </span>
                </label>

                <label className="space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">单次探测超时时间 (秒, 2-15)</span>
                  <input
                    type="number"
                    min={2}
                    max={15}
                    disabled={!isAdmin}
                    value={settings.healthCheckTimeoutSec ?? 5}
                    onChange={(e) =>
                      setSettings({
                        ...settings,
                        healthCheckTimeoutSec: Math.min(15, Math.max(2, Number(e.target.value) || 5)),
                      })
                    }
                    className="w-full px-3 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>
              </div>
            </section>

            {/* Section 5: User Registration & Email Verification (SMTP) */}
            <section className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-200 dark:border-slate-800 pb-3">
                <div className="flex items-center gap-2">
                  <Mail className="w-4 h-4 text-blue-600 shrink-0" />
                  <div>
                    <h3 className="text-sm font-semibold">SMTP 邮件发信服务</h3>
                    <p className="text-slate-500">用于发送注册与修改邮箱的 6 位一次性验证码，支持常见邮箱服务商一键填充与在线连通性测试。</p>
                  </div>
                </div>
                <span className={`font-mono ${settings.smtpConfigured ? 'text-emerald-600 dark:text-emerald-400' : 'text-slate-500'}`}>
                  SMTP: {settings.smtpConfigured ? '已配置' : '未配置'}
                </span>
              </div>

              <div className="space-y-1.5">
                <div className="text-slate-500">常见服务商快速模板：</div>
                <div className="flex flex-wrap gap-1.5">
                  {SMTP_PRESETS.map((preset) => (
                    <button
                      key={preset.id}
                      type="button"
                      disabled={!isAdmin}
                      onClick={() => {
                        setSettings({
                          ...settings,
                          smtpHost: preset.host,
                          smtpPort: preset.port,
                          smtpEncryption: preset.encryption,
                        });
                        setSmtpPresetHint(preset.hint);
                      }}
                      className={`px-2.5 py-1 rounded-md border text-xs transition-colors ${
                        settings.smtpHost === preset.host
                          ? 'border-blue-600 bg-blue-50 dark:bg-blue-950/40 text-blue-700 dark:text-blue-300 font-medium'
                          : 'border-slate-300 dark:border-slate-700 text-slate-600 dark:text-slate-300 hover:bg-slate-50 dark:hover:bg-slate-800'
                      }`}
                    >
                      {preset.label}
                    </button>
                  ))}
                </div>
                {smtpPresetHint && <p className="text-[11px] text-blue-600 dark:text-blue-400">{smtpPresetHint}</p>}
              </div>

              <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-3">
                <label className="space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">SMTP 服务器地址</span>
                  <input
                    disabled={!isAdmin}
                    value={settings.smtpHost || ''}
                    onChange={(e) => setSettings({ ...settings, smtpHost: e.target.value })}
                    placeholder="smtp.qq.com / smtp.resend.com"
                    className="w-full px-3 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>
                <label className="space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">加密方式</span>
                  <select
                    disabled={!isAdmin}
                    value={settings.smtpEncryption || 'starttls'}
                    onChange={(e) => {
                      const enc = e.target.value as 'starttls' | 'ssl' | 'none';
                      const defaultPort = enc === 'ssl' ? 465 : enc === 'none' ? 25 : 587;
                      setSettings({ ...settings, smtpEncryption: enc, smtpPort: defaultPort });
                    }}
                    className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  >
                    <option value="starttls">STARTTLS（推荐 587）</option>
                    <option value="ssl">SSL / TLS（推荐 465）</option>
                    <option value="none">无加密（内网中继 25）</option>
                  </select>
                </label>
                <label className="space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">端口</span>
                  <input
                    type="number"
                    disabled={!isAdmin}
                    value={settings.smtpPort ?? 587}
                    onChange={(e) => setSettings({ ...settings, smtpPort: Number(e.target.value) || 587 })}
                    className="w-full px-3 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>
                <label className="space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">SMTP 账号</span>
                  <input
                    disabled={!isAdmin}
                    value={settings.smtpUsername || ''}
                    onChange={(e) => setSettings({ ...settings, smtpUsername: e.target.value })}
                    placeholder="noreply@wimotek.com"
                    className="w-full px-3 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>
                <div className="space-y-1">
                  <label htmlFor="prod-smtp-pass" className="text-slate-600 dark:text-slate-400 block">SMTP 授权码 / 密码</label>
                  <div className="relative">
                    <input
                      id="prod-smtp-pass"
                      type={showSmtpPassword ? 'text' : 'password'}
                      autoComplete="new-password"
                      disabled={!isAdmin}
                      value={smtpPassword}
                      onChange={(e) => setSmtpPassword(e.target.value)}
                      placeholder={settings.smtpPasswordConfigured || settings.smtpConfigured ? '已配置，留空保持不变' : '输入发信密码或授权码'}
                      className="w-full px-3 py-2 pr-8 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                    />
                    <button
                      type="button"
                      onClick={() => setShowSmtpPassword((v) => !v)}
                      aria-label="切换显示 SMTP 密码"
                      className="absolute right-2 top-1/2 -translate-y-1/2 text-slate-400 hover:text-slate-700"
                    >
                      {showSmtpPassword ? <EyeOff className="w-3.5 h-3.5" /> : <Eye className="w-3.5 h-3.5" />}
                    </button>
                  </div>
                </div>
                <label className="space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">发件人名称 (From Name)</span>
                  <input
                    disabled={!isAdmin}
                    value={settings.smtpFromName || 'wimotek/url'}
                    onChange={(e) => setSettings({ ...settings, smtpFromName: e.target.value })}
                    placeholder="wimotek/url"
                    className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>
                <label className="space-y-1 md:col-span-2 lg:col-span-3">
                  <span className="text-slate-600 dark:text-slate-400">发件人邮箱地址 (From)</span>
                  <input
                    disabled={!isAdmin}
                    value={settings.smtpFrom || ''}
                    onChange={(e) => setSettings({ ...settings, smtpFrom: e.target.value })}
                    placeholder="noreply@wimotek.com（留空则默认使用 SMTP 账号）"
                    className="w-full px-3 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>
              </div>

              <div className="pt-3 border-t border-slate-200 dark:border-slate-800 flex flex-wrap items-center gap-2.5">
                <span className="text-slate-500">连通性测试：</span>
                <input
                  type="email"
                  disabled={!isAdmin}
                  value={smtpTestEmail}
                  onChange={(e) => setSmtpTestEmail(e.target.value)}
                  placeholder={`测试收件邮箱（默认 ${user.email}）`}
                  className="flex-1 min-w-[220px] px-3 py-1.5 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                />
                <button
                  type="button"
                  disabled={!isAdmin || smtpTesting}
                  onClick={handleSendTestSmtp}
                  className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-lg border border-blue-600 text-blue-600 dark:text-blue-400 hover:bg-blue-50 dark:hover:bg-blue-950/30 font-medium disabled:opacity-50"
                >
                  <Send className="w-3.5 h-3.5" />
                  {smtpTesting ? '发送中...' : '发送测试邮件'}
                </button>
              </div>
            </section>
          </form>
        )}
      </main>

      {/* Personal Account Settings Modal (Nickname + Email Change with Verification + Password Change) */}
      {editNicknameOpen && (
        <div className="fixed inset-0 z-50 bg-slate-950/60 flex items-center justify-center p-4">
          <div className="w-full max-w-lg bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-4 shadow-xl text-xs">
            <div className="flex items-center justify-between border-b border-slate-200 dark:border-slate-800 pb-3">
              <div>
                <h3 className="text-sm font-semibold">个人账号设置</h3>
                <p className="font-mono text-slate-500 mt-0.5">{user.email}</p>
              </div>
              <button type="button" onClick={() => setEditNicknameOpen(false)} aria-label="关闭弹窗" className="text-slate-400 hover:text-slate-700">
                <X className="w-4 h-4" />
              </button>
            </div>

            <div className="grid grid-cols-3 gap-1.5 p-1 rounded-lg bg-slate-100 dark:bg-slate-800/80">
              <button
                type="button"
                onClick={() => setProfileTab('profile')}
                className={`py-2 rounded-md font-medium transition-colors ${
                  profileTab === 'profile'
                    ? 'bg-white dark:bg-slate-900 text-slate-900 dark:text-white shadow-sm'
                    : 'text-slate-600 dark:text-slate-400'
                }`}
              >
                基本资料
              </button>
              <button
                type="button"
                onClick={() => setProfileTab('email')}
                className={`py-2 rounded-md font-medium transition-colors ${
                  profileTab === 'email'
                    ? 'bg-white dark:bg-slate-900 text-slate-900 dark:text-white shadow-sm'
                    : 'text-slate-600 dark:text-slate-400'
                }`}
              >
                修改邮箱
              </button>
              <button
                type="button"
                onClick={() => setProfileTab('password')}
                className={`py-2 rounded-md font-medium transition-colors ${
                  profileTab === 'password'
                    ? 'bg-white dark:bg-slate-900 text-slate-900 dark:text-white shadow-sm'
                    : 'text-slate-600 dark:text-slate-400'
                }`}
              >
                修改密码
              </button>
            </div>

            {profileTab === 'profile' && (
              <form onSubmit={handleSaveMyNickname} className="space-y-4">
                <div className="p-3 rounded-lg bg-slate-50 dark:bg-slate-900/60 border border-slate-200 dark:border-slate-800 space-y-1.5">
                  <div className="flex items-center justify-between">
                    <span className="text-slate-500">当前邮箱</span>
                    <span className="font-mono font-medium text-slate-800 dark:text-slate-100">
                      {user.email}{' '}
                      {(user.emailVerified || user.email_verified) && (
                        <span className="text-emerald-600 dark:text-emerald-400">· 已验证</span>
                      )}
                    </span>
                  </div>
                  <div className="flex items-center justify-between">
                    <span className="text-slate-500">wimotek/Oauth 绑定</span>
                    <span className={user.oauthBound ? 'text-blue-600 dark:text-blue-400 font-medium' : 'text-slate-500'}>
                      {user.oauthBound ? '已绑定（基于唯一 Sub ID）' : '未绑定'}
                    </span>
                  </div>
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-slate-500">API / MCP 权限</span>
                    <span
                      className={
                        isAdmin
                          ? 'text-blue-600 dark:text-blue-400 font-medium'
                          : canUseApiMcp
                          ? 'text-emerald-600 dark:text-emerald-400 font-medium'
                          : 'text-slate-500'
                      }
                    >
                      {isAdmin
                        ? '已开通（管理员全局权限，可访问所有用户资源）'
                        : canUseApiMcp
                        ? '已开通（仅限访问本人资源）'
                        : '未开通（当前等级默认关闭）'}
                    </span>
                  </div>
                </div>

                <label className="block space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">用户昵称（1-40 字符，显示于右上角）</span>
                  <input
                    type="text"
                    required
                    maxLength={40}
                    value={myNickname}
                    onChange={(e) => setMyNickname(e.target.value)}
                    className="w-full px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>
                {myNicknameError && <p className="text-red-600 font-medium">{myNicknameError}</p>}
                {myNicknameSuccess && <p className="text-emerald-600 font-medium">{myNicknameSuccess}</p>}
                <div className="flex justify-end gap-2 pt-1">
                  <button type="button" onClick={() => setEditNicknameOpen(false)} className="px-3.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700">
                    关闭
                  </button>
                  <button type="submit" disabled={myNicknameSaving} className="px-4 py-1.5 rounded-lg bg-blue-600 hover:bg-blue-700 text-white font-medium disabled:opacity-60">
                    {myNicknameSaving ? '保存中...' : '保存昵称'}
                  </button>
                </div>
              </form>
            )}

            {profileTab === 'email' && (
              <form onSubmit={handleChangeEmail} className="space-y-3.5">
                <div className="p-3 rounded-lg bg-blue-50/70 dark:bg-blue-950/30 border border-blue-200 dark:border-blue-900/60 text-blue-800 dark:text-blue-200 leading-relaxed">
                  <strong>安全说明：</strong>
                  修改邮箱必须通过新邮箱 6 位验证码校验。wimotek/Oauth 绑定基于不可变唯一 Sub ID，修改本地邮箱后原有 OAuth 登录、短链与统计数据均保持完整不变。
                </div>

                <label className="block space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">新邮箱地址</span>
                  <input
                    type="email"
                    required
                    value={newEmailInput}
                    onChange={(e) => setNewEmailInput(e.target.value)}
                    placeholder="new-email@company.com"
                    className="w-full px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>

                {user.hasLocalPassword !== false && (
                  <label className="block space-y-1">
                    <span className="text-slate-600 dark:text-slate-400">当前本地密码（确认本人操作）</span>
                    <input
                      type="password"
                      required
                      value={currentPasswordInput}
                      onChange={(e) => setCurrentPasswordInput(e.target.value)}
                      placeholder="输入当前账号本地密码"
                      className="w-full px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                    />
                  </label>
                )}

                <div className="space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">新邮箱验证码（6 位数字，必填）</span>
                  <div className="flex gap-2">
                    <input
                      type="text"
                      required
                      maxLength={6}
                      value={changeEmailCode}
                      onChange={(e) => setChangeEmailCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
                      placeholder="输入 6 位验证码"
                      className="flex-1 px-3 py-2 text-sm font-mono tracking-widest rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                    />
                    <button
                      type="button"
                      disabled={changeEmailCodeSending || changeEmailCooldown > 0}
                      onClick={handleSendEmailChangeCode}
                      className="px-3 py-2 rounded-lg border border-blue-600 text-blue-600 dark:text-blue-400 font-medium whitespace-nowrap disabled:opacity-50"
                    >
                      {changeEmailCooldown > 0 ? `${changeEmailCooldown}s 后重发` : changeEmailCodeSending ? '发送中...' : '发送验证码'}
                    </button>
                  </div>
                  {changeEmailHint && <p className="text-emerald-600 dark:text-emerald-400">{changeEmailHint}</p>}
                </div>

                {changeEmailError && <p className="text-red-600 font-medium">{changeEmailError}</p>}
                {changeEmailSuccess && <p className="text-emerald-600 font-medium">{changeEmailSuccess}</p>}

                <div className="flex justify-end gap-2 pt-1">
                  <button type="button" onClick={() => setEditNicknameOpen(false)} className="px-3.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700">
                    取消
                  </button>
                  <button type="submit" disabled={changeEmailSaving} className="px-4 py-1.5 rounded-lg bg-blue-600 hover:bg-blue-700 text-white font-medium disabled:opacity-60">
                    {changeEmailSaving ? '提交中...' : '验证并修改邮箱'}
                  </button>
                </div>
              </form>
            )}

            {profileTab === 'password' && (
              <form onSubmit={handleChangePassword} className="space-y-3.5">
                {user.hasLocalPassword === false && (
                  <div className="p-3 rounded-lg bg-slate-50 dark:bg-slate-900/60 border border-slate-200 dark:border-slate-800 text-slate-600 dark:text-slate-300">
                    当前账号尚未设置本地密码，设置后可使用邮箱 + 密码直接登录，原有 OAuth 登录保持可用。
                  </div>
                )}

                {user.hasLocalPassword !== false && (
                  <label className="block space-y-1">
                    <span className="text-slate-600 dark:text-slate-400">当前密码</span>
                    <input
                      type="password"
                      required
                      autoComplete="current-password"
                      value={pwdCurrentInput}
                      onChange={(e) => setPwdCurrentInput(e.target.value)}
                      placeholder="输入当前登录密码"
                      className="w-full px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                    />
                  </label>
                )}

                <label className="block space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">新密码（至少 8 位）</span>
                  <input
                    type="password"
                    required
                    minLength={8}
                    maxLength={128}
                    autoComplete="new-password"
                    value={pwdNewInput}
                    onChange={(e) => setPwdNewInput(e.target.value)}
                    placeholder="输入 8 位以上新密码"
                    className="w-full px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>

                <label className="block space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">确认新密码</span>
                  <input
                    type="password"
                    required
                    minLength={8}
                    maxLength={128}
                    autoComplete="new-password"
                    value={pwdConfirmInput}
                    onChange={(e) => setPwdConfirmInput(e.target.value)}
                    placeholder="再次输入新密码"
                    className="w-full px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>

                {pwdError && <p className="text-red-600 font-medium">{pwdError}</p>}
                {pwdSuccess && <p className="text-emerald-600 font-medium">{pwdSuccess}</p>}

                <div className="flex justify-end gap-2 pt-1">
                  <button type="button" onClick={() => setEditNicknameOpen(false)} className="px-3.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700">
                    取消
                  </button>
                  <button type="submit" disabled={pwdSaving} className="px-4 py-1.5 rounded-lg bg-blue-600 hover:bg-blue-700 text-white font-medium disabled:opacity-60">
                    {pwdSaving ? '更新中...' : user.hasLocalPassword === false ? '设置本地密码' : '确认修改密码'}
                  </button>
                </div>
              </form>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
