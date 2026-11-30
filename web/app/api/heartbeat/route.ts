import { NextResponse } from "next/server";
import { apiRoute } from "@/lib/api/route";
import { apiError } from "@/lib/api/response";
import { pingDatabase } from "@/lib/db/heartbeat";
import { logError } from "@/lib/observability/server-log";
import { resolveAppVersion } from "@/lib/version";

/** Deployment environment label: safe, non-secret, operator-set. */
function resolveEnv(): string {
  const explicit = process.env.APP_ENV?.trim();
  if (explicit) return explicit;
  return process.env.NODE_ENV === "production" ? "production" : "development";
}

/**
 * GET /api/heartbeat
 *
 * Database readiness + uptime probe. Runs one real `select 1` so a deployment
 * check proves the app reaches Postgres, not just the HTTP listener. The
 * hosted-auth keepalive this endpoint originally served is retired with
 * Supabase (BRAWUKA-1082); it remains the cheapest end-to-end DB check.
 *
 * Unauthenticated by design; the body carries no secrets. 503 on DB failure is
 * the alert signal. The WAF rule (BRAWUKA-237) whitelists
 * `cafemood-smoke/1.0`; curl's default UA is challenged at the edge.
 */
export const GET = apiRoute(
  { bucket: "heartbeat", route: "GET /api/heartbeat", ipOnly: true, user: null, silent: true, betaExempt: true },
  async (_request, ctx) => {
    try {
      await pingDatabase();
    } catch (err) {
      // 503 db_unavailable is the alert signal — keep the explicit logError
      // so the error line carries the code.
      logError({ route: ctx.route, requestId: ctx.requestId, error: err, status: 503, code: "db_unavailable" });
      return apiError("db_unavailable", "database unavailable", { status: 503, requestId: ctx.requestId });
    }
    return NextResponse.json(
      {
        ok: true,
        env: resolveEnv(),
        version: resolveAppVersion(),
        db: "up",
        ts: new Date().toISOString(),
      },
      { status: 200 },
    );
  },
);
