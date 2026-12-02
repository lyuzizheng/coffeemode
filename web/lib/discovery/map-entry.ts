import "server-only";

/**
 * Shared map-app entry loader (DG124). `/` and `/cafes/[id]` hydrate into the
 * same map app, so the session/profile fetch, IP city detection, the
 * center-resolution chain, and request-time MapKit readiness resolve through
 * ONE loader — a forked copy would let the two entries drift (auth state,
 * onboarding suppression, city scope).
 *
 * The deep-link entry overrides only the center: the cafe's own coordinates
 * are the strongest signal (the map must focus the linked cafe and the
 * nearby query must contain it), ahead of the profile/detected/default
 * chain the home entry uses.
 */
import { cache } from "react";
import { headers } from "next/headers";
import { fetchApiConfig, fetchProfileAndStats } from "@/lib/api-client";
import { profileFromUser } from "@/lib/auth/profiles";
import type { SessionUser } from "@/lib/auth/session-user";
import {
  VERIFIED_USER_HEADER,
  decodeVerifiedUser,
} from "@/lib/auth/verified-user";
import { getCurrentUser } from "@/lib/auth/get-user";
import { canVerifySessions } from "@/lib/auth/env";
import { appConfig } from "@/lib/config";
import { detectIpCity, findCity, type CityInfo, type Coordinates } from "@/lib/cities";
import type { UserProfileDto } from "@/types/profile-dto";

export interface MapEntryProps {
  /** IP-detected launch city (DG128); null → no detection line. */
  detectedCity: CityInfo | null;
  /** Resolved starting center for the nearby query + map camera. */
  initialCenter: Coordinates;
  isAuthenticated: boolean;
  /** profiles.onboarded — authoritative for signed-in users (DG122). */
  serverOnboarded: boolean;
  /** Signed-in profile fields mirrored into localStorage on merge (DG122);
   * `currentCityName` carries the persisted runtime-city display name
   * (BRAWUKA-696). */
  profileSeed?: {
    currentCity: string;
    currentCityName?: string | null;
    lastLocation: Coordinates | null;
  };
  /** Signed-in display-name initial for the map account chip. */
  accountInitial?: string;
  /** DG143 request-time MapKit readiness — gates the Apple search CTA and
   * the creation sheet's provider tabs. */
  mapkitConfigured: boolean;
}

/**
 * Session + profile fetch with graceful degradation: upstream outages degrade
 * to the signed-out/anonymous view instead of a 500.
 * `cache()` dedupes it across the cafe lookup, generateMetadata, and
 * loadMapEntry within one request.
 */
export const loadMapSession = cache(
  async (): Promise<{ user: SessionUser | null; profile: UserProfileDto | null }> => {
    if (!canVerifySessions()) return { user: null, profile: null };
    const requestHeaders = await headers();
    let user = decodeVerifiedUser(requestHeaders.get(VERIFIED_USER_HEADER));
    if (user === undefined) {
      user = await getCurrentUser();
    }
    if (!user) return { user: null, profile: null };
    try {
      const res = await fetchProfileAndStats({ requestHeaders });
      return { user, profile: res.ok ? (res.data?.profile ?? null) : null };
    } catch {
      // Upstream unavailable: treat profile as absent — localStorage carries
      // onboarding state until the next signed-in visit merges it.
      return { user, profile: null };
    }
  },
);

const loadMapkitConfigured = cache(async (): Promise<boolean> => {
  try {
    const res = await fetchApiConfig({ requestHeaders: await headers() });
    return res.ok ? Boolean(res.data?.mapkit_configured) : false;
  } catch {
    return false;
  }
});

/**
 * Resolve the shared map-entry props. `centerOverride` is the deep-link
 * entry's cafe coordinates; omitted on the home entry, where the chain is
 * profile city → last location → detected city → configured default.
 */
export async function loadMapEntry(centerOverride?: Coordinates): Promise<MapEntryProps> {
  // The IP detection is a header read — it never blocks render (DG128).
  const detectedCity = detectIpCity(await headers());
  const [{ user, profile }, mapkitConfigured] = await Promise.all([
    loadMapSession(),
    loadMapkitConfigured(),
  ]);
  const profileCity = profile ? findCity(profile.currentCity) : null;
  const initialCenter =
    centerOverride ??
    profileCity?.center ??
    profile?.lastLocation ??
    detectedCity?.center ??
    appConfig.discovery.defaultCenter;
  const accountInitial = user
    ? (profile?.displayName ?? profileFromUser(user).displayName)[0]?.toUpperCase()
    : undefined;

  return {
    detectedCity,
    initialCenter,
    isAuthenticated: Boolean(user),
    serverOnboarded: profile?.onboarded ?? false,
    profileSeed: profile
      ? {
          currentCity: profile.currentCity,
          currentCityName: profile.currentCityName,
          lastLocation: profile.lastLocation,
        }
      : undefined,
    accountInitial,
    mapkitConfigured,
  };
}
