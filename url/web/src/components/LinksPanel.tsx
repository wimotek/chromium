import { useMemo, useState, type FormEvent } from 'react';
import {
  Activity,
  AlertTriangle,
  BarChart2,
  Check,
  CheckCircle2,
  Copy,
  Edit3,
  FolderOpen,
  FolderPlus,
  KeyRound,
  Loader2,
  Lock,
  Plus,
  RefreshCw,
  Search,
  SlidersHorizontal,
  Trash2,
  Unlock,
  X,
} from 'lucide-react';
import type { ProductionDomain } from './DomainsPanel';
import { useToastSetter } from '../lib/toast';

export interface ProductionLinkGroup {
  id: string;
  name: string;
  description?: string;
  createdAt: string;
}

export interface ProductionShortLink {
  id: string;
  slug: string;
  domain: string;
  targetUrl: string;
  title: string;
  groupId: string | null;
  groupName: string;
  seoDescription: string;
  seoIndexable: boolean;
  redirectCode: 301 | 302 | 307;
  cacheTtlSeconds: number;
  hasPassword: boolean;
  expiresAt: string | null;
  maxClicks: number | null;
  clicks: number;
  uniqueClicks: number;
  enabled: boolean;
  isSystemProtected: boolean;
  ownerId: string;
  ownerName: string;
  healthStatus?: 'unknown' | 'healthy' | 'invalid';
  healthHttpCode?: number;
  healthError?: string;
  healthCheckedAt?: string | null;
  createdAt: string;
  updatedAt?: string;
}

export interface ProductionUserQuota {
  tier: string;
  used: number;
  limit: number | null;
  remaining: number | null;
}

export interface ProductionReferrerSite {
  host: string;
  channel: string;
  clicks: number;
  uniqueVisitors: number;
  share: number;
}

export interface ProductionClickLog {
  id: string;
  slug?: string;
  domain?: string;
  referrerHost: string;
  referrerUrl: string;
  channel: string;
  countryCode: string;
  region: string;
  device: string;
  redirectCode?: number;
  timestamp: string;
}

interface LinksPanelProps {
  links: ProductionShortLink[];
  groups: ProductionLinkGroup[];
  domains: ProductionDomain[];
  issuerUrl?: string;
  currentUserQuota: ProductionUserQuota | null;
  isAdmin: boolean;
  onRefresh: () => Promise<void>;
}

function extractHost(raw: string | undefined): string {
  const s = (raw || '').trim();
  if (!s) return '';
  try {
    return new URL(s.includes('://') ? s : `https://${s}`).host.toLowerCase();
  } catch {
    return s.replace(/^https?:\/\//i, '').split('/')[0].trim().toLowerCase();
  }
}

function evaluateAvailability(link: ProductionShortLink): 'active' | 'paused' | 'expired' | 'limit_reached' {
  if (!link.enabled) return 'paused';
  if (link.expiresAt && new Date(link.expiresAt).getTime() <= Date.now()) return 'expired';
  if (link.maxClicks !== null && link.maxClicks > 0 && link.clicks >= link.maxClicks) return 'limit_reached';
  return 'active';
}

export function LinksPanel({
  links,
  groups,
  domains,
  issuerUrl,
  currentUserQuota,
  isAdmin,
  onRefresh,
}: LinksPanelProps) {
  // Create form state — always default to configured default domain or project hostname
  const projectDomain = useMemo(() => {
    const explicitDefault = domains.find((d) => d.isDefault && d.host.trim())?.host.trim();
    if (explicitDefault) return explicitDefault;
    const issuerHost = extractHost(issuerUrl);
    if (issuerHost && issuerHost !== 'localhost' && !issuerHost.startsWith('127.0.0.1')) {
      return issuerHost;
    }
    const first = domains.find((d) => d.host.trim())?.host.trim();
    if (first) return first;
    return window.location.host || issuerHost || 'wimotek.com';
  }, [domains, issuerUrl]);

  const selectableDomains = useMemo(() => {
    const seen = new Set<string>();
    const list: ProductionDomain[] = [];
    for (const d of domains) {
      const host = (d.host || '').trim();
      if (!host) continue;
      const key = host.toLowerCase();
      if (seen.has(key)) continue;
      seen.add(key);
      list.push({ ...d, host });
    }
    if (list.length === 0 && projectDomain) {
      list.push({
        id: 'dom_project_default',
        host: projectDomain,
        isDefault: true,
        rootRedirectEnabled: false,
        rootRedirectUrl: '',
        allowedTiers: [],
        dnsVerified: true,
        linkCount: 0,
        clicks: 0,
        createdAt: new Date().toISOString(),
      });
    }
    return list;
  }, [domains, projectDomain]);

  const defaultDomain = projectDomain;
  const [targetUrl, setTargetUrl] = useState('');
  const [domain, setDomain] = useState(defaultDomain);
  const [slug, setSlug] = useState('');
  const [groupId, setGroupId] = useState('');
  const [title, setTitle] = useState('');
  const [seoDescription, setSeoDescription] = useState('');
  const [seoIndexable, setSeoIndexable] = useState(true);
  const [redirectCode, setRedirectCode] = useState<301 | 302 | 307>(302);
  const [cacheTtlSeconds, setCacheTtlSeconds] = useState(300);
  const [password, setPassword] = useState('');
  const [expiresAt, setExpiresAt] = useState('');
  const [maxClicks, setMaxClicks] = useState('');
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [creating, setCreating] = useState(false);

  // Feedback & busy states (floating toast popups to avoid layout shift)
  const setFeedback = useToastSetter('success');
  const setErrorMsg = useToastSetter('error');
  const [busyLinkId, setBusyLinkId] = useState<string | null>(null);
  const [checkingLinkId, setCheckingLinkId] = useState<string | null>(null);
  const [checkingAll, setCheckingAll] = useState(false);
  const [copiedId, setCopiedId] = useState<string | null>(null);

  // Filters
  const [searchQuery, setSearchQuery] = useState('');
  const [statusFilter, setStatusFilter] = useState<'all' | 'active' | 'protected' | 'expiring' | 'invalid'>('all');
  const [groupFilter, setGroupFilter] = useState('all');
  const [domainFilter, setDomainFilter] = useState('all');
  const [seoFilter, setSeoFilter] = useState<'all' | 'indexable' | 'noindex'>('all');
  const [redirectFilter, setRedirectFilter] = useState<'all' | '301' | '302' | '307'>('all');
  const [ownerFilter, setOwnerFilter] = useState('all');

  // Batch selection
  const [selectedIds, setSelectedIds] = useState<string[]>([]);
  const [batchGroupId, setBatchGroupId] = useState('');
  const [batchCode, setBatchCode] = useState<301 | 302 | 307>(301);
  const [batchTtl, setBatchTtl] = useState(300);
  const [batchBusy, setBatchBusy] = useState(false);

  // Group manager modal
  const [showGroupModal, setShowGroupModal] = useState(false);
  const [newGroupName, setNewGroupName] = useState('');
  const [newGroupDesc, setNewGroupDesc] = useState('');
  const [groupBusy, setGroupBusy] = useState(false);
  const [groupError, setGroupError] = useState('');

  // Edit link modal
  const [editLink, setEditLink] = useState<ProductionShortLink | null>(null);
  const [editTarget, setEditTarget] = useState('');
  const [editDomain, setEditDomain] = useState('');
  const [editGroupId, setEditGroupId] = useState('');
  const [editTitle, setEditTitle] = useState('');
  const [editSeoDesc, setEditSeoDesc] = useState('');
  const [editSeoIndexable, setEditSeoIndexable] = useState(true);
  const [editRedirectCode, setEditRedirectCode] = useState<301 | 302 | 307>(302);
  const [editCacheTtl, setEditCacheTtl] = useState(300);
  const [editExpiresAt, setEditExpiresAt] = useState('');
  const [editMaxClicks, setEditMaxClicks] = useState('');
  const [editPassword, setEditPassword] = useState('');
  const [clearPassword, setClearPassword] = useState(false);
  const [editEnabled, setEditEnabled] = useState(true);
  const [savingEdit, setSavingEdit] = useState(false);

  // Stats modal
  const [statsModal, setStatsModal] = useState<{
    link: ProductionShortLink;
    totalClicks: number;
    uniqueVisitors: number;
    referrerSites: ProductionReferrerSite[];
    recentClicks: ProductionClickLog[];
  } | null>(null);

  const effectiveDomain = selectableDomains.some((d) => d.host === domain) ? domain : defaultDomain;
  const editDomainOptions = useMemo(() => {
    const current = (editDomain || editLink?.domain || '').trim();
    if (!current || selectableDomains.some((d) => d.host.toLowerCase() === current.toLowerCase())) {
      return selectableDomains;
    }
    return [
      {
        id: 'dom_current_link',
        host: current,
        isDefault: false,
        rootRedirectEnabled: false,
        rootRedirectUrl: '',
        allowedTiers: [],
        dnsVerified: true,
        linkCount: 0,
        clicks: 0,
        createdAt: new Date().toISOString(),
      },
      ...selectableDomains,
    ];
  }, [selectableDomains, editDomain, editLink?.domain]);
  const invalidCount = useMemo(() => links.filter((l) => l.healthStatus === 'invalid').length, [links]);

  const distinctOwners = useMemo(() => {
    const map = new Map<string, string>();
    for (const l of links) {
      if (l.ownerId) map.set(l.ownerId, l.ownerName || l.ownerId);
    }
    return Array.from(map.entries());
  }, [links]);

  const filteredLinks = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return links.filter((link) => {
      if (q) {
        const hay = `${link.slug} ${link.domain} ${link.targetUrl} ${link.title} ${link.groupName} ${link.ownerName} ${link.healthError || ''}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      if (statusFilter === 'active' && evaluateAvailability(link) !== 'active') return false;
      if (statusFilter === 'protected' && !link.hasPassword) return false;
      if (statusFilter === 'expiring' && !link.expiresAt && !link.maxClicks) return false;
      if (statusFilter === 'invalid' && link.healthStatus !== 'invalid') return false;

      if (groupFilter === 'ungrouped' && link.groupId) return false;
      if (groupFilter !== 'all' && groupFilter !== 'ungrouped' && link.groupId !== groupFilter) return false;

      if (domainFilter !== 'all' && link.domain !== domainFilter) return false;
      if (seoFilter === 'indexable' && !link.seoIndexable) return false;
      if (seoFilter === 'noindex' && link.seoIndexable) return false;
      if (redirectFilter !== 'all' && String(link.redirectCode) !== redirectFilter) return false;
      if (ownerFilter !== 'all' && link.ownerId !== ownerFilter) return false;
      return true;
    });
  }, [links, searchQuery, statusFilter, groupFilter, domainFilter, seoFilter, redirectFilter, ownerFilter]);

  const allFilteredSelected =
    filteredLinks.length > 0 && filteredLinks.every((l) => selectedIds.includes(l.id));

  function toggleSelectAll() {
    if (allFilteredSelected) {
      setSelectedIds([]);
    } else {
      setSelectedIds(filteredLinks.map((l) => l.id));
    }
  }

  async function handleCreateLink(e: FormEvent) {
    e.preventDefault();
    if (creating) return;
    setCreating(true);
    setFeedback('');
    setErrorMsg('');
    try {
      const res = await fetch('/api/links', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({
          targetUrl: targetUrl.trim(),
          domain: effectiveDomain,
          slug: slug.trim(),
          groupId: groupId || null,
          title: title.trim(),
          seoDescription: seoDescription.trim(),
          seoIndexable,
          redirectCode: isAdmin ? redirectCode : 302,
          cacheTtlSeconds: isAdmin && redirectCode === 301 ? cacheTtlSeconds : 0,
          password: password.trim(),
          expiresAt: expiresAt ? new Date(expiresAt).toISOString() : null,
          maxClicks: maxClicks ? Number(maxClicks) : null,
        }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setErrorMsg(body.error || '创建短链失败');
        return;
      }
      setTargetUrl('');
      setSlug('');
      setTitle('');
      setSeoDescription('');
      setPassword('');
      setExpiresAt('');
      setMaxClicks('');
      setFeedback(`已创建短链 ${effectiveDomain}/${body.slug} (HTTP ${body.redirectCode})，后台正在自动检测目标网址有效性。`);
      await onRefresh();
    } catch {
      setErrorMsg('网络异常，创建短链失败');
    } finally {
      setCreating(false);
    }
  }

  async function handleCreateGroup(e: FormEvent) {
    e.preventDefault();
    if (!newGroupName.trim() || groupBusy) return;
    setGroupBusy(true);
    setGroupError('');
    try {
      const res = await fetch('/api/groups', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({ name: newGroupName.trim(), description: newGroupDesc.trim() }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setGroupError(body.error || '新建分组失败');
        return;
      }
      setNewGroupName('');
      setNewGroupDesc('');
      await onRefresh();
    } finally {
      setGroupBusy(false);
    }
  }

  async function handleDeleteGroup(gid: string) {
    if (groupBusy) return;
    setGroupBusy(true);
    setGroupError('');
    try {
      const res = await fetch(`/api/groups/${gid}`, { method: 'DELETE', credentials: 'include' });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setGroupError(body.error || '删除分组失败');
        return;
      }
      if (groupFilter === gid) setGroupFilter('all');
      if (groupId === gid) setGroupId('');
      await onRefresh();
    } finally {
      setGroupBusy(false);
    }
  }

  async function handleCheckAllHealth() {
    if (checkingAll) return;
    setCheckingAll(true);
    setFeedback('');
    setErrorMsg('');
    try {
      const res = await fetch('/api/links/check-health', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({}),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setErrorMsg(body.error || '检测失败');
        return;
      }
      setFeedback(`全量网址有效性检测完成：共检测 ${body.checked ?? 0} 条，可访问 ${body.healthy ?? 0} 条，标记无效网址 ${body.invalid ?? 0} 条。`);
      await onRefresh();
    } finally {
      setCheckingAll(false);
    }
  }

  async function handleCheckSingleHealth(link: ProductionShortLink) {
    if (checkingLinkId === link.id) return;
    setCheckingLinkId(link.id);
    setFeedback('');
    setErrorMsg('');
    try {
      const res = await fetch(`/api/links/${link.id}/check-health`, {
        method: 'POST',
        credentials: 'include',
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setErrorMsg(body.error || '检测失败');
        return;
      }
      const probe = body.probe;
      if (probe?.status === 'healthy') {
        setFeedback(`/${link.slug} 检测正常：HTTP ${probe.httpCode} (${probe.latencyMs}ms)`);
      } else {
        setErrorMsg(`/${link.slug} 已标记为无效网址：${probe?.error || '无法访问'}（访问时将自动展示待恢复提示页）`);
      }
      await onRefresh();
    } finally {
      setCheckingLinkId((cur) => (cur === link.id ? null : cur));
    }
  }

  async function runBatchAction(payload: Record<string, unknown>, successText: (d: Record<string, unknown>) => string) {
    if (selectedIds.length === 0 || batchBusy) return;
    setBatchBusy(true);
    setFeedback('');
    setErrorMsg('');
    try {
      const res = await fetch('/api/links/batch', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({ ids: selectedIds, ...payload }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setErrorMsg(body.error || '批量操作失败');
        return;
      }
      setFeedback(successText(body));
      setSelectedIds([]);
      await onRefresh();
    } finally {
      setBatchBusy(false);
    }
  }

  async function handleToggleEnabled(link: ProductionShortLink) {
    if (busyLinkId === link.id) return;
    setBusyLinkId(link.id);
    setFeedback('');
    setErrorMsg('');
    try {
      const res = await fetch(`/api/links/${link.id}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({ enabled: !link.enabled }),
      });
      if (res.ok) {
        await onRefresh();
      } else {
        const b = await res.json().catch(() => ({}));
        setErrorMsg(b.error || '切换状态失败');
      }
    } finally {
      setBusyLinkId((cur) => (cur === link.id ? null : cur));
    }
  }

  async function handleToggleLock(link: ProductionShortLink) {
    if (busyLinkId === link.id) return;
    const nextLocked = !link.isSystemProtected;
    setBusyLinkId(link.id);
    setFeedback('');
    setErrorMsg('');
    try {
      const res = await fetch(`/api/links/${link.id}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({ isSystemProtected: nextLocked }),
      });
      if (res.ok) {
        setFeedback(nextLocked ? `已锁定 /${link.slug}（防误删保护已开启）` : `已解锁 /${link.slug}`);
        await onRefresh();
      } else {
        const b = await res.json().catch(() => ({}));
        setErrorMsg(b.error || '切换锁定失败');
      }
    } finally {
      setBusyLinkId((cur) => (cur === link.id ? null : cur));
    }
  }

  async function handleDeleteLink(link: ProductionShortLink) {
    if (link.isSystemProtected || busyLinkId === link.id) return;
    setBusyLinkId(link.id);
    setFeedback('');
    setErrorMsg('');
    try {
      const res = await fetch(`/api/links/${link.id}`, { method: 'DELETE', credentials: 'include' });
      if (res.ok || res.status === 404) {
        setSelectedIds((prev) => prev.filter((id) => id !== link.id));
        setFeedback(`已删除短链 /${link.slug}`);
        await onRefresh();
      } else {
        const b = await res.json().catch(() => ({}));
        setErrorMsg(b.error || '删除失败');
      }
    } finally {
      setBusyLinkId((cur) => (cur === link.id ? null : cur));
    }
  }

  function openEditModal(link: ProductionShortLink) {
    setEditLink(link);
    setEditTarget(link.targetUrl);
    setEditDomain((link.domain || '').trim() || projectDomain);
    setEditGroupId(link.groupId || '');
    setEditTitle(link.title || '');
    setEditSeoDesc(link.seoDescription || '');
    setEditSeoIndexable(link.seoIndexable);
    setEditRedirectCode(link.redirectCode);
    setEditCacheTtl(link.cacheTtlSeconds || 300);
    setEditExpiresAt(link.expiresAt ? link.expiresAt.slice(0, 16) : '');
    setEditMaxClicks(link.maxClicks ? String(link.maxClicks) : '');
    setEditPassword('');
    setClearPassword(false);
    setEditEnabled(link.enabled);
  }

  async function handleSaveEdit(e: FormEvent) {
    e.preventDefault();
    if (!editLink || savingEdit) return;
    setSavingEdit(true);
    setErrorMsg('');
    setFeedback('');
    try {
      const payload: Record<string, unknown> = {
        targetUrl: editTarget.trim(),
        domain: (editDomain || projectDomain).trim(),
        groupId: editGroupId || null,
        title: editTitle.trim(),
        seoDescription: editSeoDesc.trim(),
        seoIndexable: editSeoIndexable,
        expiresAt: editExpiresAt ? new Date(editExpiresAt).toISOString() : null,
        maxClicks: editMaxClicks ? Number(editMaxClicks) : null,
        enabled: editEnabled,
      };
      if (isAdmin) {
        payload.redirectCode = editRedirectCode;
        payload.cacheTtlSeconds = editRedirectCode === 301 ? editCacheTtl : 0;
      }
      if (clearPassword) {
        payload.password = '';
      } else if (editPassword.trim()) {
        payload.password = editPassword.trim();
      }

      const res = await fetch(`/api/links/${editLink.id}`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify(payload),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        setErrorMsg(body.error || '更新失败');
        return;
      }
      setFeedback(`已更新短链 /${editLink.slug}`);
      setEditLink(null);
      await onRefresh();
    } finally {
      setSavingEdit(false);
    }
  }

  async function openStats(link: ProductionShortLink) {
    const res = await fetch(`/api/links/${link.id}/stats`, { credentials: 'include' });
    if (res.ok) {
      const d = await res.json();
      setStatsModal({
        link,
        totalClicks: d.totalClicks || 0,
        uniqueVisitors: d.uniqueVisitors || 0,
        referrerSites: d.referrerSites || [],
        recentClicks: d.recentClicks || [],
      });
    }
  }

  return (
    <div className="space-y-5 text-xs">
      {/* Create Short Link Card */}
      <form
        onSubmit={handleCreateLink}
        className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-5 space-y-3.5"
      >
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="font-semibold text-sm text-slate-900 dark:text-slate-100">创建新短链接</div>
          <div className="flex items-center gap-2">
            {currentUserQuota && (
              <span className="px-2.5 py-1 rounded-md bg-slate-100 dark:bg-slate-800 text-slate-600 dark:text-slate-300 font-mono">
                配额 ({currentUserQuota.tier}): {currentUserQuota.used} /{' '}
                {currentUserQuota.limit === null ? '无限制' : currentUserQuota.limit}
              </span>
            )}
            <button
              type="button"
              onClick={() => setShowGroupModal(true)}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 hover:bg-slate-100 dark:hover:bg-slate-800 font-medium"
            >
              <FolderOpen className="w-3.5 h-3.5 text-blue-600" />
              管理分组 ({groups.length})
            </button>
          </div>
        </div>

        <div className="grid grid-cols-1 md:grid-cols-12 gap-3">
          <input
            type="url"
            required
            value={targetUrl}
            onChange={(e) => setTargetUrl(e.target.value)}
            placeholder="输入目标长网址，例如 https://wimotek.com/docs/mcp"
            className="md:col-span-4 px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent text-sm"
          />
          <select
            value={effectiveDomain}
            onChange={(e) => setDomain(e.target.value)}
            aria-label="选择短链域名"
            className="md:col-span-2 px-2.5 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-950 font-mono"
          >
            {selectableDomains.map((d) => (
              <option key={d.id} value={d.host}>
                {d.host}
              </option>
            ))}
          </select>
          <input
            value={slug}
            onChange={(e) => setSlug(e.target.value)}
            placeholder="自定义短码（留空自动）"
            className="md:col-span-2 px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent font-mono"
          />
          <select
            value={groupId}
            onChange={(e) => setGroupId(e.target.value)}
            aria-label="选择短链分组"
            className="md:col-span-2 px-2.5 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-950"
          >
            <option value="">未分组</option>
            {groups.map((g) => (
              <option key={g.id} value={g.id}>
                {g.name}
              </option>
            ))}
          </select>
          <button
            type="submit"
            disabled={creating}
            className="md:col-span-2 inline-flex items-center justify-center gap-1.5 px-4 py-2 rounded-lg bg-blue-600 hover:bg-blue-700 disabled:opacity-60 text-white font-medium"
          >
            <Plus className="w-3.5 h-3.5" />
            {creating ? '创建中...' : '生成短链'}
          </button>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-3 pt-1">
          <div className="flex flex-wrap items-center gap-3">
            {isAdmin ? (
              <>
                <select
                  value={redirectCode}
                  onChange={(e) => setRedirectCode(Number(e.target.value) as 301 | 302 | 307)}
                  className="px-2.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-950"
                >
                  <option value={302}>HTTP 302 (实时回源统计)</option>
                  <option value={301}>HTTP 301 + Cache TTL (定时回源)</option>
                  <option value={307}>HTTP 307 (本地中间页跳转)</option>
                </select>
                {redirectCode === 301 && (
                  <select
                    value={cacheTtlSeconds}
                    onChange={(e) => setCacheTtlSeconds(Number(e.target.value))}
                    className="px-2.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-950 font-mono"
                  >
                    <option value={60}>TTL 60s</option>
                    <option value={300}>TTL 300s (默认)</option>
                    <option value={1800}>TTL 1800s</option>
                    <option value={3600}>TTL 3600s</option>
                    <option value={86400}>TTL 86400s</option>
                  </select>
                )}
              </>
            ) : (
              <span className="text-slate-500">普通用户固定 HTTP 302（仅管理员可修改跳转码与 301 回源缓存）</span>
            )}

            <label className="inline-flex items-center gap-1.5 cursor-pointer text-slate-600 dark:text-slate-300">
              <input
                type="checkbox"
                checked={seoIndexable}
                onChange={(e) => setSeoIndexable(e.target.checked)}
              />
              <span>允许 SEO 收录</span>
            </label>
          </div>

          <button
            type="button"
            onClick={() => setShowAdvanced((v) => !v)}
            className="inline-flex items-center gap-1.5 text-slate-600 dark:text-slate-300 hover:text-blue-600 font-medium"
          >
            <SlidersHorizontal className="w-3.5 h-3.5" />
            {showAdvanced ? '收起高级选项' : '高级选项（密码 / 有效期 / 限次 / SEO）'}
          </button>
        </div>

        {showAdvanced && (
          <div className="grid grid-cols-1 md:grid-cols-5 gap-3 pt-3 border-t border-slate-200 dark:border-slate-800">
            <label className="space-y-1">
              <span className="text-slate-500">访问密码保护</span>
              <input
                type="password"
                autoComplete="new-password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder="留空不加密"
                className="w-full px-2.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
              />
            </label>
            <label className="space-y-1">
              <span className="text-slate-500">过期时间</span>
              <input
                type="datetime-local"
                value={expiresAt}
                onChange={(e) => setExpiresAt(e.target.value)}
                className="w-full px-2.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
              />
            </label>
            <label className="space-y-1">
              <span className="text-slate-500">最大点击次数</span>
              <input
                type="number"
                min={1}
                value={maxClicks}
                onChange={(e) => setMaxClicks(e.target.value)}
                placeholder="留空不限制"
                className="w-full px-2.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent font-mono"
              />
            </label>
            <label className="space-y-1">
              <span className="text-slate-500">SEO 标题</span>
              <input
                value={title}
                onChange={(e) => setTitle(e.target.value)}
                placeholder="短链备注或标题"
                className="w-full px-2.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
              />
            </label>
            <label className="space-y-1">
              <span className="text-slate-500">SEO 描述</span>
              <input
                value={seoDescription}
                onChange={(e) => setSeoDescription(e.target.value)}
                placeholder="简短描述"
                className="w-full px-2.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
              />
            </label>
          </div>
        )}
      </form>

      {/* Multi-Facet Search, Status Tabs, Group/Domain/SEO/Redirect Filters + Check All URLs */}
      <section className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap items-center gap-1.5">
            {[
              { id: 'all' as const, label: `全部 (${links.length})` },
              { id: 'active' as const, label: '正常' },
              { id: 'protected' as const, label: '加密' },
              { id: 'expiring' as const, label: '限期/限次' },
              { id: 'invalid' as const, label: `无效网址 (${invalidCount})` },
            ].map((tab) => (
              <button
                key={tab.id}
                type="button"
                onClick={() => setStatusFilter(tab.id)}
                className={`px-3 py-1.5 rounded-lg font-medium transition-colors ${
                  statusFilter === tab.id
                    ? tab.id === 'invalid'
                      ? 'bg-red-600 text-white'
                      : 'bg-blue-600 text-white'
                    : tab.id === 'invalid' && invalidCount > 0
                    ? 'border border-red-200 dark:border-red-900/60 bg-red-50/70 dark:bg-red-950/30 text-red-700 dark:text-red-300'
                    : 'border border-slate-200 dark:border-slate-700 text-slate-600 dark:text-slate-300 hover:bg-slate-50 dark:hover:bg-slate-800'
                }`}
              >
                {tab.label}
              </button>
            ))}
          </div>

          <button
            type="button"
            disabled={checkingAll}
            onClick={handleCheckAllHealth}
            className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 hover:bg-slate-100 dark:hover:bg-slate-800 font-medium disabled:opacity-60"
          >
            <RefreshCw className={`w-3.5 h-3.5 text-blue-600 ${checkingAll ? 'animate-spin' : ''}`} />
            {checkingAll ? '正在检测全部网址...' : '检测全部网址'}
          </button>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-6 gap-2.5">
          <div className="relative lg:col-span-2">
            <Search className="w-3.5 h-3.5 text-slate-400 absolute left-3 top-1/2 -translate-y-1/2" />
            <input
              value={searchQuery}
              onChange={(e) => setSearchQuery(e.target.value)}
              placeholder="搜索短码、目标网址、标题、分组或异常原因..."
              className="w-full pl-8 pr-3 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
            />
          </div>

          <select
            value={groupFilter}
            onChange={(e) => setGroupFilter(e.target.value)}
            aria-label="按分组筛选"
            className="px-2.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-950"
          >
            <option value="all">全部分组</option>
            <option value="ungrouped">未分组</option>
            {groups.map((g) => (
              <option key={g.id} value={g.id}>
                {g.name}
              </option>
            ))}
          </select>

          <select
            value={domainFilter}
            onChange={(e) => setDomainFilter(e.target.value)}
            aria-label="按域名筛选"
            className="px-2.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-950 font-mono"
          >
            <option value="all">全部域名</option>
            {domains.map((d) => (
              <option key={d.id} value={d.host}>
                {d.host}
              </option>
            ))}
          </select>

          <select
            value={seoFilter}
            onChange={(e) => setSeoFilter(e.target.value as 'all' | 'indexable' | 'noindex')}
            aria-label="按 SEO 筛选"
            className="px-2.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-950"
          >
            <option value="all">全部 SEO</option>
            <option value="indexable">允许 SEO 收录</option>
            <option value="noindex">禁止 SEO (NoIndex)</option>
          </select>

          {isAdmin && (
            <div className="flex gap-2">
              <select
                value={redirectFilter}
                onChange={(e) => setRedirectFilter(e.target.value as 'all' | '301' | '302' | '307')}
                aria-label="按跳转码筛选"
                className="flex-1 px-2.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-950 font-mono"
              >
                <option value="all">全部跳转码</option>
                <option value="301">HTTP 301</option>
                <option value="302">HTTP 302</option>
                <option value="307">HTTP 307</option>
              </select>

              {distinctOwners.length > 1 && (
                <select
                  value={ownerFilter}
                  onChange={(e) => setOwnerFilter(e.target.value)}
                  aria-label="按所属用户筛选"
                  className="flex-1 px-2.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-950"
                >
                  <option value="all">全部用户</option>
                  {distinctOwners.map(([uid, uname]) => (
                    <option key={uid} value={uid}>
                      {uname}
                    </option>
                  ))}
                </select>
              )}
            </div>
          )}
        </div>
      </section>

      {/* Batch Operations Bar */}
      {selectedIds.length > 0 && (
        <div className="p-3.5 rounded-[10px] bg-blue-50/90 dark:bg-blue-950/30 border border-blue-200 dark:border-blue-800 flex flex-wrap items-center gap-2.5">
          <span className="font-semibold text-blue-800 dark:text-blue-200">已选 {selectedIds.length} 条</span>

          <div className="inline-flex items-center gap-1.5">
            <select
              value={batchGroupId}
              onChange={(e) => setBatchGroupId(e.target.value)}
              className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900"
            >
              <option value="">设为未分组</option>
              {groups.map((g) => (
                <option key={g.id} value={g.id}>
                  {g.name}
                </option>
              ))}
            </select>
            <button
              type="button"
              disabled={batchBusy}
              onClick={() =>
                runBatchAction(
                  { action: 'set_group', groupId: batchGroupId || null },
                  (d) => `已将 ${d.affected} 条短链移动至新分组`
                )
              }
              className="px-2.5 py-1 rounded bg-white dark:bg-slate-900 border border-slate-300 dark:border-slate-700 hover:border-blue-500 font-medium"
            >
              批量改分组
            </button>
          </div>

          <button
            type="button"
            disabled={batchBusy}
            onClick={() =>
              runBatchAction(
                { action: 'check_health' },
                (d) => `批量检测完成：共 ${d.affected} 条（正常 ${d.healthy ?? 0}，无效 ${d.invalid ?? 0}）`
              )
            }
            className="px-2.5 py-1 rounded bg-white dark:bg-slate-900 border border-slate-300 dark:border-slate-700 hover:border-blue-500 font-medium"
          >
            批量检测有效性
          </button>

          <button
            type="button"
            disabled={batchBusy}
            onClick={() => runBatchAction({ action: 'enable' }, (d) => `已批量启用 ${d.affected} 条短链`)}
            className="px-2.5 py-1 rounded bg-white dark:bg-slate-900 border border-slate-300 dark:border-slate-700"
          >
            批量启用
          </button>
          <button
            type="button"
            disabled={batchBusy}
            onClick={() => runBatchAction({ action: 'pause' }, (d) => `已批量暂停 ${d.affected} 条短链`)}
            className="px-2.5 py-1 rounded bg-white dark:bg-slate-900 border border-slate-300 dark:border-slate-700"
          >
            批量暂停
          </button>
          <button
            type="button"
            disabled={batchBusy}
            onClick={() => runBatchAction({ action: 'set_seo', seoIndexable: true }, (d) => `已批量允许 ${d.affected} 条 SEO 收录`)}
            className="px-2.5 py-1 rounded bg-white dark:bg-slate-900 border border-slate-300 dark:border-slate-700"
          >
            允许 SEO
          </button>
          <button
            type="button"
            disabled={batchBusy}
            onClick={() => runBatchAction({ action: 'set_seo', seoIndexable: false }, (d) => `已批量禁止 ${d.affected} 条 SEO 收录`)}
            className="px-2.5 py-1 rounded bg-white dark:bg-slate-900 border border-slate-300 dark:border-slate-700"
          >
            禁止 SEO
          </button>

          {isAdmin && (
            <div className="inline-flex items-center gap-1.5">
              <select
                value={batchCode}
                onChange={(e) => setBatchCode(Number(e.target.value) as 301 | 302 | 307)}
                className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 font-mono"
              >
                <option value={301}>301</option>
                <option value={302}>302</option>
                <option value={307}>307</option>
              </select>
              {batchCode === 301 && (
                <select
                  value={batchTtl}
                  onChange={(e) => setBatchTtl(Number(e.target.value))}
                  className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 font-mono"
                >
                  <option value={60}>60s</option>
                  <option value={300}>300s</option>
                  <option value={1800}>1800s</option>
                  <option value={3600}>3600s</option>
                  <option value={86400}>86400s</option>
                </select>
              )}
              <button
                type="button"
                disabled={batchBusy}
                onClick={() =>
                  runBatchAction(
                    { action: 'set_redirect', redirectCode: batchCode, cacheTtlSeconds: batchCode === 301 ? batchTtl : 0 },
                    (d) => `已批量改为 HTTP ${batchCode}（共 ${d.affected} 条）`
                  )
                }
                className="px-2.5 py-1 rounded bg-blue-600 text-white font-medium"
              >
                应用跳转码
              </button>
            </div>
          )}

          <button
            type="button"
            disabled={batchBusy}
            onClick={() =>
              runBatchAction(
                { action: 'delete' },
                (d) =>
                  `已删除 ${d.affected} 条短链${Number(d.skippedProtected) > 0 ? `（跳过 ${d.skippedProtected} 条已锁定短链）` : ''}`
              )
            }
            className="px-2.5 py-1 rounded border border-red-300 dark:border-red-800 bg-white dark:bg-slate-900 text-red-600 font-medium"
          >
            批量删除
          </button>

          <button
            type="button"
            onClick={() => setSelectedIds([])}
            className="ml-auto text-slate-500 hover:text-slate-800 dark:hover:text-slate-200"
          >
            取消选择
          </button>
        </div>
      )}

      {/* Main Short Links Table */}
      <section className="bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] overflow-x-auto">
        <table className="w-full text-left border-collapse">
          <thead>
            <tr className="border-b border-slate-200 dark:border-slate-800 bg-slate-50 dark:bg-slate-900/50 text-slate-500">
              <th className="py-3 px-4 w-8">
                <input type="checkbox" checked={allFilteredSelected} onChange={toggleSelectAll} aria-label="全选" />
              </th>
              <th className="py-3 px-3">短链接</th>
              <th className="py-3 px-3">目标地址与有效性</th>
              <th className="py-3 px-3">分组</th>
              <th className="py-3 px-3">{isAdmin ? '所属用户与时间' : '创建时间'}</th>
              <th className="py-3 px-3 text-right">点击 / UV</th>
              <th className="py-3 px-3">状态</th>
              <th className="py-3 px-4 text-right">操作</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-200 dark:divide-slate-800">
            {filteredLinks.map((l) => {
              const availability = evaluateAvailability(l);
              return (
                <tr key={l.id} className={l.healthStatus === 'invalid' ? 'bg-red-50/30 dark:bg-red-950/10' : undefined}>
                  <td className="py-3 px-4 align-top">
                    <input
                      type="checkbox"
                      checked={selectedIds.includes(l.id)}
                      onChange={() =>
                        setSelectedIds((prev) => (prev.includes(l.id) ? prev.filter((x) => x !== l.id) : [...prev, l.id]))
                      }
                    />
                  </td>
                  <td className="py-3 px-3 align-top whitespace-nowrap">
                    <div className="flex items-center gap-1.5 font-mono font-semibold text-blue-600 dark:text-blue-400">
                      <a href={`/${l.slug}`} target="_blank" rel="noopener noreferrer" className="hover:underline">
                        {l.domain}/{l.slug}
                      </a>
                      {l.hasPassword && (
                        <span title="密码保护" className="text-slate-500">
                          <KeyRound className="w-3 h-3" />
                        </span>
                      )}
                      {l.isSystemProtected && (
                        <span title="已锁定防删除" className="text-amber-600 dark:text-amber-400">
                          <Lock className="w-3 h-3" />
                        </span>
                      )}
                      <button
                        type="button"
                        onClick={() => {
                          navigator.clipboard?.writeText(`https://${l.domain}/${l.slug}`).catch(() => {});
                          setCopiedId(l.id);
                          setTimeout(() => setCopiedId(null), 1500);
                        }}
                        className="text-slate-400 hover:text-slate-700"
                        title="复制短链"
                      >
                        {copiedId === l.id ? <Check className="w-3.5 h-3.5 text-emerald-600" /> : <Copy className="w-3.5 h-3.5" />}
                      </button>
                    </div>
                    {l.title && <div className="text-[11px] text-slate-500 mt-0.5 max-w-[200px] truncate">{l.title}</div>}
                  </td>
                  <td className="py-3 px-3 align-top max-w-md">
                    <div className="font-mono truncate text-slate-800 dark:text-slate-200" title={l.targetUrl}>
                      {l.targetUrl}
                    </div>
                    <div className="flex flex-wrap items-center gap-2 text-[11px] text-slate-500 mt-1">
                      <span className="font-mono">
                        HTTP {l.redirectCode}
                        {l.redirectCode === 301 ? ` · TTL ${l.cacheTtlSeconds || 300}s` : l.redirectCode === 307 ? ' · 中间页' : ''}
                      </span>
                      <span>· {l.seoIndexable ? 'SEO 收录' : 'NoIndex'}</span>
                      {l.healthStatus === 'healthy' && (
                        <span className="inline-flex items-center gap-1 text-emerald-600 dark:text-emerald-400 font-medium">
                          <CheckCircle2 className="w-3 h-3" />
                          可访问{l.healthHttpCode ? ` (${l.healthHttpCode})` : ''}
                        </span>
                      )}
                      {l.healthStatus === 'invalid' && (
                        <span
                          title={l.healthError || '目标网址无法访问'}
                          className="inline-flex items-center gap-1 text-red-600 dark:text-red-400 font-semibold"
                        >
                          <AlertTriangle className="w-3 h-3 shrink-0" />
                          无效网址：{l.healthError || '无法访问'}
                        </span>
                      )}
                    </div>
                  </td>
                  <td className="py-3 px-3 align-top whitespace-nowrap">
                    <span className="text-slate-700 dark:text-slate-300 font-medium">
                      {l.groupName || <span className="text-slate-400 font-normal">未分组</span>}
                    </span>
                  </td>
                  <td className="py-3 px-3 align-top whitespace-nowrap text-[11px] text-slate-500">
                    {isAdmin && <div className="text-slate-700 dark:text-slate-300 font-medium">{l.ownerName || l.ownerId}</div>}
                    <div className="font-mono">{l.createdAt ? l.createdAt.replace('T', ' ').slice(0, 16) : '-'}</div>
                  </td>
                  <td className="py-3 px-3 align-top text-right font-mono whitespace-nowrap">
                    <button type="button" onClick={() => openStats(l)} className="text-right hover:text-blue-600">
                      <div className="font-semibold">{l.clicks}</div>
                      <div className="text-[11px] text-slate-400">
                        {l.uniqueClicks} UV{l.maxClicks ? ` / ${l.maxClicks}` : ''}
                      </div>
                    </button>
                  </td>
                  <td className="py-3 px-3 align-top whitespace-nowrap">
                    <button
                      type="button"
                      disabled={busyLinkId === l.id}
                      onClick={() => handleToggleEnabled(l)}
                      className={`font-medium ${
                        availability === 'active'
                          ? 'text-emerald-600 dark:text-emerald-400'
                          : availability === 'paused'
                          ? 'text-slate-400'
                          : 'text-amber-600 dark:text-amber-400'
                      }`}
                    >
                      {availability === 'active'
                        ? '有效'
                        : availability === 'paused'
                        ? '已暂停'
                        : availability === 'expired'
                        ? '已过期'
                        : '达上限'}
                    </button>
                  </td>
                  <td className="py-3 px-4 align-top text-right whitespace-nowrap">
                    <button type="button" onClick={() => openStats(l)} title="来源网站统计" className="p-1.5 text-slate-500 hover:text-blue-600">
                      <BarChart2 className="w-4 h-4" />
                    </button>
                    <button
                      type="button"
                      disabled={checkingLinkId === l.id}
                      onClick={() => handleCheckSingleHealth(l)}
                      title="检测目标网址有效性"
                      className="p-1.5 text-slate-500 hover:text-blue-600 disabled:opacity-50"
                    >
                      {checkingLinkId === l.id ? <Loader2 className="w-4 h-4 animate-spin" /> : <Activity className="w-4 h-4" />}
                    </button>
                    <button type="button" onClick={() => openEditModal(l)} title="编辑短链" className="p-1.5 text-slate-500 hover:text-blue-600">
                      <Edit3 className="w-4 h-4" />
                    </button>
                    {isAdmin && (
                      <button
                        type="button"
                        disabled={busyLinkId === l.id}
                        onClick={() => handleToggleLock(l)}
                        title={l.isSystemProtected ? '已锁定防删除，点击解锁' : '点击锁定防删除'}
                        className={`p-1.5 rounded-md disabled:opacity-50 ${
                          l.isSystemProtected
                            ? 'text-amber-600 dark:text-amber-400 bg-amber-50 dark:bg-amber-950/40'
                            : 'text-slate-400 hover:text-amber-600'
                        }`}
                      >
                        {l.isSystemProtected ? <Lock className="w-4 h-4" /> : <Unlock className="w-4 h-4" />}
                      </button>
                    )}
                    <button
                      type="button"
                      disabled={l.isSystemProtected || busyLinkId === l.id}
                      onClick={() => handleDeleteLink(l)}
                      title={l.isSystemProtected ? '已锁定防删除，请先解锁' : '删除短链'}
                      className="p-1.5 text-slate-500 hover:text-red-600 disabled:opacity-30 disabled:cursor-not-allowed"
                    >
                      <Trash2 className="w-4 h-4" />
                    </button>
                  </td>
                </tr>
              );
            })}
            {filteredLinks.length === 0 && (
              <tr>
                <td colSpan={8} className="py-10 text-center text-slate-400">
                  没有符合当前筛选条件的短链接。
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </section>

      {/* Manage Groups Modal */}
      {showGroupModal && (
        <div className="fixed inset-0 z-50 bg-slate-950/60 flex items-center justify-center p-4">
          <div className="w-full max-w-lg bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] overflow-hidden">
            <div className="px-5 py-3.5 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between">
              <div className="font-semibold text-sm flex items-center gap-2">
                <FolderPlus className="w-4 h-4 text-blue-600" />
                管理短链分组
              </div>
              <button type="button" onClick={() => setShowGroupModal(false)} className="text-slate-400 hover:text-slate-700">
                <X className="w-4 h-4" />
              </button>
            </div>
            <div className="p-5 space-y-4">
              <form onSubmit={handleCreateGroup} className="space-y-2.5">
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                  <input
                    required
                    value={newGroupName}
                    onChange={(e) => setNewGroupName(e.target.value)}
                    placeholder="输入新分组名称..."
                    className="px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                  <input
                    value={newGroupDesc}
                    onChange={(e) => setNewGroupDesc(e.target.value)}
                    placeholder="分组说明（可选）"
                    className="px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </div>
                {groupError && <p className="text-red-600">{groupError}</p>}
                <button
                  type="submit"
                  disabled={groupBusy}
                  className="px-3.5 py-1.5 rounded-lg bg-blue-600 hover:bg-blue-700 text-white font-medium"
                >
                  新建分组
                </button>
              </form>

              <div className="divide-y divide-slate-200 dark:divide-slate-800 border border-slate-200 dark:border-slate-800 rounded-lg max-h-64 overflow-y-auto">
                {groups.map((g) => {
                  const cnt = links.filter((l) => l.groupId === g.id).length;
                  return (
                    <div key={g.id} className="px-3.5 py-2.5 flex items-center justify-between gap-2">
                      <div>
                        <div className="font-semibold text-slate-900 dark:text-slate-100">
                          {g.name} <span className="font-mono text-slate-400 font-normal">({cnt} 条)</span>
                        </div>
                        {g.description && <div className="text-[11px] text-slate-500">{g.description}</div>}
                      </div>
                      {isAdmin && (
                        <button
                          type="button"
                          disabled={groupBusy}
                          onClick={() => handleDeleteGroup(g.id)}
                          className="p-1.5 text-slate-400 hover:text-red-600"
                          title="删除分组（该组短链将变为未分组）"
                        >
                          <Trash2 className="w-3.5 h-3.5" />
                        </button>
                      )}
                    </div>
                  );
                })}
                {groups.length === 0 && <div className="p-4 text-center text-slate-400">暂无分组</div>}
              </div>
            </div>
          </div>
        </div>
      )}

      {/* Edit Link Modal */}
      {editLink && (
        <div className="fixed inset-0 z-50 bg-slate-950/60 flex items-center justify-center p-4">
          <form
            onSubmit={handleSaveEdit}
            className="w-full max-w-xl bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] overflow-hidden"
          >
            <div className="px-5 py-3.5 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between">
              <div className="font-semibold text-sm font-mono">
                编辑短链 · {editLink.domain}/{editLink.slug}
              </div>
              <button type="button" onClick={() => setEditLink(null)} className="text-slate-400 hover:text-slate-700">
                <X className="w-4 h-4" />
              </button>
            </div>
            <div className="p-5 space-y-3.5 max-h-[75vh] overflow-y-auto">
              <label className="block space-y-1">
                <span className="text-slate-500">目标长网址</span>
                <input
                  type="url"
                  required
                  value={editTarget}
                  onChange={(e) => setEditTarget(e.target.value)}
                  className="w-full px-3 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                />
              </label>

              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <label className="space-y-1">
                  <span className="text-slate-500">所属域名</span>
                  <select
                    value={editDomain || projectDomain}
                    onChange={(e) => setEditDomain(e.target.value)}
                    className="w-full px-2.5 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-950"
                  >
                    {editDomainOptions.map((d) => (
                      <option key={d.id} value={d.host}>
                        {d.host}
                      </option>
                    ))}
                  </select>
                </label>

                <label className="space-y-1">
                  <span className="text-slate-500">短链分组</span>
                  <select
                    value={editGroupId}
                    onChange={(e) => setEditGroupId(e.target.value)}
                    className="w-full px-2.5 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-950"
                  >
                    <option value="">未分组</option>
                    {groups.map((g) => (
                      <option key={g.id} value={g.id}>
                        {g.name}
                      </option>
                    ))}
                  </select>
                </label>
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <label className="space-y-1">
                  <span className="text-slate-500">SEO 标题</span>
                  <input
                    value={editTitle}
                    onChange={(e) => setEditTitle(e.target.value)}
                    className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>
                <label className="space-y-1">
                  <span className="text-slate-500">SEO 描述</span>
                  <input
                    value={editSeoDesc}
                    onChange={(e) => setEditSeoDesc(e.target.value)}
                    className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>
              </div>

              {isAdmin && (
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  <label className="space-y-1">
                    <span className="text-slate-500">跳转状态码</span>
                    <select
                      value={editRedirectCode}
                      onChange={(e) => setEditRedirectCode(Number(e.target.value) as 301 | 302 | 307)}
                      className="w-full px-2.5 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-950"
                    >
                      <option value={302}>HTTP 302</option>
                      <option value={301}>HTTP 301 + Cache TTL</option>
                      <option value={307}>HTTP 307 (本地中间页)</option>
                    </select>
                  </label>
                  {editRedirectCode === 301 && (
                    <label className="space-y-1">
                      <span className="text-slate-500">301 定时回源缓存 (秒)</span>
                      <input
                        type="number"
                        min={60}
                        max={86400}
                        value={editCacheTtl}
                        onChange={(e) => setEditCacheTtl(Number(e.target.value))}
                        className="w-full px-3 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                      />
                    </label>
                  )}
                </div>
              )}

              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <label className="space-y-1">
                  <span className="text-slate-500">过期时间（留空不过期）</span>
                  <input
                    type="datetime-local"
                    value={editExpiresAt}
                    onChange={(e) => setEditExpiresAt(e.target.value)}
                    className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>
                <label className="space-y-1">
                  <span className="text-slate-500">最大点击次数（留空不限）</span>
                  <input
                    type="number"
                    min={1}
                    value={editMaxClicks}
                    onChange={(e) => setEditMaxClicks(e.target.value)}
                    className="w-full px-3 py-2 font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent"
                  />
                </label>
              </div>

              <div className="space-y-1.5">
                <label className="block space-y-1">
                  <span className="text-slate-500">访问密码（留空保持原密码）</span>
                  <input
                    type="password"
                    autoComplete="new-password"
                    disabled={clearPassword}
                    value={editPassword}
                    onChange={(e) => setEditPassword(e.target.value)}
                    placeholder={editLink.hasPassword ? '已设置访问密码，输入新密码可覆盖' : '留空不加密'}
                    className="w-full px-3 py-2 rounded-lg border border-slate-300 dark:border-slate-700 bg-transparent disabled:opacity-50"
                  />
                </label>
                {editLink.hasPassword && (
                  <label className="inline-flex items-center gap-1.5 cursor-pointer text-amber-700 dark:text-amber-400">
                    <input
                      type="checkbox"
                      checked={clearPassword}
                      onChange={(e) => setClearPassword(e.target.checked)}
                    />
                    <span>清除现有访问密码保护</span>
                  </label>
                )}
              </div>

              <div className="flex flex-wrap gap-4 pt-1">
                <label className="inline-flex items-center gap-1.5 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={editSeoIndexable}
                    onChange={(e) => setEditSeoIndexable(e.target.checked)}
                  />
                  <span>允许 SEO 收录</span>
                </label>
                <label className="inline-flex items-center gap-1.5 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={editEnabled}
                    onChange={(e) => setEditEnabled(e.target.checked)}
                  />
                  <span>启用该短链接</span>
                </label>
              </div>
            </div>
            <div className="px-5 py-3 border-t border-slate-200 dark:border-slate-800 flex justify-end gap-2">
              <button
                type="button"
                onClick={() => setEditLink(null)}
                className="px-3.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={savingEdit}
                className="px-4 py-1.5 rounded-lg bg-blue-600 hover:bg-blue-700 text-white font-medium disabled:opacity-60"
              >
                {savingEdit ? '保存中...' : '保存修改'}
              </button>
            </div>
          </form>
        </div>
      )}

      {/* Per-Link Stats & Referring Websites Modal */}
      {statsModal && (
        <div className="fixed inset-0 z-50 bg-slate-950/60 flex items-center justify-center p-4">
          <div className="w-full max-w-2xl bg-white dark:bg-[#111827] border border-slate-200 dark:border-slate-800 rounded-[10px] overflow-hidden max-h-[85vh] flex flex-col">
            <div className="px-5 py-3.5 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between">
              <div className="font-semibold text-sm font-mono">
                短链来源网站统计 · {statsModal.link.domain}/{statsModal.link.slug}
              </div>
              <button type="button" onClick={() => setStatsModal(null)} className="text-slate-400 hover:text-slate-700">
                <X className="w-4 h-4" />
              </button>
            </div>
            <div className="p-5 overflow-y-auto space-y-4">
              <div className="grid grid-cols-2 gap-3">
                <div className="p-3 rounded-lg bg-slate-50 dark:bg-slate-900 border border-slate-200 dark:border-slate-800">
                  <div className="text-slate-500">总点击量</div>
                  <div className="text-xl font-mono font-semibold mt-0.5">{statsModal.totalClicks}</div>
                </div>
                <div className="p-3 rounded-lg bg-slate-50 dark:bg-slate-900 border border-slate-200 dark:border-slate-800">
                  <div className="text-slate-500">独立访客 (UV)</div>
                  <div className="text-xl font-mono font-semibold mt-0.5">{statsModal.uniqueVisitors}</div>
                </div>
              </div>

              <div className="space-y-2">
                <div className="font-semibold">来源网站排行 (Referring Websites)</div>
                {statsModal.referrerSites.length === 0 ? (
                  <div className="text-slate-400">暂无来源网站点击记录。</div>
                ) : (
                  statsModal.referrerSites.map((s) => (
                    <div key={`${s.host}-${s.channel}`} className="flex items-center justify-between py-1.5 border-b border-slate-100 dark:border-slate-800/70">
                      <span className="font-mono font-medium">
                        {s.host} <span className="font-sans text-slate-400">· {s.channel}</span>
                      </span>
                      <span className="font-mono">
                        {s.clicks} ({s.uniqueVisitors} UV · {s.share}%)
                      </span>
                    </div>
                  ))
                )}
              </div>

              <div className="space-y-2">
                <div className="font-semibold">最近点击明细</div>
                <div className="divide-y divide-slate-100 dark:divide-slate-800/70 max-h-52 overflow-y-auto">
                  {statsModal.recentClicks.map((c) => (
                    <div key={c.id} className="py-1.5 flex items-center justify-between gap-2 text-[11px]">
                      <span className="font-mono text-slate-500">{c.timestamp.replace('T', ' ').slice(0, 19)}</span>
                      <span className="font-mono truncate flex-1">{c.referrerHost || 'Direct'}</span>
                      <span>
                        {c.countryCode} · {c.device}
                      </span>
                    </div>
                  ))}
                  {statsModal.recentClicks.length === 0 && <div className="text-slate-400">暂无最近点击明细。</div>}
                </div>
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
