import { authServiceUrl } from "@/lib/auth/auth-service-client";
import { logError } from "@/lib/observability/server-log";
import { jsonError } from "@/lib/security/json-error";

export const runtime = "nodejs";
export const dynamic = "force-dynamic";

/**
 * Same-origin passthrough to the standalone auth service (BRAWUKA-1082).
 *
 * This handler is the deployed path for `/api/auth/*`: the auth-only Compose
 * project has no Traefik router and no published port (BRAWUKA-1093), so the
 * browser reaches the auth service only through this route, which forwards to
 * `AUTH_SERVICE_URL` (`http://auth-<env>:3001`). It forwards method, query,
 * body, cookies, and every `Set-Cookie` unchanged, so the browser sees one
 * origin either way.
 *
 * The route sits outside `apiRoute()` on purpose: the auth service owns the
 * wire contract, status codes, and cookie writes, and the wrapper would
 * double-parse bodies and add a product rate limit to OAuth callbacks.
 * `check-route-guards.mjs` carries a documented exemption.
 */
async function forward(request: Request): Promise<Response> {
  const base = authServiceUrl();
  if (!base) return jsonError("internal_error", { status: 503 });
  try {
    const url = new URL(request.url);
    const target = `${base}${url.pathname}${url.search}`;
    const headers = new Headers(request.headers);
    headers.delete("host");
    const init: RequestInit & { duplex?: "half" } = {
      method: request.method,
      headers,
      redirect: "manual",
      cache: "no-store",
    };
    if (request.method !== "GET" && request.method !== "HEAD") {
      init.body = request.body;
      init.duplex = "half";
    }
    const upstream = await fetch(target, init);
    const responseHeaders = new Headers();
    upstream.headers.forEach((value, name) => {
      if (name.toLowerCase() !== "set-cookie") responseHeaders.set(name, value);
    });
    for (const cookie of upstream.headers.getSetCookie?.() ?? []) {
      responseHeaders.append("set-cookie", cookie);
    }
    return new Response(upstream.body, { status: upstream.status, headers: responseHeaders });
  } catch (error) {
    logError({ route: `${request.method} /api/auth`, error });
    return jsonError("internal_error", { status: 500 });
  }
}

export const GET = forward;
export const POST = forward;
export const PUT = forward;
export const PATCH = forward;
export const DELETE = forward;
