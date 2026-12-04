export const DEFAULT_GLOBAL_SESSION_TTL_HOURS = 168; // 7 days
export const MIN_SESSION_TTL_HOURS = 1;
export const MAX_SESSION_TTL_HOURS = 2160; // 90 days

export interface SessionTtlPreset {
  hours: number;
  labelZh: string;
  labelEn: string;
}

export const SESSION_TTL_PRESETS: SessionTtlPreset[] = [
  { hours: 1, labelZh: '1 小时', labelEn: '1h' },
  { hours: 12, labelZh: '12 小时', labelEn: '12h' },
  { hours: 24, labelZh: '1 天', labelEn: '1d' },
  { hours: 168, labelZh: '7 天', labelEn: '7d' },
  { hours: 720, labelZh: '30 天', labelEn: '30d' },
];

export function sanitizeGlobalSessionTtlHours(
  raw: unknown,
  fallback: number = DEFAULT_GLOBAL_SESSION_TTL_HOURS
): number {
  const safeFallback =
    Number.isFinite(fallback) && fallback >= MIN_SESSION_TTL_HOURS && fallback <= MAX_SESSION_TTL_HOURS
      ? Math.round(fallback)
      : DEFAULT_GLOBAL_SESSION_TTL_HOURS;
  if (raw === null || raw === undefined || raw === '') return safeFallback;
  const num = Number(raw);
  if (!Number.isFinite(num) || num <= 0) return safeFallback;
  return Math.max(MIN_SESSION_TTL_HOURS, Math.min(MAX_SESSION_TTL_HOURS, Math.round(num)));
}

/**
 * Sanitizes an application-level session TTL override.
 * Returns null when inheriting the global default (null / undefined / '' / 0).
 */
export function sanitizeAppSessionTtlHours(raw: unknown): number | null {
  if (raw === null || raw === undefined || raw === '' || raw === 0 || raw === '0') {
    return null;
  }
  const num = Number(raw);
  if (!Number.isFinite(num) || num <= 0) {
    return null;
  }
  return Math.max(MIN_SESSION_TTL_HOURS, Math.min(MAX_SESSION_TTL_HOURS, Math.round(num)));
}

export function resolveEffectiveSessionTtlHours(
  globalHours: unknown,
  appOverrideHours?: unknown
): number {
  const globalVal = sanitizeGlobalSessionTtlHours(globalHours);
  const appVal = sanitizeAppSessionTtlHours(appOverrideHours);
  return appVal ?? globalVal;
}

/**
 * Resolves the browser cookie / session store duration (hours) when signing in.
 * Uses max(global, appOverride) so a shorter app override does not prematurely
 * invalidate sessions for other apps, while a longer app override can survive
 * for its configured window (each app still enforces its own effective TTL via createdAt).
 */
export function resolveBrowserCookieTtlHours(
  globalHours: unknown,
  appOverrideHours?: unknown
): number {
  const globalVal = sanitizeGlobalSessionTtlHours(globalHours);
  const appVal = sanitizeAppSessionTtlHours(appOverrideHours);
  return appVal !== null ? Math.max(globalVal, appVal) : globalVal;
}

/**
 * Checks whether an existing SSO browser session is still fresh enough for a target application.
 * Honors optional OIDC `max_age` (in seconds) when stricter than the app's effective TTL.
 */
export function isSessionFreshForApp(params: {
  sessionCreatedAtMs: number;
  nowMs: number;
  globalHours: unknown;
  appOverrideHours?: unknown;
  maxAgeParam?: string | null;
}): boolean {
  const effectiveSec = resolveEffectiveSessionTtlHours(params.globalHours, params.appOverrideHours) * 3600;
  let limitSec = effectiveSec;
  if (params.maxAgeParam !== null && params.maxAgeParam !== undefined && params.maxAgeParam.trim() !== '') {
    const parsedMaxAge = Number(params.maxAgeParam.trim());
    if (Number.isFinite(parsedMaxAge) && parsedMaxAge >= 0) {
      limitSec = Math.min(limitSec, parsedMaxAge);
    }
  }
  if (limitSec <= 0) return false;
  const ageMs = Math.max(0, params.nowMs - params.sessionCreatedAtMs);
  return ageMs <= limitSec * 1000;
}

export function formatSessionTtlHours(hours: number, isZh: boolean): string {
  const safe = sanitizeGlobalSessionTtlHours(hours);
  if (safe % 24 === 0) {
    const days = safe / 24;
    if (isZh) return `${days} 天 (${safe} 小时)`;
    return `${days}d (${safe}h)`;
  }
  if (safe > 24) {
    const days = Math.floor(safe / 24);
    const rem = safe % 24;
    if (isZh) return `${days} 天 ${rem} 小时`;
    return `${days}d ${rem}h`;
  }
  return isZh ? `${safe} 小时` : `${safe}h`;
}
