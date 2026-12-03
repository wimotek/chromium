import React, { useCallback, useEffect, useState } from 'react';
import { Lock, Plus, Shield, Trash2, Unlock, UserCheck, X } from 'lucide-react';
import { ROLE_PERMISSIONS, type Language, type Permission, type RoleName, type UserAccount } from '../core/types';
import { useT } from '../i18n/translations';
import { apiFetch } from '../lib/api';
import { useToast } from './ToastProvider';

const ALL_PERMS: Permission[] = [
  'dashboard:read',
  'codes:read',
  'codes:generate',
  'codes:manage',
  'codes:export',
  'codes:import',
  'risk:read',
  'risk:manage',
  'users:read',
  'users:manage',
  'audit:read',
  'tasks:manage',
  'integrations:manage',
  'settings:write',
];

export function UsersView({
  lang,
  currentUser,
  onRegistrationToggle,
}: {
  lang: Language;
  currentUser: UserAccount;
  onRegistrationToggle: (val: boolean) => void;
}) {
  const t = useT(lang);
  const toast = useToast();

  const [users, setUsers] = useState<UserAccount[]>([]);
  const [allowRegistration, setAllowRegistration] = useState(false);
  const [loading, setLoading] = useState(true);
  const [showCreate, setShowCreate] = useState(false);

  // Create form
  const [username, setUsername] = useState('');
  const [email, setEmail] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [password, setPassword] = useState('');
  const [role, setRole] = useState<RoleName>('operator');
  const [createError, setCreateError] = useState<string | null>(null);

  // Permission modal
  const [editingUser, setEditingUser] = useState<UserAccount | null>(null);
  const [editRole, setEditRole] = useState<RoleName>('operator');
  const [editPerms, setEditPerms] = useState<Set<Permission>>(new Set());

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await apiFetch<{ users: UserAccount[]; allowRegistration: boolean }>('/api/users');
      setUsers(res.users);
      setAllowRegistration(res.allowRegistration);
    } catch (err: any) {
      toast.error(err.message || 'Failed to load users');
    } finally {
      setLoading(false);
    }
  }, [toast]);

  useEffect(() => {
    void load();
  }, [load]);

  const handleToggleRegistration = async () => {
    const next = !allowRegistration;
    try {
      await apiFetch('/api/settings', { method: 'PUT', body: { allowRegistration: next } });
      setAllowRegistration(next);
      onRegistrationToggle(next);
      toast.success(
        next
          ? lang === 'zh-CN'
            ? '已允许公开注册新账号'
            : 'Public user registration enabled'
          : lang === 'zh-CN'
            ? '已禁止公开用户注册'
            : 'Public user registration disabled'
      );
    } catch (err: any) {
      toast.error(err.message);
    }
  };

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    setCreateError(null);
    try {
      await apiFetch('/api/users', {
        method: 'POST',
        body: { username, email, displayName, password, role },
      });
      toast.success(lang === 'zh-CN' ? `已创建用户 ${username}` : `Created user ${username}`);
      setUsername('');
      setEmail('');
      setDisplayName('');
      setPassword('');
      setShowCreate(false);
      await load();
    } catch (err: any) {
      setCreateError(err.message || 'Failed to create user');
    }
  };

  const handleToggleLock = async (user: UserAccount) => {
    const nextStatus = user.status === 'active' ? 'locked' : 'active';
    try {
      await apiFetch(`/api/users/${user.id}`, { method: 'PATCH', body: { status: nextStatus } });
      toast.success(
        nextStatus === 'locked'
          ? lang === 'zh-CN'
            ? `已锁定用户 ${user.username}`
            : `Locked ${user.username}`
          : lang === 'zh-CN'
            ? `已解锁用户 ${user.username}`
            : `Unlocked ${user.username}`
      );
      await load();
    } catch (err: any) {
      toast.error(err.message);
    }
  };

  const handleDelete = async (user: UserAccount) => {
    try {
      await apiFetch(`/api/users/${user.id}`, { method: 'DELETE' });
      toast.success(lang === 'zh-CN' ? `已删除用户 ${user.username}` : `Deleted ${user.username}`);
      await load();
    } catch (err: any) {
      toast.error(err.message);
    }
  };

  const openPermEditor = (u: UserAccount) => {
    setEditingUser(u);
    setEditRole(u.role);
    setEditPerms(new Set(u.permissions));
  };

  const savePermissions = async () => {
    if (!editingUser) return;
    try {
      await apiFetch(`/api/users/${editingUser.id}`, {
        method: 'PATCH',
        body: { role: editRole, permissions: Array.from(editPerms) },
      });
      toast.success(
        lang === 'zh-CN'
          ? `已更新 ${editingUser.username} 的角色与细粒度权限`
          : `Updated permissions for ${editingUser.username}`
      );
      setEditingUser(null);
      await load();
    } catch (err: any) {
      toast.error(err.message);
    }
  };

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-xl font-bold tracking-tight text-slate-900 dark:text-slate-100">
            {t('navUsers')}
          </h1>
          <p className="mt-0.5 text-sm text-slate-500 dark:text-slate-400">
            {lang === 'zh-CN'
              ? '管理本地账号与 Wimotek OAuth 用户、控制公开注册开关与 RBAC 细粒度权限矩阵'
              : 'Manage local and Wimotek OAuth accounts, public registration policy, and granular RBAC permissions'}
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <button
            type="button"
            onClick={() => void handleToggleRegistration()}
            className={`inline-flex items-center gap-1.5 rounded-lg border px-3.5 py-2 text-xs font-medium transition-colors whitespace-nowrap ${
              allowRegistration
                ? 'border-emerald-300 bg-emerald-50 text-emerald-800 dark:border-emerald-900 dark:bg-emerald-950/40 dark:text-emerald-300'
                : 'border-slate-300 bg-white text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200'
            }`}
          >
            <UserCheck className="h-3.5 w-3.5" />
            {lang === 'zh-CN'
              ? `公开注册：${allowRegistration ? '已开启' : '已禁止'}`
              : `Public Signup: ${allowRegistration ? 'On' : 'Disabled'}`}
          </button>

          <button
            type="button"
            onClick={() => setShowCreate(!showCreate)}
            className="inline-flex items-center gap-1.5 rounded-lg bg-blue-700 px-3.5 py-2 text-xs font-medium text-white hover:bg-blue-800 whitespace-nowrap dark:bg-blue-600"
          >
            <Plus className="h-3.5 w-3.5" />
            {lang === 'zh-CN' ? '新建用户' : 'New User'}
          </button>
        </div>
      </div>

      {/* Create User Ergonomic Card Form */}
      {showCreate && (
        <form
          onSubmit={handleCreate}
          className="rounded-xl border border-slate-200 bg-white p-6 dark:border-slate-800 dark:bg-slate-900 space-y-4"
        >
          <div className="flex items-center justify-between border-b border-slate-100 pb-3 dark:border-slate-800">
            <h2 className="text-base font-semibold text-slate-900 dark:text-slate-100">
              {lang === 'zh-CN' ? '创建平台账号' : 'Create User Account'}
            </h2>
            <button
              type="button"
              aria-label={t('close')}
              onClick={() => setShowCreate(false)}
              className="rounded p-1 text-slate-400 hover:bg-slate-100 dark:hover:bg-slate-800"
            >
              <X className="h-4 w-4" />
            </button>
          </div>

          {createError && (
            <div className="rounded-lg border border-rose-200 bg-rose-50 px-3.5 py-2 text-xs text-rose-700 dark:border-rose-900 dark:bg-rose-950/40 dark:text-rose-300">
              {createError}
            </div>
          )}

          <div className="space-y-4">
            <div className="space-y-1">
              <label htmlFor="u-name" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                {t('username')}
              </label>
              <input
                id="u-name"
                type="text"
                required
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
              />
            </div>

            <div className="space-y-1">
              <label htmlFor="u-email" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                {t('email')}
              </label>
              <input
                id="u-email"
                type="email"
                required
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
              />
            </div>

            <div className="space-y-1">
              <label htmlFor="u-display" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                {t('displayName')}
              </label>
              <input
                id="u-display"
                type="text"
                value={displayName}
                onChange={(e) => setDisplayName(e.target.value)}
                className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
              />
            </div>

            <div className="space-y-1">
              <label htmlFor="u-pass" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                {t('password')} (min 8)
              </label>
              <input
                id="u-pass"
                type="password"
                required
                minLength={8}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
              />
            </div>

            <div className="space-y-1">
              <label htmlFor="u-role" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                {lang === 'zh-CN' ? '默认角色' : 'Role'}
              </label>
              <select
                id="u-role"
                value={role}
                onChange={(e) => setRole(e.target.value as RoleName)}
                className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
              >
                <option value="super_admin">super_admin</option>
                <option value="operator">operator</option>
                <option value="auditor">auditor</option>
                <option value="viewer">viewer</option>
              </select>
            </div>
          </div>

          <div className="flex items-center gap-2 pt-2">
            <button
              type="submit"
              className="rounded-lg bg-blue-700 px-4 py-2 text-xs font-medium text-white hover:bg-blue-800 dark:bg-blue-600"
            >
              {t('create')}
            </button>
            <button
              type="button"
              onClick={() => setShowCreate(false)}
              className="rounded-lg border border-slate-300 px-4 py-2 text-xs font-medium text-slate-700 dark:border-slate-700 dark:text-slate-300"
            >
              {t('cancel')}
            </button>
          </div>
        </form>
      )}

      {/* Users Table */}
      <div className="rounded-xl border border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900 overflow-hidden">
        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead>
              <tr className="border-b border-slate-100 bg-slate-50/70 text-slate-500 dark:border-slate-800 dark:bg-slate-900/60 dark:text-slate-400">
                <th className="px-5 py-2.5 font-medium">{lang === 'zh-CN' ? '用户' : 'User'}</th>
                <th className="px-3 py-2.5 font-medium">{lang === 'zh-CN' ? '认证来源' : 'Provider'}</th>
                <th className="px-3 py-2.5 font-medium">{lang === 'zh-CN' ? '角色 / 权限数' : 'Role / Perms'}</th>
                <th className="px-3 py-2.5 font-medium">{lang === 'zh-CN' ? '状态' : 'Status'}</th>
                <th className="px-5 py-2.5 font-medium text-right">{lang === 'zh-CN' ? '操作' : 'Actions'}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100 dark:divide-slate-800/80">
              {loading ? (
                <tr>
                  <td colSpan={5} className="px-5 py-8 text-center text-slate-500">
                    {t('loading')}
                  </td>
                </tr>
              ) : (
                users.map((u) => (
                  <tr key={u.id} className="hover:bg-slate-50/60 dark:hover:bg-slate-800/40">
                    <td className="px-5 py-3">
                      <div className="font-medium text-slate-900 dark:text-slate-100">
                        {u.displayName} <span className="font-mono text-slate-400">(@{u.username})</span>
                      </div>
                      <div className="text-[11px] text-slate-500">{u.email}</div>
                    </td>
                    <td className="px-3 py-3 font-mono text-slate-600 dark:text-slate-300">
                      {u.provider === 'wimotek_oauth' ? 'Wimotek OAuth' : 'Local Scrypt'}
                    </td>
                    <td className="px-3 py-3 font-mono text-slate-700 dark:text-slate-300 tabular-nums">
                      {u.role} · {u.permissions.length} perms
                    </td>
                    <td className="px-3 py-3">
                      <span
                        className={
                          u.status === 'active'
                            ? 'font-medium text-emerald-700 dark:text-emerald-400'
                            : 'font-medium text-rose-700 dark:text-rose-400'
                        }
                      >
                        {t(u.status)}
                      </span>
                    </td>
                    <td className="px-5 py-3 text-right whitespace-nowrap">
                      <div className="inline-flex items-center gap-1.5">
                        <button
                          type="button"
                          onClick={() => openPermEditor(u)}
                          className="inline-flex items-center gap-1 rounded-md border border-slate-200 bg-white px-2.5 py-1 text-xs font-medium text-slate-700 hover:border-blue-400 hover:text-blue-700 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200"
                        >
                          <Shield className="h-3.5 w-3.5" />
                          {lang === 'zh-CN' ? '权限设置' : 'Permissions'}
                        </button>
                        {u.id !== currentUser.id && (
                          <>
                            <button
                              type="button"
                              aria-label={u.status === 'active' ? `Lock ${u.username}` : `Unlock ${u.username}`}
                              onClick={() => void handleToggleLock(u)}
                              className="rounded-md border border-slate-200 bg-white p-1.5 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300"
                            >
                              {u.status === 'active' ? <Lock className="h-3.5 w-3.5" /> : <Unlock className="h-3.5 w-3.5" />}
                            </button>
                            <button
                              type="button"
                              aria-label={`Delete ${u.username}`}
                              onClick={() => void handleDelete(u)}
                              className="rounded-md border border-slate-200 bg-white p-1.5 text-rose-600 hover:bg-rose-50 dark:border-slate-700 dark:bg-slate-800 dark:text-rose-400"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          </>
                        )}
                      </div>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* Centered Permission Matrix Modal */}
      {editingUser && (
        <div
          role="dialog"
          aria-modal="true"
          aria-label={`Edit permissions for ${editingUser.username}`}
          className="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/60 p-4 backdrop-blur-xs"
        >
          <div className="w-full max-w-lg rounded-xl border border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-800 dark:bg-slate-900">
            <div className="flex items-center justify-between border-b border-slate-200 pb-3 dark:border-slate-800">
              <h2 className="text-base font-semibold text-slate-900 dark:text-slate-100">
                {lang === 'zh-CN' ? `权限配置：${editingUser.displayName}` : `Permissions: ${editingUser.displayName}`}
              </h2>
              <button
                type="button"
                aria-label={t('close')}
                onClick={() => setEditingUser(null)}
                className="rounded p-1 text-slate-400 hover:bg-slate-100 dark:hover:bg-slate-800"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="mt-4 space-y-4">
              <div>
                <label htmlFor="modal-role" className="mb-1 block text-xs font-medium text-slate-600 dark:text-slate-400">
                  {lang === 'zh-CN' ? '预设角色模板' : 'Role Preset'}
                </label>
                <select
                  id="modal-role"
                  value={editRole}
                  onChange={(e) => {
                    const next = e.target.value as RoleName;
                    setEditRole(next);
                    setEditPerms(new Set(ROLE_PERMISSIONS[next]));
                  }}
                  className="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                >
                  <option value="super_admin">super_admin</option>
                  <option value="operator">operator</option>
                  <option value="auditor">auditor</option>
                  <option value="viewer">viewer</option>
                </select>
              </div>

              <div className="grid grid-cols-2 gap-2">
                {ALL_PERMS.map((perm) => {
                  const checked = editPerms.has(perm);
                  return (
                    <label
                      key={perm}
                      className="flex items-center gap-2 rounded-lg border border-slate-200 px-3 py-2 text-xs font-mono text-slate-700 dark:border-slate-800 dark:text-slate-300"
                    >
                      <input
                        type="checkbox"
                        checked={checked}
                        onChange={() => {
                          setEditPerms((prev) => {
                            const next = new Set(prev);
                            if (next.has(perm)) next.delete(perm);
                            else next.add(perm);
                            return next;
                          });
                        }}
                        className="h-3.5 w-3.5 rounded border-slate-300 text-blue-600"
                      />
                      <span>{perm}</span>
                    </label>
                  );
                })}
              </div>
            </div>

            <div className="mt-6 flex justify-end gap-2 border-t border-slate-200 pt-4 dark:border-slate-800">
              <button
                type="button"
                onClick={() => setEditingUser(null)}
                className="rounded-lg border border-slate-300 px-4 py-2 text-xs font-medium text-slate-700 dark:border-slate-700 dark:text-slate-300"
              >
                {t('cancel')}
              </button>
              <button
                type="button"
                onClick={() => void savePermissions()}
                className="rounded-lg bg-blue-700 px-4 py-2 text-xs font-medium text-white hover:bg-blue-800 dark:bg-blue-600"
              >
                {t('save')}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
