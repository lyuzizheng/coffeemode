import { randomUUID } from "node:crypto";
import pg from "pg";
import { applyMigrations } from "../../scripts/lib/apply-migrations.mjs";
import {
  assertSafeSeedTarget,
  DEFAULT_DB_URL,
  evaluateRemoteTarget,
} from "../../scripts/lib/test-db-policy.mjs";

export interface TestDatabaseContext {
  testDbName: string;
  testDbUrl: string;
  adminDbUrl: string;
  dbClient: pg.Client;
  previousDatabaseUrl: string | undefined;
}

export async function setupTestDatabase(
  prefix: string,
  options: ProvisionDbOptions = {},
): Promise<TestDatabaseContext> {
  const previousDatabaseUrl = process.env.DATABASE_URL;
  const adminDbUrl = integrationAdminUrl();
  const testDbName = makeTestDbName(prefix);
  const testDbUrl = testDatabaseUrl(adminDbUrl, testDbName);

  let dbClient: pg.Client | null = null;

  try {
    await provisionTestDatabase(adminDbUrl, testDbName, options);
    process.env.DATABASE_URL = testDbUrl;

    dbClient = new pg.Client({ connectionString: testDbUrl });
    await dbClient.connect();

    return {
      testDbName,
      testDbUrl,
      adminDbUrl,
      dbClient,
      previousDatabaseUrl,
    };
  } catch (error) {
    if (dbClient) {
      await dbClient.end().catch(() => {});
    }
    await cleanupIntegrationDatabase(adminDbUrl, testDbName).catch(() => {});
    if (previousDatabaseUrl === undefined) {
      delete process.env.DATABASE_URL;
    } else {
      process.env.DATABASE_URL = previousDatabaseUrl;
    }
    throw error;
  }
}

export async function teardownTestDatabase(
  ctx?: Partial<TestDatabaseContext> | null,
): Promise<void> {
  if (!ctx) return;

  const errors: unknown[] = [];
  if (ctx.dbClient) {
    try {
      await ctx.dbClient.end();
    } catch (error) {
      errors.push(error);
    }
  }
  if (ctx.adminDbUrl && ctx.testDbName) {
    try {
      await cleanupIntegrationDatabase(ctx.adminDbUrl, ctx.testDbName);
    } catch (error) {
      errors.push(error);
    }
  }
  if (ctx.previousDatabaseUrl === undefined) {
    delete process.env.DATABASE_URL;
  } else {
    process.env.DATABASE_URL = ctx.previousDatabaseUrl;
  }
  if (errors.length > 0) {
    throw new AggregateError(errors, "real-DB integration cleanup failed");
  }
}

export const DEFAULT_TEMPLATE_DB_NAME = "coffeemode_test_template";

export async function assertSafeSeedClient(
  dbClient: pg.Client,
  seeder: string,
  configUrl?: string,
): Promise<void> {
  const { rows } = await dbClient.query<{ db_name: string }>(
    "select current_database() as db_name",
  );
  assertSafeSeedTarget(rows[0]?.db_name ?? "", { seeder, configUrl });
}

export function quotedIdentifier(value: string): string {
  return `"${value.replaceAll('"', '""')}"`;
}

export function integrationAdminUrl(): string {
  const raw = process.env.DATABASE_URL ?? DEFAULT_DB_URL;
  const { url, refusal } = evaluateRemoteTarget(raw, { action: "real-DB integration" });
  if (refusal) throw new Error(refusal);
  return url.toString();
}

export function testDatabaseUrl(adminUrl: string, testDbName: string): string {
  const url = new URL(adminUrl);
  url.pathname = `/${testDbName}`;
  return url.toString();
}

export function makeTestDbName(prefix = "coffeemode_test"): string {
  return `${prefix}_${process.pid}_${randomUUID().replaceAll("-", "")}`;
}

const ensuredTemplates = new Set<string>();

async function internalEnsureTemplate(
  admin: pg.Client,
  adminUrl: string,
  templateDbName: string,
): Promise<void> {
  if (ensuredTemplates.has(templateDbName)) return;
  const existsRes = await admin.query("SELECT 1 FROM pg_database WHERE datname = $1", [
    templateDbName,
  ]);
  if (existsRes.rows.length === 0) {
    await admin.query(`CREATE DATABASE ${quotedIdentifier(templateDbName)}`);
  }
  await admin.query(
    "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()",
    [templateDbName],
  );
  await runMigrations(testDatabaseUrl(adminUrl, templateDbName));
  await admin.query(
    "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()",
    [templateDbName],
  );
  ensuredTemplates.add(templateDbName);
}

export async function ensureTemplateDatabase(
  adminUrl: string,
  templateDbName = DEFAULT_TEMPLATE_DB_NAME,
  force = false,
): Promise<void> {
  if (force) ensuredTemplates.delete(templateDbName);
  if (ensuredTemplates.has(templateDbName)) return;
  const admin = new pg.Client({ connectionString: adminUrl });
  await admin.connect();
  try {
    await admin.query("SELECT pg_advisory_lock(hashtext($1))", [`template_lock_${templateDbName}`]);
    try {
      await internalEnsureTemplate(admin, adminUrl, templateDbName);
    } finally {
      await admin.query("SELECT pg_advisory_unlock(hashtext($1))", [
        `template_lock_${templateDbName}`,
      ]);
    }
  } finally {
    await admin.end();
  }
}

export interface ProvisionDbOptions {
  templateDbName?: string;
  useTemplate?: boolean;
}

export async function provisionTestDatabase(
  adminUrl: string,
  testDbName: string,
  options: ProvisionDbOptions = {},
): Promise<void> {
  const useTemplate = options.useTemplate ?? true;
  const templateDbName = options.templateDbName ?? DEFAULT_TEMPLATE_DB_NAME;
  const admin = new pg.Client({ connectionString: adminUrl });
  await admin.connect();
  try {
    await admin.query(`drop database if exists ${quotedIdentifier(testDbName)} with (force)`);
    if (useTemplate) {
      await admin.query("SELECT pg_advisory_lock(hashtext($1))", [
        `template_lock_${templateDbName}`,
      ]);
      try {
        await internalEnsureTemplate(admin, adminUrl, templateDbName);
        await admin.query(
          `create database ${quotedIdentifier(testDbName)} template ${quotedIdentifier(templateDbName)}`,
        );
      } finally {
        await admin.query("SELECT pg_advisory_unlock(hashtext($1))", [
          `template_lock_${templateDbName}`,
        ]);
      }
    } else {
      await admin.query(`create database ${quotedIdentifier(testDbName)}`);
      await runMigrations(testDatabaseUrl(adminUrl, testDbName));
    }
  } finally {
    await admin.end();
  }
}

/** Apply canonical `api-service/db/migrations/*.up.sql` files directly. */
export async function runMigrations(url: string): Promise<void> {
  const client = new pg.Client({ connectionString: url });
  await client.connect();
  try {
    await applyMigrations(client);
  } finally {
    await client.end();
  }
}

export async function cleanupIntegrationDatabase(
  adminUrl: string,
  testDbName: string,
): Promise<void> {
  const admin = new pg.Client({
    connectionString: adminUrl,
    connectionTimeoutMillis: 10_000,
    statement_timeout: 30_000,
  });
  try {
    await admin.connect();
    await admin.query(`drop database if exists ${quotedIdentifier(testDbName)} with (force)`);
  } finally {
    await admin.end().catch(() => {});
  }
}
