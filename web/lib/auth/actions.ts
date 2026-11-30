"use server";

import { cookies, headers } from "next/headers";
import { redirect } from "next/navigation";

import { logError } from "@/lib/observability/server-log";
import {
  getConfiguredOrigin,
  getProtoHost,
  isAllowedOrigin,
} from "@/lib/security/origin";
import { callAuthService, forwardSetCookies } from "./auth-service-client";
import {
  isAuthConfigured,
  sessionCookieNames,
  VIEWER_COOKIE,
} from "./env";
import { deleteSessionRecord, findLiveSession, sessionTokenFromCookieHeader } from "./session-store";
import { isSafeReturnPath } from "./safe-path";
import { OAUTH_PROVIDERS, type OAuthProvider } from "./providers";

/**
 * OAuth entry points (BRAWUKA-1082: the standalone auth service owns PKCE,
 * the state cookie, and the callback). The web action only picks the safe
 * return path, forwards the browser's cookie jar, and copies the service's
 * cookies back so the round-trip stays first-party.
 */

// Registry lives in ./providers (BRAWUKA-789) so the server action, the
// config schema, and the client env channel share one provider list.
export type { OAuthProvider } from "./providers";

/**
 * Error values are stable CODES, never provider strings — the UI maps them to
 * localized copy (auth-error-message.tsx), so no raw English provider text
 * reaches a bilingual surface (issue #103). The provider detail goes to the
 * server log instead.
 */
export type AuthActionState = {
  error?: "invalid_provider" | "not_configured" | "provider_start_failed" | "signout_failed";
  success?: boolean;
};

/** Client hints worth carrying on the internal hop (rate limit + session audit). */
function clientHintHeaders(requestHeaders: Headers): Record<string, string> {
  const headers: Record<string, string> = {};
  const ip = requestHeaders.get("cf-connecting-ip");
  const userAgent = requestHeaders.get("user-agent");
  if (ip) headers["cf-connecting-ip"] = ip;
  if (userAgent) headers["user-agent"] = userAgent;
  return headers;
}

function validateProvider(value: FormDataEntryValue | null): value is OAuthProvider {
  return (
    typeof value === "string" &&
    (OAUTH_PROVIDERS as readonly string[]).includes(value)
  );
}

/**
 * Post-login destination. The OAuth redirect URI is `/auth/callback` (owned
 * by the auth service contract); `callbackURL` is the app page the browser
 * lands on after the session is established.
 */
async function getReturnUrl(nextPath?: string): Promise<string | null> {
  const requestHeaders = await headers();
  const originHeader = requestHeaders.get("origin");
  const requestOrigin = originHeader ? (isAllowedOrigin(originHeader) ? originHeader : null) : getProtoHost(requestHeaders);
  const origin =
    requestOrigin && isAllowedOrigin(requestOrigin)
      ? requestOrigin
      : (() => {
          const configured = getConfiguredOrigin();
          return configured && isAllowedOrigin(configured) ? configured : null;
        })();
  if (!origin) return null;
  return `${origin}${isSafeReturnPath(nextPath) ? nextPath : "/"}`;
}

export async function signIn(
  _prevState: AuthActionState | undefined,
  formData: FormData,
): Promise<AuthActionState> {
  const provider = formData.get("provider");
  if (!validateProvider(provider)) {
    return { error: "invalid_provider" };
  }

  if (!isAuthConfigured()) {
    return { error: "not_configured" };
  }

  const next = formData.get("next");
  const nextPath = typeof next === "string" ? next : undefined;

  const callbackURL = await getReturnUrl(nextPath);
  if (!callbackURL) {
    return { error: "not_configured" };
  }
  const errorCallbackURL = `${new URL(callbackURL).origin}/auth/error`;

  const requestHeaders = await headers();
  const cookieStore = await cookies();
  let url: string | undefined;
  try {
    const response = await callAuthService("/api/auth/sign-in/social", {
      method: "POST",
      headers: {
        "content-type": "application/json",
        // Better Auth validates Origin on POST. A server action normally
        // carries the browser's Origin; fall back to the trusted return
        // origin if a client omitted it.
        origin: requestHeaders.get("origin") ?? new URL(callbackURL).origin,
        ...(requestHeaders.get("cookie") ? { cookie: requestHeaders.get("cookie")! } : {}),
        ...clientHintHeaders(requestHeaders),
      },
      body: JSON.stringify({
        provider,
        callbackURL,
        errorCallbackURL,
      }),
    });
    forwardSetCookies(response, cookieStore);
    if (response.ok) {
      const data = (await response.json().catch(() => null)) as { url?: string } | null;
      url = data?.url;
    } else {
      logError({ route: "auth signIn OAuth", error: `auth service ${response.status}` });
    }
  } catch (error) {
    logError({ route: "auth signIn OAuth", error });
    return { error: "provider_start_failed" };
  }

  if (!url) {
    logError({ route: "auth signIn OAuth", error: "no authorization URL" });
    return { error: "provider_start_failed" };
  }

  redirect(url);
}

export async function signOut(
  _prevState: AuthActionState | undefined,
  _formData: FormData,
): Promise<AuthActionState> {
  // State and payload are required by useActionState but unused here.
  void _prevState;
  void _formData;

  const requestHeaders = await headers();
  const cookieStore = await cookies();
  const fallbackOrigin = (() => {
    const configured = getConfiguredOrigin();
    if (configured && isAllowedOrigin(configured)) return configured;
    const protoHost = getProtoHost(requestHeaders);
    return protoHost && isAllowedOrigin(protoHost) ? protoHost : null;
  })();
  let serviceSignedOut = false;
  try {
    const response = await callAuthService("/api/auth/sign-out", {
      method: "POST",
      headers: {
        origin: requestHeaders.get("origin") ?? fallbackOrigin ?? "",
        ...(requestHeaders.get("cookie") ? { cookie: requestHeaders.get("cookie")! } : {}),
        ...clientHintHeaders(requestHeaders),
      },
    });
    if (response.ok) {
      forwardSetCookies(response, cookieStore);
      serviceSignedOut = true;
    } else {
      logError({ route: "auth signOut", error: `auth service ${response.status}` });
    }
  } catch (error) {
    // Sign-out must never depend on the auth service being reachable: a user
    // stranded with a live browser session when the container is down is a
    // security bug, not an availability trade-off.
    logError({ route: "auth signOut fallback", error });
  }

  if (!serviceSignedOut) {
    const token = sessionTokenFromCookieHeader(requestHeaders.get("cookie"));
    if (token) {
      try {
        const session = await findLiveSession(token);
        if (session) await deleteSessionRecord(session.id);
      } catch (error) {
        logError({ route: "auth signOut local delete", error });
      }
    }
    for (const name of sessionCookieNames()) cookieStore.delete(name);
  }

  // The auth service clears its session cookie; the viewer tag is ours and is
  // not HttpOnly, so the client cache key must be dropped explicitly.
  cookieStore.delete(VIEWER_COOKIE);

  // The client clears the TanStack Query cache and IndexedDB persister after
  // receiving this success state, then redirects home.
  return { success: true };
}
