import { redirectToPath } from "@/lib/security/origin";
import { isBetaEnabled } from "@/lib/beta/config";

export const runtime = "nodejs";

/**
 * Provider/API error landing page (BRAWUKA-1082).
 *
 * Better Auth appends `?error=<code>` to the configured error URL. A refused
 * beta identity (`beta_not_allowed`, `no_email`) is not an auth outage: it
 * belongs on the beta surface with the refusal copy. Everything else keeps
 * the generic sign-in error banner.
 */
const BETA_REFUSALS = new Set(["beta_not_allowed", "no_email"]);

export async function GET(request: Request) {
  const { searchParams } = new URL(request.url);
  const error = searchParams.get("error") ?? "";
  const refused = isBetaEnabled() && BETA_REFUSALS.has(error);
  return redirectToPath(request, refused ? "/beta?denied=1" : "/?auth=error", 302);
}
