import React, { useEffect, useId, useMemo, useRef, useState } from 'react';
import {
  Monitor,
  Smartphone,
  ArrowLeftRight,
  CheckCircle2,
  ShieldCheck,
  Palette,
  Sparkles,
  Activity,
  Save,
  RotateCcw,
  Copy,
  Check,
  Globe,
  Upload,
  Download,
  FileJson,
  X,
  AlertCircle,
  Flame,
  Link2,
  RefreshCw,
  Trash2,
  Lock,
  LayoutTemplate,
  ExternalLink,
} from 'lucide-react';
import type {
  AppQuotaStatus,
  AuthPolicyConfig,
  Locale,
  LoginThemeConfig,
  LoginThemeFont,
  LoginThemeLayout,
  LoginThemeRadius,
  LoginThemeSurface,
  OAuthApplication,
  OidcFlowTrace,
  SocialConnector,
} from '../types';
import { TRANSLATIONS } from '../lib/i18n';
import {
  DEFAULT_LOGIN_THEME,
  LOGIN_THEME_PRESETS,
  type AiLoginEntryMode,
  buildAiIntegrationPrompt,
  buildAiOAuthIdpOnlyPrompt,
  buildAiThemeSyncPrompt,
  normalizeLoginTheme,
  parseImportedLoginThemeJson,
  resolveEffectiveIssuerUrl,
} from '../lib/loginTheme';
import { HostedLoginCard } from './HostedLoginCard';
import { CollapsibleCodeBlock } from './CollapsibleCodeBlock';
import { toast } from '../lib/toast';

type LabRightTab = 'theme' | 'ai_api' | 'trace';

interface LoginLabViewProps {
  locale: Locale;
  issuerUrl: string;
  rawServerIssuerUrl?: string;
  issuerLocked?: boolean;
  sessionToken?: string;
  connectors: SocialConnector[];
  applications: OAuthApplication[];
  authPolicy?: AuthPolicyConfig;
  selectedClientId: string;
  onSelectClientId: (clientId: string) => void;
  onSaveTheme: (clientId: string, theme: LoginThemeConfig) => Promise<void>;
  isSuperAdmin?: boolean;
  quota?: AppQuotaStatus | null;
  onUpdateIssuerUrl?: (nextIssuerUrl: string, autoDetect?: boolean) => Promise<void>;
  onPasswordSignIn?: (email: string, password: string) => Promise<void>;
  onSocialSignIn?: (provider: string) => Promise<void> | void;
  onAuthCompleted?: (result: { user: any; sessionToken: string; trace: OidcFlowTrace }) => void;
  latestTrace: OidcFlowTrace | null;
}

export function LoginLabView({
  locale,
  issuerUrl,
  sessionToken = '',
  connectors,
  applications,
  authPolicy,
  selectedClientId,
  onSelectClientId,
  onSaveTheme,
  isSuperAdmin = false,
  quota = null,
  onPasswordSignIn,
  onSocialSignIn,
  onAuthCompleted,
  latestTrace,
}: LoginLabViewProps) {
  const t = TRANSLATIONS[locale];
  const isZh = locale === 'zh-CN' || locale === 'zh-TW';
  const canvasUid = useId().replace(/[^a-zA-Z0-9_-]/g, '');
  const canvasScope = `wm-canvas-${canvasUid}`;

  const [viewport, setViewport] = useState<'desktop' | 'mobile'>('desktop');
  const [rtl, setRtl] = useState(false);
  const [rightTab, setRightTab] = useState<LabRightTab>('theme');
  const [busyProvider, setBusyProvider] = useState<string | null>(null);

  const selectedApp = useMemo(
    () => applications.find((a) => a.clientId === selectedClientId) || applications[0],
    [applications, selectedClientId]
  );

  const [draftTheme, setDraftTheme] = useState<LoginThemeConfig>(() =>
    normalizeLoginTheme(selectedApp?.loginTheme || DEFAULT_LOGIN_THEME)
  );
  const [savingTheme, setSavingTheme] = useState(false);
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const [jsonModalOpen, setJsonModalOpen] = useState(false);
  const [jsonInputText, setJsonInputText] = useState('');
  const [jsonImportError, setJsonImportError] = useState<string | null>(null);
  const [importingSave, setImportingSave] = useState(false);
  const [handoffData, setHandoffData] = useState<{
    id: string;
    prefix: string;
    clientId: string;
    handoffUrl: string;
    submitUrl: string;
    aiInstruction: string;
    expiresAt: string;
    expiresInMinutes: number;
    burned: boolean;
    burnedAt?: string;
  } | null>(null);
  const [creatingHandoff, setCreatingHandoff] = useState(false);
  const [checkingHandoff, setCheckingHandoff] = useState(false);
  const [handoffEntryMode, setHandoffEntryMode] = useState<AiLoginEntryMode>(
    selectedApp?.loginTheme?.oauthIdpOnly ? 'oauth_idp_only' : 'button_trigger'
  );
  const jsonFileInputRef = useRef<HTMLInputElement | null>(null);

  const prevClientIdRef = useRef<string | undefined>(selectedApp?.clientId);
  useEffect(() => {
    const nextTheme = normalizeLoginTheme(selectedApp?.loginTheme || DEFAULT_LOGIN_THEME);
    setDraftTheme(nextTheme);
    setHandoffEntryMode(nextTheme.oauthIdpOnly ? 'oauth_idp_only' : 'button_trigger');
    if (prevClientIdRef.current !== selectedApp?.clientId) {
      prevClientIdRef.current = selectedApp?.clientId;
      setHandoffData(null);
    }
  }, [selectedApp?.clientId, selectedApp?.loginTheme]);

  const activeClientId = selectedApp?.clientId || selectedClientId || 'wimotek_erp_portal';
  const activeAppName = selectedApp?.name || 'wimotek/Oauth';
  const activeRedirectUri = selectedApp?.redirectUris?.[0] || 'https://app.example.com/auth/callback';
  const cleanIssuer = resolveEffectiveIssuerUrl(issuerUrl);
  const canEnableCleanCard = Boolean(
    isSuperAdmin ||
      selectedApp?.cleanCardEligible ||
      selectedApp?.cleanCardAuthorized ||
      quota?.canUseCleanCard
  );
  const effectivePreviewCleanCard = Boolean(draftTheme.cleanCardMode && canEnableCleanCard);
  const effectivePreviewOAuthIdpOnly = Boolean(draftTheme.oauthIdpOnly && canEnableCleanCard);

  function buildAdminRequestHeaders(withJson = false): Record<string, string> {
    const h: Record<string, string> = { 'X-Requested-With': 'XMLHttpRequest' };
    if (withJson) h['Content-Type'] = 'application/json';
    if (sessionToken && sessionToken !== 'cookie_session') {
      h['Authorization'] = `Bearer ${sessionToken}`;
    }
    return h;
  }

  async function handleGenerateOneTimeHandoff() {
    setCreatingHandoff(true);
    try {
      const res = await fetch(`/api/applications/${encodeURIComponent(activeClientId)}/ai-handoff-token`, {
        method: 'POST',
        credentials: 'same-origin',
        headers: buildAdminRequestHeaders(true),
        body: JSON.stringify({
          locale,
          ttlMinutes: 30,
          loginEntryMode: canEnableCleanCard ? handoffEntryMode : 'button_trigger',
        }),
      });
      const data = await res.json();
      if (!res.ok) {
        throw new Error(data.message || data.error || 'Failed to create temporary AI handoff link');
      }
      setHandoffData({
        id: data.id,
        prefix: data.prefix,
        clientId: data.clientId,
        handoffUrl: data.handoffUrl,
        submitUrl: data.submitUrl,
        aiInstruction: data.aiInstruction,
        expiresAt: data.expiresAt,
        expiresInMinutes: data.expiresInMinutes || 30,
        burned: false,
      });
      toast.success(
        isZh
          ? `已生成一次性 AI 链接（有效期 ${data.expiresInMinutes || 30} 分钟，提交后自动销毁）。`
          : `Generated one-time AI handoff link (valid for ${data.expiresInMinutes || 30}m, burns on submit).`
      );
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to create one-time AI link');
    } finally {
      setCreatingHandoff(false);
    }
  }

  async function handleRefreshHandoffStatus() {
    if (!handoffData) return;
    setCheckingHandoff(true);
    try {
      const res = await fetch(`/api/applications/${encodeURIComponent(activeClientId)}/ai-handoff-tokens`, {
        credentials: 'same-origin',
        headers: buildAdminRequestHeaders(false),
      });
      const data = await res.json();
      if (res.ok && Array.isArray(data.tokens)) {
        const found = data.tokens.find((t: any) => t.id === handoffData.id);
        if (found && found.burned) {
          setHandoffData((prev) => (prev ? { ...prev, burned: true, burnedAt: found.burnedAt } : prev));
          const themeRes = await fetch(`/api/public/theme?client_id=${encodeURIComponent(activeClientId)}`, {
            credentials: 'same-origin',
          });
          if (themeRes.ok) {
            const themeJson = await themeRes.json();
            if (themeJson?.theme) {
              setDraftTheme(normalizeLoginTheme(themeJson.theme));
            }
          }
          toast.success(
            isZh
              ? 'AI 已提交新样式并自动销毁该临时密钥，左侧实时预览已同步为最新主题。'
              : 'AI submitted the new theme and burned this temporary token. The live preview has been updated.'
          );
        } else if (found && found.expired) {
          setHandoffData((prev) => (prev ? { ...prev, burned: true } : prev));
          toast.warning(isZh ? '该临时 AI 链接已过期失效。' : 'This temporary AI link has expired.');
        } else {
          toast.info(isZh ? '链接仍处于有效等待状态，AI 尚未提交样式。' : 'Link is still active and waiting for AI submission.');
        }
      }
    } catch {
      toast.error(isZh ? '检查链接状态失败，请稍后重试。' : 'Failed to check link status.');
    } finally {
      setCheckingHandoff(false);
    }
  }

  async function handleRevokeHandoff() {
    if (!handoffData) return;
    try {
      const res = await fetch(
        `/api/applications/${encodeURIComponent(activeClientId)}/ai-handoff-token/${encodeURIComponent(handoffData.id)}`,
        {
          method: 'DELETE',
          credentials: 'same-origin',
          headers: buildAdminRequestHeaders(false),
        }
      );
      if (!res.ok) {
        const errData = await res.json().catch(() => ({}));
        throw new Error(errData.message || 'Failed to revoke token');
      }
      setHandoffData((prev) => (prev ? { ...prev, burned: true, burnedAt: new Date().toISOString() } : prev));
      toast.warning(isZh ? '临时链接已手动销毁，不可再读取或提交样式。' : 'Temporary link manually burned.');
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to revoke token');
    }
  }

  const activeOneTimeSubmitUrl =
    handoffData && handoffData.clientId === activeClientId && !handoffData.burned ? handoffData.submitUrl : undefined;

  const aiThemePrompt = useMemo(
    () =>
      buildAiThemeSyncPrompt({
        issuerUrl: cleanIssuer,
        clientId: activeClientId,
        appName: activeAppName,
        currentTheme: draftTheme,
        locale,
        oneTimeSubmitUrl: activeOneTimeSubmitUrl,
        oneTimeExpiresMinutes: handoffData?.expiresInMinutes || 30,
      }),
    [cleanIssuer, activeClientId, activeAppName, draftTheme, locale, activeOneTimeSubmitUrl, handoffData?.expiresInMinutes]
  );

  const aiIntegrationPrompt = useMemo(
    () =>
      buildAiIntegrationPrompt({
        issuerUrl: cleanIssuer,
        clientId: activeClientId,
        appName: activeAppName,
        redirectUri: activeRedirectUri,
        locale,
      }),
    [cleanIssuer, activeClientId, activeAppName, activeRedirectUri, locale]
  );

  const aiOAuthIdpOnlyPrompt = useMemo(
    () =>
      buildAiOAuthIdpOnlyPrompt({
        issuerUrl: cleanIssuer,
        clientId: activeClientId,
        appName: activeAppName,
        redirectUri: activeRedirectUri,
        locale,
      }),
    [cleanIssuer, activeClientId, activeAppName, activeRedirectUri, locale]
  );

  const hasCustomCanvasBg =
    draftTheme.surfaceMode !== 'auto' ||
    draftTheme.backgroundColor.toLowerCase() !== DEFAULT_LOGIN_THEME.backgroundColor.toLowerCase();

  const canvasStyleTag = hasCustomCanvasBg
    ? `[data-wimotek-canvas="${canvasScope}"] { background-color: ${draftTheme.backgroundColor}; }`
    : '';

  async function handleSignIn(provider: string) {
    if (!onSocialSignIn) return;
    setBusyProvider(provider);
    try {
      await onSocialSignIn(provider);
    } finally {
      setBusyProvider(null);
    }
  }

  async function handleSaveThemeClick() {
    setSavingTheme(true);
    try {
      await onSaveTheme(activeClientId, normalizeLoginTheme(draftTheme));
      toast.success(isZh ? `已保存到 ${activeClientId} 并实时生效` : `Saved theme for ${activeClientId}`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to save theme');
    } finally {
      setSavingTheme(false);
    }
  }

  function handleResetTheme() {
    setDraftTheme(
      normalizeLoginTheme({
        ...DEFAULT_LOGIN_THEME,
        brandTitle: activeAppName,
        footerText: `${activeAppName} · wimotek/Oauth`,
      })
    );
    toast.info(isZh ? '已恢复默认主题预览，点击保存即可生效。' : 'Reset preview to default theme. Click Save to apply.');
  }

  function handleCopy(id: string, text: string) {
    if (typeof navigator !== 'undefined' && navigator.clipboard) {
      void navigator.clipboard.writeText(text);
    }
    setCopiedId(id);
    window.setTimeout(() => setCopiedId((prev) => (prev === id ? null : prev)), 2000);
  }

  function patchTheme<K extends keyof LoginThemeConfig>(key: K, value: LoginThemeConfig[K]) {
    setDraftTheme((prev) => ({ ...prev, [key]: value }));
  }

  const parsedJsonPreview = useMemo(() => {
    if (!jsonInputText.trim()) return null;
    return parseImportedLoginThemeJson(jsonInputText, draftTheme);
  }, [jsonInputText, draftTheme]);

  function openJsonImportModal() {
    setJsonImportError(null);
    setJsonModalOpen(true);
  }

  function handleJsonFileSelected(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;
    const reader = new FileReader();
    reader.onload = () => {
      const text = typeof reader.result === 'string' ? reader.result : '';
      setJsonInputText(text);
      setJsonImportError(null);
    };
    reader.readAsText(file);
  }

  function handleApplyImportedJson(andSave: boolean) {
    const result = parseImportedLoginThemeJson(jsonInputText, draftTheme);
    if (!result.ok) {
      setJsonImportError(result.error);
      return;
    }
    setDraftTheme(result.theme);
    setJsonImportError(null);
    setRightTab('theme');

    if (!andSave) {
      toast.info(
        isZh
          ? `已导入 ${result.matchedKeys.length} 个主题字段到实时预览，确认后点击保存即可生效。`
          : `Imported ${result.matchedKeys.length} theme fields into live preview. Click Save to persist.`
      );
      setJsonModalOpen(false);
      return;
    }

    setImportingSave(true);
    void onSaveTheme(activeClientId, result.theme)
      .then(() => {
        toast.success(
          isZh
            ? `已导入 JSON 并保存到 ${activeClientId} 实时生效`
            : `Imported JSON and saved theme for ${activeClientId}`
        );
        setJsonModalOpen(false);
      })
      .catch((err) => {
        setJsonImportError(err instanceof Error ? err.message : 'Failed to save imported theme');
      })
      .finally(() => {
        setImportingSave(false);
      });
  }

  function handleDownloadCurrentThemeJson() {
    const blob = new Blob([JSON.stringify(draftTheme, null, 2)], { type: 'application/json' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `wimotek-theme-${activeClientId}.json`;
    a.click();
    URL.revokeObjectURL(url);
  }

  const isSplitLayout = draftTheme.layout === 'split_left' || draftTheme.layout === 'split_right';

  return (
    <div className="space-y-6">
      {/* Header + Toolbar */}
      <div className="flex flex-col lg:flex-row lg:items-end justify-between gap-4">
        <div>
          <h1 className="font-display text-2xl font-bold tracking-tight text-slate-900 dark:text-white">
            {isZh ? '托管登录页样式工坊 & OIDC 实验室' : 'Hosted Login Theme Studio & OIDC Lab'}
          </h1>
          <p className="mt-1 text-sm text-slate-600 dark:text-slate-400 i18n-safe">
            {isZh
              ? '按每个接入网站（client_id）独立定制登录页排版、配色与自定义 CSS，支持复制 AI 提示词自动对齐业务站视觉，并实时验证 OIDC PKCE 链路。'
              : 'Customize per-application (client_id) hosted login layouts, colors, and scoped CSS, copy AI prompts for instant brand matching, and inspect live OIDC PKCE traces.'}
          </p>
        </div>

        <div className="flex items-center gap-2 flex-wrap w-full lg:w-auto min-w-0">
          <label className="sr-only" htmlFor="lab-app-select">Target Application</label>
          <select
            id="lab-app-select"
            value={activeClientId}
            onChange={(e) => onSelectClientId(e.target.value)}
            className="w-full sm:w-auto max-w-full min-w-0 min-h-[38px] px-3 py-1.5 text-xs font-mono rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-[#111827] text-slate-800 dark:text-slate-200"
          >
            {applications.map((app) => (
              <option key={app.id} value={app.clientId}>
                {app.name} ({app.clientId})
                {isSuperAdmin && (app.ownerName || app.ownerEmail)
                  ? ` — ${app.ownerName || app.ownerEmail}`
                  : ''}
              </option>
            ))}
          </select>

          <div className="inline-flex items-center p-0.5 rounded-lg bg-slate-100 dark:bg-slate-800/80 border border-slate-200 dark:border-slate-700">
            <button
              type="button"
              onClick={() => setViewport('desktop')}
              className={`px-2.5 py-1.5 text-xs font-medium rounded-md flex items-center gap-1.5 transition-colors whitespace-nowrap ${
                viewport === 'desktop'
                  ? 'bg-white dark:bg-[#111827] text-slate-900 dark:text-white shadow-xs'
                  : 'text-slate-600 dark:text-slate-400'
              }`}
            >
              <Monitor className="w-3.5 h-3.5" />
              <span>{t.viewportDesktop}</span>
            </button>
            <button
              type="button"
              onClick={() => setViewport('mobile')}
              className={`px-2.5 py-1.5 text-xs font-medium rounded-md flex items-center gap-1.5 transition-colors whitespace-nowrap ${
                viewport === 'mobile'
                  ? 'bg-white dark:bg-[#111827] text-slate-900 dark:text-white shadow-xs'
                  : 'text-slate-600 dark:text-slate-400'
              }`}
            >
              <Smartphone className="w-3.5 h-3.5" />
              <span>{t.viewportMobile}</span>
            </button>
          </div>

          <button
            type="button"
            onClick={() => setRtl((v) => !v)}
            className={`min-h-[38px] px-3 py-1.5 text-xs font-medium rounded-lg border flex items-center gap-1.5 whitespace-nowrap transition-colors ${
              rtl
                ? 'border-indigo-600 bg-indigo-50 dark:bg-indigo-950/40 text-indigo-700 dark:text-indigo-300'
                : 'border-slate-200 dark:border-slate-700 bg-white dark:bg-[#111827] text-slate-700 dark:text-slate-300'
            }`}
          >
            <ArrowLeftRight className="w-3.5 h-3.5" />
            <span>{t.rtlPreview}</span>
          </button>

          <button
            type="button"
            onClick={openJsonImportModal}
            className="min-h-[38px] px-3 py-1.5 text-xs font-medium rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-[#111827] hover:bg-slate-50 dark:hover:bg-slate-800 text-slate-700 dark:text-slate-200 flex items-center gap-1.5 whitespace-nowrap transition-colors"
          >
            <FileJson className="w-3.5 h-3.5 text-indigo-600 dark:text-indigo-400" />
            <span>{isZh ? '导入 / 导出 JSON' : 'Import / Export JSON'}</span>
          </button>
        </div>
      </div>

      {/* Main Workspace: Live Hosted Login Canvas (7 cols) + Studio / AI Prompts / Trace Panel (5 cols) */}
      <div className="grid grid-cols-1 xl:grid-cols-12 gap-6 items-start">
        <div className="xl:col-span-7 border border-slate-200 dark:border-slate-800 rounded-xl overflow-hidden bg-white dark:bg-[#111827] shadow-xs">
          {/* Simulated Browser Bar showing per-client_id routing */}
          <div className="px-4 py-2.5 border-b border-slate-200 dark:border-slate-800 bg-slate-50 dark:bg-[#0D1321] flex items-center justify-between gap-3">
            <div className="flex items-center gap-1.5 shrink-0" aria-hidden="true">
              <span className="w-2.5 h-2.5 rounded-full bg-slate-300 dark:bg-slate-700" />
              <span className="w-2.5 h-2.5 rounded-full bg-slate-300 dark:bg-slate-700" />
              <span className="w-2.5 h-2.5 rounded-full bg-slate-300 dark:bg-slate-700" />
            </div>
            <div className="flex-1 min-w-0 px-3 py-1 rounded-md bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 flex items-center gap-1.5 text-[11px] font-mono text-slate-500 dark:text-slate-400">
              <Globe className="w-3 h-3 shrink-0 text-slate-400" />
              <span className="truncate">
                {cleanIssuer}/oauth/authorize?client_id={activeClientId}
              </span>
            </div>
            <div className="flex items-center gap-2 shrink-0">
              <span className="text-[11px] font-mono text-slate-500 dark:text-slate-400 hidden sm:inline">
                {effectivePreviewCleanCard
                  ? isZh
                    ? '纯净卡片页'
                    : 'clean-card'
                  : draftTheme.layout}
                {effectivePreviewOAuthIdpOnly ? (isZh ? ' · 仅 OAuth IdP' : ' · idp-only') : ''}
              </span>
              <a
                href={`/?client_id=${encodeURIComponent(activeClientId)}&preview=1`}
                target="_blank"
                rel="noopener noreferrer"
                title={isZh ? '在新标签页预览此应用的独立托管登录页' : 'Preview standalone hosted login page'}
                className="p-1 rounded border border-slate-200 dark:border-slate-700 text-slate-500 hover:text-indigo-600 dark:hover:text-indigo-400 hover:bg-white dark:hover:bg-slate-800 transition-colors"
              >
                <ExternalLink className="w-3.5 h-3.5" />
              </a>
            </div>
          </div>

          {canvasStyleTag && <style>{canvasStyleTag}</style>}
          {!effectivePreviewCleanCard && (
            <div className="px-4 py-2 border-b border-slate-200 dark:border-slate-800 bg-white dark:bg-[#111827] flex items-center justify-between text-[11px] text-slate-500 dark:text-slate-400">
              <div className="flex items-center gap-1.5 font-semibold text-slate-800 dark:text-slate-200">
                <span className="w-4 h-4 rounded bg-indigo-600 inline-block" aria-hidden="true" />
                <span>wimotek/Oauth</span>
              </div>
              <div className="flex items-center gap-2 text-[10px] opacity-70">
                <span>{isZh ? '标准顶栏（开启纯净卡片页可隐藏）' : 'Standard header (hide via Clean Card Page)'}</span>
              </div>
            </div>
          )}
          <div
            data-wimotek-canvas={canvasScope}
            className="bg-slate-100/80 dark:bg-[#0B0F19] p-5 sm:p-8 flex justify-center items-center min-h-[540px] transition-colors"
          >
            <div
              className={`w-full transition-all ${
                viewport === 'mobile'
                  ? 'max-w-[360px]'
                  : isSplitLayout
                    ? 'max-w-[820px]'
                    : 'max-w-[440px]'
              }`}
            >
              <HostedLoginCard
                locale={locale}
                connectors={connectors}
                authPolicy={authPolicy}
                theme={{
                  ...draftTheme,
                  cleanCardMode: effectivePreviewCleanCard,
                  oauthIdpOnly: effectivePreviewOAuthIdpOnly,
                }}
                clientId={activeClientId}
                rtl={rtl}
                compact={viewport === 'mobile'}
                onPasswordSignIn={onPasswordSignIn}
                onSocialSignIn={handleSignIn}
                onAuthCompleted={onAuthCompleted}
                busyProvider={busyProvider}
              />
            </div>
          </div>
        </div>

        {/* Right Panel: Theme Studio / AI Prompts & API / Live OIDC Trace */}
        <section className="xl:col-span-5 bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-xl overflow-hidden">
          {/* Mode Tabs */}
          <div
            role="tablist"
            aria-label="Login Lab tools"
            className="grid grid-cols-3 border-b border-slate-200 dark:border-slate-800 bg-slate-50/70 dark:bg-[#0D1321] p-1.5 gap-1"
          >
            <button
              type="button"
              role="tab"
              aria-selected={rightTab === 'theme'}
              onClick={() => setRightTab('theme')}
              className={`px-2.5 py-2 text-xs font-medium rounded-lg flex items-center justify-center gap-1.5 transition-colors ${
                rightTab === 'theme'
                  ? 'bg-white dark:bg-[#111827] text-slate-900 dark:text-white shadow-xs'
                  : 'text-slate-600 dark:text-slate-400 hover:text-slate-900 dark:hover:text-white'
              }`}
            >
              <Palette className="w-3.5 h-3.5 shrink-0" />
              <span className="truncate">{isZh ? '样式与排版' : 'Theme Studio'}</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={rightTab === 'ai_api'}
              onClick={() => setRightTab('ai_api')}
              className={`px-2.5 py-2 text-xs font-medium rounded-lg flex items-center justify-center gap-1.5 transition-colors ${
                rightTab === 'ai_api'
                  ? 'bg-white dark:bg-[#111827] text-slate-900 dark:text-white shadow-xs'
                  : 'text-slate-600 dark:text-slate-400 hover:text-slate-900 dark:hover:text-white'
              }`}
            >
              <Sparkles className="w-3.5 h-3.5 shrink-0" />
              <span className="truncate">{isZh ? 'AI 提示词 & API' : 'AI & API'}</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={rightTab === 'trace'}
              onClick={() => setRightTab('trace')}
              className={`px-2.5 py-2 text-xs font-medium rounded-lg flex items-center justify-center gap-1.5 transition-colors ${
                rightTab === 'trace'
                  ? 'bg-white dark:bg-[#111827] text-slate-900 dark:text-white shadow-xs'
                  : 'text-slate-600 dark:text-slate-400 hover:text-slate-900 dark:hover:text-white'
              }`}
            >
              <Activity className="w-3.5 h-3.5 shrink-0" />
              <span className="truncate">{isZh ? 'OIDC 追踪' : 'OIDC Trace'}</span>
              {latestTrace && <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 shrink-0" />}
            </button>
          </div>

          <div className="p-5 space-y-5">
            {/* TAB 1: THEME STUDIO */}
            {rightTab === 'theme' && (
              <div className="space-y-4 text-xs">
                {/* Curated Style Presets */}
                <div>
                  <div className="font-medium text-slate-700 dark:text-slate-300 mb-2">
                    {isZh ? '一键风格预设' : 'Quick Style Presets'}
                  </div>
                  <div className="grid grid-cols-2 sm:grid-cols-3 gap-1.5">
                    {LOGIN_THEME_PRESETS.map((preset) => (
                      <button
                        key={preset.id}
                        type="button"
                        onClick={() =>
                          setDraftTheme({
                            ...preset.theme,
                            brandTitle: draftTheme.brandTitle || activeAppName,
                            footerText: draftTheme.footerText || `${activeAppName} · wimotek/Oauth`,
                          })
                        }
                        className="px-2.5 py-2 rounded-lg border border-slate-200 dark:border-slate-700 hover:border-indigo-500 dark:hover:border-indigo-400 bg-slate-50/70 dark:bg-slate-900/60 text-left text-[11px] font-medium text-slate-800 dark:text-slate-200 transition-colors truncate"
                      >
                        {isZh ? preset.nameZh : preset.nameEn}
                      </button>
                    ))}
                  </div>
                </div>

                {/* Layout Selector */}
                <div>
                  <div className="font-medium text-slate-700 dark:text-slate-300 mb-2">
                    {isZh ? '页面排版结构' : 'Layout Structure'}
                  </div>
                  <div className="grid grid-cols-2 gap-1.5">
                    {(
                      [
                        { id: 'centered', labelZh: '居中卡片', labelEn: 'Centered Card' },
                        { id: 'split_left', labelZh: '左视觉 · 右登录', labelEn: 'Split Left Hero' },
                        { id: 'split_right', labelZh: '左登录 · 右视觉', labelEn: 'Split Right Hero' },
                        { id: 'minimal', labelZh: '极简无框', labelEn: 'Minimal Borderless' },
                      ] as { id: LoginThemeLayout; labelZh: string; labelEn: string }[]
                    ).map((opt) => (
                      <button
                        key={opt.id}
                        type="button"
                        onClick={() => patchTheme('layout', opt.id)}
                        className={`px-3 py-2 rounded-lg border text-xs font-medium transition-colors ${
                          draftTheme.layout === opt.id
                            ? 'border-indigo-600 bg-indigo-50 dark:bg-indigo-950/40 text-indigo-700 dark:text-indigo-300'
                            : 'border-slate-200 dark:border-slate-700 text-slate-700 dark:text-slate-300 hover:bg-slate-50 dark:hover:bg-slate-800/60'
                        }`}
                      >
                        {isZh ? opt.labelZh : opt.labelEn}
                      </button>
                    ))}
                  </div>
                </div>

                {/* Clean Card Page (No Header) — Upgraded Tier / Admin Designated */}
                <div
                  className={`rounded-lg border p-3 space-y-2 ${
                    canEnableCleanCard
                      ? 'border-indigo-200/80 dark:border-indigo-900/60 bg-indigo-50/40 dark:bg-indigo-950/15'
                      : 'border-slate-200 dark:border-slate-800 bg-slate-50/70 dark:bg-slate-900/40'
                  }`}
                >
                  <div className="flex items-start justify-between gap-3">
                    <div className="space-y-0.5 min-w-0">
                      <div className="flex items-center gap-1.5 font-semibold text-slate-900 dark:text-white">
                        {canEnableCleanCard ? (
                          <LayoutTemplate className="w-3.5 h-3.5 text-indigo-600 dark:text-indigo-400 shrink-0" />
                        ) : (
                          <Lock className="w-3.5 h-3.5 text-amber-600 dark:text-amber-400 shrink-0" />
                        )}
                        <span>{isZh ? '纯净卡片页（去掉顶栏）' : 'Clean Card Page (No Header)'}</span>
                        <span className="text-[10px] font-mono px-1.5 py-0.5 rounded bg-amber-100/80 dark:bg-amber-950/60 text-amber-800 dark:text-amber-300">
                          {isZh ? '高级 / 管理员指定' : 'Pro+ / Admin'}
                        </span>
                      </div>
                      <p className="text-[11px] text-slate-600 dark:text-slate-400 leading-relaxed">
                        {canEnableCleanCard
                          ? isZh
                            ? '开启后，该应用的托管登录页隐藏顶部栏与多余提示，仅居中显示登录卡片，体验如同集成网站本地登录页。'
                            : 'Hides the top header bar and extra chrome on this app’s hosted login page so only the centered login card renders.'
                          : isZh
                            ? '仅限高级/升级套餐用户（Pro 及以上）或由管理员在「平台用户 / OAuth 应用」中特批授权后开启。'
                            : 'Requires an upgraded tier (Pro+) or explicit administrator authorization on your account or application.'}
                      </p>
                    </div>
                    <button
                      type="button"
                      role="switch"
                      aria-checked={effectivePreviewCleanCard}
                      aria-label={isZh ? '切换纯净卡片页模式' : 'Toggle Clean Card Page mode'}
                      disabled={!canEnableCleanCard}
                      onClick={() => patchTheme('cleanCardMode', !draftTheme.cleanCardMode)}
                      className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full transition-colors focus:outline-none focus:ring-2 focus:ring-indigo-500/40 ${
                        !canEnableCleanCard
                          ? 'bg-slate-200 dark:bg-slate-800 cursor-not-allowed opacity-60'
                          : draftTheme.cleanCardMode
                            ? 'bg-indigo-600 cursor-pointer'
                            : 'bg-slate-300 dark:bg-slate-700 cursor-pointer'
                      }`}
                    >
                      <span
                        className={`inline-block h-3.5 w-3.5 transform rounded-full bg-white shadow transition-transform ${
                          effectivePreviewCleanCard ? 'translate-x-4.5' : 'translate-x-1'
                        }`}
                      />
                    </button>
                  </div>
                </div>

                {/* OAuth IdP-Only Login Mode (Local-Login-Like Experience) — Upgraded Tier / Admin Designated */}
                <div
                  className={`rounded-lg border p-3 space-y-2 ${
                    canEnableCleanCard
                      ? 'border-sky-200/80 dark:border-sky-900/60 bg-sky-50/40 dark:bg-sky-950/15'
                      : 'border-slate-200 dark:border-slate-800 bg-slate-50/70 dark:bg-slate-900/40'
                  }`}
                >
                  <div className="flex items-start justify-between gap-3">
                    <div className="space-y-0.5 min-w-0">
                      <div className="flex items-center gap-1.5 font-semibold text-slate-900 dark:text-white flex-wrap">
                        {canEnableCleanCard ? (
                          <ShieldCheck className="w-3.5 h-3.5 text-sky-600 dark:text-sky-400 shrink-0" />
                        ) : (
                          <Lock className="w-3.5 h-3.5 text-amber-600 dark:text-amber-400 shrink-0" />
                        )}
                        <span>{isZh ? '仅 OAuth IdP 登录' : 'OAuth IdP Login Only'}</span>
                        <span className="text-[10px] font-mono px-1.5 py-0.5 rounded bg-amber-100/80 dark:bg-amber-950/60 text-amber-800 dark:text-amber-300">
                          {isZh ? '高级 / 管理员指定' : 'Pro+ / Admin'}
                        </span>
                        <span className="text-[10px] font-mono px-1.5 py-0.5 rounded bg-sky-100/80 dark:bg-sky-950/60 text-sky-800 dark:text-sky-300">
                          {isZh ? '类本地登录效果' : 'Local-Like UX'}
                        </span>
                      </div>
                      <p className="text-[11px] text-slate-600 dark:text-slate-400 leading-relaxed">
                        {canEnableCleanCard
                          ? isZh
                            ? '隐藏第三方社交登录按钮，仅保留本系统 OAuth IdP 自身认证方式。配合上方「纯净卡片页」与匹配配色，可用于实现类似本地登录的无割裂效果（详见 AI 提示词安全注意事项）。'
                            : 'Hides third-party social login buttons so only first-party wimotek/Oauth IdP methods render. Ideal for achieving a seamless local-login-like experience (see AI prompt security notes).'
                          : isZh
                            ? '仅限高级/升级套餐用户（Pro 及以上）或由管理员在「平台用户 / OAuth 应用」中特批授权后开启。'
                            : 'Requires an upgraded tier (Pro+) or explicit administrator authorization on your account or application.'}
                      </p>
                    </div>
                    <button
                      type="button"
                      role="switch"
                      aria-checked={effectivePreviewOAuthIdpOnly}
                      aria-label={isZh ? '切换仅 OAuth IdP 登录模式' : 'Toggle OAuth IdP Only login mode'}
                      disabled={!canEnableCleanCard}
                      onClick={() => {
                        if (!canEnableCleanCard) return;
                        const next = !draftTheme.oauthIdpOnly;
                        patchTheme('oauthIdpOnly', next);
                        setHandoffEntryMode(next ? 'oauth_idp_only' : 'button_trigger');
                      }}
                      className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full transition-colors focus:outline-none focus:ring-2 focus:ring-sky-500/40 ${
                        !canEnableCleanCard
                          ? 'bg-slate-200 dark:bg-slate-800 cursor-not-allowed opacity-60'
                          : draftTheme.oauthIdpOnly
                            ? 'bg-sky-600 cursor-pointer'
                            : 'bg-slate-300 dark:bg-slate-700 cursor-pointer'
                      }`}
                    >
                      <span
                        className={`inline-block h-3.5 w-3.5 transform rounded-full bg-white shadow transition-transform ${
                          effectivePreviewOAuthIdpOnly ? 'translate-x-4.5' : 'translate-x-1'
                        }`}
                      />
                    </button>
                  </div>
                </div>

                {/* Surface, Radius, Font, Social Grid */}
                <div className="grid grid-cols-2 gap-3">
                  <div>
                    <label htmlFor="theme-surface" className="block font-medium text-slate-700 dark:text-slate-300 mb-1">
                      {isZh ? '明暗表面' : 'Surface Mode'}
                    </label>
                    <select
                      id="theme-surface"
                      value={draftTheme.surfaceMode}
                      onChange={(e) => patchTheme('surfaceMode', e.target.value as LoginThemeSurface)}
                      className="w-full min-h-[36px] px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900"
                    >
                      <option value="auto">{isZh ? '跟随系统 (Auto)' : 'Auto'}</option>
                      <option value="light">{isZh ? '浅色 (Light)' : 'Light'}</option>
                      <option value="dark">{isZh ? '深色 (Dark)' : 'Dark'}</option>
                    </select>
                  </div>

                  <div>
                    <label htmlFor="theme-radius" className="block font-medium text-slate-700 dark:text-slate-300 mb-1">
                      {isZh ? '圆角风格' : 'Border Radius'}
                    </label>
                    <select
                      id="theme-radius"
                      value={draftTheme.borderRadius}
                      onChange={(e) => patchTheme('borderRadius', e.target.value as LoginThemeRadius)}
                      className="w-full min-h-[36px] px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900"
                    >
                      <option value="sharp">{isZh ? '硬朗方角 (Sharp)' : 'Sharp'}</option>
                      <option value="rounded">{isZh ? '柔和圆角 (Rounded)' : 'Rounded'}</option>
                      <option value="pill">{isZh ? '胶囊大圆角 (Pill)' : 'Pill'}</option>
                    </select>
                  </div>

                  <div>
                    <label htmlFor="theme-font" className="block font-medium text-slate-700 dark:text-slate-300 mb-1">
                      {isZh ? '字体族' : 'Typography'}
                    </label>
                    <select
                      id="theme-font"
                      value={draftTheme.fontFamily}
                      onChange={(e) => patchTheme('fontFamily', e.target.value as LoginThemeFont)}
                      className="w-full min-h-[36px] px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900"
                    >
                      <option value="sans">{isZh ? '现代无衬线 (Sans)' : 'Sans-Serif'}</option>
                      <option value="serif">{isZh ? '编辑衬线体 (Serif)' : 'Editorial Serif'}</option>
                      <option value="mono">{isZh ? '极客等宽体 (Mono)' : 'Developer Mono'}</option>
                    </select>
                  </div>

                  <div>
                    <label htmlFor="theme-social-layout" className="block font-medium text-slate-700 dark:text-slate-300 mb-1">
                      {isZh ? '社交登录按钮排列' : 'Social Buttons'}
                    </label>
                    <select
                      id="theme-social-layout"
                      value={draftTheme.socialLayout}
                      onChange={(e) => patchTheme('socialLayout', e.target.value === 'grid' ? 'grid' : 'stack')}
                      className="w-full min-h-[36px] px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900"
                    >
                      <option value="stack">{isZh ? '纵向通栏 (Stack)' : 'Full-Width Stack'}</option>
                      <option value="grid">{isZh ? '两列紧凑网格 (Grid)' : 'Compact 2-Column Grid'}</option>
                    </select>
                  </div>
                </div>

                {/* Color Pickers */}
                <div>
                  <div className="font-medium text-slate-700 dark:text-slate-300 mb-2">
                    {isZh ? '品牌配色 (HEX)' : 'Brand Palette (HEX)'}
                  </div>
                  <div className="grid grid-cols-2 gap-2.5">
                    {(
                      [
                        { key: 'primaryColor', labelZh: '品牌主色', labelEn: 'Primary' },
                        { key: 'backgroundColor', labelZh: '页面背景', labelEn: 'Page BG' },
                        { key: 'cardColor', labelZh: '卡片底色', labelEn: 'Card BG' },
                        { key: 'textColor', labelZh: '主文字色', labelEn: 'Text' },
                      ] as const
                    ).map((item) => (
                      <div key={item.key} className="space-y-1">
                        <label htmlFor={`color-${item.key}`} className="block text-[11px] text-slate-500 dark:text-slate-400">
                          {isZh ? item.labelZh : item.labelEn}
                        </label>
                        <div className="flex items-center gap-1.5">
                          <input
                            type="color"
                            aria-label={isZh ? item.labelZh : item.labelEn}
                            value={draftTheme[item.key]}
                            onChange={(e) => patchTheme(item.key, e.target.value)}
                            className="w-8 h-8 rounded border border-slate-200 dark:border-slate-700 cursor-pointer bg-transparent p-0.5 shrink-0"
                          />
                          <input
                            id={`color-${item.key}`}
                            type="text"
                            value={draftTheme[item.key]}
                            onChange={(e) => patchTheme(item.key, e.target.value)}
                            className="flex-1 min-w-0 h-8 px-2 font-mono text-xs rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900"
                          />
                        </div>
                      </div>
                    ))}
                  </div>
                </div>

                {/* Brand Copy & Logo */}
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  <div>
                    <label htmlFor="theme-brand-title" className="block font-medium text-slate-700 dark:text-slate-300 mb-1">
                      {isZh ? '品牌主标题' : 'Brand Title'}
                    </label>
                    <input
                      id="theme-brand-title"
                      type="text"
                      value={draftTheme.brandTitle}
                      onChange={(e) => patchTheme('brandTitle', e.target.value)}
                      placeholder={activeAppName}
                      className="w-full min-h-[36px] px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900"
                    />
                  </div>
                  <div>
                    <label htmlFor="theme-logo-url" className="block font-medium text-slate-700 dark:text-slate-300 mb-1">
                      {isZh ? '自定义 Logo URL' : 'Custom Logo URL'}
                    </label>
                    <input
                      id="theme-logo-url"
                      type="text"
                      value={draftTheme.logoUrl}
                      onChange={(e) => patchTheme('logoUrl', e.target.value)}
                      placeholder="https://example.com/logo.svg"
                      className="w-full min-h-[36px] px-2.5 py-1.5 font-mono text-xs rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900"
                    />
                  </div>
                  <div className="sm:col-span-2">
                    <label htmlFor="theme-brand-subtitle" className="block font-medium text-slate-700 dark:text-slate-300 mb-1">
                      {isZh ? '登录页副标题（留空跟随多语言默认）' : 'Subtitle (blank = locale default)'}
                    </label>
                    <input
                      id="theme-brand-subtitle"
                      type="text"
                      value={draftTheme.brandSubtitle}
                      onChange={(e) => patchTheme('brandSubtitle', e.target.value)}
                      placeholder={t.loginSubtitle}
                      className="w-full min-h-[36px] px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900"
                    />
                  </div>
                  {isSplitLayout && (
                    <>
                      <div className="sm:col-span-2">
                        <label htmlFor="theme-hero-title" className="block font-medium text-slate-700 dark:text-slate-300 mb-1">
                          {isZh ? '分栏侧边主标语' : 'Split Hero Headline'}
                        </label>
                        <input
                          id="theme-hero-title"
                          type="text"
                          value={draftTheme.heroTitle}
                          onChange={(e) => patchTheme('heroTitle', e.target.value)}
                          className="w-full min-h-[36px] px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900"
                        />
                      </div>
                      <div className="sm:col-span-2">
                        <label htmlFor="theme-hero-subtitle" className="block font-medium text-slate-700 dark:text-slate-300 mb-1">
                          {isZh ? '分栏侧边说明文案' : 'Split Hero Description'}
                        </label>
                        <input
                          id="theme-hero-subtitle"
                          type="text"
                          value={draftTheme.heroSubtitle}
                          onChange={(e) => patchTheme('heroSubtitle', e.target.value)}
                          className="w-full min-h-[36px] px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900"
                        />
                      </div>
                    </>
                  )}
                  <div className="sm:col-span-2">
                    <label htmlFor="theme-footer" className="block font-medium text-slate-700 dark:text-slate-300 mb-1">
                      {isZh ? '底部版权标识' : 'Footer Label'}
                    </label>
                    <input
                      id="theme-footer"
                      type="text"
                      value={draftTheme.footerText}
                      onChange={(e) => patchTheme('footerText', e.target.value)}
                      className="w-full min-h-[36px] px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900"
                    />
                  </div>
                </div>

                {/* Scoped Custom CSS */}
                <div>
                  <label htmlFor="theme-custom-css" className="block font-medium text-slate-700 dark:text-slate-300 mb-1">
                    {isZh ? '自定义 CSS（安全过滤，支持选择器微调）' : 'Scoped Custom CSS (sanitized)'}
                  </label>
                  <textarea
                    id="theme-custom-css"
                    rows={3}
                    value={draftTheme.customCss}
                    onChange={(e) => patchTheme('customCss', e.target.value)}
                    placeholder="[data-wimotek-login-card] { box-shadow: 0 20px 50px rgba(15,23,42,0.12); }"
                    className="w-full px-3 py-2 font-mono text-[11px] rounded-lg border border-slate-200 dark:border-slate-700 bg-slate-50 dark:bg-[#0B0F19] text-slate-800 dark:text-slate-200"
                  />
                </div>

                {/* Save / Reset Actions */}
                <div className="flex items-center gap-2 pt-1">
                  <button
                    type="button"
                    onClick={handleSaveThemeClick}
                    disabled={savingTheme}
                    className="flex-1 min-h-[38px] px-4 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-700 disabled:opacity-60 text-white font-medium flex items-center justify-center gap-1.5 transition-colors"
                  >
                    <Save className="w-3.5 h-3.5" />
                    <span>
                      {savingTheme
                        ? isZh
                          ? '正在保存...'
                          : 'Saving...'
                        : isZh
                          ? `保存到 ${activeClientId}`
                          : `Save Theme for ${activeClientId}`}
                    </span>
                  </button>
                  <button
                    type="button"
                    onClick={handleResetTheme}
                    className="min-h-[38px] px-3 py-2 rounded-lg border border-slate-200 dark:border-slate-700 text-slate-700 dark:text-slate-300 hover:bg-slate-50 dark:hover:bg-slate-800 flex items-center gap-1.5 transition-colors"
                  >
                    <RotateCcw className="w-3.5 h-3.5" />
                    <span>{isZh ? '重置' : 'Reset'}</span>
                  </button>
                </div>
              </div>
            )}

            {/* TAB 2: AI PROMPTS & THEME REST API */}
            {rightTab === 'ai_api' && (
              <div className="space-y-4 text-xs">
                {/* Burn-After-Use One-Time AI Handoff Link (Single-Site Theme Scope) */}
                <div className="border border-indigo-200/80 dark:border-indigo-900/70 rounded-lg overflow-hidden bg-indigo-50/30 dark:bg-indigo-950/15">
                  <div className="px-3.5 py-2.5 bg-indigo-50/70 dark:bg-[#0F172A] border-b border-indigo-200/70 dark:border-indigo-900/60 flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-1.5 font-semibold text-slate-900 dark:text-white">
                      <Flame className="w-3.5 h-3.5 text-amber-500 shrink-0" />
                      <span>
                        {isZh ? '一次性 AI 对接与样式同步链接（用后即焚）' : 'One-Time AI Handoff Link (Burn-After-Use)'}
                      </span>
                    </div>
                    <span className="text-[11px] font-mono text-indigo-700 dark:text-indigo-300">
                      {isZh ? `仅限 ${activeClientId} 样式` : `Theme-only: ${activeClientId}`}
                    </span>
                  </div>

                  <div className="p-3 space-y-2.5">
                    <p className="text-[11px] text-slate-600 dark:text-slate-400 leading-relaxed">
                      {isZh
                        ? '生成单个临时链接发给 AI：AI 读取该链接即可获取全部提示词（含 4 项后台配置、在原本地登录页增加统一登录入口、新用户绑定/注册与解绑），并直接提交当前站点登录页样式（即使该站点已上锁也可修改）；提交成功后密钥立即销毁，无法访问其他应用或用户数据。'
                        : 'Generate a single temporary link for your AI coding agent: reading it loads all prompts (4 admin settings, adding an SSO login button on the existing local login page, first-time bind/register & unlink) and lets the AI POST this site’s login theme once (even when the site is locked)—burning the key immediately on success.'}
                    </p>

                    <div className="flex flex-wrap items-center gap-2">
                      <select
                        aria-label={isZh ? '选择 AI 集成登录模式' : 'Select AI integration login mode'}
                        value={canEnableCleanCard ? handoffEntryMode : 'button_trigger'}
                        onChange={(e) => setHandoffEntryMode(e.target.value as AiLoginEntryMode)}
                        className="min-h-[34px] px-2.5 py-1 rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-[11px] text-slate-700 dark:text-slate-200"
                      >
                        <option value="button_trigger">
                          {isZh ? '标准：原本地登录页 + SSO 按钮' : 'Standard: Local Login + SSO Button'}
                        </option>
                        <option value="oauth_idp_only" disabled={!canEnableCleanCard}>
                          {isZh
                            ? canEnableCleanCard
                              ? '仅 OAuth IdP 登录（类本地登录效果）'
                              : '仅 OAuth IdP 登录（需 Pro+ / 管理员指定）'
                            : canEnableCleanCard
                              ? 'OAuth IdP Only (Local-Like Experience)'
                              : 'OAuth IdP Only (Pro+ / Admin Required)'}
                        </option>
                      </select>

                      <button
                        type="button"
                        disabled={creatingHandoff}
                        onClick={() => void handleGenerateOneTimeHandoff()}
                        className="min-h-[34px] px-3 py-1.5 rounded-md bg-indigo-600 hover:bg-indigo-700 disabled:opacity-50 text-white text-[11.5px] font-medium inline-flex items-center gap-1.5 transition-colors"
                      >
                        <Link2 className="w-3.5 h-3.5" />
                        <span>
                          {creatingHandoff
                            ? isZh
                              ? '生成中...'
                              : 'Generating...'
                            : handoffData && !handoffData.burned
                              ? isZh
                                ? '重新生成一次性链接'
                                : 'Regenerate One-Time Link'
                              : isZh
                                ? '生成用后即焚 AI 链接'
                                : 'Generate Burn-After-Use Link'}
                        </span>
                      </button>
                    </div>

                    {handoffData && handoffData.clientId === activeClientId && (
                      <div className="p-2.5 rounded-lg bg-white dark:bg-[#0B0F19] border border-slate-200 dark:border-slate-800 space-y-2">
                        <div className="flex flex-wrap items-center justify-between gap-2 text-[11px]">
                          <span
                            className={`font-medium inline-flex items-center gap-1 ${
                              handoffData.burned
                                ? 'text-slate-500 dark:text-slate-400'
                                : 'text-emerald-700 dark:text-emerald-400'
                            }`}
                          >
                            <span
                              className={`w-1.5 h-1.5 rounded-full ${
                                handoffData.burned ? 'bg-slate-400' : 'bg-emerald-500'
                              }`}
                            />
                            {handoffData.burned
                              ? isZh
                                ? '已提交样式并销毁（失效）'
                                : 'Burned (No Longer Valid)'
                              : isZh
                                ? `有效中（${handoffData.expiresInMinutes} 分钟 · 提交后即焚）`
                                : `Active (${handoffData.expiresInMinutes}m · Burns on Submit)`}
                          </span>

                          <div className="flex items-center gap-1.5">
                            {!handoffData.burned && (
                              <>
                                <button
                                  type="button"
                                  disabled={checkingHandoff}
                                  onClick={() => void handleRefreshHandoffStatus()}
                                  className="px-2 py-1 rounded border border-slate-200 dark:border-slate-700 bg-slate-50 dark:bg-slate-900 hover:bg-slate-100 dark:hover:bg-slate-800 text-[11px] text-slate-700 dark:text-slate-300 inline-flex items-center gap-1"
                                >
                                  <RefreshCw className={`w-3 h-3 ${checkingHandoff ? 'animate-spin' : ''}`} />
                                  <span>{isZh ? '刷新状态' : 'Check Status'}</span>
                                </button>
                                <button
                                  type="button"
                                  onClick={() => void handleRevokeHandoff()}
                                  className="px-2 py-1 rounded border border-red-200 dark:border-red-900/60 bg-red-50/70 dark:bg-red-950/30 hover:bg-red-100 dark:hover:bg-red-900/40 text-[11px] text-red-700 dark:text-red-400 inline-flex items-center gap-1"
                                >
                                  <Trash2 className="w-3 h-3" />
                                  <span>{isZh ? '立即销毁' : 'Burn Now'}</span>
                                </button>
                              </>
                            )}
                          </div>
                        </div>

                        <div className="flex items-center gap-1.5">
                          <input
                            type="text"
                            readOnly
                            value={handoffData.handoffUrl}
                            className="flex-1 min-w-0 px-2.5 py-1.5 rounded-md border border-slate-200 dark:border-slate-700 bg-slate-50 dark:bg-slate-900 font-mono text-[11px] text-slate-800 dark:text-slate-200"
                          />
                          <button
                            type="button"
                            disabled={handoffData.burned}
                            onClick={() => handleCopy('handoff_url', handoffData.handoffUrl)}
                            className="px-2.5 py-1.5 rounded-md border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 hover:bg-slate-50 dark:hover:bg-slate-800 disabled:opacity-50 text-[11px] font-medium inline-flex items-center gap-1 shrink-0"
                          >
                            {copiedId === 'handoff_url' ? (
                              <Check className="w-3 h-3 text-emerald-600" />
                            ) : (
                              <Copy className="w-3 h-3" />
                            )}
                            <span>{copiedId === 'handoff_url' ? (isZh ? '已复制' : 'Copied') : isZh ? '复制链接' : 'Copy URL'}</span>
                          </button>
                        </div>

                        {!handoffData.burned && (
                          <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5">
                            <span className="text-[11px] text-slate-500 dark:text-slate-400">
                              {isZh
                                ? '把下方一句话指令直接粘贴给 AI 即可自动读取全部提示词并提交样式：'
                                : 'Paste this one-line instruction to your AI agent to fetch all prompts and submit the theme:'}
                            </span>
                            <button
                              type="button"
                              onClick={() => handleCopy('handoff_instruction', handoffData.aiInstruction)}
                              className="px-2.5 py-1 rounded-md bg-slate-900 dark:bg-slate-100 hover:bg-slate-800 dark:hover:bg-slate-200 text-white dark:text-slate-900 text-[11px] font-medium inline-flex items-center gap-1 shrink-0"
                            >
                              {copiedId === 'handoff_instruction' ? (
                                <Check className="w-3 h-3" />
                              ) : (
                                <Sparkles className="w-3 h-3" />
                              )}
                              <span>
                                {copiedId === 'handoff_instruction'
                                  ? isZh
                                    ? '已复制 AI 指令'
                                    : 'Copied Instruction'
                                  : isZh
                                    ? '复制发给 AI 的一句话指令'
                                    : 'Copy AI Instruction'}
                              </span>
                            </button>
                          </div>
                        )}
                      </div>
                    )}
                  </div>
                </div>

                {/* Prompt 1: AI Auto Style Matching */}
                <CollapsibleCodeBlock
                  locale={locale}
                  variant="card"
                  title={isZh ? '提示词 1：让 AI 按业务站风格自动改样式' : 'Prompt 1: AI Auto Style & Layout Sync'}
                  language="markdown"
                  wrap
                  maxHeightClass="max-h-64 overflow-y-auto"
                  code={aiThemePrompt}
                  actions={
                    <button
                      type="button"
                      onClick={() => handleCopy('prompt_theme', aiThemePrompt)}
                      className="px-2.5 py-1 rounded-md bg-indigo-600 hover:bg-indigo-700 text-white text-[11px] font-medium flex items-center gap-1 shrink-0"
                    >
                      {copiedId === 'prompt_theme' ? <Check className="w-3 h-3" /> : <Copy className="w-3 h-3" />}
                      <span>{copiedId === 'prompt_theme' ? (isZh ? '已复制' : 'Copied') : isZh ? '复制提示词' : 'Copy Prompt'}</span>
                    </button>
                  }
                />

                {/* Prompt 2: AI OIDC Integration */}
                <CollapsibleCodeBlock
                  locale={locale}
                  variant="card"
                  title={isZh ? '提示词 2：让 AI 一键集成 OIDC 登录开发' : 'Prompt 2: AI Full OIDC Integration'}
                  language="markdown"
                  wrap
                  maxHeightClass="max-h-64 overflow-y-auto"
                  code={aiIntegrationPrompt}
                  actions={
                    <button
                      type="button"
                      onClick={() => handleCopy('prompt_oidc', aiIntegrationPrompt)}
                      className="px-2.5 py-1 rounded-md bg-slate-900 dark:bg-slate-100 text-white dark:text-slate-900 text-[11px] font-medium flex items-center gap-1 shrink-0"
                    >
                      {copiedId === 'prompt_oidc' ? <Check className="w-3 h-3" /> : <Copy className="w-3 h-3" />}
                      <span>{copiedId === 'prompt_oidc' ? (isZh ? '已复制' : 'Copied') : isZh ? '复制提示词' : 'Copy Prompt'}</span>
                    </button>
                  }
                />

                {/* Prompt 3: OAuth IdP Only (Local-Login-Like Experience + Security Precautions) */}
                <div className="space-y-2">
                  <div className="rounded-lg border border-sky-200/80 dark:border-sky-900/60 bg-sky-50/40 dark:bg-sky-950/15 p-3 space-y-1.5 text-[11px] text-slate-700 dark:text-slate-300">
                    <div className="font-semibold text-sky-900 dark:text-sky-300 flex items-center gap-1.5">
                      <ShieldCheck className="w-3.5 h-3.5 shrink-0" />
                      <span>
                        {isZh
                          ? '「仅 OAuth IdP 登录」用于类似本地登录效果的 3 项核心注意事项'
                          : '3 Mandatory Precautions for Local-Login-Like OAuth IdP-Only Mode'}
                      </span>
                    </div>
                    <ul className="list-disc pl-4 space-y-1 text-slate-600 dark:text-slate-400 leading-relaxed">
                      <li>
                        {isZh
                          ? '交接票据严格单次使用并在 90 秒后自动失效，前端兑换后立即通过 history.replaceState 从地址栏清除。'
                          : 'Handoff tickets are strictly single-use, expire in 90 seconds, and must be stripped from the URL immediately after redemption.'}
                      </li>
                      <li>
                        {isZh
                          ? '跨窗口回传严格校验可信来源（event.origin），会话令牌仅存内存与受保护 Cookie，严禁写入 localStorage / sessionStorage。'
                          : 'Cross-window postMessage strictly validates trusted origins; session tokens live only in memory and HttpOnly cookies (never localStorage/sessionStorage).'}
                      </li>
                      <li>
                        {isZh
                          ? '所有认证与回调接口强制禁用代理及浏览器缓存（Cache-Control: no-store, no-cache, must-revalidate, private），防止未登录状态被缓存复用。'
                          : 'All auth and callback endpoints enforce no-store anti-caching headers across proxies and browsers to prevent stale unauthenticated states.'}
                      </li>
                    </ul>
                  </div>

                  <CollapsibleCodeBlock
                    locale={locale}
                    variant="card"
                    title={
                      isZh
                        ? '提示词 3：仅 OAuth IdP 登录（类本地登录效果与安全注意事项）'
                        : 'Prompt 3: OAuth IdP-Only (Local-Like Experience & Security Spec)'
                    }
                    language="markdown"
                    wrap
                    maxHeightClass="max-h-64 overflow-y-auto"
                    code={aiOAuthIdpOnlyPrompt}
                    actions={
                      <button
                        type="button"
                        onClick={() => handleCopy('prompt_idp_only', aiOAuthIdpOnlyPrompt)}
                        className="px-2.5 py-1 rounded-md bg-sky-600 hover:bg-sky-700 text-white text-[11px] font-medium flex items-center gap-1 shrink-0"
                      >
                        {copiedId === 'prompt_idp_only' ? <Check className="w-3 h-3" /> : <Copy className="w-3 h-3" />}
                        <span>{copiedId === 'prompt_idp_only' ? (isZh ? '已复制' : 'Copied') : isZh ? '复制提示词' : 'Copy Prompt'}</span>
                      </button>
                    }
                  />
                </div>
              </div>
            )}

            {/* TAB 3: LIVE OIDC TRACE */}
            {rightTab === 'trace' && (
              <div className="space-y-4">
                <div className="flex items-center justify-between gap-3 pb-3 border-b border-slate-100 dark:border-slate-800">
                  <h2 className="text-sm font-semibold text-slate-900 dark:text-white">
                    {t.oidcTraceTitle}
                  </h2>
                  {latestTrace && (
                    <span className="text-xs font-mono tabular-nums text-emerald-700 dark:text-emerald-400 flex items-center gap-1">
                      <CheckCircle2 className="w-3.5 h-3.5" />
                      RS256 Verified · {latestTrace.elapsedMs}ms
                    </span>
                  )}
                </div>

                {!latestTrace ? (
                  <div className="py-12 text-center space-y-2">
                    <ShieldCheck className="w-8 h-8 mx-auto text-slate-300 dark:text-slate-700" />
                    <p className="text-sm text-slate-600 dark:text-slate-400">
                      {isZh
                        ? '在左侧登录卡片中触发任意认证方式，即可查看实时 OIDC 授权码 + PKCE (S256) 签发链路追踪。'
                        : 'Trigger any authentication method in the hosted login card on the left to execute and inspect a live OIDC Authorization Code + PKCE (S256) flow.'}
                    </p>
                  </div>
                ) : (
                  <div className="space-y-4 text-xs">
                    <dl className="divide-y divide-slate-100 dark:divide-slate-800">
                      <div className="py-2 flex justify-between gap-4">
                        <dt className="text-slate-500 dark:text-slate-400">Upstream Provider</dt>
                        <dd className="font-medium text-slate-900 dark:text-slate-100">{latestTrace.provider}</dd>
                      </div>
                      {latestTrace.authMethod && (
                        <div className="py-2 flex justify-between gap-4">
                          <dt className="text-slate-500 dark:text-slate-400">Auth Method</dt>
                          <dd className="font-mono text-slate-800 dark:text-slate-200">{latestTrace.authMethod}</dd>
                        </div>
                      )}
                      {latestTrace.jitAction && (
                        <div className="py-2 flex justify-between gap-4">
                          <dt className="text-slate-500 dark:text-slate-400">Identity Linking (JIT)</dt>
                          <dd className="font-mono text-emerald-700 dark:text-emerald-400">{latestTrace.jitAction}</dd>
                        </div>
                      )}
                      <div className="py-2 flex justify-between gap-4">
                        <dt className="text-slate-500 dark:text-slate-400">Client ID</dt>
                        <dd className="font-mono text-slate-800 dark:text-slate-200">{latestTrace.clientId}</dd>
                      </div>
                      <div className="py-2 flex justify-between gap-4">
                        <dt className="text-slate-500 dark:text-slate-400">Cache Backend Used</dt>
                        <dd className="font-mono text-indigo-600 dark:text-indigo-400">{latestTrace.cacheBackendUsed}</dd>
                      </div>
                      <div className="py-2 flex justify-between gap-4">
                        <dt className="text-slate-500 dark:text-slate-400">PKCE S256 Challenge</dt>
                        <dd className="font-mono text-slate-700 dark:text-slate-300 truncate max-w-[220px]">
                          {latestTrace.codeChallenge}
                        </dd>
                      </div>
                      <div className="py-2 flex justify-between gap-4">
                        <dt className="text-slate-500 dark:text-slate-400">Authorization Code</dt>
                        <dd className="font-mono text-slate-700 dark:text-slate-300 truncate max-w-[220px]">
                          {latestTrace.authorizationCode}
                        </dd>
                      </div>
                    </dl>

                    <CollapsibleCodeBlock
                      locale={locale}
                      title={`Decoded ID Token Payload (RS256 Verified: ${String(latestTrace.decodedIdToken.signatureVerified)})`}
                      language="json"
                      code={JSON.stringify(latestTrace.decodedIdToken.payload, null, 2)}
                    />

                    <CollapsibleCodeBlock
                      locale={locale}
                      title="GET /oauth/userinfo Response"
                      language="json"
                      code={JSON.stringify(latestTrace.userInfo, null, 2)}
                    />
                  </div>
                )}
              </div>
            )}
          </div>
        </section>
      </div>

      {jsonModalOpen && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-slate-950/60 backdrop-blur-xs"
          onClick={() => setJsonModalOpen(false)}
        >
          <div
            className="w-full max-w-2xl max-h-[88vh] flex flex-col rounded-2xl bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 shadow-2xl overflow-hidden"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="px-5 py-4 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between gap-3">
              <div className="flex items-center gap-2">
                <FileJson className="w-4 h-4 text-indigo-600 dark:text-indigo-400" />
                <div>
                  <h3 className="text-sm font-semibold text-slate-900 dark:text-white">
                    {isZh ? '导入 / 导出登录页主题 JSON' : 'Import / Export Hosted Login Theme JSON'}
                  </h3>
                  <p className="text-[11px] text-slate-500 dark:text-slate-400">
                    {isZh
                      ? `目标应用：${activeAppName} (${activeClientId}) · 支持纯 JSON、AI 输出的 Markdown 代码块或 curl 片段`
                      : `Target: ${activeAppName} (${activeClientId}) · Supports plain JSON, AI Markdown blocks, or curl snippets`}
                  </p>
                </div>
              </div>
              <button
                type="button"
                onClick={() => setJsonModalOpen(false)}
                className="p-1.5 rounded-lg text-slate-500 hover:bg-slate-100 dark:hover:bg-slate-800"
                aria-label="Close"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            <div className="p-5 overflow-y-auto space-y-4 text-xs">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2 flex-wrap">
                  <input
                    ref={jsonFileInputRef}
                    type="file"
                    accept=".json,application/json,text/plain"
                    onChange={handleJsonFileSelected}
                    className="hidden"
                  />
                  <button
                    type="button"
                    onClick={() => jsonFileInputRef.current?.click()}
                    className="min-h-[34px] px-3 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 hover:bg-slate-50 dark:hover:bg-slate-800 text-slate-700 dark:text-slate-200 font-medium inline-flex items-center gap-1.5"
                  >
                    <Upload className="w-3.5 h-3.5" />
                    <span>{isZh ? '选择 .json 文件' : 'Upload .json File'}</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      setJsonInputText(JSON.stringify(draftTheme, null, 2));
                      setJsonImportError(null);
                    }}
                    className="min-h-[34px] px-3 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 hover:bg-slate-50 dark:hover:bg-slate-800 text-slate-700 dark:text-slate-200 font-medium"
                  >
                    {isZh ? '载入当前主题 JSON' : 'Load Current Theme'}
                  </button>
                </div>

                <div className="flex items-center gap-1.5">
                  <button
                    type="button"
                    onClick={() => handleCopy('export_theme_json', JSON.stringify(draftTheme, null, 2))}
                    className="min-h-[34px] px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 hover:bg-slate-50 dark:hover:bg-slate-800 text-slate-700 dark:text-slate-200 inline-flex items-center gap-1"
                  >
                    {copiedId === 'export_theme_json' ? <Check className="w-3.5 h-3.5 text-emerald-600" /> : <Copy className="w-3.5 h-3.5" />}
                    <span>{copiedId === 'export_theme_json' ? (isZh ? '已复制' : 'Copied') : isZh ? '复制当前 JSON' : 'Copy Current'}</span>
                  </button>
                  <button
                    type="button"
                    onClick={handleDownloadCurrentThemeJson}
                    className="min-h-[34px] px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 hover:bg-slate-50 dark:hover:bg-slate-800 text-slate-700 dark:text-slate-200 inline-flex items-center gap-1"
                  >
                    <Download className="w-3.5 h-3.5" />
                    <span>{isZh ? '导出 .json' : 'Export .json'}</span>
                  </button>
                </div>
              </div>

              <textarea
                rows={11}
                value={jsonInputText}
                onChange={(e) => {
                  setJsonInputText(e.target.value);
                  setJsonImportError(null);
                }}
                placeholder={
                  isZh
                    ? '在此粘贴 AI 生成的主题 JSON、```json``` 代码块或 curl -d 命令内容...\n{\n  "layout": "split_left",\n  "primaryColor": "#059669",\n  "brandTitle": "My App"\n}'
                    : 'Paste theme JSON, an AI ```json``` block, or a curl -d snippet here...\n{\n  "layout": "split_left",\n  "primaryColor": "#059669",\n  "brandTitle": "My App"\n}'
                }
                className="w-full p-3 rounded-xl border border-slate-200 dark:border-slate-700 bg-slate-50 dark:bg-[#0B0F19] font-mono text-[11.5px] text-slate-800 dark:text-slate-200 leading-relaxed focus:outline-none focus:ring-2 focus:ring-indigo-500/40"
              />

              {parsedJsonPreview && parsedJsonPreview.ok && (
                <div className="p-3 rounded-xl bg-emerald-50/70 dark:bg-emerald-950/25 border border-emerald-200 dark:border-emerald-800/70 flex flex-wrap items-center justify-between gap-2 text-[11.5px]">
                  <div className="flex items-center gap-2 text-emerald-800 dark:text-emerald-300">
                    <CheckCircle2 className="w-4 h-4 text-emerald-600 dark:text-emerald-400 shrink-0" />
                    <span>
                      {isZh
                        ? `解析成功：识别到 ${parsedJsonPreview.matchedKeys.length} 个字段（布局 ${parsedJsonPreview.theme.layout} · 表面 ${parsedJsonPreview.theme.surfaceMode} · 字体 ${parsedJsonPreview.theme.fontFamily}）`
                        : `Valid JSON: ${parsedJsonPreview.matchedKeys.length} fields detected (${parsedJsonPreview.theme.layout} · ${parsedJsonPreview.theme.surfaceMode} · ${parsedJsonPreview.theme.fontFamily})`}
                    </span>
                  </div>
                  <div className="flex items-center gap-1.5">
                    {[
                      parsedJsonPreview.theme.primaryColor,
                      parsedJsonPreview.theme.backgroundColor,
                      parsedJsonPreview.theme.cardColor,
                    ].map((hex, i) => (
                      <span
                        key={`${hex}-${i}`}
                        title={hex}
                        className="w-4 h-4 rounded-full border border-slate-300 dark:border-slate-700 inline-block"
                        style={{ backgroundColor: hex }}
                      />
                    ))}
                  </div>
                </div>
              )}

              {(jsonImportError || (parsedJsonPreview && !parsedJsonPreview.ok)) && (
                <div className="p-3 rounded-xl bg-red-50 dark:bg-red-950/30 border border-red-200 dark:border-red-900/60 flex items-start gap-2 text-red-700 dark:text-red-400">
                  <AlertCircle className="w-4 h-4 shrink-0 mt-0.5" />
                  <span>{jsonImportError || (parsedJsonPreview && !parsedJsonPreview.ok ? parsedJsonPreview.error : '')}</span>
                </div>
              )}
            </div>

            <div className="px-5 py-3.5 border-t border-slate-200 dark:border-slate-800 bg-slate-50/70 dark:bg-[#0D1321] flex flex-wrap items-center justify-end gap-2 text-xs">
              <button
                type="button"
                onClick={() => setJsonModalOpen(false)}
                className="min-h-[36px] px-3.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-700 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800"
              >
                {isZh ? '取消' : 'Cancel'}
              </button>
              <button
                type="button"
                disabled={!jsonInputText.trim() || importingSave}
                onClick={() => handleApplyImportedJson(false)}
                className="min-h-[36px] px-3.5 py-1.5 rounded-lg border border-indigo-300 dark:border-indigo-700 bg-indigo-50 dark:bg-indigo-950/40 text-indigo-700 dark:text-indigo-300 hover:bg-indigo-100 dark:hover:bg-indigo-900/40 disabled:opacity-50 font-medium"
              >
                {isZh ? '应用到实时预览' : 'Apply to Preview'}
              </button>
              <button
                type="button"
                disabled={!jsonInputText.trim() || importingSave}
                onClick={() => handleApplyImportedJson(true)}
                className="min-h-[36px] px-4 py-1.5 rounded-lg bg-indigo-600 hover:bg-indigo-700 disabled:opacity-50 text-white font-medium inline-flex items-center gap-1.5"
              >
                <Save className="w-3.5 h-3.5" />
                <span>
                  {importingSave
                    ? isZh
                      ? '正在保存...'
                      : 'Saving...'
                    : isZh
                      ? `导入并保存到 ${activeClientId}`
                      : `Import & Save to ${activeClientId}`}
                </span>
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
