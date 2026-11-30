import "server-only";

import { headers } from "next/headers";

import { logError } from "@/lib/observability/server-log";
import { canVerifySessions } from "./env";
import { findLiveSession, sessionTokenFromCookieHeader } from "./session-store";
import { toSessionUser, type SessionUser } from "./session-user";

export type { SessionUser } from "./session-user";
export { toSessionUser } from "./session-user";

/**
 * Returns the currently signed-in session user, or null when the request has
 * no live session.
 *
 * Verification is one indexed read of the shared `auth_session` row; the auth
 * service does not need to be reachable for a read path. Because the row is
 * read on every call (no cookie cache), a revoked session is refused on the
 * next request (BRAWUKA-970).
 */
export async function getCurrentUser(): Promise<SessionUser | null> {
  if (!canVerifySessions()) return null;
  try {
    const token = sessionTokenFromCookieHeader((await headers()).get("cookie"));
    if (!token) return null;
    const session = await findLiveSession(token);
    if (!session) return null;
    return toSessionUser({
      id: session.userId,
      email: session.email,
      name: session.name,
      image: session.image,
    });
  } catch (e) {
    // Database blips must not crash public API routes. Route handlers treat a
    // null user as an unauthenticated caller and continue with rate-limited
    // anonymous behavior.
    logError({ route: "getCurrentUser", error: e });
    return null;
  }
}
