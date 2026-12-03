import React, { createContext, useCallback, useContext, useEffect, useRef, useState } from 'react';
import { AlertTriangle, CheckCircle2, Info, X, XCircle } from 'lucide-react';
import type { ToastItem, ToastType } from '../core/types';

interface ToastContextValue {
  notify: (type: ToastType, message: string) => void;
  success: (message: string) => void;
  error: (message: string) => void;
  warning: (message: string) => void;
  info: (message: string) => void;
  dismiss: (id: string) => void;
}

const ToastContext = createContext<ToastContextValue | null>(null);

const MAX_TOASTS = 4;
const DEDUPE_WINDOW_MS = 2500;

export function ToastProvider({ children }: { children: React.ReactNode }) {
  const [toasts, setToasts] = useState<ToastItem[]>([]);

  const dismiss = useCallback((id: string) => {
    setToasts((prev) => prev.filter((t) => t.id !== id));
  }, []);

  const notify = useCallback((type: ToastType, message: string) => {
    const clean = message.trim();
    if (!clean) return;
    const now = Date.now();
    const durationMs = type === 'error' ? 5000 : 3500;

    setToasts((prev) => {
      const existingIdx = prev.findIndex(
        (t) => t.type === type && t.message === clean && now - t.createdAt < DEDUPE_WINDOW_MS
      );
      if (existingIdx !== -1) {
        const updated = [...prev];
        const target = updated[existingIdx];
        updated[existingIdx] = {
          ...target,
          count: target.count + 1,
          createdAt: now,
          durationMs,
        };
        return updated;
      }

      const next: ToastItem = {
        id: `toast-${now}-${Math.random().toString(36).slice(2, 7)}`,
        type,
        message: clean,
        count: 1,
        durationMs,
        createdAt: now,
      };
      return [next, ...prev].slice(0, MAX_TOASTS);
    });
  }, []);

  const value: ToastContextValue = {
    notify,
    success: useCallback((msg: string) => notify('success', msg), [notify]),
    error: useCallback((msg: string) => notify('error', msg), [notify]),
    warning: useCallback((msg: string) => notify('warning', msg), [notify]),
    info: useCallback((msg: string) => notify('info', msg), [notify]),
    dismiss,
  };

  return (
    <ToastContext.Provider value={value}>
      {children}
      {/* Fixed top-right on desktop, top-center on mobile, pointer-events-none, zero CLS */}
      <div
        aria-live="polite"
        aria-atomic="false"
        data-testid="toast-container"
        className="pointer-events-none fixed top-14 right-4 z-[70] flex w-full max-w-sm flex-col gap-2.5 max-sm:top-16 max-sm:left-4 max-sm:right-4 max-sm:mx-auto max-sm:w-auto max-sm:items-center"
      >
        {toasts.map((item) => (
          <ToastCard key={item.id} item={item} onDismiss={dismiss} />
        ))}
      </div>
    </ToastContext.Provider>
  );
}

function ToastCard({ item, onDismiss }: { item: ToastItem; onDismiss: (id: string) => void }) {
  const [paused, setPaused] = useState(false);
  const remainingRef = useRef(item.durationMs);
  const startedAtRef = useRef(Date.now());

  // Reset countdown when deduplicated toast refreshes
  useEffect(() => {
    remainingRef.current = item.durationMs;
    startedAtRef.current = Date.now();
  }, [item.createdAt, item.durationMs]);

  useEffect(() => {
    if (paused) return;
    startedAtRef.current = Date.now();
    const timer = window.setTimeout(() => {
      onDismiss(item.id);
    }, Math.max(150, remainingRef.current));

    return () => {
      window.clearTimeout(timer);
      const elapsed = Date.now() - startedAtRef.current;
      remainingRef.current = Math.max(0, remainingRef.current - elapsed);
    };
  }, [item.id, item.createdAt, paused, onDismiss]);

  const styles: Record<ToastType, { wrap: string; icon: React.ReactNode }> = {
    success: {
      wrap: 'bg-white dark:bg-slate-900 border-emerald-200 dark:border-emerald-800/80 text-slate-900 dark:text-slate-100',
      icon: <CheckCircle2 className="h-4 w-4 shrink-0 text-emerald-600 dark:text-emerald-400" />,
    },
    error: {
      wrap: 'bg-white dark:bg-slate-900 border-rose-200 dark:border-rose-800/80 text-slate-900 dark:text-slate-100',
      icon: <XCircle className="h-4 w-4 shrink-0 text-rose-600 dark:text-rose-400" />,
    },
    warning: {
      wrap: 'bg-white dark:bg-slate-900 border-amber-200 dark:border-amber-800/80 text-slate-900 dark:text-slate-100',
      icon: <AlertTriangle className="h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" />,
    },
    info: {
      wrap: 'bg-white dark:bg-slate-900 border-blue-200 dark:border-blue-800/80 text-slate-900 dark:text-slate-100',
      icon: <Info className="h-4 w-4 shrink-0 text-blue-600 dark:text-blue-400" />,
    },
  };

  const s = styles[item.type];

  return (
    <div
      role="status"
      onMouseEnter={() => setPaused(true)}
      onMouseLeave={() => setPaused(false)}
      className={`pointer-events-auto flex w-full items-start gap-3 rounded-lg border px-4 py-3 shadow-lg transition-all duration-200 ${s.wrap}`}
    >
      <div className="mt-0.5">{s.icon}</div>
      <div className="min-w-0 flex-1 text-sm leading-snug">
        <span className="break-words">{item.message}</span>
        {item.count > 1 && (
          <span className="ml-2 font-mono text-xs text-slate-500 dark:text-slate-400 tabular-nums">
            ×{item.count}
          </span>
        )}
      </div>
      <button
        type="button"
        aria-label="Close notification"
        onClick={() => onDismiss(item.id)}
        className="shrink-0 rounded p-0.5 text-slate-400 transition-colors hover:bg-slate-100 hover:text-slate-700 dark:hover:bg-slate-800 dark:hover:text-slate-200"
      >
        <X className="h-4 w-4" />
      </button>
    </div>
  );
}

export function useToast(): ToastContextValue {
  const ctx = useContext(ToastContext);
  if (!ctx) throw new Error('useToast must be used within ToastProvider');
  return ctx;
}
