import React, { useState, useSyncExternalStore } from 'react';
import { createPortal } from 'react-dom';
import {
  AlertCircle,
  AlertTriangle,
  Check,
  CheckCircle2,
  Copy,
  Info,
  X,
} from 'lucide-react';
import { toast, type ToastItem, type ToastType } from '../lib/toast';

const TOAST_STYLE: Record<
  ToastType,
  {
    border: string;
    iconColor: string;
    barColor: string;
    badgeBg: string;
    Icon: React.ComponentType<{ className?: string }>;
  }
> = {
  success: {
    border: 'border-emerald-200/90 dark:border-emerald-800/70',
    iconColor: 'text-emerald-600 dark:text-emerald-400',
    barColor: 'bg-emerald-500/80 dark:bg-emerald-400/80',
    badgeBg: 'bg-emerald-100 text-emerald-700 dark:bg-emerald-950/80 dark:text-emerald-300',
    Icon: CheckCircle2,
  },
  error: {
    border: 'border-red-200/90 dark:border-red-800/70',
    iconColor: 'text-red-600 dark:text-red-400',
    barColor: 'bg-red-500/80 dark:bg-red-400/80',
    badgeBg: 'bg-red-100 text-red-700 dark:bg-red-950/80 dark:text-red-300',
    Icon: AlertCircle,
  },
  warning: {
    border: 'border-amber-200/90 dark:border-amber-800/70',
    iconColor: 'text-amber-600 dark:text-amber-400',
    barColor: 'bg-amber-500/80 dark:bg-amber-400/80',
    badgeBg: 'bg-amber-100 text-amber-700 dark:bg-amber-950/80 dark:text-amber-300',
    Icon: AlertTriangle,
  },
  info: {
    border: 'border-sky-200/90 dark:border-sky-800/70',
    iconColor: 'text-sky-600 dark:text-sky-400',
    barColor: 'bg-sky-500/80 dark:bg-sky-400/80',
    badgeBg: 'bg-sky-100 text-sky-700 dark:bg-sky-950/80 dark:text-sky-300',
    Icon: Info,
  },
};

function ToastCard({ item }: { item: ToastItem }) {
  const [copied, setCopied] = useState(false);
  const style = TOAST_STYLE[item.type];
  const Icon = style.Icon;
  const isError = item.type === 'error';

  async function handleCopyCode() {
    if (!item.copyable?.value) return;
    try {
      await navigator.clipboard.writeText(item.copyable.value);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1600);
    } catch {
      // ignore clipboard errors
    }
  }

  return (
    <div
      role={isError ? 'alert' : 'status'}
      aria-live={isError ? 'assertive' : 'polite'}
      data-toast-type={item.type}
      onMouseEnter={() => toast.pause(item.id)}
      onMouseLeave={() => toast.resume(item.id)}
      onFocus={() => toast.pause(item.id)}
      onBlur={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
          toast.resume(item.id);
        }
      }}
      className={`pointer-events-auto relative w-full max-w-sm sm:w-[372px] rounded-xl border ${style.border} bg-white/95 dark:bg-[#111827]/95 backdrop-blur-md shadow-lg shadow-slate-900/10 dark:shadow-black/45 text-slate-900 dark:text-slate-100 overflow-hidden toast-enter`}
    >
      <div className="px-3.5 py-3 flex items-start gap-2.5">
        <Icon className={`w-4 h-4 shrink-0 mt-0.5 ${style.iconColor}`} />

        <div className="flex-1 min-w-0 space-y-1.5 text-xs">
          {item.title && (
            <div className="font-semibold text-slate-900 dark:text-white leading-snug">
              {item.title}
            </div>
          )}
          <div className="text-slate-700 dark:text-slate-200 leading-relaxed break-words">
            <span>{item.message}</span>
            {item.repeatCount > 1 && (
              <span
                className={`ml-1.5 inline-flex items-center px-1.5 py-0.5 rounded font-mono text-[10px] font-semibold tabular-nums ${style.badgeBg}`}
              >
                ×{item.repeatCount}
              </span>
            )}
          </div>

          {item.copyable && (
            <div className="flex items-center gap-1.5 pt-0.5">
              <code className="flex-1 min-w-0 font-mono text-[11px] font-semibold bg-slate-100 dark:bg-slate-900 px-2 py-1 rounded border border-slate-200 dark:border-slate-700 text-slate-900 dark:text-slate-100 truncate select-all">
                {item.copyable.value}
              </code>
              <button
                type="button"
                onClick={() => void handleCopyCode()}
                className="px-2 py-1 rounded border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-800 hover:bg-slate-50 dark:hover:bg-slate-700 text-[11px] font-medium text-slate-700 dark:text-slate-200 inline-flex items-center gap-1 whitespace-nowrap shrink-0"
              >
                {copied ? (
                  <Check className="w-3 h-3 text-emerald-600 dark:text-emerald-400" />
                ) : (
                  <Copy className="w-3 h-3" />
                )}
                <span>
                  {copied
                    ? item.copyable.copiedLabel || 'Copied'
                    : item.copyable.copyLabel || 'Copy'}
                </span>
              </button>
            </div>
          )}
        </div>

        <button
          type="button"
          onClick={() => toast.dismiss(item.id)}
          aria-label="Close notification"
          className="p-1 -mr-1 -mt-0.5 rounded-md text-slate-400 hover:text-slate-700 dark:hover:text-slate-200 hover:bg-slate-100 dark:hover:bg-slate-800 transition-colors shrink-0"
        >
          <X className="w-3.5 h-3.5" />
        </button>
      </div>

      {/* Countdown progress indicator — pauses automatically on hover/focus */}
      <div className="h-[2.5px] w-full bg-slate-100/80 dark:bg-slate-800/80 overflow-hidden">
        <div
          key={`${item.id}-${item.updatedAt}`}
          className={`h-full origin-left toast-progress ${style.barColor}`}
          style={{
            animationDuration: `${item.durationMs}ms`,
            animationPlayState: item.paused ? 'paused' : 'running',
          }}
        />
      </div>
    </div>
  );
}

export function ToastViewport() {
  const items = useSyncExternalStore(toast.subscribe, toast.getSnapshot, toast.getSnapshot);

  if (items.length === 0) return null;

  const viewport = (
    <div
      aria-label="Notifications"
      data-toast-viewport="true"
      className="fixed top-4 inset-x-4 sm:inset-x-auto sm:top-5 sm:right-5 z-[9999] pointer-events-none flex flex-col items-center sm:items-end gap-2.5"
    >
      {items.map((item) => (
        <ToastCard key={item.id} item={item} />
      ))}
    </div>
  );

  if (typeof document !== 'undefined' && document.body) {
    return createPortal(viewport, document.body);
  }
  return viewport;
}
