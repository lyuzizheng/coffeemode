import type { NextConfig } from "next";
import createNextIntlPlugin from "next-intl/plugin";
import { withSerwist } from "@serwist/turbopack";
// Config schema (not the server-only runtime module) — Next's config
// transpiler rejects the `server-only` guard (DG107 values, one source).
import { loadYaml, parseAppConfig } from "./lib/config-schema";
import { R2_ALLOWED_PUBLIC_HOSTS, assertR2PublicUrlMatches } from "./lib/images/constants";
// Pure policy helpers (edge-safe, no node: imports) — the single source for
// the cafe-shell cache header value (BRAWUKA-184).
import { cafeShellCacheControl } from "./lib/cache-policy";
// Baseline CSP + Permissions-Policy builder (BRAWUKA-633). Import-free like
// cache-policy, so the config transpiler resolves it the same way.
import { cloudflareBeaconAllowed, securityHeaders } from "./lib/security/headers";
// DG154 document policy value; same import-free rule as the builders above.
import { DOCUMENT_X_ROBOTS_TAG } from "./lib/robots";

const appConfig = parseAppConfig(loadYaml("app.yaml"));

const withNextIntl = createNextIntlPlugin("./i18n/request.ts");

// Fail the build when the env drifted from the allowed constants (issue #40 / BRAWUKA-394).
assertR2PublicUrlMatches(process.env.NEXT_PUBLIC_R2_PUBLIC_URL);

const nextConfig: NextConfig = {
  // VPS + Docker standalone deploy (ADR-0001). Cloudflare/OpenNext is a
  // future alternative, not the primary target.
  output: "standalone",

  typescript: {
    // Type checking is strictly enforced by CI gate (`npm run typecheck`).
    // Skips tsc during Docker image build to prevent external test imports failing.
    ignoreBuildErrors: true,
  },
  env: {
    NEXT_PUBLIC_RECENT_SEARCHES_MAX: String(appConfig.profile.recentSearchesMax),
    // BRAWUKA-250: app.yaml-owned values mirrored to the browser. The client
    // bundle cannot read web/config — these are the only client channel.
    NEXT_PUBLIC_CHECKIN_NOTE_MAX: String(appConfig.checkins.noteMaxChars),
    NEXT_PUBLIC_DISPLAY_NAME_MAX: String(appConfig.profile.displayNameMaxChars),
    NEXT_PUBLIC_HANDLE_MAX: String(appConfig.profile.handle.maxChars),
    NEXT_PUBLIC_IMAGE_MAX_DIMENSION: String(appConfig.images.maxOriginalDimension),
    NEXT_PUBLIC_SEARCH_MIN_QUERY_LENGTH: String(appConfig.search.client.minQueryLength),
    NEXT_PUBLIC_SEARCH_DEBOUNCE_MS: String(appConfig.search.client.debounceMs),
    NEXT_PUBLIC_QUERY_STALE_TIME_MS: String(appConfig.query.staleTimeMs),
    NEXT_PUBLIC_QUERY_GC_TIME_MS: String(appConfig.query.gcTimeMs),
    NEXT_PUBLIC_QUERY_PERSIST_MAX_AGE_MS: String(appConfig.query.persistMaxAgeMs),
    NEXT_PUBLIC_NAV_PROMPT_COLLAPSE_MS: String(appConfig.promptQueue.autoCollapseMs),
    NEXT_PUBLIC_ONBOARDING_GEOLOCATION_TIMEOUT_MS: String(
      appConfig.onboarding.geolocationTimeoutMs,
    ),
    // map-home (BRAWUKA-311/329): provider discriminator + the active
    // provider's style URLs — the only tile-host coupling (glyphs/sprite
    // live inside the style documents).
    NEXT_PUBLIC_MAP_PROVIDER: appConfig.map.provider,
    NEXT_PUBLIC_MAPLIBRE_TILE_STYLE_LIGHT: appConfig.map.maplibre.tileStyle.light,
    NEXT_PUBLIC_MAPLIBRE_TILE_STYLE_DARK: appConfig.map.maplibre.tileStyle.dark,
    NEXT_PUBLIC_MAP_DEFAULT_ZOOM: String(appConfig.map.defaultZoom),
    NEXT_PUBLIC_MAP_FOCUS_ZOOM: String(appConfig.map.focusZoom),
    // DG134: external-source toggles for the creation-sheet provider registry
    // and the search CTA gate (BRAWUKA-326). app.yaml is COPYed into the
    // image, so a build-time mirror is identical at runtime — unlike
    // APPLE_MAPKIT_* credentials, which are runtime env and reach the client
    // as a request-time prop instead.
    NEXT_PUBLIC_SEARCH_EXTERNAL_GOOGLE: String(appConfig.search.externalSources.google),
    NEXT_PUBLIC_SEARCH_EXTERNAL_APPLE: String(appConfig.search.externalSources.apple),
    // BRAWUKA-789: ordered sign-in providers for the login gates — first
    // entry is the primary CTA; absent ids never render. Mirrors
    // `auth.providers` so the client bundle needs no YAML access.
    NEXT_PUBLIC_AUTH_PROVIDERS: appConfig.auth.providers.join(","),
  },

  images: {
    // R2 images are served through our Cloudflare CDN host only. The raw
    // `r2.cloudflarestorage.com` endpoints are never rendered through
    // <Image> (presigned URLs are upload-only), so no wildcard (issue #40).
    loader: "custom",
    loaderFile: "./lib/images/loader.ts",
    remotePatterns: R2_ALLOWED_PUBLIC_HOSTS.map((hostname) => ({ protocol: "https", hostname })),
  },
  // DG124: the /?cafe=[id] app entry is retired — stale shared links 308 to
  // the canonical cafe URL in proxy.ts (config redirects can't strip the
  // forwarded query string, so the redirect lives where the URL is built).

  async rewrites() {
    const apiServiceUrl = process.env.API_SERVICE_URL?.trim().replace(/\/+$/, "");
    if (!apiServiceUrl) return [];
    // Proxy product /api/* to the Go api-service; keep /api/auth/* on auth-service (#834).
    return {
      beforeFiles: [
        {
          source: "/api/:path((?!auth(?:/|$)).*)",
          destination: `${apiServiceUrl}/api/:path`,
        },
      ],
    };
  },

  async headers() {
    return [
      {
        // Next.js build chunks are hashed and immutable.
        source: "/_next/static/:path*",
        headers: [
          { key: "Cache-Control", value: "public, max-age=31536000, immutable" },
        ],
      },
      {
        // PWA icons and fonts are versioned by filename and safe to cache forever.
        source: "/icons/:path*",
        headers: [
          { key: "Cache-Control", value: "public, max-age=31536000, immutable" },
        ],
      },
      {
        source: "/fonts/:path*",
        headers: [
          { key: "Cache-Control", value: "public, max-age=31536000, immutable" },
        ],
      },
      {
        // Service worker and manifest must never be cached by the browser/edge.
        source: "/serwist/sw.js",
        headers: [
          { key: "Cache-Control", value: "no-cache, no-store, must-revalidate" },
          { key: "Service-Worker-Allowed", value: "/" },
        ],
      },
      {
        source: "/manifest.webmanifest",
        headers: [
          { key: "Cache-Control", value: "no-cache, no-store, must-revalidate" },
        ],
      },
      {
        // API responses are private and must not be cached by shared caches.
        source: "/api/:path*",
        headers: [
          { key: "Cache-Control", value: "private, no-store, must-revalidate" },
        ],
      },
      {
        // DG137-B exception (BRAWUKA-588): GET /api/search success responses
        // are privately cacheable (`private, max-age=10,
        // stale-while-revalidate=30`, values in app.yaml
        // `search.responseCache`). headers() entries merge onto the
        // response and a duplicate Cache-Control from the /api/:path*
        // entry above would override the route handler's per-response
        // value — so this entry repeats the same value AFTER the
        // catch-all (last matching key wins per Next.js header override
        // behavior). Values interpolate appConfig, the same single
        // source the route handler reads, so the two can never drift.
        // headers() cannot key on response status, so /api/search error
        // responses inherit this value too — a bounded 10s private cache
        // (shared caches stay excluded by `private`).
        source: "/api/search",
        headers: [
          {
            key: "Cache-Control",
            value: `private, max-age=${appConfig.search.responseCache.maxAgeSeconds}, stale-while-revalidate=${appConfig.search.responseCache.staleWhileRevalidateSeconds}`,
          },
        ],
      },
      {
        // Runtime config edge cache (BRAWUKA-284): overrides /api/:path* no-store.
        source: "/api/config",
        headers: [{
          key: "Cache-Control",
          value: `public, s-maxage=${appConfig.runtimeConfig.responseCache.sMaxAgeSeconds}, stale-while-revalidate=${appConfig.runtimeConfig.responseCache.staleWhileRevalidateSeconds}`,
        }],
      },
      {
        // The SSR cafe shell is public content (DG105): a viral shared link
        // must not hit Postgres per open. TTLs live in web/config/app.yaml
        // (DG107) — s-maxage for the CDN, stale-while-revalidate so a stale
        // hit never blocks on revalidation.
        //
        // This static header only describes the cacheable case. The bypass
        // side is executable, not a comment: seo.shellCache in app.yaml owns
        // the values (Set-Cookie responses, non-200 statuses incl. the
        // gone-cafe 404, locale-negotiated requests — custom cache keys are
        // Enterprise-only, so every request that could resolve a non-default
        // locale bypasses instead of keying, BRAWUKA-834), lib/cache-policy.ts
        // owns the predicates, proxy.ts stamps no-store on session-refresh
        // responses, and deploy/dokploy/cache-rules.json owns the edge ruleset
        // (BRAWUKA-184). The gone-cafe 404 itself is committed by the page's
        // notFound() since BRAWUKA-658 — the edge rule bypasses it.
        source: "/cafes/:id*",
        headers: [
          {
            key: "Cache-Control",
            value: cafeShellCacheControl(appConfig.seo.shellCache),
          },
        ],
      },
      {
        // Sitemap is the most bot-hit endpoint; without caching every crawl
        // scans the full cafes table (ORDER BY lastmod). A short s-maxage
        // bounds origin load (DG105/DG107); cache key is locale-independent.
        source: "/sitemap.xml",
        headers: [
          {
            key: "Cache-Control",
            value: `public, s-maxage=${appConfig.seo.shellCache.sMaxAgeSeconds}, stale-while-revalidate=${appConfig.seo.shellCache.staleWhileRevalidateSeconds}`,
          },
        ],
      },
      {
        // DG154: document responses opt out of AI training and AI answer use.
        // Scoped away from API JSON, build assets, static files (any dotted
        // last segment: /robots.txt, /sitemap.xml, /file.svg), and the asset
        // directories below, so a JSON/asset response never carries it.
        source: "/((?!api/|_next/|icons/|fonts/|serwist/|[^/]*\\.[^/]+$).*)",
        headers: [{ key: "X-Robots-Tag", value: DOCUMENT_X_ROBOTS_TAG }],
      },
      {
        // Baseline security headers on every response (BRAWUKA-167, BRAWUKA-633).
        // HSTS only in production: Traefik terminates TLS there; local dev
        // and non-TLS staging must never receive it. CSP upgrade-insecure-requests
        // follows the same gate; the directive values live in lib/security/headers.ts.
        source: "/:path*",
        headers: [
          { key: "X-Content-Type-Options", value: "nosniff" },
          { key: "X-Frame-Options", value: "SAMEORIGIN" },
          { key: "Referrer-Policy", value: "strict-origin-when-cross-origin" },
          // CSP is serialized at build time (standalone output), so the
          // analytics exception keys on the deploy discriminator `APP_ENV`
          // (a compose build arg in both stacks), not the runtime env.
          // Staging also builds with NODE_ENV=production, and its zone edge
          // injects the same beacon, so staging grants the hosts too
          // (BRAWUKA-981).
          ...securityHeaders(
            process.env.NODE_ENV === "production",
            cloudflareBeaconAllowed(process.env.APP_ENV),
          ),
          ...(process.env.NODE_ENV === "production"
            ? [
                {
                  key: "Strict-Transport-Security",
                  value: "max-age=31536000; includeSubDomains",
                },
              ]
            : []),
        ],
      },
    ];
  },
};

export default withNextIntl(withSerwist(nextConfig));
