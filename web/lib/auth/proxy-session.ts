import { NextRequest, NextResponse } from "next/server";

import { fetchSessionStatus, type SessionStatusResponse } from "@/lib/api-client";
import { logError } from "@/lib/observability/server-log";
import { toSessionUser, type SessionUser } from "./session-user";
import {
  AUTH_SESSION_EXPIRES_IN_SECONDS,
  VIEWER_COOKIE,
  sessionCookieNames,
  usesSecureCookies,
} from "./env";
import { trySetVerifiedUserHeader } from "./verified-user";

/**
 * Proxy-side session verification via `GET ${API_SERVICE_URL}/api/session`.
 *
 * The proxy runs before routing on every page. When a session cookie is
 * present, it delegates verification and rolling refresh to `api-service`,
 * forwards any `Set-Cookie` headers returned by `api-service`, and hands the
 * verified identity to the page on `x-verified-user` (BRAWUKA-644).
 *
 * Kept free of `server-only` and `next/headers`; imported by the proxy bundle.
 */

export interface SessionRefreshResult {
  response: NextResponse;
  /** Tri-state: undefined = not verified (no session cookie or upstream error);
   * null = verified anonymous (presented cookie is dead); SessionUser = verified identity. */
  verifiedUser: SessionUser | null | undefined;
  sessionRefreshed: boolean;
  hasSession: boolean;
  sessionStatus: SessionStatusResponse | null;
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

function withCarriedHeaders(req: NextRequest, response: NextResponse): NextResponse {
  const next = NextResponse.next({ request: req });
  if (typeof response.headers.getSetCookie === "function") {
    for (const raw of response.headers.getSetCookie()) {
      next.headers.append("set-cookie", raw);
    }
  } else {
    for (const cookie of response.cookies.getAll()) next.cookies.set(cookie);
  }
  return next;
}

function appendUpstreamSetCookies(response: NextResponse, setCookies: string[]): boolean {
  for (const raw of setCookies) {
    response.headers.append("set-cookie", raw);
  }
  return setCookies.length > 0;
}

function applyAuthenticatedSession(
  req: NextRequest,
  response: NextResponse,
  status: SessionStatusResponse,
  verify: boolean,
  sessionRefreshed: boolean,
): SessionRefreshResult {
  const user = status.user!;
  let next = response;
  const secure = usesSecureCookies();

  // Cache ownership tag (BRAWUKA-573): non-secret host-only cookie scoping IndexedDB.
  if (req.cookies.get(VIEWER_COOKIE)?.value !== user.id) {
    next = withCarriedHeaders(req, next);
    next.cookies.set(VIEWER_COOKIE, user.id, {
      path: "/",
      maxAge: AUTH_SESSION_EXPIRES_IN_SECONDS,
      httpOnly: false,
      sameSite: "lax",
      secure,
    });
  }

  const verifiedUser: SessionUser | null | undefined = verify ? toSessionUser(user) : undefined;
  if (verifiedUser !== undefined) {
    if (!trySetVerifiedUserHeader(req.headers, verifiedUser)) {
      logError({ route: "proxy verified-user encode", error: "oversized identity" });
    }
    next = withCarriedHeaders(req, next);
  }

  return {
    response: next,
    verifiedUser,
    sessionRefreshed,
    hasSession: true,
    sessionStatus: status,
  };
}

export async function refreshSessionAndVerify(
  req: NextRequest,
  response: NextResponse,
  verify: boolean,
): Promise<SessionRefreshResult> {
  const cookie = matchSessionCookie(req);
  if (!cookie) {
    if (req.cookies.has(VIEWER_COOKIE)) clearCookie(response, VIEWER_COOKIE);
    return {
      response,
      verifiedUser: undefined,
      sessionRefreshed: false,
      hasSession: false,
      sessionStatus: null,
    };
  }

  let res: Awaited<ReturnType<typeof fetchSessionStatus>>;
  try {
    res = await fetchSessionStatus({ requestHeaders: req.headers });
  } catch (error) {
    logError({ route: "proxy session lookup", request: req, error });
    return {
      response,
      verifiedUser: undefined,
      sessionRefreshed: false,
      hasSession: true,
      sessionStatus: null,
    };
  }

  if (!res.ok || !res.data) {
    return {
      response,
      verifiedUser: undefined,
      sessionRefreshed: false,
      hasSession: true,
      sessionStatus: null,
    };
  }

  const sessionRefreshed = appendUpstreamSetCookies(response, res.setCookies);
  if (!res.data.user) {
    clearAuthCookies(req, response);
    return {
      response,
      verifiedUser: null,
      sessionRefreshed,
      hasSession: false,
      sessionStatus: res.data,
    };
  }

  return applyAuthenticatedSession(req, response, res.data, verify, sessionRefreshed);
}
