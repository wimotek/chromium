import React from 'react';
import { Plus, Trash2 } from 'lucide-react';
import type { RedirectUriEntry } from '../types';
import {
  MAX_REDIRECT_URI_REMARK_LEN,
  expandPastedRedirectUriEntries,
} from '../lib/redirectUriRemarks';

interface RedirectUriRowsEditorProps {
  idPrefix: string;
  label: string;
  isZh: boolean;
  entries: RedirectUriEntry[];
  onChange: (next: RedirectUriEntry[]) => void;
}

export function RedirectUriRowsEditor({
  idPrefix,
  label,
  isZh,
  entries,
  onChange,
}: RedirectUriRowsEditorProps) {
  function updateUri(index: number, uri: string) {
    onChange(entries.map((row, i) => (i === index ? { ...row, uri } : row)));
  }

  function updateRemark(index: number, remark: string) {
    onChange(entries.map((row, i) => (i === index ? { ...row, remark } : row)));
  }

  function addRow() {
    onChange([...entries, { uri: '', remark: '' }]);
  }

  function removeRow(index: number) {
    if (entries.length <= 1) {
      onChange([{ uri: '', remark: '' }]);
      return;
    }
    onChange(entries.filter((_, i) => i !== index));
  }

  function handlePaste(index: number, e: React.ClipboardEvent<HTMLInputElement>) {
    const text = e.clipboardData.getData('text');
    if (text && /\r?\n/.test(text.trim())) {
      e.preventDefault();
      onChange(expandPastedRedirectUriEntries(entries, index, text));
    }
  }

  return (
    <div className="space-y-2">
      <div className="flex items-center justify-between gap-2">
        <span className="block text-xs font-medium text-slate-700 dark:text-slate-300">
          {label}
        </span>
        <button
          type="button"
          onClick={addRow}
          className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 hover:bg-slate-50 dark:hover:bg-slate-800 text-[11px] font-medium text-indigo-600 dark:text-indigo-400 transition-colors"
        >
          <Plus className="w-3.5 h-3.5" />
          <span>{isZh ? '添加回调地址' : 'Add Redirect URI'}</span>
        </button>
      </div>

      <div className="space-y-2 max-h-60 overflow-y-auto pr-0.5">
        {entries.map((entry, idx) => (
          <div
            key={`${idPrefix}-row-${idx}`}
            className="flex flex-col sm:flex-row sm:items-center gap-2"
          >
            <input
              id={`${idPrefix}-uri-${idx}`}
              type="text"
              required={idx === 0}
              value={entry.uri}
              onChange={(e) => updateUri(idx, e.target.value)}
              onPaste={(e) => handlePaste(idx, e)}
              aria-label={isZh ? `回调地址 ${idx + 1}` : `Redirect URI ${idx + 1}`}
              placeholder="https://app.example.com/auth/callback"
              className="flex-1 min-w-0 min-h-[38px] px-3 py-1.5 text-xs font-mono rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white placeholder:text-slate-400 focus:outline-none focus:ring-2 focus:ring-indigo-500/30 focus:border-indigo-500"
            />
            <div className="flex items-center gap-1.5 sm:w-52 shrink-0">
              <input
                id={`${idPrefix}-remark-${idx}`}
                type="text"
                maxLength={MAX_REDIRECT_URI_REMARK_LEN}
                value={entry.remark}
                onChange={(e) => updateRemark(idx, e.target.value)}
                aria-label={isZh ? `回调地址 ${idx + 1} 备注` : `Remark for Redirect URI ${idx + 1}`}
                placeholder={isZh ? '备注（可选，如：生产主站）' : 'Remark (optional)'}
                className="flex-1 min-w-0 min-h-[38px] px-3 py-1.5 text-xs rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-slate-900 dark:text-white placeholder:text-slate-400 focus:outline-none focus:ring-2 focus:ring-indigo-500/30 focus:border-indigo-500"
              />
              {entries.length > 1 && (
                <button
                  type="button"
                  onClick={() => removeRow(idx)}
                  aria-label={isZh ? `删除第 ${idx + 1} 条回调地址` : `Remove redirect URI ${idx + 1}`}
                  title={isZh ? '删除该条回调地址' : 'Remove this redirect URI'}
                  className="p-2 rounded-lg text-slate-400 hover:text-red-600 hover:bg-red-50 dark:hover:bg-red-950/40 transition-colors shrink-0"
                >
                  <Trash2 className="w-3.5 h-3.5" />
                </button>
              )}
            </div>
          </div>
        ))}
      </div>

      <p className="text-[11px] text-slate-500 dark:text-slate-400">
        {isZh
          ? '备注为可选项，仅用于区分环境与用途（如生产主站、本地调试），不影响 OAuth 回调地址校验；支持直接粘贴多行 URI 自动拆分。'
          : 'Remarks are optional labels for identifying environments or purposes (e.g. Production, Local dev) and do not affect OAuth URI matching. Pasting multiple lines auto-splits rows.'}
      </p>
    </div>
  );
}
