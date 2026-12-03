import React, { useCallback, useEffect, useState } from 'react';
import {
  CheckCircle2,
  Download,
  FileSpreadsheet,
  Plus,
  QrCode,
  ShieldAlert,
  Upload,
  X,
  XCircle,
} from 'lucide-react';
import type {
  EpcisBizStep,
  EpcisDisposition,
  EpcisEvent,
  Language,
  ProductBatch,
  ScanLogRecord,
  SerialCodeRecord,
} from '../core/types';
import { useT } from '../i18n/translations';
import { apiFetch, downloadBlob } from '../lib/api';
import { useToast } from './ToastProvider';

interface CodeDetailResponse {
  record: SerialCodeRecord;
  gs1DigitalLink: string;
  qrDataUrl: string;
  epcisEvents: EpcisEvent[];
  scanLogs: ScanLogRecord[];
}

export function CodesView({ lang }: { lang: Language }) {
  const t = useT(lang);
  const toast = useToast();

  const [codes, setCodes] = useState<SerialCodeRecord[]>([]);
  const [batches, setBatches] = useState<ProductBatch[]>([]);
  const [loading, setLoading] = useState(true);

  // Filters & Selection
  const [query, setQuery] = useState('');
  const [statusFilter, setStatusFilter] = useState('all');
  const [batchFilter, setBatchFilter] = useState('all');
  const [riskOnly, setRiskOnly] = useState(false);
  const [selected, setSelected] = useState<Set<string>>(new Set());

  // Expandable panels (normal card forms obey .ergo-input!)
  const [activePanel, setActivePanel] = useState<'none' | 'generate' | 'import'>('none');

  // Generate Batch Form
  const [productName, setProductName] = useState('Kestrel Reserve Edition 500ml');
  const [brand, setBrand] = useState('Kestrel Spirits');
  const [gtin, setGtin] = useState('06971234567892');
  const [batchNo, setBatchNo] = useState(`B202612-${Math.floor(10 + Math.random() * 89)}`);
  const [origin, setOrigin] = useState('Hangzhou, CN');
  const [quantity, setQuantity] = useState('15');
  const [autoActivate, setAutoActivate] = useState(true);
  const [genError, setGenError] = useState<string | null>(null);
  const [generating, setGenerating] = useState(false);

  // Import CSV State
  const [csvText, setCsvText] = useState('');
  const [importing, setImporting] = useState(false);
  const [importError, setImportError] = useState<string | null>(null);

  // Detail Modal (centered dialog: full-width inputs allowed)
  const [detail, setDetail] = useState<CodeDetailResponse | null>(null);
  const [epcisStep, setEpcisStep] = useState<EpcisBizStep>('receiving');
  const [epcisDisp, setEpcisDisp] = useState<EpcisDisposition>('sellable_accessible');
  const [epcisLoc, setEpcisLoc] = useState('Shanghai Flagship Store');
  const [epcisNote, setEpcisNote] = useState('');

  const loadCodes = useCallback(async () => {
    setLoading(true);
    try {
      const params = new URLSearchParams();
      if (statusFilter !== 'all') params.set('status', statusFilter);
      if (batchFilter !== 'all') params.set('batchNo', batchFilter);
      if (riskOnly) params.set('riskOnly', 'true');
      if (query.trim()) params.set('q', query.trim());

      const res = await apiFetch<{ batches: ProductBatch[]; codes: SerialCodeRecord[] }>(
        `/api/codes?${params.toString()}`
      );
      setCodes(res.codes);
      setBatches(res.batches);
    } catch (err: any) {
      toast.error(err.message || 'Failed to load codes');
    } finally {
      setLoading(false);
    }
  }, [statusFilter, batchFilter, riskOnly, query, toast]);

  useEffect(() => {
    void loadCodes();
  }, [loadCodes]);

  const toggleSelect = (code: string) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(code)) next.delete(code);
      else next.add(code);
      return next;
    });
  };

  const toggleSelectAll = () => {
    if (selected.size === codes.length && codes.length > 0) {
      setSelected(new Set());
    } else {
      setSelected(new Set(codes.map((c) => c.code)));
    }
  };

  const handleGenerate = async (e: React.FormEvent) => {
    e.preventDefault();
    setGenError(null);
    setGenerating(true);
    try {
      const res = await apiFetch<{ count: number; batchNo: string }>('/api/codes/generate', {
        method: 'POST',
        body: {
          productName,
          brand,
          gtin,
          batchNo,
          origin,
          quantity: Number(quantity),
          autoActivate,
        },
      });
      toast.success(
        lang === 'zh-CN'
          ? `已成功生成 ${res.count} 枚加密防伪码（批次 ${res.batchNo}）`
          : `Generated ${res.count} cryptographic codes (Batch ${res.batchNo})`
      );
      setBatchNo(`B202612-${Math.floor(10 + Math.random() * 89)}`);
      setActivePanel('none');
      await loadCodes();
    } catch (err: any) {
      setGenError(err.message || 'Generation failed');
    } finally {
      setGenerating(false);
    }
  };

  const handleBatchStatus = async (action: 'activate' | 'revoke') => {
    if (selected.size === 0) {
      toast.warning(lang === 'zh-CN' ? '请先勾选需要操作的防伪码' : 'Select at least one code first');
      return;
    }
    try {
      const res = await apiFetch<{ updated: number }>('/api/codes/batch-status', {
        method: 'PATCH',
        body: {
          codes: Array.from(selected),
          action,
          reason: action === 'revoke' ? 'Batch revoked via console' : undefined,
        },
      });
      toast.success(
        lang === 'zh-CN'
          ? `已${action === 'activate' ? '激活' : '作废'} ${res.updated} 枚防伪码`
          : `${action === 'activate' ? 'Activated' : 'Revoked'} ${res.updated} codes`
      );
      setSelected(new Set());
      await loadCodes();
    } catch (err: any) {
      toast.error(err.message);
    }
  };

  const handleExport = async (format: 'csv' | 'json') => {
    try {
      await downloadBlob(`/api/codes/export`, `sn-codes-export.${format}`, {
        method: 'POST',
        body: {
          format,
          selectedCodes: Array.from(selected),
          status: statusFilter,
          batchNo: batchFilter,
          riskOnly,
          query,
        },
      });
      toast.success(
        lang === 'zh-CN'
          ? `已按当前${selected.size > 0 ? '勾选' : '筛选'}条件导出 ${format.toUpperCase()} 文件`
          : `Exported ${format.toUpperCase()} successfully`
      );
    } catch (err: any) {
      toast.error(err.message);
    }
  };

  const handleDownloadTemplate = async (type: 'batches' | 'codes_activate' | 'epcis_events') => {
    try {
      await downloadBlob(`/api/import/template/${type}`, `sn_${type}_template.csv`);
      toast.success(lang === 'zh-CN' ? '导入模板已下载' : 'Import template downloaded');
    } catch (err: any) {
      toast.error(err.message);
    }
  };

  const handleImportSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setImportError(null);
    if (!csvText.trim()) {
      setImportError(lang === 'zh-CN' ? '请先上传 CSV 文件或粘贴模板内容' : 'Upload or paste CSV content');
      return;
    }
    setImporting(true);
    try {
      const res = await apiFetch<{ importedBatches: number; generatedCodes: number }>(
        '/api/import/batches',
        { method: 'POST', body: { csvText } }
      );
      toast.success(
        lang === 'zh-CN'
          ? `导入完成：新增 ${res.importedBatches} 个批次，共 ${res.generatedCodes} 枚防伪码`
          : `Imported ${res.importedBatches} batches (${res.generatedCodes} codes)`
      );
      setCsvText('');
      setActivePanel('none');
      await loadCodes();
    } catch (err: any) {
      setImportError(err.message || 'CSV import failed');
    } finally {
      setImporting(false);
    }
  };

  const openDetail = async (code: string) => {
    try {
      const res = await apiFetch<CodeDetailResponse>(`/api/codes/${encodeURIComponent(code)}/detail`);
      setDetail(res);
    } catch (err: any) {
      toast.error(err.message);
    }
  };

  const handleAppendEpcis = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!detail) return;
    try {
      await apiFetch(`/api/codes/${encodeURIComponent(detail.record.code)}/epcis`, {
        method: 'POST',
        body: {
          eventType: 'ObjectEvent',
          bizStep: epcisStep,
          disposition: epcisDisp,
          bizLocation: epcisLoc,
          note: epcisNote,
        },
      });
      toast.success(lang === 'zh-CN' ? 'OpenEPCIS 溯源事件已写入' : 'EPCIS event recorded');
      setEpcisNote('');
      await openDetail(detail.record.code);
    } catch (err: any) {
      toast.error(err.message);
    }
  };

  return (
    <div className="space-y-6">
      {/* Header & Action Bar */}
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-xl font-bold tracking-tight text-slate-900 dark:text-slate-100">
            {t('navCodes')}
          </h1>
          <p className="mt-0.5 text-sm text-slate-500 dark:text-slate-400">
            {lang === 'zh-CN'
              ? '加密不可推算生码（含防伪校验位）、GS1 Digital Link 二维码、OpenEPCIS 溯源与按条件导入导出'
              : 'Cryptographic unpredictable serial generation, GS1 Digital Link QR codes, EPCIS provenance, and CSV import/export'}
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <button
            type="button"
            onClick={() => setActivePanel(activePanel === 'generate' ? 'none' : 'generate')}
            className="inline-flex items-center gap-1.5 rounded-lg bg-blue-700 px-3.5 py-2 text-xs font-medium text-white transition-colors hover:bg-blue-800 whitespace-nowrap dark:bg-blue-600 dark:hover:bg-blue-500"
          >
            <Plus className="h-3.5 w-3.5" />
            {t('generateBatch')}
          </button>
          <button
            type="button"
            onClick={() => setActivePanel(activePanel === 'import' ? 'none' : 'import')}
            className="inline-flex items-center gap-1.5 rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-xs font-medium text-slate-800 transition-colors hover:bg-slate-50 whitespace-nowrap dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200 dark:hover:bg-slate-800"
          >
            <Upload className="h-3.5 w-3.5" />
            {t('importCsv')}
          </button>
          <button
            type="button"
            onClick={() => void handleExport('csv')}
            className="inline-flex items-center gap-1.5 rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-xs font-medium text-slate-800 transition-colors hover:bg-slate-50 whitespace-nowrap dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200 dark:hover:bg-slate-800"
          >
            <Download className="h-3.5 w-3.5" />
            CSV ({selected.size > 0 ? selected.size : codes.length})
          </button>
          <button
            type="button"
            onClick={() => void handleExport('json')}
            className="inline-flex items-center gap-1.5 rounded-lg border border-slate-300 bg-white px-3 py-2 text-xs font-medium text-slate-700 transition-colors hover:bg-slate-50 whitespace-nowrap dark:border-slate-700 dark:bg-slate-900 dark:text-slate-300 dark:hover:bg-slate-800"
          >
            JSON
          </button>
        </div>
      </div>

      {/* Collapsible Panel: Generate Cryptographic Batch (ergo-input strictly applied) */}
      {activePanel === 'generate' && (
        <form
          onSubmit={handleGenerate}
          className="rounded-xl border border-slate-200 bg-white p-6 dark:border-slate-800 dark:bg-slate-900 space-y-4"
        >
          <div className="flex items-center justify-between border-b border-slate-100 pb-3 dark:border-slate-800">
            <h2 className="text-base font-semibold text-slate-900 dark:text-slate-100">
              {lang === 'zh-CN' ? '新建加密防伪批次（Crockford Base32 + HMAC 校验位）' : 'Generate Cryptographic Serial Batch'}
            </h2>
            <button
              type="button"
              aria-label={t('close')}
              onClick={() => setActivePanel('none')}
              className="rounded p-1 text-slate-400 hover:bg-slate-100 dark:hover:bg-slate-800"
            >
              <X className="h-4 w-4" />
            </button>
          </div>

          {genError && (
            <div className="rounded-lg border border-rose-200 bg-rose-50 px-3.5 py-2 text-xs text-rose-700 dark:border-rose-900 dark:bg-rose-950/40 dark:text-rose-300">
              {genError}
            </div>
          )}

          <div className="space-y-4">
            <div className="space-y-1">
              <label htmlFor="gen-product" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                {lang === 'zh-CN' ? '产品名称' : 'Product Name'}
              </label>
              <input
                id="gen-product"
                type="text"
                required
                value={productName}
                onChange={(e) => setProductName(e.target.value)}
                className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
              />
            </div>

            <div className="space-y-1">
              <label htmlFor="gen-brand" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                {lang === 'zh-CN' ? '品牌名' : 'Brand'}
              </label>
              <input
                id="gen-brand"
                type="text"
                value={brand}
                onChange={(e) => setBrand(e.target.value)}
                className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
              />
            </div>

            <div className="space-y-1">
              <label htmlFor="gen-gtin" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                GS1 GTIN (8-14 digits)
              </label>
              <input
                id="gen-gtin"
                type="text"
                required
                value={gtin}
                onChange={(e) => setGtin(e.target.value)}
                className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 font-mono text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
              />
            </div>

            <div className="space-y-1">
              <label htmlFor="gen-batch" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                {lang === 'zh-CN' ? '生产批次号' : 'Batch Number'}
              </label>
              <input
                id="gen-batch"
                type="text"
                required
                value={batchNo}
                onChange={(e) => setBatchNo(e.target.value)}
                className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 font-mono text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
              />
            </div>

            <div className="space-y-1">
              <label htmlFor="gen-origin" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                {lang === 'zh-CN' ? '产地 / 工厂' : 'Origin / Facility'}
              </label>
              <input
                id="gen-origin"
                type="text"
                value={origin}
                onChange={(e) => setOrigin(e.target.value)}
                className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
              />
            </div>

            <div className="space-y-1">
              <label htmlFor="gen-qty" className="block text-sm font-medium text-slate-700 dark:text-slate-300">
                {lang === 'zh-CN' ? '生码数量 (1-500)' : 'Quantity (1-500)'}
              </label>
              <input
                id="gen-qty"
                type="number"
                min={1}
                max={500}
                required
                value={quantity}
                onChange={(e) => setQuantity(e.target.value)}
                className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 font-mono text-sm text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
              />
            </div>

            <label className="inline-flex items-center gap-2 text-sm text-slate-700 dark:text-slate-300">
              <input
                type="checkbox"
                checked={autoActivate}
                onChange={(e) => setAutoActivate(e.target.checked)}
                className="h-4 w-4 rounded border-slate-300 text-blue-600"
              />
              <span>
                {lang === 'zh-CN'
                  ? '生码后立即激活（取消勾选则处于未激活库存态）'
                  : 'Activate codes immediately upon generation'}
              </span>
            </label>
          </div>

          <div className="flex items-center gap-3 pt-2">
            <button
              type="submit"
              disabled={generating}
              className="rounded-lg bg-blue-700 px-5 py-2 text-sm font-medium text-white hover:bg-blue-800 disabled:opacity-50 dark:bg-blue-600 dark:hover:bg-blue-500"
            >
              {generating ? t('loading') : t('generateBatch')}
            </button>
            <button
              type="button"
              onClick={() => setActivePanel('none')}
              className="rounded-lg border border-slate-300 px-4 py-2 text-sm font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
            >
              {t('cancel')}
            </button>
          </div>
        </form>
      )}

      {/* Collapsible Panel: CSV Import & Templates */}
      {activePanel === 'import' && (
        <form
          onSubmit={handleImportSubmit}
          className="rounded-xl border border-slate-200 bg-white p-6 dark:border-slate-800 dark:bg-slate-900 space-y-4"
        >
          <div className="flex items-center justify-between border-b border-slate-100 pb-3 dark:border-slate-800">
            <h2 className="text-base font-semibold text-slate-900 dark:text-slate-100">
              {lang === 'zh-CN' ? '下载导入模板 & CSV 批量导入' : 'Import Templates & CSV Batch Import'}
            </h2>
            <button
              type="button"
              aria-label={t('close')}
              onClick={() => setActivePanel('none')}
              className="rounded p-1 text-slate-400 hover:bg-slate-100 dark:hover:bg-slate-800"
            >
              <X className="h-4 w-4" />
            </button>
          </div>

          <div className="flex flex-wrap gap-2">
            <button
              type="button"
              onClick={() => void handleDownloadTemplate('batches')}
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-300 bg-slate-50 px-3 py-1.5 text-xs font-medium text-slate-800 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200"
            >
              <FileSpreadsheet className="h-3.5 w-3.5 text-emerald-600" />
              {lang === 'zh-CN' ? '批次生码模板 (.csv)' : 'Batch Template (.csv)'}
            </button>
            <button
              type="button"
              onClick={() => void handleDownloadTemplate('codes_activate')}
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-300 bg-slate-50 px-3 py-1.5 text-xs font-medium text-slate-800 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200"
            >
              <FileSpreadsheet className="h-3.5 w-3.5 text-blue-600" />
              {lang === 'zh-CN' ? '激活/作废模板 (.csv)' : 'Status Template (.csv)'}
            </button>
            <button
              type="button"
              onClick={() => void handleDownloadTemplate('epcis_events')}
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-300 bg-slate-50 px-3 py-1.5 text-xs font-medium text-slate-800 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200"
            >
              <FileSpreadsheet className="h-3.5 w-3.5 text-amber-600" />
              {lang === 'zh-CN' ? 'EPCIS 溯源模板 (.csv)' : 'EPCIS Template (.csv)'}
            </button>
          </div>

          {importError && (
            <div className="rounded-lg border border-rose-200 bg-rose-50 px-3.5 py-2 text-xs text-rose-700 dark:border-rose-900 dark:bg-rose-950/40 dark:text-rose-300">
              {importError}
            </div>
          )}

          <div className="space-y-2">
            <label htmlFor="csv-file-upload" className="block text-xs font-medium text-slate-600 dark:text-slate-400">
              {lang === 'zh-CN' ? '选择本地 CSV 文件或直接粘贴内容：' : 'Choose a CSV file or paste content below:'}
            </label>
            <input
              id="csv-file-upload"
              type="file"
              accept=".csv,text/csv"
              onChange={(e) => {
                const file = e.target.files?.[0];
                if (!file) return;
                const reader = new FileReader();
                reader.onload = () => setCsvText(String(reader.result || ''));
                reader.readAsText(file);
              }}
              className="ergo-input block text-xs text-slate-600 file:mr-3 file:rounded-md file:border-0 file:bg-slate-100 file:px-3 file:py-1.5 file:text-xs file:font-medium file:text-slate-800 dark:text-slate-300 dark:file:bg-slate-800 dark:file:text-slate-200"
            />
            <textarea
              rows={4}
              value={csvText}
              onChange={(e) => setCsvText(e.target.value)}
              placeholder="gtin,sku,product_name,brand,batch_no,origin,mfg_date,exp_date,quantity,auto_activate"
              className="ergo-input block rounded-lg border border-slate-300 bg-white px-3.5 py-2 font-mono text-xs text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
            />
          </div>

          <div className="flex items-center gap-3">
            <button
              type="submit"
              disabled={importing}
              className="rounded-lg bg-blue-700 px-4 py-2 text-xs font-medium text-white hover:bg-blue-800 disabled:opacity-50 dark:bg-blue-600"
            >
              {importing ? t('loading') : t('importCsv')}
            </button>
            <button
              type="button"
              onClick={() =>
                setCsvText(
                  'gtin,sku,product_name,brand,batch_no,origin,mfg_date,exp_date,quantity,auto_activate\n06971234567991,SN-IMP-01,Imported Smart Watch Seal,Chronos Lab,B202612-IMP,Shenzhen CN,2026-12-01,2029-12-01,8,true'
                )
              }
              className="rounded-lg border border-slate-300 px-3 py-2 text-xs font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:text-slate-300"
            >
              {lang === 'zh-CN' ? '填入示例 CSV' : 'Fill Sample CSV'}
            </button>
          </div>
        </form>
      )}

      {/* Filter & Bulk Action Toolbar */}
      <div className="rounded-xl border border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900 overflow-hidden">
        <div className="flex flex-wrap items-center justify-between gap-3 border-b border-slate-200 px-4 py-3 dark:border-slate-800">
          <div className="flex flex-wrap items-center gap-2">
            <input
              type="search"
              aria-label={t('search')}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={lang === 'zh-CN' ? '搜索防伪码 / 产品 / 批次 / GTIN' : 'Search code, product, batch...'}
              className="w-56 rounded-lg border border-slate-300 bg-white px-3 py-1.5 text-xs text-slate-900 focus:border-blue-600 focus:outline-none dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
            />

            <div className="flex items-center rounded-lg bg-slate-100 p-0.5 dark:bg-slate-800">
              {(['all', 'active', 'unactivated', 'revoked'] as const).map((st) => (
                <button
                  key={st}
                  type="button"
                  onClick={() => setStatusFilter(st)}
                  className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors whitespace-nowrap ${
                    statusFilter === st
                      ? 'bg-white text-slate-900 shadow-xs dark:bg-slate-700 dark:text-white'
                      : 'text-slate-600 hover:text-slate-900 dark:text-slate-400'
                  }`}
                >
                  {t(st)}
                </button>
              ))}
            </div>

            <select
              aria-label="Filter by batch"
              value={batchFilter}
              onChange={(e) => setBatchFilter(e.target.value)}
              className="rounded-lg border border-slate-300 bg-white px-2.5 py-1.5 text-xs text-slate-800 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-200"
            >
              <option value="all">{lang === 'zh-CN' ? '全部批次' : 'All Batches'}</option>
              {batches.map((b) => (
                <option key={b.id} value={b.batchNo}>
                  {b.batchNo} ({b.totalCodes})
                </option>
              ))}
            </select>

            <label className="inline-flex items-center gap-1.5 text-xs text-slate-600 dark:text-slate-300">
              <input
                type="checkbox"
                checked={riskOnly}
                onChange={(e) => setRiskOnly(e.target.checked)}
                className="h-3.5 w-3.5 rounded border-slate-300 text-rose-600"
              />
              <span>{lang === 'zh-CN' ? '仅看高危码' : 'Risk Flagged'}</span>
            </label>
          </div>

          {selected.size > 0 && (
            <div className="flex items-center gap-2">
              <span className="font-mono text-xs text-slate-500 tabular-nums">
                {selected.size} {lang === 'zh-CN' ? '项已选' : 'selected'}
              </span>
              <button
                type="button"
                onClick={() => void handleBatchStatus('activate')}
                className="inline-flex items-center gap-1 rounded-md border border-emerald-300 bg-emerald-50 px-2.5 py-1 text-xs font-medium text-emerald-800 hover:bg-emerald-100 dark:border-emerald-900 dark:bg-emerald-950/40 dark:text-emerald-300"
              >
                <CheckCircle2 className="h-3.5 w-3.5" />
                {t('batchActivate')}
              </button>
              <button
                type="button"
                onClick={() => void handleBatchStatus('revoke')}
                className="inline-flex items-center gap-1 rounded-md border border-rose-300 bg-rose-50 px-2.5 py-1 text-xs font-medium text-rose-800 hover:bg-rose-100 dark:border-rose-900 dark:bg-rose-950/40 dark:text-rose-300"
              >
                <XCircle className="h-3.5 w-3.5" />
                {t('batchRevoke')}
              </button>
            </div>
          )}
        </div>

        {/* Data Grid */}
        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead>
              <tr className="border-b border-slate-100 bg-slate-50/70 text-slate-500 dark:border-slate-800 dark:bg-slate-900/60 dark:text-slate-400">
                <th className="w-10 px-4 py-2.5">
                  <input
                    type="checkbox"
                    aria-label="Select all codes"
                    checked={codes.length > 0 && selected.size === codes.length}
                    onChange={toggleSelectAll}
                    className="h-3.5 w-3.5 rounded border-slate-300"
                  />
                </th>
                <th className="px-3 py-2.5 font-medium">{lang === 'zh-CN' ? '加密防伪码' : 'Serial Code'}</th>
                <th className="px-3 py-2.5 font-medium">{lang === 'zh-CN' ? '产品与批次' : 'Product / Batch'}</th>
                <th className="px-3 py-2.5 font-medium">{lang === 'zh-CN' ? '状态' : 'Status'}</th>
                <th className="px-3 py-2.5 font-medium text-right">{lang === 'zh-CN' ? '扫码次数' : 'Scans'}</th>
                <th className="px-3 py-2.5 font-medium">{lang === 'zh-CN' ? '首次扫码地域' : 'First Region'}</th>
                <th className="px-4 py-2.5 font-medium text-right">{lang === 'zh-CN' ? '操作' : 'Action'}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100 dark:divide-slate-800/80">
              {loading ? (
                <tr>
                  <td colSpan={7} className="px-4 py-8 text-center text-slate-500">
                    {t('loading')}
                  </td>
                </tr>
              ) : codes.length === 0 ? (
                <tr>
                  <td colSpan={7} className="px-4 py-8 text-center text-slate-500">
                    {t('noData')}
                  </td>
                </tr>
              ) : (
                codes.map((c) => (
                  <tr key={c.code} className="hover:bg-slate-50/70 dark:hover:bg-slate-800/40">
                    <td className="px-4 py-2.5">
                      <input
                        type="checkbox"
                        aria-label={`Select ${c.code}`}
                        checked={selected.has(c.code)}
                        onChange={() => toggleSelect(c.code)}
                        className="h-3.5 w-3.5 rounded border-slate-300"
                      />
                    </td>
                    <td className="px-3 py-2.5 font-mono font-medium text-slate-900 dark:text-slate-100 whitespace-nowrap">
                      <div className="flex items-center gap-1.5">
                        <span>{c.code}</span>
                        {c.riskFlagged && (
                          <ShieldAlert
                            className="h-3.5 w-3.5 text-rose-600 dark:text-rose-400"
                            aria-label="High Risk"
                          />
                        )}
                      </div>
                    </td>
                    <td className="px-3 py-2.5">
                      <div className="font-medium text-slate-900 dark:text-slate-100">{c.productName}</div>
                      <div className="font-mono text-[11px] text-slate-500 dark:text-slate-400">
                        {c.batchNo} · GTIN {c.gtin}
                      </div>
                    </td>
                    <td className="px-3 py-2.5 whitespace-nowrap">
                      <span
                        className={
                          c.status === 'active'
                            ? 'font-medium text-emerald-700 dark:text-emerald-400'
                            : c.status === 'revoked'
                              ? 'font-medium text-rose-700 dark:text-rose-400'
                              : 'font-medium text-slate-500 dark:text-slate-400'
                        }
                      >
                        {t(c.status)}
                      </span>
                    </td>
                    <td className="px-3 py-2.5 text-right font-mono text-slate-800 dark:text-slate-200 tabular-nums">
                      {c.scanCount}
                    </td>
                    <td className="px-3 py-2.5 text-slate-600 dark:text-slate-300 whitespace-nowrap">
                      {c.firstScanRegion || '-'}
                    </td>
                    <td className="px-4 py-2.5 text-right whitespace-nowrap">
                      <button
                        type="button"
                        onClick={() => void openDetail(c.code)}
                        className="inline-flex items-center gap-1 rounded-md border border-slate-200 bg-white px-2.5 py-1 text-xs font-medium text-slate-700 hover:border-blue-400 hover:text-blue-700 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200"
                      >
                        <QrCode className="h-3.5 w-3.5" />
                        {t('inspectDetail')}
                      </button>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* Centered Modal Dialog: QR Code, GS1 Digital Link & OpenEPCIS 2.0 Timeline */}
      {detail && (
        <div
          role="dialog"
          aria-modal="true"
          aria-label={`Details for ${detail.record.code}`}
          className="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/60 p-4 backdrop-blur-xs"
        >
          <div className="max-h-[90vh] w-full max-w-2xl overflow-y-auto rounded-xl border border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-800 dark:bg-slate-900">
            <div className="flex items-start justify-between gap-4 border-b border-slate-200 pb-4 dark:border-slate-800">
              <div>
                <h2 className="font-mono text-lg font-bold text-slate-900 dark:text-slate-100">
                  {detail.record.code}
                </h2>
                <p className="mt-0.5 text-xs text-slate-500 dark:text-slate-400">
                  {detail.record.productName} · {detail.record.batchNo} · GTIN {detail.record.gtin}
                </p>
              </div>
              <button
                type="button"
                aria-label={t('close')}
                onClick={() => setDetail(null)}
                className="rounded-lg p-1.5 text-slate-400 hover:bg-slate-100 dark:hover:bg-slate-800"
              >
                <X className="h-5 w-5" />
              </button>
            </div>

            <div className="mt-5 grid grid-cols-1 gap-6 sm:grid-cols-12">
              <div className="flex flex-col items-center justify-center rounded-lg border border-slate-200 bg-slate-50 p-4 sm:col-span-5 dark:border-slate-800 dark:bg-slate-950">
                {detail.qrDataUrl ? (
                  <img
                    src={detail.qrDataUrl}
                    alt={`GS1 QR for ${detail.record.code}`}
                    className="h-44 w-44 rounded bg-white p-2"
                  />
                ) : (
                  <QrCode className="h-24 w-24 text-slate-400" />
                )}
                <div className="mt-3 w-full break-all text-center font-mono text-[11px] text-slate-600 dark:text-slate-400">
                  {detail.gs1DigitalLink}
                </div>
                <button
                  type="button"
                  onClick={() => {
                    void navigator.clipboard.writeText(detail.gs1DigitalLink);
                    toast.success(t('copied'));
                  }}
                  className="mt-2.5 rounded-md border border-slate-300 bg-white px-3 py-1 text-xs font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200"
                >
                  {lang === 'zh-CN' ? '复制 GS1 Digital Link' : 'Copy GS1 Link'}
                </button>
              </div>

              <div className="space-y-4 sm:col-span-7">
                <h3 className="text-sm font-semibold text-slate-900 dark:text-slate-100">
                  OpenEPCIS 2.0 Timeline ({detail.epcisEvents.length})
                </h3>
                <ol className="max-h-48 space-y-2.5 overflow-y-auto pr-1 text-xs">
                  {detail.epcisEvents.map((ev) => (
                    <li key={ev.id} className="border-b border-slate-100 pb-2 last:border-0 dark:border-slate-800">
                      <div className="flex items-center justify-between font-medium text-slate-900 dark:text-slate-100">
                        <span>{ev.bizStep} / {ev.disposition}</span>
                        <span className="font-mono text-[11px] text-slate-400 tabular-nums">
                          {new Date(ev.eventTime).toLocaleDateString()}
                        </span>
                      </div>
                      <div className="mt-0.5 text-slate-500 dark:text-slate-400">
                        {ev.bizLocation} · {ev.actor} {ev.note ? `— ${ev.note}` : ''}
                      </div>
                    </li>
                  ))}
                </ol>

                {/* Append EPCIS Event inside centered dialog (full-width inputs allowed per ergonomic rule) */}
                <form onSubmit={handleAppendEpcis} className="space-y-2.5 border-t border-slate-200 pt-4 dark:border-slate-800">
                  <div className="text-xs font-semibold text-slate-700 dark:text-slate-300">
                    {lang === 'zh-CN' ? '追加 OpenEPCIS 流转事件' : 'Record New EPCIS Event'}
                  </div>
                  <div className="grid grid-cols-2 gap-2">
                    <select
                      aria-label="Business step"
                      value={epcisStep}
                      onChange={(e) => setEpcisStep(e.target.value as EpcisBizStep)}
                      className="w-full rounded-lg border border-slate-300 bg-white px-2.5 py-1.5 text-xs dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                    >
                      <option value="packing">packing</option>
                      <option value="shipping">shipping</option>
                      <option value="receiving">receiving</option>
                      <option value="retail_selling">retail_selling</option>
                      <option value="inspecting">inspecting</option>
                    </select>
                    <select
                      aria-label="Disposition"
                      value={epcisDisp}
                      onChange={(e) => setEpcisDisp(e.target.value as EpcisDisposition)}
                      className="w-full rounded-lg border border-slate-300 bg-white px-2.5 py-1.5 text-xs dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                    >
                      <option value="active">active</option>
                      <option value="in_transit">in_transit</option>
                      <option value="sellable_accessible">sellable_accessible</option>
                      <option value="recalled">recalled</option>
                    </select>
                  </div>
                  <input
                    type="text"
                    required
                    value={epcisLoc}
                    onChange={(e) => setEpcisLoc(e.target.value)}
                    placeholder={lang === 'zh-CN' ? '业务节点地点' : 'Business location'}
                    className="w-full rounded-lg border border-slate-300 bg-white px-3 py-1.5 text-xs dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                  />
                  <input
                    type="text"
                    value={epcisNote}
                    onChange={(e) => setEpcisNote(e.target.value)}
                    placeholder={lang === 'zh-CN' ? '备注说明（可选）' : 'Optional note'}
                    className="w-full rounded-lg border border-slate-300 bg-white px-3 py-1.5 text-xs dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
                  />
                  <button
                    type="submit"
                    className="w-full rounded-lg bg-blue-700 py-2 text-xs font-medium text-white hover:bg-blue-800 dark:bg-blue-600"
                  >
                    {lang === 'zh-CN' ? '写入溯源事件' : 'Append EPCIS Event'}
                  </button>
                </form>
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
