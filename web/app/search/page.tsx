import type { Metadata } from "next";
import { headers } from "next/headers";
import { cache } from "react";
import { getTranslations } from "next-intl/server";
import { fetchApiConfig, fetchSearchResults } from "@/lib/api-client";
import { getCurrentUser } from "@/lib/auth/get-user";
import { profileFromUser } from "@/lib/auth/profiles";
import { appConfig } from "@/lib/config";
import { resolveEffectiveCity } from "@/lib/cities";
import { logError } from "@/lib/observability/server-log";
import {
  hasActiveFilterParams,
  parseSearchQuery,
  serializeSearchParams,
  validateSearchQuery,
} from "@/lib/search/search-url";
import type { SearchServiceResponse } from "@/lib/search/types";
import { SearchPageView } from "./search-page-view";

// SSR deep-link page (spec 0001 §Search + §SEO): `/search?q=&city=&filter_*`
// is the shareable form — rendered per request, noindex so it never competes
// with the canonical `/cafes/[id]` pages in search results.
export const dynamic = "force-dynamic";

const loadViewer = cache(async () => {
  try {
    return await getCurrentUser();
  } catch {
    return null;
  }
});

export async function generateMetadata({
  searchParams,
}: {
  searchParams: Promise<Record<string, string | string[] | undefined>>;
}): Promise<Metadata> {
  const t = await getTranslations("search");
  const params = await searchParams;
  const q = typeof params.q === "string" ? params.q.trim() : "";
  return {
    title: q ? `${q} — ${t("title")}` : t("title"),
    robots: { index: false, follow: true },
  };
}

export default async function SearchPage({
  searchParams,
}: {
  searchParams: Promise<Record<string, string | string[] | undefined>>;
}) {
  const params = await searchParams;
  const parsed = parseSearchQuery((name) => params[name]);
  const { filters } = parsed;

  const validation = validateSearchQuery(parsed);
  const requestHeaders = await headers();
  const effectiveCity = resolveEffectiveCity(requestHeaders, filters.city);
  const serialized = serializeSearchParams({ ...filters, city: effectiveCity });

  const [viewer, configRes] = await Promise.all([
    loadViewer(),
    fetchApiConfig({ requestHeaders }).catch(() => null),
  ]);
  const accountInitial = viewer
    ? profileFromUser(viewer).displayName[0]?.toUpperCase()
    : undefined;
  const mapkitConfigured = Boolean(configRes?.ok && configRes.data?.mapkit_configured);

  let response: SearchServiceResponse | null = null;
  let failed = false;
  const hasInput = Boolean(filters.q) || hasActiveFilterParams(filters);
  const invalidParam = !validation.ok ? validation.error : null;

  if (invalidParam === null && hasInput) {
    try {
      const apiParams = new URLSearchParams(serialized);
      apiParams.set("include_live", "false");
      if (filters.limit !== undefined) apiParams.set("limit", String(filters.limit));
      const res = await fetchSearchResults(apiParams, { requestHeaders });
      if (res.ok && res.data) {
        response = res.data;
      } else {
        failed = true;
      }
    } catch (err) {
      logError({ route: "GET /search", error: err, status: 500 });
      failed = true;
    }
  }

  return (
    <SearchPageView
      q={filters.q ?? ""}
      effectiveCity={effectiveCity}
      filters={filters}
      params={serialized}
      response={response}
      failed={failed}
      invalidParam={invalidParam}
      externalSources={appConfig.search.externalSources}
      mapkitConfigured={mapkitConfigured}
      accountInitial={accountInitial}
    />
  );
}
