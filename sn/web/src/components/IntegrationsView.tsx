import React, { useCallback, useEffect, useState } from 'react';
import { Copy, Key, Play, Plus, Send, Terminal, Trash2, Webhook } from 'lucide-react';
import type { ApiKeyRecord, Language, WebhookConfig } from '../core/types';
import { useT } from '../i18n/translations';
import { apiFetch } from '../lib/api';
import { useToast } from './ToastProvider';

export function IntegrationsView({ lang }: { lang: Language }) {
  const t = useT(lang);
  const toast = useToast();

  const [apiKeys, setApiKeys] = useState<ApiKeyRecord[]>([]);
  const [webhooks, setWebhooks] = useState<WebhookConfig[]>([]);
  const [issuerUrl, setIssuerUrl] = useState(window.location.origin);

  // Create API Key
  const [keyName, setKeyName] = useState('');
  const [freshKey, setFreshKey] = useState<string | null>(null);

  // Create Webhook
  const [whName, setWhName] = useState('');
  const [whUrl, setWhUrl] = useState('https://erp.example.com/hooks/sn');
  const [whError, setWhError] = useState<string | null>(null);

  // MCP Live Playground
  const [mcpMethod, setMcpMethod] = useState<'tools/list' | 'verify_sn_code' | 'get_risk_alerts'>('tools/list');
  const [mcpCodeArg, setMcpCodeArg] = useState('SN-FAKE-9999-8888-00');
  const [mcpOutput, setMcpOutput] = useState<string>('');
  const [mcpRunning, setMcpRunning] = useState(false);

  const load = useCallback(async () => {
    try {
      const res = await apiFetch<{
        apiKeys: ApiKeyRecord[];
        webhooks: WebhookConfig[];
        issuerUrl: string;
      }>('/api/integrations');
      setApiKeys(res.apiKeys);
      setWebhooks(res.webhooks);
      setIssuerUrl(res.issuerUrl || window.location.origin);
    } catch (err: any) {
      toast.error(err.message);
    }
  }, [toast]);

  useEffect(() => {
    void load();
  }, [load]);

  const handleCreateKey = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!keyName.trim()) return;
    try {
      const res = await apiFetch<{ plaintextKey: string }>('/api/integrations/api-keys', {
        method: 'POST',
        body: { name: keyName, scopes: ['verify:read', 'codes:generate', 'epcis:write', 'mcp:invoke'] },
      });
      setFreshKey(res.plaintextKey);
      setKeyName('');
      toast.success(lang === 'zh-CN' ? 'API 密钥已创建，请立即复制保存' : 'API key created');
      await load();
    } catch (err: any) {
      toast.error(err.message);
    }
  };

  const handleDeleteKey = async (id: string) => {
    try {
      await apiFetch(`/api/integrations/api-keys/${id}`, { method: 'DELETE' });
      toast.success(lang === 'zh-CN' ? 'API 密钥已吊销' : 'API key revoked');
      await load();
    } catch (err: any) {
      toast.error(err.message);
    }
  };

  const handleCreateWebhook = async (e: React.FormEvent) => {
    e.preventDefault();
    setWhError(null);
    try {
      await apiFetch('/api/integrations/webhooks', {
        method: 'POST',
        body: { name: whName, url: whUrl, events: ['risk.high', 'scan.forged', 'code.first_scan'] },
      });
      setWhName('');
      toast.success(lang === 'zh-CN' ? 'Webhook 已添加' : 'Webhook created');
      await load();
    } catch (err: any) {
      setWhError(err.message);
    }
  };

  const handleTestWebhook = async (id: string) => {
    try {
      const res = await apiFetch<{ statusCode: number; signatureHeader: string }>(
        `/api/integrations/webhooks/${id}/test`,
        { method: 'POST' }
      );
      toast.success(`HTTP ${res.statusCode} · ${res.signatureHeader.slice(0, 26)}...`);
      await load();
    } catch (err: any) {
      toast.error(err.message);
    }
  };

  const handleDeleteWebhook = async (id: string) => {
    try {
      await apiFetch(`/api/integrations/webhooks/${id}`, { method: 'DELETE' });
      toast.success(lang === 'zh-CN' ? 'Webhook 已删除' : 'Webhook deleted');
      await load();
    } catch (err: any) {
      toast.error(err.message);
    }
  };

  const runMcpTest = async () => {
    setMcpRunning(true);
    try {
      const payload =
        mcpMethod === 'tools/list'
          ? { jsonrpc: '2.0', id: 1, method: 'tools/list' }
          : mcpMethod === 'verify_sn_code'
            ? {
                jsonrpc: '2.0',
                id: 2,
                method: 'tools/call',
                params: { name: 'verify_sn_code', arguments: { code: mcpCodeArg } },
              }
            : {
                jsonrpc: '2.0',
                id: 3,
                method: 'tools/call',
                params: { name: 'get_risk_alerts', arguments: {} },
              };

      const res = await apiFetch<any>('/api/mcp', { method: 'POST', body: payload });
      setMcpOutput(JSON.stringify(res, null, 2));
      toast.success(`MCP ${mcpMethod} OK`);
    } catch (err: any) {
      toast.error(err.message);
    } finally {
      setMcpRunning(false);
    }
  };

  const aiIntegrationPrompt = `You are integrating the SN Enterprise Anti-Counterfeit & GS1 Traceability API into our web store / ERP / mobile app.

Base URL: ${issuerUrl}
1. Public Anti-Counterfeit Verify Endpoint:
   POST ${issuerUrl}/api/verify
   Body: { "code": "SN-XXXX-XXXX-XXXX-CC" }
   Returns 6 deterministic outcomes:
   - FIRST_GENUINE (authentic first scan)
   - REPEAT_SCAN (includes firstScanAt, firstScanRegion, scanCount, riskFlagged)
   - UNACTIVATED (valid checksum, not yet shipped)
   - FORGED (failed O(1) Crockford Base32 check-digit or unknown)
   - REVOKED (recalled / voided)
   - RATE_LIMITED (exceeded 30 req / 60s IP quota)

2. GS1 Digital Link Resolver:
   GET ${issuerUrl}/01/{gtin}/21/{serial} (Accept: application/json)

3. MCP (Model Context Protocol) JSON-RPC 2.0 Server for AI Agents:
   POST ${issuerUrl}/api/mcp
   Methods: "initialize", "tools/list", "tools/call" (tools: verify_sn_code, query_epcis_events, get_risk_alerts)

Task: Generate a clean verification widget/service with proper UI states for all 6 outcomes, displaying firstScanAt, firstScanRegion, scanCount, OpenEPCIS provenance timeline, and high-risk alerts.`;

  const embedSnippet = `<!-- SN Anti-Counterfeit Verification Widget -->
<script>
async function verifySNCode(code) {
  const res = await fetch("${issuerUrl}/api/verify", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ code })
  });
  return res.json();
}
</script>`;

  const copyText = (text: string) => {
    void navigator.clipboard.writeText(text);
    toast.success(t('copied'));
  };

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-xl font-bold tracking-tight text-slate-900 dark:text-slate-100">
          {t('navIntegrations')}
        </h1>
        <p className="mt-0.5 text-sm text-slate-500 dark:text-slate-400">
          {lang === 'zh-CN'
            ? '企业 ERP/WMS API 密钥、HMAC-SHA256 Webhook、AI Agent MCP 接口与开箱即用 AI 集成提示词'
            : 'Enterprise ERP API keys, HMAC Webhooks, live MCP JSON-RPC 2.0 server, and AI integration prompts'}
        </p>
      </div>

      {/* API Keys */}
      <section className="rounded-xl border border-slate-200 bg-white p-6 dark:border-slate-800 dark:bg-slate-900 space-y-4">
        <div className="flex items-center gap-2 text-sm font-semibold text-slate-900 dark:text-slate-100">
          <Key className="h-4 w-4 text-blue-600 dark:text-blue-400" />
          <h2>{t('apiKeysTitle')}</h2>
        </div>

        <form onSubmit={handleCreateKey} className="flex flex-wrap items-end gap-3">
          <div className="space-y-1 flex-1 min-w-[260px]">
            <label htmlFor="api-key-name" className="block text-xs font-medium text-slate-600 dark:text-slate-400">
              {lang === 'zh-CN' ? '密钥用途名称（如 ERP / 小程序 / Agent）' : 'Key Name (e.g. ERP / Agent)'}
            </label>
            <input
              id="api-key-name"
              type="text"
              required
              value={keyName}
              onChange={(e) => setKeyName(e.target.value)}
              placeholder="ERP Production Connector"
              className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
            />
          </div>
          <button
            type="submit"
            className="inline-flex items-center gap-1.5 rounded-lg bg-blue-700 px-4 py-2 text-xs font-medium text-white hover:bg-blue-800 whitespace-nowrap dark:bg-blue-600"
          >
            <Plus className="h-3.5 w-3.5" />
            {t('create')}
          </button>
        </form>

        {freshKey && (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-emerald-200 bg-emerald-50 px-4 py-3 text-xs dark:border-emerald-900 dark:bg-emerald-950/40">
            <div className="font-mono text-emerald-900 dark:text-emerald-200 break-all">{freshKey}</div>
            <button
              type="button"
              onClick={() => copyText(freshKey)}
              className="inline-flex items-center gap-1 rounded border border-emerald-300 bg-white px-2.5 py-1 font-medium text-emerald-800 dark:border-emerald-800 dark:bg-slate-900 dark:text-emerald-300"
            >
              <Copy className="h-3 w-3" />
              {t('copy')}
            </button>
          </div>
        )}

        <div className="divide-y divide-slate-100 border-t border-slate-100 pt-2 dark:divide-slate-800 dark:border-slate-800">
          {apiKeys.map((k) => (
            <div key={k.id} className="flex items-center justify-between gap-3 py-2.5 text-xs">
              <div>
                <div className="font-medium text-slate-900 dark:text-slate-100">{k.name}</div>
                <div className="font-mono text-[11px] text-slate-500">
                  {k.prefix}•••• · {k.scopes.join(', ')} · {k.usageCount} calls
                </div>
              </div>
              <button
                type="button"
                aria-label={`Revoke ${k.name}`}
                onClick={() => void handleDeleteKey(k.id)}
                className="rounded p-1.5 text-rose-600 hover:bg-rose-50 dark:text-rose-400 dark:hover:bg-rose-950/40"
              >
                <Trash2 className="h-3.5 w-3.5" />
              </button>
            </div>
          ))}
        </div>
      </section>

      {/* Webhooks */}
      <section className="rounded-xl border border-slate-200 bg-white p-6 dark:border-slate-800 dark:bg-slate-900 space-y-4">
        <div className="flex items-center gap-2 text-sm font-semibold text-slate-900 dark:text-slate-100">
          <Webhook className="h-4 w-4 text-blue-600 dark:text-blue-400" />
          <h2>{t('webhooksTitle')}</h2>
        </div>

        {whError && (
          <div className="rounded-lg border border-rose-200 bg-rose-50 px-3.5 py-2 text-xs text-rose-700 dark:border-rose-900 dark:bg-rose-950/40 dark:text-rose-300">
            {whError}
          </div>
        )}

        <form onSubmit={handleCreateWebhook} className="space-y-3">
          <div className="space-y-1">
            <label htmlFor="wh-name" className="block text-xs font-medium text-slate-600 dark:text-slate-400">
              {lang === 'zh-CN' ? '接收端名称' : 'Endpoint Name'}
            </label>
            <input
              id="wh-name"
              type="text"
              required
              value={whName}
              onChange={(e) => setWhName(e.target.value)}
              placeholder="DingTalk / Feishu / ERP Alert Hook"
              className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
            />
          </div>
          <div className="space-y-1">
            <label htmlFor="wh-url" className="block text-xs font-medium text-slate-600 dark:text-slate-400">
              Target HTTPS URL
            </label>
            <input
              id="wh-url"
              type="url"
              required
              value={whUrl}
              onChange={(e) => setWhUrl(e.target.value)}
              className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 font-mono text-sm dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
            />
          </div>
          <button
            type="submit"
            className="inline-flex items-center gap-1.5 rounded-lg bg-slate-900 px-4 py-2 text-xs font-medium text-white hover:bg-slate-800 dark:bg-blue-600 dark:hover:bg-blue-500"
          >
            <Plus className="h-3.5 w-3.5" />
            {lang === 'zh-CN' ? '注册 Webhook' : 'Register Webhook'}
          </button>
        </form>

        <div className="divide-y divide-slate-100 border-t border-slate-100 pt-2 dark:divide-slate-800 dark:border-slate-800">
          {webhooks.map((w) => (
            <div key={w.id} className="flex flex-wrap items-center justify-between gap-3 py-3 text-xs">
              <div>
                <div className="font-medium text-slate-900 dark:text-slate-100">{w.name}</div>
                <div className="font-mono text-[11px] text-slate-500">
                  {w.url} · {w.secretHint} · {w.events.join(', ')}
                </div>
              </div>
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  onClick={() => void handleTestWebhook(w.id)}
                  className="inline-flex items-center gap-1 rounded-md border border-slate-300 bg-white px-2.5 py-1 text-xs font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200"
                >
                  <Send className="h-3 w-3" />
                  {lang === 'zh-CN' ? '测试推送' : 'Test'}
                </button>
                <button
                  type="button"
                  aria-label={`Delete webhook ${w.name}`}
                  onClick={() => void handleDeleteWebhook(w.id)}
                  className="rounded p-1.5 text-rose-600 hover:bg-rose-50 dark:text-rose-400"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>
          ))}
        </div>
      </section>

      {/* Live MCP Playground */}
      <section className="rounded-xl border border-slate-200 bg-white p-6 dark:border-slate-800 dark:bg-slate-900 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2 text-sm font-semibold text-slate-900 dark:text-slate-100">
            <Terminal className="h-4 w-4 text-blue-600 dark:text-blue-400" />
            <h2>{t('mcpTitle')}</h2>
          </div>
          <span className="font-mono text-xs text-slate-500">POST {issuerUrl}/api/mcp</span>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {(['tools/list', 'verify_sn_code', 'get_risk_alerts'] as const).map((m) => (
            <button
              key={m}
              type="button"
              onClick={() => setMcpMethod(m)}
              className={`rounded-md border px-3 py-1.5 font-mono text-xs font-medium transition-colors ${
                mcpMethod === m
                  ? 'border-blue-600 bg-blue-50 text-blue-800 dark:border-blue-500 dark:bg-blue-950/50 dark:text-blue-200'
                  : 'border-slate-200 bg-white text-slate-700 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300'
              }`}
            >
              {m}
            </button>
          ))}

          {mcpMethod === 'verify_sn_code' && (
            <input
              type="text"
              aria-label="MCP serial code argument"
              value={mcpCodeArg}
              onChange={(e) => setMcpCodeArg(e.target.value)}
              className="w-56 rounded-lg border border-slate-300 bg-white px-3 py-1.5 font-mono text-xs dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
            />
          )}

          <button
            type="button"
            disabled={mcpRunning}
            onClick={() => void runMcpTest()}
            className="inline-flex items-center gap-1.5 rounded-lg bg-blue-700 px-3.5 py-1.5 text-xs font-medium text-white hover:bg-blue-800 dark:bg-blue-600"
          >
            <Play className="h-3.5 w-3.5" />
            {mcpRunning ? t('loading') : lang === 'zh-CN' ? '执行 MCP 调用' : 'Invoke MCP'}
          </button>
        </div>

        {mcpOutput && (
          <pre className="max-h-60 overflow-auto rounded-lg border border-slate-200 bg-slate-950 p-4 font-mono text-xs text-slate-200 dark:border-slate-800">
            {mcpOutput}
          </pre>
        )}
      </section>

      {/* AI Prompts & Embeddable Widget */}
      <section className="rounded-xl border border-slate-200 bg-white p-6 dark:border-slate-800 dark:bg-slate-900 space-y-4">
        <div className="flex items-center justify-between gap-2">
          <h2 className="text-sm font-semibold text-slate-900 dark:text-slate-100">{t('aiPromptTitle')}</h2>
          <button
            type="button"
            onClick={() => copyText(aiIntegrationPrompt)}
            className="inline-flex items-center gap-1.5 rounded-lg border border-slate-300 bg-white px-3 py-1.5 text-xs font-medium text-slate-800 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200"
          >
            <Copy className="h-3.5 w-3.5" />
            {lang === 'zh-CN' ? '复制 AI 集成提示词' : 'Copy AI Prompt'}
          </button>
        </div>

        <pre className="max-h-56 overflow-auto rounded-lg border border-slate-200 bg-slate-50 p-4 font-mono text-xs leading-relaxed text-slate-800 dark:border-slate-800 dark:bg-slate-950 dark:text-slate-200">
          {aiIntegrationPrompt}
        </pre>

        <div className="flex items-center justify-between pt-2">
          <span className="text-xs font-medium text-slate-600 dark:text-slate-400">
            {lang === 'zh-CN' ? '第三方网站 / App 轻量验证嵌入代码' : 'Embeddable Web / App Verification Snippet'}
          </span>
          <button
            type="button"
            onClick={() => copyText(embedSnippet)}
            className="inline-flex items-center gap-1 text-xs font-medium text-blue-700 hover:underline dark:text-blue-400"
          >
            <Copy className="h-3 w-3" />
            {t('copy')}
          </button>
        </div>
        <pre className="overflow-auto rounded-lg border border-slate-200 bg-slate-950 p-3.5 font-mono text-xs text-slate-200 dark:border-slate-800">
          {embedSnippet}
        </pre>
      </section>
    </div>
  );
}
