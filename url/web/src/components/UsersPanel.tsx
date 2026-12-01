import { useState, type FormEvent } from 'react';
import { Ban, CheckCircle2, KeyRound, Loader2, MailCheck, Pencil, Trash2, Unlink, UserPlus, Users, X } from 'lucide-react';
import { useToastSetter } from '../lib/toast';

export interface ProductionTierPolicy {
  tier: 'free' | 'pro' | 'enterprise' | 'unlimited';
  label: string;
  maxLinks: number | null;
  allowApiMcp: boolean;
  description?: string;
}

export interface ProductionOAuthIdentity {
  id: string;
  provider: string;
  providerSub: string;
  email: string;
  linkedAt: string;
}

export interface ProductionUser {
  id: string;
  email: string;
  name: string;
  role: 'super_admin' | 'admin' | 'member';
  tier: 'free' | 'pro' | 'enterprise' | 'unlimited';
  status: 'active' | 'disabled';
  authProvider: string;
  emailVerified?: boolean;
  oauthBound?: boolean;
  oauthIdentities?: ProductionOAuthIdentity[];
  hasLocalPassword?: boolean;
  apiMcpAccess?: 'inherit' | 'enabled' | 'disabled';
  canUseApiMcp?: boolean;
  linkCount: number;
  lastLoginAt: string | null;
  createdAt: string;
}

export function UsersPanel({
  users,
  tierPolicies,
  allowRegistration,
  currentUserId,
  onRefresh,
}: {
  users: ProductionUser[];
  tierPolicies: ProductionTierPolicy[];
  allowRegistration: boolean;
  currentUserId: string;
  onRefresh: () => Promise<void>;
}) {
  const [email, setEmail] = useState('');
  const [name, setName] = useState('');
  const [password, setPassword] = useState('');
  const [role, setRole] = useState<'admin' | 'member'>('member');
  const [tier, setTier] = useState<'free' | 'pro' | 'enterprise' | 'unlimited'>('free');
  const [creating, setCreating] = useState(false);
  const setMsg = useToastSetter('success');
  const setErr = useToastSetter('error');
  const [busyUserId, setBusyUserId] = useState<string | null>(null);
  const [busyTier, setBusyTier] = useState<string | null>(null);
  const [optimisticDeletedIds, setOptimisticDeletedIds] = useState<string[]>([]);

  // Password reset modal
  const [pwdUser, setPwdUser] = useState<ProductionUser | null>(null);
  const [newPassword, setNewPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [pwdError, setPwdError] = useState('');
  const [pwdSaving, setPwdSaving] = useState(false);

  // Nickname edit modal
  const [editNameUser, setEditNameUser] = useState<ProductionUser | null>(null);
  const [editNameValue, setEditNameValue] = useState('');
  const [editNameError, setEditNameError] = useState('');
  const [editNameSaving, setEditNameSaving] = useState(false);

  // Delete confirmation modal
  const [deleteTarget, setDeleteTarget] = useState<ProductionUser | null>(null);

  const visibleUsers = users.filter((u) => !optimisticDeletedIds.includes(u.id));

  async function handleCreateUser(e: FormEvent) {
    e.preventDefault();
    if (creating) return;
    setCreating(true);
    setMsg('');
    setErr('');
    try {
      const res = await fetch('/api/users', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({ email, name, password, role, tier }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setErr(body.error || '创建用户失败');
        return;
      }
      setEmail('');
      setName('');
      setPassword('');
      setMsg(`已创建用户 ${body.name || body.email}`);
      await onRefresh();
    } finally {
      setCreating(false);
    }
  }

  async function handleUpdateUser(id: string, patch: Record<string, string>, successMsg?: string) {
    if (busyUserId === id) return;
    setBusyUserId(id);
    setMsg('');
    setErr('');
    try {
      const res = await fetch(`/api/users/${id}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify(patch),
      });
      if (!res.ok) {
        const b = await res.json().catch(() => ({}));
        setErr(b.error || '更新失败');
        return;
      }
      if (successMsg) setMsg(successMsg);
      await onRefresh();
    } finally {
      setBusyUserId((cur) => (cur === id ? null : cur));
    }
  }

  async function handleSubmitNickname(e: FormEvent) {
    e.preventDefault();
    if (!editNameUser) return;
    const trimmed = editNameValue.trim();
    if (!trimmed || trimmed.length > 40) {
      setEditNameError('用户昵称长度需在 1 到 40 个字符之间。');
      return;
    }
    setEditNameSaving(true);
    setEditNameError('');
    try {
      const res = await fetch(`/api/users/${editNameUser.id}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({ name: trimmed }),
      });
      const b = await res.json().catch(() => ({}));
      if (!res.ok) {
        setEditNameError(b.error || '修改昵称失败');
        return;
      }
      setMsg(`已更新用户 ${editNameUser.email} 的昵称为「${trimmed}」。`);
      setEditNameUser(null);
      await onRefresh();
    } finally {
      setEditNameSaving(false);
    }
  }

  async function handleSubmitPassword(e: FormEvent) {
    e.preventDefault();
    if (!pwdUser) return;
    setPwdError('');
    if (newPassword.length < 8) {
      setPwdError('新密码长度不能少于 8 位。');
      return;
    }
    if (newPassword !== confirmPassword) {
      setPwdError('两次输入的密码不一致。');
      return;
    }
    setPwdSaving(true);
    try {
      const res = await fetch(`/api/users/${pwdUser.id}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({ password: newPassword }),
      });
      const b = await res.json().catch(() => ({}));
      if (!res.ok) {
        setPwdError(b.error || '修改密码失败');
        return;
      }
      setMsg(`已重置用户 ${pwdUser.email} 的登录密码。`);
      setPwdUser(null);
      setNewPassword('');
      setConfirmPassword('');
      await onRefresh();
    } finally {
      setPwdSaving(false);
    }
  }

  async function handleConfirmDeleteUser() {
    if (!deleteTarget) return;
    const target = deleteTarget;
    setDeleteTarget(null);
    setBusyUserId(target.id);
    setMsg('');
    setErr('');
    try {
      const res = await fetch(`/api/users/${target.id}`, { method: 'DELETE', credentials: 'include' });
      if (res.ok || res.status === 404) {
        setOptimisticDeletedIds((prev) => (prev.includes(target.id) ? prev : [...prev, target.id]));
        setMsg(`已删除用户 ${target.email}`);
        await onRefresh();
      } else {
        const b = await res.json().catch(() => ({}));
        setErr(b.error || '删除失败');
      }
    } finally {
      setBusyUserId((cur) => (cur === target.id ? null : cur));
    }
  }

  async function handleUnlinkOAuth(user: ProductionUser, ident: ProductionOAuthIdentity) {
    if (busyUserId === user.id) return;
    setBusyUserId(user.id);
    setMsg('');
    setErr('');
    try {
      const res = await fetch(
        `/api/users/${encodeURIComponent(user.id)}/oauth-identities/${encodeURIComponent(ident.id)}`,
        {
          method: 'DELETE',
          credentials: 'include',
        },
      );
      const b = await res.json().catch(() => ({}));
      if (!res.ok) {
        setErr(b.error || '解除 OAuth 绑定失败');
        return;
      }
      setMsg(`已解除用户 ${user.email} 的 OAuth 绑定 (${ident.providerSub})。`);
      await onRefresh();
    } finally {
      setBusyUserId((cur) => (cur === user.id ? null : cur));
    }
  }

  async function handleToggleReg(checked: boolean) {
    setMsg('');
    setErr('');
    const res = await fetch('/api/settings', {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      credentials: 'include',
      body: JSON.stringify({ allowRegistration: checked }),
    });
    if (res.ok) {
      setMsg(
        checked
          ? '已开启新用户注册（允许本地邮箱验证注册及 OAuth 首次新建账号）。'
          : '已关闭所有新用户注册（本地注册与 OAuth 新建账号均已禁止，已有账号可正常登录或绑定）。',
      );
      await onRefresh();
    }
  }

  async function handleUpdateTier(tierKey: string, patch: { maxLinks?: number | null; allowApiMcp?: boolean }, successMsg: string) {
    setBusyTier(tierKey);
    setMsg('');
    setErr('');
    try {
      const res = await fetch('/api/tiers', {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({ tier: tierKey, ...patch }),
      });
      if (!res.ok) {
        const b = await res.json().catch(() => ({}));
        setErr(b.error || '更新等级策略失败');
        return;
      }
      setMsg(successMsg);
      await onRefresh();
    } finally {
      setBusyTier(null);
    }
  }

  return (
    <div className="space-y-6 text-xs">
      <form onSubmit={handleCreateUser} className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h2 className="text-sm font-semibold flex items-center gap-2">
            <Users className="w-4 h-4 text-blue-600" />
            用户管理、昵称、角色权限与配额级别
          </h2>
          <label
            className="inline-flex items-center gap-2 cursor-pointer text-slate-700 dark:text-slate-200 font-medium"
            title="总开关：关闭后禁止所有新用户注册（包含本地注册与 OAuth 首次新建账号）"
          >
            <input
              type="checkbox"
              checked={allowRegistration}
              onChange={(e) => handleToggleReg(e.target.checked)}
            />
            <span>允许新用户注册</span>
            <span className="text-[11px] font-normal text-slate-400">（关闭将禁止所有注册）</span>
          </label>
        </div>

        <div className="grid grid-cols-1 md:grid-cols-12 gap-3">
          <input
            type="email"
            required
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            placeholder="用户邮箱"
            className="md:col-span-2 px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
          />
          <input
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="用户昵称（必填/推荐）"
            className="md:col-span-2 px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
          />
          <input
            type="password"
            required
            minLength={8}
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            placeholder="初始密码（>=8位）"
            className="md:col-span-2 px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
          />
          <select
            value={role}
            onChange={(e) => setRole(e.target.value as 'admin' | 'member')}
            className="md:col-span-2 px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
          >
            <option value="member">普通成员 (302)</option>
            <option value="admin">管理员 (301/307)</option>
          </select>
          <select
            value={tier}
            onChange={(e) => setTier(e.target.value as 'free' | 'pro' | 'enterprise' | 'unlimited')}
            className="md:col-span-2 px-2 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
          >
            <option value="free">Free</option>
            <option value="pro">Pro</option>
            <option value="enterprise">Ent</option>
            <option value="unlimited">Unlim</option>
          </select>
          <button
            type="submit"
            disabled={creating}
            className="md:col-span-2 inline-flex items-center justify-center gap-1 px-4 py-2 rounded-lg bg-blue-600 hover:bg-blue-700 text-white font-medium disabled:opacity-60"
          >
            {creating ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <UserPlus className="w-3.5 h-3.5" />}
            新增用户
          </button>
        </div>
      </form>

      {tierPolicies.length > 0 && (
        <section className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h3 className="text-sm font-semibold">用户等级配额与 API / MCP 权限策略</h3>
              <p className="text-slate-500 mt-0.5">免费版默认禁用 API / MCP 功能；可按等级统一控制，或在下方用户列表中对单个用户单独开启或禁用。</p>
            </div>
          </div>
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3">
            {tierPolicies.map((tp) => {
              const isBusy = busyTier === tp.tier;
              return (
                <div key={tp.tier} className="p-3.5 rounded-lg border border-slate-200 dark:border-slate-800 bg-slate-50/70 dark:bg-slate-900/40 space-y-2.5">
                  <div className="flex items-center justify-between">
                    <span className="font-semibold text-slate-900 dark:text-slate-100">{tp.label}</span>
                    <span className="font-mono text-[11px] text-slate-500 uppercase">{tp.tier}</span>
                  </div>
                  <div className="flex items-center justify-between text-slate-600 dark:text-slate-300">
                    <span>短链上限</span>
                    <span className="font-mono font-semibold">{tp.maxLinks === null ? '无限制' : `${tp.maxLinks} 条`}</span>
                  </div>
                  <label className="flex items-center justify-between pt-2 border-t border-slate-200 dark:border-slate-800 cursor-pointer">
                    <span className="text-slate-700 dark:text-slate-200">允许 API / MCP</span>
                    <input
                      type="checkbox"
                      disabled={isBusy}
                      checked={Boolean(tp.allowApiMcp)}
                      onChange={(e) =>
                        handleUpdateTier(
                          tp.tier,
                          { allowApiMcp: e.target.checked },
                          `已${e.target.checked ? '开启' : '禁用'} ${tp.label} 的 API / MCP 接口权限`,
                        )
                      }
                    />
                  </label>
                </div>
              );
            })}
          </div>
        </section>
      )}

      <section className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] overflow-x-auto">
        <table className="w-full text-left border-collapse">
          <thead>
            <tr className="border-b border-slate-200 dark:border-slate-800 bg-slate-50 dark:bg-slate-900/50 text-slate-500">
              <th className="py-3 px-4">昵称 / 邮箱</th>
              <th className="py-3 px-3">认证来源 / 邮箱验证</th>
              <th className="py-3 px-3">角色</th>
              <th className="py-3 px-3">配额级别</th>
              <th className="py-3 px-3">API / MCP</th>
              <th className="py-3 px-3 text-right">已建短链</th>
              <th className="py-3 px-3">状态</th>
              <th className="py-3 px-4 text-right">操作</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-200 dark:divide-slate-800">
            {visibleUsers.map((u) => {
              const isRowBusy = busyUserId === u.id;
              const isProtected = u.role === 'super_admin' || u.id === currentUserId;
              return (
                <tr key={u.id}>
                  <td className="py-3 px-4">
                    <div className="flex items-center gap-1.5">
                      <span className="font-semibold text-slate-900 dark:text-slate-100">{u.name}</span>
                      <button
                        type="button"
                        onClick={() => {
                          setEditNameUser(u);
                          setEditNameValue(u.name);
                          setEditNameError('');
                        }}
                        title="修改昵称"
                        className="p-0.5 rounded text-slate-400 hover:text-blue-600"
                      >
                        <Pencil className="w-3 h-3" />
                      </button>
                    </div>
                    <div className="font-mono text-slate-500">{u.email}</div>
                  </td>
                  <td className="py-3 px-3">
                    <div className="space-y-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="font-mono text-slate-600 dark:text-slate-300">{u.authProvider}</span>
                        {u.hasLocalPassword === false && (
                          <span className="px-1.5 py-0.5 rounded bg-amber-50 dark:bg-amber-950/40 text-amber-700 dark:text-amber-300 text-[10px] font-medium">
                            无本地密码
                          </span>
                        )}
                        {u.oauthBound && (!u.oauthIdentities || u.oauthIdentities.length === 0) && (
                          <span className="px-1.5 py-0.5 rounded bg-blue-50 dark:bg-blue-950/40 text-blue-700 dark:text-blue-300 text-[10px] font-medium">
                            OAuth已绑定
                          </span>
                        )}
                        {u.emailVerified !== false ? (
                          <span className="inline-flex items-center gap-0.5 text-emerald-600 dark:text-emerald-400 text-[11px]">
                            <MailCheck className="w-3 h-3" />
                            已验证
                          </span>
                        ) : (
                          <span className="text-amber-600 text-[11px]">未验证</span>
                        )}
                      </div>
                      {u.oauthIdentities && u.oauthIdentities.length > 0 && (
                        <div className="flex flex-col gap-1">
                          {u.oauthIdentities.map((ident) => {
                            const soleLoginMethod = u.hasLocalPassword === false && (u.oauthIdentities?.length || 0) <= 1;
                            return (
                              <div
                                key={ident.id}
                                className="inline-flex items-center justify-between gap-1.5 px-2 py-0.5 rounded bg-blue-50/80 dark:bg-blue-950/40 border border-blue-200/70 dark:border-blue-900/60 text-[10px]"
                              >
                                <span className="font-mono text-blue-700 dark:text-blue-300 truncate max-w-[160px]" title={`${ident.provider}: ${ident.providerSub} (${ident.email})`}>
                                  OIDC · {ident.providerSub}
                                </span>
                                <button
                                  type="button"
                                  disabled={isRowBusy}
                                  onClick={() => handleUnlinkOAuth(u, ident)}
                                  title={soleLoginMethod ? '该账号无本地密码，解绑将触发防锁死保护拦截' : '解除此 OAuth 身份绑定'}
                                  className="inline-flex items-center gap-0.5 text-red-600 dark:text-red-400 hover:underline disabled:opacity-40 shrink-0"
                                >
                                  <Unlink className="w-2.5 h-2.5" />
                                  解绑
                                </button>
                              </div>
                            );
                          })}
                        </div>
                      )}
                    </div>
                  </td>
                  <td className="py-3 px-3">
                    {u.role === 'super_admin' ? (
                      <span className="font-mono font-semibold text-blue-600">super_admin</span>
                    ) : (
                      <select
                        disabled={isRowBusy}
                        value={u.role}
                        onChange={(e) => handleUpdateUser(u.id, { role: e.target.value }, `已更新 ${u.email} 角色`)}
                        className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent"
                      >
                        <option value="member">member</option>
                        <option value="admin">admin</option>
                      </select>
                    )}
                  </td>
                  <td className="py-3 px-3">
                    <select
                      disabled={isRowBusy}
                      value={u.tier}
                      onChange={(e) => handleUpdateUser(u.id, { tier: e.target.value }, `已更新 ${u.email} 配额级别`)}
                      className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono"
                    >
                      <option value="free">free</option>
                      <option value="pro">pro</option>
                      <option value="enterprise">enterprise</option>
                      <option value="unlimited">unlimited</option>
                    </select>
                  </td>
                  <td className="py-3 px-3">
                    {u.role === 'super_admin' || u.role === 'admin' ? (
                      <span className="text-emerald-600 dark:text-emerald-400 font-medium">管理员可用</span>
                    ) : (
                      <div className="flex items-center gap-1.5">
                        <select
                          disabled={isRowBusy}
                          value={u.apiMcpAccess || 'inherit'}
                          onChange={(e) =>
                            handleUpdateUser(
                              u.id,
                              { apiMcpAccess: e.target.value },
                              `已更新 ${u.email} 的 API / MCP 权限策略`,
                            )
                          }
                          className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent text-[11px]"
                        >
                          <option value="inherit">跟随等级 ({u.canUseApiMcp ? '可用' : '禁用'})</option>
                          <option value="enabled">强制启用</option>
                          <option value="disabled">禁止使用</option>
                        </select>
                        <span className={`text-[11px] font-medium ${u.canUseApiMcp ? 'text-emerald-600 dark:text-emerald-400' : 'text-slate-400'}`}>
                          {u.canUseApiMcp ? '开' : '禁'}
                        </span>
                      </div>
                    )}
                  </td>
                  <td className="py-3 px-3 text-right font-mono">{u.linkCount}</td>
                  <td className="py-3 px-3">
                    <span className={u.status === 'active' ? 'text-emerald-600 font-medium' : 'text-red-500 font-medium'}>
                      {u.status === 'active' ? '正常' : '已禁用'}
                    </span>
                  </td>
                  <td className="py-3 px-4 text-right whitespace-nowrap">
                    <div className="inline-flex items-center justify-end gap-1.5">
                      <button
                        type="button"
                        disabled={isRowBusy}
                        onClick={() => {
                          setPwdUser(u);
                          setNewPassword('');
                          setConfirmPassword('');
                          setPwdError('');
                        }}
                        className="inline-flex items-center gap-1 px-2 py-1 rounded border border-slate-300 dark:border-slate-700 hover:bg-slate-100 dark:hover:bg-slate-800 disabled:opacity-40"
                      >
                        <KeyRound className="w-3 h-3" />
                        修改密码
                      </button>
                      {!isProtected && (
                        <>
                          <button
                            type="button"
                            disabled={isRowBusy}
                            onClick={() =>
                              handleUpdateUser(
                                u.id,
                                { status: u.status === 'active' ? 'disabled' : 'active' },
                                u.status === 'active' ? `已禁用并踢下线 ${u.email}` : `已恢复启用 ${u.email}`
                              )
                            }
                            className={`inline-flex items-center gap-1 px-2 py-1 rounded border disabled:opacity-40 ${
                              u.status === 'active'
                                ? 'border-amber-300 dark:border-amber-800 text-amber-700 dark:text-amber-400 hover:bg-amber-50 dark:hover:bg-amber-950/30'
                                : 'border-emerald-300 dark:border-emerald-800 text-emerald-700 dark:text-emerald-400 hover:bg-emerald-50 dark:hover:bg-emerald-950/30'
                            }`}
                          >
                            {isRowBusy ? (
                              <Loader2 className="w-3 h-3 animate-spin" />
                            ) : u.status === 'active' ? (
                              <Ban className="w-3 h-3" />
                            ) : (
                              <CheckCircle2 className="w-3 h-3" />
                            )}
                            {u.status === 'active' ? '禁用' : '启用'}
                          </button>
                          <button
                            type="button"
                            disabled={isRowBusy}
                            onClick={() => setDeleteTarget(u)}
                            className="inline-flex items-center gap-1 px-2 py-1 rounded border border-red-300 dark:border-red-900/70 text-red-600 dark:text-red-400 hover:bg-red-50 dark:hover:bg-red-950/30 disabled:opacity-40"
                            title="删除用户"
                          >
                            <Trash2 className="w-3 h-3" />
                            删除
                          </button>
                        </>
                      )}
                    </div>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </section>

      {/* Change Password Modal */}
      {pwdUser && (
        <div className="fixed inset-0 z-50 bg-slate-950/60 flex items-center justify-center p-4">
          <form
            onSubmit={handleSubmitPassword}
            className="w-full max-w-md bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-4 shadow-xl"
          >
            <div className="flex items-center justify-between border-b border-slate-200 dark:border-slate-800 pb-3">
              <div>
                <h3 className="text-sm font-semibold">修改用户密码</h3>
                <p className="font-mono text-slate-500 mt-0.5">{pwdUser.email}</p>
              </div>
              <button type="button" onClick={() => setPwdUser(null)} aria-label="关闭弹窗" className="text-slate-400 hover:text-slate-700">
                <X className="w-4 h-4" />
              </button>
            </div>
            <label className="block space-y-1">
              <span className="text-slate-600 dark:text-slate-400">新密码（至少 8 位）</span>
              <input
                type="password"
                required
                minLength={8}
                autoComplete="new-password"
                value={newPassword}
                onChange={(e) => setNewPassword(e.target.value)}
                className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
              />
            </label>
            <label className="block space-y-1">
              <span className="text-slate-600 dark:text-slate-400">确认新密码</span>
              <input
                type="password"
                required
                minLength={8}
                autoComplete="new-password"
                value={confirmPassword}
                onChange={(e) => setConfirmPassword(e.target.value)}
                className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
              />
            </label>
            {pwdError && <p className="text-red-600 font-medium">{pwdError}</p>}
            <div className="flex justify-end gap-2 pt-1">
              <button type="button" onClick={() => setPwdUser(null)} className="px-3.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700">
                取消
              </button>
              <button type="submit" disabled={pwdSaving} className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-lg bg-blue-600 hover:bg-blue-700 text-white font-medium disabled:opacity-60">
                {pwdSaving && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
                确认修改
              </button>
            </div>
          </form>
        </div>
      )}

      {/* Edit Nickname Modal */}
      {editNameUser && (
        <div className="fixed inset-0 z-50 bg-slate-950/60 flex items-center justify-center p-4">
          <form
            onSubmit={handleSubmitNickname}
            className="w-full max-w-md bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-4 shadow-xl"
          >
            <div className="flex items-center justify-between border-b border-slate-200 dark:border-slate-800 pb-3">
              <div>
                <h3 className="text-sm font-semibold">修改用户昵称</h3>
                <p className="font-mono text-slate-500 mt-0.5">{editNameUser.email}</p>
              </div>
              <button type="button" onClick={() => setEditNameUser(null)} aria-label="关闭弹窗" className="text-slate-400 hover:text-slate-700">
                <X className="w-4 h-4" />
              </button>
            </div>
            <label className="block space-y-1">
              <span className="text-slate-600 dark:text-slate-400">新昵称（1-40 字符，将显示于后台右上角）</span>
              <input
                type="text"
                required
                maxLength={40}
                value={editNameValue}
                onChange={(e) => setEditNameValue(e.target.value)}
                className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
              />
            </label>
            {editNameError && <p className="text-red-600 font-medium">{editNameError}</p>}
            <div className="flex justify-end gap-2 pt-1">
              <button type="button" onClick={() => setEditNameUser(null)} className="px-3.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700">
                取消
              </button>
              <button type="submit" disabled={editNameSaving} className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-lg bg-blue-600 hover:bg-blue-700 text-white font-medium disabled:opacity-60">
                {editNameSaving && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
                保存昵称
              </button>
            </div>
          </form>
        </div>
      )}

      {/* Delete User Confirmation Modal */}
      {deleteTarget && (
        <div className="fixed inset-0 z-50 bg-slate-950/60 flex items-center justify-center p-4">
          <div className="w-full max-w-md bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-4 shadow-xl">
            <div className="flex items-center justify-between border-b border-slate-200 dark:border-slate-800 pb-3">
              <h3 className="text-sm font-semibold">确认删除用户</h3>
              <button type="button" onClick={() => setDeleteTarget(null)} aria-label="关闭弹窗" className="text-slate-400 hover:text-slate-700">
                <X className="w-4 h-4" />
              </button>
            </div>
            <p className="text-slate-600 dark:text-slate-300 leading-relaxed">
              确定要永久删除用户 <strong className="font-mono">{deleteTarget.email}</strong>（{deleteTarget.name}）吗？此操作不可撤销。
            </p>
            <div className="flex justify-end gap-2 pt-1">
              <button type="button" onClick={() => setDeleteTarget(null)} className="px-3.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700">
                取消
              </button>
              <button type="button" onClick={handleConfirmDeleteUser} className="px-4 py-1.5 rounded-lg bg-red-600 hover:bg-red-700 text-white font-medium">
                确认删除
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
