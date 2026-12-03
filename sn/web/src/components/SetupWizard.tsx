import React, { useState } from 'react';
import { CheckCircle2, Database, Globe, Lock, Server, ShieldCheck } from 'lucide-react';
import type { Language, UserAccount } from '../core/types';
import { useT } from '../i18n/translations';
import { apiFetch, setAuthToken } from '../lib/api';
import { useToast } from './ToastProvider';

interface SetupWizardProps {
  lang: Language;
  onComplete: (user: UserAccount) => void;
}

export function SetupWizard({ lang, onComplete }: SetupWizardProps) {
  const t = useT(lang);
  const toast = useToast();
  const [step, setStep] = useState(1);

  // Step 1: Database
  const [dbDriver, setDbDriver] = useState<'sqlite3' | 'mysql'>('sqlite3');
  const [sqlitePath, setSqlitePath] = useState('/data/sn.db');
  const [dbHost, setDbHost] = useState('127.0.0.1');
  const [dbPort, setDbPort] = useState('3306');
  const [dbName, setDbName] = useState('sn_prod');
  const [dbUser, setDbUser] = useState('sn_user');
  const [dbPass, setDbPass] = useState('');
  const [dbTested, setDbTested] = useState(false);

  // Step 2: Cache
  const [cacheMode, setCacheMode] = useState<'sql_cache' | 'redis'>('sql_cache');
  const [redisUrl, setRedisUrl] = useState('');

  // Step 3: Site & Issuer
  const [siteName, setSiteName] = useState('SN Anti-Counterfeit Platform');
  const [issuerUrl, setIssuerUrl] = useState(window.location.origin);

  // Step 4: Super Admin
  const [adminUsername, setAdminUsername] = useState('admin');
  const [adminEmail, setAdminEmail] = useState('admin@sn-verify.io');
  const [adminPassword, setAdminPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [formError, setFormError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  const handleTestDb = async () => {
    setFormError(null);
    try {
      const res = await apiFetch<{ ok: boolean; message: string }>('/api/setup/test-db', {
        method: 'POST',
        body: {
          driver: dbDriver,
          sqlitePath,
          host: dbHost,
          port: Number(dbPort),
          dbName,
          user: dbUser,
          password: dbPass,
        },
      });
      setDbTested(true);
      toast.success(res.message);
    } catch (err: any) {
      setDbTested(false);
      setFormError(err.message);
      toast.error(err.message);
    }
  };

  const handleTestRedis = async () => {
    setFormError(null);
    try {
      const res = await apiFetch<{ ok: boolean; message: string }>('/api/setup/test-redis', {
        method: 'POST',
        body: { redisUrl: cacheMode === 'redis' ? redisUrl : '' },
      });
      toast.success(res.message);
    } catch (err: any) {
      setFormError(err.message);
      toast.error(err.message);
    }
  };

  const handleComplete = async (e: React.FormEvent) => {
    e.preventDefault();
    setFormError(null);
    if (adminUsername.trim().length < 3) {
      setFormError(lang === 'zh-CN' ? '管理员用户名至少 3 个字符' : 'Username must be at least 3 characters');
      return;
    }
    if (adminPassword.length < 8) {
      setFormError(lang === 'zh-CN' ? '管理员密码长度至少 8 位' : 'Password must be at least 8 characters');
      return;
    }
    if (adminPassword !== confirmPassword) {
      setFormError(lang === 'zh-CN' ? '两次输入的密码不一致' : 'Passwords do not match');
      return;
    }

    setSubmitting(true);
    try {
      const res = await apiFetch<{ initialized: boolean; token: string; user: UserAccount }>(
        '/api/setup/complete',
        {
          method: 'POST',
          body: {
            siteName,
            issuerUrl,
            dbDriver,
            sqlitePath,
            dbHost,
            dbPort: Number(dbPort),
            dbName,
            cacheMode,
            redisUrl,
            adminUsername,
            adminEmail,
            adminPassword,
          },
        }
      );
      setAuthToken(res.token);
      toast.success(
        lang === 'zh-CN'
          ? '初始化完成并已写入安全锁文件，欢迎使用 SN 防伪平台'
          : 'System initialized and locked successfully'
      );
      onComplete(res.user);
    } catch (err: any) {
      setFormError(err.message || 'Initialization failed');
    } finally {
      setSubmitting(false);
    }
  };

  const steps = [
    { num: 1, label: t('wizardStep1'), icon: <Database className="h-4 w-4" /> },
    { num: 2, label: t('wizardStep2'), icon: <Server className="h-4 w-4" /> },
    { num: 3, label: t('wizardStep3'), icon: <Globe className="h-4 w-4" /> },
    { num: 4, label: t('wizardStep4'), icon: <Lock className="h-4 w-4" /> },
  ];

  return (
    <div className="mx-auto max-w-4xl px-4 py-10 sm:px-6">
      <div className="mb-8">
        <div className="flex items-center gap-2.5 text-blue-700 dark:text-blue-400">
          <ShieldCheck className="h-6 w-6" />
          <span className="text-sm font-semibold tracking-tight">SN Setup</span>
        </div>
        <h1 className="mt-2 text-2xl font-bold tracking-tight text-slate-900 dark:text-slate-100 sm:text-3xl">
          {t('wizardTitle')}
        </h1>
        <p className="mt-2 max-w-2xl text-sm text-slate-600 dark:text-slate-400">
          {t('wizardSubtitle')}
        </p>
      </div>

      {/* Stepper */}
      <nav aria-label="Setup steps" className="mb-6 grid grid-cols-2 gap-2 sm:grid-cols-4">
        {steps.map((s) => {
          const active = step === s.num;
          const done = step > s.num;
          return (
            <button
              key={s.num}
              type="button"
              onClick={() => setStep(s.num)}
              className={`flex items-center gap-2 rounded-lg border px-3 py-2.5 text-left text-xs font-medium transition-colors ${
                active
                  ? 'border-blue-600 bg-blue-50 text-blue-800 dark:border-blue-500 dark:bg-blue-950/50 dark:text-blue-200'
                  : done
                    ? 'border-emerald-200 bg-emerald-50/60 text-emerald-800 dark:border-emerald-900 dark:bg-emerald-950/30 dark:text-emerald-300'
                    : 'border-slate-200 bg-white text-slate-600 hover:bg-slate-50 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-400'
              }`}
            >
              {done ? <CheckCircle2 className="h-4 w-4 shrink-0" /> : s.icon}
              <span className="truncate">{s.label}</span>
            </button>
          );
        })}
      </nav>

      {/* Main Card */}
      <form
        onSubmit={handleComplete}
        className="rounded-xl border border-slate-200 bg-white p-6 dark:border-slate-800 dark:bg-slate-900 sm:p-8"
      >
        {formError && (
          <div className="mb-5 rounded-lg border border-rose-200 bg-rose-50 px-4 py-3 text-sm text-rose-800 dark:border-rose-900 dark:bg-rose-950/40 dark:text-rose-300">
            {formError}
          </div>
        )}

        {step === 1 && (
          <div className="space-y-5">
            <div>
              <h2 className="text-lg font-semibold text-slate-900 dark:text-slate-100">
                {lang === 'zh-CN' ? '选择持久化数据库模式' : 'Select Database Engine'}
              </h2>
              <p className="mt-1 text-sm text-slate-500 dark:text-slate-400">
                {lang === 'zh-CN'
                  ? 'SQLite3 内置 WAL 并发防互锁写队列，适合轻量单机部署；MySQL 适合高并发集群部署。'
                  : 'SQLite3 uses WAL + serialized write lock for zero-dependency deployment; MySQL supports multi-node clusters.'}
              </p>
            </div>

            <div className="flex flex-wrap gap-3">
              {(['sqlite3', 'mysql'] as const).map((drv) => (
                <button
                  key={drv}
                  type="button"
                  onClick={() => {
                    setDbDriver(drv);
                    setDbTested(false);
                  }}
                  className={`rounded-lg border px-4 py-2.5 text-sm font-medium transition-colors whitespace-nowrap ${
                    dbDriver === drv
                      ? 'border-blue-600 bg-blue-600 text-white'
                      : 'border-slate-200 bg-slate-50 text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200'
                  }`}
                >
                  {drv === 'sqlite3' ? 'SQLite3 (WAL / Zero-Config)' : 'MySQL 8.0 / MariaDB'}
                </button>
              ))}
            </div>

            {dbDriver === 'sqlite3' ? (
              <div className="space-y-1.5">
                <label htmlFor="wiz-sqlite-path" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                  {lang === 'zh-CN' ? 'SQLite 数据文件路径' : 'SQLite Database Path'}
                </label>
                <input
                  id="wiz-sqlite-path"
                  type="text"
                  value={sqlitePath}
                  onChange={(e) => setSqlitePath(e.target.value)}
                  className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 font-mono text-sm text-slate-900 focus:border-blue-600 focus:outline-none focus:ring-2 focus:ring-blue-600/20 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                />
              </div>
            ) : (
              <div className="space-y-4">
                <div className="space-y-1.5">
                  <label htmlFor="wiz-db-host" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                    MySQL Host
                  </label>
                  <input
                    id="wiz-db-host"
                    type="text"
                    value={dbHost}
                    onChange={(e) => setDbHost(e.target.value)}
                    className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 font-mono text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                  />
                </div>
                <div className="space-y-1.5">
                  <label htmlFor="wiz-db-port" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                    Port
                  </label>
                  <input
                    id="wiz-db-port"
                    type="text"
                    value={dbPort}
                    onChange={(e) => setDbPort(e.target.value)}
                    className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 font-mono text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                  />
                </div>
                <div className="space-y-1.5">
                  <label htmlFor="wiz-db-name" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                    Database Name
                  </label>
                  <input
                    id="wiz-db-name"
                    type="text"
                    value={dbName}
                    onChange={(e) => setDbName(e.target.value)}
                    className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 font-mono text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                  />
                </div>
                <div className="space-y-1.5">
                  <label htmlFor="wiz-db-user" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                    Username
                  </label>
                  <input
                    id="wiz-db-user"
                    type="text"
                    value={dbUser}
                    onChange={(e) => setDbUser(e.target.value)}
                    className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                  />
                </div>
                <div className="space-y-1.5">
                  <label htmlFor="wiz-db-pass" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                    Password
                  </label>
                  <input
                    id="wiz-db-pass"
                    type="password"
                    value={dbPass}
                    onChange={(e) => setDbPass(e.target.value)}
                    className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                  />
                </div>
              </div>
            )}

            <div className="flex items-center gap-3 pt-1">
              <button
                type="button"
                onClick={handleTestDb}
                className="rounded-lg border border-slate-300 bg-white px-4 py-2 text-sm font-medium text-slate-800 transition-colors hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-100 dark:hover:bg-slate-700"
              >
                {t('testConnection')}
              </button>
              {dbTested && (
                <span className="inline-flex items-center gap-1.5 text-xs font-medium text-emerald-700 dark:text-emerald-400">
                  <CheckCircle2 className="h-4 w-4" />
                  {lang === 'zh-CN' ? '连接验证通过' : 'Verified'}
                </span>
              )}
            </div>
          </div>
        )}

        {step === 2 && (
          <div className="space-y-5">
            <div>
              <h2 className="text-lg font-semibold text-slate-900 dark:text-slate-100">
                {lang === 'zh-CN' ? 'Redis 加速与自动回退 SQL Cache' : 'Redis Cache & SQL Cache Fallback'}
              </h2>
              <p className="mt-1 text-sm text-slate-500 dark:text-slate-400">{t('skipRedisHint')}</p>
            </div>

            <div className="flex flex-wrap gap-3">
              <button
                type="button"
                onClick={() => setCacheMode('sql_cache')}
                className={`rounded-lg border px-4 py-2.5 text-sm font-medium transition-colors whitespace-nowrap ${
                  cacheMode === 'sql_cache'
                    ? 'border-blue-600 bg-blue-600 text-white'
                    : 'border-slate-200 bg-slate-50 text-slate-700 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200'
                }`}
              >
                {lang === 'zh-CN' ? '跳过 Redis（内置 SQL Cache）' : 'Skip Redis (Built-in SQL Cache)'}
              </button>
              <button
                type="button"
                onClick={() => setCacheMode('redis')}
                className={`rounded-lg border px-4 py-2.5 text-sm font-medium transition-colors whitespace-nowrap ${
                  cacheMode === 'redis'
                    ? 'border-blue-600 bg-blue-600 text-white'
                    : 'border-slate-200 bg-slate-50 text-slate-700 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200'
                }`}
              >
                {lang === 'zh-CN' ? '启用 Redis 缓存加速' : 'Enable Redis Acceleration'}
              </button>
            </div>

            {cacheMode === 'redis' && (
              <div className="space-y-1.5">
                <label htmlFor="wiz-redis" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                  Redis Connection URL
                </label>
                <input
                  id="wiz-redis"
                  type="text"
                  placeholder="redis://:password@127.0.0.1:6379/0"
                  value={redisUrl}
                  onChange={(e) => setRedisUrl(e.target.value)}
                  className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 font-mono text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                />
              </div>
            )}

            <button
              type="button"
              onClick={handleTestRedis}
              className="rounded-lg border border-slate-300 bg-white px-4 py-2 text-sm font-medium text-slate-800 transition-colors hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-100"
            >
              {t('testConnection')}
            </button>
          </div>
        )}

        {step === 3 && (
          <div className="space-y-5">
            <div>
              <h2 className="text-lg font-semibold text-slate-900 dark:text-slate-100">
                {lang === 'zh-CN' ? '外部访问地址（OIDC Issuer & GS1 域名）' : 'External Site & OIDC Issuer URL'}
              </h2>
              <p className="mt-1 text-sm text-slate-500 dark:text-slate-400">
                {lang === 'zh-CN'
                  ? '用于生成 GS1 Digital Link 二维码解析链接及 OIDC Provider 回调基址。'
                  : 'Used as the base URL for GS1 Digital Link QR codes and built-in OIDC Provider discovery.'}
              </p>
            </div>

            <div className="space-y-1.5">
              <label htmlFor="wiz-site-name" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                {lang === 'zh-CN' ? '品牌 / 站点名称' : 'Site / Brand Name'}
              </label>
              <input
                id="wiz-site-name"
                type="text"
                value={siteName}
                onChange={(e) => setSiteName(e.target.value)}
                className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
              />
            </div>

            <div className="space-y-1.5">
              <label htmlFor="wiz-issuer-url" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                Issuer URL
              </label>
              <input
                id="wiz-issuer-url"
                type="url"
                value={issuerUrl}
                onChange={(e) => setIssuerUrl(e.target.value)}
                className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 font-mono text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
              />
            </div>
          </div>
        )}

        {step === 4 && (
          <div className="space-y-5">
            <div>
              <h2 className="text-lg font-semibold text-slate-900 dark:text-slate-100">
                {lang === 'zh-CN' ? '创建超级管理员并锁定安装' : 'Create Super Admin & Lock Setup'}
              </h2>
              <p className="mt-1 text-sm text-slate-500 dark:text-slate-400">
                {lang === 'zh-CN'
                  ? '密码采用 Scrypt 独立随机盐哈希保存，完成后自动写入 .initialized.lock 禁止二次重装。'
                  : 'Credentials are hashed with salted Scrypt. Completing setup writes .initialized.lock.'}
              </p>
            </div>

            <div className="space-y-4">
              <div className="space-y-1.5">
                <label htmlFor="wiz-admin-user" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                  {t('username')}
                </label>
                <input
                  id="wiz-admin-user"
                  type="text"
                  required
                  value={adminUsername}
                  onChange={(e) => setAdminUsername(e.target.value)}
                  className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                />
              </div>

              <div className="space-y-1.5">
                <label htmlFor="wiz-admin-email" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                  {t('email')}
                </label>
                <input
                  id="wiz-admin-email"
                  type="email"
                  required
                  value={adminEmail}
                  onChange={(e) => setAdminEmail(e.target.value)}
                  className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                />
              </div>

              <div className="space-y-1.5">
                <label htmlFor="wiz-admin-pass" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                  {t('password')} (min 8)
                </label>
                <input
                  id="wiz-admin-pass"
                  type="password"
                  required
                  minLength={8}
                  value={adminPassword}
                  onChange={(e) => setAdminPassword(e.target.value)}
                  className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                />
              </div>

              <div className="space-y-1.5">
                <label htmlFor="wiz-admin-confirm" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                  {lang === 'zh-CN' ? '确认密码' : 'Confirm Password'}
                </label>
                <input
                  id="wiz-admin-confirm"
                  type="password"
                  required
                  minLength={8}
                  value={confirmPassword}
                  onChange={(e) => setConfirmPassword(e.target.value)}
                  className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                />
              </div>
            </div>
          </div>
        )}

        {/* Footer Actions */}
        <div className="mt-8 flex items-center justify-between border-t border-slate-200 pt-5 dark:border-slate-800">
          <button
            type="button"
            disabled={step === 1}
            onClick={() => setStep((s) => Math.max(1, s - 1))}
            className="rounded-lg border border-slate-300 bg-white px-4 py-2 text-sm font-medium text-slate-700 transition-colors hover:bg-slate-50 disabled:opacity-40 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200"
          >
            {t('prevStep')}
          </button>

          {step < 4 ? (
            <button
              type="button"
              onClick={() => setStep((s) => Math.min(4, s + 1))}
              className="rounded-lg bg-blue-700 px-5 py-2 text-sm font-medium text-white transition-colors hover:bg-blue-800 dark:bg-blue-600 dark:hover:bg-blue-500"
            >
              {t('nextStep')}
            </button>
          ) : (
            <button
              type="submit"
              disabled={submitting}
              className="rounded-lg bg-blue-700 px-5 py-2 text-sm font-medium text-white transition-colors hover:bg-blue-800 disabled:opacity-50 dark:bg-blue-600 dark:hover:bg-blue-500"
            >
              {submitting ? t('loading') : t('completeInstall')}
            </button>
          )}
        </div>
      </form>
    </div>
  );
}
