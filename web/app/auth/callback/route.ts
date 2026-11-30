import { redirectToPath } from "@/lib/security/origin";

export const runtime = "nodejs";

/**
 * Legacy OAuth callback path (BRAWUKA-1082).
 *
 * Google console registrations and existing links point at
 * `https://<host>/auth/callback`. Better Auth handles the exchange at
 * `/api/auth/callback/google`; `socialProviders.google.redirectURI` keeps the
 * registered path, and this route forwards a real callback untouched so the
 * console needs no change at cutover.
 *
 * A stray visit (no `code`/`state`) is not an OAuth response: it lands on the
 * generic auth-error surface instead of waking the auth service.
 *
 * A relative Location keeps the public host: behind the deployment proxy
 * `request.url` names the internal listener (BRAWUKA-558).
 */
export async function GET(request: Request) {
  const { search } = new URL(request.url);
  const params = new URLSearchParams(search);
  if (!params.get("code") || !params.get("state")) {
    const error = params.get("error");
    return redirectToPath(
      request,
      error ? `/auth/error?error=${encodeURIComponent(error)}` : "/?auth=error",
      302,
    );
  }
  return new Response(null, {
    status: 307,
    headers: { location: `/api/auth/callback/google${search}`, "cache-control": "no-store" },
  });
}
