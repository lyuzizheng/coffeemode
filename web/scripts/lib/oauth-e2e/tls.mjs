/**
 * Local HTTPS front for the OAuth regression suite (BRAWUKA-1117).
 *
 * The production cookie contract is HTTPS-only: Better Auth writes
 * `__Secure-cm_auth.*` (with `Secure`) when `BETTER_AUTH_URL` is `https://`,
 * and Chrome refuses to overwrite a `__Secure-` cookie on a response that
 * omits `Secure`. A plain-http harness therefore cannot prove the sign-out
 * deletion contract — the browser would accept the deletion for a different
 * reason than in production.
 *
 * The Next.js standalone server speaks HTTP only, so this module puts a
 * minimal TLS terminator in front of it. The browser talks to
 * `https://localhost:<port>`; the proxy forwards to the loopback listener and
 * sets `x-forwarded-proto: https` (the header Traefik would set on a real
 * edge), so the app builds the same origin it sees in production.
 *
 * The certificate is self-signed and generated on first use with the
 * system `openssl`. Playwright contexts in the suite pass
 * `ignoreHTTPSErrors: true`; nothing here is used outside the test harness.
 */
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync } from "node:fs";
import { createServer } from "node:https";
import { request as httpRequest } from "node:http";
import { join } from "node:path";

const CERT_DAYS = "2";

/**
 * Generate (or reuse) a self-signed certificate for `localhost` + `127.0.0.1`.
 *
 * @param {string} dir directory that holds `key.pem` / `cert.pem`
 * @returns {{ key: Buffer, cert: Buffer }}
 */
export function ensureSelfSignedCertificate(dir) {
  const keyPath = join(dir, "key.pem");
  const certPath = join(dir, "cert.pem");
  if (!existsSync(keyPath) || !existsSync(certPath)) {
    mkdirSync(dir, { recursive: true });
    try {
      execFileSync(
        "openssl",
        [
          "req",
          "-x509",
          "-newkey",
          "rsa:2048",
          "-nodes",
          "-keyout",
          keyPath,
          "-out",
          certPath,
          "-days",
          CERT_DAYS,
          "-subj",
          "/CN=localhost",
          "-addext",
          "subjectAltName=DNS:localhost,IP:127.0.0.1",
        ],
        { stdio: "ignore" },
      );
    } catch (error) {
      throw new Error(
        "The OAuth regression suite needs `openssl` to mint a local HTTPS certificate " +
          `(self-signed, ${CERT_DAYS} days, never leaves web/.e2e-artifacts/): ${error.message}`,
      );
    }
  }
  return { key: readFileSync(keyPath), cert: readFileSync(certPath) };
}

/**
 * Start the TLS terminator in front of a loopback HTTP server.
 *
 * @param {{ targetPort: number, port: number, certificate: { key: Buffer, cert: Buffer } }} options
 * @returns {Promise<import("node:https").Server>}
 */
export async function startHttpsProxy({ targetPort, port, certificate, writeProto = "https" }) {
  const server = createServer({ key: certificate.key, cert: certificate.cert }, (req, res) => {
    // Writes (the server-action POSTs that clear cookies) must announce https
    // so Next emits `Secure` on `__Secure-` cookies. Reads must NOT: the
    // standalone server resolves its own `/beta` rewrite against
    // `http://<listener>`, and an https announcement makes that in-process
    // rewrite look like an external TLS fetch (EPROTO). Page reads never set
    // cookies through Next, so nothing is lost.
    //
    // `writeProto: "http"` reproduces the staging tunnel hop (ADR-0009): the
    // browser origin is https but `X-Forwarded-Proto` is http, so the callback
    // origin must come from the validated `Origin` header (BRAWUKA-1113).
    const isWrite = req.method !== "GET" && req.method !== "HEAD";
    const forwarded = isWrite ? { "x-forwarded-proto": writeProto } : {};
    const upstream = httpRequest(
      {
        host: "127.0.0.1",
        port: targetPort,
        method: req.method,
        path: req.url,
        headers: {
          ...req.headers,
          ...forwarded,
          // Keep the public Host: Next validates a server action's `Origin`
          // against it, so the internal listener address would abort the
          // action as cross-origin.
          host: req.headers.host ?? `localhost:${port}`,
        },
      },
      (upstreamResponse) => {
        res.writeHead(upstreamResponse.statusCode ?? 502, upstreamResponse.headers);
        upstreamResponse.pipe(res);
      },
    );
    upstream.on("error", (error) => {
      if (!res.headersSent) res.writeHead(502, { "content-type": "text/plain" });
      res.end(`https proxy error: ${error.message}`);
    });
    req.pipe(upstream);
  });

  await new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(port, "127.0.0.1", resolve);
  });
  return server;
}
