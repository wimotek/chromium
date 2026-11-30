import React, { useEffect, useState } from 'react';
import {
  AlertCircle,
  ArrowLeft,
  CheckCircle2,
  KeyRound,
  Link2,
  Mail,
  ShieldCheck,
  UserPlus,
} from 'lucide-react';
import type { AuthUser, Locale, SocialProviderId } from '../types';
import { ProviderIcon } from './ProviderIcons';

export interface PendingSocialProfile {
  provider: SocialProviderId;
  providerLabel: string;
  displayName: string;
  email: string;
  emailVerified: boolean;
  hasExistingEmailMatch: boolean;
}

interface SocialOnboardingCardProps {
  locale: Locale;
  pendingToken: string;
  onCancel: () => void;
  onCompleted: (result: {
    action: 'bound_existing_account' | 'registered_new_account';
    user: AuthUser;
    sessionToken: string;
    redirectTo?: string;
  }) => Promise<void> | void;
}

export function SocialOnboardingCard({
  locale,
  pendingToken,
  onCancel,
  onCompleted,
}: SocialOnboardingCardProps) {
  const isZh = locale === 'zh-CN' || locale === 'zh-TW';

  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [profile, setProfile] = useState<PendingSocialProfile | null>(null);
  const [tab, setTab] = useState<'bind' | 'register'>('bind');

  const [bindEmail, setBindEmail] = useState('');
  const [bindPassword, setBindPassword] = useState('');

  const [regName, setRegName] = useState('');
  const [regEmail, setRegEmail] = useState('');
  const [regPassword, setRegPassword] = useState('');

  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);

  useEffect(() => {
    let active = true;
    async function loadPending() {
      setLoading(true);
      setLoadError(null);
      try {
        const res = await fetch(
          `/api/auth/social/pending?token=${encodeURIComponent(pendingToken)}`,
          { cache: 'no-store' }
        );
        const data = await res.json().catch(() => ({}));
        if (!res.ok || !data.pending) {
          throw new Error(
            data.message ||
              (isZh
                ? '社交登录凭证已过期或无效，请重新发起登录。'
                : 'Social login session expired or invalid. Please sign in again.')
          );
        }
        if (!active) return;
        const p: PendingSocialProfile = data.pending;
        setProfile(p);
        setBindEmail(p.email || '');
        setRegName(p.displayName || '');
        setRegEmail(p.email || '');
        setTab(p.hasExistingEmailMatch ? 'bind' : 'register');
      } catch (err) {
        if (active) {
          setLoadError(
            err instanceof Error
              ? err.message
              : isZh
                ? '加载社交账号信息失败'
                : 'Failed to load social profile'
          );
        }
      } finally {
        if (active) setLoading(false);
      }
    }
    void loadPending();
    return () => {
      active = false;
    };
  }, [pendingToken, isZh]);

  async function handleBindSubmit(e: React.FormEvent) {
    e.preventDefault();
    setSubmitError(null);
    if (!bindEmail.trim() || !bindPassword) {
      setSubmitError(isZh ? '请输入已有本地账号的邮箱和密码。' : 'Please enter your local email and password.');
      return;
    }
    setSubmitting(true);
    try {
      const res = await fetch('/api/auth/social/bind', {
        method: 'POST',
        credentials: 'include',
        headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'XMLHttpRequest' },
        body: JSON.stringify({
          token: pendingToken,
          email: bindEmail.trim(),
          password: bindPassword,
        }),
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) {
        throw new Error(data.message || (isZh ? '绑定失败，请检查邮箱与密码。' : 'Failed to bind account.'));
      }
      await onCompleted({
        action: 'bound_existing_account',
        user: data.user,
        sessionToken: data.sessionToken,
        redirectTo: data.redirectTo,
      });
    } catch (err) {
      setSubmitError(err instanceof Error ? err.message : isZh ? '绑定失败' : 'Failed to bind account');
    } finally {
      setSubmitting(false);
    }
  }

  async function handleRegisterSubmit(e: React.FormEvent) {
    e.preventDefault();
    setSubmitError(null);
    if (!regEmail.trim() || !regEmail.includes('@')) {
      setSubmitError(isZh ? '请输入有效的邮箱地址以创建本地账号。' : 'Please enter a valid email address.');
      return;
    }
    if (regPassword && regPassword.length < 8) {
      setSubmitError(
        isZh
          ? '如设置本地密码，长度至少为 8 位（也可留空仅用社交登录）。'
          : 'Local password must be at least 8 characters (or leave blank for social-only).'
      );
      return;
    }
    setSubmitting(true);
    try {
      const res = await fetch('/api/auth/social/register', {
        method: 'POST',
        credentials: 'include',
        headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'XMLHttpRequest' },
        body: JSON.stringify({
          token: pendingToken,
          email: regEmail.trim(),
          displayName: regName.trim(),
          password: regPassword,
        }),
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) {
        if (data.error === 'email_exists') {
          setBindEmail(regEmail.trim());
          setTab('bind');
        }
        throw new Error(data.message || (isZh ? '创建账号失败。' : 'Failed to create account.'));
      }
      await onCompleted({
        action: 'registered_new_account',
        user: data.user,
        sessionToken: data.sessionToken,
        redirectTo: data.redirectTo,
      });
    } catch (err) {
      setSubmitError(err instanceof Error ? err.message : isZh ? '注册失败' : 'Registration failed');
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div className="w-full max-w-md bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-2xl shadow-lg p-6 sm:p-7 space-y-5">
      <div className="flex items-center justify-between gap-2">
        <button
          type="button"
          onClick={onCancel}
          className="inline-flex items-center gap-1.5 text-xs font-medium text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-white transition-colors"
        >
          <ArrowLeft className="w-3.5 h-3.5" />
          <span>{isZh ? '返回登录页' : 'Back to Sign In'}</span>
        </button>
        <span className="inline-flex items-center gap-1 text-[11px] font-medium text-indigo-600 dark:text-indigo-400">
          <ShieldCheck className="w-3.5 h-3.5" />
          {isZh ? '首次社交登录引导' : 'First-Time Social Sign-In'}
        </span>
      </div>

      {loading ? (
        <div className="py-10 text-center text-xs text-slate-500 dark:text-slate-400">
          {isZh ? '正在读取社交账号信息...' : 'Loading social profile...'}
        </div>
      ) : loadError || !profile ? (
        <div className="space-y-4">
          <div className="p-3.5 rounded-xl bg-red-50 dark:bg-red-950/30 border border-red-200 dark:border-red-900/60 flex items-start gap-2.5 text-xs text-red-700 dark:text-red-300">
            <AlertCircle className="w-4 h-4 shrink-0 mt-0.5" />
            <span>{loadError}</span>
          </div>
          <button
            type="button"
            onClick={onCancel}
            className="w-full min-h-[40px] rounded-lg bg-indigo-600 hover:bg-indigo-700 text-white text-xs font-medium transition-colors"
          >
            {isZh ? '返回重新登录' : 'Return to Sign In'}
          </button>
        </div>
      ) : (
        <>
          <div className="space-y-2">
            <h2 className="font-display text-lg font-bold tracking-tight text-slate-900 dark:text-white">
              {isZh ? '绑定本地账号或注册新账号' : 'Link Existing Account or Create New'}
            </h2>
            <p className="text-xs text-slate-600 dark:text-slate-400 leading-relaxed">
              {isZh
                ? `您首次通过 ${profile.providerLabel} 登录。您可以将其绑定到已有的本地账号，或以此身份直接注册新账号（后续可在后台随时解绑）。`
                : `You are signing in with ${profile.providerLabel} for the first time. Link it to an existing local account or register a new one (can be unlinked anytime in the console).`}
            </p>
          </div>

          <div className="p-3.5 rounded-xl bg-slate-50 dark:bg-[#0B0F19] border border-slate-200 dark:border-slate-800 flex items-center gap-3">
            <div className="w-10 h-10 rounded-lg bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-700 flex items-center justify-center shrink-0">
              <ProviderIcon provider={profile.provider} className="w-5 h-5" />
            </div>
            <div className="min-w-0 flex-1 text-xs">
              <div className="flex items-center gap-1.5 flex-wrap">
                <span className="font-semibold text-slate-900 dark:text-white truncate">
                  {profile.displayName || profile.providerLabel}
                </span>
                <span className="text-[11px] font-medium text-indigo-600 dark:text-indigo-400">
                  · {profile.providerLabel}
                </span>
              </div>
              <div className="mt-0.5 text-[11px] font-mono text-slate-500 dark:text-slate-400 truncate flex items-center gap-1.5">
                <span>{profile.email || (isZh ? '未返回邮箱' : 'No email returned')}</span>
                {profile.emailVerified && profile.email && (
                  <CheckCircle2 className="w-3 h-3 text-emerald-600 dark:text-emerald-400 shrink-0" />
                )}
              </div>
            </div>
          </div>

          {profile.hasExistingEmailMatch && (
            <div className="p-3 rounded-lg bg-amber-50 dark:bg-amber-950/30 border border-amber-200 dark:border-amber-900/60 text-xs text-amber-800 dark:text-amber-300 leading-relaxed">
              {isZh
                ? `检测到邮箱 ${profile.email} 已存在本地账号，请输入原账号密码完成验证绑定。`
                : `An existing local account uses ${profile.email}. Verify its password below to bind this social login.`}
            </div>
          )}

          <div
            role="tablist"
            className="grid grid-cols-2 p-1 rounded-lg bg-slate-100 dark:bg-slate-800/80 border border-slate-200 dark:border-slate-700 gap-1"
          >
            <button
              type="button"
              role="tab"
              aria-selected={tab === 'bind'}
              onClick={() => {
                setTab('bind');
                setSubmitError(null);
              }}
              className={`py-2 px-3 rounded-md text-xs font-medium flex items-center justify-center gap-1.5 transition-colors ${
                tab === 'bind'
                  ? 'bg-white dark:bg-[#111827] text-indigo-700 dark:text-indigo-300 shadow-xs'
                  : 'text-slate-600 dark:text-slate-400 hover:text-slate-900 dark:hover:text-white'
              }`}
            >
              <Link2 className="w-3.5 h-3.5" />
              <span>{isZh ? '绑定已有本地账号' : 'Bind Local Account'}</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={tab === 'register'}
              onClick={() => {
                setTab('register');
                setSubmitError(null);
              }}
              className={`py-2 px-3 rounded-md text-xs font-medium flex items-center justify-center gap-1.5 transition-colors ${
                tab === 'register'
                  ? 'bg-white dark:bg-[#111827] text-indigo-700 dark:text-indigo-300 shadow-xs'
                  : 'text-slate-600 dark:text-slate-400 hover:text-slate-900 dark:hover:text-white'
              }`}
            >
              <UserPlus className="w-3.5 h-3.5" />
              <span>{isZh ? '注册新账号' : 'Register New'}</span>
            </button>
          </div>

          {submitError && (
            <div className="p-3 rounded-lg bg-red-50 dark:bg-red-950/30 border border-red-200 dark:border-red-900/60 flex items-start gap-2 text-xs text-red-700 dark:text-red-300">
              <AlertCircle className="w-4 h-4 shrink-0 mt-0.5" />
              <span>{submitError}</span>
            </div>
          )}

          {tab === 'bind' ? (
            <form onSubmit={handleBindSubmit} className="space-y-3.5">
              <div>
                <label className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1">
                  {isZh ? '已有本地账号邮箱' : 'Existing Local Account Email'}
                </label>
                <div className="relative">
                  <Mail className="w-3.5 h-3.5 text-slate-400 absolute left-3 top-1/2 -translate-y-1/2" />
                  <input
                    type="email"
                    required
                    value={bindEmail}
                    onChange={(e) => setBindEmail(e.target.value)}
                    placeholder="user@company.com"
                    className="w-full pl-9 pr-3 py-2 text-xs rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                  />
                </div>
              </div>

              <div>
                <label className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1">
                  {isZh ? '本地账号密码（验证归属权）' : 'Local Account Password (Verify Ownership)'}
                </label>
                <div className="relative">
                  <KeyRound className="w-3.5 h-3.5 text-slate-400 absolute left-3 top-1/2 -translate-y-1/2" />
                  <input
                    type="password"
                    required
                    value={bindPassword}
                    onChange={(e) => setBindPassword(e.target.value)}
                    placeholder="••••••••"
                    className="w-full pl-9 pr-3 py-2 text-xs rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                  />
                </div>
              </div>

              <button
                type="submit"
                disabled={submitting}
                className="w-full min-h-[40px] rounded-lg bg-indigo-600 hover:bg-indigo-700 disabled:opacity-60 text-white text-xs font-medium flex items-center justify-center gap-1.5 transition-colors"
              >
                <Link2 className="w-3.5 h-3.5" />
                <span>
                  {submitting
                    ? isZh
                      ? '正在验证并绑定...'
                      : 'Verifying & Binding...'
                    : isZh
                      ? `验证密码并绑定 ${profile.providerLabel}`
                      : `Verify & Bind ${profile.providerLabel}`}
                </span>
              </button>
            </form>
          ) : (
            <form onSubmit={handleRegisterSubmit} className="space-y-3.5">
              <div>
                <label className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1">
                  {isZh ? '显示名称' : 'Display Name'}
                </label>
                <input
                  type="text"
                  value={regName}
                  onChange={(e) => setRegName(e.target.value)}
                  placeholder={isZh ? '例如：张明' : 'e.g. Alex Chen'}
                  className="w-full px-3 py-2 text-xs rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                />
              </div>

              <div>
                <label className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1">
                  {isZh ? '邮箱地址' : 'Email Address'}
                </label>
                <input
                  type="email"
                  required
                  value={regEmail}
                  onChange={(e) => setRegEmail(e.target.value)}
                  placeholder="name@example.com"
                  className="w-full px-3 py-2 text-xs rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                />
              </div>

              <div>
                <label className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1">
                  {isZh ? '本地密码（可选，设置后支持邮箱+密码登录及解绑社交账号）' : 'Local Password (Optional, enables password login & unlinking)'}
                </label>
                <input
                  type="password"
                  value={regPassword}
                  onChange={(e) => setRegPassword(e.target.value)}
                  placeholder={isZh ? '留空或输入至少 8 位密码' : 'Optional (min 8 chars)'}
                  className="w-full px-3 py-2 text-xs rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                />
              </div>

              <button
                type="submit"
                disabled={submitting}
                className="w-full min-h-[40px] rounded-lg bg-indigo-600 hover:bg-indigo-700 disabled:opacity-60 text-white text-xs font-medium flex items-center justify-center gap-1.5 transition-colors"
              >
                <UserPlus className="w-3.5 h-3.5" />
                <span>
                  {submitting
                    ? isZh
                      ? '正在创建账号...'
                      : 'Creating Account...'
                    : isZh
                      ? '创建新账号并登录'
                      : 'Create New Account & Sign In'}
                </span>
              </button>
            </form>
          )}
        </>
      )}
    </div>
  );
}
