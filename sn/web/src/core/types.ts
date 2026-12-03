export type Language = 'zh-CN' | 'en-US' | 'ja-JP';
export type ThemeMode = 'light' | 'dark';

export type RoleName = 'super_admin' | 'operator' | 'auditor' | 'viewer';

export type Permission =
  | 'dashboard:read'
  | 'codes:read'
  | 'codes:generate'
  | 'codes:manage'
  | 'codes:export'
  | 'codes:import'
  | 'risk:read'
  | 'risk:manage'
  | 'users:read'
  | 'users:manage'
  | 'audit:read'
  | 'tasks:manage'
  | 'integrations:manage'
  | 'settings:write';

export const ROLE_PERMISSIONS: Record<RoleName, Permission[]> = {
  super_admin: [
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
  ],
  operator: [
    'dashboard:read',
    'codes:read',
    'codes:generate',
    'codes:manage',
    'codes:export',
    'codes:import',
    'risk:read',
    'risk:manage',
    'audit:read',
  ],
  auditor: [
    'dashboard:read',
    'codes:read',
    'codes:export',
    'risk:read',
    'users:read',
    'audit:read',
  ],
  viewer: ['dashboard:read', 'codes:read', 'risk:read'],
};

export type CodeStatus = 'unactivated' | 'active' | 'revoked';

export type VerifyOutcome =
  | 'FIRST_GENUINE'
  | 'REPEAT_SCAN'
  | 'UNACTIVATED'
  | 'FORGED'
  | 'REVOKED'
  | 'RATE_LIMITED';

export type EpcisBizStep =
  | 'commissioning'
  | 'packing'
  | 'shipping'
  | 'receiving'
  | 'retail_selling'
  | 'inspecting'
  | 'decommissioning';

export type EpcisDisposition =
  | 'active'
  | 'in_transit'
  | 'in_progress'
  | 'sellable_accessible'
  | 'recalled'
  | 'destroyed';

export interface EpcisEvent {
  id: string;
  eventType: 'ObjectEvent' | 'AggregationEvent' | 'TransactionEvent';
  code: string;
  gtin: string;
  batchNo: string;
  bizStep: EpcisBizStep;
  disposition: EpcisDisposition;
  readPoint: string;
  bizLocation: string;
  actor: string;
  eventTime: string;
  note?: string;
}

export interface ProductBatch {
  id: string;
  gtin: string;
  sku: string;
  productName: string;
  brand: string;
  batchNo: string;
  origin: string;
  mfgDate: string;
  expDate: string;
  totalCodes: number;
  activatedCount: number;
  createdAt: string;
}

export interface SerialCodeRecord {
  code: string;
  serial: string;
  gtin: string;
  batchId: string;
  batchNo: string;
  productName: string;
  brand: string;
  status: CodeStatus;
  scanCount: number;
  firstScanAt: string | null;
  firstScanRegion: string | null;
  lastScanAt: string | null;
  lastScanRegion: string | null;
  distinctRegions: string[];
  distinctDevices: string[];
  riskFlagged: boolean;
  createdAt: string;
  activatedAt: string | null;
  revokedAt: string | null;
  revokeReason?: string;
  parentBoxCode?: string;
}

export interface ScanLogRecord {
  id: string;
  code: string;
  outcome: VerifyOutcome;
  ip: string;
  country: string;
  region: string;
  city: string;
  deviceHash: string;
  userAgent: string;
  latencyMs: number;
  scannedAt: string;
}

export type RiskSeverity = 'high' | 'medium' | 'low';
export type RiskStatus = 'open' | 'acknowledged' | 'resolved';

export interface RiskAlert {
  id: string;
  code: string;
  productName: string;
  batchNo: string;
  reason: 'MULTI_REGION' | 'MULTI_DEVICE' | 'RATE_LIMIT_BURST' | 'FORGED_PROBE';
  severity: RiskSeverity;
  status: RiskStatus;
  regionCount: number;
  deviceCount: number;
  regions: string[];
  detail: string;
  createdAt: string;
  resolvedAt?: string;
  resolvedBy?: string;
}

export interface UserAccount {
  id: string;
  username: string;
  email: string;
  displayName: string;
  role: RoleName;
  permissions: Permission[];
  status: 'active' | 'locked';
  provider: 'local' | 'wimotek_oauth';
  createdAt: string;
  lastLoginAt: string | null;
}

export interface AuditLogEntry {
  id: string;
  actor: string;
  actorRole: string;
  action: string;
  target: string;
  result: 'success' | 'denied' | 'error';
  ip: string;
  detail: string;
  createdAt: string;
}

export interface ScheduledTask {
  id: string;
  name: string;
  key: 'db_backup' | 'audit_rolling_prune' | 'risk_digest' | 'expired_batch_sweep';
  cronExpr: string;
  enabled: boolean;
  retentionDays: number;
  lastRunAt: string | null;
  lastStatus: 'idle' | 'success' | 'failed';
  lastMessage: string;
  nextRunAt: string;
  runCount: number;
}

export interface BackupRecord {
  id: string;
  filename: string;
  dbDriver: 'sqlite3' | 'mysql';
  sizeBytes: number;
  createdAt: string;
  status: 'completed' | 'pruned';
}

export interface WebhookConfig {
  id: string;
  name: string;
  url: string;
  secretHint: string;
  events: string[];
  enabled: boolean;
  lastTriggeredAt: string | null;
  lastStatusCode: number | null;
  failureCount: number;
}

export interface ApiKeyRecord {
  id: string;
  name: string;
  prefix: string;
  scopes: string[];
  enabled: boolean;
  createdAt: string;
  lastUsedAt: string | null;
  usageCount: number;
}

export interface OAuthSettings {
  wimotekEnabled: boolean;
  issuerUrl: string;
  clientId: string;
  hasClientSecret: boolean;
  redirectUri: string;
  scopes: string;
  autoProvisionRole: RoleName;
}

export interface SystemSettings {
  initialized: boolean;
  siteName: string;
  issuerUrl: string;
  dbDriver: 'sqlite3' | 'mysql';
  dbHost?: string;
  dbPort?: number;
  dbName?: string;
  dbSqlitePath: string;
  dbBackupRetentionDays: number;
  cacheMode: 'redis' | 'sql_cache';
  redisUrl?: string;
  redisFallbackActive: boolean;
  allowRegistration: boolean;
  auditMaxRows: number;
  auditMaxDays: number;
  rateLimitMaxReq: number;
  rateLimitWindowSec: number;
  riskRegionThreshold: number;
  riskDeviceThreshold: number;
  oauth: OAuthSettings;
}

export interface VerifyResponse {
  outcome: VerifyOutcome;
  code: string;
  validChecksum: boolean;
  product?: {
    name: string;
    brand: string;
    gtin: string;
    batchNo: string;
    origin?: string;
    mfgDate?: string;
    expDate?: string;
  };
  gs1DigitalLink?: string;
  scanCount: number;
  firstScanAt: string | null;
  firstScanRegion: string | null;
  currentRegion: string;
  riskFlagged: boolean;
  riskReasons: string[];
  epcisEvents: EpcisEvent[];
  rateLimitRemaining: number;
  verifiedAt: string;
}

export type ToastType = 'success' | 'error' | 'warning' | 'info';

export interface ToastItem {
  id: string;
  type: ToastType;
  message: string;
  count: number;
  durationMs: number;
  createdAt: number;
}
