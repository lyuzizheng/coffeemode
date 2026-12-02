/**
 * Applies canonical `api-service/db/migrations/*.up.sql` migrations using the
 * golang-migrate `schema_migrations (version BIGINT PRIMARY KEY, dirty BOOLEAN)`
 * ledger so both Go (`api-service/cmd/migrate`) and Node E2E/devops harnesses
 * share an identical schema and ledger contract.
 */
import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const API_MIGRATIONS_DIR = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  "../../../api-service/db/migrations",
);

/**
 * Extract the integer version prefix from a golang-migrate filename like
 * `0001_init.up.sql`.
 *
 * @param {string} filename
 * @returns {number}
 */
function migrationVersion(filename) {
  const match = /^(\d+)_/.exec(filename);
  if (!match) {
    throw new Error(`Invalid migration filename (expected NNNN_name.up.sql): ${filename}`);
  }
  return Number.parseInt(match[1], 10);
}

/**
 * Apply all pending `api-service/db/migrations/*.up.sql` files to a connected
 * `pg.Client` and record the highest applied version in `schema_migrations`.
 *
 * @param {import("pg").Client} client
 * @returns {Promise<void>}
 */
export async function applyMigrations(client) {
  const migrations = readdirSync(API_MIGRATIONS_DIR)
    .filter((f) => f.endsWith(".up.sql"))
    .map((file) => ({ file, version: migrationVersion(file) }))
    .sort((a, b) => a.version - b.version);

  await client.query(`
    CREATE TABLE IF NOT EXISTS schema_migrations (
      version BIGINT NOT NULL PRIMARY KEY,
      dirty BOOLEAN NOT NULL
    )
  `);

  const { rows } = await client.query(
    "SELECT version::bigint AS version, dirty FROM schema_migrations ORDER BY version DESC LIMIT 1",
  );
  if (rows.length > 0 && rows[0].dirty) {
    throw new Error(`schema_migrations is dirty at version ${rows[0].version}`);
  }
  const currentVersion = rows.length > 0 ? Number(rows[0].version) : 0;

  for (const { file, version } of migrations) {
    if (version <= currentVersion) continue;
    const sql = readFileSync(path.join(API_MIGRATIONS_DIR, file), "utf8");
    await client.query(sql);
    await client.query("DELETE FROM schema_migrations");
    await client.query("INSERT INTO schema_migrations (version, dirty) VALUES ($1, false)", [
      version,
    ]);
  }
}
