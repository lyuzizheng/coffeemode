import fs from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";

/**
 * Auth cutover runbook contract (BRAWUKA-1082).
 *
 * The release order and the operator path are part of the change: a first
 * sign-in before the identity backfill mints a new UUID, and Supabase Auth
 * provisioning no longer exists. These assertions keep the runbook from
 * drifting back to the retired flow.
 */
const REPO_ROOT = path.resolve(__dirname, "../../..");

function read(relative: string): string {
  return fs.readFileSync(path.join(REPO_ROOT, relative), "utf8");
}

describe("auth cutover runbook contract", () => {
  it("requires the backfill before auth starts", () => {
    const readme = read("deploy/dokploy/README.md");
    expect(readme).toContain("backfill dry-run");
    expect(readme).toContain("--apply");
    expect(readme).toContain("identity_backfill_pending");
    expect(readme).toContain("0 conflicts");

    const adr = read("docs/adr/0011-standalone-better-auth.md");
    expect(adr).toContain("mandatory order");
    expect(adr).toContain("identity_backfill_pending");
  });

  it("documents manual auth-image publishing and digest pinning", () => {
    expect(read("deploy/dokploy/README.md")).toContain("Run workflow");
    expect(read(".github/workflows/auth-image.yml")).toContain("manual dispatch");
  });

  it("documents that only the default SERVICE_ACCOUNT_ID is supported", () => {
    const readme = read("deploy/dokploy/README.md");
    expect(readme).toContain("only supported value");
    expect(readme).toContain("0016_seed_service_account.up.sql");
    expect(readme).not.toMatch(/must match the web app when overridden/i);
    expect(readme).not.toMatch(/override must exist in the auth Compose project/i);
  });

  it("does not tell the operator to provision Supabase Auth users", () => {
    const doc = read("docs/agent/pending-user-actions.md");
    const start = doc.indexOf("## 1b.");
    const end = doc.indexOf("## 2.", start);
    const beta = doc.slice(start, end);
    expect(beta).toContain("beta-allowlist.mjs");
    expect(beta).not.toContain("Supabase Users page");
    expect(beta).not.toContain("SUPABASE_SECRET_KEY");
    expect(beta).not.toMatch(/provisions? the Supabase Auth user/i);
  });
});
