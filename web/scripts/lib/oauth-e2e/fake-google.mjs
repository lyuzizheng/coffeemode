/**
 * Fake Google OAuth endpoints for the browser-level auth suite (BRAWUKA-1117).
 *
 * The suite must complete a real OAuth round-trip — the state/PKCE cookie, the
 * token exchange, the account link, the session cookie, the profile row — but
 * it must never talk to Google. Two boundaries are replaced:
 *
 *   1. the browser's navigation to `accounts.google.com` (Playwright route in
 *      `auth-oauth-e2e.mjs`), and
 *   2. the auth service's server-side token exchange, which the harness
 *      redirects here through `google-fetch-shim.mjs`.
 *
 * The identity under test travels inside the authorization `code` the suite
 * mints, so the token endpoint is stateless: one server, any number of
 * sign-ins, no shared mutable fixture.
 *
 * The `id_token` is a real JWT shape with an unsigned signature: Better Auth's
 * Google provider decodes the claims (`sub`, `email`, `name`, `picture`) and
 * does not verify the signature for the user-info step. Nothing here is
 * reachable outside the loopback interface.
 */
import { createServer } from "node:http";
import { createServer as createHttpsServer } from "node:https";

/** Prefix that marks a code as minted by this harness. */
export const FAKE_CODE_PREFIX = "e2e-google:";

/** Encode one synthetic identity as an authorization code. */
export function fakeAuthorizationCode({ email, name, sub, picture }) {
  const payload = Buffer.from(JSON.stringify({ email, name, sub, picture })).toString("base64url");
  return `${FAKE_CODE_PREFIX}${payload}`;
}

function decodeCode(code) {
  if (typeof code !== "string" || !code.startsWith(FAKE_CODE_PREFIX)) return null;
  try {
    const payload = JSON.parse(
      Buffer.from(code.slice(FAKE_CODE_PREFIX.length), "base64url").toString("utf8"),
    );
    return typeof payload?.email === "string" ? payload : null;
  } catch {
    return null;
  }
}

function base64url(value) {
  return Buffer.from(value).toString("base64url");
}

/** A JWT-shaped id_token carrying the claims Better Auth maps to a user. */
function idToken({ email, name, sub, picture }, clientId) {
  const now = Math.floor(Date.now() / 1000);
  const header = base64url(JSON.stringify({ alg: "RS256", typ: "JWT", kid: "e2e" }));
  const claims = base64url(
    JSON.stringify({
      iss: "https://accounts.google.com",
      aud: clientId,
      sub,
      email,
      email_verified: true,
      name,
      picture,
      iat: now,
      exp: now + 3600,
    }),
  );
  // Better Auth's Google getUserInfo decodes the claims; it never verifies the
  // signature on this path (the JWKS check belongs to the id_token sign-in
  // flow). A marker stands in for the signature.
  return `${header}.${claims}.e2e-unsigned`;
}

function readBody(request) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    request.on("data", (chunk) => chunks.push(chunk));
    request.on("end", () => resolve(Buffer.concat(chunks).toString("utf8")));
    request.on("error", reject);
  });
}

function json(response, status, body) {
  const payload = JSON.stringify(body);
  response.writeHead(status, {
    "content-type": "application/json",
    "cache-control": "no-store",
    "content-length": Buffer.byteLength(payload),
  });
  response.end(payload);
}

/**
 * Start the fake provider on an ephemeral loopback port.
 *
 * @param {{ clientId: string, port: number }} options
 * @returns {Promise<import("node:http").Server>}
 */export async function startFakeGoogle({ clientId, port }) {
  const server = createServer(async (request, response) => {
    const url = new URL(request.url ?? "/", "http://127.0.0.1");

    if (request.method === "POST" && url.pathname === "/token") {
      const form = new URLSearchParams(await readBody(request));
      const identity = decodeCode(form.get("code"));
      if (!identity) {
        json(response, 400, { error: "invalid_grant", error_description: "unknown code" });
        return;
      }
      if (!form.get("code_verifier")) {
        // PKCE is part of the contract under test: a missing verifier must
        // fail the exchange rather than silently succeed.
        json(response, 400, { error: "invalid_request", error_description: "code_verifier missing" });
        return;
      }
      json(response, 200, {
        access_token: `e2e-access-${identity.sub}`,
        refresh_token: `e2e-refresh-${identity.sub}`,
        expires_in: 3600,
        token_type: "Bearer",
        scope: "openid email profile",
        id_token: idToken(identity, clientId),
      });
      return;
    }

    // The auth service only fetches the token endpoint on this flow. Keep the
    // other Google endpoints explicit so a future provider change fails with a
    // clear 404 instead of reaching the real Google.
    if (url.pathname === "/oauth2/v3/certs") {
      json(response, 200, { keys: [] });
      return;
    }
    if (url.pathname === "/userinfo") {
      json(response, 404, { error: "not_used_by_this_provider" });
      return;
    }
    json(response, 404, { error: "not_found" });
  });

  await new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(port, "127.0.0.1", resolve);
  });
  return server;
}

/**
 * The consent page the browser "reaches" (BRAWUKA-1117).
 *
 * Chromium is launched with
 *
 *   --host-resolver-rules=MAP accounts.google.com 127.0.0.1:<this port>
 *
 * so a real navigation to `accounts.google.com` lands here after the form
 * redirect. This is deliberate: Playwright request interception does not see
 * the redirect target of a cross-origin form POST, so a routed stub would make
 * the suite assert on a page the browser never visited. A resolver mapping
 * keeps the navigation real — which is exactly what a CSP `form-action` block
 * prevents — while nothing leaves the machine.
 *
 * @param {{ port: number, certificate: { key: Buffer, cert: Buffer } }} options
 * @returns {Promise<import("node:https").Server>}
 */
export async function startFakeGoogleConsent({ port, certificate }) {
  const server = createHttpsServer({ key: certificate.key, cert: certificate.cert }, (request, response) => {
    const body = `<!doctype html><html><head><title>Sign in - Google Accounts</title></head>` +
      `<body><h1>Choose an account</h1><p>to continue to Coffee Mode</p></body></html>`;
    response.writeHead(200, { "content-type": "text/html", "cache-control": "no-store" });
    response.end(body);
  });
  await new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(port, "127.0.0.1", resolve);
  });
  return server;
}
