/**
 * Revocation checks (BRAWUKA-1117).
 *
 * Two mechanisms end a revoked identity, and both must work on the NEXT
 * request:
 *   - the admission gate re-reads `beta_allowlist` per request, so revoking the
 *     row refuses a still-live session (no cache of an "allowed" answer);
 *   - the operator CLI also deletes the address's live sessions, so the
 *     browser cannot present a session that names a revoked address.
 */
import { spawnSync } from "node:child_process";
import { join } from "node:path";
import { assert, shot } from "../../gate-assert.mjs";
import { sessionCookie, signedInContext } from "../browser.mjs";
import { expectSignedIn, invite, revokeAllowlistRow, scalar } from "../records.mjs";

/**
 * Revoke the allowlist row only, keeping the session alive, then prove the
 * very next page and API requests are refused.
 */
export async function revokeCheck({ base, db, browser, slug, identity }) {
  const { context, page } = await signedInContext(browser, identity, { base, slug });
  try {
    await expectSignedIn(db, page, identity, { base });
    await revokeAllowlistRow(db, identity.email);

    await page.goto(`${base}/`, { waitUntil: "domcontentloaded" });
    const refusal = page.getByRole("heading", { name: /isn.t invited yet/i });
    const refused = await refusal
      .waitFor({ timeout: 20000 })
      .then(() => true)
      .catch(() => false);
    assert(
      refused,
      "the revoked address was still admitted on the next page request — expected the \"isn't invited yet\" refusal",
    );
    assert(
      (await page.locator("aside, canvas.maplibregl-canvas").count()) === 0,
      "the revoked account still reached the product shell",
    );
    assert(
      !(await sessionCookie(context, base)),
      "the refusal response did not expire the session cookie",
    );

    const api = await context.request.get(`${base}/api/profile/cafes`, { headers: { Origin: base } });
    assert(api.status() === 401 || api.status() === 403, `revoked API returned ${api.status()}`);
    await shot(page, slug, "revoked");
  } finally {
    await context.close();
  }
}

/** The operator path: `beta-allowlist.mjs remove` ends the live sessions. */
export async function operatorCheck({ base, db, dbUrl, browser, root, slug, identity }) {
  await invite(db, identity.email);
  const { context, page } = await signedInContext(browser, identity, { base, slug });
  try {
    const rows = await expectSignedIn(db, page, identity, { base });
    const result = spawnSync(
      process.execPath,
      [join(root, "scripts", "beta-allowlist.mjs"), "remove", identity.email, "--database-url", dbUrl],
      { encoding: "utf8" },
    );
    assert(result.status === 0, `beta-allowlist remove exited ${result.status}: ${result.stderr}`);
    assert(
      !(await scalar(db, "select id from auth_session where id = $1", [rows.session.id])),
      "beta-allowlist remove did not delete the live auth_session row",
    );

    await page.goto(`${base}/`, { waitUntil: "domcontentloaded" });
    await page.getByRole("heading", { name: /in closed beta/i }).waitFor({ timeout: 20000 });
    assert(
      (await page.getByRole("heading", { name: /isn.t invited yet/i }).count()) === 0,
      "a revoked session was still treated as signed in",
    );
    await shot(page, slug, "operator-revoked");
  } finally {
    await context.close();
  }
}
