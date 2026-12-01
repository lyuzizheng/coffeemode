/**
 * Database record helpers for the OAuth regression suite (BRAWUKA-1117).
 *
 * Every assertion here reads the tables Better Auth writes, not a mock: a
 * sign-in that "looks" complete in the browser but left no `auth_account`
 * link would pass a UI-only test and fail a real returning user.
 */
import { randomUUID } from "node:crypto";
import { assert } from "../gate-assert.mjs";
import { SESSION_COOKIE, sessionCookie, viewerCookie, waitForSignedIn } from "./browser.mjs";

/** First row of a query, or null. Shared by the checks' DB assertions. */
export async function scalar(db, sql, params = []) {
  const { rows } = await db.query(sql, params);
  return rows[0] ?? null;
}

/** Remove every auth/profile/allowlist row a previous run may have left. */
export async function resetIdentity(db, email) {
  await db.query(
    `with gone as (delete from auth_user where email = $1 returning id)
     delete from profiles where id in (select id from gone)`,
    [email],
  );
  await db.query("delete from beta_allowlist where email = $1", [email]);
}

/** Put an address on the beta allowlist (idempotent, un-revokes). */
export async function invite(db, email) {  await db.query(
    `insert into beta_allowlist (email, note) values ($1, 'auth e2e')
     on conflict (email) do update set note = excluded.note, revoked_at = null`,
    [email],
  );
}

/** Retire an invitation without touching its sessions (gate-revocation case). */
export async function revokeAllowlistRow(db, email) {
  await db.query("update beta_allowlist set revoked_at = now() where email = $1", [email]);
}

/** The four auth rows a completed sign-in must leave, keyed by email. */
export async function identityRows(db, email) {
  const user = await scalar(db, "select id, name, email, email_verified from auth_user where email = $1", [email]);
  if (!user) return { user: null, account: null, session: null, profile: null };
  return {
    user,
    account: await scalar(db, "select account_id, provider_id from auth_account where user_id = $1", [user.id]),
    session: await scalar(
      db,
      "select id, token, expires_at from auth_session where user_id = $1 order by created_at desc limit 1",
      [user.id],
    ),
    profile: await scalar(db, "select id, display_name from profiles where id = $1", [user.id]),
  };
}

/**
 * Assert the signed-in state at both boundaries: the browser (session cookie,
 * viewer tag, signed-in surface) and the database (user, account link, live
 * session, profile row).
 */
export async function expectSignedIn(db, page, identity, { base }) {
  await waitForSignedIn(page, base);
  const rows = await identityRows(db, identity.email);
  assert(rows.user, `no auth_user row for ${identity.email}`);
  assert(rows.user.email_verified === true, "auth_user.email_verified is false");
  assert(rows.account, "no auth_account row");
  assert(rows.account.provider_id === "google", `account provider is ${rows.account.provider_id}`);
  assert(
    rows.account.account_id === identity.sub,
    `account subject is ${rows.account.account_id}, expected ${identity.sub}`,
  );
  assert(rows.session, "no auth_session row");
  assert(rows.profile, "no profiles row for the signed-in identity");
  return rows;
}

/** Assert the session cookie carries the `__Secure-` contract. */
export async function assertSessionCookie(context, base) {
  const cookie = await sessionCookie(context, base);
  assert(cookie, "the session cookie was not stored");
  assert(cookie.httpOnly === true, "session cookie is not HttpOnly");
  assert(cookie.secure === true, "session cookie is not Secure");
  assert(cookie.path === "/", `session cookie path is ${cookie.path}`);
  return cookie;
}

/** Assert the viewer cache tag names the given account. */
export async function assertViewer(context, base, userId) {
  const viewer = await viewerCookie(context, base);
  assert(viewer?.value === userId, `cm_viewer is ${viewer?.value}, expected ${userId}`);
  return viewer;
}
