import { findCity } from "@/lib/cities";
import type { MaxStay } from "@/types/checkins";
import { WORK_DIM_FILTER_MAP } from "./filter";
import { filtersToSearchParams, type SearchFilterState } from "./search-filters";
import type { SearchFilters, SearchParamError } from "./types";

/**
 * Canonical `?q&city&filter_*` serialization & parsing — the DG48 deep-link
 * contract (spec 0001 §Search). Neutral module (no server-only): the SSR page
 * and the map panel's client code share one serializer/parser so parameter
 * names can never drift.
 */

const VALID_MAX_STAY = new Set<MaxStay>(["unlimited", "3h", "2h", "1h", "peak"]);
const CONTROL_CHAR_RE = /[\u0000-\u001f\u007f]/;

function parseNumber(raw: string | null): number | undefined {
  if (raw === null || raw.trim() === "") return undefined;
  const n = Number(raw);
  return Number.isFinite(n) ? n : undefined;
}

function parseBoolean(raw: string | null): boolean | undefined {
  if (raw === "true" || raw === "1") return true;
  if (raw === "false" || raw === "0") return false;
  return undefined;
}

function parseScore(raw: string | null): number | undefined {
  const n = parseNumber(raw);
  if (n === undefined || !Number.isInteger(n) || n < 0 || n > 100) return undefined;
  return n;
}

function parseMaxStay(raw: string | null): MaxStay | undefined {
  const v = raw?.trim();
  return v && VALID_MAX_STAY.has(v as MaxStay) ? (v as MaxStay) : undefined;
}

export interface ParsedSearchQuery {
  filters: SearchFilters;
  rawLat: string | null;
  rawLng: string | null;
  rawLimit: string | null;
}

export function parseSearchQuery(
  get: (name: string) => string | string[] | null | undefined,
): ParsedSearchQuery {
  const first = (name: string): string | null => {
    const value = get(name);
    return Array.isArray(value) ? (value[0] ?? null) : (value ?? null);
  };
  const rawLat = first("lat");
  const rawLng = first("lng");
  const rawLimit = first("limit");
  const rawRanking = first("ranking")?.trim();
  const ranking =
    rawRanking === "good_first" || rawRanking === "relevance" ? rawRanking : undefined;

  const filters: SearchFilters = {
    q: first("q")?.trim() || undefined,
    city: first("city")?.trim() || undefined,
    lat: parseNumber(rawLat),
    lng: parseNumber(rawLng),
    open_now: parseBoolean(first("open_now")),
    include_live: parseBoolean(first("include_live")),
    filter_max_stay: parseMaxStay(first("filter_max_stay")),
    limit: parseNumber(rawLimit),
    ranking,
  };

  for (const { key } of WORK_DIM_FILTER_MAP) {
    const val = parseScore(first(key));
    if (val !== undefined) filters[key] = val;
  }

  return { filters, rawLat, rawLng, rawLimit };
}

export function validateSearchQuery(
  parsed: ParsedSearchQuery,
): { ok: true; filters: SearchFilters } | { ok: false; error: SearchParamError } {
  const { q, lat, lng, city, limit } = parsed.filters;
  const present = (raw: string | null) => raw !== null && raw.trim() !== "";
  const latPresent = present(parsed.rawLat);
  const lngPresent = present(parsed.rawLng);

  if (q !== undefined && CONTROL_CHAR_RE.test(q)) return { ok: false, error: "q" };
  if ((latPresent && lat === undefined) || (lat !== undefined && (lat < -90 || lat > 90))) {
    return { ok: false, error: "lat" };
  }
  if ((lngPresent && lng === undefined) || (lng !== undefined && (lng < -180 || lng > 180))) {
    return { ok: false, error: "lng" };
  }
  if (latPresent !== lngPresent) return { ok: false, error: "lat_lng" };
  if (
    (present(parsed.rawLimit) && limit === undefined) ||
    (limit !== undefined && (!Number.isInteger(limit) || limit <= 0))
  ) {
    return { ok: false, error: "limit" };
  }
  if (city !== undefined && !findCity(city)) return { ok: false, error: "city" };

  return { ok: true, filters: parsed.filters };
}

export function hasActiveFilterParams(filters: SearchFilters): boolean {
  return (
    filters.open_now === true ||
    filters.filter_max_stay !== undefined ||
    WORK_DIM_FILTER_MAP.some(({ key }) => filters[key] !== undefined)
  );
}

/** Inverse of `parseSearchQuery`: canonical `?q&city&filter_*` serialization. */
export function serializeSearchParams(filters: SearchFilters): URLSearchParams {
  const params = new URLSearchParams();
  if (filters.q) params.set("q", filters.q);
  if (filters.city) params.set("city", filters.city);
  if (filters.lat !== undefined) params.set("lat", String(filters.lat));
  if (filters.lng !== undefined) params.set("lng", String(filters.lng));
  if (filters.open_now !== undefined) params.set("open_now", String(filters.open_now));
  if (filters.filter_max_stay) params.set("filter_max_stay", filters.filter_max_stay);
  if (filters.ranking) params.set("ranking", filters.ranking);
  for (const { key } of WORK_DIM_FILTER_MAP) {
    const val = filters[key];
    if (val !== undefined) params.set(key, String(val));
  }
  return params;
}

/** Canonical `/search` deep link (DG48). */
export function buildSearchHref({
  q,
  city,
  lat,
  lng,
  ranking,
  filters,
}: {
  q?: string;
  city?: string;
  lat?: number;
  lng?: number;
  ranking?: string | null;
  filters?: SearchFilterState;
}): string {
  const params = serializeSearchParams({
    q: q?.trim() || undefined,
    city,
    lat,
    lng,
    ranking: ranking ?? undefined,
  });
  if (filters) filtersToSearchParams(filters, params);
  const qs = params.toString();
  return qs ? `/search?${qs}` : "/search";
}
