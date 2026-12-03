import React, { useCallback, useEffect, useState } from 'react';
import {
  Area,
  AreaChart,
  CartesianGrid,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts';
import { Database, Globe2, HardDrive, RefreshCw, ShieldAlert } from 'lucide-react';
import type { Language, RiskAlert, ScanLogRecord } from '../core/types';
import { useT } from '../i18n/translations';
import { apiFetch } from '../lib/api';
import { useToast } from './ToastProvider';

interface DashboardData {
  summary: {
    totalCodes: number;
    activeCodes: number;
    unactivatedCodes: number;
    revokedCodes: number;
    totalBatches: number;
    totalScans: number;
    forgedIntercepted: number;
    openHighRiskAlerts: number;
    riskFlaggedCodes: number;
  };
  outcomeCounts: Record<string, number>;
  trend: Array<{ date: string; genuine: number; repeat: number; blocked: number }>;
  geoBreakdown: Array<{ region: string; country: string; scans: number; forged: number; riskCount: number }>;
  recentScans: ScanLogRecord[];
  openAlerts: RiskAlert[];
  infrastructure: {
    dbDriver: string;
    cacheMode: string;
    redisFallbackActive: boolean;
    latestBackup: { filename: string; sizeBytes: number; createdAt: string } | null;
  };
}

export function DashboardView({
  lang,
  onNavigate,
}: {
  lang: Language;
  onNavigate: (tab: string) => void;
}) {
  const t = useT(lang);
  const toast = useToast();
  const [data, setData] = useState<DashboardData | null>(null);
  const [loading, setLoading] = useState(true);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await apiFetch<DashboardData>('/api/dashboard/stats');
      setData(res);
    } catch (err: any) {
      toast.error(err.message || 'Failed to load dashboard');
    } finally {
      setLoading(false);
    }
  }, [toast]);

  useEffect(() => {
    void load();
  }, [load]);

  if (loading && !data) {
    return (
      <div className="space-y-6">
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
          {[1, 2, 3, 4].map((n) => (
            <div
              key={n}
              className="h-28 animate-pulse rounded-xl border border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900"
            />
          ))}
        </div>
        <div className="h-72 animate-pulse rounded-xl border border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900" />
      </div>
    );
  }

  if (!data) return null;

  const maxGeoScans = Math.max(1, ...data.geoBreakdown.map((g) => g.scans));

  return (
    <div className="space-y-6">
      {/* Header Row */}
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-xl font-bold tracking-tight text-slate-900 dark:text-slate-100">
            {t('navDashboard')}
          </h1>
          <p className="mt-0.5 text-sm text-slate-500 dark:text-slate-400">
            {lang === 'zh-CN'
              ? '实时防伪验真统计、GeoIP 地域分布、风控告警与基础设施健康概览'
              : 'Real-time cryptographic verification telemetry, GeoIP analytics, and risk posture'}
          </p>
        </div>
        <button
          type="button"
          onClick={() => void load()}
          className="inline-flex items-center gap-2 rounded-lg border border-slate-200 bg-white px-3.5 py-2 text-xs font-medium text-slate-700 transition-colors hover:bg-slate-50 whitespace-nowrap dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200 dark:hover:bg-slate-800"
        >
          <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
          {t('refresh')}
        </button>
      </div>

      {/* 4-Column KPI Strip */}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <div className="rounded-xl border border-slate-200 bg-white p-5 dark:border-slate-800 dark:bg-slate-900">
          <div className="text-xs font-medium text-slate-500 dark:text-slate-400">{t('kpiTotalCodes')}</div>
          <div className="mt-2 font-mono text-2xl font-bold text-slate-900 dark:text-slate-100 tabular-nums">
            {data.summary.totalCodes.toLocaleString()}
          </div>
          <div className="mt-2 flex items-center gap-2 text-xs text-slate-500 dark:text-slate-400 tabular-nums">
            <span>{t('active')} {data.summary.activeCodes}</span>
            <span aria-hidden="true">·</span>
            <span>{t('unactivated')} {data.summary.unactivatedCodes}</span>
            <span aria-hidden="true">·</span>
            <span>{t('revoked')} {data.summary.revokedCodes}</span>
          </div>
        </div>

        <div className="rounded-xl border border-slate-200 bg-white p-5 dark:border-slate-800 dark:bg-slate-900">
          <div className="text-xs font-medium text-slate-500 dark:text-slate-400">{t('kpiTotalScans')}</div>
          <div className="mt-2 font-mono text-2xl font-bold text-slate-900 dark:text-slate-100 tabular-nums">
            {data.summary.totalScans.toLocaleString()}
          </div>
          <div className="mt-2 flex items-center gap-2 text-xs text-slate-500 dark:text-slate-400 tabular-nums">
            <span>{lang === 'zh-CN' ? '首次正品' : 'Genuine'} {data.outcomeCounts.FIRST_GENUINE || 0}</span>
            <span aria-hidden="true">·</span>
            <span>{lang === 'zh-CN' ? '重复扫码' : 'Repeat'} {data.outcomeCounts.REPEAT_SCAN || 0}</span>
          </div>
        </div>

        <div className="rounded-xl border border-slate-200 bg-white p-5 dark:border-slate-800 dark:bg-slate-900">
          <div className="text-xs font-medium text-slate-500 dark:text-slate-400">{t('kpiForgedBlocked')}</div>
          <div className="mt-2 font-mono text-2xl font-bold text-rose-700 dark:text-rose-400 tabular-nums">
            {data.summary.forgedIntercepted.toLocaleString()}
          </div>
          <div className="mt-2 flex items-center gap-2 text-xs text-slate-500 dark:text-slate-400 tabular-nums">
            <span>{lang === 'zh-CN' ? '伪造拦截' : 'Forged'} {data.outcomeCounts.FORGED || 0}</span>
            <span aria-hidden="true">·</span>
            <span>{lang === 'zh-CN' ? '频控拦截' : 'Rate-Limited'} {data.outcomeCounts.RATE_LIMITED || 0}</span>
          </div>
        </div>

        <div className="rounded-xl border border-slate-200 bg-white p-5 dark:border-slate-800 dark:bg-slate-900">
          <div className="flex items-center justify-between">
            <span className="text-xs font-medium text-slate-500 dark:text-slate-400">{t('kpiOpenRisk')}</span>
            {data.summary.openHighRiskAlerts > 0 && (
              <button
                type="button"
                onClick={() => onNavigate('risk')}
                className="text-xs font-medium text-blue-700 hover:underline dark:text-blue-400"
              >
                {lang === 'zh-CN' ? '去处置' : 'Inspect'}
              </button>
            )}
          </div>
          <div className="mt-2 font-mono text-2xl font-bold text-amber-700 dark:text-amber-400 tabular-nums">
            {data.summary.openHighRiskAlerts}
          </div>
          <div className="mt-2 text-xs text-slate-500 dark:text-slate-400 tabular-nums">
            {lang === 'zh-CN'
              ? `受影响防伪码 ${data.summary.riskFlaggedCodes} 枚`
              : `${data.summary.riskFlaggedCodes} flagged serial codes`}
          </div>
        </div>
      </div>

      {/* Main Analytics Grid: Trend Chart + GeoIP Breakdown */}
      <div className="grid grid-cols-1 gap-6 lg:grid-cols-12">
        <div className="rounded-xl border border-slate-200 bg-white p-5 dark:border-slate-800 dark:bg-slate-900 lg:col-span-7">
          <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-sm font-semibold text-slate-900 dark:text-slate-100">
              {t('chartTrendTitle')}
            </h2>
            <div className="flex items-center gap-4 text-xs text-slate-600 dark:text-slate-300">
              <span className="inline-flex items-center gap-1.5">
                <span className="inline-block h-0.5 w-3 bg-emerald-600" aria-hidden="true" />
                {lang === 'zh-CN' ? '首次正品' : 'Genuine'}
              </span>
              <span className="inline-flex items-center gap-1.5">
                <span className="inline-block h-0.5 w-3 bg-amber-600" aria-hidden="true" />
                {lang === 'zh-CN' ? '重复扫码' : 'Repeat'}
              </span>
              <span className="inline-flex items-center gap-1.5">
                <span className="inline-block h-0.5 w-3 bg-rose-600" aria-hidden="true" />
                {lang === 'zh-CN' ? '拦截' : 'Blocked'}
              </span>
            </div>
          </div>
          <div className="h-64 w-full">
            <ResponsiveContainer width="100%" height="100%">
              <AreaChart data={data.trend} margin={{ top: 8, right: 12, left: -16, bottom: 0 }}>
                <CartesianGrid strokeDasharray="3 3" stroke="rgba(148,163,184,0.22)" />
                <XAxis dataKey="date" tick={{ fontSize: 11, fill: '#64748b' }} axisLine={false} tickLine={false} />
                <YAxis tick={{ fontSize: 11, fill: '#64748b' }} axisLine={false} tickLine={false} allowDecimals={false} />
                <Tooltip
                  contentStyle={{
                    borderRadius: '8px',
                    border: '1px solid rgba(148,163,184,0.3)',
                    fontSize: '12px',
                  }}
                />
                <Area
                  type="monotone"
                  dataKey="genuine"
                  name={lang === 'zh-CN' ? '首次正品' : 'First Genuine'}
                  stroke="#16a34a"
                  fill="#16a34a"
                  fillOpacity={0.14}
                  strokeWidth={2}
                />
                <Area
                  type="monotone"
                  dataKey="repeat"
                  name={lang === 'zh-CN' ? '重复扫码' : 'Repeat Scan'}
                  stroke="#d97706"
                  fill="#d97706"
                  fillOpacity={0.12}
                  strokeWidth={2}
                />
                <Area
                  type="monotone"
                  dataKey="blocked"
                  name={lang === 'zh-CN' ? '伪造/拦截' : 'Blocked'}
                  stroke="#dc2626"
                  fill="#dc2626"
                  fillOpacity={0.12}
                  strokeWidth={2}
                />
              </AreaChart>
            </ResponsiveContainer>
          </div>
        </div>

        {/* GeoIP Regional Distribution */}
        <div className="rounded-xl border border-slate-200 bg-white p-5 dark:border-slate-800 dark:bg-slate-900 lg:col-span-5">
          <div className="mb-4 flex items-center justify-between">
            <h2 className="text-sm font-semibold text-slate-900 dark:text-slate-100">
              {t('geoTableTitle')}
            </h2>
            <Globe2 className="h-4 w-4 text-slate-400" aria-hidden="true" />
          </div>
          {data.geoBreakdown.length === 0 ? (
            <p className="py-10 text-center text-sm text-slate-500">{t('noData')}</p>
          ) : (
            <div className="space-y-3">
              {data.geoBreakdown.slice(0, 7).map((geo) => {
                const pct = Math.round((geo.scans / maxGeoScans) * 100);
                return (
                  <div key={geo.region} className="space-y-1">
                    <div className="flex items-center justify-between text-xs">
                      <span className="font-medium text-slate-800 dark:text-slate-200">{geo.region}</span>
                      <span className="font-mono text-slate-500 dark:text-slate-400 tabular-nums">
                        {geo.scans} {lang === 'zh-CN' ? '次' : 'scans'}
                        {geo.forged > 0 ? ` · ${geo.forged} ${lang === 'zh-CN' ? '拦截' : 'blocked'}` : ''}
                      </span>
                    </div>
                    <div className="h-1.5 w-full overflow-hidden rounded-full bg-slate-100 dark:bg-slate-800">
                      <div
                        className="h-full rounded-full bg-blue-600 dark:bg-blue-500"
                        style={{ width: `${pct}%` }}
                      />
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      </div>

      {/* Bottom Grid: Recent Scans Table + Storage/Cache Runtime */}
      <div className="grid grid-cols-1 gap-6 lg:grid-cols-12">
        <div className="rounded-xl border border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900 lg:col-span-8 overflow-hidden">
          <div className="flex items-center justify-between border-b border-slate-200 px-5 py-3.5 dark:border-slate-800">
            <h2 className="text-sm font-semibold text-slate-900 dark:text-slate-100">
              {t('recentScansTitle')}
            </h2>
            <button
              type="button"
              onClick={() => onNavigate('verify')}
              className="text-xs font-medium text-blue-700 hover:underline dark:text-blue-400"
            >
              {t('navVerify')}
            </button>
          </div>
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead>
                <tr className="border-b border-slate-100 text-slate-500 dark:border-slate-800 dark:text-slate-400">
                  <th className="px-5 py-2.5 font-medium">{lang === 'zh-CN' ? '防伪码' : 'Serial Code'}</th>
                  <th className="px-4 py-2.5 font-medium">{lang === 'zh-CN' ? '判定结果' : 'Outcome'}</th>
                  <th className="px-4 py-2.5 font-medium">GeoIP</th>
                  <th className="px-4 py-2.5 font-medium text-right">{lang === 'zh-CN' ? '时间' : 'Time'}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100 dark:divide-slate-800/80">
                {data.recentScans.map((row) => (
                  <tr key={row.id} className="hover:bg-slate-50/70 dark:hover:bg-slate-800/40">
                    <td className="px-5 py-2.5 font-mono text-slate-900 dark:text-slate-100 whitespace-nowrap">
                      {row.code}
                    </td>
                    <td className="px-4 py-2.5 whitespace-nowrap">
                      <span
                        className={
                          row.outcome === 'FIRST_GENUINE'
                            ? 'font-medium text-emerald-700 dark:text-emerald-400'
                            : row.outcome === 'REPEAT_SCAN'
                              ? 'font-medium text-amber-700 dark:text-amber-400'
                              : 'font-medium text-rose-700 dark:text-rose-400'
                        }
                      >
                        {t(`outcome_${row.outcome}`)}
                      </span>
                    </td>
                    <td className="px-4 py-2.5 text-slate-600 dark:text-slate-300 whitespace-nowrap">
                      {row.country} / {row.city}
                    </td>
                    <td className="px-4 py-2.5 text-right font-mono text-slate-500 dark:text-slate-400 tabular-nums whitespace-nowrap">
                      {new Date(row.scannedAt).toLocaleTimeString()}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>

        {/* Storage & Cache Runtime Panel */}
        <div className="space-y-4 lg:col-span-4">
          <div className="rounded-xl border border-slate-200 bg-white p-5 dark:border-slate-800 dark:bg-slate-900">
            <h2 className="mb-4 text-sm font-semibold text-slate-900 dark:text-slate-100">
              {t('infraTitle')}
            </h2>
            <dl className="space-y-3.5 text-xs">
              <div className="flex items-start justify-between gap-2">
                <dt className="flex items-center gap-2 text-slate-500 dark:text-slate-400">
                  <Database className="h-3.5 w-3.5" />
                  <span>{lang === 'zh-CN' ? '数据库引擎' : 'Database Engine'}</span>
                </dt>
                <dd className="font-mono font-medium text-slate-900 dark:text-slate-100">
                  {data.infrastructure.dbDriver === 'sqlite3' ? 'SQLite3 (WAL)' : 'MySQL 8'}
                </dd>
              </div>
              <div className="flex items-start justify-between gap-2">
                <dt className="flex items-center gap-2 text-slate-500 dark:text-slate-400">
                  <HardDrive className="h-3.5 w-3.5" />
                  <span>{lang === 'zh-CN' ? '缓存加速层' : 'Cache Layer'}</span>
                </dt>
                <dd className="font-mono font-medium text-slate-900 dark:text-slate-100">
                  {data.infrastructure.redisFallbackActive ? 'SQL Cache (Fallback)' : 'Redis Primary'}
                </dd>
              </div>
              <div className="flex items-start justify-between gap-2 border-t border-slate-100 pt-3 dark:border-slate-800">
                <dt className="text-slate-500 dark:text-slate-400">
                  {lang === 'zh-CN' ? '最近一次备份' : 'Latest Backup'}
                </dt>
                <dd className="text-right font-mono text-slate-700 dark:text-slate-300 tabular-nums">
                  {data.infrastructure.latestBackup ? (
                    <>
                      <div className="truncate max-w-[180px]">{data.infrastructure.latestBackup.filename}</div>
                      <div className="text-[11px] text-slate-400">
                        {(data.infrastructure.latestBackup.sizeBytes / 1024).toFixed(1)} KB
                      </div>
                    </>
                  ) : (
                    '-'
                  )}
                </dd>
              </div>
            </dl>
          </div>

          {data.openAlerts.length > 0 && (
            <div className="rounded-xl border border-amber-200 bg-white p-5 dark:border-amber-900/60 dark:bg-slate-900">
              <div className="mb-3 flex items-center justify-between">
                <span className="flex items-center gap-1.5 text-sm font-semibold text-amber-800 dark:text-amber-300">
                  <ShieldAlert className="h-4 w-4" />
                  {t('kpiOpenRisk')}
                </span>
                <button
                  type="button"
                  onClick={() => onNavigate('risk')}
                  className="text-xs font-medium text-blue-700 hover:underline dark:text-blue-400"
                >
                  {lang === 'zh-CN' ? '全部' : 'View All'}
                </button>
              </div>
              <ul className="space-y-2.5 text-xs">
                {data.openAlerts.slice(0, 3).map((a) => (
                  <li key={a.id} className="border-t border-slate-100 pt-2 first:border-0 first:pt-0 dark:border-slate-800">
                    <div className="font-mono font-medium text-slate-900 dark:text-slate-100">{a.code}</div>
                    <div className="mt-0.5 text-slate-500 dark:text-slate-400">{a.detail}</div>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
