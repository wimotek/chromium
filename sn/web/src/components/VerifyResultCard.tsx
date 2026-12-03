import React from 'react';
import {
  AlertOctagon,
  AlertTriangle,
  Ban,
  CheckCircle2,
  Clock,
  Globe2,
  Link2,
  ShieldAlert,
  ShieldCheck,
  ShieldOff,
} from 'lucide-react';
import type { Language, VerifyOutcome, VerifyResponse } from '../core/types';
import { useT } from '../i18n/translations';

interface VerifyResultCardProps {
  result: VerifyResponse;
  lang: Language;
}

const OUTCOME_STYLE: Record<
  VerifyOutcome,
  { border: string; bg: string; titleColor: string; icon: React.ReactNode }
> = {
  FIRST_GENUINE: {
    border: 'border-emerald-200 dark:border-emerald-900',
    bg: 'bg-emerald-50/70 dark:bg-emerald-950/30',
    titleColor: 'text-emerald-800 dark:text-emerald-300',
    icon: <ShieldCheck className="h-6 w-6 shrink-0 text-emerald-600 dark:text-emerald-400" />,
  },
  REPEAT_SCAN: {
    border: 'border-amber-200 dark:border-amber-900',
    bg: 'bg-amber-50/70 dark:bg-amber-950/30',
    titleColor: 'text-amber-800 dark:text-amber-300',
    icon: <AlertTriangle className="h-6 w-6 shrink-0 text-amber-600 dark:text-amber-400" />,
  },
  UNACTIVATED: {
    border: 'border-slate-300 dark:border-slate-700',
    bg: 'bg-slate-100/80 dark:bg-slate-900/70',
    titleColor: 'text-slate-800 dark:text-slate-200',
    icon: <Clock className="h-6 w-6 shrink-0 text-slate-600 dark:text-slate-400" />,
  },
  FORGED: {
    border: 'border-rose-200 dark:border-rose-900',
    bg: 'bg-rose-50/70 dark:bg-rose-950/30',
    titleColor: 'text-rose-800 dark:text-rose-300',
    icon: <AlertOctagon className="h-6 w-6 shrink-0 text-rose-600 dark:text-rose-400" />,
  },
  REVOKED: {
    border: 'border-rose-200 dark:border-rose-900',
    bg: 'bg-rose-50/60 dark:bg-rose-950/25',
    titleColor: 'text-rose-800 dark:text-rose-300',
    icon: <Ban className="h-6 w-6 shrink-0 text-rose-600 dark:text-rose-400" />,
  },
  RATE_LIMITED: {
    border: 'border-rose-300 dark:border-rose-800',
    bg: 'bg-rose-50/80 dark:bg-rose-950/40',
    titleColor: 'text-rose-900 dark:text-rose-200',
    icon: <ShieldOff className="h-6 w-6 shrink-0 text-rose-600 dark:text-rose-400" />,
  },
};

export function VerifyResultCard({ result, lang }: VerifyResultCardProps) {
  const t = useT(lang);
  const st = OUTCOME_STYLE[result.outcome];

  return (
    <div
      data-testid="verify-result-card"
      data-outcome={result.outcome}
      className={`rounded-xl border ${st.border} bg-white dark:bg-slate-900 overflow-hidden`}
    >
      <div className={`flex items-start gap-3.5 border-b border-slate-200/80 dark:border-slate-800 px-5 py-4 ${st.bg}`}>
        {st.icon}
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h3 className={`text-base font-semibold ${st.titleColor}`}>
              {t(`outcome_${result.outcome}`)}
            </h3>
            <span className="font-mono text-xs text-slate-600 dark:text-slate-400 tabular-nums">
              {result.code}
            </span>
          </div>
          <p className="mt-1 text-sm text-slate-700 dark:text-slate-300">
            {t(`outcomeDesc_${result.outcome}`)}
          </p>
          {result.riskFlagged && (
            <div className="mt-2.5 flex items-center gap-2 text-xs font-medium text-rose-700 dark:text-rose-400">
              <ShieldAlert className="h-4 w-4 shrink-0" />
              <span>
                {lang === 'zh-CN'
                  ? `高危风控预警已触发：${result.riskReasons.join(' / ') || '异常扫码行为'}`
                  : `High-Risk Alert Active: ${result.riskReasons.join(' / ') || 'Anomalous scan pattern'}`}
              </span>
            </div>
          )}
        </div>
      </div>

      <div className="divide-y divide-slate-100 dark:divide-slate-800/80 px-5 py-4 text-sm">
        {/* Verification metrics row */}
        <div className="grid grid-cols-2 gap-4 pb-4 sm:grid-cols-4">
          <div>
            <div className="text-xs text-slate-500 dark:text-slate-400">
              {lang === 'zh-CN' ? '校验位验证' : lang === 'ja-JP' ? 'チェックディジット' : 'Check-Digit'}
            </div>
            <div className="mt-1 flex items-center gap-1.5 font-medium text-slate-900 dark:text-slate-100">
              {result.validChecksum ? (
                <>
                  <CheckCircle2 className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" />
                  <span>{lang === 'zh-CN' ? '数学通过' : 'Valid'}</span>
                </>
              ) : (
                <>
                  <AlertOctagon className="h-3.5 w-3.5 text-rose-600 dark:text-rose-400" />
                  <span>{lang === 'zh-CN' ? '已拦截' : 'Invalid'}</span>
                </>
              )}
            </div>
          </div>

          <div>
            <div className="text-xs text-slate-500 dark:text-slate-400">
              {lang === 'zh-CN' ? '累计扫码次数' : lang === 'ja-JP' ? '累計スキャン回数' : 'Total Scans'}
            </div>
            <div className="mt-1 font-mono font-semibold text-slate-900 dark:text-slate-100 tabular-nums">
              {result.scanCount}
            </div>
          </div>

          <div>
            <div className="text-xs text-slate-500 dark:text-slate-400">
              {lang === 'zh-CN' ? '首次扫码地域' : lang === 'ja-JP' ? '初回地域' : 'First Scan Region'}
            </div>
            <div className="mt-1 flex items-center gap-1.5 text-slate-900 dark:text-slate-100">
              <Globe2 className="h-3.5 w-3.5 shrink-0 text-slate-400" />
              <span className="truncate">{result.firstScanRegion || result.currentRegion || '-'}</span>
            </div>
          </div>

          <div>
            <div className="text-xs text-slate-500 dark:text-slate-400">
              {lang === 'zh-CN' ? '首次扫码时间' : lang === 'ja-JP' ? '初回スキャン日時' : 'First Scan Time'}
            </div>
            <div className="mt-1 font-mono text-xs text-slate-700 dark:text-slate-300 tabular-nums">
              {result.firstScanAt ? new Date(result.firstScanAt).toLocaleString() : '-'}
            </div>
          </div>
        </div>

        {/* Product & GS1 metadata */}
        {result.product && (
          <div className="py-4">
            <div className="flex flex-wrap items-baseline justify-between gap-2">
              <div>
                <div className="text-xs text-slate-500 dark:text-slate-400">{result.product.brand}</div>
                <div className="text-base font-semibold text-slate-900 dark:text-slate-100">
                  {result.product.name}
                </div>
              </div>
              <div className="flex flex-wrap items-center gap-2 text-xs text-slate-500 dark:text-slate-400 font-mono tabular-nums">
                <span>GTIN {result.product.gtin}</span>
                <span aria-hidden="true">·</span>
                <span>Batch {result.product.batchNo}</span>
                {result.product.origin && (
                  <>
                    <span aria-hidden="true">·</span>
                    <span>{result.product.origin}</span>
                  </>
                )}
              </div>
            </div>
            {result.gs1DigitalLink && (
              <div className="mt-2.5 flex items-center gap-2 text-xs text-slate-600 dark:text-slate-400">
                <Link2 className="h-3.5 w-3.5 shrink-0 text-blue-600 dark:text-blue-400" />
                <span className="truncate font-mono">{result.gs1DigitalLink}</span>
              </div>
            )}
          </div>
        )}

        {/* OpenEPCIS 2.0 Traceability Timeline */}
        {result.epcisEvents.length > 0 && (
          <div className="pt-4">
            <div className="mb-3 text-xs font-semibold text-slate-600 dark:text-slate-300">
              {lang === 'zh-CN'
                ? 'OpenEPCIS 2.0 供应链溯源履历'
                : lang === 'ja-JP'
                  ? 'OpenEPCIS 2.0 サプライチェーン履歴'
                  : 'OpenEPCIS 2.0 Provenance Timeline'}
            </div>
            <ol className="space-y-3">
              {result.epcisEvents.map((ev) => (
                <li key={ev.id} className="flex items-start justify-between gap-4 text-xs">
                  <div className="min-w-0">
                    <div className="font-medium text-slate-900 dark:text-slate-100">
                      {ev.bizStep} <span className="text-slate-400">/</span> {ev.disposition}
                    </div>
                    <div className="mt-0.5 text-slate-500 dark:text-slate-400">
                      {ev.bizLocation} · {ev.actor}
                      {ev.note ? ` — ${ev.note}` : ''}
                    </div>
                  </div>
                  <div className="shrink-0 font-mono text-slate-500 dark:text-slate-400 tabular-nums">
                    {new Date(ev.eventTime).toLocaleDateString()}
                  </div>
                </li>
              ))}
            </ol>
          </div>
        )}
      </div>
    </div>
  );
}
