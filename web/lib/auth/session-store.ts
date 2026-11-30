import "server-only";

import { query } from "@/lib/db/postgres";
import {
  AUTH_SESSION_EXPIRES_IN_SECONDS,
  AUTH_SESSION_UPDATE_AGE_SECONDS,
  sessionCookieNames,
} from "./env";

/**
 * Shared session-row lookup (BRAWUKA-1082).
 *
 * The auth service issues `cm_auth.session_token`; the web app and the proxy
 * verify the same opaque token against `auth_session`. One module answers
 * "is this token live" for both, so the refresh rules cannot drift.
 */

export interface SessionRecord {
  id: string;
  expiresAt: Date;
  updatedAt: Date;
  userId: string;
  email: string;
  name: string;
  image: string | null;
}

/**
 * Strip the Better Auth signature suffix (`<token>.<base64 signature>`) from
 * one session cookie value.
 *
 * Verification is a row lookup, not a signature check: the signing secret
 * stays in the auth container. A forged suffix cannot name a row that does
 * not exist.
 */
export function sessionTokenFromCookieValue(value: string): string {
  const dot = value.lastIndexOf(".");
  return dot > 0 ? value.slice(0, dot) : value;
}

/** Extract the session token from a Cookie header. */
export function sessionTokenFromCookieHeader(header: string | null | undefined): string | null {
  if (!header) return null;
  const names = sessionCookieNames();
  for (const pair of header.split(";")) {
    const eq = pair.indexOf("=");
    if (eq < 0) continue;
    const name = pair.slice(0, eq).trim();
    if (!names.includes(name)) continue;
    const raw = pair.slice(eq + 1).trim();
    if (!raw) continue;
    let value = raw;
    try {
      value = decodeURIComponent(raw);
    } catch {
      // Not percent-encoded — use as-is.
    }
    return sessionTokenFromCookieValue(value);
  }
  return null;
}

const SELECT_SESSION_SQL = `
  select s.id, s.expires_at, s.updated_at, s.user_id,
         u.email, u.name, u.image
    from auth_session s
    join auth_user u on u.id = s.user_id
   where s.token = $1
`;

/**
 * Find a live session. An expired row is deleted and reported as absent, so a
 * stale cookie cannot keep a request authenticated.
 */
export async function findLiveSession(token: string): Promise<SessionRecord | null> {
  const { rows } = await query<{
    id: string;
    expires_at: Date;
    updated_at: Date;
    user_id: string;
    email: string;
    name: string;
    image: string | null;
  }>(SELECT_SESSION_SQL, [token]);
  const row = rows[0];
  if (!row) return null;
  if (new Date(row.expires_at).getTime() <= Date.now()) {
    await query("delete from auth_session where id = $1", [row.id]).catch(() => {});
    return null;
  }
  return {
    id: row.id,
    expiresAt: new Date(row.expires_at),
    updatedAt: new Date(row.updated_at),
    userId: row.user_id,
    email: row.email,
    name: row.name,
    image: row.image,
  };
}

/**
 * Refresh a live session at most once per `updateAge`. Returns the new expiry
 * when a write happened, else null.
 */
export async function refreshSessionIfDue(session: SessionRecord): Promise<Date | null> {
  if (Date.now() - session.updatedAt.getTime() < AUTH_SESSION_UPDATE_AGE_SECONDS * 1000) {
    return null;
  }
  const expiresAt = new Date(Date.now() + AUTH_SESSION_EXPIRES_IN_SECONDS * 1000);
  const { rowCount } = await query(
    "update auth_session set expires_at = $2, updated_at = now() where id = $1",
    [session.id, expiresAt],
  );
  return (rowCount ?? 0) > 0 ? expiresAt : null;
}

/** Delete one session row (sign-out / refusal). */
export async function deleteSessionRecord(sessionId: string): Promise<void> {
  await query("delete from auth_session where id = $1", [sessionId]);
}
