import React, { Suspense, lazy, useCallback, useEffect, useRef, useState, useTransition } from 'react';
import {
  LayoutDashboard,
  UserCog,
  AppWindow,
  Share2,
  Users,
  ShieldCheck,
  Fingerprint,
  BookOpen,
  Sun,
  Moon,
  LogOut,
  Menu,
  X,
  Loader2,
} from 'lucide-react';
import type {
  AppQuotaStatus,
  AuthPolicyConfig,
  AuthUser,
  DbDriver,
  IdentityProviderType,
  IdentityUser,
  Locale,
  LoginThemeConfig,
  OAuthApplication,
  OidcFlowTrace,
  PasskeyCredential,
  PlatformRole,
  PlatformTierConfig,
  PlatformUser,
  SigningKeyStatus,
  SocialConnector,
  SystemConfig,
  UserAuthMethods,
  WebhookDeliveryLog,
  WebhookSubscription,
} from './types';
import { SUPPORTED_LOCALES, TRANSLATIONS, detectBrowserLocale, reorderConnectors } from './lib/i18n';
import { DEFAULT_LOGIN_THEME, normalizeLoginTheme, resolveEffectiveIssuerUrl } from './lib/loginTheme';
import { createTabPreloader, markTabVisited } from './lib/consolePreload';
import { canAccessConsoleTab, defaultConsoleTabForRole } from './lib/tenantQuota';
import { registerBrowserPasskey } from './lib/webauthn';
import { toast } from './lib/toast';
import { BrandMark } from './components/ProviderIcons';
import { HostedLoginCard } from './components/HostedLoginCard';

type ConsoleTab =
  | 'overview'
  | 'platform_users'
  | 'applications'
  | 'connectors'
  | 'users'
  | 'security'
  | 'login_lab'
  | 'sdks';

const loadOverviewView = () => import('./components/OverviewView').then((m) => ({ default: m.OverviewView }));
const loadPlatformUsersView = () =>
  import('./components/PlatformUsersView').then((m) => ({ default: m.PlatformUsersView }));
const loadApplicationsView = () =>
  import('./components/ApplicationsView').then((m) => ({ default: m.ApplicationsView }));
const loadConnectorsView = () => import('./components/ConnectorsView').then((m) => ({ default: m.ConnectorsView }));
const loadIdentityDirectoryView = () =>
  import('./components/IdentityDirectoryView').then((m) => ({ default: m.IdentityDirectoryView }));
const loadSecurityPolicyView = () =>
  import('./components/SecurityPolicyView').then((m) => ({ default: m.SecurityPolicyView }));
const loadLoginLabView = () => import('./components/LoginLabView').then((m) => ({ default: m.LoginLabView }));
const loadSdkDocsView = () => import('./components/SdkDocsView').then((m) => ({ default: m.SdkDocsView }));

const consoleTabPreloader = createTabPreloader<ConsoleTab>({
  overview: loadOverviewView,
  platform_users: loadPlatformUsersView,
  applications: loadApplicationsView,
  connectors: loadConnectorsView,
  users: loadIdentityDirectoryView,
  security: loadSecurityPolicyView,
  login_lab: loadLoginLabView,
  sdks: loadSdkDocsView,
});

const SetupWizard = lazy(() => import('./components/SetupWizard').then((m) => ({ default: m.SetupWizard })));
const SocialOnboardingCard = lazy(() =>
  import('./components/SocialOnboardingCard').then((m) => ({ default: m.SocialOnboardingCard }))
);
const OverviewView = lazy(loadOverviewView);
const PlatformUsersView = lazy(loadPlatformUsersView);
const ApplicationsView = lazy(loadApplicationsView);
const ConnectorsView = lazy(loadConnectorsView);
const IdentityDirectoryView = lazy(loadIdentityDirectoryView);
const SecurityPolicyView = lazy(loadSecurityPolicyView);
const LoginLabView = lazy(loadLoginLabView);
const SdkDocsView = lazy(loadSdkDocsView);

interface PublicBootPayload {
  config?: SystemConfig;
  connectors?: SocialConnector[];
  authPolicy?: AuthPolicyConfig;
  cacheStats?: { mode: string; redisKeys: number; sqlFallbackKeys: number };
  theme?: LoginThemeConfig;
  hasSession?: boolean;
  initialUser?: AuthUser | null;
  initialQuota?: AppQuotaStatus | null;
  oauthRequest?: { authReq: string; clientId: string; appName: string; scope?: string };
  initialized?: boolean;
  db_driver?: string;
  db_dsn?: string;
  redis_enabled?: boolean;
  redis_addr?: string;
  issuer_url?: string;
  admin_email?: string;
  tls_cert_source?: string;
}

declare global {
  interface Window {
    __WIMOTEK_BOOT__?: PublicBootPayload;
  }
}

function normalizeBootConfig(data: PublicBootPayload): SystemConfig {
  return (
    data.config ?? {
      initialized: Boolean(data.initialized),
      dbDriver: data.db_driver === 'mysql' ? 'mysql' : 'sqlite3',
      dbDsn: data.db_dsn || '/data/wimotek_oauth.db',
      sqliteWalEnabled: true,
      sqliteBusyTimeoutMs: 5000,
      sqliteMaxWriteConns: 1,
      redisEnabled: Boolean(data.redis_enabled),
      redisAddr: data.redis_addr || '',
      redisSimulatedDown: false,
      activeCacheMode: data.redis_enabled ? 'redis' : 'sql_fallback',
      issuerUrl: data.issuer_url || (typeof window !== 'undefined' ? window.location.origin : ''),
      adminEmail: data.admin_email || '',
      tlsSource: data.tls_cert_source || '/data/certs/selfsigned.crt',
    }
  );
}

function readWindowBoot(): PublicBootPayload | null {
  if (typeof window === 'undefined') return null;
  return window.__WIMOTEK_BOOT__ || null;
}

function ViewLoadingFallback() {
  return (
    <div className="min-h-[240px] flex items-center justify-center">
      <div className="w-5 h-5 rounded-full border-2 border-indigo-600/30 border-t-indigo-600 animate-spin" />
    </div>
  );
}

const FrozenPaneContent = React.memo(
  function FrozenPaneContent({ children }: { active: boolean; children: React.ReactNode }) {
    return <>{children}</>;
  },
  (_prev, next) => !next.active
);

function KeepAlivePane({ active, children }: { active: boolean; children: React.ReactNode }) {
  return (
    <div className={active ? 'block' : 'hidden'} aria-hidden={!active}>
      <FrozenPaneContent active={active}>{children}</FrozenPaneContent>
    </div>
  );
}


const DEFAULT_AUTH_POLICY: AuthPolicyConfig = {
  enablePasswordArgon2id: true,
  enableEmailOtpMagicLink: true,
  enableTotp2fa: true,
  enablePasskeysWebAuthn: true,
  enableDeviceFlowRfc8628: true,
  jitVerifiedEmailAutoLink: true,
  ipRateLimitPerMin: 60,
  lockoutThreshold: 3,
  captchaProvider: 'turnstile',
  captchaSiteKey: '',
};

export default function App() {
  const [locale, setLocale] = useState<Locale>(() =>
    detectBrowserLocale(typeof navigator !== 'undefined' ? navigator.language : 'zh-CN')
  );
  const [darkMode, setDarkMode] = useState<boolean>(false);

  const initialBoot = readWindowBoot();
  const initialConfig = initialBoot ? normalizeBootConfig(initialBoot) : null;
  const initialParams =
    typeof window !== 'undefined' ? new URLSearchParams(window.location.search) : new URLSearchParams();
  const initialClientId = (initialParams.get('client_id') || '').trim();
  const initialAuthReq = (initialParams.get('auth_req') || '').trim();
  const initialPreview = initialParams.get('preview') === '1';
  const initialSocialPending = (initialParams.get('social_pending') || '').trim();
  const initialAuthedUser =
    !initialAuthReq &&
    !initialPreview &&
    !initialSocialPending &&
    initialBoot?.initialUser &&
    (initialBoot.initialUser.role === 'super_admin' || initialBoot.initialUser.role === 'developer')
      ? initialBoot.initialUser
      : null;
  const initialLandingTab: ConsoleTab = initialAuthedUser
    ? (defaultConsoleTabForRole(initialAuthedUser.role) as ConsoleTab)
    : 'overview';

  const [bootLoading, setBootLoading] = useState(!initialBoot);
  const [bootError, setBootError] = useState<string | null>(null);
  const [config, setConfig] = useState<SystemConfig | null>(initialConfig);
  const [sessionToken, setSessionToken] = useState<string | null>(() =>
    initialAuthedUser ? 'cookie_session' : null
  );
  const [user, setUser] = useState<AuthUser | null>(() => initialAuthedUser);
  const userRoleRef = useRef<string | undefined>(initialAuthedUser?.role);
  const [oauthAuthReq, setOauthAuthReq] = useState<string | null>(initialAuthReq || null);
  const [oauthAppName, setOauthAppName] = useState<string | null>(
    () => initialBoot?.oauthRequest?.appName || null
  );

  const [activeTab, setActiveTab] = useState<ConsoleTab>(initialLandingTab);
  const [visitedTabs, setVisitedTabs] = useState<Set<ConsoleTab>>(() => new Set<ConsoleTab>([initialLandingTab]));
  const [pendingTab, setPendingTab] = useState<ConsoleTab | null>(null);
  const [isTabPending, startTabTransition] = useTransition();
  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);

  const [applications, setApplications] = useState<OAuthApplication[]>([]);
  const [platformUsers, setPlatformUsers] = useState<PlatformUser[]>([]);
  const [platformTiers, setPlatformTiers] = useState<PlatformTierConfig[]>([]);
  const [appQuota, setAppQuota] = useState<AppQuotaStatus | null>(
    () => initialBoot?.initialQuota || initialAuthedUser?.quota || null
  );
  const [connectors, setConnectors] = useState<SocialConnector[]>(() =>
    Array.isArray(initialBoot?.connectors) ? initialBoot.connectors : []
  );
  const [authPolicy, setAuthPolicy] = useState<AuthPolicyConfig>(
    () => initialBoot?.authPolicy || DEFAULT_AUTH_POLICY
  );
  const [identityUsers, setIdentityUsers] = useState<IdentityUser[]>([]);
  const [passkeys, setPasskeys] = useState<PasskeyCredential[]>([]);
  const [webhooks, setWebhooks] = useState<WebhookSubscription[]>([]);
  const [webhookLogs, setWebhookLogs] = useState<WebhookDeliveryLog[]>([]);
  const [counts, setCounts] = useState({ applications: 0, enabledConnectors: 0, totalConnectors: 0 });
  const [jwksKid, setJwksKid] = useState('');
  const [signingKeyStatus, setSigningKeyStatus] = useState<SigningKeyStatus | null>(null);
  const [cacheStats, setCacheStats] = useState(
    () =>
      initialBoot?.cacheStats || {
        mode: initialConfig?.activeCacheMode || 'redis',
        redisKeys: 0,
        sqlFallbackKeys: 0,
      }
  );
  const [selectedLabClientId, setSelectedLabClientId] = useState(initialClientId || 'wimotek_erp_portal');
  const [portalTheme, setPortalTheme] = useState<LoginThemeConfig>(() =>
    initialBoot?.theme ? normalizeLoginTheme(initialBoot.theme) : DEFAULT_LOGIN_THEME
  );
  const [latestTrace, setLatestTrace] = useState<OidcFlowTrace | null>(null);
  const [authError, setAuthError] = useState<string | null>(() => (initialParams.get('auth_error') || '').trim() || null);
  const [pendingSocialToken, setPendingSocialToken] = useState<string | null>(
    () => (initialParams.get('social_pending') || '').trim() || null
  );
  const [busyAuthProvider, setBusyAuthProvider] = useState<string | null>(null);
  const [authPhase, setAuthPhase] = useState<'verifying' | 'loading_console' | null>(null);

  const handleSelectTab = useCallback(
    (nextTab: ConsoleTab) => {
      if (user && !canAccessConsoleTab(user.role, nextTab)) {
        return;
      }
      if (consoleTabPreloader.isLoaded(nextTab)) {
        setPendingTab(null);
        setActiveTab(nextTab);
        setVisitedTabs((prev) => markTabVisited(prev, nextTab));
        return;
      }
      void consoleTabPreloader.preload(nextTab);
      setPendingTab(nextTab);
      startTabTransition(() => {
        setActiveTab(nextTab);
        setVisitedTabs((prev) => markTabVisited(prev, nextTab));
      });
    },
    [user]
  );

  // Warm only the tabs allowed for the authenticated role so sidebar clicks are instant.
  useEffect(() => {
    if (!user || !sessionToken) return;
    const allTabs: ConsoleTab[] = [
      'overview',
      'platform_users',
      'applications',
      'connectors',
      'users',
      'security',
      'login_lab',
      'sdks',
    ];
    void consoleTabPreloader.preloadAll(allTabs.filter((tab) => canAccessConsoleTab(user.role, tab)));
  }, [user, sessionToken]);

  const t = TRANSLATIONS[locale];

  // Sync Tailwind v4 `.dark` class on <html>
  useEffect(() => {
    document.documentElement.classList.toggle('dark', darkMode);
  }, [darkMode]);

  useEffect(() => {
    userRoleRef.current = user?.role;
  }, [user?.role]);

  const authFetch = useCallback(
    async (url: string, init?: RequestInit, tokenOverride?: string) => {
      const token = tokenOverride ?? sessionToken;
      if (!token) {
        throw new Error(
          locale === 'zh-CN' || locale === 'zh-TW'
            ? '登录状态已失效，请重新登录。'
            : 'Authentication required. Please sign in again.'
        );
      }
      const headers = new Headers(init?.headers || {});
      headers.set('X-Requested-With', 'XMLHttpRequest');
      if (token !== 'cookie_session') {
        headers.set('Authorization', `Bearer ${token}`);
      }
      let res: Response;
      try {
        res = await fetch(url, {
          ...init,
          headers,
          credentials: 'include',
          cache: 'no-store',
        });
      } catch (networkErr) {
        const rawMsg = networkErr instanceof Error ? networkErr.message : String(networkErr);
        throw new Error(
          locale === 'zh-CN' || locale === 'zh-TW'
            ? `请求服务失败（${rawMsg}）。请确认后端容器仍在运行、反向代理未超时，或刷新页面重试。`
            : `Network request failed (${rawMsg}). Ensure the backend container is running and reachable.`
        );
      }
      if (res.status === 401) {
        setSessionToken(null);
        setUser(null);
        setAuthError(
          locale === 'zh-CN' || locale === 'zh-TW'
            ? '登录会话已失效，请重新登录。'
            : 'Session expired. Please sign in again.'
        );
        const errData = await res.json().catch(() => ({}));
        throw new Error(errData.message || 'Session expired. Please sign in again.');
      }
      return res;
    },
    [sessionToken, locale]
  );

  const fetchProtectedData = useCallback(
    async (token?: string, roleOverride?: string) => {
      const headers: Record<string, string> = { 'X-Requested-With': 'XMLHttpRequest' };
      if (token && token !== 'cookie_session') {
        headers.Authorization = `Bearer ${token}`;
      }
      const fetchOpts: RequestInit = { headers, credentials: 'include', cache: 'no-store' };
      const effectiveRole = roleOverride ?? userRoleRef.current;
      const isSuperAdmin = effectiveRole === 'super_admin';

      if (!isSuperAdmin) {
        const appsRes = await fetch('/api/applications', fetchOpts);
        if (appsRes.status === 401) {
          setSessionToken(null);
          setUser(null);
          setAppQuota(null);
          setAuthError('Session expired. Please sign in again.');
          return;
        }
        if (appsRes.ok) {
          const data = await appsRes.json();
          const apps: OAuthApplication[] = data.applications || [];
          setApplications(apps);
          if (data.quota) setAppQuota(data.quota);
          setSelectedLabClientId((prev) => {
            if (apps.some((a) => a.clientId === prev)) return prev;
            return apps[0]?.clientId || '';
          });
        }
        return;
      }

      const [ovRes, appsRes, connRes, usersRes, policyRes, platformUsersRes, platformTiersRes] = await Promise.all([
        fetch('/api/system/overview', fetchOpts),
        fetch('/api/applications', fetchOpts),
        fetch('/api/connectors', fetchOpts),
        fetch('/api/users', fetchOpts),
        fetch('/api/security/policy', fetchOpts),
        fetch('/api/platform-users', fetchOpts),
        fetch('/api/platform-tiers', fetchOpts),
      ]);

      if ([ovRes, appsRes, connRes, usersRes, policyRes, platformUsersRes, platformTiersRes].some((r) => r.status === 401)) {
        setSessionToken(null);
        setUser(null);
        setAppQuota(null);
        setAuthError('Session expired. Please sign in again.');
        return;
      }

      if (ovRes.ok) {
        const ov = await ovRes.json();
        setConfig(ov.config);
        setCounts(ov.counts);
        setJwksKid(ov.jwksKid);
        if (ov.signingKeyStatus) setSigningKeyStatus(ov.signingKeyStatus);
        setCacheStats(ov.cacheStats);
        if (ov.authPolicy) setAuthPolicy(ov.authPolicy);
      }
      if (appsRes.ok) {
        const data = await appsRes.json();
        const apps: OAuthApplication[] = data.applications || [];
        setApplications(apps);
        if (data.quota) setAppQuota(data.quota);
        if (apps[0]?.clientId) {
          setSelectedLabClientId((prev) => prev || apps[0].clientId);
        }
      }
      if (connRes.ok) {
        const data = await connRes.json();
        setConnectors(data.connectors || []);
      }
      if (usersRes.ok) {
        const data = await usersRes.json();
        setIdentityUsers(data.users || []);
        setPasskeys(data.passkeys || []);
        setWebhooks(data.webhooks || []);
        setWebhookLogs(data.webhookLogs || []);
      }
      if (policyRes.ok) {
        const data = await policyRes.json();
        if (data.policy) setAuthPolicy(data.policy);
      }
      if (platformUsersRes.ok) {
        const data = await platformUsersRes.json();
        setPlatformUsers(data.users || []);
        if (Array.isArray(data.tiers)) setPlatformTiers(data.tiers);
      }
      if (platformTiersRes.ok) {
        const data = await platformTiersRes.json();
        if (Array.isArray(data.tiers)) setPlatformTiers(data.tiers);
      }
    },
    []
  );

  // Initial boot: use server-injected window.__WIMOTEK_BOOT__ for 0ms hosted login render,
  // falling back to a single combined /api/setup/status?client_id=... request if needed.
  useEffect(() => {
    let mounted = true;
    async function boot() {
      try {
        setBootError(null);
        const params = new URLSearchParams(window.location.search);
        const queryClientId = (params.get('client_id') || '').trim();
        const queryAuthReq = (params.get('auth_req') || '').trim();
        const isPreviewMode = params.get('preview') === '1';
        const callbackAuthError = (params.get('auth_error') || '').trim();
        const callbackSocialPending = (params.get('social_pending') || '').trim();
        if (queryAuthReq) {
          setOauthAuthReq(queryAuthReq);
        }
        if (callbackAuthError || callbackSocialPending) {
          if (callbackAuthError) setAuthError(callbackAuthError);
          if (callbackSocialPending) setPendingSocialToken(callbackSocialPending);
          params.delete('auth_error');
          params.delete('social_pending');
          const nextSearch = params.toString();
          window.history.replaceState(
            {},
            '',
            `${window.location.pathname}${nextSearch ? `?${nextSearch}` : ''}${window.location.hash}`
          );
        }

        let data = readWindowBoot();
        if (!data) {
          const statusQuery = new URLSearchParams();
          if (queryClientId) statusQuery.set('client_id', queryClientId);
          if (queryAuthReq) statusQuery.set('auth_req', queryAuthReq);
          const qs = statusQuery.toString();
          const statusUrl = `/api/setup/status${qs ? `?${qs}` : ''}`;
          const res = await fetch(statusUrl, { credentials: 'include', cache: 'no-store' });
          if (!res.ok) {
            throw new Error(`Setup status returned HTTP ${res.status}`);
          }
          data = (await res.json()) as PublicBootPayload;
          if (!mounted) return;
        }

        const normalizedConfig = normalizeBootConfig(data);
        setConfig(normalizedConfig);
        setConnectors(Array.isArray(data.connectors) ? data.connectors : []);
        if (data.authPolicy) setAuthPolicy(data.authPolicy);
        setCacheStats(data.cacheStats || { mode: normalizedConfig.activeCacheMode, redisKeys: 0, sqlFallbackKeys: 0 });
        if (data.oauthRequest?.appName) {
          setOauthAppName(data.oauthRequest.appName);
        }
        if (data.oauthRequest?.clientId) {
          setSelectedLabClientId(data.oauthRequest.clientId);
        } else if (queryClientId) {
          setSelectedLabClientId(queryClientId);
        }
        if (data.theme) {
          setPortalTheme(normalizeLoginTheme(data.theme));
        }

        const allowConsoleHydration =
          normalizedConfig.initialized && !callbackSocialPending && !queryAuthReq && !isPreviewMode;

        const bootUser = data.initialUser;
        if (
          allowConsoleHydration &&
          bootUser &&
          (bootUser.role === 'super_admin' || bootUser.role === 'developer')
        ) {
          const landingTab = defaultConsoleTabForRole(bootUser.role) as ConsoleTab;
          setActiveTab(landingTab);
          setVisitedTabs(new Set<ConsoleTab>([landingTab]));
          setAppQuota(data.initialQuota || bootUser.quota || null);
          setUser(bootUser);
          setSessionToken('cookie_session');
          if (mounted) setBootLoading(false);
          await fetchProtectedData('cookie_session', bootUser.role);
          return;
        }

        if (allowConsoleHydration) {
          if (data.hasSession === false && mounted) {
            setBootLoading(false);
          }
          try {
            const meRes = await fetch('/api/auth/me', {
              credentials: 'include',
              cache: 'no-store',
              headers: { 'X-Requested-With': 'XMLHttpRequest' },
            });
            if (meRes.ok && mounted) {
              const meData = await meRes.json();
              const role = meData?.user?.role;
              if (meData?.user && (role === 'super_admin' || role === 'developer')) {
                const landingTab = defaultConsoleTabForRole(role) as ConsoleTab;
                setActiveTab(landingTab);
                setVisitedTabs(new Set<ConsoleTab>([landingTab]));
                setAppQuota(meData.quota || meData.user.quota || null);
                setUser(meData.user);
                setSessionToken('cookie_session');
                setBootLoading(false);
                await fetchProtectedData('cookie_session', role);
                return;
              }
            }
          } catch {
            // Not signed in yet; remain on login screen
          }
        }
        if (mounted) setBootLoading(false);
      } catch (err) {
        if (mounted) {
          setBootError(err instanceof Error ? err.message : 'Unable to reach wimotek/Oauth backend API');
          setBootLoading(false);
        }
      }
    }
    boot();
    return () => {
      mounted = false;
    };
  }, [fetchProtectedData]);

  async function handleCompleteSetup(payload: {
    dbDriver: DbDriver;
    dbDsn: string;
    redisEnabled: boolean;
    redisAddr: string;
    issuerUrl: string;
    adminEmail: string;
    adminPassword: string;
  }) {
    const res = await fetch('/api/setup/complete', {
      method: 'POST',
      credentials: 'include',
      headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'XMLHttpRequest' },
      body: JSON.stringify(payload),
    });
    const data = await res.json();
    if (!res.ok) {
      throw new Error(data.message || 'Setup failed');
    }
    setConfig(data.config);
    setActiveTab('overview');
    setVisitedTabs(new Set<ConsoleTab>(['overview']));
    setUser(data.user);
    setSessionToken(data.sessionToken);
    await fetchProtectedData(data.sessionToken, data.user?.role || 'super_admin');
  }

  async function handlePasswordSignIn(email: string, password: string) {
    setAuthError(null);
    setBusyAuthProvider('local_password');
    setAuthPhase('verifying');
    void consoleTabPreloader.preload('applications');
    try {
      const res = await fetch('/api/auth/login', {
        method: 'POST',
        credentials: 'include',
        headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'XMLHttpRequest' },
        body: JSON.stringify({
          email,
          password,
          loginContext: oauthAuthReq ? 'oauth' : 'console',
        }),
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) {
        setAuthError(
          data.message ||
            (locale === 'zh-CN' || locale === 'zh-TW'
              ? '邮箱或密码错误，请检查后重试。'
              : 'Invalid email or password.')
        );
        return;
      }
      if (oauthAuthReq) {
        window.location.assign(`/oauth/authorize/resume?auth_req=${encodeURIComponent(oauthAuthReq)}`);
        return;
      }
      const role = data.user?.role;
      if (role !== 'super_admin' && role !== 'developer') {
        setAuthError(
          locale === 'zh-CN' || locale === 'zh-TW'
            ? '该账号为集成网站终端用户，无权登录 OAuth 平台控制台。请使用平台用户账号登录。'
            : 'This is an integrated website end-user account and cannot access the OAuth Console.'
        );
        return;
      }
      const landingTab = defaultConsoleTabForRole(role) as ConsoleTab;
      setAuthPhase('loading_console');
      await Promise.all([
        fetchProtectedData(data.sessionToken, role),
        consoleTabPreloader.preload(landingTab),
      ]);
      setActiveTab(landingTab);
      setVisitedTabs(new Set<ConsoleTab>([landingTab]));
      setAppQuota(data.quota || data.user?.quota || null);
      setUser(data.user);
      setSessionToken(data.sessionToken);
    } catch (err) {
      const rawMsg = err instanceof Error ? err.message : String(err);
      setAuthError(
        locale === 'zh-CN' || locale === 'zh-TW'
          ? `登录请求失败（${rawMsg}），请检查网络或确认服务运行正常后重试。`
          : `Sign-in request failed (${rawMsg}). Check your connection and try again.`
      );
    } finally {
      setBusyAuthProvider(null);
      setAuthPhase(null);
    }
  }

  async function handleSignOut() {
    try {
      const headers: Record<string, string> = { 'X-Requested-With': 'XMLHttpRequest' };
      if (sessionToken && sessionToken !== 'cookie_session') {
        headers.Authorization = `Bearer ${sessionToken}`;
      }
      await fetch('/api/auth/logout', {
        method: 'POST',
        credentials: 'include',
        headers,
      });
    } catch {
      // ignore logout network errors
    }
    setMobileMenuOpen(false);
    setPendingSocialToken(null);
    setAuthError(null);
    setActiveTab('overview');
    setPendingTab(null);
    setVisitedTabs(new Set<ConsoleTab>(['overview']));
    setApplications([]);
    setPlatformUsers([]);
    setPlatformTiers([]);
    setIdentityUsers([]);
    setPasskeys([]);
    setWebhooks([]);
    setWebhookLogs([]);
    setAppQuota(null);
    setSessionToken(null);
    setUser(null);
  }

  async function handleSocialSignIn(provider: string) {
    setAuthError(null);
    setBusyAuthProvider(provider);
    const params = new URLSearchParams();
    if (selectedLabClientId) params.set('client_id', selectedLabClientId);
    if (oauthAuthReq) {
      params.set('redirect_to', `/oauth/authorize/resume?auth_req=${encodeURIComponent(oauthAuthReq)}`);
    }
    const qs = params.toString();
    window.location.assign(`/oauth/social/${encodeURIComponent(provider)}/start${qs ? `?${qs}` : ''}`);
  }

  async function handleSocialOnboardingCompleted(result: {
    action: 'bound_existing_account' | 'registered_new_account';
    user: AuthUser;
    sessionToken: string;
    redirectTo?: string;
  }) {
    setPendingSocialToken(null);
    setAuthError(null);
    if (
      result.redirectTo &&
      result.redirectTo.startsWith('/') &&
      !result.redirectTo.startsWith('//') &&
      result.redirectTo !== '/'
    ) {
      window.location.assign(result.redirectTo);
      return;
    }
    if (oauthAuthReq) {
      window.location.assign(`/oauth/authorize/resume?auth_req=${encodeURIComponent(oauthAuthReq)}`);
      return;
    }
    if (result.user.role === 'super_admin') {
      setUser(result.user);
      setSessionToken(result.sessionToken);
      await fetchProtectedData(result.sessionToken);
      return;
    }
    const isZh = locale === 'zh-CN' || locale === 'zh-TW';
    toast.success(
      result.action === 'bound_existing_account'
        ? isZh
          ? `已成功将社交账号绑定到本地账号 ${result.user.email}。普通成员账号已登录应用会话（管理控制台仅限超级管理员进入，管理员可在「用户目录」中查看或解绑该社交账号）。`
          : `Successfully bound social identity to ${result.user.email}. Member session is active (only super_admin enters the Admin Console; admins can view or unlink this identity in Users).`
        : isZh
          ? `已成功注册并创建新账号 ${result.user.email}（普通成员），并自动完成社交绑定。管理员登录后可在「用户目录」中查看或随时解绑。`
          : `New member account ${result.user.email} created and linked with your social identity. Admins can inspect or unlink it in the Users directory.`
    );
  }

  async function handleSimulateCacheFailover(simulatedDown: boolean) {
    if (!sessionToken) return;
    const res = await authFetch('/api/system/cache-sim', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ simulatedDown }),
    });
    if (res.ok) {
      const data = await res.json();
      setConfig(data.config);
      setCacheStats(data.cacheStats);
    }
  }

  async function handleRotateSigningKey(mode: 'graceful' | 'emergency', graceMinutes = 120) {
    if (!sessionToken) return null;
    const res = await authFetch('/api/security/signing-key/rotate', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ mode, graceMinutes }),
    });
    const data = await res.json();
    if (!res.ok) {
      throw new Error(data.message || 'Key rotation failed');
    }
    if (data.jwksKid) setJwksKid(data.jwksKid);
    if (data.signingKeyStatus) setSigningKeyStatus(data.signingKeyStatus);
    return data as { ok: boolean; mode: 'graceful' | 'emergency'; previousKid: string; jwksKid: string; signingKeyStatus: SigningKeyStatus };
  }

  async function handlePurgeRetiringKeys() {
    if (!sessionToken) return;
    const res = await authFetch('/api/security/signing-key/purge-retiring', {
      method: 'POST',
    });
    if (res.ok) {
      const data = await res.json();
      if (data.jwksKid) setJwksKid(data.jwksKid);
      if (data.signingKeyStatus) setSigningKeyStatus(data.signingKeyStatus);
    }
  }

  async function handleCreateApp(payload: { name: string; description: string; redirectUris: string }) {
    const res = await authFetch('/api/applications', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      if (data.quota) setAppQuota(data.quota);
      throw new Error(data.message || 'Failed to create application');
    }
    if (Array.isArray(data.applications)) {
      setApplications(data.applications);
    } else if (data.application) {
      setApplications((prev) => [data.application, ...prev.filter((a) => a.id !== data.application.id)]);
    }
    if (data.quota) setAppQuota(data.quota);
    if (sessionToken) {
      void fetchProtectedData(sessionToken, user?.role);
    }
  }

  async function handleUpdateApp(id: string, payload: { name: string; description: string; redirectUris: string }) {
    const res = await authFetch(`/api/applications/${encodeURIComponent(id)}`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.message || 'Failed to update application');
    }
    if (Array.isArray(data.applications)) {
      setApplications(data.applications);
    } else if (data.application) {
      setApplications((prev) => prev.map((a) => (a.id === id ? data.application : a)));
    } else if (sessionToken) {
      await fetchProtectedData(sessionToken, user?.role);
    }
  }

  async function handleResetAppSecret(id: string): Promise<string | null> {
    const res = await authFetch(`/api/applications/${encodeURIComponent(id)}/reset-secret`, {
      method: 'POST',
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.message || 'Failed to reset client secret');
    }
    if (data.application) {
      setApplications((prev) => prev.map((a) => (a.id === id ? data.application : a)));
    }
    return data.clientSecret || null;
  }

  async function handleDeleteApp(id: string) {
    const res = await authFetch(`/api/applications/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.message || 'Failed to delete application');
    }
    if (Array.isArray(data.applications)) {
      setApplications(data.applications);
    } else {
      setApplications((prev) => prev.filter((a) => a.id !== id));
    }
    if (data.quota) setAppQuota(data.quota);
    if (sessionToken) {
      void fetchProtectedData(sessionToken, user?.role);
    }
  }

  async function handleToggleAppLock(id: string, locked: boolean) {
    const res = await authFetch(`/api/applications/${encodeURIComponent(id)}/lock`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ locked }),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.message || 'Failed to toggle application lock');
    }
    if (Array.isArray(data.applications)) {
      setApplications(data.applications);
    } else if (data.application) {
      setApplications((prev) => prev.map((a) => (a.id === id ? data.application : a)));
    }
  }

  async function handleToggleAppDisable(id: string, disabled: boolean) {
    const res = await authFetch(`/api/applications/${encodeURIComponent(id)}/disable`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ disabled }),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.message || 'Failed to toggle application status');
    }
    if (Array.isArray(data.applications)) {
      setApplications(data.applications);
    } else if (data.application) {
      setApplications((prev) => prev.map((a) => (a.id === id ? data.application : a)));
    }
  }

  async function handleToggleAppCleanCard(id: string, authorized: boolean) {
    const res = await authFetch(`/api/applications/${encodeURIComponent(id)}/clean-card`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ authorized }),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.message || 'Failed to update clean card authorization');
    }
    if (Array.isArray(data.applications)) {
      setApplications(data.applications);
    } else if (data.application) {
      setApplications((prev) => prev.map((a) => (a.id === id ? data.application : a)));
    }
  }

  async function handleSaveAppTheme(clientId: string, theme: LoginThemeConfig) {
    const res = await authFetch(`/api/applications/${encodeURIComponent(clientId)}/theme`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(theme),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.message || 'Failed to save login theme');
    }
    const savedTheme = normalizeLoginTheme(data.theme || theme);
    setApplications((prev) =>
      prev.map((app) => (app.clientId === clientId || app.id === clientId ? { ...app, loginTheme: savedTheme } : app))
    );
    if (clientId === selectedLabClientId) {
      setPortalTheme(savedTheme);
    }
  }

  async function handleUpdateConnector(
    id: string,
    payload: {
      enabled?: boolean;
      displayName?: string;
      clientId?: string;
      clientSecret?: string;
      extra?: Record<string, string>;
    }
  ) {
    const res = await authFetch(`/api/connectors/${encodeURIComponent(id)}`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.message || 'Failed to update connector');
    }
    if (Array.isArray(data.connectors)) {
      setConnectors(data.connectors);
    }
    if (sessionToken) {
      await fetchProtectedData(sessionToken);
    }
  }

  async function handleAddCustomConnector(payload: {
    displayName: string;
    clientId: string;
    clientSecret: string;
    issuerUrl: string;
    extra?: Record<string, string>;
  }) {
    const res = await authFetch('/api/connectors', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.message || 'Failed to add custom connector');
    }
    if (Array.isArray(data.connectors)) {
      setConnectors(data.connectors);
    }
    if (sessionToken) {
      await fetchProtectedData(sessionToken);
    }
  }

  async function handleDiscoverOidc(issuerUrl: string) {
    const res = await authFetch('/api/connectors/discover', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ issuerUrl }),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok || !data.discovery) {
      throw new Error(data.message || 'OIDC auto-discovery failed');
    }
    return data.discovery as {
      issuer: string;
      authorization_endpoint: string;
      token_endpoint: string;
      userinfo_endpoint?: string;
      jwks_uri?: string;
      end_session_endpoint?: string;
      scopes_supported?: string[];
    };
  }

  async function handleAutoProvisionMicrosoft(payload: {
    graphAccessToken: string;
    displayName: string;
    signInAudience: string;
    tenantId?: string;
  }) {
    const res = await authFetch('/api/connectors/auto-provision/microsoft', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.message || 'Microsoft Graph auto-registration failed');
    }
    if (Array.isArray(data.connectors)) {
      setConnectors(data.connectors);
    }
    if (sessionToken) {
      void fetchProtectedData(sessionToken);
    }
    return {
      appId: String(data.appId || data.clientId || ''),
      tenantId: String(data.tenantId || payload.tenantId || 'common'),
      callbackUri: String(data.callbackUri || ''),
    };
  }

  async function handleUpdateIssuerUrl(nextIssuerUrl: string, autoDetect = false) {
    const res = await authFetch('/api/system/issuer', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ issuerUrl: nextIssuerUrl, autoDetect }),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.message || 'Failed to update public Issuer URL');
    }
    if (data.config) {
      setConfig(data.config);
    } else if (typeof data.issuerUrl === 'string') {
      setConfig((prev) =>
        prev ? { ...prev, issuerUrl: data.issuerUrl, issuerLocked: !autoDetect } : prev
      );
    }
  }

  async function handleDeleteConnector(id: string) {
    const res = await authFetch(`/api/connectors/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.message || 'Failed to delete connector');
    }
    if (Array.isArray(data.connectors)) {
      setConnectors(data.connectors);
    } else {
      setConnectors((prev) => prev.filter((c) => c.id !== id));
    }
    if (sessionToken) {
      void fetchProtectedData(sessionToken);
    }
  }

  async function handleReorderConnectors(orderedIds: string[]) {
    setConnectors((prev) => reorderConnectors(prev, orderedIds));
    if (!sessionToken) return;
    const res = await authFetch('/api/connectors/reorder', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ orderedIds }),
    });
    if (res.ok) {
      const data = await res.json();
      if (data.connectors) setConnectors(data.connectors);
    }
  }

  async function handleSimulateJit(payload: {
    email: string;
    displayName: string;
    provider: IdentityProviderType;
    emailVerified: boolean;
  }): Promise<{ action: string; user: IdentityUser } | null> {
    const res = await authFetch('/api/users/jit-simulate', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.message || 'JIT simulation failed');
    if (data.users) setIdentityUsers(data.users);
    return { action: data.action, user: data.user };
  }

  async function handleCreateUser(payload: {
    email: string;
    displayName: string;
    password: string;
    role: 'super_admin' | 'member';
    emailVerified: boolean;
  }) {
    const res = await authFetch('/api/users', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.message || 'Failed to create user');
    if (Array.isArray(data.users)) {
      setIdentityUsers(data.users);
    } else if (sessionToken) {
      await fetchProtectedData(sessionToken);
    }
  }

  async function handleUpdateUser(
    userId: string,
    payload: {
      email: string;
      displayName: string;
      role: 'super_admin' | 'member';
      emailVerified: boolean;
    }
  ) {
    const res = await authFetch(`/api/users/${encodeURIComponent(userId)}`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.message || 'Failed to update user');
    if (Array.isArray(data.users)) {
      setIdentityUsers(data.users);
    } else if (sessionToken) {
      await fetchProtectedData(sessionToken);
    }
  }

  async function handleUpdateUserFactors(userId: string, allowedMethods: UserAuthMethods) {
    const res = await authFetch(`/api/users/${encodeURIComponent(userId)}/factors`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ allowedMethods }),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.message || 'Failed to update user authentication methods');
    }
    if (Array.isArray(data.users)) {
      setIdentityUsers(data.users);
    } else if (sessionToken) {
      await fetchProtectedData(sessionToken);
    }
  }

  async function handleResetUserPassword(userId: string, password: string) {
    const res = await authFetch(`/api/users/${encodeURIComponent(userId)}/password`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ password }),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.message || 'Failed to reset password');
    if (Array.isArray(data.users)) {
      setIdentityUsers(data.users);
    }
  }

  async function handleClearUserPassword(userId: string) {
    const res = await authFetch(`/api/users/${encodeURIComponent(userId)}/password`, {
      method: 'DELETE',
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.message || 'Failed to clear password');
    if (Array.isArray(data.users)) {
      setIdentityUsers(data.users);
    }
  }

  async function handleEnrollUserTotp(userId: string): Promise<{
    secret: string;
    otpauthUri: string;
    currentCode: string;
    recoveryCodes: string[];
  }> {
    const res = await authFetch(`/api/users/${encodeURIComponent(userId)}/totp/enroll`, {
      method: 'POST',
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.message || 'Failed to start TOTP enrollment');
    return data;
  }

  async function handleVerifyUserTotp(userId: string, code: string) {
    const res = await authFetch(`/api/users/${encodeURIComponent(userId)}/totp/verify`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ code }),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.message || 'Invalid TOTP verification code');
    if (Array.isArray(data.users)) {
      setIdentityUsers(data.users);
    }
  }

  async function handleDisableUserTotp(userId: string) {
    const res = await authFetch(`/api/users/${encodeURIComponent(userId)}/totp`, {
      method: 'DELETE',
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.message || 'Failed to disable TOTP');
    if (Array.isArray(data.users)) {
      setIdentityUsers(data.users);
    }
  }

  async function handleDeleteUser(userId: string) {
    const res = await authFetch(`/api/users/${encodeURIComponent(userId)}`, {
      method: 'DELETE',
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.message || 'Failed to delete user');
    if (Array.isArray(data.users)) setIdentityUsers(data.users);
    if (Array.isArray(data.passkeys)) setPasskeys(data.passkeys);
  }

  async function handleUnlinkIdentity(userId: string, identityId: string) {
    const res = await authFetch(
      `/api/users/${encodeURIComponent(userId)}/identities/${encodeURIComponent(identityId)}`,
      { method: 'DELETE' }
    );
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.message || 'Failed to unlink identity');
    if (Array.isArray(data.users)) setIdentityUsers(data.users);
  }

  async function handleToggleUserStatus(userId: string, nextStatus: 'active' | 'banned') {
    const res = await authFetch(`/api/users/${encodeURIComponent(userId)}/status`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ status: nextStatus }),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.message || 'Failed to update user status');
    if (data.webhookLogs) setWebhookLogs(data.webhookLogs);
    if (sessionToken) {
      await fetchProtectedData(sessionToken);
    }
  }

  async function handleRegisterPasskey(payload: { userId?: string; label: string }) {
    const optRes = await authFetch('/api/auth/passkey/register/options', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ userId: payload.userId }),
    });
    const options = await optRes.json().catch(() => ({}));
    if (!optRes.ok) {
      throw new Error(options.message || 'Failed to create Passkey registration challenge');
    }
    const regPayload = await registerBrowserPasskey(options, payload.label, payload.userId);
    const verifyRes = await authFetch('/api/auth/passkey/register/verify', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(regPayload),
    });
    const verifyData = await verifyRes.json().catch(() => ({}));
    if (!verifyRes.ok) {
      throw new Error(verifyData.message || 'Passkey verification failed');
    }
    if (Array.isArray(verifyData.passkeys)) setPasskeys(verifyData.passkeys);
    if (Array.isArray(verifyData.users)) setIdentityUsers(verifyData.users);
  }

  async function handleDeletePasskey(credentialId: string) {
    const res = await authFetch(`/api/auth/passkey/credentials/${encodeURIComponent(credentialId)}`, {
      method: 'DELETE',
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.message || 'Failed to revoke Passkey');
    if (Array.isArray(data.passkeys)) setPasskeys(data.passkeys);
    if (Array.isArray(data.users)) setIdentityUsers(data.users);
  }

  async function handleCreateWebhook(payload: { name: string; targetUrl: string; signingSecret: string }) {
    const res = await authFetch('/api/webhooks', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.message || 'Failed to create webhook');
    }
    if (sessionToken) {
      await fetchProtectedData(sessionToken);
    }
  }

  async function handleDeleteWebhook(id: string) {
    const res = await authFetch(`/api/webhooks/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.message || 'Failed to delete webhook');
    }
    if (sessionToken) {
      await fetchProtectedData(sessionToken);
    }
  }

  async function handleUpdatePlatformTiers(tiers: PlatformTierConfig[]) {
    const res = await authFetch('/api/platform-tiers', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ tiers }),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.message || 'Failed to update platform tiers');
    if (Array.isArray(data.tiers)) setPlatformTiers(data.tiers);
    if (Array.isArray(data.users)) setPlatformUsers(data.users);
  }

  async function handleCreatePlatformUser(payload: {
    email: string;
    displayName: string;
    password: string;
    role: PlatformRole;
    tierId: string;
    maxAppsOverride: number | null;
    allowCleanCardOverride?: boolean | null;
  }) {
    const res = await authFetch('/api/platform-users', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.message || 'Failed to create platform user');
    if (Array.isArray(data.users)) setPlatformUsers(data.users);
  }

  async function handleUpdatePlatformUser(
    userId: string,
    payload: {
      displayName: string;
      role: PlatformRole;
      tierId: string;
      maxAppsOverride: number | null;
      allowCleanCardOverride?: boolean | null;
    }
  ) {
    const res = await authFetch(`/api/platform-users/${encodeURIComponent(userId)}`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.message || 'Failed to update platform user');
    if (Array.isArray(data.users)) setPlatformUsers(data.users);
  }

  async function handleResetPlatformUserPassword(userId: string, password: string) {
    const res = await authFetch(`/api/platform-users/${encodeURIComponent(userId)}/password`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ password }),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.message || 'Failed to reset platform user password');
  }

  async function handleTogglePlatformUserStatus(userId: string, status: 'active' | 'banned') {
    const res = await authFetch(`/api/platform-users/${encodeURIComponent(userId)}/status`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ status }),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.message || 'Failed to update platform user status');
    if (Array.isArray(data.users)) setPlatformUsers(data.users);
  }

  async function handleDeletePlatformUser(userId: string, cascade: boolean) {
    const res = await authFetch(
      `/api/platform-users/${encodeURIComponent(userId)}${cascade ? '?cascade=true' : ''}`,
      { method: 'DELETE' }
    );
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.message || 'Failed to delete platform user');
    if (Array.isArray(data.users)) setPlatformUsers(data.users);
    if (cascade && sessionToken) {
      void fetchProtectedData(sessionToken, user?.role);
    }
  }

  async function handleSavePolicy(next: AuthPolicyConfig) {
    const res = await authFetch('/api/security/policy', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(next),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.message || 'Failed to save security policy');
    }
    if (data.policy) setAuthPolicy(data.policy);
  }

  function handleAuthCompleted(result: { user: AuthUser; sessionToken: string; trace: OidcFlowTrace }) {
    if (oauthAuthReq) {
      window.location.assign(`/oauth/authorize/resume?auth_req=${encodeURIComponent(oauthAuthReq)}`);
      return;
    }
    setLatestTrace(result.trace);
    if (!sessionToken) {
      if (result.user.role !== 'super_admin' && result.user.role !== 'developer') {
        setAuthError(
          locale === 'zh-CN' || locale === 'zh-TW'
            ? `账号 ${result.user.email} 为集成网站终端用户，无权进入平台控制台。`
            : `Signed in as ${result.user.email} (end-user), which does not have platform console access.`
        );
        return;
      }
      const landingTab = defaultConsoleTabForRole(result.user.role) as ConsoleTab;
      setActiveTab(landingTab);
      setVisitedTabs(new Set<ConsoleTab>([landingTab]));
      setAppQuota(result.user.quota || null);
      setUser(result.user);
      setSessionToken(result.sessionToken);
      void fetchProtectedData(result.sessionToken, result.user.role);
    } else {
      void fetchProtectedData(sessionToken, user?.role);
    }
  }

  if (bootLoading) {
    return (
      <div className="min-h-screen bg-slate-50 dark:bg-[#0B0F19] flex items-center justify-center">
        <div className="text-sm text-slate-500 dark:text-slate-400 font-mono">
          Initializing wimotek/Oauth...
        </div>
      </div>
    );
  }

  if (bootError || !config) {
    return (
      <div className="min-h-screen bg-slate-50 dark:bg-[#0B0F19] flex items-center justify-center p-6">
        <div className="max-w-md w-full bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-xl p-6 space-y-4 text-center">
          <div className="font-display text-base font-bold text-slate-900 dark:text-white">
            wimotek/Oauth
          </div>
          <p className="text-xs text-red-600 dark:text-red-400 font-mono">
            {bootError || 'Backend API did not return a valid system configuration.'}
          </p>
          <button
            type="button"
            onClick={() => window.location.reload()}
            className="px-4 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-700 text-white text-xs font-medium"
          >
            Retry Connection
          </button>
        </div>
      </div>
    );
  }

  // Screen 1: First-Run Setup Wizard
  if (!config.initialized) {
    return (
      <Suspense fallback={<ViewLoadingFallback />}>
        <SetupWizard
          locale={locale}
          onLocaleChange={setLocale}
          darkMode={darkMode}
          onToggleDark={() => setDarkMode((v) => !v)}
          initialConfig={config}
          onComplete={handleCompleteSetup}
        />
      </Suspense>
    );
  }

  // Screen 2: Hosted Sign-In Portal (when initialized but signed out)
  if (!sessionToken || !user) {
    const isCleanCardPage = Boolean((initialClientId || oauthAuthReq) && portalTheme.cleanCardMode);
    const cleanSurfaceDark =
      portalTheme.surfaceMode === 'dark' || (portalTheme.surfaceMode === 'auto' && darkMode);
    const cleanBgStyle: React.CSSProperties | undefined = isCleanCardPage
      ? {
          backgroundColor:
            portalTheme.surfaceMode === 'light'
              ? portalTheme.backgroundColor || '#F8FAFC'
              : portalTheme.surfaceMode === 'dark'
                ? portalTheme.backgroundColor && portalTheme.backgroundColor.toLowerCase() !== '#f8fafc'
                  ? portalTheme.backgroundColor
                  : '#0B0F19'
                : undefined,
        }
      : undefined;

    return (
      <div
        className={`min-h-screen flex flex-col ${
          isCleanCardPage
            ? cleanSurfaceDark
              ? 'bg-[#0B0F19] text-slate-100'
              : 'bg-slate-50 text-slate-900'
            : 'bg-slate-50 dark:bg-[#0B0F19] text-slate-900 dark:text-slate-100'
        }`}
        style={cleanBgStyle}
        data-clean-card-page={isCleanCardPage ? 'true' : undefined}
      >
        {!isCleanCardPage && (
          <header className="w-full border-b border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] px-6 py-3.5">
            <div className="max-w-5xl mx-auto flex items-center justify-between gap-6">
              <div className="flex items-center gap-2.5 shrink-0">
                <BrandMark className="w-7 h-7" />
                <span className="font-display text-base font-bold tracking-tight whitespace-nowrap">
                  wimotek/Oauth
                </span>
              </div>

              <div className="flex items-center gap-3">
                <label className="sr-only" htmlFor="login-locale-select">Language</label>
                <select
                  id="login-locale-select"
                  value={locale}
                  onChange={(e) => setLocale(e.target.value as Locale)}
                  className="text-xs font-medium px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900"
                >
                  {SUPPORTED_LOCALES.map((item) => (
                    <option key={item.code} value={item.code}>
                      {item.nativeLabel}
                    </option>
                  ))}
                </select>

                <button
                  type="button"
                  onClick={() => setDarkMode((v) => !v)}
                  aria-label="Toggle color theme"
                  className="p-2 rounded-lg border border-slate-200 dark:border-slate-700 text-slate-600 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800"
                >
                  {darkMode ? <Sun className="w-4 h-4" /> : <Moon className="w-4 h-4" />}
                </button>
              </div>
            </div>
          </header>
        )}

        <main
          className={`flex-1 flex flex-col items-center justify-center px-4 gap-4 ${
            isCleanCardPage ? 'py-6 sm:py-10' : 'py-12'
          }`}
        >
          {oauthAuthReq && !isCleanCardPage && (
            <div className="w-full max-w-md rounded-xl border border-indigo-200 dark:border-indigo-800/70 bg-indigo-50/90 dark:bg-indigo-950/30 px-4 py-2.5 text-xs text-indigo-800 dark:text-indigo-200 flex items-center justify-between gap-3">
              <span>
                {locale === 'zh-CN' || locale === 'zh-TW'
                  ? `请验证身份以授权登录至 ${oauthAppName || selectedLabClientId}`
                  : `Sign in to continue to ${oauthAppName || selectedLabClientId}`}
              </span>
            </div>
          )}
          {pendingSocialToken ? (
            <Suspense fallback={<ViewLoadingFallback />}>
              <SocialOnboardingCard
                locale={locale}
                pendingToken={pendingSocialToken}
                onCancel={() => {
                  setPendingSocialToken(null);
                  setAuthError(null);
                }}
                onCompleted={handleSocialOnboardingCompleted}
              />
            </Suspense>
          ) : (
            <HostedLoginCard
              locale={locale}
              connectors={connectors}
              authPolicy={authPolicy}
              theme={portalTheme}
              clientId={selectedLabClientId}
              onPasswordSignIn={handlePasswordSignIn}
              onSocialSignIn={handleSocialSignIn}
              onAuthCompleted={handleAuthCompleted}
              busyProvider={busyAuthProvider}
              authPhase={authPhase}
              errorMessage={authError}
              onClearExternalError={() => setAuthError(null)}
            />
          )}
        </main>
      </div>
    );
  }

  // Screen 3: Authenticated Console (Production — Role-Isolated Core Modules)
  const isSuperAdmin = user.role === 'super_admin';
  const isZh = locale === 'zh-CN' || locale === 'zh-TW';
  const allNavItems: { id: ConsoleTab; label: string; icon: React.ComponentType<{ className?: string }> }[] = [
    { id: 'overview', label: t.navOverview, icon: LayoutDashboard },
    { id: 'platform_users', label: t.navPlatformUsers, icon: UserCog },
    { id: 'applications', label: t.navApplications, icon: AppWindow },
    { id: 'connectors', label: t.navConnectors, icon: Share2 },
    { id: 'users', label: t.navUsers, icon: Users },
    { id: 'security', label: t.navSecurity, icon: ShieldCheck },
    { id: 'login_lab', label: t.navLoginLab, icon: Fingerprint },
    { id: 'sdks', label: t.navSdks, icon: BookOpen },
  ];
  const navItems = allNavItems.filter((item) => canAccessConsoleTab(user.role, item.id));

  const effectiveActiveTab: ConsoleTab = canAccessConsoleTab(user.role, activeTab)
    ? activeTab
    : (defaultConsoleTabForRole(user.role) as ConsoleTab);
  const highlightedTab = isTabPending && pendingTab && canAccessConsoleTab(user.role, pendingTab) ? pendingTab : effectiveActiveTab;
  const activeNav = navItems.find((n) => n.id === highlightedTab) || navItems[0];

  const roleSummaryLabel = isSuperAdmin
    ? isZh
      ? '超级管理员'
      : 'Super Admin'
    : appQuota
      ? isZh
        ? `普通用户 · ${appQuota.tierNameZh} (${appQuota.unlimited ? `${appQuota.used}/不限` : `${appQuota.used}/${appQuota.limit}`})`
        : `Developer · ${appQuota.tierName} (${appQuota.unlimited ? `${appQuota.used}/∞` : `${appQuota.used}/${appQuota.limit}`})`
      : isZh
        ? '普通用户'
        : 'Developer';

  return (
    <div className="min-h-screen bg-slate-50 dark:bg-[#0B0F19] text-slate-900 dark:text-slate-100 flex">
      {/* Desktop Sidebar (256px) */}
      <aside className="hidden lg:flex lg:flex-col w-64 shrink-0 sticky top-0 h-screen border-r border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827]">
        <div className="h-14 px-5 flex items-center gap-2.5 border-b border-slate-200 dark:border-slate-800">
          <BrandMark className="w-7 h-7" />
          <span className="font-display text-base font-bold tracking-tight whitespace-nowrap">
            wimotek/Oauth
          </span>
        </div>

        <nav aria-label="Console navigation" className="flex-1 p-3 space-y-1 overflow-y-auto">
          {navItems.map((item) => {
            const Icon = item.icon;
            const active = item.id === highlightedTab;
            const loadingThisTab = isTabPending && pendingTab === item.id;
            return (
              <button
                key={item.id}
                type="button"
                aria-current={item.id === effectiveActiveTab ? 'page' : undefined}
                onMouseEnter={() => void consoleTabPreloader.preload(item.id)}
                onFocus={() => void consoleTabPreloader.preload(item.id)}
                onClick={() => handleSelectTab(item.id)}
                className={`w-full min-h-[40px] px-3 py-2 rounded-lg text-sm font-medium flex items-center gap-2.5 transition-colors text-left ${
                  active
                    ? 'bg-indigo-50 dark:bg-indigo-950/40 text-indigo-700 dark:text-indigo-300'
                    : 'text-slate-600 dark:text-slate-400 hover:bg-slate-100/80 dark:hover:bg-slate-800/50 hover:text-slate-900 dark:hover:text-white'
                }`}
              >
                {loadingThisTab ? (
                  <Loader2 className="w-4 h-4 shrink-0 animate-spin" />
                ) : (
                  <Icon className="w-4 h-4 shrink-0" />
                )}
                <span className="truncate">{item.label}</span>
              </button>
            );
          })}
        </nav>

        <div className="p-4 border-t border-slate-200 dark:border-slate-800 space-y-3">
          <div className="text-xs min-w-0 space-y-0.5">
            <div className="font-medium text-slate-900 dark:text-white truncate">{user.name}</div>
            <div className="text-slate-500 dark:text-slate-400 truncate font-mono">{user.email}</div>
            <div className="pt-1">
              <span
                className={`inline-flex items-center px-2 py-0.5 rounded text-[10px] font-medium ${
                  isSuperAdmin
                    ? 'bg-indigo-50 text-indigo-700 dark:bg-indigo-950/60 dark:text-indigo-300'
                    : 'bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-300'
                }`}
              >
                {roleSummaryLabel}
              </span>
            </div>
          </div>
          <button
            type="button"
            onClick={() => void handleSignOut()}
            className="w-full min-h-[36px] px-3 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 text-xs font-medium text-slate-600 dark:text-slate-300 hover:bg-slate-50 dark:hover:bg-slate-800 flex items-center justify-center gap-1.5 transition-colors"
          >
            <LogOut className="w-3.5 h-3.5" />
            <span>{t.signOut}</span>
          </button>
        </div>
      </aside>

      {/* Mobile Drawer */}
      {mobileMenuOpen && (
        <div className="fixed inset-0 z-40 lg:hidden flex">
          <div className="fixed inset-0 bg-slate-900/50" onClick={() => setMobileMenuOpen(false)} />
          <div className="relative z-50 w-64 max-w-[80vw] bg-white dark:bg-[#111827] border-r border-slate-200 dark:border-slate-800 flex flex-col">
            <div className="h-14 px-4 flex items-center justify-between border-b border-slate-200 dark:border-slate-800">
              <div className="flex items-center gap-2">
                <BrandMark className="w-6 h-6" />
                <span className="font-display text-sm font-bold">wimotek/Oauth</span>
              </div>
              <button
                type="button"
                aria-label="Close navigation menu"
                onClick={() => setMobileMenuOpen(false)}
                className="p-2 text-slate-500"
              >
                <X className="w-4 h-4" />
              </button>
            </div>
            <nav className="flex-1 p-3 space-y-1 overflow-y-auto">
              {navItems.map((item) => {
                const Icon = item.icon;
                const active = item.id === highlightedTab;
                return (
                  <button
                    key={item.id}
                    type="button"
                    aria-current={item.id === effectiveActiveTab ? 'page' : undefined}
                    onMouseEnter={() => void consoleTabPreloader.preload(item.id)}
                    onFocus={() => void consoleTabPreloader.preload(item.id)}
                    onClick={() => {
                      handleSelectTab(item.id);
                      setMobileMenuOpen(false);
                    }}
                    className={`w-full min-h-[44px] px-3 py-2 rounded-lg text-sm font-medium flex items-center gap-2.5 text-left ${
                      active
                        ? 'bg-indigo-50 dark:bg-indigo-950/40 text-indigo-700 dark:text-indigo-300'
                        : 'text-slate-700 dark:text-slate-300'
                    }`}
                  >
                    <Icon className="w-4 h-4 shrink-0" />
                    <span className="truncate">{item.label}</span>
                  </button>
                );
              })}
            </nav>
            <div className="p-4 border-t border-slate-200 dark:border-slate-800 space-y-3">
              <div className="text-xs min-w-0 space-y-0.5">
                <div className="font-medium text-slate-900 dark:text-white truncate">{user.name}</div>
                <div className="text-slate-500 dark:text-slate-400 truncate font-mono">{user.email}</div>
                <div className="text-[11px] text-indigo-600 dark:text-indigo-400 font-medium">{roleSummaryLabel}</div>
              </div>
              <button
                type="button"
                onClick={() => void handleSignOut()}
                className="w-full min-h-[40px] px-3 py-2 rounded-lg border border-red-200 dark:border-red-900/60 bg-red-50/70 dark:bg-red-950/30 text-xs font-medium text-red-700 dark:text-red-300 hover:bg-red-100 dark:hover:bg-red-950/50 flex items-center justify-center gap-1.5 transition-colors"
              >
                <LogOut className="w-3.5 h-3.5" />
                <span>{t.signOut}</span>
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Main Content Area */}
      <div className="flex-1 flex flex-col min-w-0">
        {/* Contextual Top Bar */}
        <header className="h-14 px-4 sm:px-6 border-b border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] flex items-center justify-between gap-3 sticky top-0 z-20">
          <div className="flex items-center gap-2.5 min-w-0">
            <button
              type="button"
              aria-label="Open navigation menu"
              onClick={() => setMobileMenuOpen(true)}
              className="lg:hidden p-2 -ml-2 rounded-lg text-slate-600 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800 shrink-0"
            >
              <Menu className="w-5 h-5" />
            </button>
            <div className="flex items-center gap-2 text-xs sm:text-sm min-w-0">
              <span className="text-slate-400 dark:text-slate-500 hidden sm:inline whitespace-nowrap">wimotek/Oauth</span>
              <span className="text-slate-300 dark:text-slate-700 hidden sm:inline">/</span>
              <span className="font-medium text-slate-900 dark:text-white truncate">{activeNav.label}</span>
            </div>
          </div>

          <div className="flex items-center gap-2 shrink-0">
            <label className="sr-only" htmlFor="console-locale-select">Language</label>
            <select
              id="console-locale-select"
              value={locale}
              onChange={(e) => setLocale(e.target.value as Locale)}
              className="text-xs font-medium px-2 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-700 dark:text-slate-200"
            >
              {SUPPORTED_LOCALES.map((item) => (
                <option key={item.code} value={item.code}>
                  {item.nativeLabel}
                </option>
              ))}
            </select>

            <button
              type="button"
              onClick={() => setDarkMode((v) => !v)}
              aria-label="Toggle color theme"
              className="p-2 rounded-lg border border-slate-200 dark:border-slate-700 text-slate-600 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800 transition-colors shrink-0"
            >
              {darkMode ? <Sun className="w-4 h-4" /> : <Moon className="w-4 h-4" />}
            </button>

            <button
              type="button"
              onClick={() => void handleSignOut()}
              title={t.signOut}
              aria-label={t.signOut}
              className="min-h-[36px] px-3 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 text-slate-600 dark:text-slate-300 hover:border-red-300 dark:hover:border-red-800 hover:bg-red-50 dark:hover:bg-red-950/30 hover:text-red-700 dark:hover:text-red-300 text-xs font-medium flex items-center gap-1.5 whitespace-nowrap transition-colors shrink-0"
            >
              <LogOut className="w-3.5 h-3.5 shrink-0" />
              <span className="hidden sm:inline">{t.signOut}</span>
            </button>
          </div>
        </header>

        {/* Viewport Content (Keep-Alive panels prevent unmount/remount lag & repeated API fetches) */}
        <main className="flex-1 max-w-6xl w-full mx-auto px-4 sm:px-6 lg:px-8 py-8">
          <Suspense fallback={<ViewLoadingFallback />}>
            {(() => {
              const effectiveIssuerUrl = resolveEffectiveIssuerUrl(config.issuerUrl);
              const effectiveConfig: SystemConfig =
                effectiveIssuerUrl === config.issuerUrl ? config : { ...config, issuerUrl: effectiveIssuerUrl };
              return (
                <>
                  {isSuperAdmin && visitedTabs.has('overview') && (
                    <KeepAlivePane active={effectiveActiveTab === 'overview'}>
                      <OverviewView
                        locale={locale}
                        config={effectiveConfig}
                        counts={counts}
                        jwksKid={jwksKid}
                        signingKeyStatus={signingKeyStatus}
                        cacheStats={cacheStats}
                        onSimulateCacheFailover={handleSimulateCacheFailover}
                        onRotateSigningKey={handleRotateSigningKey}
                        onPurgeRetiringKeys={handlePurgeRetiringKeys}
                      />
                    </KeepAlivePane>
                  )}

                  {isSuperAdmin && visitedTabs.has('platform_users') && (
                    <KeepAlivePane active={effectiveActiveTab === 'platform_users'}>
                      <PlatformUsersView
                        locale={locale}
                        currentUser={user}
                        platformUsers={platformUsers}
                        platformTiers={platformTiers}
                        onUpdateTiers={handleUpdatePlatformTiers}
                        onCreatePlatformUser={handleCreatePlatformUser}
                        onUpdatePlatformUser={handleUpdatePlatformUser}
                        onResetPlatformUserPassword={handleResetPlatformUserPassword}
                        onTogglePlatformUserStatus={handleTogglePlatformUserStatus}
                        onDeletePlatformUser={handleDeletePlatformUser}
                        onNavigateToEndUsers={() => handleSelectTab('users')}
                      />
                    </KeepAlivePane>
                  )}

                  {visitedTabs.has('applications') && (
                    <KeepAlivePane active={effectiveActiveTab === 'applications'}>
                      <ApplicationsView
                        locale={locale}
                        applications={applications}
                        currentUser={user}
                        quota={appQuota}
                        isSuperAdmin={isSuperAdmin}
                        onCreateApp={handleCreateApp}
                        onUpdateApp={handleUpdateApp}
                        onResetSecret={handleResetAppSecret}
                        onDeleteApp={handleDeleteApp}
                        onToggleLock={handleToggleAppLock}
                        onToggleDisable={handleToggleAppDisable}
                        onToggleCleanCard={isSuperAdmin ? handleToggleAppCleanCard : undefined}
                        onTestAppFlow={(clientId) => {
                          setSelectedLabClientId(clientId);
                          handleSelectTab('login_lab');
                        }}
                      />
                    </KeepAlivePane>
                  )}

                  {isSuperAdmin && visitedTabs.has('connectors') && (
                    <KeepAlivePane active={effectiveActiveTab === 'connectors'}>
                      <ConnectorsView
                        locale={locale}
                        issuerUrl={effectiveIssuerUrl}
                        rawServerIssuerUrl={config.issuerUrl}
                        issuerLocked={config.issuerLocked}
                        connectors={connectors}
                        onUpdateConnector={handleUpdateConnector}
                        onAddCustomConnector={handleAddCustomConnector}
                        onDeleteConnector={handleDeleteConnector}
                        onReorderConnectors={handleReorderConnectors}
                        onDiscoverOidc={handleDiscoverOidc}
                        onAutoProvisionMicrosoft={handleAutoProvisionMicrosoft}
                        onUpdateIssuerUrl={handleUpdateIssuerUrl}
                      />
                    </KeepAlivePane>
                  )}

                  {isSuperAdmin && visitedTabs.has('users') && (
                    <KeepAlivePane active={effectiveActiveTab === 'users'}>
                      <IdentityDirectoryView
                        locale={locale}
                        currentUser={user}
                        users={identityUsers}
                        passkeys={passkeys}
                        webhooks={webhooks}
                        webhookLogs={webhookLogs}
                        jitAutoLinkEnabled={authPolicy.jitVerifiedEmailAutoLink}
                        authPolicy={authPolicy}
                        connectors={connectors}
                        onSimulateJit={handleSimulateJit}
                        onCreateUser={handleCreateUser}
                        onUpdateUser={handleUpdateUser}
                        onUpdateUserFactors={handleUpdateUserFactors}
                        onResetUserPassword={handleResetUserPassword}
                        onClearUserPassword={handleClearUserPassword}
                        onEnrollUserTotp={handleEnrollUserTotp}
                        onVerifyUserTotp={handleVerifyUserTotp}
                        onDisableUserTotp={handleDisableUserTotp}
                        onDeleteUser={handleDeleteUser}
                        onUnlinkIdentity={handleUnlinkIdentity}
                        onToggleUserStatus={handleToggleUserStatus}
                        onRegisterPasskey={handleRegisterPasskey}
                        onDeletePasskey={handleDeletePasskey}
                        onCreateWebhook={handleCreateWebhook}
                        onDeleteWebhook={handleDeleteWebhook}
                        onOpenPlatformUsers={() => handleSelectTab('platform_users')}
                      />
                    </KeepAlivePane>
                  )}

                  {isSuperAdmin && visitedTabs.has('security') && (
                    <KeepAlivePane active={effectiveActiveTab === 'security'}>
                      <SecurityPolicyView
                        locale={locale}
                        policy={authPolicy}
                        sessionToken={sessionToken}
                        issuerUrl={effectiveIssuerUrl}
                        onSavePolicy={handleSavePolicy}
                      />
                    </KeepAlivePane>
                  )}

                  {visitedTabs.has('login_lab') && (
                    <KeepAlivePane active={effectiveActiveTab === 'login_lab'}>
                      <LoginLabView
                        locale={locale}
                        issuerUrl={effectiveIssuerUrl}
                        rawServerIssuerUrl={config.issuerUrl}
                        issuerLocked={config.issuerLocked}
                        sessionToken={sessionToken}
                        connectors={connectors}
                        applications={applications}
                        authPolicy={authPolicy}
                        isSuperAdmin={isSuperAdmin}
                        quota={appQuota}
                        selectedClientId={selectedLabClientId}
                        onSelectClientId={setSelectedLabClientId}
                        onSaveTheme={handleSaveAppTheme}
                        onUpdateIssuerUrl={isSuperAdmin ? handleUpdateIssuerUrl : undefined}
                        onPasswordSignIn={handlePasswordSignIn}
                        onSocialSignIn={handleSocialSignIn}
                        onAuthCompleted={handleAuthCompleted}
                        latestTrace={latestTrace}
                      />
                    </KeepAlivePane>
                  )}

                  {visitedTabs.has('sdks') && (
                    <KeepAlivePane active={effectiveActiveTab === 'sdks'}>
                      <SdkDocsView
                        locale={locale}
                        issuerUrl={effectiveIssuerUrl}
                        applications={applications}
                      />
                    </KeepAlivePane>
                  )}
                </>
              );
            })()}
          </Suspense>
        </main>
      </div>
    </div>
  );
}
