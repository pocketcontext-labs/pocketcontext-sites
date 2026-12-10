const signinPrefix = "#/signin?next=";
const oauthTargetMaxLength = 16384;
const returnKey = "pocketcontext.sites.login_return";
const dropReturnKey = "pocketcontext.sites.drop_return";
const returnLifetimeMs = 15 * 60 * 1000;
const dropReturnLifetimeMs = 5 * 60 * 1000;

export function safeOAuthTarget(raw: unknown): string | null {
  if (typeof raw !== "string" || raw.length > oauthTargetMaxLength) return null;
  if (!/^\/oauth\/authorize\?[^\s\\#]+$/.test(raw)) return null;
  // eslint-disable-next-line no-control-regex
  if (/[\u0000-\u001f\u007f]/.test(raw)) return null;
  try {
    const url = new URL(raw, location.origin);
    return url.origin === location.origin &&
      url.pathname === "/oauth/authorize" &&
      url.pathname + url.search === raw
      ? raw
      : null;
  } catch {
    return null;
  }
}

export const isSigninHash = (hash: string): boolean =>
  /^#\/signin(?:\?|$)/.test(hash);

export const isConnectHash = (hash: string): boolean =>
  /^#\/connect(?:\?|$)/.test(hash);

export function oauthTargetFromHash(hash: string): string | null {
  const match = /^#\/signin\?(.*)$/.exec(hash);
  if (!match) return null;
  const next = new URLSearchParams(match[1]).getAll("next");
  return next.length === 1 ? safeOAuthTarget(next[0]) : null;
}

const signinHash = (target: string) =>
  signinPrefix + encodeURIComponent(target);

export const browserNavigation = {
  replace: (target: string) => location.replace(target),
};

export function clearLoginReturn(): void {
  try {
    localStorage.removeItem(returnKey);
  } catch {
    // ignore
  }
}

export function loginReturnHash(hash: string): string | null {
  const target = isSigninHash(hash) ? oauthTargetFromHash(hash) : null;
  return target ? signinHash(target) : null;
}

export function rememberLoginReturn(hash: string): void {
  const normalized = loginReturnHash(hash);
  if (!normalized) {
    clearLoginReturn();
    return;
  }
  try {
    localStorage.setItem(
      returnKey,
      JSON.stringify({ hash: normalized, expires: Date.now() + returnLifetimeMs }),
    );
  } catch {
    // ignore
  }
}

function isStoredSignin(hash: string): boolean {
  const target = oauthTargetFromHash(hash);
  return target !== null && hash === signinHash(target);
}

export function takeLoginReturn(): string | null {
  let raw: string | null = null;
  try {
    raw = localStorage.getItem(returnKey);
  } catch {
    return null;
  }
  clearLoginReturn();
  if (!raw) return null;
  try {
    const { hash, expires } = JSON.parse(raw) as {
      hash?: unknown;
      expires?: unknown;
    };
    const now = Date.now();
    return typeof hash === "string" &&
      isStoredSignin(hash) &&
      typeof expires === "number" &&
      expires > now &&
      expires <= now + returnLifetimeMs
      ? hash
      : null;
  } catch {
    return null;
  }
}

export function isDropCallbackHash(hash: string): boolean {
  if (!hash.startsWith("#") || hash.startsWith("#/")) return false;
  const params = new URLSearchParams(hash.slice(1));
  return Boolean(params.get("code") && params.get("state"));
}

export function rememberDropReturn(hash = location.hash): void {
  if (!hash.startsWith("#/")) return;
  try {
    sessionStorage.setItem(
      dropReturnKey,
      JSON.stringify({ hash, expires: Date.now() + dropReturnLifetimeMs }),
    );
  } catch {
    // ignore
  }
}

export function takeDropReturn(): string {
  try {
    const saved = sessionStorage.getItem(dropReturnKey);
    sessionStorage.removeItem(dropReturnKey);
    if (!saved) return "";
    const target = JSON.parse(saved) as { hash?: unknown; expires?: unknown };
    if (
      typeof target.hash === "string" &&
      target.hash.startsWith("#/") &&
      typeof target.expires === "number" &&
      target.expires > Date.now()
    ) {
      return target.hash;
    }
  } catch {
    // ignore
  }
  return "";
}
