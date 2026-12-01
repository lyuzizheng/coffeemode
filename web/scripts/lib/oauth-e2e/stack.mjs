/**
 * Process stack for the browser-level OAuth regression suite (BRAWUKA-1117).
 *
 * Four moving parts, all on loopback:
 *
 *   browser ──https──▶ TLS proxy ──http──▶ Next standalone (web)
 *                                            │  /auth/sign-in, /auth/callback,
 *                                            │  /api/auth/* passthrough
 *                                            ▼
 *                                         auth service ──fetch──▶ fake Google
 *
 * The TLS terminator exists because the production cookie contract is
 * HTTPS-only (`__Secure-` names + `Secure`); see `tls.mjs`. The auth service is
 * the real `auth-service/server.mjs` with the same Better Auth configuration
 * that ships, and the only substitution is the provider's token endpoint
 * (`google-fetch-shim.mjs`).
 */
import { spawn } from "node:child_process";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import pg from "pg";
import { getFreePort, spawnStandaloneServer, waitForServer } from "../standalone-server.mjs";
import { ensureSelfSignedCertificate, startHttpsProxy } from "./tls.mjs";
import { startFakeGoogle, startFakeGoogleConsent } from "./fake-google.mjs";

const webRoot = join(dirname(fileURLToPath(import.meta.url)), "..", "..", "..");
const repoRoot = join(webRoot, "..");
const authServiceRoot = join(repoRoot, "auth-service");

/** Loopback-only fake client pair; the auth service never sees a real one. */
export const FAKE_GOOGLE_CLIENT_ID = "e2e-google-client-id.apps.googleusercontent.com";
const FAKE_GOOGLE_CLIENT_SECRET = "e2e-google-client-secret";
const AUTH_SECRET = "coffeemode-oauth-e2e-secret-0123456789abcdef";

async function waitForHttp(url, { attempts = 80, intervalMs = 250 } = {}) {
  for (let attempt = 0; attempt < attempts; attempt += 1) {
    try {
      const response = await fetch(url, { signal: AbortSignal.timeout(1000) });
      if (response.status > 0) return;
    } catch {
      // Not ready yet.
    }
    await new Promise((resolve) => setTimeout(resolve, intervalMs));
  }
  throw new Error(`service did not answer at ${url} within ${(attempts * intervalMs) / 1000}s`);
}

/** Postgres reachability probe; the suite fails closed without a real DB. */
export async function postgresReachable(connectionString) {
  const client = new pg.Client({ connectionString });
  try {
    await client.connect();
    await client.query("select 1");
    return true;
  } catch {
    return false;
  } finally {
    await client.end().catch(() => {});
  }
}

/** Environment for the real auth service, including the Google fetch shim. */
function authServiceEnv({ authPort, base, dbUrl, fakeGooglePort }) {
  const shimUrl = new URL("./google-fetch-shim.mjs", import.meta.url).href;
  return {
    ...process.env,
    NODE_ENV: "production",
    HOST: "127.0.0.1",
    PORT: String(authPort),
    DATABASE_URL: dbUrl,
    BETTER_AUTH_URL: base,
    BETTER_AUTH_SECRET: AUTH_SECRET,
    GOOGLE_CLIENT_ID: FAKE_GOOGLE_CLIENT_ID,
    GOOGLE_CLIENT_SECRET: FAKE_GOOGLE_CLIENT_SECRET,
    // Only the token/JWKS hosts are redirected; see google-fetch-shim.mjs.
    OAUTH_E2E_FAKE_GOOGLE_URL: `http://127.0.0.1:${fakeGooglePort}`,
    NODE_OPTIONS: [process.env.NODE_OPTIONS, `--import=${shimUrl}`].filter(Boolean).join(" "),
  };
}

function logSink(child, onLog) {
  child.stdout.on("data", (chunk) => onLog?.(chunk.toString()));
  child.stderr.on("data", (chunk) => onLog?.(chunk.toString()));
  return child;
}

/** The shipped auth service process (kept restartable for the fallback check). */
function spawnAuthService({ env, onLog }) {
  return logSink(
    spawn(process.execPath, ["server.mjs"], {
      cwd: authServiceRoot,
      stdio: ["ignore", "pipe", "pipe"],
      env,
    }),
    onLog,
  );
}

/** The production standalone build, behind the loopback TLS terminator. */
function spawnWebService({ port, dbUrl, base, authServiceUrl, betaMode, onLog }) {
  return logSink(
    spawnStandaloneServer({
      cwd: webRoot,
      port,
      stdio: ["ignore", "pipe", "pipe"],
      env: {
        DATABASE_URL: dbUrl,
        AUTH_SERVICE_URL: authServiceUrl,
        BETTER_AUTH_URL: base,
        NEXT_PUBLIC_SITE_URL: base,
        BETA_MODE: betaMode,
      },
    }),
    onLog,
  );
}

async function killChild(child) {
  if (!child || child.exitCode !== null) return;
  const exited = new Promise((resolve) => child.once("exit", resolve));
  child.kill("SIGTERM");
  await Promise.race([exited, new Promise((resolve) => setTimeout(resolve, 3000))]);
  if (child.exitCode === null) child.kill("SIGKILL");
}

/**
 * Owns the process handles so the suite can stop/restart the auth service
 * without rebuilding the rest of the stack.
 */
function createLifecycle({ authEnv, authPort, initialAuth, web, proxy, fakeGoogle, consent, onLog }) {
  let auth = initialAuth;
  return {
    async stop() {
      await new Promise((resolve) => proxy.close(() => resolve()));
      fakeGoogle.close();
      consent.close();
      await Promise.all([killChild(web), killChild(auth)]);
    },
    /** Stop the auth service so the suite can prove the sign-out fallback. */
    async stopAuth() {
      await killChild(auth);
    },
    /** Bring the auth service back after a fallback leg. */
    async startAuth() {
      if (auth.exitCode === null) return;
      auth = spawnAuthService({ env: authEnv, onLog });
      await waitForHttp(`http://127.0.0.1:${authPort}/health`);
    },
  };
}

/**
 * Start the whole stack.
 *
 * @param {object} options
 * @param {string} options.dbUrl         migrated + seeded E2E database
 * @param {string} options.certDir       where the self-signed pair lives
 * @param {string} options.betaMode      `BETA_MODE` value for the web server
 * @param {(line: string) => void} [options.onAuthLog] service log sink
 */
export async function startOAuthStack({ dbUrl, certDir, betaMode = "1", writeProto = "https", onAuthLog }) {
  const ports = await Promise.all([getFreePort(), getFreePort(), getFreePort(), getFreePort(), getFreePort()]);
  const [webPort, authPort, fakeGooglePort, consentPort, tlsPort] = ports;
  const base = `https://localhost:${tlsPort}`;
  const certificate = ensureSelfSignedCertificate(certDir);
  const fakeGoogle = await startFakeGoogle({ clientId: FAKE_GOOGLE_CLIENT_ID, port: fakeGooglePort });
  const consent = await startFakeGoogleConsent({ port: consentPort, certificate });

  const authEnv = authServiceEnv({ authPort, base, dbUrl, fakeGooglePort });
  const auth = spawnAuthService({ env: authEnv, onLog: onAuthLog });
  const web = spawnWebService({
    port: webPort,
    dbUrl,
    base,
    authServiceUrl: `http://127.0.0.1:${authPort}`,
    betaMode,
    onLog: onAuthLog,
  });
  const proxy = await startHttpsProxy({ targetPort: webPort, port: tlsPort, certificate, writeProto });
  const lifecycle = createLifecycle({
    authEnv,
    authPort,
    initialAuth: auth,
    web,
    proxy,
    fakeGoogle,
    consent,
    onLog: onAuthLog,
  });

  try {
    await waitForHttp(`http://127.0.0.1:${authPort}/health`);
    await waitForServer(`http://127.0.0.1:${webPort}`);
  } catch (error) {
    await lifecycle.stop();
    throw error;
  }

  return {
    base,
    webPort,
    authPort,
    fakeGooglePort,
    // Chromium resolves the provider host to the local consent stub, so the
    // form's redirect lands on a real page instead of the internet.
    browserArgs: [`--host-resolver-rules=MAP accounts.google.com 127.0.0.1:${consentPort}`],
    ...lifecycle,
  };
}

/**
 * Start a web-only stack whose auth service address is closed (BRAWUKA-1117).
 *
 * Sign-out must work while the auth service is unreachable: the action deletes
 * the session row itself and clears the browser cookies. Proving that path is
 * also what makes the `__Secure-` deletion testable — with the service up, its
 * own deletion would mask an app-side attribute bug.
 *
 * @param {{ dbUrl: string, certDir: string, betaMode?: string }} options
 */
export async function startDisconnectedAuthStack({ dbUrl, certDir, betaMode = "1" }) {
  const [webPort, tlsPort] = await Promise.all([getFreePort(), getFreePort()]);
  const base = `https://localhost:${tlsPort}`;
  const certificate = ensureSelfSignedCertificate(certDir);
  const web = spawnWebService({
    port: webPort,
    dbUrl,
    base,
    // `127.0.0.1:1` refuses every connection: the action's fallback owns the
    // whole sign-out.
    authServiceUrl: "http://127.0.0.1:1",
    betaMode,
  });
  const proxy = await startHttpsProxy({ targetPort: webPort, port: tlsPort, certificate });
  try {
    await waitForServer(`http://127.0.0.1:${webPort}`);
  } catch (error) {
    await killChild(web);
    proxy.close();
    throw error;
  }
  return {
    base,
    async stop() {
      await new Promise((resolve) => proxy.close(() => resolve()));
      await killChild(web);
    },
  };
}
