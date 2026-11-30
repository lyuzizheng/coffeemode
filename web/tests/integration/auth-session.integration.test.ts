/**
 * @vitest-environment node
 *
 * Better Auth session contract on a real Postgres (BRAWUKA-1082).
 *
 * Every case drives the web verifier (`getCurrentUser`) against a real
 * `auth_session` row and proves that deleting the row refuses the very next
 * call — the next-request revocation contract the closed beta depends on.
 * The auth service's own handler is covered in `auth-service/test`.
 */
import { randomUUID } from "node:crypto";
import { NextRequest, NextResponse } from "next/server";
import pg from "pg";
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { getCurrentUser } from "@/lib/auth/get-user";
import { signOut } from "@/lib/auth/actions";
import { refreshSessionAndVerify } from "@/lib/auth/proxy-session";
import { closePool, getPoolConfig } from "@/lib/db/postgres";
import {
  cleanupIntegrationDatabase,
  integrationAdminUrl,
  makeTestDbName,
  provisionTestDatabase,
  testDatabaseUrl,
} from "../helpers/db";
import {
  seedAuthSession,
  seedAuthUser,
  setTestAuthEnv,
  signedSessionCookieHeader,
} from "../helpers/auth-db";

const cookieJar = vi.hoisted(() => new Map<string, string>());
const cookieWrites = vi.hoisted(
  () => [] as Array<{ name: string; value: string; options?: Record<string, unknown> }>,
);
const requestState = vi.hoisted(() => ({ cookie: "" }));

vi.mock("next/headers", () => ({
  headers: vi.fn(async () => {
    const headers = new Headers();
    if (requestState.cookie) headers.set("cookie", requestState.cookie);
    return headers;
  }),
  cookies: vi.fn(async () => ({
    get: (name: string) => {
      const value = cookieJar.get(name);
      return value === undefined ? undefined : { name, value };
    },
    getAll: () => Array.from(cookieJar.entries()).map(([name, value]) => ({ name, value })),
    set: (name: string, value: string, options?: Record<string, unknown>) => {
      // Emulate a browser: Max-Age=0 removes the cookie.
      if (options?.maxAge === 0) cookieJar.delete(name);
      else cookieJar.set(name, value);
      cookieWrites.push({ name, value, options });
    },
    delete: (name: string) => cookieJar.delete(name),
  })),
}));

const RUN_INTEGRATION = process.env.RUN_INTEGRATION === "1";
const describeBoundary = RUN_INTEGRATION ? describe : describe.skip;
const TEST_DB = makeTestDbName("coffeemode_test_auth_session");

const USER_ID = "e2e00000-0000-4000-a000-00000000c0a1";
const EMAIL = "auth-session@example.com";

let testDbUrl = "";
let adminDbUrl = "";
let dbClient!: pg.Client;
const previousDatabaseUrl = process.env.DATABASE_URL;

describeBoundary("integration — Better Auth session contract (BRAWUKA-1082)", () => {
  beforeAll(async () => {
    setTestAuthEnv();
    adminDbUrl = integrationAdminUrl();
    testDbUrl = testDatabaseUrl(adminDbUrl, TEST_DB);
    await provisionTestDatabase(adminDbUrl, TEST_DB);
    process.env.DATABASE_URL = testDbUrl;
    await closePool();
    dbClient = new pg.Client(getPoolConfig(testDbUrl));
    await dbClient.connect();
    await seedAuthUser(dbClient, {
      id: USER_ID,
      email: EMAIL,
      name: "Session Nomad",
      providerId: "google",
      accountId: "google-sub-session",
    });
  }, 120_000);

  beforeEach(async () => {
    cookieJar.clear();
    cookieWrites.length = 0;
    requestState.cookie = "";
    await dbClient.query("delete from auth_session");
  });

  afterAll(async () => {
    const errors: unknown[] = [];
    try {
      await closePool();
    } catch (error) {
      errors.push(error);
    }
    try {
      await dbClient?.end();
    } catch (error) {
      errors.push(error);
    }
    if (previousDatabaseUrl === undefined) delete process.env.DATABASE_URL;
    else process.env.DATABASE_URL = previousDatabaseUrl;
    if (RUN_INTEGRATION && testDbUrl) {
      try {
        await cleanupIntegrationDatabase(adminDbUrl, TEST_DB);
      } catch (error) {
        errors.push(error);
      }
    }
    if (errors.length > 0) throw new AggregateError(errors, "auth session cleanup failed");
  }, 60_000);

  it("maps the verified user onto the display contract", async () => {
    const token = randomUUID();
    await seedAuthSession(dbClient, { userId: USER_ID, token });
    requestState.cookie = `cm_auth.session_token=${token}`;

    const user = await getCurrentUser();
    expect(user).toMatchObject({
      id: USER_ID,
      email: EMAIL,
      user_metadata: { full_name: "Session Nomad" },
    });
  });

  it("accepts the signed cookie Better Auth writes", async () => {
    const token = randomUUID();
    await seedAuthSession(dbClient, { userId: USER_ID, token });
    requestState.cookie = signedSessionCookieHeader(token);

    expect(await getCurrentUser()).not.toBeNull();
  });

  it("the proxy strips the signature before the session lookup", async () => {
    const token = randomUUID();
    await seedAuthSession(dbClient, { userId: USER_ID, token });
    const request = new NextRequest("http://localhost/profile", {
      headers: { cookie: signedSessionCookieHeader(token) },
    });

    const result = await refreshSessionAndVerify(request, NextResponse.next(), true);

    expect(result.hasSession).toBe(true);
    expect(result.verifiedUser).toMatchObject({ id: USER_ID });
    expect(result.response.cookies.get("cm_viewer")?.value).toBe(USER_ID);
  });

  it("refuses the very next call after the session row is revoked", async () => {
    const token = randomUUID();
    await seedAuthSession(dbClient, { userId: USER_ID, token });
    requestState.cookie = `cm_auth.session_token=${token}`;
    expect(await getCurrentUser()).not.toBeNull();

    await dbClient.query("delete from auth_session where token = $1", [token]);
    expect(await getCurrentUser()).toBeNull();
  });

  it("refuses an expired session", async () => {
    const token = randomUUID();
    await seedAuthSession(dbClient, { userId: USER_ID, token, expiresInSeconds: -60 });
    requestState.cookie = `cm_auth.session_token=${token}`;
    expect(await getCurrentUser()).toBeNull();
  });

  it("a returning provider identity resolves the preserved UUID", async () => {
    const { rows } = await dbClient.query(
      `select u.id
         from auth_account a join auth_user u on u.id = a.user_id
        where a.provider_id = 'google' and a.account_id = 'google-sub-session'`,
    );
    expect(rows[0]?.id).toBe(USER_ID);
  });

  it("sign-out clears the cookie and revokes the row when the auth service is down", async () => {
    // BRAWUKA-1110: sign-out shares the auth-service `Set-Cookie` copy path,
    // so it must not depend on that copy landing. With the service
    // unreachable, the fallback deletes the session row and the browser
    // cookies — the next request is anonymous either way.
    const token = randomUUID();
    await seedAuthSession(dbClient, { userId: USER_ID, token });
    requestState.cookie = `cm_auth.session_token=${token}`;
    cookieJar.set("cm_auth.session_token", token);
    cookieJar.set("cm_viewer", USER_ID);

    const previousServiceUrl = process.env.AUTH_SERVICE_URL;
    process.env.AUTH_SERVICE_URL = "http://127.0.0.1:1";
    try {
      expect(await signOut(undefined, new FormData())).toEqual({ success: true });
    } finally {
      if (previousServiceUrl === undefined) delete process.env.AUTH_SERVICE_URL;
      else process.env.AUTH_SERVICE_URL = previousServiceUrl;
    }

    const { rows } = await dbClient.query("select 1 from auth_session where token = $1", [token]);
    expect(rows).toHaveLength(0);
    expect(cookieJar.has("cm_auth.session_token")).toBe(false);
    expect(cookieJar.has("__Secure-cm_auth.session_token")).toBe(false);
    expect(cookieJar.has("cm_viewer")).toBe(false);
    // A `__Secure-` deletion that omits Secure is ignored by the browser.
    const prefixed = cookieWrites.find((write) => write.name === "__Secure-cm_auth.session_token");
    expect(prefixed).toMatchObject({
      value: "",
      options: { path: "/", maxAge: 0, httpOnly: true, secure: true, sameSite: "lax" },
    });
    expect(await getCurrentUser()).toBeNull();
  });
});
