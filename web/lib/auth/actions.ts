"use server";

import { cookies, headers } from "next/headers";

import { apiFetch } from "@/lib/api-client";
import { logError } from "@/lib/observability/server-log";
import {
  getConfiguredOrigin,
  getProtoHost,
  isAllowedOrigin,
} from "@/lib/security/origin";
import { callAuthService, clientHintHeaders, forwardSetCookies } from "./auth-service-client";
import { sessionCookieNames, VIEWER_COOKIE } from "./env";

/**
 * Sign-out entry point (BRAWUKA-1082: the standalone auth service owns the
 * session). Sign-IN lives in `app/auth/sign-in/route.ts` (BRAWUKA-1110): the
 * browser must receive the auth service's state cookie on a navigation
 * response, which a server action cannot guarantee.
 *
 * Sign-out calls `auth-service` to revoke the session and always clears the
 * browser cookies locally, so the very next request is anonymous even if the
 * auth service is unreachable.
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
  const origin = requestHeaders.get("origin") ?? fallbackOrigin;
  let revoked = false;
  try {
    const response = await callAuthService("/api/auth/sign-out", {
      method: "POST",
      headers: {
        origin: origin ?? "",
        ...(requestHeaders.get("cookie") ? { cookie: requestHeaders.get("cookie")! } : {}),
        ...clientHintHeaders(requestHeaders),
      },
    });
    if (response.ok) {
      forwardSetCookies(response, cookieStore);
      revoked = true;
    } else {
      logError({ route: "auth signOut", error: `auth service ${response.status}` });
    }
  } catch (error) {
    // Sign-out must never depend on the auth service being reachable: clear
    // the browser cookies below so the user is not stranded in a signed-in UI.
    logError({ route: "auth signOut fallback", error });
  }

  if (!revoked && requestHeaders.get("cookie")) {
    try {
      await apiFetch("/api/session", {
        method: "DELETE",
        ...(origin ? { headers: { origin } } : {}),
        requestHeaders,
      });
    } catch (error) {
      logError({ route: "auth signOut api-service fallback", error });
    }
  }

  // The browser must not keep a session cookie whatever the service copy did.
  // `delete()` omits attributes, and a `__Secure-` name without `Secure` is
  // dropped by the browser — so clear every name explicitly with its flag.
  for (const name of sessionCookieNames()) {
    cookieStore.set(name, "", {
      path: "/",
      maxAge: 0,
      httpOnly: true,
      sameSite: "lax",
      secure: name.startsWith("__Secure-"),
    });
  }

  // The viewer tag is ours, not HttpOnly, so the client cache key must be
  // dropped explicitly. Its name carries no prefix; any Secure variant is the
  // same cookie.
  cookieStore.delete(VIEWER_COOKIE);

  // The client clears the TanStack Query cache and IndexedDB persister after
  // receiving this success state, then redirects home.
  return { success: true };
}
