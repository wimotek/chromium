import React, { useMemo, useState } from 'react';
import {
  UserPlus,
  Pencil,
  KeyRound,
  Ban,
  CheckCircle2,
  Trash2,
  Search,
  Sliders,
  Shield,
  Layers,
  X,
  AlertTriangle,
  ArrowRight,
  Infinity as InfinityIcon,
} from 'lucide-react';
import type {
  AuthUser,
  Locale,
  PlatformRole,
  PlatformTierConfig,
  PlatformUser,
} from '../types';
import { TRANSLATIONS } from '../lib/i18n';
import { toast } from '../lib/toast';

interface PlatformUsersViewProps {
  locale: Locale;
  currentUser: AuthUser | null;
  platformUsers: PlatformUser[];
  platformTiers: PlatformTierConfig[];
  onUpdateTiers: (tiers: PlatformTierConfig[]) => Promise<void>;
  onCreatePlatformUser: (payload: {
    email: string;
    displayName: string;
    password: string;
    role: PlatformRole;
    tierId: string;
    maxAppsOverride: number | null;
    allowCleanCardOverride?: boolean | null;
  }) => Promise<void>;
  onUpdatePlatformUser: (
    userId: string,
    payload: {
      displayName: string;
      role: PlatformRole;
      tierId: string;
      maxAppsOverride: number | null;
      allowCleanCardOverride?: boolean | null;
    }
  ) => Promise<void>;
  onResetPlatformUserPassword: (userId: string, password: string) => Promise<void>;
  onTogglePlatformUserStatus: (userId: string, status: 'active' | 'banned') => Promise<void>;
  onDeletePlatformUser: (userId: string, cascade: boolean) => Promise<void>;
  onNavigateToEndUsers?: () => void;
}

const TIER_ACCENTS: Record<string, string> = {
  free: 'border-slate-200 dark:border-slate-800',
  pro: 'border-indigo-200 dark:border-indigo-900/60',
  business: 'border-emerald-200 dark:border-emerald-900/60',
  enterprise: 'border-amber-200 dark:border-amber-900/60',
};

const TIER_BADGES: Record<string, string> = {
  free: 'bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-300',
  pro: 'bg-indigo-50 text-indigo-700 dark:bg-indigo-950/60 dark:text-indigo-300',
  business: 'bg-emerald-50 text-emerald-700 dark:bg-emerald-950/60 dark:text-emerald-300',
  enterprise: 'bg-amber-50 text-amber-700 dark:bg-amber-950/60 dark:text-amber-300',
};

export function PlatformUsersView({
  locale,
  currentUser,
  platformUsers,
  platformTiers,
  onUpdateTiers,
  onCreatePlatformUser,
  onUpdatePlatformUser,
  onResetPlatformUserPassword,
  onTogglePlatformUserStatus,
  onDeletePlatformUser,
  onNavigateToEndUsers,
}: PlatformUsersViewProps) {
  const t = TRANSLATIONS[locale];
  const isZh = locale === 'zh-CN' || locale === 'zh-TW';

  const [searchQuery, setSearchQuery] = useState('');
  const [tierFilter, setTierFilter] = useState<string>('all');
  const [statusFilter, setStatusFilter] = useState<'all' | 'active' | 'banned'>('all');

  // Create modal
  const [showCreate, setShowCreate] = useState(false);
  const [newEmail, setNewEmail] = useState('');
  const [newName, setNewName] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [newRole, setNewRole] = useState<PlatformRole>('developer');
  const [newTierId, setNewTierId] = useState<string>('free');
  const [newOverride, setNewOverride] = useState<string>('');
  const [newCleanCardOverride, setNewCleanCardOverride] = useState<'default' | 'allow' | 'deny'>('default');
  const [creating, setCreating] = useState(false);
  const [createError, setCreateError] = useState<string | null>(null);

  // Edit user modal
  const [editingUser, setEditingUser] = useState<PlatformUser | null>(null);
  const [editName, setEditName] = useState('');
  const [editRole, setEditRole] = useState<PlatformRole>('developer');
  const [editTierId, setEditTierId] = useState('free');
  const [editOverride, setEditOverride] = useState('');
  const [editCleanCardOverride, setEditCleanCardOverride] = useState<'default' | 'allow' | 'deny'>('default');
  const [savingEdit, setSavingEdit] = useState(false);
  const [editError, setEditError] = useState<string | null>(null);

  // Reset password modal
  const [resetPwdUser, setResetPwdUser] = useState<PlatformUser | null>(null);
  const [resetPwd, setResetPwd] = useState('');
  const [resetPwdConfirm, setResetPwdConfirm] = useState('');
  const [savingPwd, setSavingPwd] = useState(false);
  const [pwdError, setPwdError] = useState<string | null>(null);

  // Delete modal
  const [deleteUser, setDeleteUser] = useState<PlatformUser | null>(null);
  const [deleteCascade, setDeleteCascade] = useState(false);
  const [deleting, setDeleting] = useState(false);

  // Status toggle busy
  const [togglingId, setTogglingId] = useState<string | null>(null);

  // Edit tiers modal
  const [showTiersModal, setShowTiersModal] = useState(false);
  const [draftTiers, setDraftTiers] = useState<PlatformTierConfig[]>([]);
  const [savingTiers, setSavingTiers] = useState(false);
  const [tiersError, setTiersError] = useState<string | null>(null);

  const tierMap = useMemo(() => {
    const map = new Map<string, PlatformTierConfig>();
    for (const tier of platformTiers) {
      map.set(tier.id, tier);
    }
    return map;
  }, [platformTiers]);

  const activeAdminCount = useMemo(
    () => platformUsers.filter((u) => u.role === 'super_admin' && u.status === 'active').length,
    [platformUsers]
  );

  const filteredUsers = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return platformUsers.filter((u) => {
      if (tierFilter !== 'all' && u.tierId !== tierFilter) return false;
      if (statusFilter !== 'all' && u.status !== statusFilter) return false;
      if (!q) return true;
      return (
        u.email.toLowerCase().includes(q) ||
        u.displayName.toLowerCase().includes(q) ||
        u.id.toLowerCase().includes(q)
      );
    });
  }, [platformUsers, searchQuery, tierFilter, statusFilter]);

  function getTierLabel(tierId: string): string {
    const tier = tierMap.get(tierId);
    if (!tier) return tierId.toUpperCase();
    return isZh ? tier.nameZh : tier.name;
  }

  function parseOverrideInput(raw: string): { valid: boolean; value: number | null } {
    const trimmed = raw.trim();
    if (!trimmed) return { valid: true, value: null };
    const n = Number(trimmed);
    if (!Number.isInteger(n) || n < 0 || n > 100000) {
      return { valid: false, value: null };
    }
    return { valid: true, value: n };
  }

  function openCreateModal() {
    setNewEmail('');
    setNewName('');
    setNewPassword('');
    setNewRole('developer');
    setNewTierId(platformTiers[0]?.id || 'free');
    setNewOverride('');
    setNewCleanCardOverride('default');
    setCreateError(null);
    setShowCreate(true);
  }

  function openEditModal(u: PlatformUser) {
    setEditingUser(u);
    setEditName(u.displayName);
    setEditRole(u.role);
    setEditTierId(u.tierId || platformTiers[0]?.id || 'free');
    setEditOverride(u.maxAppsOverride !== null && u.maxAppsOverride !== undefined ? String(u.maxAppsOverride) : '');
    setEditCleanCardOverride(
      u.allowCleanCardOverride === true ? 'allow' : u.allowCleanCardOverride === false ? 'deny' : 'default'
    );
    setEditError(null);
  }

  function openTiersModal() {
    setDraftTiers(platformTiers.map((item) => ({ ...item })));
    setTiersError(null);
    setShowTiersModal(true);
  }

  async function handleCreateSubmit(e: React.FormEvent) {
    e.preventDefault();
    setCreateError(null);
    if (newPassword.length < 8) {
      setCreateError(isZh ? '初始密码长度至少为 8 位。' : 'Password must be at least 8 characters.');
      return;
    }
    const parsedOverride = parseOverrideInput(newOverride);
    if (!parsedOverride.valid) {
      setCreateError(
        isZh ? '自定义应用上限必须为大于等于 0 的整数（留空则沿用等级默认，0 表示不限）。' : 'Custom app limit must be an integer >= 0 (blank for tier default, 0 for unlimited).'
      );
      return;
    }
    setCreating(true);
    try {
      await onCreatePlatformUser({
        email: newEmail.trim(),
        displayName: newName.trim() || newEmail.trim().split('@')[0],
        password: newPassword,
        role: newRole,
        tierId: newRole === 'super_admin' ? 'enterprise' : newTierId,
        maxAppsOverride: newRole === 'super_admin' ? null : parsedOverride.value,
        allowCleanCardOverride:
          newRole === 'super_admin'
            ? null
            : newCleanCardOverride === 'allow'
              ? true
              : newCleanCardOverride === 'deny'
                ? false
                : null,
      });
      setShowCreate(false);
      toast.success(
        isZh
          ? `已创建平台用户「${newEmail.trim()}」（等级：${getTierLabel(newRole === 'super_admin' ? 'enterprise' : newTierId)}）。`
          : `Created platform user ${newEmail.trim()}.`
      );
    } catch (err) {
      setCreateError(err instanceof Error ? err.message : 'Failed to create platform user');
    } finally {
      setCreating(false);
    }
  }

  async function handleEditSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!editingUser) return;
    setEditError(null);
    const parsedOverride = parseOverrideInput(editOverride);
    if (!parsedOverride.valid) {
      setEditError(
        isZh ? '自定义应用上限必须为大于等于 0 的整数（留空则沿用等级默认，0 表示不限）。' : 'Custom limit must be an integer >= 0 (leave blank for tier default).'
      );
      return;
    }
    setSavingEdit(true);
    try {
      await onUpdatePlatformUser(editingUser.id, {
        displayName: editName.trim() || editingUser.displayName,
        role: editRole,
        tierId: editRole === 'super_admin' ? 'enterprise' : editTierId,
        maxAppsOverride: editRole === 'super_admin' ? null : parsedOverride.value,
        allowCleanCardOverride:
          editRole === 'super_admin'
            ? null
            : editCleanCardOverride === 'allow'
              ? true
              : editCleanCardOverride === 'deny'
                ? false
                : null,
      });
      toast.success(
        isZh
          ? `已更新平台用户「${editingUser.email}」的等级与配额策略。`
          : `Updated tier and quota policy for ${editingUser.email}.`
      );
      setEditingUser(null);
    } catch (err) {
      setEditError(err instanceof Error ? err.message : 'Failed to update platform user');
    } finally {
      setSavingEdit(false);
    }
  }

  async function handleResetPwdSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!resetPwdUser) return;
    setPwdError(null);
    if (resetPwd.length < 8) {
      setPwdError(isZh ? '新密码长度至少 8 位。' : 'New password must be at least 8 characters.');
      return;
    }
    if (resetPwd !== resetPwdConfirm) {
      setPwdError(isZh ? '两次输入的密码不一致。' : 'Passwords do not match.');
      return;
    }
    setSavingPwd(true);
    try {
      await onResetPlatformUserPassword(resetPwdUser.id, resetPwd);
      toast.success(
        isZh
          ? `已重置「${resetPwdUser.email}」的登录密码。`
          : `Reset password for ${resetPwdUser.email}.`
      );
      setResetPwdUser(null);
      setResetPwd('');
      setResetPwdConfirm('');
    } catch (err) {
      setPwdError(err instanceof Error ? err.message : 'Failed to reset password');
    } finally {
      setSavingPwd(false);
    }
  }

  async function handleToggleStatus(u: PlatformUser) {
    const next = u.status === 'active' ? 'banned' : 'active';
    setTogglingId(u.id);
    try {
      await onTogglePlatformUserStatus(u.id, next);
      toast.success(
        next === 'banned'
          ? isZh
            ? `已停用平台用户「${u.email}」，其控制台会话已立即失效。`
            : `Suspended ${u.email} and revoked active console sessions.`
          : isZh
            ? `已恢复平台用户「${u.email}」的控制台访问权限。`
            : `Restored console access for ${u.email}.`
      );
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to update user status');
    } finally {
      setTogglingId(null);
    }
  }

  async function handleConfirmDelete() {
    if (!deleteUser) return;
    setDeleting(true);
    try {
      await onDeletePlatformUser(deleteUser.id, deleteCascade);
      toast.success(
        isZh
          ? `已删除平台用户「${deleteUser.email}」${deleteCascade && deleteUser.appCount > 0 ? `及其名下 ${deleteUser.appCount} 个应用` : ''}。`
          : `Deleted platform user ${deleteUser.email}.`
      );
      setDeleteUser(null);
      setDeleteCascade(false);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to delete platform user');
      setDeleteUser(null);
    } finally {
      setDeleting(false);
    }
  }

  async function handleSaveTiers(e: React.FormEvent) {
    e.preventDefault();
    setTiersError(null);
    setSavingTiers(true);
    try {
      await onUpdateTiers(draftTiers);
      setShowTiersModal(false);
      toast.success(
        isZh
          ? '商业等级应用创建配额已更新，所有对应等级的平台用户实时生效。'
          : 'Commercial tier quotas updated and applied immediately.'
      );
    } catch (err) {
      setTiersError(err instanceof Error ? err.message : 'Failed to update tier quotas');
    } finally {
      setSavingTiers(false);
    }
  }

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-col sm:flex-row sm:items-end justify-between gap-4">
        <div>
          <h1 className="font-display text-2xl font-bold tracking-tight text-slate-900 dark:text-white">
            {t.platformUsersTitle}
          </h1>
          <p className="mt-1 text-sm text-slate-600 dark:text-slate-400">
            {t.platformUsersSubtitle}
          </p>
        </div>

        <div className="flex items-center gap-2 shrink-0">
          <button
            type="button"
            onClick={openTiersModal}
            className="min-h-[40px] px-3.5 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 hover:bg-slate-50 dark:hover:bg-slate-800 text-slate-700 dark:text-slate-200 text-xs font-medium flex items-center gap-1.5 whitespace-nowrap transition-colors"
          >
            <Sliders className="w-3.5 h-3.5" />
            <span>{isZh ? '编辑等级配额' : 'Edit Tier Quotas'}</span>
          </button>
          <button
            type="button"
            onClick={openCreateModal}
            className="min-h-[40px] px-4 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-700 text-white text-xs font-medium flex items-center gap-1.5 whitespace-nowrap transition-colors"
          >
            <UserPlus className="w-4 h-4" />
            <span>{isZh ? '新建平台用户' : 'New Platform User'}</span>
          </button>
        </div>
      </div>

      {/* Architectural Separation Callout */}
      <div className="rounded-xl border border-indigo-200/80 dark:border-indigo-900/50 bg-indigo-50/50 dark:bg-indigo-950/20 px-4 py-3.5 flex flex-col sm:flex-row sm:items-center justify-between gap-3">
        <div className="flex items-start gap-2.5 text-xs text-slate-700 dark:text-slate-300 leading-relaxed">
          <Shield className="w-4 h-4 text-indigo-600 dark:text-indigo-400 shrink-0 mt-0.5" />
          <div>
            <span className="font-semibold text-slate-900 dark:text-white">
              {isZh ? '双目录物理隔离架构：' : 'Strict Dual-Directory Isolation: '}
            </span>
            {isZh
              ? '「平台用户」为登录本 OAuth 控制台创建与管理业务应用的租户/开发者，与「终端用户目录」（下游集成网站通过 OAuth 登录的 C 端/B 端终端用户）分表独立存储；普通平台用户仅能查看和操作自己名下的应用，终端用户无法登录控制台。'
              : 'Platform Users are isolated console tenants who register OAuth applications under tier quotas. They are stored separately from End-Users (downstream website users in the End-User Directory) who can never enter this console.'}
          </div>
        </div>
        {onNavigateToEndUsers && (
          <button
            type="button"
            onClick={onNavigateToEndUsers}
            className="text-xs font-medium text-indigo-700 dark:text-indigo-300 hover:text-indigo-900 dark:hover:text-indigo-100 inline-flex items-center gap-1 whitespace-nowrap shrink-0 self-start sm:self-center"
          >
            <span>{isZh ? '查看终端用户目录' : 'End-User Directory'}</span>
            <ArrowRight className="w-3.5 h-3.5" />
          </button>
        )}
      </div>

      {/* Commercial Tier Quota Cards */}
      <div className="grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-4 gap-4">
        {platformTiers.map((tier) => {
          const usersInTier = platformUsers.filter((u) => u.tierId === tier.id).length;
          const accentClass = TIER_ACCENTS[tier.id] || 'border-slate-200 dark:border-slate-800';
          const badgeClass = TIER_BADGES[tier.id] || TIER_BADGES.free;
          return (
            <div
              key={tier.id}
              className={`bg-white dark:bg-[#111827] border ${accentClass} rounded-xl p-4 flex flex-col justify-between gap-3`}
            >
              <div className="flex items-start justify-between gap-2">
                <div>
                  <div className="flex items-center gap-2">
                    <span className="font-semibold text-sm text-slate-900 dark:text-white">
                      {isZh ? tier.nameZh : tier.name}
                    </span>
                    <span className={`px-1.5 py-0.5 rounded text-[10px] font-mono font-medium uppercase ${badgeClass}`}>
                      {tier.id}
                    </span>
                  </div>
                  <p className="mt-1 text-xs text-slate-500 dark:text-slate-400 leading-relaxed">
                    {isZh ? tier.descriptionZh : tier.description}
                  </p>
                </div>
                <Layers className="w-4 h-4 text-slate-400 shrink-0 mt-0.5" />
              </div>

              <div className="pt-2 border-t border-slate-100 dark:border-slate-800 flex items-baseline justify-between">
                <div className="flex items-baseline gap-1">
                  {tier.maxApps === 0 ? (
                    <span className="text-lg font-bold text-slate-900 dark:text-white inline-flex items-center gap-1">
                      <InfinityIcon className="w-4 h-4 text-amber-500" />
                      <span>{isZh ? '不限' : 'Unlimited'}</span>
                    </span>
                  ) : (
                    <>
                      <span className="text-xl font-bold font-mono tabular-nums text-slate-900 dark:text-white">
                        {tier.maxApps}
                      </span>
                      <span className="text-xs text-slate-500 dark:text-slate-400">
                        {isZh ? '个应用上限' : 'apps max'}
                      </span>
                    </>
                  )}
                </div>
                <span className="text-[11px] font-mono tabular-nums text-slate-500 dark:text-slate-400">
                  {isZh ? `${usersInTier} 位用户` : `${usersInTier} user(s)`}
                </span>
              </div>
              <div className="text-[11px] text-slate-500 dark:text-slate-400">
                {tier.allowCleanCardPage
                  ? isZh
                    ? '纯净卡片页（无顶栏）：支持'
                    : 'Clean Card Page: Included'
                  : isZh
                    ? '纯净卡片页（无顶栏）：需升级或特批'
                    : 'Clean Card Page: Upgrade / Admin only'}
              </div>
            </div>
          );
        })}
      </div>

      {/* Platform Users Table */}
      <section className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-xl overflow-hidden">
        <div className="px-5 py-4 border-b border-slate-200 dark:border-slate-800 flex flex-col md:flex-row md:items-center justify-between gap-3">
          <div>
            <h2 className="text-sm font-semibold text-slate-900 dark:text-white">
              {isZh ? `平台用户列表（${platformUsers.length}）` : `Platform Accounts (${platformUsers.length})`}
            </h2>
            <p className="text-[11px] text-slate-500 dark:text-slate-400 mt-0.5">
              {isZh
                ? '可随时调整用户商业等级或单用户配额覆盖；停用后该用户控制台会话将立即失效。'
                : 'Adjust commercial tiers or per-user overrides at any time; suspending revokes console sessions immediately.'}
            </p>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <select
              aria-label="Filter by tier"
              value={tierFilter}
              onChange={(e) => setTierFilter(e.target.value)}
              className="min-h-[34px] px-2.5 py-1 text-xs rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-700 dark:text-slate-200"
            >
              <option value="all">{isZh ? '全部等级' : 'All Tiers'}</option>
              {platformTiers.map((tier) => (
                <option key={tier.id} value={tier.id}>
                  {isZh ? tier.nameZh : tier.name}
                </option>
              ))}
            </select>

            <select
              aria-label="Filter by status"
              value={statusFilter}
              onChange={(e) => setStatusFilter(e.target.value as 'all' | 'active' | 'banned')}
              className="min-h-[34px] px-2.5 py-1 text-xs rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-700 dark:text-slate-200"
            >
              <option value="all">{isZh ? '全部状态' : 'All Status'}</option>
              <option value="active">{isZh ? '正常' : 'Active'}</option>
              <option value="banned">{isZh ? '已停用' : 'Suspended'}</option>
            </select>

            <div className="relative w-full sm:w-52">
              <Search className="w-3.5 h-3.5 text-slate-400 absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none" />
              <input
                type="search"
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                placeholder={isZh ? '搜索邮箱、姓名...' : 'Search email, name...'}
                aria-label="Search platform users"
                className="w-full min-h-[34px] pl-8 pr-3 py-1 text-xs rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
              />
            </div>
          </div>
        </div>

        <div className="overflow-x-auto">
          <table className="w-full text-left border-collapse">
            <thead>
              <tr className="border-b border-slate-200 dark:border-slate-800 text-xs font-medium text-slate-500 dark:text-slate-400 bg-slate-50/70 dark:bg-slate-900/40">
                <th className="py-3 px-4">{isZh ? '平台用户' : 'Platform User'}</th>
                <th className="py-3 px-4">{isZh ? '控制台角色' : 'Role'}</th>
                <th className="py-3 px-4">{isZh ? '商业等级' : 'Tier'}</th>
                <th className="py-3 px-4">{isZh ? '应用创建配额' : 'App Quota'}</th>
                <th className="py-3 px-4">{isZh ? '状态' : 'Status'}</th>
                <th className="py-3 px-4 text-right whitespace-nowrap">{isZh ? '操作' : 'Actions'}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100 dark:divide-slate-800/80 text-xs">
              {filteredUsers.length === 0 ? (
                <tr>
                  <td colSpan={6} className="py-10 text-center text-slate-500 dark:text-slate-400">
                    {isZh ? '没有匹配的平台用户记录。' : 'No matching platform accounts.'}
                  </td>
                </tr>
              ) : (
                filteredUsers.map((u) => {
                  const isSelf =
                    currentUser?.sub === u.id ||
                    currentUser?.email.toLowerCase() === u.email.toLowerCase();
                  const isLastActiveAdmin =
                    u.role === 'super_admin' && u.status === 'active' && activeAdminCount <= 1;
                  const blockDanger = isSelf || isLastActiveAdmin;

                  const quota = u.quota;
                  const used = quota ? quota.used : u.appCount;
                  const unlimited = u.role === 'super_admin' || Boolean(quota?.unlimited);
                  const limit = quota?.limit ?? 0;
                  const pct = unlimited ? 0 : limit > 0 ? Math.min(100, Math.round((used / limit) * 100)) : 100;
                  const quotaFull = !unlimited && used >= limit;
                  const badgeClass = TIER_BADGES[u.tierId] || TIER_BADGES.free;

                  return (
                    <tr key={u.id} className="hover:bg-slate-50/60 dark:hover:bg-slate-800/30">
                      <td className="py-3.5 px-4 align-top">
                        <div className="flex items-center gap-1.5 flex-wrap">
                          <span className="font-semibold text-sm text-slate-900 dark:text-white">
                            {u.displayName}
                          </span>
                          {isSelf && (
                            <span className="text-[11px] font-medium text-emerald-600 dark:text-emerald-400">
                              · {isZh ? '当前登录' : 'You'}
                            </span>
                          )}
                        </div>
                        <div className="font-mono text-slate-600 dark:text-slate-400">{u.email}</div>
                        <div className="mt-0.5 text-[11px] font-mono text-slate-400">{u.id}</div>
                      </td>

                      <td className="py-3.5 px-4 align-top whitespace-nowrap">
                        <span
                          className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-md font-medium text-[11px] ${
                            u.role === 'super_admin'
                              ? 'bg-indigo-50 text-indigo-700 dark:bg-indigo-950/50 dark:text-indigo-300'
                              : 'bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-300'
                          }`}
                        >
                          {u.role === 'super_admin'
                            ? isZh
                              ? '超级管理员'
                              : 'Super Admin'
                            : isZh
                              ? '普通用户'
                              : 'Developer'}
                        </span>
                      </td>

                      <td className="py-3.5 px-4 align-top whitespace-nowrap">
                        <div className="flex flex-col gap-1">
                          <span
                            className={`inline-flex items-center w-fit px-2 py-0.5 rounded-md font-medium text-[11px] ${badgeClass}`}
                          >
                            {getTierLabel(u.tierId)}
                          </span>
                          {u.maxAppsOverride !== null && u.maxAppsOverride !== undefined && u.role !== 'super_admin' && (
                            <span className="text-[11px] text-amber-700 dark:text-amber-400 font-mono">
                              {isZh
                                ? `特批配额: ${u.maxAppsOverride === 0 ? '不限' : u.maxAppsOverride}`
                                : `Override: ${u.maxAppsOverride === 0 ? 'Unlimited' : u.maxAppsOverride}`}
                            </span>
                          )}
                          {u.role !== 'super_admin' && u.allowCleanCardOverride === true && (
                            <span className="text-[11px] text-indigo-700 dark:text-indigo-400 font-medium">
                              {isZh ? '特批：纯净卡片页' : 'Override: Clean Card'}
                            </span>
                          )}
                          {u.role !== 'super_admin' && u.allowCleanCardOverride === false && (
                            <span className="text-[11px] text-slate-500 dark:text-slate-400">
                              {isZh ? '已禁：纯净卡片页' : 'Clean Card Disabled'}
                            </span>
                          )}
                        </div>
                      </td>

                      <td className="py-3.5 px-4 align-top min-w-[150px]">
                        <div className="flex items-center justify-between font-mono tabular-nums text-[11px] mb-1">
                          <span className={quotaFull ? 'text-red-600 dark:text-red-400 font-semibold' : 'text-slate-700 dark:text-slate-300'}>
                            {unlimited
                              ? `${used} / ${isZh ? '不限' : '∞'}`
                              : `${used} / ${limit}`}
                          </span>
                          {!unlimited && (
                            <span className="text-slate-400">{pct}%</span>
                          )}
                        </div>
                        {unlimited ? (
                          <div className="h-1.5 w-full rounded-full bg-amber-100 dark:bg-amber-950/50 overflow-hidden">
                            <div className="h-full w-full bg-amber-400/70 dark:bg-amber-500/60" />
                          </div>
                        ) : (
                          <div className="h-1.5 w-full rounded-full bg-slate-200 dark:bg-slate-800 overflow-hidden">
                            <div
                              className={`h-full transition-all ${
                                quotaFull
                                  ? 'bg-red-500'
                                  : pct >= 80
                                    ? 'bg-amber-500'
                                    : 'bg-indigo-500'
                              }`}
                              style={{ width: `${pct}%` }}
                            />
                          </div>
                        )}
                      </td>

                      <td className="py-3.5 px-4 align-top whitespace-nowrap">
                        {u.status === 'active' ? (
                          <span className="inline-flex items-center gap-1 text-emerald-700 dark:text-emerald-400 font-medium">
                            <CheckCircle2 className="w-3.5 h-3.5" />
                            <span>{isZh ? '正常' : 'Active'}</span>
                          </span>
                        ) : (
                          <span className="inline-flex items-center gap-1 text-red-600 dark:text-red-400 font-medium">
                            <Ban className="w-3.5 h-3.5" />
                            <span>{isZh ? '已停用' : 'Suspended'}</span>
                          </span>
                        )}
                      </td>

                      <td className="py-3.5 px-4 align-top text-right whitespace-nowrap">
                        <div className="inline-flex items-center justify-end gap-1">
                          <button
                            type="button"
                            onClick={() => openEditModal(u)}
                            aria-label={`Edit ${u.email}`}
                            title={isZh ? '编辑等级与配额' : 'Edit tier & quota'}
                            className="p-1.5 rounded-md text-slate-500 dark:text-slate-400 hover:text-indigo-600 hover:bg-indigo-50 dark:hover:bg-indigo-950/40 transition-colors"
                          >
                            <Pencil className="w-3.5 h-3.5" />
                          </button>
                          <button
                            type="button"
                            onClick={() => {
                              setResetPwdUser(u);
                              setResetPwd('');
                              setResetPwdConfirm('');
                              setPwdError(null);
                            }}
                            aria-label={`Reset password for ${u.email}`}
                            title={isZh ? '重置密码' : 'Reset password'}
                            className="p-1.5 rounded-md text-slate-500 dark:text-slate-400 hover:text-amber-600 hover:bg-amber-50 dark:hover:bg-amber-950/40 transition-colors"
                          >
                            <KeyRound className="w-3.5 h-3.5" />
                          </button>
                          <button
                            type="button"
                            disabled={blockDanger || togglingId === u.id}
                            onClick={() => void handleToggleStatus(u)}
                            aria-label={u.status === 'active' ? `Suspend ${u.email}` : `Restore ${u.email}`}
                            title={
                              blockDanger
                                ? isZh
                                  ? '无法停用当前账号或最后一个管理员'
                                  : 'Cannot suspend yourself or the last admin'
                                : u.status === 'active'
                                  ? isZh
                                    ? '停用账号'
                                    : 'Suspend account'
                                  : isZh
                                    ? '恢复账号'
                                    : 'Restore account'
                            }
                            className="p-1.5 rounded-md text-slate-500 dark:text-slate-400 hover:text-red-600 hover:bg-red-50 dark:hover:bg-red-950/40 disabled:opacity-30 disabled:cursor-not-allowed transition-colors"
                          >
                            <Ban className="w-3.5 h-3.5" />
                          </button>
                          <button
                            type="button"
                            disabled={blockDanger}
                            onClick={() => {
                              setDeleteUser(u);
                              setDeleteCascade(false);
                            }}
                            aria-label={`Delete ${u.email}`}
                            title={
                              blockDanger
                                ? isZh
                                  ? '无法删除当前账号或最后一个管理员'
                                  : 'Cannot delete yourself or the last admin'
                                : isZh
                                  ? '删除平台用户'
                                  : 'Delete platform user'
                            }
                            className="p-1.5 rounded-md text-slate-400 hover:text-red-600 hover:bg-red-50 dark:hover:bg-red-950/40 disabled:opacity-30 disabled:cursor-not-allowed transition-colors"
                          >
                            <Trash2 className="w-3.5 h-3.5" />
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      </section>

      {/* MODAL 1: Create Platform User */}
      {showCreate && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-slate-950/60 backdrop-blur-[2px]"
          role="dialog"
          aria-modal="true"
          aria-label={isZh ? '新建平台用户' : 'New Platform User'}
        >
          <form
            onSubmit={handleCreateSubmit}
            className="w-full max-w-lg bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-xl shadow-2xl overflow-hidden"
          >
            <div className="px-5 py-4 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between">
              <h2 className="text-sm font-semibold text-slate-900 dark:text-white">
                {isZh ? '新建平台用户（控制台租户）' : 'New Platform User (Console Tenant)'}
              </h2>
              <button
                type="button"
                onClick={() => setShowCreate(false)}
                aria-label="Close modal"
                className="p-1.5 rounded-lg text-slate-400 hover:text-slate-700 dark:hover:text-white"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            <div className="p-5 space-y-4">
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                <div>
                  <label htmlFor="pu-email" className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1.5">
                    {isZh ? '登录邮箱' : 'Email'}
                  </label>
                  <input
                    id="pu-email"
                    type="email"
                    required
                    autoFocus
                    value={newEmail}
                    onChange={(e) => setNewEmail(e.target.value)}
                    placeholder="tenant@company.com"
                    className="w-full min-h-[40px] px-3.5 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                  />
                </div>
                <div>
                  <label htmlFor="pu-name" className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1.5">
                    {isZh ? '显示名称' : 'Display Name'}
                  </label>
                  <input
                    id="pu-name"
                    type="text"
                    required
                    value={newName}
                    onChange={(e) => setNewName(e.target.value)}
                    placeholder="Acme Corp Dev"
                    className="w-full min-h-[40px] px-3.5 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                  />
                </div>
              </div>

              <div>
                <label htmlFor="pu-password" className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1.5">
                  {isZh ? '初始登录密码（至少 8 位）' : 'Initial Password (min 8 chars)'}
                </label>
                <input
                  id="pu-password"
                  type="password"
                  required
                  minLength={8}
                  value={newPassword}
                  onChange={(e) => setNewPassword(e.target.value)}
                  placeholder="••••••••"
                  className="w-full min-h-[40px] px-3.5 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                />
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                <div>
                  <label htmlFor="pu-role" className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1.5">
                    {isZh ? '控制台角色' : 'Console Role'}
                  </label>
                  <select
                    id="pu-role"
                    value={newRole}
                    onChange={(e) => setNewRole(e.target.value as PlatformRole)}
                    className="w-full min-h-[40px] px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                  >
                    <option value="developer">{isZh ? '普通用户（仅管理自有应用）' : 'Developer (Isolated Apps)'}</option>
                    <option value="super_admin">{isZh ? '超级管理员（全局权限）' : 'Super Admin (Full Access)'}</option>
                  </select>
                </div>

                <div>
                  <label htmlFor="pu-tier" className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1.5">
                    {isZh ? '商业等级（应用上限）' : 'Commercial Tier'}
                  </label>
                  <select
                    id="pu-tier"
                    disabled={newRole === 'super_admin'}
                    value={newRole === 'super_admin' ? 'enterprise' : newTierId}
                    onChange={(e) => setNewTierId(e.target.value)}
                    className="w-full min-h-[40px] px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white disabled:opacity-60"
                  >
                    {platformTiers.map((tier) => (
                      <option key={tier.id} value={tier.id}>
                        {isZh ? tier.nameZh : tier.name} (
                        {tier.maxApps === 0
                          ? isZh
                            ? '不限'
                            : 'Unlimited'
                          : isZh
                            ? `${tier.maxApps} 个应用`
                            : `${tier.maxApps} apps`}
                        )
                      </option>
                    ))}
                  </select>
                </div>
              </div>

              {newRole === 'developer' && (
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                  <div>
                    <label htmlFor="pu-override" className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1.5">
                      {isZh ? '单用户特批配额覆盖（可选）' : 'Custom App Limit Override'}
                    </label>
                    <input
                      id="pu-override"
                      type="number"
                      min={0}
                      max={100000}
                      value={newOverride}
                      onChange={(e) => setNewOverride(e.target.value)}
                      placeholder={isZh ? '留空沿用默认，0 表示不限' : 'Blank = default; 0 = ∞'}
                      className="w-full min-h-[40px] px-3.5 py-2 text-sm font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                    />
                  </div>
                  <div>
                    <label htmlFor="pu-clean-card" className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1.5">
                      {isZh ? '纯净卡片页（无顶栏）权限' : 'Clean Card Page Access'}
                    </label>
                    <select
                      id="pu-clean-card"
                      value={newCleanCardOverride}
                      onChange={(e) => setNewCleanCardOverride(e.target.value as 'default' | 'allow' | 'deny')}
                      className="w-full min-h-[40px] px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                    >
                      <option value="default">{isZh ? '跟随商业等级默认' : 'Follow Tier Default'}</option>
                      <option value="allow">{isZh ? '管理员特批允许' : 'Admin Override: Allow'}</option>
                      <option value="deny">{isZh ? '禁止使用' : 'Admin Override: Deny'}</option>
                    </select>
                  </div>
                </div>
              )}

              {createError && (
                <div className="text-xs text-red-600 dark:text-red-400 bg-red-50 dark:bg-red-950/40 border border-red-200 dark:border-red-900/50 rounded-lg px-3 py-2">
                  {createError}
                </div>
              )}
            </div>

            <div className="px-5 py-3.5 bg-slate-50/70 dark:bg-[#0B0F19] border-t border-slate-200 dark:border-slate-800 flex items-center justify-end gap-2">
              <button
                type="button"
                onClick={() => setShowCreate(false)}
                className="min-h-[38px] px-3.5 py-2 rounded-lg border border-slate-300 dark:border-slate-700 text-xs font-medium text-slate-700 dark:text-slate-300"
              >
                {isZh ? '取消' : 'Cancel'}
              </button>
              <button
                type="submit"
                disabled={creating}
                className="min-h-[38px] px-4 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-700 text-white text-xs font-medium disabled:opacity-60"
              >
                {creating ? '...' : isZh ? '创建用户' : 'Create User'}
              </button>
            </div>
          </form>
        </div>
      )}

      {/* MODAL 2: Edit Platform User Tier & Role */}
      {editingUser && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-slate-950/60 backdrop-blur-[2px]"
          role="dialog"
          aria-modal="true"
          aria-label={isZh ? '编辑平台用户' : 'Edit Platform User'}
        >
          <form
            onSubmit={handleEditSubmit}
            className="w-full max-w-lg bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-xl shadow-2xl overflow-hidden"
          >
            <div className="px-5 py-4 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between gap-3">
              <div className="min-w-0">
                <h2 className="text-sm font-semibold text-slate-900 dark:text-white truncate">
                  {isZh ? `编辑平台用户：${editingUser.displayName}` : `Edit Platform User: ${editingUser.displayName}`}
                </h2>
                <p className="text-[11px] font-mono text-slate-500 dark:text-slate-400 truncate">
                  {editingUser.email}
                </p>
              </div>
              <button
                type="button"
                onClick={() => setEditingUser(null)}
                aria-label="Close modal"
                className="p-1.5 rounded-lg text-slate-400 hover:text-slate-700 dark:hover:text-white"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            <div className="p-5 space-y-4">
              <div>
                <label htmlFor="edit-pu-name" className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1.5">
                  {isZh ? '显示名称' : 'Display Name'}
                </label>
                <input
                  id="edit-pu-name"
                  type="text"
                  required
                  value={editName}
                  onChange={(e) => setEditName(e.target.value)}
                  className="w-full min-h-[40px] px-3.5 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                />
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                <div>
                  <label htmlFor="edit-pu-role" className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1.5">
                    {isZh ? '控制台角色' : 'Console Role'}
                  </label>
                  <select
                    id="edit-pu-role"
                    value={editRole}
                    onChange={(e) => setEditRole(e.target.value as PlatformRole)}
                    className="w-full min-h-[40px] px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                  >
                    <option value="developer">{isZh ? '普通用户（租户隔离）' : 'Developer (Isolated)'}</option>
                    <option value="super_admin">{isZh ? '超级管理员' : 'Super Admin'}</option>
                  </select>
                </div>

                <div>
                  <label htmlFor="edit-pu-tier" className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1.5">
                    {isZh ? '商业等级' : 'Commercial Tier'}
                  </label>
                  <select
                    id="edit-pu-tier"
                    disabled={editRole === 'super_admin'}
                    value={editRole === 'super_admin' ? 'enterprise' : editTierId}
                    onChange={(e) => setEditTierId(e.target.value)}
                    className="w-full min-h-[40px] px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white disabled:opacity-60"
                  >
                    {platformTiers.map((tier) => (
                      <option key={tier.id} value={tier.id}>
                        {isZh ? tier.nameZh : tier.name} (
                        {tier.maxApps === 0 ? (isZh ? '不限' : 'Unlimited') : `${tier.maxApps}`}
                        )
                      </option>
                    ))}
                  </select>
                </div>
              </div>

              {editRole === 'developer' && (
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                  <div>
                    <label htmlFor="edit-pu-override" className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1.5">
                      {isZh ? '自定义应用上限覆盖' : 'Custom App Limit Override'}
                    </label>
                    <input
                      id="edit-pu-override"
                      type="number"
                      min={0}
                      max={100000}
                      value={editOverride}
                      onChange={(e) => setEditOverride(e.target.value)}
                      placeholder={isZh ? '留空沿用默认，0 表示不限' : 'Blank = default; 0 = ∞'}
                      className="w-full min-h-[40px] px-3.5 py-2 text-sm font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                    />
                  </div>
                  <div>
                    <label htmlFor="edit-pu-clean-card" className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1.5">
                      {isZh ? '纯净卡片页（无顶栏）权限' : 'Clean Card Page Access'}
                    </label>
                    <select
                      id="edit-pu-clean-card"
                      value={editCleanCardOverride}
                      onChange={(e) => setEditCleanCardOverride(e.target.value as 'default' | 'allow' | 'deny')}
                      className="w-full min-h-[40px] px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                    >
                      <option value="default">{isZh ? '跟随商业等级默认' : 'Follow Tier Default'}</option>
                      <option value="allow">{isZh ? '管理员特批允许' : 'Admin Override: Allow'}</option>
                      <option value="deny">{isZh ? '禁止使用' : 'Admin Override: Deny'}</option>
                    </select>
                  </div>
                </div>
              )}

              {editError && (
                <div className="text-xs text-red-600 dark:text-red-400 bg-red-50 dark:bg-red-950/40 border border-red-200 dark:border-red-900/50 rounded-lg px-3 py-2">
                  {editError}
                </div>
              )}
            </div>

            <div className="px-5 py-3.5 bg-slate-50/70 dark:bg-[#0B0F19] border-t border-slate-200 dark:border-slate-800 flex items-center justify-end gap-2">
              <button
                type="button"
                onClick={() => setEditingUser(null)}
                className="min-h-[38px] px-3.5 py-2 rounded-lg border border-slate-300 dark:border-slate-700 text-xs font-medium text-slate-700 dark:text-slate-300"
              >
                {isZh ? '取消' : 'Cancel'}
              </button>
              <button
                type="submit"
                disabled={savingEdit}
                className="min-h-[38px] px-4 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-700 text-white text-xs font-medium disabled:opacity-60"
              >
                {savingEdit ? '...' : isZh ? '保存修改' : 'Save Changes'}
              </button>
            </div>
          </form>
        </div>
      )}

      {/* MODAL 3: Reset Password */}
      {resetPwdUser && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-slate-950/60 backdrop-blur-[2px]"
          role="dialog"
          aria-modal="true"
        >
          <form
            onSubmit={handleResetPwdSubmit}
            className="w-full max-w-md bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-xl shadow-2xl overflow-hidden"
          >
            <div className="px-5 py-4 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between">
              <h3 className="text-sm font-semibold text-slate-900 dark:text-white">
                {isZh ? `重置密码：${resetPwdUser.email}` : `Reset Password: ${resetPwdUser.email}`}
              </h3>
              <button
                type="button"
                onClick={() => setResetPwdUser(null)}
                className="p-1 text-slate-400 hover:text-slate-700 dark:hover:text-white"
              >
                <X className="w-4 h-4" />
              </button>
            </div>
            <div className="p-5 space-y-3">
              <div>
                <label htmlFor="reset-pu-pwd" className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1">
                  {isZh ? '新密码（至少 8 位）' : 'New Password (min 8 chars)'}
                </label>
                <input
                  id="reset-pu-pwd"
                  type="password"
                  required
                  minLength={8}
                  value={resetPwd}
                  onChange={(e) => setResetPwd(e.target.value)}
                  className="w-full min-h-[38px] px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                />
              </div>
              <div>
                <label htmlFor="reset-pu-pwd2" className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1">
                  {isZh ? '确认新密码' : 'Confirm New Password'}
                </label>
                <input
                  id="reset-pu-pwd2"
                  type="password"
                  required
                  minLength={8}
                  value={resetPwdConfirm}
                  onChange={(e) => setResetPwdConfirm(e.target.value)}
                  className="w-full min-h-[38px] px-3 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                />
              </div>
              {pwdError && (
                <div className="text-xs text-red-600 dark:text-red-400 bg-red-50 dark:bg-red-950/40 border border-red-200 dark:border-red-900/50 rounded-lg px-3 py-2">
                  {pwdError}
                </div>
              )}
            </div>
            <div className="px-5 py-3.5 bg-slate-50/70 dark:bg-[#0B0F19] border-t border-slate-200 dark:border-slate-800 flex items-center justify-end gap-2">
              <button
                type="button"
                onClick={() => setResetPwdUser(null)}
                className="min-h-[36px] px-3.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 text-xs font-medium text-slate-700 dark:text-slate-300"
              >
                {isZh ? '取消' : 'Cancel'}
              </button>
              <button
                type="submit"
                disabled={savingPwd}
                className="min-h-[36px] px-4 py-1.5 rounded-lg bg-amber-600 hover:bg-amber-700 text-white text-xs font-medium disabled:opacity-60"
              >
                {savingPwd ? '...' : isZh ? '确认重置' : 'Reset Password'}
              </button>
            </div>
          </form>
        </div>
      )}

      {/* MODAL 4: Confirm Delete Platform User */}
      {deleteUser && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-slate-950/60 backdrop-blur-[2px]"
          role="alertdialog"
          aria-modal="true"
        >
          <div className="w-full max-w-md bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-xl shadow-2xl overflow-hidden">
            <div className="px-5 py-4 border-b border-slate-200 dark:border-slate-800 flex items-center gap-2 text-red-700 dark:text-red-400">
              <AlertTriangle className="w-4 h-4 shrink-0" />
              <h3 className="text-sm font-semibold">
                {isZh ? `确认删除平台用户「${deleteUser.email}」？` : `Delete platform user "${deleteUser.email}"?`}
              </h3>
            </div>
            <div className="p-5 space-y-3 text-xs text-slate-600 dark:text-slate-300 leading-relaxed">
              <p>
                {isZh
                  ? '删除后该用户将立即失去控制台登录权限，此操作不可撤销。'
                  : 'This user will immediately lose console access. This action cannot be undone.'}
              </p>
              {deleteUser.appCount > 0 && (
                <label className="flex items-start gap-2.5 p-3 rounded-lg border border-amber-200 dark:border-amber-900/60 bg-amber-50/70 dark:bg-amber-950/30 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={deleteCascade}
                    onChange={(e) => setDeleteCascade(e.target.checked)}
                    className="mt-0.5 rounded border-amber-400 text-red-600"
                  />
                  <span className="text-amber-900 dark:text-amber-200">
                    {isZh
                      ? `该用户当前名下有 ${deleteUser.appCount} 个 OAuth 应用。勾选以同时级联删除这些应用（否则无法删除）。`
                      : `This user owns ${deleteUser.appCount} OAuth application(s). Check to cascade-delete their applications as well.`}
                  </span>
                </label>
              )}
            </div>
            <div className="px-5 py-3.5 bg-slate-50/70 dark:bg-[#0B0F19] border-t border-slate-200 dark:border-slate-800 flex items-center justify-end gap-2">
              <button
                type="button"
                onClick={() => setDeleteUser(null)}
                className="min-h-[36px] px-3.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 text-xs font-medium text-slate-700 dark:text-slate-300"
              >
                {isZh ? '取消' : 'Cancel'}
              </button>
              <button
                type="button"
                disabled={deleting || (deleteUser.appCount > 0 && !deleteCascade)}
                onClick={() => void handleConfirmDelete()}
                className="min-h-[36px] px-4 py-1.5 rounded-lg bg-red-600 hover:bg-red-700 text-white text-xs font-medium disabled:opacity-50"
              >
                {deleting ? '...' : isZh ? '确认删除' : 'Confirm Delete'}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* MODAL 5: Edit Commercial Tier Quotas */}
      {showTiersModal && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-slate-950/60 backdrop-blur-[2px]"
          role="dialog"
          aria-modal="true"
          aria-label={isZh ? '编辑商业等级应用配额' : 'Edit Commercial Tier Quotas'}
        >
          <form
            onSubmit={handleSaveTiers}
            className="w-full max-w-2xl bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-xl shadow-2xl overflow-hidden"
          >
            <div className="px-5 py-4 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between">
              <div>
                <h2 className="text-sm font-semibold text-slate-900 dark:text-white">
                  {isZh ? '商业等级与应用配额配置' : 'Commercial Tier & Quota Policy'}
                </h2>
                <p className="text-[11px] text-slate-500 dark:text-slate-400 mt-0.5">
                  {isZh ? '设置每个等级允许创建的最大应用数量（填写 0 表示不限）。' : 'Configure maximum OAuth applications per tier (0 = unlimited).'}
                </p>
              </div>
              <button
                type="button"
                onClick={() => setShowTiersModal(false)}
                className="p-1.5 rounded-lg text-slate-400 hover:text-slate-700 dark:hover:text-white"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            <div className="p-5 space-y-3 max-h-[65vh] overflow-y-auto">
              {draftTiers.map((tier, idx) => (
                <div
                  key={tier.id}
                  className="p-3.5 rounded-lg border border-slate-200 dark:border-slate-800 bg-slate-50/50 dark:bg-slate-900/40 grid grid-cols-1 sm:grid-cols-12 gap-3 items-center"
                >
                  <div className="sm:col-span-3">
                    <div className="text-xs font-semibold text-slate-900 dark:text-white">
                      {isZh ? tier.nameZh : tier.name}
                    </div>
                    <div className="text-[11px] font-mono text-slate-400 uppercase">{tier.id}</div>
                  </div>
                  <div className="sm:col-span-3">
                    <label className="block text-[11px] text-slate-500 dark:text-slate-400 mb-1">
                      {isZh ? '应用上限 (0=不限)' : 'Max Apps (0=∞)'}
                    </label>
                    <input
                      type="number"
                      min={0}
                      max={100000}
                      required
                      value={tier.maxApps}
                      onChange={(e) => {
                        const val = Math.max(0, parseInt(e.target.value || '0', 10) || 0);
                        setDraftTiers((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, maxApps: val } : item))
                        );
                      }}
                      className="w-full min-h-[34px] px-2.5 py-1 text-xs font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                    />
                  </div>
                  <div className="sm:col-span-6">
                    <label className="block text-[11px] text-slate-500 dark:text-slate-400 mb-1">
                      {isZh ? '等级说明' : 'Description'}
                    </label>
                    <input
                      type="text"
                      value={isZh ? tier.descriptionZh : tier.description}
                      onChange={(e) => {
                        const val = e.target.value;
                        setDraftTiers((prev) =>
                          prev.map((item, i) =>
                            i === idx
                              ? isZh
                                ? { ...item, descriptionZh: val }
                                : { ...item, description: val }
                              : item
                          )
                        );
                      }}
                      className="w-full min-h-[34px] px-2.5 py-1 text-xs rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                    />
                  </div>
                  <div className="sm:col-span-12 pt-1 border-t border-slate-200/70 dark:border-slate-800/80">
                    <label className="inline-flex items-center gap-2 text-xs text-slate-700 dark:text-slate-300 cursor-pointer">
                      <input
                        type="checkbox"
                        checked={Boolean(tier.allowCleanCardPage)}
                        onChange={(e) => {
                          const checked = e.target.checked;
                          setDraftTiers((prev) =>
                            prev.map((item, i) => (i === idx ? { ...item, allowCleanCardPage: checked } : item))
                          );
                        }}
                        className="rounded border-slate-300 dark:border-slate-700 text-indigo-600 focus:ring-indigo-500"
                      />
                      <span>
                        {isZh
                          ? '允许该等级用户开启「纯净卡片页（去掉顶栏）」'
                          : 'Allow Clean Card Page (no header) for this tier'}
                      </span>
                    </label>
                  </div>
                </div>
              ))}

              {tiersError && (
                <div className="text-xs text-red-600 dark:text-red-400 bg-red-50 dark:bg-red-950/40 border border-red-200 dark:border-red-900/50 rounded-lg px-3 py-2">
                  {tiersError}
                </div>
              )}
            </div>

            <div className="px-5 py-3.5 bg-slate-50/70 dark:bg-[#0B0F19] border-t border-slate-200 dark:border-slate-800 flex items-center justify-end gap-2">
              <button
                type="button"
                onClick={() => setShowTiersModal(false)}
                className="min-h-[38px] px-3.5 py-2 rounded-lg border border-slate-300 dark:border-slate-700 text-xs font-medium text-slate-700 dark:text-slate-300"
              >
                {isZh ? '取消' : 'Cancel'}
              </button>
              <button
                type="submit"
                disabled={savingTiers}
                className="min-h-[38px] px-4 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-700 text-white text-xs font-medium disabled:opacity-60"
              >
                {savingTiers ? '...' : isZh ? '保存配额配置' : 'Save Tier Quotas'}
              </button>
            </div>
          </form>
        </div>
      )}
    </div>
  );
}
