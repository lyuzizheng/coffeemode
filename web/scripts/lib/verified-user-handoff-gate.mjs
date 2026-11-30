/**
 * Verified-user handoff browser gate (BRAWUKA-723 / BRAWUKA-750).
 *
 * Renders the REAL `/cafes/[id]` page in a real browser with a real
 * Unicode-named auth session and asserts the rendered cafe content plus the
 * authenticated state — the evidence a Vitest replay cannot supply.
 *
 * Sessions are opaque `auth_session` rows (BRAWUKA-1082): there is no bearer
 * or refresh token to rotate, and the page's identity comes from the same
 * database row the proxy verifies. Each case mints a fresh session for the
 * fixture user with a Unicode display name.
 */
import { assert, shot } from "./gate-assert.mjs";
import { e2eDatabaseUrl, mintSession } from "./e2e-session.mjs";
import { clearGateArtifacts, withGateContext } from "./e2e-artifacts.mjs";

async function checkRenderedCafeSession({
  base,
  cafeId,
  cafeName,
  sessionCookie,
  createContext,
  attachErrorCollector,
  stepLabel,
  shotName,
}) {
  await withGateContext(
    "verified-user-handoff",
    createContext,
    {},
    async (context, consoleLines) => {
      await context.addCookies([{ ...sessionCookie, url: base }]);
      const page = await context.newPage();
      const checkErrors = attachErrorCollector(page, stepLabel, { path: `/cafes/${cafeId}`, status: 200 }, consoleLines);
      const res = await page.goto(`${base}/cafes/${cafeId}`, { waitUntil: "domcontentloaded" });
      assert(res?.status() === 200, `Expected 200 for seeded cafe, got ${res?.status()}`);

      // Rendered cafe content: the cafe name heading is visible …
      await page.getByRole("heading", { name: cafeName }).first().waitFor({ state: "visible", timeout: 20000 });
      // … and the session landed authenticated: the map affordance shows
      // the account initial, not the sign-in glyph.
      const profileBadge = page.locator('a[href="/profile"] span').first();
      await profileBadge.waitFor({ state: "visible", timeout: 15000 });
      const initial = (await profileBadge.textContent())?.trim() ?? "";
      assert(initial.length > 0, "signed-in account initial missing on rendered cafe page");

      // The SSR shell hands off to the hydrated app in place.
      await page.locator("aside").first().waitFor({ state: "visible", timeout: 20000 });
      await shot(page, "verified-user-handoff", shotName);
      checkErrors();
      return page;
    },
    stepLabel,
  );
}

/**
 * @param {object} options
 * @param {string} options.label    log/error label for the trace.
 * @param {string} options.base     served origin of the standalone build.
 * @param {string} options.cafeId   DB-seeded cafe id.
 * @param {string} options.cafeName seeded cafe's display name.
 * @param {string} options.userId   DB-seeded profile id the session maps to.
 * @param {Function} options.createContext        smoke-suite context factory.
 * @param {Function} options.attachErrorCollector smoke-suite console/pageerror collector.
 */
export async function runVerifiedUserHandoffGate({
  label,
  base,
  cafeId,
  cafeName,
  userId,
  createContext,
  attachErrorCollector,
}) {
  clearGateArtifacts("verified-user-handoff");
  const dbUrl = e2eDatabaseUrl();

  const sanity = await mintSession(dbUrl, userId);
  assert(sanity, `${label}: E2E database unreachable — set DATABASE_URL to the seeded fixture DB`);

  for (const [name, shotName] of [["李明", "chinese"], ["☕ Nomad", "emoji"]]) {
    const cookie = await mintSession(dbUrl, userId, undefined, { name });
    assert(cookie, `${label}: unicode session mint failed for ${name}`);
    await checkRenderedCafeSession({
      base,
      cafeId,
      cafeName,
      sessionCookie: cookie,
      createContext,
      attachErrorCollector,
      stepLabel: `${label} ${name}`,
      shotName,
    });
  }
}
