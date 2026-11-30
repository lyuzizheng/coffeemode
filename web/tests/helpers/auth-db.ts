import { randomUUID } from "node:crypto";
import type { Client } from "pg";

/**
 * Auth fixtures for real-DB integration suites (BRAWUKA-1082).
 *
 * The hosted auth mock is gone. A test session is a real `auth_session` row
 * plus its `cm_auth.session_token` cookie; the production verifier reads the
 * same rows a cutover would create.
 */

export const TEST_AUTH_URL = "http://localhost:3000";
export const TEST_AUTH_SERVICE_URL = "http://localhost:3001";

/** Set the web-side auth env every suite that imports auth must see. */
export function setTestAuthEnv(): void {
  process.env.BETTER_AUTH_URL = TEST_AUTH_URL;
  process.env.AUTH_SERVICE_URL = TEST_AUTH_SERVICE_URL;
}

export interface SeedAuthUserInput {
  id: string;
  email: string;
  name?: string;
  image?: string | null;
  providerId?: string;
  accountId?: string;
}

/** Upsert one auth user and (optionally) one provider account. */
export async function seedAuthUser(
  db: Client,
  { id, email, name, image = null, providerId, accountId }: SeedAuthUserInput,
): Promise<void> {
  await db.query(
    `insert into auth_user (id, name, email, email_verified, image)
     values ($1, $2, $3, true, $4)
     on conflict (id) do update
       set name = excluded.name, email = excluded.email, image = excluded.image`,
    [id, name ?? email.split("@")[0], email.toLowerCase(), image],
  );
  if (providerId && accountId) {
    await db.query(
      `insert into auth_account (id, account_id, provider_id, user_id)
       values ($1, $2, $3, $4)
       on conflict (provider_id, account_id) do update set user_id = excluded.user_id`,
      [randomUUID(), accountId, providerId, id],
    );
  }
}

export interface SeedAuthSessionInput {
  userId: string;
  token: string;
  /** Absolute expiry in seconds from now. Default one hour. */
  expiresInSeconds?: number;
  /** Mark the row as just-updated (no refresh) or old (refresh due). */
  updatedSecondsAgo?: number;
}

/** Insert a live session row and return the token the cookie carries. */
export async function seedAuthSession(
  db: Client,
  { userId, token, expiresInSeconds = 3600, updatedSecondsAgo = 0 }: SeedAuthSessionInput,
): Promise<string> {
  await db.query(
    `insert into auth_session (id, expires_at, token, user_id, created_at, updated_at)
     values ($1, now() + ($2 || ' seconds')::interval, $3, $4,
             now() - ($5 || ' seconds')::interval, now() - ($5 || ' seconds')::interval)`,
    [randomUUID(), String(expiresInSeconds), token, userId, String(updatedSecondsAgo)],
  );
  return token;
}

/** Serialize a Cookie header for the session token. */
export function sessionCookieHeader(token: string, secure = false): string {
  return `${secure ? "__Secure-" : ""}cm_auth.session_token=${encodeURIComponent(token)}`;
}

/**
 * Serialize the cookie Better Auth actually writes: `<token>.<signature>`.
 * The web verifier strips the suffix and looks the token up; the signature
 * value is irrelevant to it (signing stays in the auth container).
 */
export function signedSessionCookieHeader(token: string, secure = false): string {
  return `${secure ? "__Secure-" : ""}cm_auth.session_token=${encodeURIComponent(`${token}.c2lnbmF0dXJl`)}`;
}

/** Serialize the non-authoritative cache-owner tag. */
export function viewerCookieHeader(userId: string): string {
  return `cm_viewer=${encodeURIComponent(userId)}`;
}
