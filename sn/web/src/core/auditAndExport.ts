import type { AuditLogEntry, SerialCodeRecord } from './types';

/**
 * Rolling storage pruning for audit logs:
 * Keeps only entries newer than maxDays AND caps total entries at maxRows (newest first).
 */
export function pruneAuditLogsRolling(
  logs: AuditLogEntry[],
  maxRows: number,
  maxDays: number,
  nowMs: number = Date.now()
): { kept: AuditLogEntry[]; prunedCount: number } {
  const safeMaxRows = Math.max(10, maxRows);
  const cutoffMs = nowMs - Math.max(1, maxDays) * 86_400_000;

  const sorted = [...logs].sort((a, b) => Date.parse(b.createdAt) - Date.parse(a.createdAt));
  const withinAge = sorted.filter((item) => {
    const ts = Date.parse(item.createdAt);
    return Number.isNaN(ts) || ts >= cutoffMs;
  });

  const kept = withinAge.slice(0, safeMaxRows);
  return {
    kept,
    prunedCount: Math.max(0, logs.length - kept.length),
  };
}

/**
 * CSV cell escaping with spreadsheet formula injection neutralization (=, +, -, @).
 */
export function escapeCsvCell(value: unknown): string {
  let str = value === null || value === undefined ? '' : String(value);
  if (/^[=+\-@]/.test(str)) {
    str = `'${str}`;
  }
  if (/[",\r\n]/.test(str)) {
    return `"${str.replace(/"/g, '""')}"`;
  }
  return str;
}

export interface CodeExportFilter {
  selectedCodes?: string[];
  status?: string;
  batchNo?: string;
  riskOnly?: boolean;
  query?: string;
}

export function filterCodesForExport(
  codes: SerialCodeRecord[],
  filter: CodeExportFilter
): SerialCodeRecord[] {
  const selectedSet =
    filter.selectedCodes && filter.selectedCodes.length > 0
      ? new Set(filter.selectedCodes)
      : null;
  const q = (filter.query ?? '').trim().toLowerCase();

  return codes.filter((item) => {
    if (selectedSet && !selectedSet.has(item.code)) return false;
    if (filter.status && filter.status !== 'all' && item.status !== filter.status) return false;
    if (filter.batchNo && filter.batchNo !== 'all' && item.batchNo !== filter.batchNo) return false;
    if (filter.riskOnly && !item.riskFlagged) return false;
    if (q) {
      const hay = `${item.code} ${item.productName} ${item.batchNo} ${item.gtin} ${item.brand}`.toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });
}

export function serializeCodesToCsv(codes: SerialCodeRecord[]): string {
  const headers = [
    'code',
    'gtin',
    'batch_no',
    'product_name',
    'brand',
    'status',
    'scan_count',
    'first_scan_at',
    'first_scan_region',
    'distinct_regions',
    'distinct_devices',
    'risk_flagged',
    'created_at',
  ];
  const lines = [headers.join(',')];
  for (const c of codes) {
    lines.push(
      [
        c.code,
        c.gtin,
        c.batchNo,
        c.productName,
        c.brand,
        c.status,
        c.scanCount,
        c.firstScanAt ?? '',
        c.firstScanRegion ?? '',
        c.distinctRegions.join('|'),
        c.distinctDevices.length,
        c.riskFlagged ? 'true' : 'false',
        c.createdAt,
      ]
        .map(escapeCsvCell)
        .join(',')
    );
  }
  return lines.join('\n');
}

export const IMPORT_TEMPLATES: Record<'batches' | 'codes_activate' | 'epcis_events', { filename: string; content: string }> = {
  batches: {
    filename: 'sn_batch_import_template.csv',
    content: [
      'gtin,sku,product_name,brand,batch_no,origin,mfg_date,exp_date,quantity,auto_activate',
      '06971234567892,SN-PRO-01,Alpine Reserve Single Malt 750ml,Kestrel Spirits,B202612-01,Hangzhou CN,2026-11-20,2031-11-20,50,true',
      '06971234567908,SN-MED-02,Precision Glucose Sensor Pack,NovaMed Bio,B202612-02,Suzhou CN,2026-11-28,2028-11-28,30,false',
    ].join('\n'),
  },
  codes_activate: {
    filename: 'sn_code_status_template.csv',
    content: [
      'code,action,parent_box_code,reason',
      'SN-XXXX-XXXX-XXXX-CC,activate,BOX-202612-001,Warehouse outbound scan',
      'SN-YYYY-YYYY-YYYY-DD,revoke,,Damaged packaging recall',
    ].join('\n'),
  },
  epcis_events: {
    filename: 'sn_epcis_events_template.csv',
    content: [
      'code,event_type,biz_step,disposition,read_point,biz_location,note',
      'SN-XXXX-XXXX-XXXX-CC,ObjectEvent,shipping,in_transit,urn:epc:id:sgln:0697123.00001.0,Shanghai Logistics Hub,Dispatched to regional distributor',
    ].join('\n'),
  },
};

export interface ParsedBatchRow {
  gtin: string;
  sku: string;
  productName: string;
  brand: string;
  batchNo: string;
  origin: string;
  mfgDate: string;
  expDate: string;
  quantity: number;
  autoActivate: boolean;
}

export function parseBatchImportCsv(csvText: string): { rows: ParsedBatchRow[]; errors: string[] } {
  const lines = csvText
    .replace(/\r\n/g, '\n')
    .split('\n')
    .map((l) => l.trim())
    .filter((l) => l.length > 0);

  if (lines.length < 2) {
    return { rows: [], errors: ['CSV must include a header row and at least one data row'] };
  }

  const headers = parseCsvLine(lines[0]).map((h) => h.trim().toLowerCase());
  const required = ['gtin', 'product_name', 'batch_no', 'quantity'];
  for (const req of required) {
    if (!headers.includes(req)) {
      return { rows: [], errors: [`Missing required CSV column: ${req}`] };
    }
  }

  const rows: ParsedBatchRow[] = [];
  const errors: string[] = [];

  for (let i = 1; i < lines.length; i++) {
    const cols = parseCsvLine(lines[i]);
    const map: Record<string, string> = {};
    headers.forEach((h, idx) => {
      map[h] = (cols[idx] ?? '').trim();
    });

    const gtin = map.gtin.replace(/\D/g, '');
    const qty = Number.parseInt(map.quantity, 10);
    if (gtin.length < 8 || gtin.length > 14) {
      errors.push(`Row ${i + 1}: Invalid GTIN "${map.gtin}"`);
      continue;
    }
    if (!map.product_name || !map.batch_no) {
      errors.push(`Row ${i + 1}: Missing product_name or batch_no`);
      continue;
    }
    if (!Number.isFinite(qty) || qty < 1 || qty > 1000) {
      errors.push(`Row ${i + 1}: Quantity must be between 1 and 1000`);
      continue;
    }

    rows.push({
      gtin: gtin.padStart(14, '0'),
      sku: map.sku || `SKU-${map.batch_no}`,
      productName: map.product_name,
      brand: map.brand || 'SN Verified',
      batchNo: map.batch_no,
      origin: map.origin || 'CN',
      mfgDate: map.mfg_date || new Date().toISOString().slice(0, 10),
      expDate: map.exp_date || '2029-12-31',
      quantity: qty,
      autoActivate: map.auto_activate?.toLowerCase() === 'true' || map.auto_activate === '1',
    });
  }

  return { rows, errors };
}

function parseCsvLine(line: string): string[] {
  const result: string[] = [];
  let current = '';
  let inQuotes = false;

  for (let i = 0; i < line.length; i++) {
    const ch = line[i];
    if (inQuotes) {
      if (ch === '"' && line[i + 1] === '"') {
        current += '"';
        i++;
      } else if (ch === '"') {
        inQuotes = false;
      } else {
        current += ch;
      }
    } else if (ch === '"') {
      inQuotes = true;
    } else if (ch === ',') {
      result.push(current);
      current = '';
    } else {
      current += ch;
    }
  }
  result.push(current);
  return result;
}
