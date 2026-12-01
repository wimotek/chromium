import type { Locale } from '../types';

export interface TabPreloader<T extends string> {
  preload: (tab: T) => Promise<void>;
  preloadAll: (order?: readonly T[]) => Promise<void>;
  isLoaded: (tab: T) => boolean;
}

/**
 * Single-flight idempotent preloader for lazy-loaded console tabs.
 * Failed loads are evicted from the cache so subsequent hover/click retries cleanly.
 */
export function createTabPreloader<T extends string>(
  loaders: Record<T, () => Promise<unknown>>
): TabPreloader<T> {
  const inflight = new Map<T, Promise<void>>();
  const loaded = new Set<T>();

  function preload(tab: T): Promise<void> {
    if (loaded.has(tab)) return Promise.resolve();
    const existing = inflight.get(tab);
    if (existing) return existing;
    const loader = loaders[tab];
    if (!loader) return Promise.resolve();

    const task = Promise.resolve()
      .then(() => loader())
      .then(() => {
        loaded.add(tab);
      })
      .catch(() => {
        inflight.delete(tab);
      });

    inflight.set(tab, task);
    return task;
  }

  async function preloadAll(order?: readonly T[]): Promise<void> {
    const keys = (order && order.length > 0 ? order : (Object.keys(loaders) as T[])).filter(
      (k) => Boolean(loaders[k])
    );
    await Promise.allSettled(keys.map((tab) => preload(tab)));
  }

  function isLoaded(tab: T): boolean {
    return loaded.has(tab);
  }

  return { preload, preloadAll, isLoaded };
}

/**
 * Immutable Keep-Alive tab tracker: returns the same Set reference when `tab` is already present
 * to avoid unnecessary React re-renders.
 */
export function markTabVisited<T extends string>(visited: Set<T>, tab: T): Set<T> {
  if (visited.has(tab)) return visited;
  const next = new Set(visited);
  next.add(tab);
  return next;
}

export type PasswordValidationField = 'email' | 'password' | 'captcha';

export type PasswordValidationResult =
  | { ok: true }
  | { ok: false; field: PasswordValidationField; message: string };

const VALIDATION_COPY: Record<
  Locale,
  {
    missingEmail: string;
    invalidEmail: string;
    missingPassword: string;
    missingCaptcha: string;
  }
> = {
  'zh-CN': {
    missingEmail: '请输入邮箱地址后再登录。',
    invalidEmail: '请输入有效的邮箱格式（例如 admin@example.com）。',
    missingPassword: '请输入登录密码。',
    missingCaptcha: '请先完成上方人机验证勾选。',
  },
  'zh-TW': {
    missingEmail: '請輸入電子郵件地址後再登入。',
    invalidEmail: '請輸入有效的電子郵件格式（例如 admin@example.com）。',
    missingPassword: '請輸入登入密碼。',
    missingCaptcha: '請先完成上方人機驗證勾選。',
  },
  en: {
    missingEmail: 'Please enter your email address.',
    invalidEmail: 'Please enter a valid email address (e.g. admin@example.com).',
    missingPassword: 'Please enter your password.',
    missingCaptcha: 'Please complete the human verification check first.',
  },
  ja: {
    missingEmail: 'メールアドレスを入力してください。',
    invalidEmail: '有効なメールアドレス形式（例: admin@example.com）を入力してください。',
    missingPassword: 'パスワードを入力してください。',
    missingCaptcha: '先に人間確認チェックを完了してください。',
  },
  de: {
    missingEmail: 'Bitte geben Sie Ihre E-Mail-Adresse ein.',
    invalidEmail: 'Bitte geben Sie eine gültige E-Mail-Adresse ein (z. B. admin@example.com).',
    missingPassword: 'Bitte geben Sie Ihr Passwort ein.',
    missingCaptcha: 'Bitte schließen Sie zuerst die Sicherheitsprüfung ab.',
  },
};

export function validatePasswordSignInInput(params: {
  email: string;
  password: string;
  captchaRequired: boolean;
  captchaVerified: boolean;
  locale: Locale;
}): PasswordValidationResult {
  const copy = VALIDATION_COPY[params.locale] || VALIDATION_COPY.en;
  const trimmedEmail = params.email.trim();

  if (!trimmedEmail) {
    return { ok: false, field: 'email', message: copy.missingEmail };
  }
  if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(trimmedEmail)) {
    return { ok: false, field: 'email', message: copy.invalidEmail };
  }
  if (!params.password) {
    return { ok: false, field: 'password', message: copy.missingPassword };
  }
  if (params.captchaRequired && !params.captchaVerified) {
    return { ok: false, field: 'captcha', message: copy.missingCaptcha };
  }
  return { ok: true };
}
