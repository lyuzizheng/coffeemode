import "server-only";

import { appConfig } from "@/lib/config";

/**
 * Display projection for a Better Auth user (spec 0001, auth-foundation slice).
 *
 * `profiles.id` is the auth user id. Better Auth keeps the same UUID the
 * Supabase user had (BRAWUKA-1082), so check-ins, cafes, navigations, and
 * history stay attached without a merge. The auth service owns the profile
 * write at sign-in; this module derives the display name and avatar the pages
 * show before (or without) a stored profile row.
 *
 * Provider metadata is untrusted input: `display_name` is truncated to the
 * product cap and `avatar_url` must come from a known IdP/storage CDN host
 * (BRAWUKA-635) — anything else is treated as absent and the UI falls back to
 * the name initial.
 */

export type AuthUserLike = {
  id: string;
  email?: string | null;
  /** Better Auth `user.name` (provider display name). */
  name?: string | null;
  /** Better Auth `user.image` (provider avatar URL). */
  image?: string | null;
  /** Older session fixtures still carry provider metadata under this key. */
  user_metadata?: {
    full_name?: string;
    name?: string;
    user_name?: string;
    preferred_username?: string;
    avatar_url?: string;
    picture?: string;
  };
};

type ProfileInput = {
  id: string;
  displayName: string;
  avatarUrl: string | null;
};

/**
 * Exact hosts accepted for OAuth-provided avatar URLs, plus suffix rules for
 * provider CDNs that serve from per-project/per-user subdomains (Google
 * user-content, Supabase storage). Apple ships no avatar via Sign in with
 * Apple, but its CDN hosts are admitted for the same provider-metadata path.
 */
const AVATAR_EXACT_HOSTS: Record<string, true> = {
  "googleusercontent.com": true,
  "apple.com": true,
  "icloud.com": true,
};

const AVATAR_HOST_SUFFIXES = [
  ".googleusercontent.com",
  ".supabase.co",
  ".supabase.in",
  ".apple.com",
  ".icloud.com",
  ".cdn-apple.com",
];

/** Upper bound for a stored avatar URL — `profiles.avatar_url` is `text`. */
const AVATAR_URL_MAX_CHARS = 2048;

/**
 * Returns the avatar URL when it is an `https:` URL on a known IdP/storage
 * CDN host, else `null` (reject — never re-host remote bytes at login time).
 * Suffix matching requires a `.` boundary so `googleusercontent.com.evil.com`
 * never matches.
 */
export function sanitizeAvatarUrl(raw: string | null | undefined): string | null {
  if (typeof raw !== "string") return null;
  const trimmed = raw.trim();
  if (trimmed.length === 0 || trimmed.length > AVATAR_URL_MAX_CHARS) return null;
  let url: URL;
  try {
    url = new URL(trimmed);
  } catch {
    // Benign: relative paths and malformed strings are not remote avatars.
    return null;
  }
  if (url.protocol !== "https:") return null;
  const hostname = url.hostname.toLowerCase();
  if (AVATAR_EXACT_HOSTS[hostname]) return trimmed;
  if (
    AVATAR_HOST_SUFFIXES.some(
      (suffix) => hostname.length > suffix.length && hostname.endsWith(suffix),
    )
  ) {
    return trimmed;
  }
  return null;
}

/** Derive the profile fields we store from an auth user record. */
export function profileFromUser(user: AuthUserLike): ProfileInput {
  const meta = user.user_metadata ?? {};
  // First non-empty provider name candidate, truncated to the product
  // display-name cap (`profile.displayNameMaxChars`, the same bound PATCH
  // validation enforces). Non-string metadata values are skipped — provider
  // payloads are `any` at runtime regardless of the typed contract above.
  const max = appConfig.profile.displayNameMaxChars;
  let displayName = "A nomad";
  for (const candidate of [
    meta.full_name,
    meta.name,
    user.name,
    meta.user_name,
    meta.preferred_username,
    user.email?.split("@")[0],
  ]) {
    if (typeof candidate !== "string") continue;
    const trimmed = candidate.trim();
    if (trimmed.length === 0) continue;
    displayName = trimmed.length > max ? trimmed.slice(0, max) : trimmed;
    break;
  }

  return {
    id: user.id,
    displayName,
    avatarUrl: sanitizeAvatarUrl(user.image ?? meta.avatar_url ?? meta.picture ?? null),
  };
}
