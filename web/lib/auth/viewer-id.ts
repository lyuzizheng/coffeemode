import { VIEWER_COOKIE } from "./env";

/**
 * Client-side viewer identity for cache scoping (BRAWUKA-573, BRAWUKA-1082).
 *
 * The session cookie is `HttpOnly`, so the browser cannot read it. The server
 * writes a separate non-secret, host-only `cm_viewer` cookie containing the
 * auth user id; this module reads it to answer "which user owns this browser
 * session" for the IndexedDB query persister. The value is only a cache-
 * ownership tag: every data read still goes through a server-verified route.
 *
 * A malformed, missing, or non-UUID value yields null ("anonymous owner"),
 * never an error.
 */

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

function parseCookieHeader(header: string): Map<string, string> {
  const cookies = new Map<string, string>();
  for (const part of header.split(";")) {
    const eq = part.indexOf("=");
    if (eq < 0) continue;
    const name = part.slice(0, eq).trim();
    if (name) cookies.set(name, part.slice(eq + 1).trim());
  }
  return cookies;
}

/**
 * Returns the current viewer's user id, or null for anonymous sessions.
 * Reads `document.cookie` by default; pass a `Cookie`-header string in
 * tests/edge contexts.
 */
export function getViewerIdFromCookies(cookieHeader?: string): string | null {
  const header =
    cookieHeader ?? (typeof document === "undefined" ? "" : document.cookie);
  if (!header) return null;

  const cookies = parseCookieHeader(header);
  const raw = cookies.get(VIEWER_COOKIE);
  if (!raw) return null;
  let value = raw;
  try {
    value = decodeURIComponent(raw);
  } catch {
    // Not percent-encoded — use as-is.
  }
  return UUID_RE.test(value) ? value.toLowerCase() : null;
}
