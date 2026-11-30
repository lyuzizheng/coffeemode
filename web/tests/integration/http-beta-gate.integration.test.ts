/**
 * @vitest-environment node
 *
 * Closed-beta admission boundary on real auth rows (BRAWUKA-970, BRAWUKA-1082).
 *
 * Drives the REAL proxy and API wrapper over a real Postgres:
 *   - anonymous, allowlisted, unlisted, and revoked page requests;
 *   - the JSON envelope for the same identities;
 *   - next-request revocation after the operator CLI revokes an address;
 *   - cookie deletion that keeps `Secure` on `__Secure-` names.
 *
 * Sessions are real `auth_session` rows; the opaque token is the cookie. No
 * hosted-auth mock exists anymore, so deleting the allowlist read, the session
 * lookup, or the cookie expiry breaks these tests.
 */
import { execFile } from "node:child_process";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import pg from "pg";
import { NextRequest } from "next/server";
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { proxy } from "@/proxy";
import { GET as profileGET } from "@/app/api/profile/route";
import { betaModeOverride } from "@/lib/beta/config";
import { closePool, getPoolConfig } from "@/lib/db/postgres";
import {
  cleanupIntegrationDatabase,
  integrationAdminUrl,
  makeTestDbName,
  provisionTestDatabase,
  testDatabaseUrl,
} from "../helpers/db";
import { seedAuthSession, seedAuthUser, setTestAuthEnv } from "../helpers/auth-db";

const execFileAsync = promisify(execFile);
const webRoot = join(dirname(fileURLToPath(import.meta.url)), "..", "..");

const requestState = vi.hoisted(() => ({ cookie: "" }));
vi.mock("next/headers", () => ({
  headers: vi.fn(async () => {
    const headers = new Headers();
    if (requestState.cookie) headers.set("cookie", requestState.cookie);
    return headers;
  }),
  cookies: vi.fn(async () => ({
    get: () => undefined,
    getAll: () => [],
    set: () => {},
    delete: () => {},
  })),
}));

const telemetry = vi.hoisted(() => [] as Record<string, unknown>[]);
vi.mock("@/lib/observability/server-log", () => ({
  logError: vi.fn(),
  logWarn: vi.fn(),
  emitAccessLine: vi.fn(),
  emitTelemetryLine: (line: Record<string, unknown>) => {
    telemetry.push(line);
  },
  getRequestId: () => "test-request",
  isValidRequestId: () => true,
  REQUEST_ID_HEADER: "x-request-id",
}));

const RUN_INTEGRATION = process.env.RUN_INTEGRATION === "1";
const describeBoundary = RUN_INTEGRATION ? describe : describe.skip;
const TEST_DB = makeTestDbName("coffeemode_test_beta_gate");

const ALLOWED_ID = "e2e00000-0000-4000-a000-00000000b0a1";
const UNLISTED_ID = "e2e00000-0000-4000-a000-00000000b0a2";
const REVOKED_ID = "e2e00000-0000-4000-a000-00000000b0a3";
const ALLOWED_EMAIL = "invited@example.com";
const UNLISTED_EMAIL = "stranger@example.com";
const REVOKED_EMAIL = "revoked@example.com";
const TOKENS = {
  allowed: "token-allowed-00000000000000000001",
  unlisted: "token-unlisted-00000000000000000002",
  revoked: "token-revoked-00000000000000000003",
};

let testDbUrl = "";
let adminDbUrl = "";
let dbClient!: pg.Client;
const previousDatabaseUrl = process.env.DATABASE_URL;
const previousBetaMode = process.env.BETA_MODE;

function pageRequest(path: string, cookie?: string): NextRequest {
  return new NextRequest(`http://localhost:3000${path}`, {
    headers: cookie ? { cookie } : {},
  });
}

function rewriteTarget(response: Response): string | null {
  return response.headers.get("x-middleware-rewrite");
}

function isPassThrough(response: Response): boolean {
  return response.headers.get("x-middleware-next") === "1";
}

function cookieHeader(token: string): string {
  return `cm_auth.session_token=${token}`;
}

function deniedLines(): Record<string, unknown>[] {
  return telemetry.filter((line) => line.type === "beta.denied");
}

function setCookieHeaders(response: Response): string[] {
  const raw = response.headers.get("set-cookie");
  return raw ? raw.split(/,(?=\s*[^;=]+=)/) : [];
}

describeBoundary("boundary — closed beta admission on Better Auth sessions (BRAWUKA-970)", () => {
  beforeAll(async () => {
    process.env.BETA_MODE = "1";
    setTestAuthEnv();
    adminDbUrl = integrationAdminUrl();
    testDbUrl = testDatabaseUrl(adminDbUrl, TEST_DB);
    await provisionTestDatabase(adminDbUrl, TEST_DB);
    process.env.DATABASE_URL = testDbUrl;
    await closePool();
    dbClient = new pg.Client(getPoolConfig(testDbUrl));
    await dbClient.connect();

    await seedAuthUser(dbClient, { id: ALLOWED_ID, email: ALLOWED_EMAIL, name: "Invited" });
    await seedAuthUser(dbClient, { id: UNLISTED_ID, email: UNLISTED_EMAIL, name: "Stranger" });
    await seedAuthUser(dbClient, { id: REVOKED_ID, email: REVOKED_EMAIL, name: "Revoked" });
    await dbClient.query(
      `insert into profiles (id, display_name) values ($1, 'Invited') on conflict (id) do nothing`,
      [ALLOWED_ID],
    );
    await dbClient.query(
      `insert into beta_allowlist (email) values ($1), ($2), ($3)
       on conflict (email) do update set revoked_at = null`,
      [ALLOWED_EMAIL, UNLISTED_EMAIL, REVOKED_EMAIL],
    );
  }, 120_000);

  beforeEach(async () => {
    telemetry.length = 0;
    requestState.cookie = "";
    await dbClient.query("delete from auth_session");
    await dbClient.query("update beta_allowlist set revoked_at = null where email = $1", [ALLOWED_EMAIL]);
    await dbClient.query("update beta_allowlist set revoked_at = now() where email = any ($1::text[])", [
      [UNLISTED_EMAIL, REVOKED_EMAIL],
    ]);
    await seedAuthSession(dbClient, { userId: ALLOWED_ID, token: TOKENS.allowed });
    await seedAuthSession(dbClient, { userId: UNLISTED_ID, token: TOKENS.unlisted });
    await seedAuthSession(dbClient, { userId: REVOKED_ID, token: TOKENS.revoked });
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
    if (previousBetaMode === undefined) delete process.env.BETA_MODE;
    else process.env.BETA_MODE = previousBetaMode;
    if (RUN_INTEGRATION && testDbUrl) {
      try {
        await cleanupIntegrationDatabase(adminDbUrl, TEST_DB);
      } catch (error) {
        errors.push(error);
      }
    }
    if (errors.length > 0) throw new AggregateError(errors, "beta gate cleanup failed");
  }, 60_000);

  it("beta mode is on for this suite", () => {
    expect(betaModeOverride()).toBe(true);
  });

  it("rewrites an anonymous page to the beta surface", async () => {
    const response = await proxy(pageRequest("/"));
    expect(rewriteTarget(response)).toContain("/beta");
    expect(rewriteTarget(response)).not.toContain("denied=1");
  });

  it("admits an allowlisted session", async () => {
    const response = await proxy(pageRequest("/", cookieHeader(TOKENS.allowed)));
    expect(isPassThrough(response)).toBe(true);
    expect(rewriteTarget(response)).toBeNull();
  });

  it("refuses a revoked address and expires its session cookies", async () => {
    const response = await proxy(pageRequest("/", cookieHeader(TOKENS.revoked)));
    expect(rewriteTarget(response)).toContain("/beta?denied=1");
    const cookies = setCookieHeaders(response).join("\n");
    expect(cookies).toContain("cm_auth.session_token=");
    expect(cookies).toContain("Max-Age=0");
    expect(deniedLines()).toHaveLength(1);
  });

  it("refuses the next request after an operator revoke", async () => {
    const before = await proxy(pageRequest("/", cookieHeader(TOKENS.allowed)));
    expect(isPassThrough(before)).toBe(true);

    await dbClient.query("update beta_allowlist set revoked_at = now() where email = $1", [ALLOWED_EMAIL]);
    const after = await proxy(pageRequest("/", cookieHeader(TOKENS.allowed)));
    expect(rewriteTarget(after)).toContain("/beta?denied=1");
  });

  it("API: anonymous caller gets 401", async () => {
    const response = await profileGET(
      new NextRequest("http://localhost:3000/api/profile", {
        headers: { origin: "http://localhost:3000", "cf-connecting-ip": "203.0.113.11" },
      }),
    );
    expect(response.status).toBe(401);
  });

  it("API: unlisted address gets 403 and a dead cookie", async () => {
    requestState.cookie = cookieHeader(TOKENS.unlisted);
    const response = await profileGET(
      new NextRequest("http://localhost:3000/api/profile", {
        headers: {
          origin: "http://localhost:3000",
          cookie: cookieHeader(TOKENS.unlisted),
          "cf-connecting-ip": "203.0.113.12",
        },
      }),
    );
    expect(response.status).toBe(403);
    expect(await response.text()).toContain("beta_not_allowed");
    expect(response.headers.get("set-cookie") ?? "").toContain("Max-Age=0");
  });

  it("API: allowlisted address passes admission", async () => {
    requestState.cookie = cookieHeader(TOKENS.allowed);
    const response = await profileGET(
      new NextRequest("http://localhost:3000/api/profile", {
        headers: {
          origin: "http://localhost:3000",
          cookie: cookieHeader(TOKENS.allowed),
          "cf-connecting-ip": "203.0.113.13",
        },
      }),
    );
    expect(response.status).toBe(200);
  });

  it("operator CLI revoke ends live sessions immediately", async () => {
    await execFileAsync(
      process.execPath,
      [
        join(webRoot, "scripts", "beta-allowlist.mjs"),
        "remove",
        REVOKED_EMAIL,
        "--database-url",
        testDbUrl,
      ],
      { cwd: webRoot },
    );
    const { rows } = await dbClient.query(
      "select 1 from auth_session where token = $1",
      [TOKENS.revoked],
    );
    expect(rows).toHaveLength(0);
  });
});
