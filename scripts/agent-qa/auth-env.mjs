/**
 * Agent-QA staging auth contract (BRAWUKA-1082).
 *
 * Staging auth lives in the staging Postgres, so the QA runner needs exactly
 * one secret-bearing value: `STAGING_DATABASE_URL`. A session is minted by
 * inserting an `auth_session` row (see `session.mjs`) — no hosted auth API,
 * no publishable/secret key pair, no magic-link round-trip.
 *
 * Values are read server-side in the runner's Node process and never reach a
 * prompt, a page, or the browser.
 */

/** @typedef {{ databaseUrl: string | null, missing: string[] }} AgentQaAuthEnv */

/**
 * Read the env without throwing: returns the missing variable NAMES only.
 *
 * @param {Record<string, string | undefined>} [env]
 * @returns {AgentQaAuthEnv}
 */
export function readAgentQaAuthEnv(env = process.env) {
  const databaseUrl = env.STAGING_DATABASE_URL ?? env.DATABASE_URL ?? null;
  return {
    databaseUrl: databaseUrl && databaseUrl.trim() !== "" ? databaseUrl : null,
    missing: databaseUrl && databaseUrl.trim() !== "" ? [] : ["STAGING_DATABASE_URL"],
  };
}

/**
 * Resolve the contract or throw with the missing names (never a value).
 *
 * @param {Record<string, string | undefined>} [env]
 * @returns {{ databaseUrl: string }}
 */
export function resolveAgentQaAuthEnv(env = process.env) {
  const { databaseUrl, missing } = readAgentQaAuthEnv(env);
  if (!databaseUrl) {
    throw new Error(`Agent-QA staging auth is not configured; missing: ${missing.join(", ")}`);
  }
  return { databaseUrl };
}

/**
 * Env-contract view consumed by the precondition evaluator: an empty array
 * means the contract resolves.
 *
 * @param {Record<string, string | undefined>} [env]
 * @returns {string[]}
 */
export function agentQaAuthEnvMissing(env = process.env) {
  return readAgentQaAuthEnv(env).missing;
}
