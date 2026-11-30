/**
 * Standalone Better Auth service configuration (BRAWUKA-1082, ADR-0011).
 *
 * One process per environment. It owns the `auth_*` tables and the Google
 * OAuth round-trip; the web passthrough route forwards `/api/auth/*` to it on
 * the SAME public origin, so cookies stay host-only and OAuth callback URLs do
 * not change. The service is reachable on the internal Docker network only.
 *
 * Identity rules are enforced here, before any auth row is written:
 *   - only an invited `beta_allowlist` address may create/link/sign in;
 *   - a revoked address cannot create a new session (next request fails);
 *   - a login without a profile row is compensated (session deleted).
 */

import { createHash } from "node:crypto";
import { Pool } from "pg";
import { betterAuth } from "better-auth";
import { APIError } from "better-auth/api";

const COOKIE_PREFIX = "cm_auth";
const DEFAULT_SERVICE_ACCOUNT_ID = "00000000-0000-4000-a000-000000000001";
const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const SESSION_EXPIRES_IN = 60 * 60 * 24 * 7;
const SESSION_UPDATE_AGE = 60 * 60 * 24;
// `.supabase.co` / `.supabase.in` keep pre-cutover avatars that still live in
// hosted storage; Google is the only provider that writes new images.
const AVATAR_SUFFIXES = [
  ".googleusercontent.com",
  ".supabase.co",
  ".supabase.in",
  ".apple.com",
  ".icloud.com",
  ".cdn-apple.com",
];

function positiveInt(raw, fallback) {
  const parsed = Number.parseInt(raw ?? "", 10);
  return Number.isFinite(parsed) && parsed > 0 ? parsed : fallback;
}

function nonEmpty(raw) {
  const value = raw?.trim();
  return value ? value : undefined;
}

/** Obvious template values must not boot a real environment. */
function isPlaceholder(value) {
  return /^(change[_-]?me|replace[_-]?me|your[-_ ]|placeholder|example)/i.test(value.trim());
}

function serviceAccountId(raw) {
  const value = nonEmpty(raw);
  return value && UUID_RE.test(value) ? value : DEFAULT_SERVICE_ACCOUNT_ID;
}

function log(line) {
  process.stdout.write(`${JSON.stringify(line)}\n`);
}

function hashEmail(email) {
  return createHash("sha256").update(email.trim().toLowerCase()).digest("hex").slice(0, 16);
}

/** Normalize one origin entry; a bare host gets https unless it is loopback. */
function normalizeOrigin(raw) {
  if (!raw) return null;
  try {
    if (raw.includes("://")) return new URL(raw).origin;
    const host = raw.replace(/^\/+/, "");
    const scheme = /^(localhost|127\.0\.0\.1|\[::1\])(:\d+)?$/i.test(host) ? "http" : "https";
    return new URL(`${scheme}://${host}`).origin;
  } catch {
    return null;
  }
}

/**
 * Read and validate the service environment.
 * Throws with variable NAMES only, never values.
 */
export function readConfig(env = process.env) {
  const baseURL = normalizeOrigin(nonEmpty(env.BETTER_AUTH_URL));
  const secret = nonEmpty(env.BETTER_AUTH_SECRET);
  const databaseUrl = nonEmpty(env.DATABASE_URL);
  const googleClientId = nonEmpty(env.GOOGLE_CLIENT_ID);
  const googleClientSecret = nonEmpty(env.GOOGLE_CLIENT_SECRET);

  const missing = [];
  if (!baseURL) missing.push("BETTER_AUTH_URL");
  if (!secret || secret.length < 32 || isPlaceholder(secret)) {
    missing.push("BETTER_AUTH_SECRET (32+ chars, not a placeholder)");
  }
  if (!databaseUrl) missing.push("DATABASE_URL");
  if (!googleClientId) missing.push("GOOGLE_CLIENT_ID");
  if (!googleClientSecret || isPlaceholder(googleClientSecret)) {
    missing.push("GOOGLE_CLIENT_SECRET (not a placeholder)");
  }
  if (missing.length > 0) {
    throw new Error(`auth service is not configured; missing: ${missing.join(", ")}`);
  }

  const trustedOrigins = new Set([baseURL]);
  for (const entry of (nonEmpty(env.BETTER_AUTH_TRUSTED_ORIGINS) ?? "").split(",")) {
    const origin = normalizeOrigin(entry.trim());
    if (origin) trustedOrigins.add(origin);
  }

  return {
    baseURL,
    secret,
    databaseUrl,
    googleClientId,
    googleClientSecret,
    trustedOrigins: [...trustedOrigins],
    secureCookies: baseURL.startsWith("https://"),
    port: positiveInt(env.PORT, 3001),
    host: nonEmpty(env.HOST) ?? "0.0.0.0",
    displayNameMax: positiveInt(env.PROFILE_DISPLAY_NAME_MAX, 24),
    serviceAccountId: serviceAccountId(env.SERVICE_ACCOUNT_ID),
  };
}

/**
 * True while an existing profile has no matching auth row. That is the
 * pre-cutover state: Supabase profiles exist, the identity backfill has not
 * run, and a first sign-in would mint a new UUID and break ownership. The
 * service-account row is the only legitimate mismatch.
 */
export async function identityBackfillPending(pool, serviceAccount) {
  const { rows } = await pool.query(
    `select 1
       from profiles p
      where p.id <> $1
        and not exists (select 1 from auth_user u where u.id = p.id)
      limit 1`,
    [serviceAccount],
  );
  return rows.length > 0;
}

export function sanitizeAvatar(raw) {
  if (typeof raw !== "string") return null;
  const value = raw.trim();
  if (!value || value.length > 2048) return null;
  let url;
  try {
    url = new URL(value);
  } catch {
    return null;
  }
  if (url.protocol !== "https:") return null;
  const host = url.hostname.toLowerCase();
  return AVATAR_SUFFIXES.some((suffix) => host.length > suffix.length && host.endsWith(suffix))
    ? value
    : null;
}

export function profileFields(user, max) {
  const name = typeof user.name === "string" ? user.name.trim() : "";
  const fallback = typeof user.email === "string" ? user.email.split("@")[0] : "A nomad";
  const displayName = (name || fallback).slice(0, max);
  return { displayName: displayName || "A nomad", avatarUrl: sanitizeAvatar(user.image) };
}

export async function betaDecision(pool, email) {
  const normalized = typeof email === "string" ? email.trim().toLowerCase() : "";
  if (!normalized) return { allowed: false, reason: "no_email" };
  const { rows } = await pool.query(
    "select 1 as live from beta_allowlist where email = $1 and revoked_at is null",
    [normalized],
  );
  return rows.length > 0
    ? { allowed: true }
    : { allowed: false, reason: "not_allowlisted" };
}

/**
 * Build the auth service. Exported for tests; `server.mjs` calls it once.
 */
export function createAuthService(env = process.env) {
  const config = readConfig(env);
  const pool = new Pool({
    connectionString: config.databaseUrl,
    max: positiveInt(env.AUTH_POOL_MAX, 10),
    idleTimeoutMillis: 30_000,
    connectionTimeoutMillis: 5_000,
  });
  pool.on("error", (error) => log({ type: "auth.pool_error", message: error.message }));

  const auth = betterAuth({
    appName: "Coffee Mode",
    baseURL: config.baseURL,
    basePath: "/api/auth",
    secret: config.secret,
    database: pool,
    trustedOrigins: config.trustedOrigins,
    telemetry: { enabled: false },
    emailAndPassword: { enabled: false },
    socialProviders: {
      google: {
        clientId: config.googleClientId,
        clientSecret: config.googleClientSecret,
        // Preserves the Google console registration and existing links.
        redirectURI: `${config.baseURL}/auth/callback`,
        prompt: "select_account",
      },
    },
    user: {
      modelName: "auth_user",
      fields: {
        emailVerified: "email_verified",
        createdAt: "created_at",
        updatedAt: "updated_at",
      },
      validateUserInfo: async ({ user, source }) => {
        if (source.method !== "oauth" || source.oauth?.providerId !== "google") {
          return { error: "provider_not_allowed" };
        }
        if (await identityBackfillPending(pool, config.serviceAccountId)) {
          log({ type: "auth.backfill_pending", route: `auth ${source.action}` });
          return { error: "identity_backfill_pending" };
        }
        const decision = await betaDecision(pool, user.email);
        if (decision.allowed) return;
        log({
          type: "beta.denied",
          route: `auth ${source.action}`,
          reason: decision.reason,
          email_hash: typeof user.email === "string" ? hashEmail(user.email) : null,
        });
        return { error: "beta_not_allowed" };
      },
    },
    session: {
      modelName: "auth_session",
      expiresIn: SESSION_EXPIRES_IN,
      updateAge: SESSION_UPDATE_AGE,
      cookieCache: { enabled: false },
      fields: {
        expiresAt: "expires_at",
        createdAt: "created_at",
        updatedAt: "updated_at",
        ipAddress: "ip_address",
        userAgent: "user_agent",
        userId: "user_id",
      },
    },
    account: {
      modelName: "auth_account",
      fields: {
        accountId: "account_id",
        providerId: "provider_id",
        userId: "user_id",
        accessToken: "access_token",
        refreshToken: "refresh_token",
        idToken: "id_token",
        accessTokenExpiresAt: "access_token_expires_at",
        refreshTokenExpiresAt: "refresh_token_expires_at",
        createdAt: "created_at",
        updatedAt: "updated_at",
      },
      accountLinking: {
        enabled: true,
        trustedProviders: ["google"],
        allowDifferentEmails: false,
      },
    },
    verification: {
      modelName: "auth_verification",
      fields: {
        expiresAt: "expires_at",
        createdAt: "created_at",
        updatedAt: "updated_at",
      },
    },
    advanced: {
      database: { generateId: "uuid", validateSchema: true },
      cookiePrefix: COOKIE_PREFIX,
      useSecureCookies: config.secureCookies,
      ipAddress: { ipAddressHeaders: ["cf-connecting-ip"] },
    },
    databaseHooks: {
      session: {
        create: {
          before: async (session) => {
            if (await identityBackfillPending(pool, config.serviceAccountId)) {
              log({ type: "auth.backfill_pending", route: "auth session.create" });
              throw new APIError("FORBIDDEN", {
                code: "identity_backfill_pending",
                message: "identity_backfill_pending",
              });
            }
            const { rows } = await pool.query("select email from auth_user where id = $1", [
              session.userId,
            ]);
            const email = rows[0]?.email;
            const decision = await betaDecision(pool, email);
            if (!decision.allowed) {
              log({
                type: "beta.denied",
                route: "auth session.create",
                reason: decision.reason,
                email_hash: email ? hashEmail(email) : null,
              });
              throw new APIError("FORBIDDEN", {
                code: "beta_not_allowed",
                message: "beta_not_allowed",
              });
            }
          },
          after: async (session) => {
            const { rows } = await pool.query(
              "select id, email, name, image from auth_user where id = $1",
              [session.userId],
            );
            const user = rows[0];
            if (!user) {
              await pool.query("delete from auth_session where id = $1", [session.id]).catch(() => {});
              throw new APIError("INTERNAL_SERVER_ERROR", {
                code: "user_missing",
                message: "user_missing",
              });
            }
            const fields = profileFields(user, config.displayNameMax);
            try {
              await pool.query(
                `insert into profiles (id, display_name, avatar_url, last_seen_at)
                 values ($1, $2, $3, now())
                 on conflict (id) do update set last_seen_at = now()`,
                [user.id, fields.displayName, fields.avatarUrl],
              );
            } catch (error) {
              await pool.query("delete from auth_session where id = $1", [session.id]).catch(() => {});
              log({ type: "auth.profile_failed", user_id: user.id, message: error.message });
              throw new APIError("INTERNAL_SERVER_ERROR", {
                code: "profile_failed",
                message: "profile_failed",
              });
            }
            log({ type: "auth.login", user_id: user.id });
          },
        },
      },
    },
    onAPIError: {
      errorURL: `${config.baseURL}/auth/error`,
      onError: (error) =>
        log({ type: "auth.error", message: error instanceof Error ? error.message : String(error) }),
    },
  });

  return {
    config,
    pool,
    auth,
    async close() {
      await pool.end();
    },
  };
}
