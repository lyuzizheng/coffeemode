#!/usr/bin/env node
/**
 * Browser-level OAuth regression suite for the standalone auth cutover
 * (BRAWUKA-1117).
 *
 * Two live regressions reached the owner because every earlier probe was a
 * curl call: the state cookie was dropped on the browser-facing sign-in hop
 * (BRAWUKA-1110) and CSP `form-action 'self'` blocked the Google redirect
 * (BRAWUKA-1116). Both are invisible to a server-side request; only a browser
 * that submits the real form and follows the real redirect catches them.
 *
 * The suite runs a production build behind a local HTTPS terminator (`tls.mjs`
 * — the `__Secure-` cookie contract only exists on https), the real auth
 * service, a real Postgres, and a fake Google that replaces exactly two
 * boundaries: the browser's navigation to the consent page and the auth
 * service's server-side token exchange.
 *
 * Checks (each can be selected with `AUTH_E2E_ONLY`; `complete` also runs
 * `start`, which supplies its `state`):
 *   start             submit the form → provider URL, PKCE, state cookie, no
 *                     CSP block
 *   complete          callback → auth_user / auth_account / auth_session /
 *                     profile, session cookie, signed-in UI
 *   start-http-proto  the staging hop: the POST carries `x-forwarded-proto:
 *                     http` while the browser is on https; `redirect_uri` still
 *                     comes from the validated Origin
 *   signout           every `__Secure-` deletion in the sign-out action
 *                     response carries Secure, the session row is gone, the
 *                     next request is anonymous
 *   switch            a second account gets a new viewer cache key, and the
 *                     owner guard deletes the first account's persisted client
 *                     before it can hydrate
 *   revoke            revoking the allowlist row refuses the very next request
 *   operator          beta-allowlist.mjs remove deletes the live sessions
 *
 * Usage:
 *   npm run test:e2e:auth
 *   AUTH_E2E_ONLY=start npm run test:e2e:auth
 *
 * Env:
 *   DATABASE_URL / E2E_DATABASE_URL  seeded E2E database (Postgres + PostGIS)
 *   AUTH_E2E_ONLY                    comma list of checks (mutations use this)
 *   AUTH_E2E_HEADFUL                 `1` shows the browser
 */
import { existsSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";
import { clearGateArtifacts } from "./lib/e2e-artifacts.mjs";
import { DEFAULT_DATABASE_URL, setupDbFixtures, teardownDbFixtures } from "./lib/e2e-fixtures.mjs";
import { postgresReachable, startOAuthStack } from "./lib/oauth-e2e/stack.mjs";
import { invite, resetIdentity } from "./lib/oauth-e2e/records.mjs";
import { completeCheck, startCheck, startHttpProtoCheck } from "./lib/oauth-e2e/checks/signin.mjs";
import { signOutCheck, switchCheck } from "./lib/oauth-e2e/checks/session.mjs";
import { operatorCheck, revokeCheck } from "./lib/oauth-e2e/checks/revocation.mjs";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const SLUG = "auth-oauth";
const dbUrl = process.env.E2E_DATABASE_URL ?? process.env.DATABASE_URL ?? DEFAULT_DATABASE_URL;

/** Identities the fake provider can mint; two are enough for isolation. */
const OWNER = {
  email: "oauth.owner@coffeemode.test",
  name: "OAuth Owner",
  sub: "e2e-google-subject-owner",
  picture: "https://lh3.googleusercontent.com/e2e/owner.png",
};
const SECOND = {
  email: "oauth.second@coffeemode.test",
  name: "OAuth Second",
  sub: "e2e-google-subject-second",
  picture: "https://lh3.googleusercontent.com/e2e/second.png",
};

/** Ordered checks. `start` feeds `complete` through `state`. */
const CHECKS = [
  ["start", startCheck],
  ["complete", completeCheck],
  ["start-http-proto", startHttpProtoCheck],
  ["signout", signOutCheck],
  ["switch", switchCheck],
  ["revoke", revokeCheck],
  ["operator", operatorCheck],
];

const only = (process.env.AUTH_E2E_ONLY ?? "")
  .split(",")
  .map((value) => value.trim())
  .filter(Boolean);

/** A check that cannot run without another one's state. */
const PREREQUISITES = { complete: ["start"] };

const requested = only.length === 0 ? CHECKS.map(([name]) => name) : only;
const effective = new Set(requested);
for (const name of requested) {
  for (const dependency of PREREQUISITES[name] ?? []) effective.add(dependency);
}
/** Run set after prerequisites: `AUTH_E2E_ONLY=complete` also runs `start`. */
const shouldRun = (name) => effective.has(name);

let browser = null;
let db = null;
let stack = null;
const failures = [];

async function runCheck(name, run, context) {
  try {
    await run(context);
    console.log(`[auth-e2e] ok ${name}`);
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error);
    failures.push(`${name}: ${message}`);
    console.error(`[auth-e2e] FAIL ${name} — ${message}`);
  }
}

async function prepareDatabase() {
  const fixtures = await setupDbFixtures({ dbUrl, tag: "[auth-e2e]" });
  db = fixtures.dbClient;
  for (const identity of [OWNER, SECOND]) {
    await resetIdentity(db, identity.email);
    await invite(db, identity.email);
  }
}

async function main() {
  if (!process.env.E2E_BASE_URL && !existsSync(join(root, ".next", "BUILD_ID"))) {
    throw new Error("No production build in web/.next — run `npm run build` first.");
  }
  if (!(await postgresReachable(dbUrl))) {
    throw new Error(`E2E database is not reachable at ${dbUrl}`);
  }
  clearGateArtifacts(SLUG);
  await prepareDatabase();

  stack = await startOAuthStack({
    dbUrl,
    certDir: join(root, ".e2e-artifacts", SLUG, "tls"),
    betaMode: "1",
    onAuthLog:
      process.env.AUTH_E2E_DEBUG === "1" ? (line) => process.stdout.write(`[service] ${line}`) : undefined,
  });
  console.log(`[auth-e2e] stack ready at ${stack.base}`);

  browser = await chromium.launch({
    headless: process.env.AUTH_E2E_HEADFUL !== "1",
    args: stack.browserArgs,
  });
  const context = {
    base: stack.base,
    db,
    dbUrl,
    certDir: join(root, ".e2e-artifacts", SLUG, "tls"),
    browser,
    root,
    slug: SLUG,
    stack,
    identity: OWNER,
    identities: [OWNER, SECOND],
    state: {},
    shouldRun,
  };
  for (const [name, run] of CHECKS) {
    if (shouldRun(name)) await runCheck(name, run, context);
  }

  if (failures.length > 0) {
    throw new Error(`${failures.length} check(s) failed:\n  - ${failures.join("\n  - ")}`);
  }
}

try {
  await main();
  console.log(`[auth-e2e] PASS — artifacts in web/.e2e-artifacts/${SLUG}/`);
} catch (error) {
  console.error(`[auth-e2e] FAIL — ${error instanceof Error ? error.message : String(error)}`);
  process.exitCode = 1;
} finally {
  await browser?.close().catch(() => {});
  await stack?.stop().catch(() => {});
  if (db) {
    for (const identity of [OWNER, SECOND]) {
      await resetIdentity(db, identity.email).catch(() => {});
    }
    await teardownDbFixtures(db).catch(() => {});
    db = null;
  }
}
