import type { SearchServiceResponse } from "@/lib/search/types";
import type { PublicCafeDetail } from "@/types/cafes";
import type { UserProfileDto, UserProfileStatsDto } from "@/types/profile-dto";
import type { RuntimeBanner } from "@/types/runtime-config";

/**
 * Thin server-side HTTP client for the standalone Go `api-service`.
 *
 * Kept free of `import "server-only"` and `next/headers` so both `web/proxy.ts`
 * and Server Components / route handlers can share one client. Callers pass
 * request headers (or explicit `cookie` / `requestId`) directly.
 */

export type ApiEnvSource = Record<string, string | undefined>;

export interface ApiSessionUser {
  id: string;
  email: string | null;
  name: string | null;
  image: string | null;
}

export type ApiBetaReason = "open" | "allowlisted" | "unauthenticated" | "not_allowlisted";

export interface SessionStatusResponse {
  user: ApiSessionUser | null;
  beta_enabled: boolean;
  beta_allowed: boolean;
  beta_reason: ApiBetaReason;
}

export interface ApiRuntimeConfigResponse {
  banners: RuntimeBanner[];
  mapkit_configured: boolean;
}

export interface ApiProfileResponse {
  profile: UserProfileDto | null;
  stats: UserProfileStatsDto;
}

export interface ApiCafeSitemapEntry {
  id: string;
  updated_at: string;
  lastmod: string;
}

export interface ApiCafeSitemapResponse {
  entries: ApiCafeSitemapEntry[];
}

export interface ApiFetchOptions {
  method?: string;
  headers?: HeadersInit;
  requestHeaders?: Headers;
  cookie?: string | null;
  requestId?: string | null;
  signal?: AbortSignal;
  cache?: RequestCache;
  env?: ApiEnvSource;
}

export interface ApiFetchResult<T> {
  status: number;
  ok: boolean;
  data: T | null;
  setCookies: string[];
}

const FORWARDED_HEADERS = ["cf-connecting-ip", "x-forwarded-for"] as const;

/** Base URL for the standalone Go `api-service`, e.g. `http://api-staging:8080`. */
export function getApiServiceUrl(env: ApiEnvSource = process.env): string | undefined {
  const raw = env.API_SERVICE_URL?.trim();
  return raw ? raw.replace(/\/+$/, "") : undefined;
}

/** True when `API_SERVICE_URL` is configured for server-side requests. */
export function isApiServiceConfigured(env: ApiEnvSource = process.env): boolean {
  return Boolean(getApiServiceUrl(env));
}

function buildForwardHeaders(options?: ApiFetchOptions): Headers {
  const headers = new Headers(options?.headers);
  const reqHeaders = options?.requestHeaders;

  const cookie = options?.cookie ?? reqHeaders?.get("cookie") ?? null;
  if (cookie && !headers.has("cookie")) {
    headers.set("cookie", cookie);
  }

  const requestId = options?.requestId ?? reqHeaders?.get("x-request-id") ?? null;
  if (requestId && !headers.has("x-request-id")) {
    headers.set("x-request-id", requestId);
  }

  if (reqHeaders) {
    for (const name of FORWARDED_HEADERS) {
      const value = reqHeaders.get(name);
      if (value && !headers.has(name)) {
        headers.set(name, value);
      }
    }
  }

  return headers;
}

function readSetCookies(headers: Headers): string[] {
  if (typeof headers.getSetCookie === "function") {
    return headers.getSetCookie();
  }
  const single = headers.get("set-cookie");
  return single ? [single] : [];
}

/**
 * Call `api-service` with forwarded auth/correlation/client-IP headers.
 * Degrades cleanly (`status: 0, ok: false, data: null`) when `API_SERVICE_URL`
 * is unset (e.g. static build or unit tests without a running backend).
 */
export async function apiFetch<T>(
  path: string,
  options?: ApiFetchOptions,
): Promise<ApiFetchResult<T>> {
  const base = getApiServiceUrl(options?.env);
  if (!base) {
    return { status: 0, ok: false, data: null, setCookies: [] };
  }

  const normalizedPath = path.startsWith("/") ? path : `/${path}`;
  const response = await fetch(`${base}${normalizedPath}`, {
    method: options?.method ?? "GET",
    headers: buildForwardHeaders(options),
    cache: options?.cache ?? "no-store",
    signal: options?.signal ?? AbortSignal.timeout(5000),
  });

  const setCookies = readSetCookies(response.headers);
  let data: T | null = null;
  try {
    data = (await response.json()) as T;
  } catch {
    data = null;
  }

  return {
    status: response.status,
    ok: response.ok,
    data,
    setCookies,
  };
}

export function fetchSessionStatus(
  options?: ApiFetchOptions,
): Promise<ApiFetchResult<SessionStatusResponse>> {
  return apiFetch<SessionStatusResponse>("/api/session", options);
}

export function fetchApiConfig(
  options?: ApiFetchOptions,
): Promise<ApiFetchResult<ApiRuntimeConfigResponse>> {
  return apiFetch<ApiRuntimeConfigResponse>("/api/config", options);
}

export function fetchProfileAndStats(
  options?: ApiFetchOptions,
): Promise<ApiFetchResult<ApiProfileResponse>> {
  return apiFetch<ApiProfileResponse>("/api/profile", options);
}

export function fetchPublicCafe(
  id: string,
  options?: ApiFetchOptions,
): Promise<ApiFetchResult<PublicCafeDetail>> {
  return apiFetch<PublicCafeDetail>(`/api/cafes/${encodeURIComponent(id)}`, options);
}

export function fetchSitemapCafes(
  options?: ApiFetchOptions,
): Promise<ApiFetchResult<ApiCafeSitemapResponse>> {
  return apiFetch<ApiCafeSitemapResponse>("/api/cafes/sitemap", options);
}

export function fetchSearchResults(
  params: URLSearchParams,
  options?: ApiFetchOptions,
): Promise<ApiFetchResult<SearchServiceResponse>> {
  const query = new URLSearchParams(params);
  if (!query.has("include_live")) {
    query.set("include_live", "false");
  }
  const qs = query.toString();
  return apiFetch<SearchServiceResponse>(qs ? `/api/search?${qs}` : "/api/search", options);
}
