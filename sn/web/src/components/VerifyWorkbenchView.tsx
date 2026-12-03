import React, { useState } from 'react';
import { Flame, Search, ShieldAlert } from 'lucide-react';
import type { Language, VerifyResponse } from '../core/types';
import { useT } from '../i18n/translations';
import { apiFetch } from '../lib/api';
import { useToast } from './ToastProvider';
import { VerifyResultCard } from './VerifyResultCard';

interface VerifyWorkbenchProps {
  lang: Language;
  geoPresets: Array<{ ip: string; label: string }>;
  demoSamples: {
    freshGenuine: string | null;
    repeatRisk: string | null;
    unactivated: string | null;
    revoked: string | null;
    forgedExample: string;
  };
}

export function VerifyWorkbenchView({ lang, geoPresets, demoSamples }: VerifyWorkbenchProps) {
  const t = useT(lang);
  const toast = useToast();

  const [code, setCode] = useState(demoSamples.freshGenuine || '');
  const [regionOverride, setRegionOverride] = useState(geoPresets[0]?.label || 'CN / Shanghai');
  const [deviceHash, setDeviceHash] = useState('device-mobile-01');
  const [ipOverride, setIpOverride] = useState(geoPresets[0]?.ip || '116.228.89.14');
  const [loading, setLoading] = useState(false);
  const [bursting, setBursting] = useState(false);
  const [result, setResult] = useState<VerifyResponse | null>(null);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const handleVerify = async (e?: React.FormEvent, customCode?: string) => {
    if (e) e.preventDefault();
    const target = (customCode ?? code).trim();
    if (!target) {
      setErrorMsg(lang === 'zh-CN' ? '请输入防伪码或 GS1 链接' : 'Serial code is required');
      return;
    }
    setErrorMsg(null);
    setLoading(true);
    try {
      const res = await apiFetch<VerifyResponse>('/api/verify', {
        method: 'POST',
        body: { code: target, regionOverride, ipOverride, deviceHash },
      });
      setResult(res);
      if (res.outcome === 'FIRST_GENUINE') {
        toast.success(`${t('outcome_FIRST_GENUINE')} · ${res.code}`);
      } else if (res.outcome === 'REPEAT_SCAN') {
        toast.warning(`${t('outcome_REPEAT_SCAN')} (${res.scanCount})`);
      } else {
        toast.error(`${t(`outcome_${res.outcome}`)} · ${res.code}`);
      }
    } catch (err: any) {
      setErrorMsg(err.message);
      toast.error(err.message);
    } finally {
      setLoading(false);
    }
  };

  const handleBurstRateLimit = async () => {
    setBursting(true);
    try {
      const res = await apiFetch<{ ip: string; requestsSent: number; lastOutcome: string }>(
        '/api/sim/burst-rate-limit',
        { method: 'POST', body: { code: code || demoSamples.freshGenuine } }
      );
      toast.warning(
        lang === 'zh-CN'
          ? `已从 ${res.ip} 连续发起 ${res.requestsSent} 次请求，触发 ${res.lastOutcome}`
          : `Sent ${res.requestsSent} burst requests from ${res.ip} -> ${res.lastOutcome}`
      );
      const check = await apiFetch<VerifyResponse>('/api/verify', {
        method: 'POST',
        body: { code: code || demoSamples.freshGenuine || 'SN-FAKE-0000-0000-00', ipOverride: res.ip, regionOverride: 'US / San Jose' },
      });
      setResult(check);
    } catch (err: any) {
      toast.error(err.message);
    } finally {
      setBursting(false);
    }
  };

  const samples = [
    { label: t('sampleFresh'), code: demoSamples.freshGenuine },
    { label: t('sampleRisk'), code: demoSamples.repeatRisk },
    { label: t('sampleUnactivated'), code: demoSamples.unactivated },
    { label: t('sampleRevoked'), code: demoSamples.revoked },
    { label: t('sampleForged'), code: demoSamples.forgedExample },
  ].filter((x): x is { label: string; code: string } => Boolean(x.code));

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-xl font-bold tracking-tight text-slate-900 dark:text-slate-100">
            {t('navVerify')}
          </h1>
          <p className="mt-0.5 text-sm text-slate-500 dark:text-slate-400">
            {lang === 'zh-CN'
              ? '支持 6 态验真测试，可切换 GeoIP 地域与设备指纹验证多地域（>=2）/多设备（>=4）高危风控与 IP 30次/60秒频控。'
              : 'Simulate GeoIP regions, devices, and IP bursts to verify 6-state outcomes and automated risk rules.'}
          </p>
        </div>

        <button
          type="button"
          disabled={bursting}
          onClick={handleBurstRateLimit}
          className="inline-flex items-center gap-2 rounded-lg border border-rose-300 bg-rose-50 px-3.5 py-2 text-xs font-medium text-rose-800 transition-colors hover:bg-rose-100 whitespace-nowrap dark:border-rose-900 dark:bg-rose-950/40 dark:text-rose-300 dark:hover:bg-rose-950/70"
        >
          <Flame className="h-3.5 w-3.5" />
          {bursting ? t('loading') : t('simBurstBtn')}
        </button>
      </div>

      <div className="rounded-xl border border-slate-200 bg-white p-6 dark:border-slate-800 dark:bg-slate-900">
        <form onSubmit={(e) => void handleVerify(e)} className="space-y-4">
          <div className="space-y-1.5">
            <label htmlFor="wb-code" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
              {lang === 'zh-CN' ? '防伪码或 GS1 Digital Link URI' : 'Serial Code / GS1 URI'}
            </label>
            <input
              id="wb-code"
              type="text"
              value={code}
              onChange={(e) => setCode(e.target.value)}
              placeholder={t('codeInputPlaceholder')}
              className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 font-mono text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
            />
            {errorMsg && <p className="text-xs text-rose-600 dark:text-rose-400">{errorMsg}</p>}
          </div>

          <div className="space-y-1.5">
            <label htmlFor="wb-region" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
              {lang === 'zh-CN' ? '模拟来源 GeoIP 地域' : 'Simulated GeoIP Region'}
            </label>
            <select
              id="wb-region"
              value={regionOverride}
              onChange={(e) => {
                setRegionOverride(e.target.value);
                const found = geoPresets.find((g) => g.label === e.target.value);
                if (found) setIpOverride(found.ip);
              }}
              className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
            >
              {geoPresets.map((g) => (
                <option key={g.label} value={g.label}>
                  {g.label} ({g.ip})
                </option>
              ))}
            </select>
          </div>

          <div className="space-y-1.5">
            <label htmlFor="wb-device" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
              {lang === 'zh-CN' ? '模拟扫码终端指纹 (Device Hash)' : 'Simulated Device Fingerprint'}
            </label>
            <input
              id="wb-device"
              type="text"
              value={deviceHash}
              onChange={(e) => setDeviceHash(e.target.value)}
              className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 font-mono text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
            />
          </div>

          <div className="flex flex-wrap items-center gap-3 pt-2">
            <button
              type="submit"
              disabled={loading}
              className="inline-flex items-center gap-2 rounded-lg bg-blue-700 px-5 py-2 text-sm font-medium text-white transition-colors hover:bg-blue-800 disabled:opacity-50 dark:bg-blue-600 dark:hover:bg-blue-500"
            >
              <Search className="h-4 w-4" />
              {loading ? t('loading') : t('verifyNow')}
            </button>

            <button
              type="button"
              onClick={() => setDeviceHash(`device-sim-${Math.random().toString(36).slice(2, 7)}`)}
              className="rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-xs font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200"
            >
              {lang === 'zh-CN' ? '随机切换新设备' : 'Randomize Device'}
            </button>
          </div>

          <div className="border-t border-slate-100 pt-4 dark:border-slate-800">
            <div className="mb-2 text-xs text-slate-500 dark:text-slate-400">{t('quickSamples')}:</div>
            <div className="flex flex-wrap gap-2">
              {samples.map((s) => (
                <button
                  key={s.label}
                  type="button"
                  onClick={() => {
                    setCode(s.code);
                    void handleVerify(undefined, s.code);
                  }}
                  className="rounded-md border border-slate-200 bg-slate-50 px-2.5 py-1.5 text-xs font-medium text-slate-700 transition-colors hover:border-blue-400 hover:text-blue-700 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300"
                >
                  {s.label}
                </button>
              ))}
            </div>
          </div>
        </form>
      </div>

      {result && <VerifyResultCard result={result} lang={lang} />}

      <div className="flex items-center gap-2 text-xs text-slate-500 dark:text-slate-400">
        <ShieldAlert className="h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" />
        <span>{t('riskRulesDesc')}</span>
      </div>
    </div>
  );
}
