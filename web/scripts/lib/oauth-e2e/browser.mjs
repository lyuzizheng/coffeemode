/**
 * Browser helpers for the OAuth regression suite (BRAWUKA-1117).
 *
 * The suite's whole point is that these steps run in a real browser: a form
 * POST, a cross-origin redirect, a cookie jar that enforces `__Secure-`, and a
 * navigation back through the callback. Anything that can be asserted on a
 * `fetch()` response already has a route-level test; these helpers exist for
 * the boundary those tests cannot see.
 */
import { assert, shot } from "../gate-assert.mjs";
import { fakeAuthorizationCode } from "./fake-google.mjs";

export const SESSION_COOKIE = "__Secure-cm_auth.session_token";
export const STATE_COOKIE = "__Secure-cm_auth.state";
export const VIEWER_COOKIE = "cm_viewer";

/** IndexedDB location the TanStack persister uses (BRAWUKA-573). */
export const PERSISTER = Object.freeze({
  dbName: "coffeemode-query-cache",
  storeName: "queries",
  key: "coffeemode-persisted-client",
});

/** Session-storage key for the deletes recorded by the init script below. */
export const PERSISTER_DELETES_KEY = "cm_e2e_persister_deletes";

/** Unique loopback client address per context (see `newOAuthContext`). */
let clientIpCounter = 0;

function nextClientIp() {
  clientIpCounter += 1;
  return `10.244.${Math.floor(clientIpCounter / 250)}.${(clientIpCounter % 250) + 1}`;
}

/**
 * A context with stubs for the third-party map/telemetry boundaries the pages
 * load, plus a distinct `cf-connecting-ip`.
 *
 * The auth service keys Better Auth's sign-in rate limiter on that header
 * (`advanced.ipAddress`), so without it six sign-ins in one suite share a
 * bucket and the last one gets 429. A per-context address keeps the real
 * limiter in the loop instead of disabling it.
 */
export async function newOAuthContext(browser, options = {}) {
  const context = await browser.newContext({
    ignoreHTTPSErrors: true,
    locale: "en-US",
    viewport: { width: 1280, height: 800 },
    ...options,
  });
  await context.setExtraHTTPHeaders({ "cf-connecting-ip": nextClientIp() });
  await context.route("**/*apple-mapkit*", (route) => route.fulfill({ status: 200, body: "" }));
  await context.route("**/*maps.googleapis.com*", (route) =>
    route.fulfill({ status: 200, json: { status: "OK", results: [] } }),
  );
  await context.route("**/api/mapkit-token", (route) =>
    route.fulfill({ status: 200, json: { token: "e2e-fake-mapkit-token" } }),
  );
  await context.route("**/tiles.openfreemap.org/**", (route) =>
    route.fulfill({ status: 200, body: "" }),
  );
  // Record the persister's own delete of the cached client. The account-switch
  // check must see the owner guard act: a valid fixture that is hydrated (guard
  // removed) is later overwritten by the next persist, so "the entry is gone"
  // alone cannot attribute the outcome. sessionStorage survives the navigation
  // that mounts the app, unlike a window array.
  await context.addInitScript(
    ({ storeName, key, recordKey }) => {
      const originalDelete = IDBObjectStore.prototype.delete;
      IDBObjectStore.prototype.delete = function (query) {
        try {
          if (this.name === storeName && query === key) {
            const recorded = JSON.parse(sessionStorage.getItem(recordKey) ?? "[]");
            recorded.push(Date.now());
            sessionStorage.setItem(recordKey, JSON.stringify(recorded));
          }
        } catch {
          // Opaque origins have no storage; nothing to record.
        }
        return originalDelete.call(this, query);
      };
    },
    { storeName: PERSISTER.storeName, key: PERSISTER.key, recordKey: PERSISTER_DELETES_KEY },
  );
  return context;
}

/** Assert the provider URL carries the contract the callback depends on. */
export function assertAuthorizationUrl(googleUrl, base) {
  const google = new URL(googleUrl);
  assert(google.origin === "https://accounts.google.com", `provider origin is ${google.origin}`);
  assert(
    google.searchParams.get("redirect_uri") === `${base}/auth/callback`,
    `redirect_uri is ${google.searchParams.get("redirect_uri")}, expected ${base}/auth/callback`,
  );
  assert(Boolean(google.searchParams.get("client_id")), "Google URL carries no client_id");
  assert(Boolean(google.searchParams.get("state")), "Google URL carries no state");
  assert(Boolean(google.searchParams.get("code_challenge")), "Google URL carries no PKCE code_challenge");
  assert(
    google.searchParams.get("code_challenge_method") === "S256",
    `code_challenge_method is ${google.searchParams.get("code_challenge_method")}`,
  );
  return google.searchParams.get("state");
}

/**
 * Assert the browser stored the auth service's state cookie before leaving the
 * origin. This is the exact BRAWUKA-1110 regression: a server action copied the
 * cookie through `cookies().set()` and the browser never presented it at the
 * callback.
 */
export function assertStateCookie(cookie) {
  assert(cookie, `the browser did not store ${STATE_COOKIE} — the auth service Set-Cookie was dropped`);
  assert(cookie.path === "/", `state cookie path is ${cookie.path}, expected /`);
  assert(cookie.httpOnly === true, "state cookie is not HttpOnly");
  assert(cookie.secure === true, "state cookie is not Secure");
}

/**
 * Click "Continue with Google" and stop on the provider page.
 *
 * The browser really navigates to `accounts.google.com`: Chromium's resolver
 * maps that host to the local consent stub (`startOAuthStack().browserArgs`),
 * so a CSP `form-action` block is observable exactly as in production — the
 * navigation never commits and the wait times out with the console lines that
 * explain why. Playwright request routing is useless here: it does not see the
 * redirect target of a cross-origin form POST.
 */
export async function startGoogleSignIn(context, identity, { base, slug }) {
  const page = await context.newPage();
  const consoleLines = [];
  page.on("console", (message) => consoleLines.push(message.text()));
  page.on("pageerror", (error) => consoleLines.push(`pageerror: ${error.message}`));

  await page.goto(`${base}/`, { waitUntil: "domcontentloaded" });
  const entry = page.getByRole("button", { name: /Continue with Google/i });
  await entry.waitFor({ state: "visible", timeout: 20000 });
  await entry.click();

  try {
    await page.waitForURL(/^https:\/\/accounts\.google\.com\//, { timeout: 20000 });
  } catch {
    const csp = consoleLines.filter((line) => /form-action|Content Security Policy|Refused to/i.test(line));
    throw new Error(
      "the browser never reached accounts.google.com after the sign-in form submit" +
        (csp.length > 0
          ? ` — CSP: ${csp.join(" | ")}`
          : ` — console: ${consoleLines.slice(-4).join(" | ")}`),
    );
  }

  const violations = consoleLines.filter((line) => /form-action|Refused to send form data/i.test(line));
  assert(violations.length === 0, `CSP form-action violation on the provider redirect: ${violations.join(" | ")}`);

  const googleUrl = page.url();
  const state = assertAuthorizationUrl(googleUrl, base);
  assertStateCookie((await context.cookies()).find((cookie) => cookie.name === STATE_COOKIE) ?? null);
  assert(
    (await page.getByRole("heading", { name: /Choose an account/i }).count()) === 1,
    "the provider page did not render — the navigation was not a real page load",
  );

  await shot(page, slug, "google-start");
  return { page, state, googleUrl };
}

/** Navigate the provider's approval back through the app callback. */
export async function completeSignIn(page, identity, { base, state }) {
  const code = fakeAuthorizationCode(identity);
  const callback = `${base}/auth/callback?code=${encodeURIComponent(code)}&state=${encodeURIComponent(state)}`;
  const response = await page.goto(callback, { waitUntil: "domcontentloaded" });
  assert(response, "callback navigation produced no response");
  const final = new URL(page.url());
  assert(final.origin === base, `callback ended on ${final.origin}, expected ${base}`);
  assert(!final.searchParams.has("auth"), `callback landed on the error surface: ${page.url()}`);
  return page;
}

/** End-to-end sign-in in a fresh context. */
export async function signedInContext(browser, identity, { base, slug }) {
  const context = await newOAuthContext(browser);
  const started = await startGoogleSignIn(context, identity, { base, slug });
  await completeSignIn(started.page, identity, { base, state: started.state });
  return { context, page: started.page };
}

/** The stored session cookie, or null. */
export async function sessionCookie(context, base) {
  return (await context.cookies(base)).find((cookie) => cookie.name === SESSION_COOKIE) ?? null;
}

/** The stored viewer cache tag, or null. */
export async function viewerCookie(context, base) {
  return (await context.cookies(base)).find((cookie) => cookie.name === VIEWER_COOKIE) ?? null;
}

/** Wait for the signed-in settings surface (sign-out is its affordance). */
export async function waitForSignedIn(page, base) {
  await page.goto(`${base}/settings`, { waitUntil: "domcontentloaded" });
  await page.getByRole("button", { name: /Sign out|退出登录/i }).waitFor({ state: "visible", timeout: 20000 });
}
