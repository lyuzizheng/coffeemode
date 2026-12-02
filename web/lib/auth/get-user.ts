import "server-only";

import { headers } from "next/headers";

import { fetchSessionStatus } from "@/lib/api-client";
import { logError } from "@/lib/observability/server-log";
import { canVerifySessions } from "./env";
import { toSessionUser, type SessionUser } from "./session-user";

export type { SessionUser } from "./session-user";
export { toSessionUser } from "./session-user";

/**
 * Returns the currently signed-in session user, or null when the request has
 * no live session.
 *
 * Delegates session verification to `GET ${API_SERVICE_URL}/api/session` so
 * the Next.js server holds zero direct Postgres connections.
 */
export async function getCurrentUser(): Promise<SessionUser | null> {
  if (!canVerifySessions()) return null;
  try {
    const requestHeaders = await headers();
    if (!requestHeaders.get("cookie")) return null;
    const res = await fetchSessionStatus({ requestHeaders });
    if (!res.ok || !res.data?.user) return null;
    return toSessionUser(res.data.user);
  } catch (e) {
    // Upstream blips must not crash public SSR pages: degrade to anonymous.
    logError({ route: "getCurrentUser", error: e });
    return null;
  }
}
