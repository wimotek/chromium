import { useState, type FormEvent } from 'react';
import { Ban, CheckCircle2, KeyRound, Loader2, Trash2, UserPlus, Users, X } from 'lucide-react';

export interface ProductionUser {
  id: string;
  email: string;
  name: string;
  role: 'super_admin' | 'admin' | 'member';
  tier: 'free' | 'pro' | 'enterprise' | 'unlimited';
  status: 'active' | 'disabled';
  authProvider: string;
  linkCount: number;
  lastLoginAt: string | null;
  createdAt: string;
}

export function UsersPanel({
  users,
  allowRegistration,
  currentUserId,
  onRefresh,
}: {
  users: ProductionUser[];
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
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');
  const [busyUserId, setBusyUserId] = useState<string | null>(null);
  const [optimisticDeletedIds, setOptimisticDeletedIds] = useState<string[]>([]);

  // Password reset modal
  const [pwdUser, setPwdUser] = useState<ProductionUser | null>(null);
  const [newPassword, setNewPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [pwdError, setPwdError] = useState('');
  const [pwdSaving, setPwdSaving] = useState(false);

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
      setMsg(`已创建用户 ${body.email}`);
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
      setMsg(checked ? '已开启新用户自助注册。' : '已关闭新用户自助注册。');
      await onRefresh();
    }
  }

  return (
    <div className="space-y-6 text-xs">
      <form onSubmit={handleCreateUser} className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h2 className="text-sm font-semibold flex items-center gap-2">
            <Users className="w-4 h-4 text-blue-600" />
            用户管理、角色权限与配额级别
          </h2>
          <label className="inline-flex items-center gap-2 text-slate-600 dark:text-slate-300">
            <input
              type="checkbox"
              checked={allowRegistration}
              onChange={(e) => handleToggleReg(e.target.checked)}
            />
            <span>允许新用户自助注册</span>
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
            placeholder="姓名（可选）"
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
        {msg && <p className="text-emerald-600 dark:text-emerald-400 font-medium">{msg}</p>}
        {err && <p className="text-red-600 dark:text-red-400 font-medium">{err}</p>}
      </form>

      <section className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] overflow-x-auto">
        <table className="w-full text-left border-collapse">
          <thead>
            <tr className="border-b border-slate-200 dark:border-slate-800 bg-slate-50 dark:bg-slate-900/50 text-slate-500">
              <th className="py-3 px-4">用户 / 邮箱</th>
              <th className="py-3 px-3">认证来源</th>
              <th className="py-3 px-3">角色</th>
              <th className="py-3 px-3">配额级别</th>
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
                    <div className="font-semibold">{u.name}</div>
                    <div className="font-mono text-slate-500">{u.email}</div>
                  </td>
                  <td className="py-3 px-3 font-mono text-slate-500">{u.authProvider}</td>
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
