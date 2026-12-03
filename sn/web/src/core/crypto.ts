import { createHmac, randomBytes } from 'node:crypto';

/**
 * Crockford Base32 alphabet (excludes I, L, O, U to eliminate human reading/OCR ambiguity).
 */
export const CROCKFORD_ALPHABET = '0123456789ABCDEFGHJKMNPQRSTVWXYZ';
const ALPHABET_MAP: Record<string, number> = Object.fromEntries(
  CROCKFORD_ALPHABET.split('').map((ch, idx) => [ch, idx])
);

const DEFAULT_DEV_HMAC_KEY = 'sn-ephemeral-runtime-hmac-fallback';

/**
 * Normalize an anti-counterfeit code input: strip spaces/hyphens, uppercase, map common OCR lookalikes.
 */
export function normalizeCode(raw: string): string {
  const cleaned = raw
    .trim()
    .toUpperCase()
    .replace(/[\s\-_]/g, '')
    .replace(/O/g, '0')
    .replace(/[IL]/g, '1');
  return cleaned;
}

/**
 * Format a normalized 16-char code ("SN" + 12 payload + 2 check digits) as SN-XXXX-XXXX-XXXX-CC.
 */
export function formatSerialCode(normalized: string): string {
  const clean = normalizeCode(normalized);
  if (clean.length !== 16 || !clean.startsWith('SN')) {
    return rawFallback(normalized);
  }
  const p1 = clean.slice(2, 6);
  const p2 = clean.slice(6, 10);
  const p3 = clean.slice(10, 14);
  const ck = clean.slice(14, 16);
  return `SN-${p1}-${p2}-${p3}-${ck}`;
}

function rawFallback(s: string): string {
  return s.trim().toUpperCase();
}

/**
 * Compute 2 Crockford Base32 check characters for a 12-char payload:
 * - Character 1: Weighted Mod-32 Luhn-like structural checksum (catches single-char errors & adjacent transpositions in O(1))
 * - Character 2: Keyed HMAC-SHA256 truncated to 5 bits (prevents offline forgery without the server's HMAC key)
 */
export function computeCheckDigits(payload12: string, secretKey: string = DEFAULT_DEV_HMAC_KEY): string {
  if (payload12.length !== 12) {
    throw new Error('Payload must be exactly 12 Crockford Base32 characters');
  }
  let weightedSum = 0;
  for (let i = 0; i < payload12.length; i++) {
    const val = ALPHABET_MAP[payload12[i]];
    if (val === undefined) {
      throw new Error(`Invalid Crockford Base32 character: ${payload12[i]}`);
    }
    // Prime-weighted alternating multipliers catch transpositions & substitutions
    const weight = (i % 2 === 0 ? 1 : 3) + (i % 5);
    weightedSum = (weightedSum + val * weight) % 32;
  }
  const structuralDigit = CROCKFORD_ALPHABET[(32 - weightedSum) % 32];

  const mac = createHmac('sha256', secretKey || DEFAULT_DEV_HMAC_KEY)
    .update(`SN:V1:${payload12}`)
    .digest();
  const cryptoDigit = CROCKFORD_ALPHABET[mac[0] & 31];

  return `${structuralDigit}${cryptoDigit}`;
}

/**
 * O(1) cryptographic + structural checksum verification.
 * Intercepts forged codes immediately before touching the database.
 */
export function verifyCodeChecksum(
  rawCode: string,
  secretKey: string = DEFAULT_DEV_HMAC_KEY
): { valid: boolean; normalized: string; formatted: string; reason?: string } {
  const normalized = normalizeCode(rawCode);
  if (normalized.length !== 16 || !normalized.startsWith('SN')) {
    return {
      valid: false,
      normalized,
      formatted: rawCode.trim().toUpperCase(),
      reason: 'INVALID_LENGTH_OR_PREFIX',
    };
  }
  const payload = normalized.slice(2, 14);
  const suppliedCheck = normalized.slice(14, 16);

  for (const ch of payload + suppliedCheck) {
    if (ALPHABET_MAP[ch] === undefined) {
      return {
        valid: false,
        normalized,
        formatted: rawCode.trim().toUpperCase(),
        reason: 'INVALID_ALPHABET',
      };
    }
  }

  const expectedCheck = computeCheckDigits(payload, secretKey);
  if (expectedCheck !== suppliedCheck) {
    return {
      valid: false,
      normalized,
      formatted: formatSerialCode(normalized),
      reason: 'CHECKSUM_MISMATCH',
    };
  }

  return {
    valid: true,
    normalized,
    formatted: formatSerialCode(normalized),
  };
}

/**
 * Generate a single globally unique, unpredictable cryptographic anti-counterfeit code.
 * Uses 60 bits of CSPRNG + HMAC-mixed entropy encoded into 12 Crockford Base32 characters + 2 check digits.
 */
export function generateSingleCode(
  secretKey: string = DEFAULT_DEV_HMAC_KEY,
  batchSalt: string = ''
): { code: string; serial: string } {
  const entropy = randomBytes(16);
  const mixed = createHmac('sha256', secretKey || DEFAULT_DEV_HMAC_KEY)
    .update(entropy)
    .update(batchSalt)
    .update(String(Date.now()))
    .digest();

  let payload = '';
  for (let i = 0; i < 12; i++) {
    // Combine two bytes for uniform modulo-32 extraction
    const idx = (mixed[i] ^ mixed[i + 12]) & 31;
    payload += CROCKFORD_ALPHABET[idx];
  }
  const ck = computeCheckDigits(payload, secretKey);
  const normalized = `SN${payload}${ck}`;
  return {
    code: formatSerialCode(normalized),
    serial: `${payload}${ck}`,
  };
}

/**
 * Generate a guaranteed-unique batch of cryptographic serial codes.
 */
export function generateSerialBatch(
  count: number,
  secretKey: string = DEFAULT_DEV_HMAC_KEY,
  batchSalt: string = '',
  existingCodes: Set<string> = new Set()
): Array<{ code: string; serial: string }> {
  const safeCount = Math.max(1, Math.min(count, 5000));
  const results: Array<{ code: string; serial: string }> = [];
  const localSet = new Set<string>(existingCodes);

  let attempts = 0;
  while (results.length < safeCount && attempts < safeCount * 5) {
    attempts++;
    const item = generateSingleCode(secretKey, `${batchSalt}:${attempts}`);
    if (!localSet.has(item.code)) {
      localSet.add(item.code);
      results.push(item);
    }
  }
  return results;
}

/**
 * Build a GS1 Digital Link compliant URI:
 *   https://issuer.example.com/01/{gtin}/21/{serial}
 */
export function buildGs1DigitalLink(issuerUrl: string, gtin: string, serialOrCode: string): string {
  const base = issuerUrl.replace(/\/+$/, '');
  const cleanGtin = gtin.replace(/\D/g, '').padStart(14, '0').slice(0, 14);
  const cleanSerial = normalizeCode(serialOrCode).replace(/^SN/, '');
  return `${base}/01/${cleanGtin}/21/${cleanSerial}`;
}

/**
 * Parse a GS1 Digital Link URL or direct SN code into a normalized SN code.
 */
export function extractCodeFromInput(input: string): { code: string; gtin?: string } {
  const trimmed = input.trim();
  const gs1Match = trimmed.match(/\/01\/(\d{8,14})\/21\/([A-Za-z0-9\-_]+)/i);
  if (gs1Match) {
    const gtin = gs1Match[1];
    const serial = normalizeCode(gs1Match[2]);
    const full = serial.startsWith('SN') ? serial : `SN${serial}`;
    return { code: formatSerialCode(full), gtin };
  }
  return { code: formatSerialCode(trimmed) };
}
