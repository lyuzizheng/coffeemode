/**
 * Agent-QA session bootstrap (BRAWUKA-408, BRAWUKA-1082).
 *
 * Staging auth is local to the staging Postgres. A QA session is an
 * `auth_session` row plus its opaque `cm_auth.session_token` cookie — the
 * same row the production verifier reads. No hosted Auth Admin API, no
 * magic-link URL, and no token minted from a secret.
 *
 * Boundary: `STAGING_DATABASE_URL` is read ONLY in the runner's Node process.
 * It never reaches a prompt, a page, or the client bundle. The returned
 * object carries the user id, email, token (the cookie value), and cookie
 * name — never the connection string.
 */

import { createHash, randomUUID } from "node:crypto";
import pg from "pg";

import { AGENT_QA_REGULAR_EMAIL, buildFreshEmail, isProtectedPersona } from "./personas.mjs";
import { resolveAgentQaAuthEnv } from "./auth-env.mjs";

/** Cookie name for an HTTPS deployment (`__Secure-` prefix). */
export const AGENT_QA_SECURE_COOKIE = "__Secure-cm_auth.session_token";
export const AGENT_QA_COOKIE = "cm_auth.session_token";

/**
 * Cookie name the staging deployment writes. Staging is HTTPS, so production
 * sessions are `__Secure-` prefixed; a local run may override the base URL.
 *
 * @param {Record<string, string | undefined>} [env]
 */
export function agentQaCookieName(env = process.env) {
  const base = env.BETTER_AUTH_URL ?? env.NEXT_PUBLIC_SITE_URL ?? "";
  return base.startsWith("https://") ? AGENT_QA_SECURE_COOKIE : AGENT_QA_COOKIE;
}

/** Stable UUID from an address, so the regular persona keeps one identity. */
function uuidFromEmail(email) {
  const hex = createHash("sha256").update(email.toLowerCase()).digest("hex");
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-4${hex.slice(13, 16)}-a${hex.slice(17, 20)}-${hex.slice(20, 32)}`;
}

function displayNameFromEmail(email) {
  return email.split("@")[0].slice(0, 120);
}

/**
 * Ensure an `auth_user` row exists and return its id.
 *
 * @param {import("pg").Client} client
 * @param {string} email
 * @param {{ userId?: string, name?: string }} [options]
 * @returns {Promise<string>}
 */
async function ensureAuthUser(client, email, { userId, name } = {}) {
  const normalized = email.trim().toLowerCase();
  if (userId) {
    await client.query(
      `insert into auth_user (id, name, email, email_verified)
       values ($1, $2, $3, true)
       on conflict (id) do update set name = excluded.name, email = excluded.email`,
      [userId, name ?? displayNameFromEmail(normalized), normalized],
    );
    return userId;
  }
  const existing = await client.query("select id from auth_user where email = $1", [normalized]);
  if (existing.rows[0]?.id) return existing.rows[0].id;
  const id = uuidFromEmail(normalized);
  await client.query(
    `insert into auth_user (id, name, email, email_verified)
     values ($1, $2, $3, true)
     on conflict (email) do update set name = excluded.name`,
    [id, name ?? displayNameFromEmail(normalized), normalized],
  );
  return id;
}

/**
 * Mint one session row.
 *
 * @param {{ databaseUrl: string }} resolved
 * @param {{ email: string, userId?: string, name?: string, ttlSeconds?: number }} input
 * @returns {Promise<{ userId: string, email: string, token: string, cookieName: string }>}
 */
export async function mintAgentQaSession(
  resolved,
  { email, userId, name, ttlSeconds = 3600 },
) {
  const client = new pg.Client({ connectionString: resolved.databaseUrl });
  await client.connect();
  try {
    const normalized = email.trim().toLowerCase();
    const id = await ensureAuthUser(client, normalized, { userId, name });
    const token = randomUUID();
    await client.query(
      `insert into auth_session (id, expires_at, token, user_id)
       values ($1, now() + ($2 || ' seconds')::interval, $3, $4)`,
      [randomUUID(), String(ttlSeconds), token, id],
    );
    return { userId: id, email: normalized, token, cookieName: agentQaCookieName() };
  } finally {
    await client.end();
  }
}

/**
 * Delete one session (idempotent) and optionally the user it belongs to.
 *
 * @param {{ databaseUrl: string }} resolved
 * @param {{ token: string, userId?: string, deleteUser?: boolean }} input
 */
export async function deleteAgentQaSession(resolved, { token, userId, deleteUser = false }) {
  const client = new pg.Client({ connectionString: resolved.databaseUrl });
  await client.connect();
  try {
    await client.query("delete from auth_session where token = $1", [token]);
    if (deleteUser && userId) {
      await client.query("delete from auth_user where id = $1", [userId]);
    }
  } finally {
    await client.end();
  }
}

/**
 * Bootstrap a per-run fresh-persona session.
 *
 * @param {{ databaseUrl: string }} resolved
 * @param {string} runId run identifier (owns the fresh persona email)
 * @returns {Promise<{ userId: string, email: string, token: string, cookieName: string, dispose: () => Promise<void> }>}
 */
export async function bootstrapAgentQaFreshSession(resolved, runId) {
  const email = buildFreshEmail(runId);
  const session = await mintAgentQaSession(resolved, { email });
  return {
    ...session,
    dispose: () =>
      deleteAgentQaSession(resolved, {
        token: session.token,
        userId: session.userId,
        deleteUser: !isProtectedPersona(email),
      }),
  };
}

/**
 * Mint the persistent regular persona session (never deleted by cleanup).
 *
 * @param {{ databaseUrl: string }} resolved
 * @returns {Promise<{ userId: string, email: string, token: string, cookieName: string }>}
 */
export async function mintRegularPersonaSession(resolved) {
  return mintAgentQaSession(resolved, { email: AGENT_QA_REGULAR_EMAIL });
}

export { resolveAgentQaAuthEnv };
