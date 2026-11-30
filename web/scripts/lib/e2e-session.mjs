/**
 * E2E session minting against the real E2E database (BRAWUKA-704, BRAWUKA-1082).
 *
 * A session is a real `auth_user` + `auth_session` row and the opaque
 * `cm_auth.session_token` cookie. There is no hosted-auth mock anymore: the
 * app verifies the same row a cutover writes, so a wrong cookie name or a
 * missing user fails at the real boundary.
 *
 * The DB URL is `E2E_DATABASE_URL` or `DATABASE_URL` (the seeded fixture DB).
 */
import { randomUUID } from "node:crypto";
import pg from "pg";
import { assert } from "./gate-assert.mjs";

export const AUTH_SESSION_COOKIE = "cm_auth.session_token";
const DEFAULT_DATABASE_URL = "postgres://coffeemode:coffeemode@localhost:5432/coffeemode";

/** The seeded E2E database every gate mints sessions against. */
export function e2eDatabaseUrl() {
  return process.env.E2E_DATABASE_URL ?? process.env.DATABASE_URL ?? DEFAULT_DATABASE_URL;
}

function defaultEmail(userId) {
  return `e2e-${userId}@coffeemode.test`;
}

/**
 * Mint a session row for `userId` and return the cookie to plant in the
 * browser context. Creates the `auth_user` row when the fixture did not.
 *
 * @param {string} _unusedDbUrl kept for call-site compatibility (the DB URL is env-owned)
 * @param {string} userId
 * @param {string} [email]
 * @param {{ name?: string, expiresInSeconds?: number }} [options]
 */
export async function mintSession(_unusedDbUrl, userId, email = defaultEmail(userId), options = {}) {
  const client = new pg.Client({ connectionString: e2eDatabaseUrl() });
  try {
    await client.connect();
    await client.query(
      `insert into auth_user (id, name, email, email_verified)
       values ($1, $2, $3, true)
       on conflict (id) do update
         set name = excluded.name, email = excluded.email`,
      [userId, options.name ?? email.split("@")[0], email],
    );
    const token = randomUUID();
    await client.query(
      `insert into auth_session (id, expires_at, token, user_id)
       values ($1, now() + ($2 || ' seconds')::interval, $3, $4)`,
      [randomUUID(), String(options.expiresInSeconds ?? 3600), token, userId],
    );
    return { name: AUTH_SESSION_COOKIE, value: token };
  } catch {
    return null;
  } finally {
    await client.end().catch(() => {});
  }
}

/** Query helpers for gates that need a second session or an expired one. */
export async function mintExpiredSession(userId, email = defaultEmail(userId)) {
  return mintSession(null, userId, email, { expiresInSeconds: -60 });
}

/**
 * Fail fast when the planted session did not land (wrong cookie name, expired
 * row, DB not seeded). Probes an auth-required read: 401 is the contract's
 * anonymous answer. The navigations prompt no longer qualifies — it answers
 * guests with 200 (BRAWUKA-818).
 */
export async function assertSessionLanded({ base, request, label }) {
  const probe = await request.get(`${base}/api/profile/cafes`, {
    headers: { Origin: base },
  });
  assert(
    probe.status() !== 401,
    `${label}: session cookie did not land (auth probe at ${base} returned 401) — ` +
      `E2E database ${process.env.E2E_DATABASE_URL ?? process.env.DATABASE_URL ?? "(default)"} ` +
      `must hold the auth_user/auth_session row the cookie names`,
  );
}
