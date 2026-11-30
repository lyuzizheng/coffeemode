/**
 * @vitest-environment node
 *
 * Identity backfill drill on a real Postgres (BRAWUKA-1082).
 *
 * Runs the actual CLI a cutover uses: dry run writes nothing, apply preserves
 * the Supabase UUID and the existing profile, a repeat run is a no-op, and a
 * conflicting export aborts with exit code 2 before any write.
 */
import { execFile } from "node:child_process";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import pg from "pg";
import { afterAll, beforeAll, describe, expect, it } from "vitest";

import { closePool, getPoolConfig } from "@/lib/db/postgres";
import {
  cleanupIntegrationDatabase,
  integrationAdminUrl,
  makeTestDbName,
  provisionTestDatabase,
  testDatabaseUrl,
} from "../helpers/db";

const RUN_INTEGRATION = process.env.RUN_INTEGRATION === "1";
const describeBoundary = RUN_INTEGRATION ? describe : describe.skip;
const TEST_DB = makeTestDbName("coffeemode_test_auth_migration");
const SCRIPT = join(process.cwd(), "scripts", "auth-identity-migration.mjs");

const U1 = "e2e00000-0000-4000-a000-00000000d0a1";
const U2 = "e2e00000-0000-4000-a000-00000000d0a2";

let testDbUrl = "";
let adminDbUrl = "";
let dbClient!: pg.Client;
let workDir = "";
const previousDatabaseUrl = process.env.DATABASE_URL;

const validExport = {
  users: [
    {
      id: U1,
      email: "preserved@example.com",
      created_at: "2025-01-01T00:00:00Z",
      updated_at: "2025-02-01T00:00:00Z",
      email_confirmed_at: "2025-01-01T00:00:00Z",
      raw_user_meta_data: { full_name: "Preserved Nomad" },
      is_anonymous: false,
    },
    {
      id: U2,
      email: "invitee@example.com",
      created_at: "2025-01-01T00:00:00Z",
      raw_user_meta_data: {},
      is_anonymous: false,
    },
  ],
  identities: [
    {
      id: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaa01",
      user_id: U1,
      provider: "google",
      provider_id: "google-sub-preserved",
      identity_data: { sub: "google-sub-preserved" },
      created_at: "2025-01-01T00:00:00Z",
      updated_at: "2025-01-01T00:00:00Z",
    },
  ],
};

async function writeExport(name: string, value: unknown): Promise<string> {
  const path = join(workDir, name);
  await writeFile(path, JSON.stringify(value), "utf8");
  return path;
}

async function runScript(args: string[]): Promise<{ code: number; stdout: string; stderr: string }> {
  return new Promise((resolve) => {
    execFile(
      process.execPath,
      [SCRIPT, ...args, "--database-url", testDbUrl],
      { cwd: process.cwd() },
      (error, stdout, stderr) => {
        const code =
          error && typeof (error as { code?: unknown }).code === "number"
            ? (error as { code: number }).code
            : error
              ? 1
              : 0;
        resolve({ code, stdout, stderr });
      },
    );
  });
}

describeBoundary("integration — auth identity backfill (BRAWUKA-1082)", () => {
  beforeAll(async () => {
    adminDbUrl = integrationAdminUrl();
    testDbUrl = testDatabaseUrl(adminDbUrl, TEST_DB);
    await provisionTestDatabase(adminDbUrl, TEST_DB);
    process.env.DATABASE_URL = testDbUrl;
    await closePool();
    dbClient = new pg.Client(getPoolConfig(testDbUrl));
    await dbClient.connect();
    workDir = await mkdtemp(join(process.cwd(), ".auth-migration-test-"));
    await dbClient.query(
      `insert into profiles (id, display_name) values ($1, 'Preserved Profile')
       on conflict (id) do update set display_name = excluded.display_name`,
      [U1],
    );
  }, 120_000);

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
    if (workDir) await rm(workDir, { recursive: true, force: true }).catch(() => {});
    if (previousDatabaseUrl === undefined) delete process.env.DATABASE_URL;
    else process.env.DATABASE_URL = previousDatabaseUrl;
    if (RUN_INTEGRATION && testDbUrl) {
      try {
        await cleanupIntegrationDatabase(adminDbUrl, TEST_DB);
      } catch (error) {
        errors.push(error);
      }
    }
    if (errors.length > 0) throw new AggregateError(errors, "auth migration cleanup failed");
  }, 60_000);

  it("dry run reports the plan and writes nothing", async () => {
    const input = await writeExport("valid.json", validExport);
    const result = await runScript(["--input", input]);
    expect(result.code).toBe(0);
    expect(result.stdout).toContain("dry run");
    expect(result.stdout).toContain("1 auth_user row(s)");
    expect(result.stdout).toContain("1 invitee-only");

    const users = await dbClient.query("select 1 from auth_user");
    expect(users.rows).toHaveLength(0);
  });

  it("apply preserves the UUID and the existing profile", async () => {
    const input = await writeExport("valid.json", validExport);
    const result = await runScript(["--input", input, "--apply"]);
    expect(result.code).toBe(0);

    const user = await dbClient.query("select id, email, name from auth_user");
    expect(user.rows).toEqual([
      { id: U1, email: "preserved@example.com", name: "Preserved Nomad" },
    ]);
    const account = await dbClient.query(
      "select provider_id, account_id, user_id from auth_account",
    );
    expect(account.rows).toEqual([
      { provider_id: "google", account_id: "google-sub-preserved", user_id: U1 },
    ]);
    const profile = await dbClient.query("select display_name from profiles where id = $1", [U1]);
    expect(profile.rows[0]?.display_name).toBe("Preserved Profile");
  });

  it("a repeat run is a no-op", async () => {
    const input = await writeExport("valid.json", validExport);
    const result = await runScript(["--input", input, "--apply"]);
    expect(result.code).toBe(0);
    expect(result.stdout).toContain("0 auth_user row(s)");
    expect(result.stdout).toContain("1 already migrated");
    const users = await dbClient.query("select count(*)::int as count from auth_user");
    expect(users.rows[0].count).toBe(1);
  });

  it("a conflicting export aborts before writing", async () => {
    const conflicting = {
      users: [
        validExport.users[0],
        { ...validExport.users[0], id: U2, email: "PRESERVED@example.com" },
      ],
      identities: validExport.identities,
    };
    const input = await writeExport("conflict.json", conflicting);
    const result = await runScript(["--input", input, "--apply"]);
    expect(result.code).toBe(2);
    expect(result.stdout).toContain("duplicate_email");
    const users = await dbClient.query("select count(*)::int as count from auth_user");
    expect(users.rows[0].count).toBe(1);
  });
});
