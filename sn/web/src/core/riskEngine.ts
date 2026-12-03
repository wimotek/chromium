import { verifyCodeChecksum } from './crypto';
import type { RiskAlert, SerialCodeRecord, VerifyOutcome } from './types';

export interface RateLimitDecision {
  allowed: boolean;
  remaining: number;
  countInWindow: number;
  resetAtMs: number;
}

/**
 * Sliding-window IP rate limiter (default: 30 requests per 60 seconds).
 */
export class SlidingWindowRateLimiter {
  private readonly hits = new Map<string, number[]>();

  check(
    ip: string,
    maxRequests: number = 30,
    windowSeconds: number = 60,
    nowMs: number = Date.now()
  ): RateLimitDecision {
    const windowMs = windowSeconds * 1000;
    const cutoff = nowMs - windowMs;
    const existing = (this.hits.get(ip) ?? []).filter((ts) => ts > cutoff);

    if (existing.length >= maxRequests) {
      this.hits.set(ip, existing);
      const oldest = existing[0] ?? nowMs;
      return {
        allowed: false,
        remaining: 0,
        countInWindow: existing.length,
        resetAtMs: oldest + windowMs,
      };
    }

    existing.push(nowMs);
    this.hits.set(ip, existing);
    return {
      allowed: true,
      remaining: Math.max(0, maxRequests - existing.length),
      countInWindow: existing.length,
      resetAtMs: (existing[0] ?? nowMs) + windowMs,
    };
  }

  reset(ip?: string): void {
    if (ip) {
      this.hits.delete(ip);
    } else {
      this.hits.clear();
    }
  }

  getActiveIpStats(windowSeconds: number = 60, nowMs: number = Date.now()): Array<{ ip: string; count: number }> {
    const cutoff = nowMs - windowSeconds * 1000;
    const out: Array<{ ip: string; count: number }> = [];
    for (const [ip, timestamps] of this.hits.entries()) {
      const active = timestamps.filter((t) => t > cutoff);
      if (active.length > 0) {
        out.push({ ip, count: active.length });
      }
    }
    return out.sort((a, b) => b.count - a.count);
  }
}

export interface VerificationEvaluationInput {
  rawCode: string;
  record: SerialCodeRecord | undefined;
  secretKey: string;
  ip: string;
  regionLabel: string;
  deviceHash: string;
  rateLimited: boolean;
  regionThreshold: number;
  deviceThreshold: number;
  nowIso: string;
}

export interface VerificationEvaluationResult {
  outcome: VerifyOutcome;
  validChecksum: boolean;
  formattedCode: string;
  updatedRecord?: SerialCodeRecord;
  newRiskAlerts: Array<Omit<RiskAlert, 'id'>>;
  riskReasons: string[];
}

/**
 * Pure 6-state scan verification & risk anomaly evaluation engine.
 * Distinguishes:
 *   FIRST_GENUINE | REPEAT_SCAN | UNACTIVATED | FORGED | REVOKED | RATE_LIMITED
 * Triggers High-Risk Alerts automatically when:
 *   - Distinct GeoIP regions >= regionThreshold (default 2)
 *   - Distinct devices >= deviceThreshold (default 4)
 *   - Rate limit exceeded
 */
export function evaluateVerification(input: VerificationEvaluationInput): VerificationEvaluationResult {
  const check = verifyCodeChecksum(input.rawCode, input.secretKey);
  const alerts: Array<Omit<RiskAlert, 'id'>> = [];
  const riskReasons: string[] = [];

  // 1. Rate Limit Gate (30 req / 60s per IP)
  if (input.rateLimited) {
    alerts.push({
      code: check.formatted,
      productName: input.record?.productName ?? 'Unknown',
      batchNo: input.record?.batchNo ?? '-',
      reason: 'RATE_LIMIT_BURST',
      severity: 'high',
      status: 'open',
      regionCount: input.record?.distinctRegions.length ?? 0,
      deviceCount: input.record?.distinctDevices.length ?? 0,
      regions: input.record?.distinctRegions ?? [input.regionLabel],
      detail: `IP ${input.ip} exceeded sliding-window rate limit`,
      createdAt: input.nowIso,
    });
    return {
      outcome: 'RATE_LIMITED',
      validChecksum: check.valid,
      formattedCode: check.formatted,
      newRiskAlerts: alerts,
      riskReasons: ['RATE_LIMIT_BURST'],
    };
  }

  // 2. Mathematical Check-Digit Interception (O(1) anti-forgery)
  if (!check.valid || !input.record) {
    return {
      outcome: 'FORGED',
      validChecksum: check.valid,
      formattedCode: check.formatted,
      newRiskAlerts: alerts,
      riskReasons: ['FORGED_CODE'],
    };
  }

  // 3. Revoked Code
  if (input.record.status === 'revoked') {
    return {
      outcome: 'REVOKED',
      validChecksum: true,
      formattedCode: input.record.code,
      newRiskAlerts: alerts,
      riskReasons: ['REVOKED_CODE'],
    };
  }

  // 4. Unactivated Code
  if (input.record.status === 'unactivated') {
    return {
      outcome: 'UNACTIVATED',
      validChecksum: true,
      formattedCode: input.record.code,
      newRiskAlerts: alerts,
      riskReasons: ['UNACTIVATED_CODE'],
    };
  }

  // 5. Genuine Active Code -> Distinguish FIRST_GENUINE vs REPEAT_SCAN
  const isFirst = input.record.scanCount === 0;
  const outcome: VerifyOutcome = isFirst ? 'FIRST_GENUINE' : 'REPEAT_SCAN';

  const nextRegions = input.record.distinctRegions.includes(input.regionLabel)
    ? [...input.record.distinctRegions]
    : [...input.record.distinctRegions, input.regionLabel];

  const nextDevices = input.record.distinctDevices.includes(input.deviceHash)
    ? [...input.record.distinctDevices]
    : [...input.record.distinctDevices, input.deviceHash];

  let riskFlagged = input.record.riskFlagged;

  if (nextRegions.length >= input.regionThreshold) {
    riskFlagged = true;
    riskReasons.push('MULTI_REGION');
    if (nextRegions.length > input.record.distinctRegions.length || !input.record.riskFlagged) {
      alerts.push({
        code: input.record.code,
        productName: input.record.productName,
        batchNo: input.record.batchNo,
        reason: 'MULTI_REGION',
        severity: 'high',
        status: 'open',
        regionCount: nextRegions.length,
        deviceCount: nextDevices.length,
        regions: nextRegions,
        detail: `Code scanned across ${nextRegions.length} distinct regions (${nextRegions.join(', ')})`,
        createdAt: input.nowIso,
      });
    }
  }

  if (nextDevices.length >= input.deviceThreshold) {
    riskFlagged = true;
    riskReasons.push('MULTI_DEVICE');
    if (nextDevices.length > input.record.distinctDevices.length || !input.record.riskFlagged) {
      alerts.push({
        code: input.record.code,
        productName: input.record.productName,
        batchNo: input.record.batchNo,
        reason: 'MULTI_DEVICE',
        severity: 'high',
        status: 'open',
        regionCount: nextRegions.length,
        deviceCount: nextDevices.length,
        regions: nextRegions,
        detail: `Code scanned by ${nextDevices.length} distinct devices (threshold: ${input.deviceThreshold})`,
        createdAt: input.nowIso,
      });
    }
  }

  const updatedRecord: SerialCodeRecord = {
    ...input.record,
    scanCount: input.record.scanCount + 1,
    firstScanAt: isFirst ? input.nowIso : input.record.firstScanAt,
    firstScanRegion: isFirst ? input.regionLabel : input.record.firstScanRegion,
    lastScanAt: input.nowIso,
    lastScanRegion: input.regionLabel,
    distinctRegions: nextRegions,
    distinctDevices: nextDevices,
    riskFlagged,
  };

  return {
    outcome,
    validChecksum: true,
    formattedCode: input.record.code,
    updatedRecord,
    newRiskAlerts: alerts,
    riskReasons,
  };
}
