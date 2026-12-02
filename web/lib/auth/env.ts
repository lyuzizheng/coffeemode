/**
 * Web-side auth boundary (BRAWUKA-1082, ADR-0011).
 *
 * Auth runs in its own container (`auth-service/`). This module owns only the
 * names the web app shares with it:
 *   - the internal service URL used to start/stop sign-in;
 *   - the public origin that decides the `__Secure-` cookie prefix;
 *   - the opaque session cookie and the non-secret viewer tag.
 *
 * The signing secret and Google client secret never enter the web process.
 * Session verification reads the shared `auth_session` row with the existing
 * Postgres pool, so a page or API request never needs the auth service to be
 * up; only an interactive sign-in does.
 */

/** Env source shape: `process.env` in production, a fixture object in tests. */
export type AuthEnvSource = Record<string, string | undefined>;

/** Cookie prefix Better Auth uses (must match auth-service). */
export const AUTH_COOKIE_PREFIX = "cm_auth";

/** Session cookie (unprefixed name; HTTPS adds the `__Secure-` prefix). */
export const AUTH_SESSION_COOKIE = `${AUTH_COOKIE_PREFIX}.session_token`;

/** Non-sensitive viewer tag used to scope the IndexedDB query cache. */
export const VIEWER_COOKIE = "cm_viewer";

/** Session lifetimes, shared with the auth service contract. */
export const AUTH_SESSION_EXPIRES_IN_SECONDS = 60 * 60 * 24 * 7;
export const AUTH_SESSION_UPDATE_AGE_SECONDS = 60 * 60 * 24;

function nonEmpty(raw: string | undefined): string | undefined {
  const value = raw?.trim();
  return value ? value : undefined;
}

/** Internal auth-service base URL, e.g. `http://auth-staging:3001`. */
export function resolveAuthServiceUrl(env: AuthEnvSource = process.env): string | undefined {
  return nonEmpty(env.AUTH_SERVICE_URL)?.replace(/\/+$/, "");
}

/** Canonical public origin (cookie prefix, trusted redirect host). */
export function resolveBetterAuthUrl(env: AuthEnvSource = process.env): string | undefined {
  const raw = nonEmpty(env.BETTER_AUTH_URL) ?? nonEmpty(env.NEXT_PUBLIC_SITE_URL);
  if (!raw) return undefined;
  try {
    const url = new URL(raw);
    if (url.protocol !== "http:" && url.protocol !== "https:") return undefined;
    return url.origin;
  } catch {
    return undefined;
  }
}

/** True when interactive sign-in can start (the auth service is configured). */
export function isAuthConfigured(env: AuthEnvSource = process.env): boolean {
  return Boolean(resolveAuthServiceUrl(env));
}

/** True when `api-service` is configured to verify a presented session cookie. */
export function canVerifySessions(env: AuthEnvSource = process.env): boolean {
  return Boolean(nonEmpty(env.API_SERVICE_URL));
}

/** HTTPS deployments write the `__Secure-` prefix. */
export function usesSecureCookies(env: AuthEnvSource = process.env): boolean {
  return resolveBetterAuthUrl(env)?.startsWith("https://") ?? false;
}

/** Every cookie name a request may present for the session token. */
export function sessionCookieNames(env: AuthEnvSource = process.env): string[] {
  return usesSecureCookies(env)
    ? [`__Secure-${AUTH_SESSION_COOKIE}`, AUTH_SESSION_COOKIE]
    : [AUTH_SESSION_COOKIE, `__Secure-${AUTH_SESSION_COOKIE}`];
}
