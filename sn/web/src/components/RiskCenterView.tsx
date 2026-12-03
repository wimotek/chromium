import React, { useCallback, useEffect, useState } from 'react';
import { Ban, CheckCircle2, RefreshCw, RotateCcw, ShieldAlert } from 'lucide-react';
import type { Language, RiskAlert } from '../core/types';
import { useT } from '../i18n/translations';
import { apiFetch } from '../lib/api';
import { useToast } from './ToastProvider';

interface RiskPayload {
  alerts: RiskAlert[];
  rateLimitActiveIps: Array<{ ip: string; count: number }>;
  thresholds: {
    regionThreshold: number;
    deviceThreshold: number;
    rateLimitMaxReq: number;
    rateLimitWindowSec: number;
  };
}

export function RiskCenterView({ lang }: { lang: Language }) {
  const t = useT(lang);
  const toast = useToast();
  const [data, setData] = useState<RiskPayload | null>(null);
  const [loading, setLoading] = useState(true);
  const [statusFilter, setStatusFilter] = useState<'all' | 'open' | 'resolved'>('all');

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await apiFetch<RiskPayload>('/api/risk/alerts');
      setData(res);
    } catch (err: any) {
      toast.error(err.message || 'Failed to load risk alerts');
    } finally {
      setLoading(false);
    }
  }, [toast]);

  useEffect(() => {
    void load();
  }, [load]);

  const handleAction = async (id: string, status: 'resolved' | 'acknowledged', revokeCode = false) => {
    try {
      await apiFetch(`/api/risk/alerts/${id}`, {
        method: 'PATCH',
        body: { status, revokeCode },
      });
      toast.success(
        revokeCode
          ? lang === 'zh-CN'
            ? '已处置告警并作废涉险防伪码'
            : 'Alert resolved and code revoked'
          : lang === 'zh-CN'
            ? '预警状态已更新'
            : 'Alert updated'
      );
      await load();
    } catch (err: any) {
      toast.error(err.message);
    }
  };

  const handleResetRateLimit = async () => {
    try {
      await apiFetch('/api/risk/rate-limit/reset', { method: 'POST' });
      toast.success(lang === 'zh-CN' ? '已清空所有 IP 滑动窗口频控计数' : 'Rate-limit counters cleared');
      await load();
    } catch (err: any) {
      toast.error(err.message);
    }
  };

  const alerts = (data?.alerts ?? []).filter((a) =>
    statusFilter === 'all' ? true : a.status === statusFilter
  );

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-xl font-bold tracking-tight text-slate-900 dark:text-slate-100">
            {t('navRisk')}
          </h1>
          <p className="mt-0.5 text-sm text-slate-500 dark:text-slate-400">{t('riskRulesDesc')}</p>
        </div>
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => void handleResetRateLimit()}
            className="inline-flex items-center gap-1.5 rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-xs font-medium text-slate-800 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200"
          >
            <RotateCcw className="h-3.5 w-3.5" />
            {t('resetRateLimit')}
          </button>
          <button
            type="button"
            onClick={() => void load()}
            className="inline-flex items-center gap-1.5 rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-xs font-medium text-slate-800 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            {t('refresh')}
          </button>
        </div>
      </div>

      {/* Policy Threshold Strip */}
      {data && (
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
          <div className="rounded-xl border border-slate-200 bg-white p-4 dark:border-slate-800 dark:bg-slate-900">
            <div className="text-xs text-slate-500 dark:text-slate-400">
              {lang === 'zh-CN' ? '异地扫码高危阈值' : 'Multi-Region Threshold'}
            </div>
            <div className="mt-1 font-mono text-lg font-bold text-slate-900 dark:text-slate-100 tabular-nums">
              ≥ {data.thresholds.regionThreshold} {lang === 'zh-CN' ? '个地域' : 'regions'}
            </div>
          </div>
          <div className="rounded-xl border border-slate-200 bg-white p-4 dark:border-slate-800 dark:bg-slate-900">
            <div className="text-xs text-slate-500 dark:text-slate-400">
              {lang === 'zh-CN' ? '多终端扫码高危阈值' : 'Multi-Device Threshold'}
            </div>
            <div className="mt-1 font-mono text-lg font-bold text-slate-900 dark:text-slate-100 tabular-nums">
              ≥ {data.thresholds.deviceThreshold} {lang === 'zh-CN' ? '台设备' : 'devices'}
            </div>
          </div>
          <div className="rounded-xl border border-slate-200 bg-white p-4 dark:border-slate-800 dark:bg-slate-900">
            <div className="text-xs text-slate-500 dark:text-slate-400">
              {lang === 'zh-CN' ? '单 IP 滑动窗口频控' : 'IP Sliding Window Quota'}
            </div>
            <div className="mt-1 font-mono text-lg font-bold text-slate-900 dark:text-slate-100 tabular-nums">
              {data.thresholds.rateLimitMaxReq} req / {data.thresholds.rateLimitWindowSec}s
            </div>
          </div>
        </div>
      )}

      {/* Alerts Table */}
      <div className="rounded-xl border border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900 overflow-hidden">
        <div className="flex items-center justify-between border-b border-slate-200 px-5 py-3 dark:border-slate-800">
          <div className="flex items-center gap-2 text-sm font-semibold text-slate-900 dark:text-slate-100">
            <ShieldAlert className="h-4 w-4 text-rose-600 dark:text-rose-400" />
            <span>{lang === 'zh-CN' ? '高危风控预警列表' : 'High-Risk Anomaly Alerts'}</span>
          </div>
          <div className="flex items-center rounded-lg bg-slate-100 p-0.5 dark:bg-slate-800">
            {(['all', 'open', 'resolved'] as const).map((s) => (
              <button
                key={s}
                type="button"
                onClick={() => setStatusFilter(s)}
                className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors ${
                  statusFilter === s
                    ? 'bg-white text-slate-900 shadow-xs dark:bg-slate-700 dark:text-white'
                    : 'text-slate-600 dark:text-slate-400'
                }`}
              >
                {t(s)}
              </button>
            ))}
          </div>
        </div>

        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead>
              <tr className="border-b border-slate-100 bg-slate-50/70 text-slate-500 dark:border-slate-800 dark:bg-slate-900/60 dark:text-slate-400">
                <th className="px-5 py-2.5 font-medium">{lang === 'zh-CN' ? '防伪码 / 产品' : 'Code / Product'}</th>
                <th className="px-3 py-2.5 font-medium">{lang === 'zh-CN' ? '触发原因' : 'Trigger'}</th>
                <th className="px-3 py-2.5 font-medium">{lang === 'zh-CN' ? '地域 / 设备数' : 'Regions / Devices'}</th>
                <th className="px-3 py-2.5 font-medium">{lang === 'zh-CN' ? '状态' : 'Status'}</th>
                <th className="px-5 py-2.5 font-medium text-right">{lang === 'zh-CN' ? '处置操作' : 'Actions'}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100 dark:divide-slate-800/80">
              {alerts.length === 0 ? (
                <tr>
                  <td colSpan={5} className="px-5 py-8 text-center text-slate-500">
                    {t('noData')}
                  </td>
                </tr>
              ) : (
                alerts.map((a) => (
                  <tr key={a.id} className="hover:bg-slate-50/60 dark:hover:bg-slate-800/40">
                    <td className="px-5 py-3">
                      <div className="font-mono font-medium text-slate-900 dark:text-slate-100">{a.code}</div>
                      <div className="text-[11px] text-slate-500 dark:text-slate-400">
                        {a.productName} · {a.batchNo}
                      </div>
                    </td>
                    <td className="px-3 py-3 max-w-xs">
                      <div className="font-medium text-rose-700 dark:text-rose-400">{a.reason}</div>
                      <div className="mt-0.5 text-slate-600 dark:text-slate-400">{a.detail}</div>
                    </td>
                    <td className="px-3 py-3 font-mono text-slate-700 dark:text-slate-300 tabular-nums whitespace-nowrap">
                      {a.regionCount} regions · {a.deviceCount} devices
                    </td>
                    <td className="px-3 py-3 whitespace-nowrap">
                      <span
                        className={
                          a.status === 'open'
                            ? 'font-medium text-rose-700 dark:text-rose-400'
                            : 'font-medium text-emerald-700 dark:text-emerald-400'
                        }
                      >
                        {t(a.status)}
                      </span>
                    </td>
                    <td className="px-5 py-3 text-right whitespace-nowrap">
                      {a.status !== 'resolved' ? (
                        <div className="inline-flex items-center gap-1.5">
                          <button
                            type="button"
                            onClick={() => void handleAction(a.id, 'resolved', false)}
                            className="inline-flex items-center gap-1 rounded-md border border-slate-300 bg-white px-2.5 py-1 text-xs font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200"
                          >
                            <CheckCircle2 className="h-3.5 w-3.5 text-emerald-600" />
                            {t('resolveAlert')}
                          </button>
                          <button
                            type="button"
                            onClick={() => void handleAction(a.id, 'resolved', true)}
                            className="inline-flex items-center gap-1 rounded-md border border-rose-300 bg-rose-50 px-2.5 py-1 text-xs font-medium text-rose-800 hover:bg-rose-100 dark:border-rose-900 dark:bg-rose-950/50 dark:text-rose-300"
                          >
                            <Ban className="h-3.5 w-3.5" />
                            {t('resolveAndRevoke')}
                          </button>
                        </div>
                      ) : (
                        <span className="font-mono text-[11px] text-slate-400">
                          {a.resolvedBy || 'system'}
                        </span>
                      )}
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* Active IP Sliding-Window Buckets */}
      {data && data.rateLimitActiveIps.length > 0 && (
        <div className="rounded-xl border border-slate-200 bg-white p-5 dark:border-slate-800 dark:bg-slate-900">
          <h2 className="mb-3 text-sm font-semibold text-slate-900 dark:text-slate-100">
            {lang === 'zh-CN' ? '当前窗口活跃 IP 频控监视' : 'Active IP Rate-Limit Window'}
          </h2>
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
            {data.rateLimitActiveIps.map((item) => (
              <div
                key={item.ip}
                className="flex items-center justify-between rounded-lg border border-slate-200 px-3.5 py-2 text-xs dark:border-slate-800"
              >
                <span className="font-mono text-slate-800 dark:text-slate-200">{item.ip}</span>
                <span
                  className={`font-mono font-semibold tabular-nums ${
                    item.count >= data.thresholds.rateLimitMaxReq
                      ? 'text-rose-600 dark:text-rose-400'
                      : 'text-slate-600 dark:text-slate-400'
                  }`}
                >
                  {item.count} / {data.thresholds.rateLimitMaxReq}
                </span>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}
