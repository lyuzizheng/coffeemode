/**
 * The session-user shape shared by the proxy, pages, and API routes.
 *
 * Kept free of `server-only`, `next/*`, and any auth library so the proxy
 * bundle can import the mapper without pulling `better-auth` or `pg` into its
 * module graph.
 */
export type SessionUser = {
  id: string;
  email?: string;
  user_metadata?: {
    full_name?: string;
    name?: string;
    user_name?: string;
    preferred_username?: string;
    avatar_url?: string;
    picture?: string;
    /** Provider payloads are `any` at runtime; consumers only read the keys above. */
    [key: string]: unknown;
  };
};

/** Map a Better Auth user row onto the shape the UI and profile code share. */
export function toSessionUser(user: {
  id: string;
  email?: string | null;
  name?: string | null;
  image?: string | null;
}): SessionUser {
  return {
    id: user.id,
    email: user.email ?? undefined,
    user_metadata: {
      ...(user.name ? { full_name: user.name } : {}),
      ...(user.image ? { avatar_url: user.image } : {}),
    },
  };
}
