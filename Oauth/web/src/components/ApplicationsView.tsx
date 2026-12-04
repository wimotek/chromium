import React, { useMemo, useState } from 'react';
import {
  Plus,
  Copy,
  Check,
  Eye,
  EyeOff,
  Trash2,
  X,
  Pencil,
  KeyRound,
  AlertTriangle,
  Lock,
  Unlock,
  Ban,
  Power,
  PowerOff,
  Layers,
  User,
  LayoutTemplate,
  Search,
  ShieldCheck,
  ShieldOff,
  RotateCcw,
  Clock,
} from 'lucide-react';
import type { AppQuotaStatus, AuthUser, Locale, OAuthApplication, RedirectUriEntry } from '../types';
import { TRANSLATIONS } from '../lib/i18n';
import { toast } from '../lib/toast';
import { buildRedirectUriEntries, serializeRedirectUriEntries } from '../lib/redirectUriRemarks';
import {
  DEFAULT_GLOBAL_SESSION_TTL_HOURS,
  MAX_SESSION_TTL_HOURS,
  MIN_SESSION_TTL_HOURS,
  SESSION_TTL_PRESETS,
  formatSessionTtlHours,
  sanitizeAppSessionTtlHours,
  sanitizeGlobalSessionTtlHours,
} from '../lib/sessionTtl';
import { RedirectUriRowsEditor } from './RedirectUriRowsEditor';

interface ApplicationsViewProps {
  locale: Locale;
  applications: OAuthApplication[];
  globalSessionTtlHours?: number;
  currentUser?: AuthUser | null;
  quota?: AppQuotaStatus | null;
  isSuperAdmin?: boolean;
  onCreateApp: (payload: {
    name: string;
    description: string;
    redirectUris: string;
    redirectUriRemarks?: Record<string, string>;
    sessionTtlHours?: number | null;
    requirePkce?: boolean;
  }) => Promise<void>;
  onUpdateApp: (
    id: string,
    payload: {
      name: string;
      description: string;
      redirectUris: string;
      redirectUriRemarks?: Record<string, string>;
      sessionTtlHours?: number | null;
      requirePkce?: boolean;
      scopes?: string[];
    }
  ) => Promise<void>;
  onToggleLock: (id: string, locked: boolean) => Promise<void>;
  onToggleDisable: (id: string, disabled: boolean) => Promise<void>;
  onToggleCleanCard?: (id: string, authorized: boolean) => Promise<void>;
  onResetSecret: (id: string) => Promise<string | null>;
  onDeleteApp: (id: string) => Promise<void>;
  onTestAppFlow?: (clientId: string) => void;
}

function AppSessionTtlEditor({
  idPrefix,
  isZh,
  globalHours,
  value,
  onChange,
}: {
  idPrefix: string;
  isZh: boolean;
  globalHours: number;
  value: number | null;
  onChange: (next: number | null) => void;
}) {
  const isCustom = value !== null;
  const safeGlobal = sanitizeGlobalSessionTtlHours(globalHours, DEFAULT_GLOBAL_SESSION_TTL_HOURS);
  const customHours = value ?? 24;

  return (
    <div className="rounded-lg border border-slate-200 dark:border-slate-800 bg-slate-50/70 dark:bg-slate-900/40 p-3.5 space-y-3">
      <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
        <div className="flex items-center gap-1.5">
          <Clock className="w-3.5 h-3.5 text-indigo-600 dark:text-indigo-400 shrink-0" />
          <span className="text-xs font-medium text-slate-800 dark:text-slate-200">
            {isZh ? '登录态有效期（会话 TTL）' : 'Session Lifetime Override (TTL)'}
          </span>
        </div>
        <div className="inline-flex rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 p-0.5 self-start sm:self-auto">
          <button
            type="button"
            aria-pressed={!isCustom}
            onClick={() => onChange(null)}
            className={`px-2.5 py-1 rounded-md text-[11px] font-medium transition-colors ${
              !isCustom
                ? 'bg-indigo-600 text-white'
                : 'text-slate-600 dark:text-slate-300 hover:text-slate-900 dark:hover:text-white'
            }`}
          >
            {isZh ? `跟随全局 · ${formatSessionTtlHours(safeGlobal, true)}` : `Global · ${formatSessionTtlHours(safeGlobal, false)}`}
          </button>
          <button
            type="button"
            aria-pressed={isCustom}
            onClick={() => onChange(isCustom ? customHours : 24)}
            className={`px-2.5 py-1 rounded-md text-[11px] font-medium transition-colors ${
              isCustom
                ? 'bg-indigo-600 text-white'
                : 'text-slate-600 dark:text-slate-300 hover:text-slate-900 dark:hover:text-white'
            }`}
          >
            {isZh ? '按应用自定义' : 'Custom'}
          </button>
        </div>
      </div>

      {isCustom ? (
        <div className="flex flex-col sm:flex-row sm:items-end justify-between gap-3 pt-1">
          <div className="flex flex-wrap items-center gap-1.5">
            {SESSION_TTL_PRESETS.map((preset) => {
              const active = customHours === preset.hours;
              return (
                <button
                  key={preset.hours}
                  type="button"
                  onClick={() => onChange(preset.hours)}
                  className={`px-2.5 py-1 rounded-md border text-[11px] font-medium transition-colors ${
                    active
                      ? 'border-indigo-600 bg-indigo-50 text-indigo-700 dark:border-indigo-500 dark:bg-indigo-950/50 dark:text-indigo-300'
                      : 'border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-700 dark:text-slate-300 hover:bg-slate-100 dark:hover:bg-slate-800'
                  }`}
                >
                  {isZh ? preset.labelZh : preset.labelEn}
                </button>
              );
            })}
          </div>

          <div className="w-full sm:w-44 shrink-0">
            <label
              htmlFor={`${idPrefix}-session-ttl`}
              className="block text-[11px] font-medium text-slate-600 dark:text-slate-400 mb-1"
            >
              {isZh
                ? `自定义小时数 (${MIN_SESSION_TTL_HOURS}-${MAX_SESSION_TTL_HOURS})`
                : `Hours (${MIN_SESSION_TTL_HOURS}-${MAX_SESSION_TTL_HOURS})`}
            </label>
            <div className="relative">
              <input
                id={`${idPrefix}-session-ttl`}
                type="number"
                min={MIN_SESSION_TTL_HOURS}
                max={MAX_SESSION_TTL_HOURS}
                step={1}
                value={customHours}
                onChange={(e) => {
                  const parsed = Number(e.target.value);
                  onChange(Number.isFinite(parsed) && parsed > 0 ? Math.min(MAX_SESSION_TTL_HOURS, Math.round(parsed)) : MIN_SESSION_TTL_HOURS);
                }}
                className="w-full min-h-[34px] pl-2.5 pr-12 py-1 text-xs font-mono tabular-nums rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
              />
              <span className="absolute right-2.5 top-1/2 -translate-y-1/2 text-[11px] text-slate-400 pointer-events-none">
                {isZh ? '小时' : 'hrs'}
              </span>
            </div>
          </div>
        </div>
      ) : (
        <p className="text-[11px] text-slate-500 dark:text-slate-400">
          {isZh
            ? `当前将自动继承安全策略中的全局默认值（${formatSessionTtlHours(safeGlobal, true)}）；高敏应用可切换为「按应用自定义」缩短免登录窗口。`
            : `Inherits the global Security Policy default (${formatSessionTtlHours(safeGlobal, false)}). Switch to Custom to tighten or extend SSO and Refresh Token lifetime for this app.`}
        </p>
      )}
    </div>
  );
}

function AppPkceEditor({
  isZh,
  value,
  onChange,
}: {
  isZh: boolean;
  value: boolean;
  onChange: (next: boolean) => void;
}) {
  return (
    <div
      className={`rounded-lg border p-3.5 space-y-2.5 ${
        value
          ? 'border-slate-200 dark:border-slate-800 bg-slate-50/70 dark:bg-slate-900/40'
          : 'border-amber-200 dark:border-amber-900/60 bg-amber-50/60 dark:bg-amber-950/20'
      }`}
    >
      <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
        <div className="flex items-center gap-1.5">
          {value ? (
            <ShieldCheck className="w-3.5 h-3.5 text-indigo-600 dark:text-indigo-400 shrink-0" />
          ) : (
            <ShieldOff className="w-3.5 h-3.5 text-amber-600 dark:text-amber-400 shrink-0" />
          )}
          <span className="text-xs font-medium text-slate-800 dark:text-slate-200">
            {isZh ? 'PKCE (S256) 校验策略' : 'PKCE (S256) Enforcement'}
          </span>
        </div>
        <div className="inline-flex rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 p-0.5 self-start sm:self-auto">
          <button
            type="button"
            aria-pressed={value}
            onClick={() => onChange(true)}
            className={`px-2.5 py-1 rounded-md text-[11px] font-medium transition-colors ${
              value
                ? 'bg-indigo-600 text-white'
                : 'text-slate-600 dark:text-slate-300 hover:text-slate-900 dark:hover:text-white'
            }`}
          >
            {isZh ? '强制开启 S256（默认）' : 'Enforced S256 (Default)'}
          </button>
          <button
            type="button"
            aria-pressed={!value}
            onClick={() => onChange(false)}
            className={`px-2.5 py-1 rounded-md text-[11px] font-medium transition-colors ${
              !value
                ? 'bg-amber-600 text-white'
                : 'text-slate-600 dark:text-slate-300 hover:text-slate-900 dark:hover:text-white'
            }`}
          >
            {isZh ? '关闭 PKCE S256' : 'Disable PKCE S256'}
          </button>
        </div>
      </div>

      <p
        className={`text-[11px] leading-relaxed ${
          value ? 'text-slate-500 dark:text-slate-400' : 'text-amber-800 dark:text-amber-300'
        }`}
      >
        {value
          ? isZh
            ? '默认强制开启：授权请求必须携带 code_challenge 与 code_challenge_method=S256，换取 Token 时强制校验 code_verifier（符合 OAuth 2.1 / RFC 7636 安全基线）。'
            : 'Enforced by default: /oauth/authorize requires code_challenge with method S256, and /oauth/token verifies code_verifier (OAuth 2.1 / RFC 7636).'
          : isZh
            ? '已关闭强制校验：仅建议用于不支持 PKCE 的传统机密客户端（仍强制校验 Client Secret）。若客户端主动携带 code_challenge，服务端依然会严格校验 S256 防止降级攻击。'
            : 'Enforcement disabled for legacy confidential clients that do not send PKCE parameters (Client Secret is still required). If a client sends code_challenge, S256 verification is still strictly enforced.'}
      </p>
    </div>
  );
}

export function ApplicationsView({
  locale,
  applications,
  globalSessionTtlHours = DEFAULT_GLOBAL_SESSION_TTL_HOURS,
  currentUser,
  quota,
  isSuperAdmin = true,
  onCreateApp,
  onUpdateApp,
  onToggleLock,
  onToggleDisable,
  onToggleCleanCard,
  onResetSecret,
  onDeleteApp,
}: ApplicationsViewProps) {
  const t = TRANSLATIONS[locale];
  const isZh = locale === 'zh-CN' || locale === 'zh-TW';
  const safeGlobalTtlHours = sanitizeGlobalSessionTtlHours(
    globalSessionTtlHours,
    DEFAULT_GLOBAL_SESSION_TTL_HOURS
  );
  const [ownerFilter, setOwnerFilter] = useState<string>('all');
  const [statusFilter, setStatusFilter] = useState<'all' | 'active' | 'disabled' | 'locked' | 'clean_card' | 'oauth_idp_only' | 'pkce_disabled'>('all');
  const [searchQuery, setSearchQuery] = useState<string>('');
  const [showCreate, setShowCreate] = useState(false);
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [createUriEntries, setCreateUriEntries] = useState<RedirectUriEntry[]>([
    { uri: 'https://app.example.com/auth/callback', remark: '' },
  ]);
  const [createSessionTtlHours, setCreateSessionTtlHours] = useState<number | null>(null);
  const [createRequirePkce, setCreateRequirePkce] = useState<boolean>(true);
  const [creating, setCreating] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // Edit Application Modal state
  const [editingApp, setEditingApp] = useState<OAuthApplication | null>(null);
  const [editName, setEditName] = useState('');
  const [editDescription, setEditDescription] = useState('');
  const [editUriEntries, setEditUriEntries] = useState<RedirectUriEntry[]>([]);
  const [editSessionTtlHours, setEditSessionTtlHours] = useState<number | null>(null);
  const [editRequirePkce, setEditRequirePkce] = useState<boolean>(true);
  const [savingEdit, setSavingEdit] = useState(false);
  const [editError, setEditError] = useState<string | null>(null);

  // Lock / Disable / Clean Card / Reset Secret / Delete modal state
  const [lockingId, setLockingId] = useState<string | null>(null);
  const [disablingId, setDisablingId] = useState<string | null>(null);
  const [cleanCardBusyId, setCleanCardBusyId] = useState<string | null>(null);
  const [confirmResetApp, setConfirmResetApp] = useState<OAuthApplication | null>(null);
  const [resettingId, setResettingId] = useState<string | null>(null);
  const [confirmDeleteApp, setConfirmDeleteApp] = useState<OAuthApplication | null>(null);
  const [deletingId, setDeletingId] = useState<string | null>(null);

  const [revealedIds, setRevealedIds] = useState<Record<string, boolean>>({});
  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  async function copy(key: string, text: string) {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedKey(key);
      setTimeout(() => setCopiedKey(null), 1500);
    } catch {
      // ignore clipboard errors
    }
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    const { redirectUris, redirectUriList, redirectUriRemarks } = serializeRedirectUriEntries(createUriEntries);
    if (redirectUriList.length === 0) {
      setError(isZh ? '请至少填写一条有效的回调地址。' : 'Please provide at least one valid redirect URI.');
      return;
    }
    setCreating(true);
    setError(null);
    try {
      await onCreateApp({
        name,
        description,
        redirectUris,
        redirectUriRemarks,
        sessionTtlHours: sanitizeAppSessionTtlHours(createSessionTtlHours),
        requirePkce: createRequirePkce,
      });
      setName('');
      setDescription('');
      setCreateUriEntries([{ uri: 'https://app.example.com/auth/callback', remark: '' }]);
      setCreateSessionTtlHours(null);
      setCreateRequirePkce(true);
      setShowCreate(false);
      toast.success(isZh ? '新 OIDC 客户端应用已创建。' : 'New OIDC client application created.');
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to create application');
    } finally {
      setCreating(false);
    }
  }

  function startEdit(app: OAuthApplication) {
    if (app.locked) {
      toast.warning(
        isZh ? '该应用已锁定，请先解锁后再修改。' : 'This application is locked. Unlock it before editing.'
      );
      return;
    }
    setEditingApp(app);
    setEditName(app.name);
    setEditDescription(app.description || '');
    setEditUriEntries(buildRedirectUriEntries(app.redirectUris, app.redirectUriRemarks));
    setEditSessionTtlHours(sanitizeAppSessionTtlHours(app.sessionTtlHours));
    setEditRequirePkce(app.requirePkce !== false);
    setEditError(null);
  }

  async function handleSaveEdit(e: React.FormEvent) {
    e.preventDefault();
    if (!editingApp) return;
    const { redirectUris, redirectUriList, redirectUriRemarks } = serializeRedirectUriEntries(editUriEntries);
    if (redirectUriList.length === 0) {
      setEditError(isZh ? '请至少保留一条有效的回调地址。' : 'Please provide at least one valid redirect URI.');
      return;
    }
    setSavingEdit(true);
    setEditError(null);
    try {
      await onUpdateApp(editingApp.id, {
        name: editName,
        description: editDescription,
        redirectUris,
        redirectUriRemarks,
        sessionTtlHours: sanitizeAppSessionTtlHours(editSessionTtlHours),
        requirePkce: editRequirePkce,
        scopes: editingApp.scopes,
      });
      toast.success(
        isZh ? `已更新应用「${editName.trim()}」。` : `Updated application "${editName.trim()}".`
      );
      setEditingApp(null);
    } catch (err) {
      setEditError(err instanceof Error ? err.message : 'Failed to update application');
    } finally {
      setSavingEdit(false);
    }
  }

  async function handleToggleLock(app: OAuthApplication) {
    const nextLocked = !app.locked;
    setLockingId(app.id);
    try {
      await onToggleLock(app.id, nextLocked);
      toast.success(
        nextLocked
          ? isZh
            ? `已锁定应用「${app.name}」，防误删、防修改配置及密钥（不影响正常 OAuth 登录）。`
            : `Locked "${app.name}". Editing, secret reset, and deletion are blocked (OAuth sign-in stays active).`
          : isZh
            ? `已解锁应用「${app.name}」，现在可以编辑或删除。`
            : `Unlocked "${app.name}".`
      );
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to toggle lock');
    } finally {
      setLockingId(null);
    }
  }

  async function handleToggleDisable(app: OAuthApplication) {
    const nextDisabled = !app.disabled;
    setDisablingId(app.id);
    try {
      await onToggleDisable(app.id, nextDisabled);
      toast.success(
        nextDisabled
          ? isZh
            ? `已禁用应用「${app.name}」，该应用的 OAuth 登录授权与 Token 换取已暂停。`
            : `Disabled "${app.name}". OAuth authorization and token exchange are now blocked.`
          : isZh
            ? `已重新启用应用「${app.name}」，现可正常发起 OAuth 登录。`
            : `Re-enabled "${app.name}". OAuth authorization and token exchange are active again.`
      );
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to toggle application status');
    } finally {
      setDisablingId(null);
    }
  }

  async function handleToggleCleanCard(app: OAuthApplication) {
    if (!onToggleCleanCard) return;
    const nextAuth = !app.cleanCardAuthorized;
    setCleanCardBusyId(app.id);
    try {
      await onToggleCleanCard(app.id, nextAuth);
      toast.success(
        nextAuth
          ? isZh
            ? `已为应用「${app.name}」特批开启纯净卡片页（无顶栏）权限，所有者现可在样式工坊启用。`
            : `Authorized Clean Card Page (no header) for "${app.name}".`
          : isZh
            ? `已撤销应用「${app.name}」的管理员特批纯净卡片页权限（将按用户等级策略判断）。`
            : `Revoked per-app Clean Card Page authorization for "${app.name}".`
      );
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to toggle clean card authorization');
    } finally {
      setCleanCardBusyId(null);
    }
  }

  async function handleConfirmResetSecret() {
    if (!confirmResetApp) return;
    const target = confirmResetApp;
    setResettingId(target.id);
    try {
      const newSecret = await onResetSecret(target.id);
      setRevealedIds((prev) => ({ ...prev, [target.id]: true }));
      setConfirmResetApp(null);
      toast.success(
        isZh
          ? `已为「${target.name}」重置新的 Client Secret，旧密钥立即失效，请及时更新下游配置。`
          : `Client Secret rotated for "${target.name}". Previous secret is now invalid.`,
        {
          durationMs: 6500,
          copyable: newSecret
            ? {
                value: newSecret,
                copyLabel: isZh ? '复制新密钥' : 'Copy',
                copiedLabel: isZh ? '已复制' : 'Copied',
              }
            : undefined,
        }
      );
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to reset client secret');
      setConfirmResetApp(null);
    } finally {
      setResettingId(null);
    }
  }

  async function handleConfirmDelete() {
    if (!confirmDeleteApp) return;
    const target = confirmDeleteApp;
    setDeletingId(target.id);
    try {
      await onDeleteApp(target.id);
      setConfirmDeleteApp(null);
      toast.success(
        isZh
          ? `已删除应用「${target.name}」（${target.clientId}）。`
          : `Deleted application "${target.name}" (${target.clientId}).`
      );
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to delete application');
      setConfirmDeleteApp(null);
    } finally {
      setDeletingId(null);
    }
  }

  const distinctOwners = useMemo(() => {
    const map = new Map<string, { id: string; name: string; email: string; count: number; label: string }>();
    for (const app of applications) {
      const id = app.ownerId || '__unassigned__';
      const existing = map.get(id);
      if (existing) {
        existing.count += 1;
        continue;
      }
      const ownerName = app.ownerName || '';
      const ownerEmail = app.ownerEmail || '';
      const baseLabel =
        ownerName && ownerEmail
          ? `${ownerName} (${ownerEmail})`
          : ownerEmail || ownerName || (id === '__unassigned__' ? (isZh ? '未分配' : 'Unassigned') : id);
      map.set(id, { id, name: ownerName, email: ownerEmail, count: 1, label: baseLabel });
    }
    return Array.from(map.values()).sort((a, b) => b.count - a.count || a.label.localeCompare(b.label));
  }, [applications, isZh]);

  const hasActiveFilters = Boolean(
    isSuperAdmin && (ownerFilter !== 'all' || statusFilter !== 'all' || searchQuery.trim().length > 0)
  );

  const visibleApplications = useMemo(() => {
    if (!isSuperAdmin) return applications;
    const q = searchQuery.trim().toLowerCase();
    return applications.filter((a) => {
      if (ownerFilter !== 'all') {
        const appOwnerId = a.ownerId || '__unassigned__';
        if (appOwnerId !== ownerFilter) return false;
      }
      if (statusFilter === 'active' && a.disabled) return false;
      if (statusFilter === 'disabled' && !a.disabled) return false;
      if (statusFilter === 'locked' && !a.locked) return false;
      if (statusFilter === 'clean_card' && !(a.loginTheme?.cleanCardMode && a.cleanCardEligible)) return false;
      if (statusFilter === 'oauth_idp_only' && !(a.loginTheme?.oauthIdpOnly && a.cleanCardEligible)) return false;
      if (statusFilter === 'pkce_disabled' && a.requirePkce !== false) return false;
      if (q) {
        const haystack = [
          a.name,
          a.description || '',
          a.clientId,
          a.ownerName || '',
          a.ownerEmail || '',
          a.ownerId || '',
          ...(a.redirectUris || []),
          ...Object.values(a.redirectUriRemarks || {}),
        ]
          .join(' ')
          .toLowerCase();
        if (!haystack.includes(q)) return false;
      }
      return true;
    });
  }, [applications, isSuperAdmin, ownerFilter, statusFilter, searchQuery]);

  function resetAdminFilters() {
    setOwnerFilter('all');
    setStatusFilter('all');
    setSearchQuery('');
  }

  const quotaBlocked = !isSuperAdmin && Boolean(quota && !quota.canCreate);
  const quotaPct =
    quota && !quota.unlimited && quota.limit > 0
      ? Math.min(100, Math.round((quota.used / quota.limit) * 100))
      : 0;

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-col sm:flex-row sm:items-end justify-between gap-4">
        <div>
          <h1 className="font-display text-2xl font-bold tracking-tight text-slate-900 dark:text-white">
            {t.appsTitle}
          </h1>
          <p className="mt-1 text-sm text-slate-600 dark:text-slate-400">
            {isSuperAdmin
              ? t.appsSubtitle
              : isZh
                ? '租户隔离工作区：仅展示与管理您当前账号名下的 OAuth 应用客户端。'
                : 'Isolated developer workspace: view and manage only the OAuth client applications owned by your account.'}
          </p>
        </div>

        <div className="flex items-center gap-2 shrink-0">
          <button
            type="button"
            disabled={quotaBlocked}
            title={
              quotaBlocked
                ? isZh
                  ? '已达当前等级应用创建上限，请联系管理员升级套餐'
                  : 'Application quota reached for your tier. Contact your administrator to upgrade.'
                : undefined
            }
            onClick={() => {
              setError(null);
              setShowCreate(true);
            }}
            className="min-h-[40px] px-4 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-700 disabled:bg-slate-300 dark:disabled:bg-slate-800 disabled:text-slate-500 disabled:cursor-not-allowed text-white text-xs font-medium flex items-center gap-1.5 whitespace-nowrap shrink-0 transition-colors"
          >
            <Plus className="w-4 h-4" />
            <span>{quotaBlocked ? (isZh ? '已达配额上限' : 'Quota Reached') : t.createApp}</span>
          </button>
        </div>
      </div>

      {/* Super Admin Global Search & Filter Toolbar */}
      {isSuperAdmin && (
        <div className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-xl p-3.5 flex flex-col lg:flex-row lg:items-center gap-3">
          <div className="relative flex-1 min-w-[220px]">
            <Search className="w-4 h-4 text-slate-400 absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none" />
            <input
              type="text"
              aria-label={isZh ? '搜索应用名称、Client ID、回调地址或所属用户' : 'Search applications by name, Client ID, URI, or owner'}
              value={searchQuery}
              onChange={(e) => setSearchQuery(e.target.value)}
              placeholder={
                isZh
                  ? '搜索应用名称、Client ID、回调地址/备注、所属用户姓名或邮箱...'
                  : 'Search app name, Client ID, redirect URI/remark, or owner...'
              }
              className="w-full min-h-[38px] pl-9 pr-8 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-xs text-slate-800 dark:text-slate-100 placeholder:text-slate-400 focus:outline-none focus:ring-2 focus:ring-indigo-500/30 focus:border-indigo-500"
            />
            {searchQuery && (
              <button
                type="button"
                onClick={() => setSearchQuery('')}
                aria-label={isZh ? '清空搜索' : 'Clear search'}
                className="absolute right-2 top-1/2 -translate-y-1/2 p-1 rounded text-slate-400 hover:text-slate-700 dark:hover:text-slate-200"
              >
                <X className="w-3.5 h-3.5" />
              </button>
            )}
          </div>

          <div className="flex flex-wrap items-center gap-2 shrink-0">
            <select
              aria-label={isZh ? '按所属用户筛选' : 'Filter applications by owner'}
              value={ownerFilter}
              onChange={(e) => setOwnerFilter(e.target.value)}
              className="min-h-[38px] max-w-[240px] px-3 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-xs text-slate-700 dark:text-slate-200"
            >
              <option value="all">
                {isZh ? `全部所属用户 (${applications.length})` : `All Owners (${applications.length})`}
              </option>
              {distinctOwners.map((owner) => (
                <option key={owner.id} value={owner.id}>
                  {owner.label} · {owner.count}
                </option>
              ))}
            </select>

            <select
              aria-label={isZh ? '按状态与模式筛选' : 'Filter applications by status'}
              value={statusFilter}
              onChange={(e) =>
                setStatusFilter(
                  e.target.value as 'all' | 'active' | 'disabled' | 'locked' | 'clean_card' | 'oauth_idp_only' | 'pkce_disabled'
                )
              }
              className="min-h-[38px] px-3 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-xs text-slate-700 dark:text-slate-200"
            >
              <option value="all">{isZh ? '全部状态' : 'All Statuses'}</option>
              <option value="active">{isZh ? '已启用' : 'Active'}</option>
              <option value="disabled">{isZh ? '已禁用' : 'Disabled'}</option>
              <option value="locked">{isZh ? '已锁定' : 'Locked'}</option>
              <option value="clean_card">{isZh ? '纯净卡片页' : 'Clean Card Mode'}</option>
              <option value="oauth_idp_only">{isZh ? '仅 OAuth IdP 登录' : 'OAuth IdP Only'}</option>
              <option value="pkce_disabled">{isZh ? '已关闭 PKCE S256' : 'PKCE S256 Disabled'}</option>
            </select>

            {hasActiveFilters && (
              <button
                type="button"
                onClick={resetAdminFilters}
                className="min-h-[38px] px-2.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-slate-50 dark:bg-slate-800/80 hover:bg-slate-100 dark:hover:bg-slate-800 text-xs font-medium text-slate-700 dark:text-slate-200 inline-flex items-center gap-1 transition-colors"
              >
                <RotateCcw className="w-3.5 h-3.5" />
                <span>{isZh ? '重置' : 'Reset'}</span>
              </button>
            )}

            <span className="text-[11px] font-mono tabular-nums text-slate-500 dark:text-slate-400 px-1 whitespace-nowrap">
              {isZh
                ? `显示 ${visibleApplications.length} / ${applications.length}`
                : `${visibleApplications.length} / ${applications.length}`}
            </span>
          </div>
        </div>
      )}

      {/* Developer Tier & Application Quota Banner */}
      {!isSuperAdmin && quota && (
        <div
          className={`rounded-xl border px-4 py-3.5 flex flex-col sm:flex-row sm:items-center justify-between gap-4 ${
            quotaBlocked
              ? 'bg-amber-50/80 dark:bg-amber-950/25 border-amber-200 dark:border-amber-900/60'
              : 'bg-white dark:bg-[#111827] border-slate-200 dark:border-slate-800'
          }`}
        >
          <div className="flex items-start gap-3 min-w-0">
            <div className="p-2 rounded-lg bg-indigo-50 dark:bg-indigo-950/50 text-indigo-600 dark:text-indigo-400 shrink-0">
              <Layers className="w-4 h-4" />
            </div>
            <div className="min-w-0 space-y-1">
              <div className="flex items-center gap-2 flex-wrap">
                <span className="text-xs font-semibold text-slate-900 dark:text-white">
                  {isZh
                    ? `当前账号等级：${quota.tierNameZh}`
                    : `Current Tier: ${quota.tierName}`}
                </span>
                {quota.overrideActive && (
                  <span className="text-[11px] font-mono text-amber-700 dark:text-amber-400">
                    ({isZh ? '管理员特批配额' : 'Custom Quota'})
                  </span>
                )}
                {currentUser?.email && (
                  <span className="text-[11px] font-mono text-slate-400">· {currentUser.email}</span>
                )}
              </div>
              <p className="text-xs text-slate-600 dark:text-slate-400">
                {quota.unlimited
                  ? isZh
                    ? `您当前已创建 ${quota.used} 个应用，当前等级支持不限数量创建。`
                    : `You have created ${quota.used} application(s). Your tier includes unlimited applications.`
                  : quotaBlocked
                    ? isZh
                      ? `已达到当前等级上限（${quota.used} / ${quota.limit} 个应用），无法继续新建；如需更多配额请联系管理员升级账号等级。`
                      : `Application limit reached (${quota.used} / ${quota.limit}). Delete an unused app or ask an administrator to upgrade your tier.`
                    : isZh
                      ? `已使用 ${quota.used} / ${quota.limit} 个应用配额，还可新建 ${quota.remaining ?? 0} 个应用。`
                      : `Using ${quota.used} of ${quota.limit} application slots (${quota.remaining ?? 0} remaining).`}
              </p>
            </div>
          </div>

          <div className="w-full sm:w-48 shrink-0">
            <div className="flex items-center justify-between text-[11px] font-mono tabular-nums mb-1">
              <span className="text-slate-500 dark:text-slate-400">{isZh ? '应用配额' : 'Quota'}</span>
              <span className={quotaBlocked ? 'font-semibold text-amber-700 dark:text-amber-400' : 'font-semibold text-slate-900 dark:text-white'}>
                {quota.unlimited ? `${quota.used} / ${isZh ? '不限' : '∞'}` : `${quota.used} / ${quota.limit}`}
              </span>
            </div>
            <div className="h-2 w-full rounded-full bg-slate-200 dark:bg-slate-800 overflow-hidden">
              <div
                className={`h-full transition-all ${
                  quota.unlimited
                    ? 'bg-emerald-500 w-full opacity-60'
                    : quotaBlocked
                      ? 'bg-amber-500'
                      : 'bg-indigo-600'
                }`}
                style={quota.unlimited ? undefined : { width: `${quotaPct}%` }}
              />
            </div>
          </div>
        </div>
      )}

      {/* Applications Table */}
      <div className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-xl overflow-hidden">
        <div className="overflow-x-auto">
          <table className="w-full text-left border-collapse">
            <thead>
              <tr className="border-b border-slate-200 dark:border-slate-800 text-xs font-medium text-slate-500 dark:text-slate-400 bg-slate-50/70 dark:bg-slate-900/40">
                <th className="py-3 px-4">{isZh ? '应用名称' : 'Application'}</th>
                {isSuperAdmin && <th className="py-3 px-4 whitespace-nowrap">{isZh ? '所属用户' : 'Owner'}</th>}
                <th className="py-3 px-4">{isZh ? '客户端凭证' : 'Credentials'}</th>
                <th className="py-3 px-4">{isZh ? '回调白名单' : 'Redirect URIs'}</th>
                <th className="py-3 px-4 text-right whitespace-nowrap">{isZh ? '操作' : 'Actions'}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100 dark:divide-slate-800/80 text-xs">
              {visibleApplications.map((app) => {
                const revealed = Boolean(revealedIds[app.id]);
                const maskedSecret = `${app.clientSecret.slice(0, 8)}••••••••••••`;
                const isLocked = Boolean(app.locked);
                const isDisabled = Boolean(app.disabled);

                return (
                  <tr
                    key={app.id}
                    className={`hover:bg-slate-50/60 dark:hover:bg-slate-800/30 transition-colors ${
                      isDisabled ? 'bg-slate-50/40 dark:bg-slate-900/30' : ''
                    }`}
                  >
                    <td className="py-3.5 px-4 align-top min-w-[190px] max-w-[260px]">
                      <div className="flex items-center gap-1.5 flex-wrap">
                        <span
                          className={`font-semibold text-sm ${
                            isDisabled
                              ? 'text-slate-400 dark:text-slate-500 line-through'
                              : 'text-slate-900 dark:text-white'
                          }`}
                        >
                          {app.name}
                        </span>
                        {isDisabled && (
                          <span
                            className="inline-flex items-center gap-1 text-[11px] font-medium text-red-600 dark:text-red-400"
                            title={
                              isZh
                                ? '应用已禁用，OAuth 登录与 Token 换取已阻断'
                                : 'Disabled: OAuth sign-in and token exchange are blocked'
                            }
                          >
                            <Ban className="w-3 h-3" />
                            <span>{isZh ? '已禁用' : 'Disabled'}</span>
                          </span>
                        )}
                        {isLocked && (
                          <span
                            className="inline-flex items-center gap-1 text-[11px] font-medium text-amber-700 dark:text-amber-400"
                            title={
                              isZh
                                ? '应用已锁定，防删防改（不影响正常登录）'
                                : 'Locked against edits and deletion (sign-in unaffected)'
                            }
                          >
                            <Lock className="w-3 h-3" />
                            <span>{isZh ? '已锁定' : 'Locked'}</span>
                          </span>
                        )}
                        {app.loginTheme?.cleanCardMode && app.cleanCardEligible && (
                          <span className="inline-flex items-center gap-1 text-[11px] font-medium text-indigo-700 dark:text-indigo-400">
                            <LayoutTemplate className="w-3 h-3" />
                            <span>{isZh ? '纯净卡片页' : 'Clean Card'}</span>
                          </span>
                        )}
                        {isSuperAdmin && app.cleanCardAuthorized && !(app.loginTheme?.cleanCardMode && app.cleanCardEligible) && (
                          <span className="inline-flex items-center gap-1 text-[11px] font-medium text-emerald-700 dark:text-emerald-400">
                            <LayoutTemplate className="w-3 h-3" />
                            <span>{isZh ? '特批纯净页' : 'Clean Card Authorized'}</span>
                          </span>
                        )}
                        {app.loginTheme?.oauthIdpOnly && app.cleanCardEligible && (
                          <span
                            className="inline-flex items-center gap-1 text-[11px] font-medium text-sky-700 dark:text-sky-400"
                            title={
                              isZh
                                ? '仅 OAuth IdP 登录（隐藏第三方社交登录，用于类本地登录体验）'
                                : 'OAuth IdP Only (third-party social buttons hidden)'
                            }
                          >
                            <ShieldCheck className="w-3 h-3" />
                            <span>{isZh ? '仅 OAuth IdP' : 'IdP Only'}</span>
                          </span>
                        )}
                        {app.requirePkce === false && (
                          <span
                            className="inline-flex items-center gap-1 text-[11px] font-medium text-amber-700 dark:text-amber-400"
                            title={
                              isZh
                                ? '已关闭 PKCE S256 强制校验（允许无 code_challenge 的传统机密客户端）'
                                : 'PKCE S256 enforcement disabled (legacy clients without code_challenge allowed)'
                            }
                          >
                            <ShieldOff className="w-3 h-3" />
                            <span>{isZh ? 'PKCE 已关闭' : 'PKCE Off'}</span>
                          </span>
                        )}
                      </div>
                      {app.description && (
                        <div className="mt-0.5 text-slate-500 dark:text-slate-400">{app.description}</div>
                      )}
                      <div className="mt-1 text-[11px] text-slate-400 font-mono">
                        {app.scopes.join(' · ')}
                      </div>
                      {(() => {
                        const customTtl = sanitizeAppSessionTtlHours(app.sessionTtlHours);
                        const pkceEnforced = app.requirePkce !== false;
                        return (
                          <div className="mt-1 flex flex-col gap-0.5">
                            <div
                              className={`inline-flex items-center gap-1 text-[11px] font-mono tabular-nums ${
                                customTtl !== null
                                  ? 'text-indigo-600 dark:text-indigo-400 font-medium'
                                  : 'text-slate-500 dark:text-slate-400'
                              }`}
                            >
                              <Clock className="w-3 h-3 shrink-0" />
                              <span>
                                {customTtl !== null
                                  ? isZh
                                    ? `登录态: 自定义 ${formatSessionTtlHours(customTtl, true)}`
                                    : `Session: Custom ${formatSessionTtlHours(customTtl, false)}`
                                  : isZh
                                    ? `登录态: 跟随全局 · ${formatSessionTtlHours(safeGlobalTtlHours, true)}`
                                    : `Session: Global · ${formatSessionTtlHours(safeGlobalTtlHours, false)}`}
                              </span>
                            </div>
                            <div
                              className={`inline-flex items-center gap-1 text-[11px] font-mono ${
                                pkceEnforced
                                  ? 'text-slate-500 dark:text-slate-400'
                                  : 'text-amber-700 dark:text-amber-400 font-medium'
                              }`}
                            >
                              {pkceEnforced ? (
                                <ShieldCheck className="w-3 h-3 shrink-0 text-emerald-600 dark:text-emerald-400" />
                              ) : (
                                <ShieldOff className="w-3 h-3 shrink-0" />
                              )}
                              <span>
                                {pkceEnforced
                                  ? isZh
                                    ? 'PKCE S256: 强制开启'
                                    : 'PKCE S256: Enforced'
                                  : isZh
                                    ? 'PKCE S256: 已关闭（兼容模式）'
                                    : 'PKCE S256: Disabled (Legacy)'}
                              </span>
                            </div>
                          </div>
                        );
                      })()}
                    </td>

                    {isSuperAdmin && (
                      <td className="py-3.5 px-4 align-top max-w-[210px]">
                        <button
                          type="button"
                          onClick={() => setOwnerFilter(app.ownerId || '__unassigned__')}
                          title={isZh ? '点击筛选该用户的全部应用' : 'Click to filter all applications by this owner'}
                          className="text-left group block max-w-full"
                        >
                          <div className="flex items-center gap-1.5 text-xs font-medium text-slate-800 dark:text-slate-200 group-hover:text-indigo-600 dark:group-hover:text-indigo-400 transition-colors">
                            <User className="w-3.5 h-3.5 text-slate-400 group-hover:text-indigo-500 shrink-0" />
                            <span className="truncate">
                              {app.ownerName || app.ownerEmail || app.ownerId || (isZh ? '未分配' : 'Unassigned')}
                            </span>
                            {currentUser?.sub && app.ownerId === currentUser.sub && (
                              <span className="text-[10px] font-mono text-indigo-600 dark:text-indigo-400 shrink-0">
                                ({isZh ? '我' : 'You'})
                              </span>
                            )}
                          </div>
                          {app.ownerEmail && app.ownerName && (
                            <div className="mt-0.5 pl-5 text-[11px] font-mono text-slate-500 dark:text-slate-400 truncate" title={app.ownerEmail}>
                              {app.ownerEmail}
                            </div>
                          )}
                          {!app.ownerEmail && app.ownerId && app.ownerName && (
                            <div className="mt-0.5 pl-5 text-[11px] font-mono text-slate-400 truncate" title={app.ownerId}>
                              {app.ownerId}
                            </div>
                          )}
                        </button>
                      </td>
                    )}

                    <td className="py-3.5 px-4 align-top space-y-1.5 font-mono">
                      <div className="flex items-center gap-1.5">
                        <span className="text-[11px] text-slate-400 w-10 shrink-0">ID:</span>
                        <code className="text-slate-800 dark:text-slate-200 truncate max-w-[200px]" title={app.clientId}>
                          {app.clientId}
                        </code>
                        <button
                          type="button"
                          onClick={() => copy(`id_${app.id}`, app.clientId)}
                          aria-label="Copy Client ID"
                          title={isZh ? '复制 Client ID' : 'Copy Client ID'}
                          className="p-1 text-slate-400 hover:text-slate-800 dark:hover:text-white shrink-0"
                        >
                          {copiedKey === `id_${app.id}` ? <Check className="w-3.5 h-3.5 text-emerald-500" /> : <Copy className="w-3.5 h-3.5" />}
                        </button>
                      </div>

                      <div className="flex items-center gap-1.5">
                        <span className="text-[11px] text-slate-400 w-10 shrink-0">Secret:</span>
                        <code className="text-slate-600 dark:text-slate-400 truncate max-w-[175px]" title={revealed ? app.clientSecret : undefined}>
                          {revealed ? app.clientSecret : maskedSecret}
                        </code>
                        <button
                          type="button"
                          onClick={() => setRevealedIds((prev) => ({ ...prev, [app.id]: !prev[app.id] }))}
                          aria-label="Toggle Client Secret visibility"
                          title={revealed ? (isZh ? '隐藏密钥' : 'Hide secret') : isZh ? '显示密钥' : 'Reveal secret'}
                          className="p-1 text-slate-400 hover:text-slate-800 dark:hover:text-white shrink-0"
                        >
                          {revealed ? <EyeOff className="w-3.5 h-3.5" /> : <Eye className="w-3.5 h-3.5" />}
                        </button>
                        <button
                          type="button"
                          onClick={() => copy(`sec_${app.id}`, app.clientSecret)}
                          aria-label="Copy Client Secret"
                          title={isZh ? '复制 Client Secret' : 'Copy Client Secret'}
                          className="p-1 text-slate-400 hover:text-slate-800 dark:hover:text-white shrink-0"
                        >
                          {copiedKey === `sec_${app.id}` ? <Check className="w-3.5 h-3.5 text-emerald-500" /> : <Copy className="w-3.5 h-3.5" />}
                        </button>
                      </div>
                    </td>

                    <td className="py-3.5 px-4 align-top max-w-[320px]">
                      <div className="space-y-1.5 text-[11px]">
                        {app.redirectUris.map((uri) => {
                          const remark = app.redirectUriRemarks?.[uri]?.trim();
                          return (
                            <div key={uri} className="space-y-0.5">
                              <div
                                className="font-mono text-slate-700 dark:text-slate-300 truncate"
                                title={remark ? `${uri} (${remark})` : uri}
                              >
                                {uri}
                              </div>
                              {remark && (
                                <div
                                  className="pl-2 border-l-2 border-indigo-200 dark:border-indigo-800/70 text-[11px] text-slate-500 dark:text-slate-400 truncate"
                                  title={remark}
                                >
                                  {remark}
                                </div>
                              )}
                            </div>
                          );
                        })}
                      </div>
                    </td>

                    <td className="py-3.5 px-4 align-top text-right whitespace-nowrap">
                      <div className="inline-flex items-center justify-end gap-1">
                        {isSuperAdmin && onToggleCleanCard && (
                          <button
                            type="button"
                            disabled={cleanCardBusyId === app.id}
                            onClick={() => void handleToggleCleanCard(app)}
                            aria-label={`Toggle clean card authorization for ${app.name}`}
                            title={
                              app.cleanCardAuthorized
                                ? isZh
                                  ? '撤销管理员特批纯净卡片页权限'
                                  : 'Revoke admin Clean Card Page authorization'
                                : isZh
                                  ? '管理员特批：允许此应用使用纯净卡片页（无顶栏）'
                                  : 'Admin authorize: allow Clean Card Page (no header) for this app'
                            }
                            className={`p-1.5 rounded-md transition-colors disabled:opacity-50 ${
                              app.cleanCardAuthorized
                                ? 'text-indigo-600 dark:text-indigo-400 bg-indigo-50 dark:bg-indigo-950/40 hover:bg-indigo-100 dark:hover:bg-indigo-900/50'
                                : 'text-slate-500 dark:text-slate-400 hover:text-indigo-600 hover:bg-indigo-50 dark:hover:bg-indigo-950/40'
                            }`}
                          >
                            <LayoutTemplate className="w-3.5 h-3.5" />
                          </button>
                        )}
                        <button
                          type="button"
                          disabled={disablingId === app.id}
                          onClick={() => void handleToggleDisable(app)}
                          aria-label={isDisabled ? `Enable ${app.name}` : `Disable ${app.name}`}
                          title={
                            isDisabled
                              ? isZh
                                ? '点击启用应用（恢复 OAuth 登录）'
                                : 'Enable application (restore OAuth sign-in)'
                              : isZh
                                ? '禁用应用（暂停 OAuth 登录与换取 Token）'
                                : 'Disable application (block OAuth sign-in & tokens)'
                          }
                          className={`p-1.5 rounded-md transition-colors disabled:opacity-50 ${
                            isDisabled
                              ? 'text-red-600 dark:text-red-400 bg-red-50 dark:bg-red-950/40 hover:bg-red-100 dark:hover:bg-red-900/50'
                              : 'text-emerald-600 dark:text-emerald-400 hover:text-red-600 hover:bg-red-50 dark:hover:bg-red-950/40'
                          }`}
                        >
                          {isDisabled ? <PowerOff className="w-3.5 h-3.5" /> : <Power className="w-3.5 h-3.5" />}
                        </button>
                        <button
                          type="button"
                          disabled={lockingId === app.id}
                          onClick={() => void handleToggleLock(app)}
                          aria-label={isLocked ? `Unlock ${app.name}` : `Lock ${app.name}`}
                          title={
                            isLocked
                              ? isZh
                                ? '点击解锁应用'
                                : 'Unlock application'
                              : isZh
                                ? '锁定应用（仅防删改，不影响正常登录）'
                                : 'Lock application (prevent edits & deletion; login unaffected)'
                          }
                          className={`p-1.5 rounded-md transition-colors disabled:opacity-50 ${
                            isLocked
                              ? 'text-amber-600 dark:text-amber-400 bg-amber-50 dark:bg-amber-950/40 hover:bg-amber-100 dark:hover:bg-amber-900/50'
                              : 'text-slate-500 dark:text-slate-400 hover:text-amber-600 hover:bg-amber-50 dark:hover:bg-amber-950/40'
                          }`}
                        >
                          {isLocked ? <Lock className="w-3.5 h-3.5" /> : <Unlock className="w-3.5 h-3.5" />}
                        </button>
                        <button
                          type="button"
                          disabled={isLocked}
                          onClick={() => startEdit(app)}
                          aria-label={`Edit ${app.name}`}
                          title={
                            isLocked
                              ? isZh
                                ? '已锁定：解锁后可编辑'
                                : 'Locked: unlock to edit'
                              : isZh
                                ? '编辑应用（弹窗）'
                                : 'Edit application'
                          }
                          className="p-1.5 rounded-md text-slate-500 dark:text-slate-400 hover:text-indigo-600 hover:bg-indigo-50 dark:hover:bg-indigo-950/40 disabled:opacity-30 disabled:cursor-not-allowed transition-colors"
                        >
                          <Pencil className="w-3.5 h-3.5" />
                        </button>
                        <button
                          type="button"
                          disabled={isLocked}
                          onClick={() => setConfirmResetApp(app)}
                          aria-label={`Reset secret for ${app.name}`}
                          title={
                            isLocked
                              ? isZh
                                ? '已锁定：解锁后可重置密钥'
                                : 'Locked: unlock to rotate secret'
                              : isZh
                                ? '重置 Client Secret'
                                : 'Reset Client Secret'
                          }
                          className="p-1.5 rounded-md text-slate-500 dark:text-slate-400 hover:text-amber-600 hover:bg-amber-50 dark:hover:bg-amber-950/40 disabled:opacity-30 disabled:cursor-not-allowed transition-colors"
                        >
                          <KeyRound className="w-3.5 h-3.5" />
                        </button>
                        <button
                          type="button"
                          disabled={isLocked}
                          onClick={() => setConfirmDeleteApp(app)}
                          aria-label={`Delete ${app.name}`}
                          title={
                            isLocked
                              ? isZh
                                ? '已锁定：解锁后可删除'
                                : 'Locked: unlock to delete'
                              : isZh
                                ? '删除应用'
                                : 'Delete application'
                          }
                          className="p-1.5 rounded-md text-slate-400 hover:text-red-600 hover:bg-red-50 dark:hover:bg-red-950/40 disabled:opacity-30 disabled:cursor-not-allowed transition-colors"
                        >
                          <Trash2 className="w-3.5 h-3.5" />
                        </button>
                      </div>
                    </td>
                  </tr>
                );
              })}

              {visibleApplications.length === 0 && (
                <tr>
                  <td colSpan={isSuperAdmin ? 5 : 4} className="py-12 text-center text-sm text-slate-500 dark:text-slate-400">
                    {hasActiveFilters ? (
                      <div className="space-y-2">
                        <div>
                          {isZh
                            ? '未找到符合当前搜索或筛选条件的应用。'
                            : 'No applications match your current search or filters.'}
                        </div>
                        <button
                          type="button"
                          onClick={resetAdminFilters}
                          className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 text-xs font-medium text-indigo-600 dark:text-indigo-400 hover:bg-indigo-50 dark:hover:bg-indigo-950/40"
                        >
                          <RotateCcw className="w-3.5 h-3.5" />
                          <span>{isZh ? '重置筛选条件' : 'Reset filters'}</span>
                        </button>
                      </div>
                    ) : isZh ? (
                      '暂未注册 OAuth 应用客户端。'
                    ) : (
                      'No OAuth client applications registered yet.'
                    )}
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* MODAL 1: Create Application */}
      {showCreate && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-slate-950/60 backdrop-blur-[2px]"
          role="dialog"
          aria-modal="true"
          aria-label={t.createApp}
        >
          <form
            onSubmit={handleSubmit}
            className="w-full max-w-2xl bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-xl shadow-2xl overflow-hidden"
          >
            <div className="px-5 py-4 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between">
              <h2 className="text-sm font-semibold text-slate-900 dark:text-white">{t.createApp}</h2>
              <button
                type="button"
                onClick={() => setShowCreate(false)}
                aria-label="Close create dialog"
                className="p-1.5 rounded-lg text-slate-400 hover:text-slate-700 dark:hover:text-white hover:bg-slate-100 dark:hover:bg-slate-800"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            <div className="p-5 space-y-4 max-h-[75vh] overflow-y-auto">
              <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
                <div>
                  <label htmlFor="app-name" className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1.5">
                    {t.appName}
                  </label>
                  <input
                    id="app-name"
                    type="text"
                    required
                    autoFocus
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder="Wimotek Billing Portal"
                    className="w-full min-h-[40px] px-3.5 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                  />
                </div>
                <div>
                  <label htmlFor="app-desc" className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1.5">
                    {isZh ? '应用描述' : 'Description'}
                  </label>
                  <input
                    id="app-desc"
                    type="text"
                    value={description}
                    onChange={(e) => setDescription(e.target.value)}
                    placeholder="Internal SSO client"
                    className="w-full min-h-[40px] px-3.5 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                  />
                </div>
              </div>

              <RedirectUriRowsEditor
                idPrefix="create-app"
                label={isZh ? '回调地址白名单与备注' : 'Redirect URIs & Remarks'}
                isZh={isZh}
                entries={createUriEntries}
                onChange={setCreateUriEntries}
              />

              <AppSessionTtlEditor
                idPrefix="create-app"
                isZh={isZh}
                globalHours={safeGlobalTtlHours}
                value={createSessionTtlHours}
                onChange={setCreateSessionTtlHours}
              />

              <AppPkceEditor
                isZh={isZh}
                value={createRequirePkce}
                onChange={setCreateRequirePkce}
              />

              {error && (
                <div className="text-xs text-red-600 dark:text-red-400 bg-red-50 dark:bg-red-950/40 border border-red-200 dark:border-red-900/50 rounded-lg px-3 py-2">
                  {error}
                </div>
              )}
            </div>

            <div className="px-5 py-3.5 bg-slate-50/70 dark:bg-[#0B0F19] border-t border-slate-200 dark:border-slate-800 flex items-center justify-end gap-2">
              <button
                type="button"
                onClick={() => setShowCreate(false)}
                className="min-h-[38px] px-3.5 py-2 rounded-lg border border-slate-300 dark:border-slate-700 text-xs font-medium text-slate-700 dark:text-slate-300 hover:bg-white dark:hover:bg-slate-800"
              >
                {isZh ? '取消' : 'Cancel'}
              </button>
              <button
                type="submit"
                disabled={creating}
                className="min-h-[38px] px-4 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-700 text-white text-xs font-medium disabled:opacity-60"
              >
                {creating ? '...' : isZh ? '保存' : 'Save'}
              </button>
            </div>
          </form>
        </div>
      )}

      {/* MODAL 2: Edit Application */}
      {editingApp && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-slate-950/60 backdrop-blur-[2px]"
          role="dialog"
          aria-modal="true"
          aria-label={isZh ? '编辑应用' : 'Edit Application'}
        >
          <form
            onSubmit={handleSaveEdit}
            className="w-full max-w-2xl bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-xl shadow-2xl overflow-hidden"
          >
            <div className="px-5 py-4 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between gap-3">
              <div className="min-w-0">
                <h2 className="text-sm font-semibold text-slate-900 dark:text-white truncate">
                  {isZh ? `编辑应用：${editingApp.name}` : `Edit Application: ${editingApp.name}`}
                </h2>
                <p className="text-[11px] font-mono text-slate-500 dark:text-slate-400 truncate">
                  client_id: {editingApp.clientId}
                  {isSuperAdmin && (editingApp.ownerEmail || editingApp.ownerName)
                    ? ` · ${isZh ? '所属用户' : 'Owner'}: ${editingApp.ownerName || editingApp.ownerEmail}${editingApp.ownerName && editingApp.ownerEmail ? ` (${editingApp.ownerEmail})` : ''}`
                    : ''}
                </p>
              </div>
              <button
                type="button"
                onClick={() => setEditingApp(null)}
                aria-label="Close edit dialog"
                className="p-1.5 rounded-lg text-slate-400 hover:text-slate-700 dark:hover:text-white hover:bg-slate-100 dark:hover:bg-slate-800"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            <div className="p-5 space-y-4 max-h-[75vh] overflow-y-auto">
              <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
                <div>
                  <label htmlFor="edit-app-name" className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1.5">
                    {t.appName}
                  </label>
                  <input
                    id="edit-app-name"
                    type="text"
                    required
                    autoFocus
                    value={editName}
                    onChange={(e) => setEditName(e.target.value)}
                    className="w-full min-h-[40px] px-3.5 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                  />
                </div>
                <div>
                  <label htmlFor="edit-app-desc" className="block text-xs font-medium text-slate-700 dark:text-slate-300 mb-1.5">
                    {isZh ? '应用描述' : 'Description'}
                  </label>
                  <input
                    id="edit-app-desc"
                    type="text"
                    value={editDescription}
                    onChange={(e) => setEditDescription(e.target.value)}
                    className="w-full min-h-[40px] px-3.5 py-2 text-sm rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white"
                  />
                </div>
              </div>

              <RedirectUriRowsEditor
                idPrefix="edit-app"
                label={isZh ? '回调地址白名单与备注' : 'Redirect URIs & Remarks'}
                isZh={isZh}
                entries={editUriEntries}
                onChange={setEditUriEntries}
              />

              <AppSessionTtlEditor
                idPrefix="edit-app"
                isZh={isZh}
                globalHours={safeGlobalTtlHours}
                value={editSessionTtlHours}
                onChange={setEditSessionTtlHours}
              />

              <AppPkceEditor
                isZh={isZh}
                value={editRequirePkce}
                onChange={setEditRequirePkce}
              />

              {editError && (
                <div className="text-xs text-red-600 dark:text-red-400 bg-red-50 dark:bg-red-950/40 border border-red-200 dark:border-red-900/50 rounded-lg px-3 py-2">
                  {editError}
                </div>
              )}
            </div>

            <div className="px-5 py-3.5 bg-slate-50/70 dark:bg-[#0B0F19] border-t border-slate-200 dark:border-slate-800 flex items-center justify-end gap-2">
              <button
                type="button"
                onClick={() => setEditingApp(null)}
                className="min-h-[38px] px-3.5 py-2 rounded-lg border border-slate-300 dark:border-slate-700 text-xs font-medium text-slate-700 dark:text-slate-300 hover:bg-white dark:hover:bg-slate-800"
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

      {/* MODAL 3: Confirm Reset Client Secret */}
      {confirmResetApp && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-slate-950/60 backdrop-blur-[2px]"
          role="alertdialog"
          aria-modal="true"
        >
          <div className="w-full max-w-md bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-xl shadow-2xl overflow-hidden">
            <div className="px-5 py-4 border-b border-slate-200 dark:border-slate-800 flex items-center gap-2 text-amber-700 dark:text-amber-400">
              <AlertTriangle className="w-4 h-4 shrink-0" />
              <h3 className="text-sm font-semibold">
                {isZh ? `确认重置「${confirmResetApp.name}」的密钥？` : `Reset Client Secret for "${confirmResetApp.name}"?`}
              </h3>
            </div>
            <div className="p-5 text-xs text-slate-600 dark:text-slate-300 leading-relaxed">
              {isZh
                ? '旧的 Client Secret 将立刻失效，所有使用旧密钥换取 Token 的业务系统将失败，直到更新为新密钥。'
                : 'The previous secret stops working immediately. Downstream services must be updated with the new secret.'}
            </div>
            <div className="px-5 py-3.5 bg-slate-50/70 dark:bg-[#0B0F19] border-t border-slate-200 dark:border-slate-800 flex items-center justify-end gap-2">
              <button
                type="button"
                onClick={() => setConfirmResetApp(null)}
                className="min-h-[36px] px-3.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 text-xs font-medium text-slate-700 dark:text-slate-300"
              >
                {isZh ? '取消' : 'Cancel'}
              </button>
              <button
                type="button"
                disabled={resettingId === confirmResetApp.id}
                onClick={() => void handleConfirmResetSecret()}
                className="min-h-[36px] px-4 py-1.5 rounded-lg bg-amber-600 hover:bg-amber-700 text-white text-xs font-medium disabled:opacity-60"
              >
                {resettingId === confirmResetApp.id ? '...' : isZh ? '确认重置密钥' : 'Confirm Reset'}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* MODAL 4: Confirm Delete Application */}
      {confirmDeleteApp && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-slate-950/60 backdrop-blur-[2px]"
          role="alertdialog"
          aria-modal="true"
        >
          <div className="w-full max-w-md bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-xl shadow-2xl overflow-hidden">
            <div className="px-5 py-4 border-b border-slate-200 dark:border-slate-800 flex items-center gap-2 text-red-700 dark:text-red-400">
              <AlertTriangle className="w-4 h-4 shrink-0" />
              <h3 className="text-sm font-semibold">
                {isZh ? `确认删除应用「${confirmDeleteApp.name}」？` : `Delete application "${confirmDeleteApp.name}"?`}
              </h3>
            </div>
            <div className="p-5 text-xs text-slate-600 dark:text-slate-300 leading-relaxed">
              {isZh
                ? `删除后，客户端 ${confirmDeleteApp.clientId} 将无法发起新的 OIDC 登录授权或换取 Token。此操作不可撤销。`
                : `Client ${confirmDeleteApp.clientId} will immediately lose OIDC authorization and token exchange access. This cannot be undone.`}
            </div>
            <div className="px-5 py-3.5 bg-slate-50/70 dark:bg-[#0B0F19] border-t border-slate-200 dark:border-slate-800 flex items-center justify-end gap-2">
              <button
                type="button"
                onClick={() => setConfirmDeleteApp(null)}
                className="min-h-[36px] px-3.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 text-xs font-medium text-slate-700 dark:text-slate-300"
              >
                {isZh ? '取消' : 'Cancel'}
              </button>
              <button
                type="button"
                disabled={deletingId === confirmDeleteApp.id}
                onClick={() => void handleConfirmDelete()}
                className="min-h-[36px] px-4 py-1.5 rounded-lg bg-red-600 hover:bg-red-700 text-white text-xs font-medium disabled:opacity-60"
              >
                {deletingId === confirmDeleteApp.id ? '...' : isZh ? '确认删除' : 'Confirm Delete'}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
