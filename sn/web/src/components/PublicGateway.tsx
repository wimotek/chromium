import React, { useEffect, useState } from 'react';
import { Globe, KeyRound, Moon, QrCode, Search, ShieldCheck, Sun } from 'lucide-react';
import type { Language, ThemeMode, UserAccount, VerifyResponse } from '../core/types';
import { useT } from '../i18n/translations';
import { apiFetch, setAuthToken } from '../lib/api';
import { useToast } from './ToastProvider';
import { VerifyResultCard } from './VerifyResultCard';

interface PublicGatewayProps {
  lang: Language;
  setLang: (l: Language) => void;
  theme: ThemeMode;
  setTheme: (t: ThemeMode) => void;
  allowRegistration: boolean;
  wimotekEnabled: boolean;
  initialVerifyCode?: string;
  demoSamples: {
    freshGenuine: string | null;
    repeatRisk: string | null;
    unactivated: string | null;
    revoked: string | null;
    forgedExample: string;
  };
  onAuthenticated: (user: UserAccount) => void;
}

export function PublicGateway({
  lang,
  setLang,
  theme,
  setTheme,
  allowRegistration,
  wimotekEnabled,
  initialVerifyCode,
  demoSamples,
  onAuthenticated,
}: PublicGatewayProps) {
  const t = useT(lang);
  const toast = useToast();

  // Public scan state
  const [codeInput, setCodeInput] = useState(initialVerifyCode || '');
  const [verifying, setVerifying] = useState(false);
  const [verifyResult, setVerifyResult] = useState<VerifyResponse | null>(null);
  const [verifyError, setVerifyError] = useState<string | null>(null);

  // Auth form state
  const [authMode, setAuthMode] = useState<'login' | 'register'>('login');
  const [username, setUsername] = useState('');
  const [email, setEmail] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [password, setPassword] = useState('');
  const [authError, setAuthError] = useState<string | null>(null);
  const [authLoading, setAuthLoading] = useState(false);

  const runVerify = async (raw: string) => {
    const trimmed = raw.trim();
    if (!trimmed) {
      setVerifyError(lang === 'zh-CN' ? '请输入防伪码或 GS1 Digital Link' : 'Please enter a serial code');
      return;
    }
    setVerifyError(null);
    setVerifying(true);
    try {
      const res = await apiFetch<VerifyResponse>('/api/verify', {
        method: 'POST',
        body: { code: trimmed },
      });
      setVerifyResult(res);
    } catch (err: any) {
      setVerifyError(err.message || 'Verification request failed');
    } finally {
      setVerifying(false);
    }
  };

  useEffect(() => {
    if (initialVerifyCode) {
      setCodeInput(initialVerifyCode);
      void runVerify(initialVerifyCode);
    }
  }, [initialVerifyCode]);

  const handleAuthSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setAuthError(null);
    setAuthLoading(true);
    try {
      if (authMode === 'login') {
        const res = await apiFetch<{ token: string; user: UserAccount }>('/api/auth/login', {
          method: 'POST',
          body: { username, password },
        });
        setAuthToken(res.token);
        onAuthenticated(res.user);
        toast.success(`${t('signInBtn')} · ${res.user.displayName}`);
      } else {
        const res = await apiFetch<{ token: string; user: UserAccount }>('/api/auth/register', {
          method: 'POST',
          body: { username, email, displayName, password },
        });
        setAuthToken(res.token);
        onAuthenticated(res.user);
        toast.success(lang === 'zh-CN' ? '账号注册并登录成功' : 'Account registered');
      }
    } catch (err: any) {
      setAuthError(err.message || 'Authentication failed');
    } finally {
      setAuthLoading(false);
    }
  };

  const handleWimotekLogin = async () => {
    setAuthError(null);
    setAuthLoading(true);
    try {
      const res = await apiFetch<{ token: string; user: UserAccount }>('/api/auth/wimotek/login', {
        method: 'POST',
      });
      setAuthToken(res.token);
      onAuthenticated(res.user);
      toast.success(`Wimotek OAuth · ${res.user.displayName}`);
    } catch (err: any) {
      setAuthError(err.message || 'Wimotek OAuth sign-in failed');
    } finally {
      setAuthLoading(false);
    }
  };

  const sampleButtons = [
    { label: t('sampleFresh'), code: demoSamples.freshGenuine },
    { label: t('sampleRisk'), code: demoSamples.repeatRisk },
    { label: t('sampleUnactivated'), code: demoSamples.unactivated },
    { label: t('sampleRevoked'), code: demoSamples.revoked },
    { label: t('sampleForged'), code: demoSamples.forgedExample },
  ].filter((item): item is { label: string; code: string } => Boolean(item.code));

  return (
    <div className="min-h-screen bg-slate-50 dark:bg-slate-950">
      {/* Clean Top Bar */}
      <header className="border-b border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900">
        <div className="mx-auto flex max-w-[1440px] items-center justify-between gap-6 px-4 py-3.5 sm:px-6">
          <div className="flex items-center gap-2.5 whitespace-nowrap shrink-0">
            <ShieldCheck className="h-5 w-5 text-blue-700 dark:text-blue-400" />
            <span className="font-display text-base font-bold tracking-tight text-slate-900 dark:text-slate-100">
              {t('appTitle')}
            </span>
          </div>

          <div className="flex items-center gap-2 shrink-0">
            <div className="flex items-center rounded-lg border border-slate-200 bg-slate-50 p-0.5 dark:border-slate-700 dark:bg-slate-800">
              <Globe className="mx-2 h-3.5 w-3.5 text-slate-400" aria-hidden="true" />
              {(['zh-CN', 'en-US', 'ja-JP'] as Language[]).map((l) => (
                <button
                  key={l}
                  type="button"
                  onClick={() => setLang(l)}
                  className={`rounded-md px-2 py-1 text-xs font-medium transition-colors whitespace-nowrap ${
                    lang === l
                      ? 'bg-white text-slate-900 shadow-xs dark:bg-slate-700 dark:text-white'
                      : 'text-slate-600 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-200'
                  }`}
                >
                  {l === 'zh-CN' ? '中文' : l === 'en-US' ? 'EN' : '日本語'}
                </button>
              ))}
            </div>

            <button
              type="button"
              aria-label={theme === 'dark' ? t('themeLight') : t('themeDark')}
              onClick={() => setTheme(theme === 'dark' ? 'light' : 'dark')}
              className="inline-flex h-8 w-8 items-center justify-center rounded-lg border border-slate-200 bg-white text-slate-600 transition-colors hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300 dark:hover:bg-slate-700"
            >
              {theme === 'dark' ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
            </button>
          </div>
        </div>
      </header>

      {/* Main Split Workspace */}
      <main className="mx-auto grid max-w-[1440px] grid-cols-1 gap-8 px-4 py-8 sm:px-6 lg:grid-cols-12 lg:py-12">
        {/* Left 7 cols: Public Consumer Anti-Counterfeit Verification */}
        <section className="lg:col-span-7 space-y-6">
          <div>
            <p className="text-xs font-medium text-blue-700 dark:text-blue-400">
              GS1 Digital Link · OpenEPCIS 2.0 · Crockford Base32 Checksum
            </p>
            <h1 className="mt-2 text-2xl font-bold tracking-tight text-slate-900 dark:text-slate-100 sm:text-3xl">
              {t('publicVerifyTitle')}
            </h1>
            <p className="mt-2 max-w-2xl text-sm leading-relaxed text-slate-600 dark:text-slate-400">
              {t('publicVerifyDesc')}
            </p>
          </div>

          <div className="rounded-xl border border-slate-200 bg-white p-6 dark:border-slate-800 dark:bg-slate-900">
            <form
              onSubmit={(e) => {
                e.preventDefault();
                void runVerify(codeInput);
              }}
              className="space-y-4"
            >
              <div>
                <label
                  htmlFor="public-sn-input"
                  className="mb-1.5 block text-sm font-medium text-slate-700 dark:text-slate-300"
                >
                  {lang === 'zh-CN' ? '防伪码 / GS1 Digital Link URI' : 'Serial Code / GS1 Digital Link URI'}
                </label>
                <div className="flex flex-col gap-3 sm:flex-row sm:items-center">
                  <input
                    id="public-sn-input"
                    type="text"
                    value={codeInput}
                    onChange={(e) => setCodeInput(e.target.value)}
                    placeholder={t('codeInputPlaceholder')}
                    className="ergo-input rounded-lg border border-slate-300 bg-white px-3.5 py-2.5 font-mono text-sm text-slate-900 placeholder:font-sans placeholder:text-slate-400 focus:border-blue-600 focus:outline-none focus:ring-2 focus:ring-blue-600/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                  />
                  <button
                    type="submit"
                    disabled={verifying}
                    className="inline-flex items-center justify-center gap-2 rounded-lg bg-blue-700 px-5 py-2.5 text-sm font-medium text-white transition-colors hover:bg-blue-800 disabled:opacity-50 whitespace-nowrap shrink-0 dark:bg-blue-600 dark:hover:bg-blue-500"
                  >
                    <Search className="h-4 w-4" />
                    {verifying ? t('loading') : t('verifyNow')}
                  </button>
                </div>
                {verifyError && (
                  <p className="mt-2 text-xs text-rose-600 dark:text-rose-400">{verifyError}</p>
                )}
              </div>

              {/* Interactive test sample buttons */}
              <div className="pt-1">
                <div className="mb-2 text-xs text-slate-500 dark:text-slate-400">{t('quickSamples')}:</div>
                <div className="flex flex-wrap gap-2">
                  {sampleButtons.map((btn) => (
                    <button
                      key={btn.label}
                      type="button"
                      onClick={() => {
                        setCodeInput(btn.code);
                        void runVerify(btn.code);
                      }}
                      className="rounded-md border border-slate-200 bg-slate-50 px-2.5 py-1.5 text-xs font-medium text-slate-700 transition-colors hover:border-blue-300 hover:bg-blue-50 hover:text-blue-700 whitespace-nowrap dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300 dark:hover:border-blue-700 dark:hover:bg-blue-950/40 dark:hover:text-blue-300"
                    >
                      {btn.label}
                    </button>
                  ))}
                </div>
              </div>
            </form>
          </div>

          {verifyResult ? (
            <VerifyResultCard result={verifyResult} lang={lang} />
          ) : (
            <div className="grid grid-cols-1 gap-4 border-t border-slate-200 pt-6 sm:grid-cols-3 dark:border-slate-800">
              <div>
                <div className="text-sm font-semibold text-slate-900 dark:text-slate-100">
                  {lang === 'zh-CN' ? '01. O(1) 校验位即时防伪' : '01. O(1) Check-Digit Gate'}
                </div>
                <p className="mt-1 text-xs leading-relaxed text-slate-600 dark:text-slate-400">
                  {lang === 'zh-CN'
                    ? '采用 CSPRNG + HMAC-SHA256 与 Crockford Base32 不可推算编码，伪造码无需查库直接拦截。'
                    : 'Unpredictable CSPRNG + HMAC-SHA256 Crockford Base32 codes block forged probes before DB lookup.'}
                </p>
              </div>
              <div>
                <div className="text-sm font-semibold text-slate-900 dark:text-slate-100">
                  {lang === 'zh-CN' ? '02. 智能地域与设备风控' : '02. GeoIP & Device Risk'}
                </div>
                <p className="mt-1 text-xs leading-relaxed text-slate-600 dark:text-slate-400">
                  {lang === 'zh-CN'
                    ? '同码出现 2 个以上地域或 4 台以上设备自动触发高危预警，单 IP 限流 30 次 / 60 秒。'
                    : 'Automatically flags >= 2 regions or >= 4 distinct devices, with 30 req / 60s IP rate limiting.'}
                </p>
              </div>
              <div>
                <div className="text-sm font-semibold text-slate-900 dark:text-slate-100">
                  {lang === 'zh-CN' ? '03. OpenEPCIS & MCP 对接' : '03. OpenEPCIS & MCP Ready'}
                </div>
                <p className="mt-1 text-xs leading-relaxed text-slate-600 dark:text-slate-400">
                  {lang === 'zh-CN'
                    ? '原生兼容 GS1 Digital Link 解析、企业 ERP REST/Webhook 与 AI Agent MCP 协议。'
                    : 'Built-in GS1 Digital Link resolver, HMAC Webhooks, ERP REST API, and MCP JSON-RPC 2.0.'}
                </p>
              </div>
            </div>
          )}
        </section>

        {/* Right 5 cols: Enterprise Console Sign-In */}
        <section className="lg:col-span-5">
          <div className="rounded-xl border border-slate-200 bg-white p-6 dark:border-slate-800 dark:bg-slate-900 sm:p-8">
            <div className="mb-6 flex items-center justify-between">
              <h2 className="text-lg font-semibold text-slate-900 dark:text-slate-100">
                {authMode === 'login' ? t('signInTitle') : t('registerTitle')}
              </h2>
              <QrCode className="h-5 w-5 text-slate-400" aria-hidden="true" />
            </div>

            {authError && (
              <div className="mb-4 rounded-lg border border-rose-200 bg-rose-50 px-3.5 py-2.5 text-xs text-rose-700 dark:border-rose-900 dark:bg-rose-950/40 dark:text-rose-300">
                {authError}
              </div>
            )}

            <form onSubmit={handleAuthSubmit} className="space-y-4">
              <div className="space-y-1.5">
                <label htmlFor="auth-username" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                  {t('username')}
                </label>
                <input
                  id="auth-username"
                  type="text"
                  required
                  autoComplete="username"
                  value={username}
                  onChange={(e) => setUsername(e.target.value)}
                  className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm text-slate-900 focus:border-blue-600 focus:outline-none focus:ring-2 focus:ring-blue-600/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                />
              </div>

              {authMode === 'register' && (
                <>
                  <div className="space-y-1.5">
                    <label htmlFor="auth-email" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                      {t('email')}
                    </label>
                    <input
                      id="auth-email"
                      type="email"
                      required
                      value={email}
                      onChange={(e) => setEmail(e.target.value)}
                      className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                    />
                  </div>
                  <div className="space-y-1.5">
                    <label htmlFor="auth-display" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                      {t('displayName')}
                    </label>
                    <input
                      id="auth-display"
                      type="text"
                      value={displayName}
                      onChange={(e) => setDisplayName(e.target.value)}
                      className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                    />
                  </div>
                </>
              )}

              <div className="space-y-1.5">
                <label htmlFor="auth-password" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                  {t('password')}
                </label>
                <input
                  id="auth-password"
                  type="password"
                  required
                  autoComplete={authMode === 'login' ? 'current-password' : 'new-password'}
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm text-slate-900 focus:border-blue-600 focus:outline-none focus:ring-2 focus:ring-blue-600/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                />
              </div>

              <div className="pt-1">
                <button
                  type="submit"
                  disabled={authLoading}
                  className="ergo-input inline-flex items-center justify-center rounded-lg bg-slate-900 px-4 py-2.5 text-sm font-medium text-white transition-colors hover:bg-slate-800 disabled:opacity-50 dark:bg-blue-600 dark:hover:bg-blue-500"
                >
                  {authLoading ? t('loading') : authMode === 'login' ? t('signInBtn') : t('registerBtn')}
                </button>
              </div>
            </form>

            {wimotekEnabled && (
              <div className="mt-5 border-t border-slate-200 pt-5 dark:border-slate-800">
                <button
                  type="button"
                  disabled={authLoading}
                  onClick={handleWimotekLogin}
                  className="ergo-input inline-flex items-center justify-center gap-2 rounded-lg border border-slate-300 bg-white px-4 py-2.5 text-sm font-medium text-slate-800 transition-colors hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-100 dark:hover:bg-slate-700"
                >
                  <KeyRound className="h-4 w-4 text-blue-600 dark:text-blue-400" />
                  <span>{t('wimotekLoginBtn')}</span>
                </button>
              </div>
            )}

            <div className="mt-5 border-t border-slate-100 pt-4 text-xs text-slate-500 dark:border-slate-800 dark:text-slate-400">
              {allowRegistration ? (
                <button
                  type="button"
                  onClick={() => {
                    setAuthError(null);
                    setAuthMode(authMode === 'login' ? 'register' : 'login');
                  }}
                  className="font-medium text-blue-700 hover:underline dark:text-blue-400"
                >
                  {authMode === 'login' ? t('switchToRegister') : t('switchToLogin')}
                </button>
              ) : (
                <p>{t('registrationDisabledHint')}</p>
              )}
            </div>
          </div>
        </section>
      </main>
    </div>
  );
}
