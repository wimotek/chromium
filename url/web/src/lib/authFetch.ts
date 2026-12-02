// Strictly in-memory auth token store (never persisted to localStorage/sessionStorage).
// Acts as a resilient same-origin fallback alongside HttpOnly cookies when an edge proxy,
// WebView, or partitioned context restricts cookie delivery immediately after OAuth login.

let inMemoryAuthToken = '';
let fetchPatched = false;

export function setInMemoryAuthToken(token: string): void {
  inMemoryAuthToken = typeof token === 'string' ? token.trim() : '';
}

export function getInMemoryAuthToken(): string {
  return inMemoryAuthToken;
}

function isSameOriginApiRequest(input: RequestInfo | URL): boolean {
  try {
    const rawUrl =
      typeof input === 'string'
        ? input
        : input instanceof URL
          ? input.toString()
          : input.url;
    if (!rawUrl) return false;
    if (rawUrl.startsWith('/api/') || rawUrl === '/logout') {
      return true;
    }
    const parsed = new URL(rawUrl, window.location.origin);
    return parsed.origin === window.location.origin && (parsed.pathname.startsWith('/api/') || parsed.pathname === '/logout');
  } catch {
    return false;
  }
}

export function installSameOriginApiAuthFetch(): void {
  if (fetchPatched || typeof window === 'undefined' || typeof window.fetch !== 'function') {
    return;
  }
  fetchPatched = true;
  const nativeFetch = window.fetch.bind(window);
  window.fetch = (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    if (!inMemoryAuthToken || !isSameOriginApiRequest(input)) {
      return nativeFetch(input, init);
    }
    const headers = new Headers(
      init?.headers ?? (input instanceof Request ? input.headers : undefined),
    );
    if (!headers.has('Authorization')) {
      headers.set('Authorization', `Bearer ${inMemoryAuthToken}`);
    }
    return nativeFetch(input, { ...init, headers });
  };
}
