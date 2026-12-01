#!/usr/bin/env node
/**
 * Staging smoke for the browser-facing OAuth start (BRAWUKA-1117).
 *
 * The local suite (`npm run test:e2e:auth`) owns the full round-trip. This
 * script proves the deployed origin behaves the same way: the sign-in form
 * really leaves for `accounts.google.com`, the state cookie is stored as
 * `__Secure-cm_auth.state` (Path=/, HttpOnly, Secure), and no CSP
 * `form-action` violation blocks the redirect.
 *
 * It stops at Google consent — it never approves, never signs in, and never
 * prints an email address or a secret. A pass/fail line is the whole output.
 *
 * Cloudflare Access: staging sits behind Access, so a service token is needed.
 * Provide `CF_ACCESS_CLIENT_ID` and `CF_ACCESS_CLIENT_SECRET` (Cloudflare Zero
 * Trust → Access → Service Auth). The values are sent as the Access headers on
 * every request and are never logged.
 *
 * Usage:
 *   AUTH_SMOKE_BASE_URL=https://staging.cafemood.app \
 *   CF_ACCESS_CLIENT_ID=... CF_ACCESS_CLIENT_SECRET=... \
 *   npm run test:smoke:auth:staging
 *
 * Exit codes: 0 pass, 1 failure, 2 missing Access credentials.
 */
import { chromium } from "playwright";

const base = (process.env.AUTH_SMOKE_BASE_URL ?? "https://staging.cafemood.app").replace(/\/+$/, "");
const accessId = process.env.CF_ACCESS_CLIENT_ID?.trim();
const accessSecret = process.env.CF_ACCESS_CLIENT_SECRET?.trim();

const STATE_COOKIE = "__Secure-cm_auth.state";

function fail(message) {
  console.error(`auth-staging-smoke: FAIL — ${message}`);
  process.exitCode = 1;
}

function accessHeaders() {
  if (!accessId || !accessSecret) return {};
  return {
    "CF-Access-Client-Id": accessId,
    "CF-Access-Client-Secret": accessSecret,
  };
}

/**
 * Attach the Access service token to the base origin ONLY.
 *
 * `context.setExtraHTTPHeaders()` is global: it would send the token to
 * `accounts.google.com` on the sign-in redirect and to every third-party
 * subresource. The repository already documents that leak (F6) in
 * `scripts/agent-qa/access-inject.mjs` and bans the mechanism. Scoping with
 * `context.route` keeps the token on the deployment's own origin.
 */
async function scopeAccessToBase(context) {
  const headers = accessHeaders();
  if (Object.keys(headers).length === 0) return;
  await context.route(`${base}/**`, (route) =>
    route.continue({
      headers: { ...route.request().headers(), ...headers },
    }),
  );
}

async function main() {
  if (!accessId || !accessSecret) {
    console.error(
      "auth-staging-smoke: Cloudflare Access credentials missing — " +
        "set CF_ACCESS_CLIENT_ID and CF_ACCESS_CLIENT_SECRET (service token).",
    );
    process.exitCode = 2;
    return;
  }

  const browser = await chromium.launch({ headless: true });
  try {
    const context = await browser.newContext({ ignoreHTTPSErrors: false, locale: "en-US" });
    await scopeAccessToBase(context);
    const page = await context.newPage();
    const consoleLines = [];
    page.on("console", (message) => consoleLines.push(message.text()));

    const home = await page.goto(`${base}/`, { waitUntil: "domcontentloaded" });
    if (!home) return fail(`${base}/ produced no response`);
    if (home.status() === 302 || home.status() === 403) {
      return fail(
        `${base}/ answered ${home.status()} — Cloudflare Access rejected the service token`,
      );
    }
    if (home.status() !== 200) return fail(`${base}/ answered ${home.status()}`);

    const entry = page.getByRole("button", { name: /Continue with Google/i });
    await entry.waitFor({ state: "visible", timeout: 20000 }).catch(() => null);
    if ((await entry.count()) === 0) {
      return fail("the sign-in entry did not render — the beta surface or auth config is wrong");
    }
    await entry.click();

    await page.waitForURL(/^https:\/\/accounts\.google\.com\//, { timeout: 25000 }).catch(() => null);
    if (!page.url().startsWith("https://accounts.google.com/")) {
      const csp = consoleLines.filter((line) => /form-action|Refused to send form data/i.test(line));
      return fail(
        "the browser did not reach accounts.google.com" +
          (csp.length > 0 ? ` — CSP: ${csp[0].slice(0, 160)}` : ""),
      );
    }

    const violations = consoleLines.filter((line) => /form-action|Refused to send form data/i.test(line));
    if (violations.length > 0) return fail("CSP form-action violation on the provider redirect");

    const google = new URL(page.url());
    if (google.searchParams.get("redirect_uri") !== `${base}/auth/callback`) {
      return fail(`redirect_uri is ${google.searchParams.get("redirect_uri")}`);
    }
    if (!google.searchParams.get("state")) return fail("no OAuth state in the provider URL");
    if (!google.searchParams.get("code_challenge")) return fail("no PKCE code_challenge");
    if (google.searchParams.get("code_challenge_method") !== "S256") {
      return fail(`code_challenge_method is ${google.searchParams.get("code_challenge_method")}`);
    }

    const cookie = (await context.cookies()).find((entryCookie) => entryCookie.name === STATE_COOKIE);
    if (!cookie) return fail(`${STATE_COOKIE} was not stored`);
    if (cookie.path !== "/" || cookie.httpOnly !== true || cookie.secure !== true) {
      return fail(`${STATE_COOKIE} attributes are wrong (path=${cookie.path})`);
    }

    console.log(
      `auth-staging-smoke: PASS — ${base} → accounts.google.com ` +
        "(state cookie Path=/ HttpOnly Secure, PKCE S256, no CSP form-action violation)",
    );
  } finally {
    await browser.close().catch(() => {});
  }
}

await main();
