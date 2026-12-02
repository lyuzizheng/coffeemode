import { NextResponse } from "next/server";
import { jsonError } from "./json-error";

/**
 * Origin and CSRF validation for mutating HTTP requests (Issues #208, #218).
 *
 * Single source of truth for host allowlisting across auth actions and
 * mutating route handlers. Checks `Sec-Fetch-Site`, `Origin`, and `Referer`
 * headers to protect cookie-authenticated sessions from cross-site request forgery.
 */

const ALLOWED_SCHEMES = ["http:", "https:"];
const LOCALHOST_HOSTNAMES = new Set(["localhost", "127.0.0.1", "::1", "[::1]"]);

/** Returns the normalized origin from NEXT_PUBLIC_SITE_URL or null if not configured. */
export function getConfiguredOrigin(): string | null {
  const raw = process.env.NEXT_PUBLIC_SITE_URL;
  if (!raw) return null;
  try {
    const url = new URL(raw);
    if (!ALLOWED_SCHEMES.includes(url.protocol)) return null;
    return url.origin;
  } catch {
    // Benign: invalid NEXT_PUBLIC_SITE_URL format returns null.
    return null;
  }
}

/** Parses a host allowlist entry (e.g. "staging.cafemood.app:3000" or "https://staging.cafemood.app"). */
export function parseAllowlistEntry(entry: string): { host: string; hostname: string } | null {
  let hostPart = entry;

  if (entry.includes("://") || entry.startsWith("//")) {
    try {
      hostPart = new URL(entry.startsWith("//") ? `http:${entry}` : entry).host;
    } catch {
      // Benign: invalid URL syntax in allowlist entry returns null.
      return null;
    }
  }

  if (!hostPart || /[/?#]/.test(hostPart)) return null;

  try {
    const url = new URL(`http://${hostPart}`);
    return { host: url.host.toLowerCase(), hostname: url.hostname.toLowerCase() };
  } catch {
    // Benign: host part cannot form a valid HTTP URL returns null.
    return null;
  }
}

/**
 * Computes the set of allowed hosts from NEXT_PUBLIC_SITE_URL and
 * NEXT_PUBLIC_ALLOWED_HOSTS.
 */
export function getAllowedHosts(): Set<string> {
  const allowed = new Set<string>();

  const configured = getConfiguredOrigin();
  if (configured) {
    try {
      allowed.add(new URL(configured).host.toLowerCase());
    } catch {
      // Malformed configured origin is ignored.
    }
  }

  const extra = process.env.NEXT_PUBLIC_ALLOWED_HOSTS;
  if (extra) {
    for (const entry of extra.split(",")) {
      const parsed = parseAllowlistEntry(entry.trim());
      if (parsed) allowed.add(parsed.host);
    }
  }

  return allowed;
}

/** Checks whether a host/hostname is allowed by configuration or localhost fallback. */
function isAllowedHost(host: string, hostname?: string): boolean {
  const cleanHost = host.toLowerCase();
  const cleanHostname = (hostname ?? cleanHost.split(":")[0]).toLowerCase();
  const allowed = getAllowedHosts();
  if (allowed.size > 0) {
    return allowed.has(cleanHost);
  }
  return LOCALHOST_HOSTNAMES.has(cleanHostname);
}

/** Checks whether a full origin string (protocol + host) is allowed. */
export function isAllowedOrigin(origin: string): boolean {
  let url: URL;
  try {
    url = new URL(origin);
  } catch {
    // Benign: malformed origin string is not allowed.
    return false;
  }
  if (!ALLOWED_SCHEMES.includes(url.protocol)) return false;
  return isAllowedHost(url.host, url.hostname);
}

/** Reconstructs proto + host origin for OAuth redirects. */
export function getProtoHost(requestHeaders: Headers): string | null {
  // `x-forwarded-proto` is trusted (ADR-0009: Cloudflare's edge overwrites it and
  // Traefik deletes then re-sets it), and it can only influence the scheme.
  const rawProto = requestHeaders.get("x-forwarded-proto");
  const proto = rawProto === "http" ? "http" : "https";
  // BRAWUKA-282 P1-1: `host` only — `x-forwarded-host` is client-injectable
  // on every deployment here (no edge strips it; Cloudflare never sets it,
  // see `site-origin.ts`) and must never feed origin decisions. Callers
  // (auth actions) additionally require the result to pass `isAllowedOrigin`.
  const host = requestHeaders.get("host");
  if (!host) return null;

  const cleanHost = host.replace(/^https?:\/\//, "");
  if (!cleanHost) return null;

  try {
    const url = new URL(`${proto}://${cleanHost}`);
    if (!ALLOWED_SCHEMES.includes(url.protocol)) return null;
    return url.origin;
  } catch {
    // Benign: malformed proto/host URL returns null.
    return null;
  }
}

/**
 * Resolves the public origin to redirect the browser to (BRAWUKA-558).
 *
 * `new URL(request.url).origin` is NOT usable: behind the staging proxy the
 * standalone server sees an internal URL (`http://0.0.0.0:3000`), so every
 * redirect built on it lands on a dead address. The sign-in route
 * (`app/auth/sign-in/route.ts`) resolves the OAuth callback origin through
 * this function, in this order:
 *
 * 1. `x-forwarded-proto` + `host` when the host is allowlisted — preserves
 *    the host the user actually landed on (e.g. an allowlisted preview).
 * 2. `NEXT_PUBLIC_SITE_URL` (always allowlisted) — the canonical fallback.
 * 3. null — callers emit a relative `Location` instead of trusting
 *    `request.url`'s origin.
 *
 * `x-forwarded-host` is never consulted (BRAWUKA-282 P1-1: client-injectable,
 * no edge strips it). Proto defaults to the request's own scheme for loopback
 * (local dev has no TLS) and https otherwise (production edges terminate TLS).
 */
export function getRedirectOrigin(request: Request): string | null {
  const rawHost = request.headers.get("host");
  if (rawHost) {
    try {
      const hostUrl = new URL(`http://${rawHost.replace(/^https?:\/\//, "")}`);
      if (isAllowedHost(hostUrl.host, hostUrl.hostname)) {
        const forwardedProto = request.headers.get("x-forwarded-proto");
        const proto = forwardedProto === "http" || forwardedProto === "https"
          ? forwardedProto
          : LOCALHOST_HOSTNAMES.has(hostUrl.hostname) &&
              new URL(request.url).protocol === "http:"
            ? "http"
            : "https";
        return `${proto}://${hostUrl.host}`;
      }
    } catch {
      // Benign: malformed Host header falls through to the configured origin.
    }
  }
  return getConfiguredOrigin();
}

/**
 * Redirects to an internal `path` on the resolved public origin. When no
 * origin can be resolved (no `host` header, nothing configured) the response
 * carries a relative `Location` — always better than `request.url`'s origin,
 * which may be a dead internal address. `path` must be a safe internal path
 * (see `isSafeReturnPath`); callers pass literals or gated values.
 */
export function redirectToPath(
  request: Request,
  path: string,
  status: 302 | 307 | 308 = 307,
): NextResponse {
  const origin = getRedirectOrigin(request);
  if (origin) {
    return NextResponse.redirect(new URL(path, origin), status);
  }
  return new NextResponse(null, { status, headers: { location: path } });
}

/**
 * Checks whether an incoming request matches the expected origin.
 *
 * 1. Rejects if modern browser `Sec-Fetch-Site` is `cross-site`.
 * 2. Compares `Origin` header against request host and allowlist.
 * 3. Falls back to `Referer` header if `Origin` is omitted.
 * 4. Allows requests without `Origin` or `Referer` (e.g. non-browser API client).
 */
export function isSameOrigin(request: Request): boolean {
  // 1. Inspect Sec-Fetch-Site if provided by modern browsers
  const secFetchSite = request.headers.get("sec-fetch-site");
  if (secFetchSite === "cross-site") {
    return false;
  }

  // 2. Compare against `host` + the configured allowlist. Never consult
  // `x-forwarded-host`: a forged `Origin: https://evil` +
  // `X-Forwarded-Host: evil` pair must not pass as same-origin.
  const host = request.headers.get("host");

  const origin = request.headers.get("origin");
  if (origin) {
    try {
      const originUrl = new URL(origin);
      if (!ALLOWED_SCHEMES.includes(originUrl.protocol)) {
        return false;
      }
      if (host && originUrl.host.toLowerCase() === host.toLowerCase()) {
        return true;
      }
      return isAllowedHost(originUrl.host, originUrl.hostname);
    } catch {
      // Malformed Origin header
      return false;
    }
  }

  // 3. Fallback: inspect Referer header if Origin is absent
  const referer = request.headers.get("referer");
  if (referer) {
    try {
      const refererUrl = new URL(referer);
      if (!ALLOWED_SCHEMES.includes(refererUrl.protocol)) {
        return false;
      }
      if (host && refererUrl.host.toLowerCase() === host.toLowerCase()) {
        return true;
      }
      return isAllowedHost(refererUrl.host, refererUrl.hostname);
    } catch {
      // Benign: malformed Referer header cannot match allowed origin.
      return false;
    }
  }

  // 4. If no Origin or Referer and not Sec-Fetch-Site: cross-site -> allow (e.g. non-browser API client)
  return true;
}

/**
 * Helper that returns a 403 Response if the request is cross-origin, or null if allowed.
 * `requestId` (resolved by the route wrapper) keeps the envelope on the
 * request's single correlation id.
 */
export function requireSameOrigin(request: Request, requestId?: string): NextResponse | null {
  if (!isSameOrigin(request)) {
    return jsonError("forbidden_origin", {
      status: 403,
      message: "cross-origin request forbidden",
      request,
      requestId,
    });
  }
  return null;
}
