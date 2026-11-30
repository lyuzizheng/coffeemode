#!/usr/bin/env node
/**
 * Supabase → Better Auth identity backfill (BRAWUKA-1082, ADR-0011).
 *
 * Copies the hosted auth export into the local `auth_*` tables without
 * changing a single UUID. `profiles.id`, `checkins.user_id`,
 * `cafes.created_by`, and every other ownership column keep pointing at the
 * same user, so no history is re-keyed and no account is merged by email.
 *
 * Usage:
 *   node scripts/auth-identity-migration.mjs --input export.json               # dry run
 *   node scripts/auth-identity-migration.mjs --input export.json --apply       # write
 *
 * Input shape (a JSON export; nested `user.identities` is accepted):
 *   {
 *     "users":      [{ "id", "email", "created_at", "updated_at",
 *                      "email_confirmed_at", "raw_user_meta_data", "is_anonymous" }],
 *     "identities": [{ "id", "user_id", "provider", "provider_id",
 *                      "identity_data", "created_at", "updated_at" }]
 *   }
 *
 * Safety:
 *   - Dry run is the default; only `--apply` writes.
 *   - Any conflict aborts before a write. Repeated apply is idempotent.
 *   - Reports counts and short hashes only — never an email, token, or name.
 */
import { readFile } from "node:fs/promises";
import { createHash } from "node:crypto";
import pg from "pg";
import { planIdentityMigration } from "./lib/auth-identity-plan.mjs";

const USAGE = `CafeMood auth identity migration (Supabase → Better Auth)

Usage:
  node scripts/auth-identity-migration.mjs --input <export.json> [--apply] [--database-url <url>] [--json]

Options:
  --input <path>        Supabase auth export (required).
  --apply               Write rows. Without it the run is a dry run.
  --database-url <url>  Postgres connection string (default DATABASE_URL).
  --json                Machine-readable report.
`;

function fail(message, code = 1) {
  console.error(`auth-identity-migration: ${message}`);
  process.exit(code);
}

function parseArgs(argv) {
  const flags = {};
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (!arg.startsWith("--")) fail(`unexpected argument ${JSON.stringify(arg)}\n\n${USAGE}`);
    const name = arg.slice(2);
    if (name === "apply" || name === "json") {
      flags[name] = true;
      continue;
    }
    const value = argv[i + 1];
    if (value === undefined || value.startsWith("--")) fail(`--${name} needs a value`);
    flags[name] = value;
    i += 1;
  }
  return flags;
}

function databaseUrl(flags) {
  const url = flags["database-url"] ?? process.env.DATABASE_URL ?? process.env.STAGING_DATABASE_URL;
  if (!url) fail("no database — pass --database-url or set DATABASE_URL");
  return url;
}

async function loadExisting(client) {
  const users = await client.query("select id, email from auth_user");
  const accounts = await client.query(
    "select provider_id as \"providerId\", account_id as \"accountId\", user_id as \"userId\" from auth_account",
  );
  const profiles = await client.query("select id from profiles");
  return { users: users.rows, accounts: accounts.rows, profiles: profiles.rows };
}

function idsChecksum(ids) {
  return createHash("sha256").update([...ids].sort().join("\n")).digest("hex").slice(0, 16);
}

async function applyPlan(client, plan) {
  await client.query("begin");
  try {
    let insertedUsers = 0;
    for (const user of plan.users) {
      const result = await client.query(
        `insert into auth_user (id, name, email, email_verified, image, created_at, updated_at)
         values ($1, $2, $3, $4, $5, $6, $7)
         on conflict (id) do nothing`,
        [user.id, user.name, user.email, user.emailVerified, user.image, user.createdAt, user.updatedAt],
      );
      insertedUsers += result.rowCount ?? 0;
    }
    let insertedAccounts = 0;
    for (const account of plan.accounts) {
      const result = await client.query(
        `insert into auth_account (id, account_id, provider_id, user_id, created_at, updated_at)
         values ($1, $2, $3, $4, $5, $6)
         on conflict do nothing`,
        [account.id, account.accountId, account.providerId, account.userId, account.createdAt, account.updatedAt],
      );
      insertedAccounts += result.rowCount ?? 0;
    }
    await client.query("commit");
    return { insertedUsers, insertedAccounts };
  } catch (error) {
    await client.query("rollback").catch(() => {});
    throw error;
  }
}

async function verify(client, plan) {
  const userIds = plan.users.map((row) => row.id);
  const accountPairs = plan.accounts.map((row) => [row.providerId, row.accountId, row.userId]);

  let usersPresent = 0;
  let accountsPresent = 0;
  if (userIds.length > 0) {
    const rows = await client.query("select id from auth_user where id = any($1::uuid[])", [userIds]);
    usersPresent = rows.rowCount ?? 0;
  }
  for (const [providerId, accountId, userId] of accountPairs) {
    const rows = await client.query(
      "select 1 from auth_account where provider_id = $1 and account_id = $2 and user_id = $3",
      [providerId, accountId, userId],
    );
    accountsPresent += rows.rowCount ?? 0;
  }
  const sessions = await client.query("select count(*)::int as count from auth_session");
  return {
    plannedUsers: userIds.length,
    usersPresent,
    plannedAccounts: accountPairs.length,
    accountsPresent,
    activeSessions: sessions.rows[0]?.count ?? 0,
    userIdChecksum: idsChecksum(userIds),
  };
}

function printReport(report, json) {
  if (json) {
    console.log(JSON.stringify(report, null, 2));
    return;
  }
  console.log(`mode: ${report.apply ? "apply" : "dry run (no writes)"}`);
  console.log(`export: ${report.skipped.totalUsers} user(s), ${report.skipped.totalIdentities} identity row(s)`);
  console.log(
    `plan: ${report.plan.users} auth_user row(s), ${report.plan.accounts} auth_account row(s)`,
  );
  console.log(
    `skipped: ${report.skipped.inviteeOnly} invitee-only, ${report.skipped.anonymous} anonymous`,
  );
  console.log(
    `accepted: ${report.stats.withProfile} with profile, ${report.stats.withoutProfile} without, ${report.stats.alreadyMigrated} already migrated`,
  );
  if (report.conflicts.length > 0) {
    console.log(`conflicts: ${report.conflicts.length} — no write attempted`);
    for (const conflict of report.conflicts) {
      console.log(`  ${conflict.kind}  subject=${conflict.subject}`);
    }
  }
  if (report.verification) {
    const v = report.verification;
    console.log(
      `verify: users ${v.usersPresent}/${v.plannedUsers}, accounts ${v.accountsPresent}/${v.plannedAccounts}, active sessions ${v.activeSessions}, checksum ${v.userIdChecksum}`,
    );
  }
}

async function main() {
  const flags = parseArgs(process.argv.slice(2));
  if (!flags.input) fail(`--input is required\n\n${USAGE}`);

  let parsed;
  try {
    parsed = JSON.parse(await readFile(flags.input, "utf8"));
  } catch (error) {
    fail(`cannot read ${flags.input}: ${error instanceof Error ? error.message : String(error)}`);
  }

  const client = new pg.Client({ connectionString: databaseUrl(flags) });
  await client.connect();
  try {
    const existing = await loadExisting(client);
    const plan = planIdentityMigration(parsed, existing);
    const report = {
      apply: Boolean(flags.apply),
      plan: { users: plan.users.length, accounts: plan.accounts.length },
      skipped: plan.skipped,
      stats: plan.stats,
      conflicts: plan.conflicts,
      ...(flags.apply && plan.conflicts.length === 0
        ? { applied: await applyPlan(client, plan), verification: await verify(client, plan) }
        : {}),
    };
    printReport(report, Boolean(flags.json));
    if (plan.conflicts.length > 0) process.exitCode = 2;
  } finally {
    await client.end();
  }
}

main().catch((error) => {
  console.error(`auth-identity-migration: ${error instanceof Error ? error.message : String(error)}`);
  process.exitCode = 1;
});
