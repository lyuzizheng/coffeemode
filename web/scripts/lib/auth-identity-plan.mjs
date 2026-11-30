/**
 * Pure planner for the Supabase → Better Auth identity backfill (BRAWUKA-1082).
 *
 * The planner never touches a database: it takes a normalized Supabase export
 * and the existing auth/profile state and returns the exact rows a cutover
 * would insert, plus every reason it refuses to proceed. Dry-run and repeat
 * drills therefore exercise the same code an apply runs.
 *
 * Identity contract:
 *   - `auth_user.id` is the Supabase user id verbatim. `profiles.id` and every
 *     ownership column already carry that UUID, so nothing is re-keyed.
 *   - `auth_account` keys a provider identity by `(provider_id, account_id)`,
 *     where `account_id` is the provider's stable subject (`provider_id` in
 *     Supabase's export, or `identity_data.sub`).
 *   - Emails are compared lowercased. A duplicate email, a duplicate provider
 *     subject, or an account already attached to another user is a conflict.
 *     The planner NEVER merges accounts by email.
 */

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const EMAIL_RE = /^[^@\s]+@[^@\s]+\.[^@\s]+$/;
const MAX_NAME_CHARS = 256;
const MAX_AVATAR_URL_CHARS = 2048;
const AVATAR_SUFFIXES = [
  ".googleusercontent.com",
  ".supabase.co",
  ".supabase.in",
  ".apple.com",
  ".icloud.com",
  ".cdn-apple.com",
];

/** @typedef {{id: string, email: string, name: string, emailVerified: boolean, image: string | null, createdAt: string, updatedAt: string}} PlannedUser */
/** @typedef {{id: string, userId: string, providerId: string, accountId: string, createdAt: string, updatedAt: string}} PlannedAccount */
/** @typedef {{kind: string, subject: string}} Conflict */

function nonEmpty(value) {
  return typeof value === "string" && value.trim() !== "" ? value.trim() : null;
}

function normalizeEmail(raw) {
  const email = nonEmpty(raw)?.toLowerCase();
  return email && EMAIL_RE.test(email) ? email : null;
}

function isValidUuid(value) {
  return typeof value === "string" && UUID_RE.test(value);
}

function isoDate(raw, fallback) {
  if (typeof raw === "string") {
    const date = new Date(raw);
    if (!Number.isNaN(date.getTime())) return date.toISOString();
  }
  return fallback;
}

function metadataOf(value) {
  if (typeof value === "object" && value !== null && !Array.isArray(value)) return value;
  if (typeof value === "string") {
    try {
      const parsed = JSON.parse(value);
      if (typeof parsed === "object" && parsed !== null && !Array.isArray(parsed)) return parsed;
    } catch {
      // Benign: malformed provider metadata becomes empty metadata.
    }
  }
  return {};
}

function displayName(meta, email) {
  for (const key of ["full_name", "name", "user_name", "preferred_username"]) {
    const value = nonEmpty(meta[key]);
    if (value) return value.slice(0, MAX_NAME_CHARS);
  }
  const local = email?.split("@")[0];
  return local ? local.slice(0, MAX_NAME_CHARS) : "Coffee Mode user";
}

function avatarUrl(meta) {
  const raw = nonEmpty(meta.avatar_url) ?? nonEmpty(meta.picture);
  if (!raw || raw.length > MAX_AVATAR_URL_CHARS) return null;
  let url;
  try {
    url = new URL(raw);
  } catch {
    return null;
  }
  if (url.protocol !== "https:") return null;
  const host = url.hostname.toLowerCase();
  const allowed =
    host === "googleusercontent.com" ||
    AVATAR_SUFFIXES.some((suffix) => host.length > suffix.length && host.endsWith(suffix));
  return allowed ? raw : null;
}

function hashSubject(value) {
  // Stable non-reversible label for conflict reports: enough to correlate
  // two lines of one drill, never enough to read an address.
  let hash = 2166136261;
  for (let i = 0; i < value.length; i += 1) {
    hash ^= value.charCodeAt(i);
    hash = Math.imul(hash, 16777619);
  }
  return (hash >>> 0).toString(16).padStart(8, "0");
}

/** Flatten top-level and nested identity arrays into one list. */
export function normalizeExport(input) {
  const users = Array.isArray(input?.users) ? input.users : [];
  const topLevel = Array.isArray(input?.identities) ? input.identities : [];
  const identities = [...topLevel];
  for (const user of users) {
    if (Array.isArray(user?.identities)) {
      for (const identity of user.identities) {
        identities.push({ ...identity, user_id: identity.user_id ?? user.id });
      }
    }
  }
  return { users, identities };
}

function buildExistingIndex(existing = {}) {
  return {
    users: new Map((existing.users ?? []).map((row) => [row.id, row.email.toLowerCase()])),
    emails: new Map((existing.users ?? []).map((row) => [row.email.toLowerCase(), row.id])),
    accounts: new Map(
      (existing.accounts ?? []).map((row) => [
        `${row.providerId}\u0000${row.accountId}`,
        row.userId,
      ]),
    ),
    profileIds: new Set((existing.profiles ?? []).map((row) => row.id)),
  };
}

/** UUID-valid users plus the anonymous subset; malformed ids are conflicts. */
function collectUsers(users, conflicts) {
  const known = new Set();
  const anonymous = new Set();
  for (const user of users) {
    if (!isValidUuid(user?.id)) {
      conflicts.push({ kind: "invalid_user_id", subject: hashSubject(String(user?.id ?? "null")) });
      continue;
    }
    known.add(user.id);
    if (user.is_anonymous === true) anonymous.add(user.id);
  }
  return { known, anonymous };
}

function groupIdentities(identities, knownUserIds, conflicts) {
  const byUser = new Map();
  for (const identity of identities) {
    const userId = identity?.user_id ?? identity?.userId;
    if (!isValidUuid(userId)) {
      conflicts.push({
        kind: "invalid_identity_user",
        subject: hashSubject(String(userId ?? "null")),
      });
      continue;
    }
    if (!knownUserIds.has(userId)) {
      conflicts.push({ kind: "identity_user_missing", subject: hashSubject(userId) });
      continue;
    }
    const list = byUser.get(userId) ?? [];
    list.push(identity);
    byUser.set(userId, list);
  }
  return byUser;
}

function planAccounts(userId, identities, createdAt, index, state) {
  for (const identity of identities) {
    const providerId = nonEmpty(identity.provider)?.toLowerCase();
    const identityData = metadataOf(identity.identity_data);
    const accountId = nonEmpty(identity.provider_id) ?? nonEmpty(identityData.sub) ?? null;
    if (!providerId || !accountId) {
      state.conflicts.push({ kind: "incomplete_identity", subject: hashSubject(userId) });
      continue;
    }
    const key = `${providerId}\u0000${accountId}`;
    const seenFor = state.seenSubjects.get(key);
    if (seenFor && seenFor !== userId) {
      state.conflicts.push({
        kind: "duplicate_provider_subject",
        subject: hashSubject(key),
      });
      continue;
    }
    state.seenSubjects.set(key, userId);
    const boundUser = index.accounts.get(key);
    if (boundUser && boundUser !== userId) {
      state.conflicts.push({
        kind: "provider_subject_bound_to_other_user",
        subject: hashSubject(key),
      });
      continue;
    }
    if (boundUser === userId) continue;
    state.accounts.push({
      id: isValidUuid(identity.id) ? identity.id : globalThis.crypto.randomUUID(),
      userId,
      providerId,
      accountId,
      createdAt: isoDate(identity.created_at, createdAt),
      updatedAt: isoDate(identity.updated_at, createdAt),
    });
  }
}

/**
 * Decide one user's rows. Returns false when the row is skipped without a
 * conflict (anonymous or invitee-only).
 */
function planUser(user, index, state) {
  const id = user.id;
  if (state.anonymous.has(id)) return false;

  const email = normalizeEmail(user.email);
  if (!email) {
    state.conflicts.push({ kind: "missing_email", subject: hashSubject(id) });
    return false;
  }
  if (state.seenEmails.has(email)) {
    state.conflicts.push({ kind: "duplicate_email", subject: hashSubject(email) });
    return false;
  }
  state.seenEmails.set(email, id);
  const boundId = index.emails.get(email);
  if (boundId && boundId !== id) {
    state.conflicts.push({ kind: "email_bound_to_other_user", subject: hashSubject(email) });
    return false;
  }

  const identities = state.identitiesByUser.get(id) ?? [];
  const hasProfile = index.profileIds.has(id);
  if (identities.length === 0 && !hasProfile) {
    // Pre-provisioned invitee with no provider identity and no domain
    // history: keep the address in `beta_allowlist`; the first sign-in
    // creates clean auth + profile rows.
    state.inviteeOnly += 1;
    return false;
  }

  const alreadyUser = index.users.has(id);
  if (alreadyUser && index.users.get(id) !== email) {
    state.conflicts.push({ kind: "user_id_email_mismatch", subject: hashSubject(id) });
    return false;
  }
  if (alreadyUser) state.alreadyMigrated += 1;
  if (hasProfile) state.withProfile += 1;
  else state.withoutProfile += 1;

  const meta = metadataOf(user.raw_user_meta_data ?? user.user_metadata);
  const createdAt = isoDate(user.created_at, new Date(0).toISOString());
  const updatedAt = isoDate(user.updated_at ?? user.created_at, createdAt);
  if (!alreadyUser) {
    state.users.push({
      id,
      email,
      name: displayName(meta, email),
      emailVerified: Boolean(
        user.email_confirmed_at ?? user.confirmed_at ?? user.email_verified,
      ),
      image: avatarUrl(meta),
      createdAt,
      updatedAt,
    });
  }
  planAccounts(id, identities, createdAt, index, state);
  return true;
}

/**
 * Decide what to migrate.
 *
 * @param {unknown} input Supabase export
 * @param {{users?: Array<{id: string, email: string}>, accounts?: Array<{providerId: string, accountId: string, userId: string}>, profiles?: Array<{id: string}>}} existing
 * @returns {{users: PlannedUser[], accounts: PlannedAccount[], skipped: {inviteeOnly: number, anonymous: number, totalUsers: number, totalIdentities: number}, conflicts: Conflict[], stats: {withProfile: number, withoutProfile: number, alreadyMigrated: number, totalAccounts: number}}}
 */
export function planIdentityMigration(input, existing = {}) {
  const { users, identities } = normalizeExport(input);
  const index = buildExistingIndex(existing);
  const conflicts = [];
  const { known, anonymous } = collectUsers(users, conflicts);
  const state = {
    conflicts,
    anonymous,
    identitiesByUser: groupIdentities(identities, known, conflicts),
    seenEmails: new Map(),
    seenSubjects: new Map(),
    inviteeOnly: 0,
    alreadyMigrated: 0,
    withProfile: 0,
    withoutProfile: 0,
    users: [],
    accounts: [],
  };

  for (const user of users) {
    if (isValidUuid(user?.id)) planUser(user, index, state);
  }

  const skipped = {
    inviteeOnly: state.inviteeOnly,
    anonymous: anonymous.size,
    totalUsers: users.length,
    totalIdentities: identities.length,
  };
  if (conflicts.length > 0) {
    return {
      users: [],
      accounts: [],
      skipped,
      conflicts,
      stats: { withProfile: 0, withoutProfile: 0, alreadyMigrated: 0, totalAccounts: 0 },
    };
  }
  return {
    users: state.users,
    accounts: state.accounts,
    skipped,
    conflicts,
    stats: {
      withProfile: state.withProfile,
      withoutProfile: state.withoutProfile,
      alreadyMigrated: state.alreadyMigrated,
      totalAccounts: state.accounts.length,
    },
  };
}
