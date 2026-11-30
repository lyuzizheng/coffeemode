import "server-only";

import { query } from "./postgres";

/**
 * Database readiness probe (BRAWUKA-284, repurposed in BRAWUKA-1082).
 *
 * The cheapest real Postgres round-trip. `GET /api/heartbeat` runs it so a
 * deployment check proves the application pool can reach the environment's
 * own database — the hosted auth keepalive this probe originally served is
 * retired with Supabase. The `heartbeat` select label keeps the probe
 * identifiable in `pg_stat_activity` without changing its cost.
 */
export async function pingDatabase(): Promise<void> {
  await query("select 1 as heartbeat");
}
