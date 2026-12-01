import { useEffect, useRef, useState } from 'react';
import { AlertCircle, AlertTriangle, CheckCircle2, Info, X } from 'lucide-react';
import { dismissToast, subscribeToasts, type ToastItem, type ToastVariant } from '../lib/toast';

function ToastCard({ item }: { item: ToastItem }) {
  const [hovered, setHovered] = useState(false);
  const remainingRef = useRef(item.durationMs);
  const startedAtRef = useRef(Date.now());

  useEffect(() => {
    remainingRef.current = item.durationMs;
  }, [item.createdAt, item.durationMs]);

  useEffect(() => {
    if (hovered) return;
    startedAtRef.current = Date.now();
    const timer = window.setTimeout(() => {
      dismissToast(item.id);
    }, Math.max(300, remainingRef.current));
    return () => {
      window.clearTimeout(timer);
      remainingRef.current = Math.max(0, remainingRef.current - (Date.now() - startedAtRef.current));
    };
  }, [hovered, item.id, item.createdAt]);

  const styles: Record<ToastVariant, { wrap: string; icon: string }> = {
    success: {
      wrap: 'bg-white/95 dark:bg-slate-900/95 border-emerald-200 dark:border-emerald-800/80 text-slate-800 dark:text-slate-100',
      icon: 'text-emerald-600 dark:text-emerald-400',
    },
    error: {
      wrap: 'bg-white/95 dark:bg-slate-900/95 border-red-200 dark:border-red-800/80 text-slate-800 dark:text-slate-100',
      icon: 'text-red-600 dark:text-red-400',
    },
    warning: {
      wrap: 'bg-white/95 dark:bg-slate-900/95 border-amber-200 dark:border-amber-800/80 text-slate-800 dark:text-slate-100',
      icon: 'text-amber-600 dark:text-amber-400',
    },
    info: {
      wrap: 'bg-white/95 dark:bg-slate-900/95 border-blue-200 dark:border-blue-800/80 text-slate-800 dark:text-slate-100',
      icon: 'text-blue-600 dark:text-blue-400',
    },
  };

  const Icon =
    item.variant === 'error'
      ? AlertCircle
      : item.variant === 'warning'
      ? AlertTriangle
      : item.variant === 'info'
      ? Info
      : CheckCircle2;

  return (
    <div
      role={item.variant === 'error' ? 'alert' : 'status'}
      onMouseEnter={() => setHovered(true)}
      onMouseLeave={() => setHovered(false)}
      className={`pointer-events-auto flex items-start gap-2.5 px-3.5 py-2.5 rounded-xl border shadow-lg backdrop-blur-md transition-all duration-200 ${styles[item.variant].wrap}`}
    >
      <Icon className={`w-4 h-4 mt-0.5 shrink-0 ${styles[item.variant].icon}`} />
      <p className="flex-1 text-xs font-medium leading-relaxed break-words">{item.message}</p>
      <button
        type="button"
        onClick={() => dismissToast(item.id)}
        aria-label="关闭提示"
        className="p-0.5 -mr-1 rounded text-slate-400 hover:text-slate-700 dark:hover:text-slate-200 shrink-0"
      >
        <X className="w-3.5 h-3.5" />
      </button>
    </div>
  );
}

export function ToastViewport() {
  const [items, setItems] = useState<ToastItem[]>([]);

  useEffect(() => subscribeToasts(setItems), []);

  if (items.length === 0) return null;

  return (
    <div
      aria-live="polite"
      className="fixed top-4 right-4 left-4 sm:left-auto z-[9999] flex flex-col gap-2 pointer-events-none sm:w-[360px] max-w-full"
    >
      {items.map((item) => (
        <ToastCard key={item.id} item={item} />
      ))}
    </div>
  );
}
