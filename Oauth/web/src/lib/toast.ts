export type ToastType = 'success' | 'error' | 'warning' | 'info';

export interface ToastCopyable {
  value: string;
  copyLabel?: string;
  copiedLabel?: string;
}

export interface ToastOptions {
  id?: string;
  type?: ToastType;
  title?: string;
  durationMs?: number;
  dedupeKey?: string;
  copyable?: ToastCopyable;
}

export interface ToastItem {
  id: string;
  type: ToastType;
  title?: string;
  message: string;
  dedupeKey: string;
  durationMs: number;
  remainingMs: number;
  createdAt: number;
  updatedAt: number;
  repeatCount: number;
  paused: boolean;
  copyable?: ToastCopyable;
}

export const MAX_VISIBLE_TOASTS = 4;
export const DEFAULT_TOAST_DURATION_MS: Record<ToastType, number> = {
  success: 3500,
  info: 3500,
  warning: 3500,
  error: 5000,
};
export const DEDUPE_WINDOW_MS = 4000;

interface TimerAdapter {
  now: () => number;
  setTimeout: (fn: () => void, ms: number) => ReturnType<typeof setTimeout>;
  clearTimeout: (handle: ReturnType<typeof setTimeout>) => void;
}

const defaultTimerAdapter: TimerAdapter = {
  now: () => Date.now(),
  setTimeout: (fn, ms) => globalThis.setTimeout(fn, ms),
  clearTimeout: (handle) => globalThis.clearTimeout(handle),
};

interface InternalTimerMeta {
  handle: ReturnType<typeof setTimeout> | null;
  resumedAt: number;
}

export interface ToastStore {
  show: (message: string, options?: ToastOptions) => string;
  success: (message: string, options?: Omit<ToastOptions, 'type'>) => string;
  error: (message: string, options?: Omit<ToastOptions, 'type'>) => string;
  warning: (message: string, options?: Omit<ToastOptions, 'type'>) => string;
  info: (message: string, options?: Omit<ToastOptions, 'type'>) => string;
  dismiss: (id: string) => void;
  clear: () => void;
  pause: (id: string) => void;
  resume: (id: string) => void;
  getSnapshot: () => ToastItem[];
  subscribe: (listener: () => void) => () => void;
}

export function createToastStore(adapter: Partial<TimerAdapter> = {}): ToastStore {
  const timers: TimerAdapter = {
    now: adapter.now ?? defaultTimerAdapter.now,
    setTimeout: adapter.setTimeout ?? defaultTimerAdapter.setTimeout,
    clearTimeout: adapter.clearTimeout ?? defaultTimerAdapter.clearTimeout,
  };

  let items: ToastItem[] = [];
  let seq = 0;
  const listeners = new Set<() => void>();
  const timerMap = new Map<string, InternalTimerMeta>();
  const recentDismissedAt = new Map<string, number>();

  function emit() {
    for (const listener of listeners) {
      listener();
    }
  }

  function clearTimer(id: string) {
    const meta = timerMap.get(id);
    if (meta?.handle !== null && meta?.handle !== undefined) {
      timers.clearTimeout(meta.handle);
    }
    timerMap.delete(id);
  }

  function scheduleDismiss(id: string, delayMs: number) {
    clearTimer(id);
    const handle = timers.setTimeout(() => {
      dismiss(id);
    }, Math.max(0, delayMs));
    timerMap.set(id, { handle, resumedAt: timers.now() });
  }

  function dismiss(id: string) {
    const target = items.find((item) => item.id === id);
    clearTimer(id);
    if (!target) return;
    recentDismissedAt.set(target.dedupeKey, timers.now());
    items = items.filter((item) => item.id !== id);
    emit();
  }

  function clear() {
    for (const item of items) {
      clearTimer(item.id);
    }
    items = [];
    emit();
  }

  function show(rawMessage: string, options: ToastOptions = {}): string {
    const message = rawMessage.trim();
    if (!message) return '';

    const type: ToastType = options.type ?? 'info';
    const durationMs =
      typeof options.durationMs === 'number' && options.durationMs > 0
        ? options.durationMs
        : DEFAULT_TOAST_DURATION_MS[type];
    const dedupeKey = options.dedupeKey ?? `${type}::${options.title ?? ''}::${message}`;
    const now = timers.now();

    // If an identical toast is currently active, deduplicate and refresh its countdown
    const existingIndex = items.findIndex((item) => item.dedupeKey === dedupeKey);
    if (existingIndex !== -1) {
      const existing = items[existingIndex];
      const updated: ToastItem = {
        ...existing,
        title: options.title ?? existing.title,
        message,
        durationMs,
        remainingMs: durationMs,
        updatedAt: now,
        repeatCount: existing.repeatCount + 1,
        paused: false,
        copyable: options.copyable ?? existing.copyable,
      };
      const rest = items.filter((_, idx) => idx !== existingIndex);
      items = [updated, ...rest];
      scheduleDismiss(updated.id, durationMs);
      emit();
      return updated.id;
    }

    // Prune stale dedupe history entries
    for (const [k, ts] of recentDismissedAt.entries()) {
      if (now - ts > DEDUPE_WINDOW_MS) {
        recentDismissedAt.delete(k);
      }
    }

    seq += 1;
    const id = options.id ?? `toast_${now}_${seq}`;
    const nextItem: ToastItem = {
      id,
      type,
      title: options.title,
      message,
      dedupeKey,
      durationMs,
      remainingMs: durationMs,
      createdAt: now,
      updatedAt: now,
      repeatCount: 1,
      paused: false,
      copyable: options.copyable,
    };

    const nextList = [nextItem, ...items];
    while (nextList.length > MAX_VISIBLE_TOASTS) {
      const evicted = nextList.pop();
      if (evicted) {
        clearTimer(evicted.id);
      }
    }

    items = nextList;
    scheduleDismiss(id, durationMs);
    emit();
    return id;
  }

  function pause(id: string) {
    const idx = items.findIndex((item) => item.id === id);
    if (idx === -1) return;
    const item = items[idx];
    if (item.paused) return;

    const meta = timerMap.get(id);
    const now = timers.now();
    const elapsed = meta ? Math.max(0, now - meta.resumedAt) : 0;
    const remainingMs = Math.max(250, item.remainingMs - elapsed);

    clearTimer(id);
    const next = [...items];
    next[idx] = { ...item, paused: true, remainingMs };
    items = next;
    emit();
  }

  function resume(id: string) {
    const idx = items.findIndex((item) => item.id === id);
    if (idx === -1) return;
    const item = items[idx];
    if (!item.paused) return;

    const next = [...items];
    next[idx] = { ...item, paused: false };
    items = next;
    scheduleDismiss(id, item.remainingMs);
    emit();
  }

  return {
    show,
    success: (message, options) => show(message, { ...options, type: 'success' }),
    error: (message, options) => show(message, { ...options, type: 'error' }),
    warning: (message, options) => show(message, { ...options, type: 'warning' }),
    info: (message, options) => show(message, { ...options, type: 'info' }),
    dismiss,
    clear,
    pause,
    resume,
    getSnapshot: () => items,
    subscribe: (listener) => {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
  };
}

export const toast = createToastStore();
