import {
  callAuthService,
  clientHintHeaders,
  responseSetCookies,
} from "@/lib/auth/auth-service-client";
import { OAUTH_PROVIDERS, type OAuthProvider } from "@/lib/auth/providers";
import { isSafeReturnPath } from "@/lib/auth/safe-path";
import { logError } from "@/lib/observability/server-log";
import { getRedirectOrigin, isSameOrigin } from "@/lib/security/origin";

export const runtime = "nodejs";

/**
 * Browser-facing OAuth start (BRAWUKA-1110).
 *
 * The browser must receive the auth service's state/PKCE cookie on a real
 * navigation response. A server action's `cookies().set()` copy is not that
 * response: the cookie never reached the callback, so Better Auth answered
 * `state_security_mismatch`. This route is the same-origin hop the sign-in form
 * posts to. It forwards to the auth service and puts the upstream `Set-Cookie`
 * headers on its own redirect, so the browser stores them directly.
 *
 * The redirect is 303, not 307: the form POST must become a GET to Google.
 * The safe return path and the allowed-origin check stay server-side.
 */
const AUTH_START_PATH = "/api/auth/sign-in/social";
const AUTH_ERROR_LOCATION = "/?auth=error";

function isProvider(value: FormDataEntryValue | null): value is OAuthProvider {
  return typeof value === "string" && (OAUTH_PROVIDERS as readonly string[]).includes(value);
}

/** Fail closed on anything the browser must not navigate to. */
function isAuthorizationUrl(value: unknown): value is string {
  if (typeof value !== "string") return false;
  try {
    return new URL(value).protocol === "https:";
  } catch {
    return false;
  }
}

function redirect(location: string, setCookies: string[] = []): Response {
  const headers = new Headers({ location, "cache-control": "no-store" });
  for (const cookie of setCookies) headers.append("set-cookie", cookie);
  return new Response(null, { status: 303, headers });
}

export async function POST(request: Request): Promise<Response> {
  if (!isSameOrigin(request)) return new Response(null, { status: 403 });

  const form = await request.formData().catch(() => null);
  const provider = form?.get("provider") ?? null;
  if (!isProvider(provider)) return new Response(null, { status: 400 });

  const origin = getRedirectOrigin(request);
  if (!origin) return new Response(null, { status: 503 });

  const next = form?.get("next");
  const returnPath = typeof next === "string" && isSafeReturnPath(next) ? next : "/";
  const callbackURL = `${origin}${returnPath}`;
  const errorCallbackURL = `${origin}/auth/error`;

  try {
    const upstream = await callAuthService(AUTH_START_PATH, {
      method: "POST",
      headers: {
        "content-type": "application/json",
        // Better Auth validates Origin on POST. A form navigation always
        // carries one; fall back to the resolved site origin.
        origin: request.headers.get("origin") ?? origin,
        ...(request.headers.get("cookie") ? { cookie: request.headers.get("cookie")! } : {}),
        ...clientHintHeaders(request.headers),
      },
      body: JSON.stringify({ provider, callbackURL, errorCallbackURL }),
    });
    if (!upstream.ok) {
      logError({ route: "auth sign-in start", error: `auth service ${upstream.status}` });
      return redirect(AUTH_ERROR_LOCATION);
    }
    const data = (await upstream.json().catch(() => null)) as { url?: unknown } | null;
    if (!isAuthorizationUrl(data?.url)) {
      logError({ route: "auth sign-in start", error: "no authorization URL" });
      return redirect(AUTH_ERROR_LOCATION);
    }
    // The state cookie is the whole point: copy it verbatim, never rebuild it.
    return redirect(data.url, responseSetCookies(upstream.headers));
  } catch (error) {
    logError({ route: "auth sign-in start", error });
    return redirect(AUTH_ERROR_LOCATION);
  }
}
