import { readFile } from "node:fs/promises";
import { after, before, describe, it } from "node:test";
import assert from "node:assert/strict";
import { createHmac, randomUUID } from "node:crypto";
import pg from "pg";

import {
  betaDecision,
  createAuthService,
  identityBackfillPending,
  profileFields,
  readConfig,
  sanitizeAvatar,
} from "../src/auth.mjs";

const DATABASE_URL =
  process.env.TEST_DATABASE_URL ??
  process.env.DATABASE_URL ??
  "postgres://coffeemode:coffeemode@localhost:5432/coffeemode";

const ENV = {
  BETTER_AUTH_URL: "http://localhost:3000",
  BETTER_AUTH_SECRET: "test-auth-secret-0123456789abcdefghij",
  DATABASE_URL,
  GOOGLE_CLIENT_ID: "test-client-id",
  GOOGLE_CLIENT_SECRET: "test-client-secret",
};

const USER_ID = "e2e00000-0000-4000-a000-00000000e0a1";
const EMAIL = "auth-service@example.com";
const COOKIE = "cm_auth.session_token";
const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

function signedCookie(token) {
  const signature = createHmac("sha256", ENV.BETTER_AUTH_SECRET).update(token).digest("base64");
  return `${COOKIE}=${encodeURIComponent(`${token}.${signature}`)}`;
}

let admin;
let service;

async function applySchema() {
  admin = new pg.Client({ connectionString: DATABASE_URL });
  await admin.connect();
  await admin.query(`
    create table if not exists beta_allowlist (
      email text primary key,
      note text,
      created_at timestamptz not null default now(),
      revoked_at timestamptz
    );
    create table if not exists profiles (
      id uuid primary key,
      display_name text not null,
      avatar_url text,
      last_seen_at timestamptz,
      created_at timestamptz not null default now()
    );
  `);
  const migration = await readFile(
    new URL("../../api-service/db/migrations/0035_better_auth.up.sql", import.meta.url),
    "utf8",
  );
  await admin.query(migration);
}

describe("auth service", () => {
  before(async () => {
    await applySchema();
    await admin.query("delete from auth_session");
    await admin.query("delete from auth_account");
    await admin.query("delete from auth_user");
    await admin.query("delete from auth_verification");
    await admin.query("delete from beta_allowlist");
    await admin.query(
      `insert into beta_allowlist (email) values ($1)`,
      [EMAIL],
    );
    await admin.query(
      `insert into auth_user (id, name, email, email_verified)
       values ($1, 'Service Nomad', $2, true)`,
      [USER_ID, EMAIL],
    );
    await admin.query(
      `insert into auth_account (id, account_id, provider_id, user_id)
       values ($1, 'google-sub-service', 'google', $2)`,
      [randomUUID(), USER_ID],
    );
    service = createAuthService(ENV);
  });

  after(async () => {
    await service?.close().catch(() => {});
    await admin?.query("delete from auth_session").catch(() => {});
    await admin?.query("delete from auth_account").catch(() => {});
    await admin?.query("delete from auth_user").catch(() => {});
    await admin?.query("delete from auth_verification").catch(() => {});
    await admin?.end().catch(() => {});
  });

  it("names missing configuration without printing values", () => {
    assert.throws(
      () => readConfig({ BETTER_AUTH_URL: "http://localhost:3000" }),
      (error) => {
        assert.match(error.message, /DATABASE_URL/);
        assert.doesNotMatch(error.message, /localhost/);
        return true;
      },
    );
  });

  it("rejects placeholder secrets", () => {
    assert.throws(
      () => readConfig({ ...ENV, BETTER_AUTH_SECRET: "CHANGE_ME_32_PLUS_RANDOM_CHARACTERS" }),
      (error) => {
        assert.match(error.message, /BETTER_AUTH_SECRET/);
        assert.doesNotMatch(error.message, /CHANGE_ME/);
        return true;
      },
    );
    assert.throws(
      () => readConfig({ ...ENV, GOOGLE_CLIENT_SECRET: "your-google-client-secret" }),
      /GOOGLE_CLIENT_SECRET/,
    );
  });

  it("decides the beta roster by live row only", async () => {
    assert.deepEqual(await betaDecision(service.pool, EMAIL), { allowed: true });
    assert.deepEqual(await betaDecision(service.pool, "stranger@example.com"), {
      allowed: false,
      reason: "not_allowlisted",
    });
    assert.deepEqual(await betaDecision(service.pool, ""), {
      allowed: false,
      reason: "no_email",
    });
  });

  it("sanitizes provider avatars and caps the display name", () => {
    assert.equal(sanitizeAvatar("https://lh3.googleusercontent.com/a/x"), "https://lh3.googleusercontent.com/a/x");
    assert.equal(sanitizeAvatar("https://evil.example.com/a.png"), null);
    assert.equal(sanitizeAvatar("http://lh3.googleusercontent.com/a/x"), null);
    const fields = profileFields(
      { name: "A very long provider display name that exceeds the cap", email: EMAIL, image: null },
      10,
    );
    assert.equal(fields.displayName, "A very lon");
    assert.equal(fields.avatarUrl, null);
  });

  it("starts Google OAuth with the registered /auth/callback redirect", async () => {
    const response = await service.auth.handler(
      new Request("http://localhost:3000/api/auth/sign-in/social", {
        method: "POST",
        headers: { "content-type": "application/json", origin: "http://localhost:3000" },
        body: JSON.stringify({
          provider: "google",
          callbackURL: "http://localhost:3000/profile",
          errorCallbackURL: "http://localhost:3000/auth/error",
        }),
      }),
    );
    assert.equal(response.status, 200);
    const body = await response.json();
    const url = new URL(body.url);
    assert.equal(url.hostname, "accounts.google.com");
    assert.equal(url.searchParams.get("redirect_uri"), "http://localhost:3000/auth/callback");
    assert.equal(url.searchParams.get("prompt"), "select_account");
  });

  it("lets Postgres assign ids on the OAuth insert paths", async () => {
    const email = `oauth-insert-${randomUUID()}@example.com`;
    const { rows } = await admin.query(
      `insert into auth_user (name, email, email_verified)
       values ('OAuth Insert', $1, true)
       returning id`,
      [email],
    );
    assert.match(rows[0].id, UUID_RE);
    const account = await admin.query(
      `insert into auth_account (account_id, provider_id, user_id)
       values ($1, 'google', $2)
       returning id`,
      [`sub-${randomUUID()}`, rows[0].id],
    );
    assert.match(account.rows[0].id, UUID_RE);
    const verification = await admin.query(
      `insert into auth_verification (identifier, value, expires_at)
       values ($1, 'state', now() + interval '10 minutes')
       returning id`,
      [`verify-${randomUUID()}`],
    );
    assert.match(verification.rows[0].id, UUID_RE);
    await admin.query("delete from auth_user where id = $1", [rows[0].id]);
  });

  it("refuses an uninvited address before user creation or account linking", async () => {
    const validate = service.auth.options.user.validateUserInfo;
    const source = { method: "oauth", action: "create-user", oauth: { providerId: "google" } };
    assert.equal(
      await validate({ user: { email: EMAIL }, source }),
      undefined,
    );
    assert.deepEqual(
      await validate({ user: { email: "stranger@example.com" }, source }),
      { error: "beta_not_allowed" },
    );
    assert.deepEqual(
      await validate({
        user: { email: EMAIL },
        source: { method: "email-password", action: "create-user" },
      }),
      { error: "provider_not_allowed" },
    );
  });

  it("refuses a session row for an uninvited user", async () => {
    const outsiderId = randomUUID();
    const email = `outsider-${randomUUID()}@example.com`;
    await admin.query(
      `insert into auth_user (id, name, email, email_verified)
       values ($1, 'Outsider', $2, true)`,
      [outsiderId, email],
    );
    const before = service.auth.options.databaseHooks.session.create.before;
    await assert.rejects(
      () => before({ id: randomUUID(), userId: outsiderId, token: randomUUID(), expiresAt: new Date(Date.now() + 60_000) }),
      (error) => error?.body?.code === "beta_not_allowed",
    );
    await admin.query("delete from auth_user where id = $1", [outsiderId]);
  });

  it("refuses sign-in while a profile has no auth row", async () => {
    const orphanId = randomUUID();
    const orphanEmail = `legacy-${randomUUID()}@example.com`;
    assert.equal(
      await identityBackfillPending(service.pool, service.config.serviceAccountId),
      false,
      "a fresh database must pass the backfill guard",
    );

    await admin.query(
      `insert into profiles (id, display_name) values ($1, 'Legacy Nomad')`,
      [orphanId],
    );
    try {
      assert.equal(
        await identityBackfillPending(service.pool, service.config.serviceAccountId),
        true,
      );
      const validate = service.auth.options.user.validateUserInfo;
      assert.deepEqual(
        await validate({
          user: { email: EMAIL },
          source: { method: "oauth", action: "sign-in", oauth: { providerId: "google" } },
        }),
        { error: "identity_backfill_pending" },
      );
      const before = service.auth.options.databaseHooks.session.create.before;
      await assert.rejects(
        () =>
          before({
            id: randomUUID(),
            userId: orphanId,
            token: randomUUID(),
            expiresAt: new Date(Date.now() + 60_000),
          }),
        (error) => error?.body?.code === "identity_backfill_pending",
      );

      await admin.query(
        `insert into auth_user (id, name, email, email_verified)
         values ($1, 'Legacy Nomad', $2, true)`,
        [orphanId, orphanEmail],
      );
      assert.equal(
        await identityBackfillPending(service.pool, service.config.serviceAccountId),
        false,
        "the guard clears once every profile has an auth row",
      );
    } finally {
      await admin.query("delete from auth_user where id = $1", [orphanId]);
      await admin.query("delete from profiles where id = $1", [orphanId]);
    }
  });

  it("verifies an opaque session token on the real handler", async () => {
    const token = randomUUID();
    await admin.query(
      `insert into auth_session (id, expires_at, token, user_id)
       values ($1, now() + interval '1 hour', $2, $3)`,
      [randomUUID(), token, USER_ID],
    );

    const response = await service.auth.handler(
      new Request("http://localhost:3000/api/auth/get-session", {
        headers: { cookie: signedCookie(token) },
      }),
    );
    assert.equal(response.status, 200);
    const body = await response.json();
    assert.equal(body.user.id, USER_ID);
    assert.equal(body.user.email, EMAIL);
    assert.equal(body.session.token, token);
  });

  it("refuses the next request after the session row is deleted", async () => {
    const token = randomUUID();
    await admin.query(
      `insert into auth_session (id, expires_at, token, user_id)
       values ($1, now() + interval '1 hour', $2, $3)`,
      [randomUUID(), token, USER_ID],
    );
    await admin.query("delete from auth_session where token = $1", [token]);

    const response = await service.auth.handler(
      new Request("http://localhost:3000/api/auth/get-session", {
        headers: { cookie: signedCookie(token) },
      }),
    );
    const body = await response.json();
    assert.equal(body, null);
  });

  it("sign-out deletes the row and expires the cookie", async () => {
    const token = randomUUID();
    await admin.query(
      `insert into auth_session (id, expires_at, token, user_id)
       values ($1, now() + interval '1 hour', $2, $3)`,
      [randomUUID(), token, USER_ID],
    );
    const response = await service.auth.handler(
      new Request("http://localhost:3000/api/auth/sign-out", {
        method: "POST",
        headers: { cookie: signedCookie(token), origin: "http://localhost:3000" },
      }),
    );
    assert.equal(response.status, 200);
    const setCookie = response.headers.getSetCookie?.() ?? [];
    assert.ok(setCookie.some((value) => value.includes(`${COOKIE}=`) && /Max-Age=0/i.test(value)));
    const { rows } = await admin.query("select 1 from auth_session where token = $1", [token]);
    assert.equal(rows.length, 0);
  });
});
