import type { RedirectUriEntry } from '../types';

export const MAX_REDIRECT_URI_REMARK_LEN = 120;

export function sanitizeRedirectUriRemark(raw: unknown): string {
  if (typeof raw !== 'string') return '';
  const cleaned = raw.replace(/[\r\n\t]+/g, ' ').replace(/\s{2,}/g, ' ').trim();
  if (!cleaned) return '';
  return Array.from(cleaned).slice(0, MAX_REDIRECT_URI_REMARK_LEN).join('');
}

export function normalizeRedirectUrisAndRemarks(
  rawUris: string | string[] | undefined | null,
  rawRemarks?: Record<string, string> | null
): { redirectUris: string[]; redirectUriRemarks: Record<string, string> } {
  const candidates: string[] = Array.isArray(rawUris)
    ? rawUris.map((u) => String(u ?? '').trim()).filter(Boolean)
    : String(rawUris ?? '')
        .split(/\r?\n/)
        .map((u) => u.trim())
        .filter(Boolean);

  const seen = new Set<string>();
  const redirectUris: string[] = [];
  for (const uri of candidates) {
    if (seen.has(uri)) continue;
    seen.add(uri);
    redirectUris.push(uri);
  }

  const normalizedRemarksSource = new Map<string, string>();
  if (rawRemarks && typeof rawRemarks === 'object' && !Array.isArray(rawRemarks)) {
    for (const [key, val] of Object.entries(rawRemarks)) {
      const k = String(key).trim();
      const cleaned = sanitizeRedirectUriRemark(val);
      if (k && cleaned) {
        normalizedRemarksSource.set(k, cleaned);
      }
    }
  }

  const redirectUriRemarks: Record<string, string> = {};
  for (const uri of redirectUris) {
    const remark = normalizedRemarksSource.get(uri);
    if (remark) {
      redirectUriRemarks[uri] = remark;
    }
  }

  return { redirectUris, redirectUriRemarks };
}

export function buildRedirectUriEntries(
  redirectUris: string[] | undefined | null,
  redirectUriRemarks?: Record<string, string> | null
): RedirectUriEntry[] {
  const list = Array.isArray(redirectUris) ? redirectUris : [];
  const remarks = redirectUriRemarks && typeof redirectUriRemarks === 'object' ? redirectUriRemarks : {};
  if (list.length === 0) {
    return [{ uri: '', remark: '' }];
  }
  return list.map((uri) => ({
    uri,
    remark: sanitizeRedirectUriRemark(remarks[uri] ?? ''),
  }));
}

export function serializeRedirectUriEntries(entries: RedirectUriEntry[]): {
  redirectUris: string;
  redirectUriList: string[];
  redirectUriRemarks: Record<string, string>;
} {
  const uriList: string[] = [];
  const remarks: Record<string, string> = {};
  const seen = new Set<string>();

  for (const row of entries) {
    const uri = String(row.uri ?? '').trim();
    if (!uri) continue;
    const remark = sanitizeRedirectUriRemark(row.remark);
    if (!seen.has(uri)) {
      seen.add(uri);
      uriList.push(uri);
      if (remark) {
        remarks[uri] = remark;
      }
    } else if (remark && !remarks[uri]) {
      remarks[uri] = remark;
    }
  }

  return {
    redirectUris: uriList.join('\n'),
    redirectUriList: uriList,
    redirectUriRemarks: remarks,
  };
}

export function expandPastedRedirectUriEntries(
  entries: RedirectUriEntry[],
  index: number,
  pastedText: string
): RedirectUriEntry[] {
  const lines = pastedText
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean);
  if (lines.length <= 1) {
    return entries.map((item, idx) => (idx === index ? { ...item, uri: pastedText } : item));
  }
  const next = [...entries];
  const currentRemark = next[index]?.remark ?? '';
  const inserted: RedirectUriEntry[] = lines.map((line, i) => ({
    uri: line,
    remark: i === 0 ? currentRemark : '',
  }));
  next.splice(index, 1, ...inserted);
  return next;
}
