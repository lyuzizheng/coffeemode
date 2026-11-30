import { NextRequest, NextResponse } from "next/server";

import { logError } from "@/lib/observability/server-log";
import { toSessionUser, type SessionUser } from "./session-user";
import {
  AUTH_SESSION_EXPIRES_IN_SECONDS,
  VIEWER_COOKIE,
  sessionCookieNames,
  usesSecureCookies,
} from "./env";
import { findLiveSession, refreshSessionIfDue, sessionTokenFromCookieValue } from "./session-store";
import { trySetVerifiedUserHeader } from "./verified-user";

/**
 * Proxy-side session verification (BRAWUKA-1082).
 *
 * The proxy runs before routing on every page. The opaque
 * `cm_auth.session_token` is verified against `auth_session` with one indexed
 * query, refreshed at most once per day, and the verified identity is handed
 * to the page on `x-verified-user` (BRAWUKA-644). No cookie cache: a revoked
 * row refuses the next request.
 *
 * Kept free of `server-only` and `next/headers`; imported by the proxy bundle.
 */

export interface SessionRefreshResult {
  response: NextResponse;
  /** Tri-state: undefined = not verified (no session cookie); null = verified
   * anonymous (presented cookie is dead); SessionUser = verified identity. */
  verifiedUser: SessionUser | null | undefined;
  sessionRefreshed: boolean;
  hasSession: boolean;
}

function matchSessionCookie(req: NextRequest): { name: string; value: string } | null {
  for (const name of sessionCookieNames()) {
    const cookie = req.cookies.get(name);
    if (cookie?.value) return { name, value: cookie.value };
  }
  return null;
}

function clearCookie(response: NextResponse, name: string): void {
  const secure = name.startsWith("__Secure-") || (name === VIEWER_COOKIE && usesSecureCookies());
  response.cookies.set(name, "", {
    path: "/",
    maxAge: 0,
    httpOnly: name !== VIEWER_COOKIE,
    sameSite: "lax",
    secure,
  });
}

/** Clear every session and viewer cookie a request may carry. */
export function clearAuthCookies(req: NextRequest, response: NextResponse): void {
  for (const name of new Set([...sessionCookieNames(), VIEWER_COOKIE])) {
    if (req.cookies.has(name)) clearCookie(response, name);
  }
}

function withCarriedCookies(req: NextRequest, response: NextResponse): NextResponse {
  const next = NextResponse.next({ request: req });
  for (const cookie of response.cookies.getAll()) next.cookies.set(cookie);
  return next;
}

export async function refreshSessionAndVerify(
  req: NextRequest,
  response: NextResponse,
  verify: boolean,
): Promise<SessionRefreshResult> {
  const cookie = matchSessionCookie(req);
  if (!cookie) {
    if (req.cookies.has(VIEWER_COOKIE)) clearCookie(response, VIEWER_COOKIE);
    return { response, verifiedUser: undefined, sessionRefreshed: false, hasSession: false };
  }

  let session = null;
  try {
    session = await findLiveSession(sessionTokenFromCookieValue(cookie.value));
  } catch (error) {
    // Database blips must not 500 public pages: keep the cookies, treat the
    // request as unverified, and let the page's own session read retry.
    logError({ route: "proxy session lookup", request: req, error });
    return { response, verifiedUser: undefined, sessionRefreshed: false, hasSession: true };
  }

  if (!session) {
    clearAuthCookies(req, response);
    return { response, verifiedUser: null, sessionRefreshed: false, hasSession: false };
  }

  let next = response;
  let sessionRefreshed = false;
  const secure = usesSecureCookies();

  try {
    const expiresAt = await refreshSessionIfDue(session);
    if (expiresAt) {
      next = withCarriedCookies(req, next);
      next.cookies.set(cookie.name, cookie.value, {
        path: "/",
        maxAge: Math.max(60, Math.floor((expiresAt.getTime() - Date.now()) / 1000)),
        httpOnly: true,
        sameSite: "lax",
        secure,
      });
      sessionRefreshed = true;
    }
  } catch (error) {
    logError({ route: "proxy session refresh", request: req, error });
  }

  // Cache ownership tag (BRAWUKA-573): the session cookie is HttpOnly, so
  // this non-secret host-only cookie is the browser's only way to know which
  // viewer owns IndexedDB. It is not an authority: every data read still
  // verifies the session server-side.
  if (req.cookies.get(VIEWER_COOKIE)?.value !== session.userId) {
    next = withCarriedCookies(req, next);
    next.cookies.set(VIEWER_COOKIE, session.userId, {
      path: "/",
      maxAge: AUTH_SESSION_EXPIRES_IN_SECONDS,
      httpOnly: false,
      sameSite: "lax",
      secure,
    });
  }

  const verifiedUser: SessionUser | null | undefined = verify
    ? toSessionUser({
        id: session.userId,
        email: session.email,
        name: session.name,
        image: session.image,
      })
    : undefined;

  if (verifiedUser !== undefined) {
    if (!trySetVerifiedUserHeader(req.headers, verifiedUser)) {
      logError({ route: "proxy verified-user encode", error: "oversized identity" });
    }
    next = withCarriedCookies(req, next);
  }

  return { response: next, verifiedUser, sessionRefreshed, hasSession: true };
}
