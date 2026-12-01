import { useCallback } from 'react';

export type ToastVariant = 'success' | 'error' | 'warning' | 'info';

export interface ToastItem {
  id: string;
  message: string;
  variant: ToastVariant;
  durationMs: number;
  createdAt: number;
}

type Listener = (items: ToastItem[]) => void;

const MAX_TOASTS = 4;
const listeners = new Set<Listener>();
let toasts: ToastItem[] = [];
let seq = 0;

function emit() {
  const snapshot = [...toasts];
  for (const fn of listeners) {
    fn(snapshot);
  }
}

export function inferToastVariant(message: string): ToastVariant {
  const lower = message.toLowerCase();
  if (
    /失败|错误|无效|无法|禁止|不能|不存在|异常|拒绝|超时|error|failed|invalid|denied|cannot/.test(lower)
  ) {
    return 'error';
  }
  if (/警告|注意|未选择|已暂停|warning|caution/.test(lower)) {
    return 'warning';
  }
  return 'success';
}

export function pushToast(
  rawMessage: string,
  variant: ToastVariant | 'auto' = 'auto',
  durationMs?: number
): string {
  const message = String(rawMessage || '').trim();
  if (!message) return '';
  const resolved: ToastVariant = variant === 'auto' ? inferToastVariant(message) : variant;
  const now = Date.now();
  const ttl = durationMs ?? (resolved === 'error' ? 5000 : 3500);

  const existingIdx = toasts.findIndex(
    (t) => t.message === message && t.variant === resolved && now - t.createdAt < 1200
  );
  if (existingIdx >= 0) {
    const existing = toasts[existingIdx];
    toasts[existingIdx] = { ...existing, createdAt: now, durationMs: ttl };
    emit();
    return existing.id;
  }

  const id = `toast_${now}_${++seq}`;
  toasts = [...toasts, { id, message, variant: resolved, durationMs: ttl, createdAt: now }];
  if (toasts.length > MAX_TOASTS) {
    toasts = toasts.slice(toasts.length - MAX_TOASTS);
  }
  emit();
  return id;
}

export function dismissToast(id: string): void {
  const next = toasts.filter((t) => t.id !== id);
  if (next.length !== toasts.length) {
    toasts = next;
    emit();
  }
}

export function subscribeToasts(listener: Listener): () => void {
  listeners.add(listener);
  listener([...toasts]);
  return () => {
    listeners.delete(listener);
  };
}

export const toast = {
  success: (msg: string, durationMs?: number) => pushToast(msg, 'success', durationMs),
  error: (msg: string, durationMs?: number) => pushToast(msg, 'error', durationMs),
  warning: (msg: string, durationMs?: number) => pushToast(msg, 'warning', durationMs),
  info: (msg: string, durationMs?: number) => pushToast(msg, 'info', durationMs),
  show: (msg: string, variant: ToastVariant | 'auto' = 'auto', durationMs?: number) =>
    pushToast(msg, variant, durationMs),
};

export function useToastSetter(variant: ToastVariant | 'auto' = 'auto'): (msg: string) => void {
  return useCallback(
    (msg: string) => {
      if (msg && msg.trim()) {
        pushToast(msg, variant);
      }
    },
    [variant]
  );
}
