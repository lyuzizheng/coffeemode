import "server-only";

import { logError } from "@/lib/observability/server-log";
import { resolveAuthServiceUrl } from "./env";

/**
 * Thin client to the standalone auth service (BRAWUKA-1082).
 *
 * The service is reachable only on the internal network. The browser's
 * `/api/auth/*` calls reach it through the same-origin passthrough in
 * `app/api/auth/[...all]/route.ts`; server actions call it directly and copy
 * its `Set-Cookie` headers onto the browser response, so the state/session
 * cookies stay first-party.
 */
export function authServiceUrl(): string | null {
  return resolveAuthServiceUrl() ?? null;
}

/** Client hints worth carrying on the internal hop (rate limit + session audit). */
export function clientHintHeaders(requestHeaders: Headers): Record<string, string> {
  const headers: Record<string, string> = {};
  const ip = requestHeaders.get("cf-connecting-ip");
  const userAgent = requestHeaders.get("user-agent");
  if (ip) headers["cf-connecting-ip"] = ip;
  if (userAgent) headers["user-agent"] = userAgent;
  return headers;
}

export async function callAuthService(
  path: string,
  init: { method: string; headers?: HeadersInit; body?: string },
): Promise<Response> {
  const base = authServiceUrl();
  if (!base) throw new Error("AUTH_SERVICE_URL is not configured");
  return fetch(`${base}${path}`, {
    ...init,
    // Internal hop: never reuse a cached response or follow a redirect the
    // browser should see.
    cache: "no-store",
    redirect: "manual",
  });
}

/** Node/undici exposes `getSetCookie`; fall back to a safe split if absent. */
export function responseSetCookies(headers: Headers): string[] {
  const maybe = headers as Headers & { getSetCookie?: () => string[] };
  if (typeof maybe.getSetCookie === "function") return maybe.getSetCookie();
  const raw = headers.get("set-cookie");
  if (!raw) return [];
  return raw.split(/,(?=\s*[^;,]+=)/);
}

/** Structural subset of Next's cookie store used by this module. */
export interface CookieWriter {
  set(
    name: string,
    value: string,
    options?: {
      path?: string;
      maxAge?: number;
      expires?: Date;
      httpOnly?: boolean;
      secure?: boolean;
      sameSite?: "lax" | "strict" | "none";
      domain?: string;
    },
  ): unknown;
}

interface ParsedCookie {
  name: string;
  value: string;
  options: {
    path?: string;
    maxAge?: number;
    expires?: Date;
    httpOnly?: boolean;
    secure?: boolean;
    sameSite?: "lax" | "strict" | "none";
    domain?: string;
  };
}

function parseSameSite(raw: string): "lax" | "strict" | "none" | undefined {
  const value = raw.trim().toLowerCase();
  if (value === "lax" || value === "strict" || value === "none") return value;
  return undefined;
}

function applyCookieAttribute(
  options: ParsedCookie["options"],
  attribute: string,
): void {
  const [rawKey, ...rest] = attribute.split("=");
  const key = rawKey.trim().toLowerCase();
  const attrValue = rest.join("=").trim();
  switch (key) {
    case "path":
      options.path = attrValue || "/";
      break;
    case "max-age": {
      const parsed = Number.parseInt(attrValue, 10);
      if (Number.isFinite(parsed)) options.maxAge = parsed;
      break;
    }
    case "expires": {
      const parsed = new Date(attrValue);
      if (!Number.isNaN(parsed.getTime())) options.expires = parsed;
      break;
    }
    case "httponly":
      options.httpOnly = true;
      break;
    case "secure":
      options.secure = true;
      break;
    case "samesite":
      options.sameSite = parseSameSite(attrValue);
      break;
    case "domain":
      if (attrValue) options.domain = attrValue;
      break;
    default:
      break;
  }
}

/** Parse one `Set-Cookie` value. Unknown attributes are ignored. */
export function parseSetCookie(raw: string): ParsedCookie | null {
  const [pair, ...attributes] = raw.split(";");
  const eq = pair.indexOf("=");
  if (eq <= 0) return null;
  const name = pair.slice(0, eq).trim();
  const value = pair.slice(eq + 1).trim();
  if (!name) return null;
  const options: ParsedCookie["options"] = {};
  for (const attribute of attributes) applyCookieAttribute(options, attribute);
  return { name, value, options };
}

/** Copy every `Set-Cookie` from an auth-service response onto the browser. */
export function forwardSetCookies(response: Response, cookieStore: CookieWriter): void {
  for (const raw of responseSetCookies(response.headers)) {
    const parsed = parseSetCookie(raw);
    if (!parsed) continue;
    try {
      cookieStore.set(parsed.name, parsed.value, parsed.options);
    } catch (error) {
      // A cookie the response cannot carry (invalid name/options) must not
      // hide the auth result; log and continue so the redirect still happens.
      logError({ route: "auth forward cookie", error });
    }
  }
}
