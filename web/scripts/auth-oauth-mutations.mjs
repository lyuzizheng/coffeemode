#!/usr/bin/env node
/**
 * Mutation proof for the browser-level OAuth suite (BRAWUKA-1117).
 *
 * A regression suite that has never been seen to fail is an assumption. This
 * runner reintroduces each of the five defects the suite exists for, rebuilds
 * the production bundle (the CSP policy, the server action, the route and the
 * persister are all baked into it), runs only the check that owns the defect,
 * and requires that check to fail. Every mutation is reverted in a `finally`,
 * and the tree is rebuilt clean at the end.
 *
 *   npm run test:e2e:auth:mutations
 *
 * The mutations:
 *   1. sign-in route stops forwarding the auth service `Set-Cookie`
 *      (BRAWUKA-1110)                      → `start` must fail
 *   2. CSP goes back to `form-action 'self'`
 *      (BRAWUKA-1116)                      → `start` must fail
 *   3. sign-out clears `__Secure-` cookies without `Secure`
 *      (BRAWUKA-1055 P1-3)                 → `signout` must fail
 *   4. admission always says allowed, so a revoked row is not re-read
 *      (BRAWUKA-972)                       → `revoke` must fail
 *   5. the persister drops the owner comparison, so account B hydrates
 *      account A's cache (BRAWUKA-573)      → `switch` must fail
 */
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, rmSync, unlinkSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");

/**
 * One mutation run at a time. Every iteration rewrites a source file and
 * rebuilds `web/.next`, so two overlapping runs (an interrupted one plus a
 * retry) corrupt each other's build and prove nothing. The lock lives under
 * the ignored artifact directory, never in the repository.
 */
const lockDir = join(root, ".e2e-artifacts");
const lockPath = join(lockDir, "auth-oauth-mutations.lock");
mkdirSync(lockDir, { recursive: true });

/** A lock left by a killed run is stale; take it over when its PID is gone. */
function lockOwnerIsAlive() {
  try {
    const pid = Number.parseInt(readFileSync(lockPath, "utf8").trim(), 10);
    if (!Number.isFinite(pid) || pid <= 0) return false;
    process.kill(pid, 0);
    return true;
  } catch (error) {
    // ESRCH = no such process; anything else (EPERM) means it exists.
    return error?.code !== "ESRCH";
  }
}

if (existsSync(lockPath) && lockOwnerIsAlive()) {
  console.error(
    `[mutations] another run holds ${lockPath} — remove it only when no mutation run is active`,
  );
  process.exit(1);
}
writeFileSync(lockPath, String(process.pid));
process.on("exit", () => {
  try {
    unlinkSync(lockPath);
  } catch {
    // Already gone.
  }
});

/** @type {{ name: string, file: string, from: string, to: string, check: string, reason: string }[]} */
const MUTATIONS = [
  {
    name: "state-cookie-dropped",
    file: "app/auth/sign-in/route.ts",
    from: "return redirect(data.url, responseSetCookies(upstream.headers));",
    to: "return redirect(data.url);",
    check: "start",
    reason: "the auth service Set-Cookie never reaches the browser (BRAWUKA-1110)",
  },
  {
    name: "form-action-self",
    file: "lib/security/headers.ts",
    from: `"form-action 'self' " + FORM_ACTION_EXTRA`,
    to: `"form-action 'self'"`,
    check: "start",
    reason: "CSP blocks the provider redirect (BRAWUKA-1116)",
  },
  {
    name: "signout-without-secure",
    file: "lib/auth/actions.ts",
    from: `secure: name.startsWith("__Secure-"),`,
    to: "secure: false,",
    check: "signout",
    reason: "the sign-out deletion omits Secure, so Chrome drops it for a __Secure- name (BRAWUKA-1055 P1-3)",
  },
  {
    name: "revocation-cached",
    file: "lib/beta/access.ts",
    from: "const allowed = await isBetaEmailAllowed(normalized);",
    to: "const allowed = true;\n  void isBetaEmailAllowed;",
    check: "revoke",
    reason: "a revoked address is not re-read on the next request (BRAWUKA-972)",
  },
  {
    name: "switch-owner-guard-removed",
    file: "lib/query/persister.ts",
    from: "      stored.owner !== getViewerIdFromCookies() ||\n",
    to: "",
    check: "switch",
    reason: "the persister hydrates a foreign owner's cache on a shared device (BRAWUKA-573 / BRAWUKA-1117 P1-3)",
  },
];

function run(command, args, env = {}) {
  return spawnSync(command, args, {
    cwd: root,
    encoding: "utf8",
    env: { ...process.env, ...env },
    timeout: 600_000,
  });
}

function build() {
  // The E2E harness copies static assets into `.next/standalone/.next`, which
  // makes Next's rebuild fail with ENOTEMPTY on the previous standalone
  // directory. Removing just that directory is enough (and much cheaper than a
  // full `.next` wipe).
  rmSync(join(root, ".next", "standalone"), {
    recursive: true,
    force: true,
    maxRetries: 10,
    retryDelay: 200,
  });
  const result = run(process.execPath, [join(root, "node_modules", "next", "dist", "bin", "next"), "build"]);
  if (result.status !== 0) {
    throw new Error(`next build failed:\n${(result.stderr ?? "").slice(-2000)}`);
  }
}

const failures = [];

/** Optional subset: `AUTH_E2E_MUTATIONS=name,name` for a targeted re-proof. */
const selected = (process.env.AUTH_E2E_MUTATIONS ?? "")
  .split(",")
  .map((value) => value.trim())
  .filter(Boolean);
const mutations = selected.length === 0
  ? MUTATIONS
  : MUTATIONS.filter((mutation) => selected.includes(mutation.name));

if (mutations.length === 0) {
  // A typo in the filter must never read as a pass: silence would look green.
  process.stderr.write(`[mutations] FAIL — AUTH_E2E_MUTATIONS matched no mutation: ${selected.join(", ")}\n`);
  process.exit(1);
}

for (const mutation of mutations) {
  const path = join(root, mutation.file);
  const original = readFileSync(path, "utf8");
  process.stdout.write(`[mutations] ${mutation.name}: ${mutation.reason}\n`);
  try {
    if (!original.includes(mutation.from)) {
      throw new Error(`mutation anchor not found in ${mutation.file}`);
    }
    writeFileSync(path, original.replace(mutation.from, mutation.to));
    build();
    const result = run(process.execPath, ["scripts/auth-oauth-e2e.mjs"], {
      AUTH_E2E_ONLY: mutation.check,
    });
    const combined = `${result.stdout ?? ""}\n${result.stderr ?? ""}`;
    // A crash is not proof: the owning check must print its own FAIL line.
    // A top-level harness error (no build, unreachable DB, stack failure)
    // exits non-zero without one.
    const owningLine = combined
      .split("\n")
      .find((entry) => entry.startsWith(`[auth-e2e] FAIL ${mutation.check} —`));
    if (result.status === 0) {
      failures.push(`${mutation.name}: the ${mutation.check} check PASSED on a mutated build`);
      process.stdout.write(`[mutations] FAIL ${mutation.name} — suite stayed green\n`);
    } else if (!owningLine) {
      const tail = combined.trim().split("\n").slice(-3).join(" | ");
      failures.push(`${mutation.name}: the suite failed outside the ${mutation.check} check (startup/crash): ${tail}`);
      process.stdout.write(`[mutations] FAIL ${mutation.name} — no owning-check failure line\n`);
    } else {
      process.stdout.write(`[mutations] ok ${mutation.name} — ${owningLine.trim()}\n`);
    }
  } catch (error) {
    failures.push(`${mutation.name}: ${error.message}`);
    process.stdout.write(`[mutations] FAIL ${mutation.name} — ${error.message}\n`);
  } finally {
    writeFileSync(path, original);
  }
}

// Leave the tree with a clean, unmutated build for the caller.
build();

if (failures.length > 0) {
  process.stderr.write(`[mutations] FAIL\n  - ${failures.join("\n  - ")}\n`);
  process.exitCode = 1;
} else {
  process.stdout.write("[mutations] PASS — every mutation failed the suite it targets\n");
}
