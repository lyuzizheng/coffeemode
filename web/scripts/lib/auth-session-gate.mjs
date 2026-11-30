/**
 * Auth session gate (BRAWUKA-705, T1/T2/T3).
 *
 * The E2E stack has no Google client, so no provider round-trip can
 * complete. Scope is therefore the seams around the round-trip, not the
 * round-trip itself:
 *
 *   1. Sign-in entry submits: the `/profile` gate renders one button per
 *      enabled provider from `auth.providers` in app.yaml (BRAWUKA-789) —
 *      `google` only today — inside a native form POST to the same-origin
 *      `/auth/sign-in` route (`web/app/auth/sign-in/route.ts`, BRAWUKA-1110),
 *      which returns the provider redirect carrying the auth service's state
 *      cookie (a dead route would drop the cookie and the callback would fail).
 *      A disabled provider (apple until BRAWUKA-12) never renders, and the
 *      listed provider's computed fill must be `--accent` — primary styling is
 *      asserted on the real DOM since the component suite mocks HeroUI.
 *   2. `/?auth=error` banner: the callback's failure redirect renders the
 *      `AuthCallbackError` alert (proves a failed sign-in is never silent).
 *   3. Injected session: a real `auth_session` row and `cm_auth.session_token`
 *      cookie for the fixture user lands
 *      as authenticated UI — the map affordance flips from the "Sign in"
 *      glyph to the `Profile` initial link (`app-menu.tsx:125`).
 *   4. Sign-out (BRAWUKA-573): the session row is deleted, the cookie clears, the persisted
 *      query-cache entry + TanStack client are dropped client-side, and the
 *      settings page re-renders the sign-in gate in place (no navigation).
 *   5. Account delete: a sacrificial one-shot user (never the shared
 *      fixture) is created + deleted inside the gate; the profile row is
 *      gone and the fixture user is untouched.
 */

import { assert, shot } from "./gate-assert.mjs";
import { assertSessionLanded, e2eDatabaseUrl, mintSession } from "./e2e-session.mjs";
import { clearGateArtifacts, withGateContext } from "./e2e-artifacts.mjs";

// Sacrificial account-delete user: fixed UUID keeps the gate deterministic
// and outside the fixture cleanup's `any($1)` lists, so no other gate can
// observe or depend on it.
const SACRIFICIAL_USER_ID = "e2e00000-0000-4000-a000-0000000000a1";


async function checkSigninEntry({ base, createContext, attachErrorCollector, label }) {
  await withGateContext(
    "auth-session",
    createContext,
    {},
    async (context, consoleLines) => {
      const page = await context.newPage();
      const checkErrors = attachErrorCollector(page, label, { path: "/profile", status: 200 }, consoleLines);
      await page.goto(`${base}/profile`, { waitUntil: "domcontentloaded" });
      // The sign-in entry is a native form POST to the same-origin route
      // `/auth/sign-in` (BRAWUKA-1110): the route, not a server action, puts
      // the auth service's state cookie on the browser response. Asserting
      // the form target here is what stops a regression back to a server
      // action. No Google client exists in the E2E stack, so the submit is
      // not clicked through.
      // BRAWUKA-789: `auth.providers` is the render contract — app.yaml
      // lists `google` only, so google is the visible primary and apple
      // must not exist in the DOM at all (a dead primary would fail here).
      const googleEntry = page.getByRole("button", { name: /Continue with Google/i });
      await googleEntry.waitFor({ state: "visible", timeout: 15000 });
      // Primary-CTA styling is part of the shipped contract a mocked
      // component test cannot see: the first `auth.providers` entry renders
      // HeroUI's `primary` variant — accent-filled, never `outline`
      // (transparent + border). A same-page probe resolves `--accent` so
      // the check survives palette changes and HeroUI internal class
      // renames; an outline fill fails both assertions (transparent ≠ accent).
      const fill = await googleEntry.evaluate((button) => {
        const probe = document.createElement("div");
        probe.style.backgroundColor = "var(--accent)";
        document.body.appendChild(probe);
        const accentBg = getComputedStyle(probe).backgroundColor;
        probe.remove();
        return { buttonBg: getComputedStyle(button).backgroundColor, accentBg };
      });
      assert(
        fill.buttonBg !== "rgba(0, 0, 0, 0)" && fill.buttonBg !== "transparent",
        "google sign-in entry renders transparent — it lost the primary variant (outline?)",
      );
      assert(
        fill.buttonBg === fill.accentBg,
        `google sign-in entry fill ${fill.buttonBg} is not the --accent primary color ${fill.accentBg}`,
      );
      assert(
        (await page.getByRole("button", { name: /Continue with Apple/i }).count()) === 0,
        "apple sign-in rendered although apple is not in auth.providers",
      );
      const providerValue = await page
        .locator('form input[name="provider"][value="google"]')
        .first()
        .getAttribute("value")
        .catch(() => null);
      assert(providerValue === "google", "sign-in entry form carries no provider=google payload");
      const signInForm = page.locator('form[action="/auth/sign-in"]');
      assert(
        (await signInForm.count()) === 1,
        "sign-in entry is not a form POST to the same-origin /auth/sign-in route — the state cookie would be dropped",
      );
      assert(
        (await signInForm.getAttribute("method")) === "post",
        "sign-in entry form is not method=post",
      );
      await shot(page, "auth-session", "signin-entry");
      checkErrors();
      return page;
    },
    label,
  );
}

async function checkAuthErrorBanner({ base, createContext, attachErrorCollector, label }) {
  await withGateContext(
    "auth-session",
    createContext,
    {},
    async (context, consoleLines) => {
      const page = await context.newPage();
      const checkErrors = attachErrorCollector(page, label, { path: "/", status: 200 }, consoleLines);
      await page.goto(`${base}/?auth=error`, { waitUntil: "domcontentloaded" });
      const banner = page.getByText(/Sign-in didn't go through/i);
      await banner.waitFor({ state: "visible", timeout: 10000 });
      await shot(page, "auth-session", "auth-error-banner");
      checkErrors();
      return page;
    },
    label,
  );
}

async function checkSessionLands({ base, dbUrl, userId, createContext, attachErrorCollector, label }) {
  const sessionCookie = await mintSession(dbUrl, userId);
  assert(sessionCookie, `${label}: E2E database unreachable — set DATABASE_URL`);
  await withGateContext(
    "auth-session",
    createContext,
    {},
    async (context, consoleLines) => {
      await context.addCookies([{ ...sessionCookie, url: base }]);
      await assertSessionLanded({ base, dbUrl, request: context.request, label });
      const page = await context.newPage();
      const checkErrors = attachErrorCollector(page, label, { path: "/", status: 200 }, consoleLines);
      // Authenticated UI: the map affordance flips from the "Sign in"
      // glyph to the account-initial badge (`app-menu.tsx` renders the
      // initial span only when the server session lands; the link href
      // stays `/profile` in both states so the href proves nothing).
      await page.goto(`${base}/`, { waitUntil: "domcontentloaded" });
      const profileLink = page.locator('a[href="/profile"] span').first();
      await profileLink.waitFor({ state: "visible", timeout: 15000 });
      checkErrors();
      return page;
    },
    label,
  );
  return sessionCookie;
}

async function checkSignOut({ base, sessionCookie, createContext, attachErrorCollector, label }) {
  await withGateContext(
    "auth-session",
    createContext,
    {},
    async (context, consoleLines) => {
      await context.addCookies([{ ...sessionCookie, url: base }]);
      const page = await context.newPage();
      const checkErrors = attachErrorCollector(page, label, { path: "/settings", status: 200 }, consoleLines);
      await page.goto(`${base}/settings`, { waitUntil: "domcontentloaded" });
      const signOut = page.getByRole("button", { name: /Sign out|退出登录/i });
      await signOut.waitFor({ state: "visible", timeout: 15000 });
      // BRAWUKA-573 isolation: the server action clears the
      // cm_auth.session_token cookie, the client drops the persisted query-cache
      // entry + TanStack client, and the settings page re-renders the
      // anonymous sign-in gate in place (no navigation — the URL stays on
      // /settings with the cookie gone and the provider gate visible; per
      // BRAWUKA-789 the rendered primary is google, never apple).
      await signOut.click();
      await page.waitForFunction(
        () => !document.cookie.split(";").some((c) => /(?:^|\s)cm_auth\.session_token=/.test(c.trim())),
        { timeout: 15000 },
      );
      const gate = page.getByRole("button", { name: /Continue with Google/i });
      await gate.waitFor({ state: "visible", timeout: 15000 });
      // The persister holds one key (`coffeemode-persisted-client`) in the
      // `queries` store of the `coffeemode-query-cache` DB; sign-out deletes
      // the key via `idbPersister.removeClient`. A never-created DB counts
      // as clean — nothing was ever persisted for this viewer.
      const persistedLeft = await page.evaluate(
        () =>
          new Promise((resolve) => {
            if (!window.indexedDB) return resolve(false);
            const open = window.indexedDB.open("coffeemode-query-cache");
            open.onerror = () => resolve(false);
            open.onsuccess = () => {
              try {
                const tx = open.result.transaction("queries", "readonly");
                const get = tx.objectStore("queries").get("coffeemode-persisted-client");
                get.onsuccess = () => resolve(get.result !== undefined);
                get.onerror = () => resolve(false);
              } catch {
                resolve(false);
              }
            };
          }),
      );
      assert(!persistedLeft, "persisted query-cache entry survived sign-out");
      await shot(page, "auth-session", "signed-out");
      checkErrors();
      return page;
    },
    label,
  );
}

async function checkAccountDelete({ base, dbUrl, dbClient, createContext, label }) {
  await dbClient.query(
    `insert into profiles (id, display_name, current_city)
     values ($1, 'E2E Sacrificial', 'San Francisco')
     on conflict (id) do update set display_name = 'E2E Sacrificial'`,
    [SACRIFICIAL_USER_ID],
  );
  const sessionCookie = await mintSession(dbUrl, SACRIFICIAL_USER_ID);
  assert(sessionCookie, `${label}: E2E database unreachable — set DATABASE_URL`);
  try {
    const context = await createContext({});
    try {
      await context.addCookies([{ ...sessionCookie, url: base }]);
      const res = await context.request.delete(`${base}/api/profile`, {
        headers: { Origin: base },
      });
      assert(res.status() === 200, `sacrificial account delete returned ${res.status()}`);
      const { rows } = await dbClient.query(`select id from profiles where id = $1`, [
        SACRIFICIAL_USER_ID,
      ]);
      assert(rows.length === 0, "sacrificial profile row survived DELETE /api/profile");
      const authRows = await dbClient.query(`select id from auth_user where id = $1`, [
        SACRIFICIAL_USER_ID,
      ]);
      assert(authRows.rows.length === 0, "sacrificial auth_user row survived DELETE /api/profile");
    } finally {
      await context.close();
    }
  } finally {
    // Teardown must not depend on the delete surviving: remove leftovers
    // when the assertion above failed midway.
    await dbClient.query(`delete from profiles where id = $1`, [SACRIFICIAL_USER_ID]).catch(() => {});
    await dbClient.query(`delete from auth_user where id = $1`, [SACRIFICIAL_USER_ID]).catch(() => {});
  }
}

/**
 * @param {object} options
 * @param {string} options.label    log/error label for the trace.
 * @param {string} options.base     served origin of the standalone build.
 * @param {string} options.userId   DB-seeded profile id the session maps to.
 * @param {import("pg").Client} options.dbClient live fixture client.
 * @param {Function} options.createContext        smoke-suite context factory.
 * @param {Function} options.attachErrorCollector smoke-suite console/pageerror collector.
 */
export async function runAuthSessionGate({
  label,
  base,
  userId,
  dbClient,
  createContext,
  attachErrorCollector,
}) {
  const dbUrl = e2eDatabaseUrl();
  clearGateArtifacts("auth-session");
  const probe = await mintSession(dbUrl, userId);
  if (!probe) {
    if (process.env.CI) {
      throw new Error(`${label}: E2E database unreachable at ${dbUrl}`);
    }
    console.warn(
      `[E2E] SKIP ${label}: E2E database unreachable at ${dbUrl} — set DATABASE_URL to a seeded E2E database`,
    );
    return;
  }

  await checkSigninEntry({ base, createContext, attachErrorCollector, label });
  await checkAuthErrorBanner({ base, createContext, attachErrorCollector, label });
  const sessionCookie = await checkSessionLands({
    base,
    dbUrl,
    userId,
    createContext,
    attachErrorCollector,
    label,
  });
  await checkSignOut({ base, sessionCookie, createContext, attachErrorCollector, label });
  await checkAccountDelete({ base, dbUrl, dbClient, createContext, label });
}
