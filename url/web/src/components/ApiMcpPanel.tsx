import { useState, type FormEvent } from 'react';
import { Ban, Check, Copy, Cpu, KeyRound, Loader2, Pencil, Play, RotateCcw, Trash2, X } from 'lucide-react';

export interface ProductionApiKey {
  id: string;
  name: string;
  prefix: string;
  scopes: string[];
  revoked: boolean;
  expiresAt: string | null;
  lastUsedAt: string | null;
  createdAt: string;
}

const ALL_SCOPES: { id: string; label: string }[] = [
  { id: 'links:read', label: '读取短链 (links:read)' },
  { id: 'links:write', label: '创建/修改短链 (links:write)' },
  { id: 'analytics:read', label: '访问统计 (analytics:read)' },
  { id: 'domains:read', label: '域名配置 (domains:read)' },
  { id: 'mcp:invoke', label: 'MCP 工具调用 (mcp:invoke)' },
];

type ExpiryPreset = 'never' | '7d' | '30d' | '90d' | '365d' | 'custom';

function computeExpiresAt(preset: ExpiryPreset, customDate: string): string | null {
  if (preset === 'never') return null;
  if (preset === 'custom') {
    if (!customDate) return null;
    const d = new Date(`${customDate}T23:59:59.000Z`);
    return Number.isNaN(d.getTime()) ? null : d.toISOString();
  }
  const days = preset === '7d' ? 7 : preset === '30d' ? 30 : preset === '90d' ? 90 : 365;
  return new Date(Date.now() + days * 24 * 60 * 60 * 1000).toISOString();
}

function formatExpiry(iso: string | null): { text: string; expired: boolean } {
  if (!iso) return { text: '永不过期', expired: false };
  const ms = Date.parse(iso);
  if (Number.isNaN(ms)) return { text: iso.slice(0, 10), expired: false };
  return { text: iso.slice(0, 10), expired: ms < Date.now() };
}

export function ApiMcpPanel({
  apiKeys,
  issuerUrl,
  isAdmin,
  onRefresh,
}: {
  apiKeys: ProductionApiKey[];
  issuerUrl: string;
  isAdmin: boolean;
  onRefresh: () => Promise<void>;
}) {
  const availableScopes = isAdmin ? ALL_SCOPES : ALL_SCOPES.filter((s) => s.id !== 'domains:read');
  const [keyName, setKeyName] = useState('');
  const [selectedScopes, setSelectedScopes] = useState<string[]>([
    'links:read',
    'links:write',
    'analytics:read',
    'mcp:invoke',
  ]);
  const [expiryPreset, setExpiryPreset] = useState<ExpiryPreset>('90d');
  const [customExpiry, setCustomExpiry] = useState('');
  const [creatingKey, setCreatingKey] = useState(false);
  const [createdSecret, setCreatedSecret] = useState('');
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');
  const [busyKeyId, setBusyKeyId] = useState<string | null>(null);
  const [optimisticDeletedIds, setOptimisticDeletedIds] = useState<string[]>([]);

  // Edit modal
  const [editingKey, setEditingKey] = useState<ProductionApiKey | null>(null);
  const [editName, setEditName] = useState('');
  const [editScopes, setEditScopes] = useState<string[]>([]);
  const [editExpiryPreset, setEditExpiryPreset] = useState<ExpiryPreset>('never');
  const [editCustomExpiry, setEditCustomExpiry] = useState('');
  const [editSaving, setEditSaving] = useState(false);

  // Permanent delete modal
  const [deleteTarget, setDeleteTarget] = useState<ProductionApiKey | null>(null);

  const [copied, setCopied] = useState('');
  const [mcpTool, setMcpTool] = useState<'tools/list' | 'list_urls' | 'create_short_url'>('tools/list');
  const [mcpTarget, setMcpTarget] = useState('https://wimotek.com/docs/mcp');
  const [mcpOutput, setMcpOutput] = useState('');
  const [testing, setTesting] = useState(false);

  const visibleKeys = apiKeys.filter((k) => !optimisticDeletedIds.includes(k.id));
  const cleanOrigin = (issuerUrl || window.location.origin).replace(/\/+$/, '');
  const mcpConfigJson = JSON.stringify(
    {
      mcpServers: {
        'wimotek-url': {
          url: `${cleanOrigin}/mcp`,
          headers: {
            Authorization: `Bearer ${createdSecret || 'wmk_live_YOUR_API_KEY'}`,
          },
        },
      },
    },
    null,
    2
  );

  function toggleScope(list: string[], setter: (v: string[]) => void, scope: string) {
    if (list.includes(scope)) {
      if (list.length <= 1) return;
      setter(list.filter((s) => s !== scope));
    } else {
      setter([...list, scope]);
    }
  }

  async function handleCreateKey(e: FormEvent) {
    e.preventDefault();
    if (creatingKey) return;
    setCreatingKey(true);
    setMsg('');
    setErr('');
    try {
      const expiresAt = computeExpiresAt(expiryPreset, customExpiry);
      const res = await fetch('/api/apikeys', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({
          name: keyName.trim() || 'MCP / API Key',
          scopes: selectedScopes,
          expiresAt,
        }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setErr(body.error || '签发密钥失败');
        return;
      }
      if (body.secretKey) {
        setCreatedSecret(body.secretKey);
      }
      setKeyName('');
      setMsg(`已签发密钥「${body.name || keyName || 'MCP / API Key'}」`);
      await onRefresh();
    } finally {
      setCreatingKey(false);
    }
  }

  function openEditModal(k: ProductionApiKey) {
    setEditingKey(k);
    setEditName(k.name);
    setEditScopes(k.scopes.length > 0 ? [...k.scopes] : ['links:read']);
    if (k.expiresAt) {
      setEditExpiryPreset('custom');
      setEditCustomExpiry(k.expiresAt.slice(0, 10));
    } else {
      setEditExpiryPreset('never');
      setEditCustomExpiry('');
    }
  }

  async function handleSaveEdit(e: FormEvent) {
    e.preventDefault();
    if (!editingKey) return;
    setEditSaving(true);
    setMsg('');
    setErr('');
    try {
      const expiresAt = computeExpiresAt(editExpiryPreset, editCustomExpiry);
      const res = await fetch(`/api/apikeys/${editingKey.id}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({
          name: editName.trim() || editingKey.name,
          scopes: editScopes,
          expiresAt,
          clearExpiresAt: expiresAt === null,
        }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setErr(body.error || '更新密钥失败');
        return;
      }
      setMsg(`已更新密钥「${editName.trim() || editingKey.name}」的权限与有效期。`);
      setEditingKey(null);
      await onRefresh();
    } finally {
      setEditSaving(false);
    }
  }

  async function handleToggleRevoke(k: ProductionApiKey) {
    if (busyKeyId === k.id) return;
    setBusyKeyId(k.id);
    setMsg('');
    setErr('');
    try {
      const nextRevoked = !k.revoked;
      const res = await fetch(`/api/apikeys/${k.id}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({ revoked: nextRevoked }),
      });
      if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        setErr(body.error || '更新密钥状态失败');
        return;
      }
      setMsg(nextRevoked ? `已吊销密钥「${k.name}」` : `已恢复启用密钥「${k.name}」`);
      await onRefresh();
    } finally {
      setBusyKeyId((cur) => (cur === k.id ? null : cur));
    }
  }

  async function handleConfirmDeleteKey() {
    if (!deleteTarget) return;
    const target = deleteTarget;
    setDeleteTarget(null);
    setBusyKeyId(target.id);
    setMsg('');
    setErr('');
    try {
      const res = await fetch(`/api/apikeys/${target.id}?permanent=1`, {
        method: 'DELETE',
        credentials: 'include',
      });
      if (res.ok || res.status === 404) {
        setOptimisticDeletedIds((prev) => (prev.includes(target.id) ? prev : [...prev, target.id]));
        setMsg(`已永久删除密钥「${target.name}」`);
        await onRefresh();
      } else {
        const body = await res.json().catch(() => ({}));
        setErr(body.error || '删除密钥失败');
      }
    } finally {
      setBusyKeyId((cur) => (cur === target.id ? null : cur));
    }
  }

  async function handleRunMcpTest() {
    setTesting(true);
    setMcpOutput('');
    try {
      const payload =
        mcpTool === 'tools/list'
          ? { jsonrpc: '2.0', id: 1, method: 'tools/list', params: {} }
          : mcpTool === 'list_urls'
          ? { jsonrpc: '2.0', id: 2, method: 'tools/call', params: { name: 'list_urls', arguments: {} } }
          : {
              jsonrpc: '2.0',
              id: 3,
              method: 'tools/call',
              params: { name: 'create_short_url', arguments: { target_url: mcpTarget, title: 'Created via MCP Test' } },
            };
      const res = await fetch('/api/mcp/test', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify(payload),
      });
      const body = await res.json();
      setMcpOutput(JSON.stringify(body, null, 2));
      if (mcpTool === 'create_short_url') await onRefresh();
    } catch {
      setMcpOutput('MCP 调用失败');
    } finally {
      setTesting(false);
    }
  }

  function copyText(tag: string, text: string) {
    navigator.clipboard?.writeText(text).catch(() => {});
    setCopied(tag);
    setTimeout(() => setCopied(''), 1500);
  }

  return (
    <div className="space-y-6 text-xs">
      {/* API Key Creation & List */}
      <section className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-sm font-semibold flex items-center gap-2">
            <KeyRound className="w-4 h-4 text-blue-600" />
            REST API 与 MCP 密钥管理
          </h2>
          {msg && <span className="text-emerald-600 dark:text-emerald-400 font-medium">{msg}</span>}
        </div>

        <form onSubmit={handleCreateKey} className="space-y-3 p-4 rounded-lg bg-slate-50/70 dark:bg-slate-900/50 border border-slate-200 dark:border-slate-800">
          <div className="grid grid-cols-1 md:grid-cols-12 gap-3">
            <input
              required
              value={keyName}
              onChange={(e) => setKeyName(e.target.value)}
              placeholder="密钥名称，如 Claude Desktop / Cursor MCP"
              className="md:col-span-5 px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-950"
            />
            <select
              value={expiryPreset}
              onChange={(e) => setExpiryPreset(e.target.value as ExpiryPreset)}
              className="md:col-span-3 px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-950"
            >
              <option value="never">有效期：永不过期</option>
              <option value="7d">有效期：7 天</option>
              <option value="30d">有效期：30 天</option>
              <option value="90d">有效期：90 天</option>
              <option value="365d">有效期：1 年 (365天)</option>
              <option value="custom">有效期：自定义日期</option>
            </select>
            {expiryPreset === 'custom' && (
              <input
                type="date"
                required
                value={customExpiry}
                onChange={(e) => setCustomExpiry(e.target.value)}
                className="md:col-span-2 px-3 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-950"
              />
            )}
            <button
              type="submit"
              disabled={creatingKey}
              className={`${
                expiryPreset === 'custom' ? 'md:col-span-2' : 'md:col-span-4'
              } inline-flex items-center justify-center gap-1.5 px-4 py-2 rounded-lg bg-blue-600 hover:bg-blue-700 text-white font-medium disabled:opacity-60`}
            >
              {creatingKey ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <KeyRound className="w-3.5 h-3.5" />}
              签发新 API Key
            </button>
          </div>

          <div className="space-y-1.5">
            <div className="text-slate-600 dark:text-slate-400 font-medium">权限范围 (Scopes，至少勾选 1 项)：</div>
            <div className="flex flex-wrap gap-3">
              {availableScopes.map((s) => (
                <label key={s.id} className="inline-flex items-center gap-1.5 cursor-pointer text-slate-700 dark:text-slate-300">
                  <input
                    type="checkbox"
                    checked={selectedScopes.includes(s.id)}
                    onChange={() => toggleScope(selectedScopes, setSelectedScopes, s.id)}
                  />
                  <span className="font-mono text-[11px]">{s.label}</span>
                </label>
              ))}
            </div>
          </div>
          {err && <p className="text-red-600 font-medium">{err}</p>}
        </form>

        {createdSecret && (
          <div className="p-3.5 rounded-lg bg-emerald-50 dark:bg-emerald-950/30 border border-emerald-200 dark:border-emerald-800 space-y-2">
            <div className="font-semibold text-emerald-700 dark:text-emerald-300">
              新密钥仅展示一次，请立即复制保存（服务端仅存 SHA-256 哈希）：
            </div>
            <div className="flex items-center gap-2">
              <code className="flex-1 font-mono bg-white dark:bg-slate-900 px-3 py-1.5 rounded border border-emerald-300 dark:border-emerald-800 break-all">
                {createdSecret}
              </code>
              <button
                type="button"
                onClick={() => copyText('secret', createdSecret)}
                className="px-3 py-1.5 rounded bg-emerald-600 text-white inline-flex items-center gap-1"
              >
                {copied === 'secret' ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
                复制
              </button>
            </div>
          </div>
        )}

        <div className="overflow-x-auto">
          <table className="w-full text-left border-collapse">
            <thead>
              <tr className="border-b border-slate-200 dark:border-slate-800 text-slate-500">
                <th className="py-2 pr-3">名称</th>
                <th className="py-2 px-3">前缀</th>
                <th className="py-2 px-3">权限 Scope</th>
                <th className="py-2 px-3 whitespace-nowrap">有效期</th>
                <th className="py-2 px-3 whitespace-nowrap">状态</th>
                <th className="py-2 pl-3 text-right whitespace-nowrap">操作</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-200 dark:divide-slate-800">
              {visibleKeys.map((k) => {
                const exp = formatExpiry(k.expiresAt);
                const isRowBusy = busyKeyId === k.id;
                return (
                  <tr key={k.id}>
                    <td className="py-2.5 pr-3 font-medium">{k.name}</td>
                    <td className="py-2.5 px-3 font-mono text-slate-500">{k.prefix}***</td>
                    <td className="py-2.5 px-3 font-mono text-[11px] text-slate-500">{k.scopes.join(', ')}</td>
                    <td className="py-2.5 px-3 font-mono whitespace-nowrap">
                      <span className={exp.expired ? 'text-red-500 font-medium' : 'text-slate-600 dark:text-slate-300'}>
                        {exp.text}
                        {exp.expired ? ' (已过期)' : ''}
                      </span>
                    </td>
                    <td className="py-2.5 px-3 whitespace-nowrap">
                      {k.revoked ? (
                        <span className="text-red-500 font-medium">已吊销</span>
                      ) : exp.expired ? (
                        <span className="text-amber-600 font-medium">已过期</span>
                      ) : (
                        <span className="text-emerald-600 font-medium">有效</span>
                      )}
                    </td>
                    <td className="py-2.5 pl-3 text-right whitespace-nowrap">
                      <div className="inline-flex items-center justify-end gap-1.5">
                        <button
                          type="button"
                          disabled={isRowBusy}
                          onClick={() => openEditModal(k)}
                          className="inline-flex items-center gap-1 px-2 py-1 rounded border border-slate-300 dark:border-slate-700 hover:bg-slate-100 dark:hover:bg-slate-800 disabled:opacity-40"
                        >
                          <Pencil className="w-3 h-3" /> 编辑权限
                        </button>
                        <button
                          type="button"
                          disabled={isRowBusy}
                          onClick={() => handleToggleRevoke(k)}
                          className={`inline-flex items-center gap-1 px-2 py-1 rounded border disabled:opacity-40 ${
                            k.revoked
                              ? 'border-emerald-300 dark:border-emerald-800 text-emerald-700 dark:text-emerald-400 hover:bg-emerald-50 dark:hover:bg-emerald-950/30'
                              : 'border-amber-300 dark:border-amber-800 text-amber-700 dark:text-amber-400 hover:bg-amber-50 dark:hover:bg-amber-950/30'
                          }`}
                        >
                          {isRowBusy ? (
                            <Loader2 className="w-3 h-3 animate-spin" />
                          ) : k.revoked ? (
                            <RotateCcw className="w-3 h-3" />
                          ) : (
                            <Ban className="w-3 h-3" />
                          )}
                          {k.revoked ? '恢复' : '吊销'}
                        </button>
                        <button
                          type="button"
                          disabled={isRowBusy}
                          onClick={() => setDeleteTarget(k)}
                          className="inline-flex items-center gap-1 px-2 py-1 rounded border border-red-300 dark:border-red-900/70 text-red-600 dark:text-red-400 hover:bg-red-50 dark:hover:bg-red-950/30 disabled:opacity-40"
                        >
                          <Trash2 className="w-3 h-3" /> 删除
                        </button>
                      </div>
                    </td>
                  </tr>
                );
              })}
              {visibleKeys.length === 0 && (
                <tr>
                  <td colSpan={6} className="py-6 text-center text-slate-400">
                    尚未签发 API / MCP 密钥，请在上方创建一个以接入 AI Agent 或自动化脚本。
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </section>

      {/* MCP Server Console & Claude/Cursor Config */}
      <section className="grid grid-cols-1 lg:grid-cols-2 gap-6">
        <div className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-3">
          <div className="flex items-center justify-between">
            <h3 className="text-sm font-semibold flex items-center gap-2">
              <Cpu className="w-4 h-4 text-blue-600" />
              MCP JSON-RPC 2.0 端点配置
            </h3>
            <button
              type="button"
              onClick={() => copyText('mcp', mcpConfigJson)}
              className="inline-flex items-center gap-1 px-2.5 py-1 rounded border border-slate-300 dark:border-slate-700"
            >
              {copied === 'mcp' ? <Check className="w-3.5 h-3.5 text-emerald-600" /> : <Copy className="w-3.5 h-3.5" />}
              复制配置
            </button>
          </div>
          <p className="text-slate-500">
            端点：<code className="font-mono text-blue-600">POST {cleanOrigin}/mcp</code>（需携带 Bearer API Key）
          </p>
          <pre className="p-3.5 rounded-lg bg-slate-950 text-slate-100 font-mono text-[11px] overflow-x-auto">
            {mcpConfigJson}
          </pre>
        </div>

        <div className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-3">
          <h3 className="text-sm font-semibold">在线测试 MCP 工具调用</h3>
          <div className="flex flex-wrap gap-2">
            <select
              value={mcpTool}
              onChange={(e) => setMcpTool(e.target.value as 'tools/list' | 'list_urls' | 'create_short_url')}
              className="px-3 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent font-mono"
            >
              <option value="tools/list">tools/list (列出可用工具)</option>
              <option value="list_urls">tools/call: list_urls</option>
              <option value="create_short_url">tools/call: create_short_url</option>
            </select>
            <button
              type="button"
              disabled={testing}
              onClick={handleRunMcpTest}
              className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-lg bg-blue-600 hover:bg-blue-700 text-white font-medium"
            >
              <Play className="w-3.5 h-3.5" />
              {testing ? '执行中...' : '运行 MCP 测试'}
            </button>
          </div>
          {mcpTool === 'create_short_url' && (
            <input
              value={mcpTarget}
              onChange={(e) => setMcpTarget(e.target.value)}
              placeholder="目标 URL"
              className="w-full px-3 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent font-mono"
            />
          )}
          <pre className="p-3 rounded-lg bg-slate-950 text-emerald-300 font-mono text-[11px] min-h-[150px] max-h-[260px] overflow-auto">
            {mcpOutput || '// 点击“运行 MCP 测试”查看真实 JSON-RPC 2.0 响应'}
          </pre>
        </div>
      </section>

      {/* Edit Scopes & Expiry Modal */}
      {editingKey && (
        <div className="fixed inset-0 z-50 bg-slate-950/60 flex items-center justify-center p-4">
          <form
            onSubmit={handleSaveEdit}
            className="w-full max-w-lg bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-4 shadow-xl"
          >
            <div className="flex items-center justify-between border-b border-slate-200 dark:border-slate-800 pb-3">
              <div>
                <h3 className="text-sm font-semibold">编辑密钥权限与有效期</h3>
                <p className="font-mono text-slate-500 mt-0.5">{editingKey.prefix}***</p>
              </div>
              <button type="button" onClick={() => setEditingKey(null)} aria-label="关闭弹窗" className="text-slate-400 hover:text-slate-700">
                <X className="w-4 h-4" />
              </button>
            </div>
            <label className="block space-y-1">
              <span className="text-slate-600 dark:text-slate-400">密钥名称</span>
              <input
                required
                value={editName}
                onChange={(e) => setEditName(e.target.value)}
                className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
              />
            </label>
            <div className="space-y-1.5">
              <div className="text-slate-600 dark:text-slate-400 font-medium">权限 Scopes（至少 1 项）</div>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                {availableScopes.map((s) => (
                  <label key={s.id} className="inline-flex items-center gap-1.5 cursor-pointer">
                    <input
                      type="checkbox"
                      checked={editScopes.includes(s.id)}
                      onChange={() => toggleScope(editScopes, setEditScopes, s.id)}
                    />
                    <span className="font-mono text-[11px]">{s.label}</span>
                  </label>
                ))}
              </div>
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <label className="space-y-1">
                <span className="text-slate-600 dark:text-slate-400">有效期设置</span>
                <select
                  value={editExpiryPreset}
                  onChange={(e) => setEditExpiryPreset(e.target.value as ExpiryPreset)}
                  className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-950"
                >
                  <option value="never">永不过期</option>
                  <option value="7d">自今日起 7 天</option>
                  <option value="30d">自今日起 30 天</option>
                  <option value="90d">自今日起 90 天</option>
                  <option value="365d">自今日起 1 年</option>
                  <option value="custom">指定到期日期</option>
                </select>
              </label>
              {editExpiryPreset === 'custom' && (
                <label className="space-y-1">
                  <span className="text-slate-600 dark:text-slate-400">到期日期</span>
                  <input
                    type="date"
                    required
                    value={editCustomExpiry}
                    onChange={(e) => setEditCustomExpiry(e.target.value)}
                    className="w-full px-3 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>
              )}
            </div>
            <div className="flex justify-end gap-2 pt-1">
              <button type="button" onClick={() => setEditingKey(null)} className="px-3.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700">
                取消
              </button>
              <button type="submit" disabled={editSaving} className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-lg bg-blue-600 hover:bg-blue-700 text-white font-medium disabled:opacity-60">
                {editSaving && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
                保存修改
              </button>
            </div>
          </form>
        </div>
      )}

      {/* Permanent Delete Confirmation Modal */}
      {deleteTarget && (
        <div className="fixed inset-0 z-50 bg-slate-950/60 flex items-center justify-center p-4">
          <div className="w-full max-w-md bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-4 shadow-xl">
            <div className="flex items-center justify-between border-b border-slate-200 dark:border-slate-800 pb-3">
              <h3 className="text-sm font-semibold">确认永久删除密钥</h3>
              <button type="button" onClick={() => setDeleteTarget(null)} aria-label="关闭弹窗" className="text-slate-400 hover:text-slate-700">
                <X className="w-4 h-4" />
              </button>
            </div>
            <p className="text-slate-600 dark:text-slate-300 leading-relaxed">
              确定要永久删除 API / MCP 密钥 <strong>{deleteTarget.name}</strong>（<code className="font-mono">{deleteTarget.prefix}***</code>）吗？删除后记录将被彻底清除且无法恢复。
            </p>
            <div className="flex justify-end gap-2 pt-1">
              <button type="button" onClick={() => setDeleteTarget(null)} className="px-3.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700">
                取消
              </button>
              <button type="button" onClick={handleConfirmDeleteKey} className="px-4 py-1.5 rounded-lg bg-red-600 hover:bg-red-700 text-white font-medium">
                永久删除
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
