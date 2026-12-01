/**
 * Node preload that points the auth service's Google calls at the fake
 * provider (BRAWUKA-1117).
 *
 * The token exchange runs inside the auth service, not the browser, so
 * Playwright routing cannot see it. The harness starts the auth service with
 *
 *   NODE_OPTIONS=--import=<this file>
 *   OAUTH_E2E_FAKE_GOOGLE_URL=http://127.0.0.1:<port>
 *
 * and this module rewrites only the Google hosts Better Auth calls on the
 * OAuth path. Everything else keeps the real `fetch`, so a host this shim does
 * not know still fails closed against the network instead of being silently
 * redirected.
 *
 * Test-only: it is never imported by application code and never shipped in an
 * image.
 */
const fakeOrigin = process.env.OAUTH_E2E_FAKE_GOOGLE_URL;

/** Google hosts the standalone auth service may call during a sign-in. */
const REDIRECTED_HOSTS = new Set([
  "oauth2.googleapis.com",
  "openidconnect.googleapis.com",
  "www.googleapis.com",
  "accounts.google.com",
]);

if (fakeOrigin) {
  const realFetch = globalThis.fetch;
  globalThis.fetch = function fetchThroughFakeGoogle(input, init) {
    let url;
    try {
      url =
        typeof input === "string"
          ? new URL(input)
          : input instanceof URL
            ? input
            : new URL(input.url);
    } catch {
      return realFetch(input, init);
    }
    if (!REDIRECTED_HOSTS.has(url.hostname)) return realFetch(input, init);
    const mapped = new URL(`${url.pathname}${url.search}`, fakeOrigin);
    return realFetch(mapped, init);
  };
}
