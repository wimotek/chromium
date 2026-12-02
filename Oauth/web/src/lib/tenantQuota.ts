import type { AppQuotaStatus, PlatformRole, PlatformTierConfig } from '../types';

export type ConsoleTabId =
  | 'overview'
  | 'platform_users'
  | 'applications'
  | 'connectors'
  | 'users'
  | 'security'
  | 'login_lab'
  | 'sdks'
  | 'repo';

export const DEVELOPER_ALLOWED_TABS: ReadonlyArray<ConsoleTabId> = [
  'applications',
  'login_lab',
  'sdks',
];

export const DEFAULT_PLATFORM_TIERS: PlatformTierConfig[] = [
  {
    id: 'free',
    name: 'Free',
    nameZh: '免费版',
    description: 'Starter tier for personal projects & testing',
    descriptionZh: '个人开发与基础测试接入',
    maxApps: 2,
    allowCleanCardPage: false,
    sortOrder: 1,
  },
  {
    id: 'pro',
    name: 'Pro',
    nameZh: '专业版',
    description: 'Production teams running multiple OAuth apps',
    descriptionZh: '成长型团队与多应用生产接入',
    maxApps: 10,
    allowCleanCardPage: true,
    sortOrder: 2,
  },
  {
    id: 'business',
    name: 'Business',
    nameZh: '商业版',
    description: 'Commercial multi-product suites & SaaS tenants',
    descriptionZh: '商业多产品矩阵与高并发租户',
    maxApps: 50,
    allowCleanCardPage: true,
    sortOrder: 3,
  },
  {
    id: 'enterprise',
    name: 'Enterprise',
    nameZh: '企业版',
    description: 'Unlimited OAuth client applications for enterprise scale',
    descriptionZh: '大型企业不限应用创建配额',
    maxApps: 0,
    allowCleanCardPage: true,
    sortOrder: 4,
  },
];

export interface QuotaActorInput {
  role: PlatformRole | 'member';
  tierId?: string;
  maxAppsOverride?: number | null;
  allowCleanCardOverride?: boolean | null;
  status?: 'active' | 'banned';
}

export function cloneDefaultPlatformTiers(): PlatformTierConfig[] {
  return DEFAULT_PLATFORM_TIERS.map((tier) => ({ ...tier }));
}

export function sanitizePlatformTiers(input: unknown): PlatformTierConfig[] {
  if (!Array.isArray(input) || input.length === 0) {
    return cloneDefaultPlatformTiers();
  }

  const seen = new Set<string>();
  const normalized: PlatformTierConfig[] = [];

  for (let i = 0; i < input.length; i += 1) {
    const raw = input[i] as Partial<PlatformTierConfig> | null;
    if (!raw || typeof raw !== 'object') continue;
    const rawId = typeof raw.id === 'string' ? raw.id.trim().toLowerCase().replace(/[^a-z0-9_-]/g, '') : '';
    if (!rawId || seen.has(rawId)) continue;
    seen.add(rawId);

    const fallback = DEFAULT_PLATFORM_TIERS.find((t) => t.id === rawId);
    const name = typeof raw.name === 'string' && raw.name.trim() ? raw.name.trim().slice(0, 48) : (fallback?.name || rawId.toUpperCase());
    const nameZh = typeof raw.nameZh === 'string' && raw.nameZh.trim() ? raw.nameZh.trim().slice(0, 48) : (fallback?.nameZh || name);
    const description =
      typeof raw.description === 'string' ? raw.description.trim().slice(0, 200) : (fallback?.description || '');
    const descriptionZh =
      typeof raw.descriptionZh === 'string' ? raw.descriptionZh.trim().slice(0, 200) : (fallback?.descriptionZh || description);
    const parsedMax = Number(raw.maxApps);
    const maxApps =
      Number.isFinite(parsedMax) && parsedMax >= 0
        ? Math.min(100000, Math.floor(parsedMax))
        : (fallback?.maxApps ?? 2);
    const parsedOrder = Number(raw.sortOrder);
    const sortOrder = Number.isFinite(parsedOrder) && parsedOrder > 0 ? Math.floor(parsedOrder) : i + 1;
    const allowCleanCardPage =
      typeof raw.allowCleanCardPage === 'boolean'
        ? raw.allowCleanCardPage
        : (fallback?.allowCleanCardPage ?? rawId !== 'free');

    normalized.push({
      id: rawId,
      name,
      nameZh,
      description,
      descriptionZh,
      maxApps,
      allowCleanCardPage,
      sortOrder,
    });
  }

  if (normalized.length === 0) {
    return cloneDefaultPlatformTiers();
  }

  return normalized.sort((a, b) => a.sortOrder - b.sortOrder);
}

export function normalizePlatformTierId(tierId: string | undefined, tiers: PlatformTierConfig[]): string {
  const catalog = tiers.length > 0 ? tiers : DEFAULT_PLATFORM_TIERS;
  const candidate = (tierId || '').trim().toLowerCase();
  if (candidate && catalog.some((t) => t.id === candidate)) {
    return candidate;
  }
  return catalog[0].id;
}

export function computeQuotaStatus(
  actor: QuotaActorInput,
  tiers: PlatformTierConfig[],
  ownedCount: number
): AppQuotaStatus {
  const catalog = tiers.length > 0 ? tiers : DEFAULT_PLATFORM_TIERS;
  const used = Math.max(0, Math.floor(ownedCount));

  if (actor.role === 'super_admin') {
    const enterprise = catalog.find((t) => t.id === 'enterprise') || catalog[catalog.length - 1];
    return {
      used,
      limit: 0,
      unlimited: true,
      remaining: null,
      canCreate: actor.status !== 'banned',
      canUseCleanCard: actor.status !== 'banned',
      tierId: enterprise?.id || 'enterprise',
      tierName: enterprise?.name || 'Enterprise',
      tierNameZh: enterprise?.nameZh || '企业版',
      overrideActive: false,
    };
  }

  const resolvedTierId = normalizePlatformTierId(actor.tierId, catalog);
  const tier = catalog.find((t) => t.id === resolvedTierId) || catalog[0];
  const hasOverride =
    actor.maxAppsOverride !== null &&
    actor.maxAppsOverride !== undefined &&
    Number.isFinite(actor.maxAppsOverride) &&
    actor.maxAppsOverride >= 0;

  const limit = hasOverride ? Math.floor(actor.maxAppsOverride as number) : Math.max(0, Math.floor(tier.maxApps));
  const unlimited = limit === 0;
  const remaining = unlimited ? null : Math.max(0, limit - used);
  const canCreate = actor.status !== 'banned' && (unlimited || used < limit);
  const tierCleanCard = Boolean(tier.allowCleanCardPage);
  const canUseCleanCard =
    actor.status !== 'banned' &&
    (actor.allowCleanCardOverride === true
      ? true
      : actor.allowCleanCardOverride === false
        ? false
        : tierCleanCard);

  return {
    used,
    limit,
    unlimited,
    remaining,
    canCreate,
    canUseCleanCard,
    tierId: tier.id,
    tierName: tier.name,
    tierNameZh: tier.nameZh,
    overrideActive: hasOverride,
  };
}

export function canApplicationUseCleanCard(
  app: { ownerId?: string; cleanCardAuthorized?: boolean } | null | undefined,
  owner: QuotaActorInput | null | undefined,
  tiers: PlatformTierConfig[]
): boolean {
  if (!app) return false;
  if (app.cleanCardAuthorized) return true;
  if (!owner) {
    // Legacy system apps without an explicit owner belong to super_admin
    return !app.ownerId || app.ownerId === 'usr_super_admin';
  }
  return Boolean(computeQuotaStatus(owner, tiers, 0).canUseCleanCard);
}

export function canCreateApplication(
  actor: QuotaActorInput,
  tiers: PlatformTierConfig[],
  ownedCount: number
): { allowed: boolean; reason?: 'account_suspended' | 'forbidden_role' | 'app_quota_exceeded'; quota: AppQuotaStatus } {
  const quota = computeQuotaStatus(actor, tiers, ownedCount);
  if (actor.status === 'banned') {
    return { allowed: false, reason: 'account_suspended', quota };
  }
  if (actor.role !== 'super_admin' && actor.role !== 'developer') {
    return { allowed: false, reason: 'forbidden_role', quota };
  }
  if (!quota.canCreate) {
    return { allowed: false, reason: 'app_quota_exceeded', quota };
  }
  return { allowed: true, quota };
}

export function canManageApplication(
  actor: { sub: string; role: PlatformRole | 'member' } | null | undefined,
  app: { ownerId?: string } | null | undefined
): boolean {
  if (!actor || !app) return false;
  if (actor.role === 'super_admin') return true;
  if (actor.role === 'developer') {
    return Boolean(app.ownerId && actor.sub && app.ownerId === actor.sub);
  }
  return false;
}

export function canAccessConsoleTab(
  role: PlatformRole | 'member' | string | undefined,
  tab: ConsoleTabId
): boolean {
  if (role === 'super_admin') return true;
  if (role === 'developer') {
    return DEVELOPER_ALLOWED_TABS.includes(tab);
  }
  return false;
}

export function defaultConsoleTabForRole(role: PlatformRole | 'member' | string | undefined): ConsoleTabId {
  return role === 'super_admin' ? 'overview' : 'applications';
}
