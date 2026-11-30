import type { NextResponse } from "next/server";

import { AUTH_SESSION_COOKIE, VIEWER_COOKIE } from "@/lib/auth/env";

/**
 * Session cookies as Better Auth writes them: `cm_auth.session_token` on
 * HTTP and `__Secure-cm_auth.session_token` on HTTPS.
 *
 * Shared by the page gate and the API gate (BRAWUKA-970): both refuse a
 * session the app has already rejected, and both must end it on the same
 * response — the browser must not keep presenting a cookie that was denied.
 * `cm_viewer` is the non-authoritative cache tag and dies with the session.
 */
export const SESSION_COOKIE = new RegExp(
  `^(?:__Secure-)?${AUTH_SESSION_COOKIE.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}$|^${VIEWER_COOKIE}$`,
);

function requestIsHttps(request: Request): boolean {
  const proto = request.headers.get("x-forwarded-proto");
  if (proto) return proto === "https";
  try {
    return new URL(request.url).protocol === "https:";
  } catch {
    return false;
  }
}

/**
 * Expire every session cookie the request presented on `response`.
 *
 * Reads the `Cookie` header rather than a Next.js request type: the page gate
 * holds a `NextRequest` and `guard()` a plain `Request`, and both need the
 * same list. The request itself keeps its cookies for this response's own
 * render; only the browser's copy is cleared. `__Secure-` cookies keep the
 * `Secure` attribute on deletion or browsers ignore it (BRAWUKA-1055 P1-3).
 */
export function expireSessionCookies(request: Request, response: NextResponse): void {
  const header = request.headers.get("cookie");
  if (!header) return;
  const https = requestIsHttps(request);
  for (const pair of header.split(";")) {
    const name = pair.slice(0, pair.indexOf("=")).trim();
    if (name === "" || !SESSION_COOKIE.test(name)) continue;
    response.cookies.set(name, "", {
      path: "/",
      maxAge: 0,
      httpOnly: name !== VIEWER_COOKIE,
      sameSite: "lax",
      secure: name.startsWith("__Secure-") || https,
    });
  }
}
