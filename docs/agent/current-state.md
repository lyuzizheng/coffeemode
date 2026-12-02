# Current State

## Phase

Implementation of owner-confirmed decisions from `docs/specs/0004-product-decisions-and-backlog.md` is in progress. Parts A–C and the remaining Phase 1 backlog (D1, D4, D7, A2) have merged to `main` (PRs #19, #20, #21, #22). Infrastructure slices (`image-pipeline`, `poi-cache-service`, `places-proxy`, `auth-foundation`) are code-complete but still pending owner credential/account actions.

The design-grill program is COMPLETE (2026-08-23): all seven map-independent UI artifacts were delivered and grilled (rounds 8–15, DG21–DG124), including the DG124 redesign that makes `/cafes/[id]` hydrate into the map app and abolishes the DeepLinkBanner. Every map-independent UI slice is design-unblocked; `discovery-sheet`, `seo-sharing`, `profile-page`, `search-filters`, and `checkin-system` are COMPLETE, the rest READY in `docs/agent/implementation-slices.md`; the map-bound artifacts were never delivered, but map-home (BRAWUKA-311) shipped on MapLibre GL + OpenFreeMap without them — the Apple credentials blocker (#131) no longer gates any map slice.

## Active focus

- Closed beta gate ships (BRAWUKA-970, owner decision 2026-10-26): the app is invite-only by
  default (`beta.enabled: true`), `/` renders the beta surface for anyone not on
  `beta_allowlist`, and every API route answers 401/403 before the handler. Refused
  sessions are signed out on the response. Invites are operated with
  `web/scripts/beta-allowlist.mjs`, which writes the invitation; the first Google
  sign-in creates the auth user. The staging deployment
  itself runs with `BETA_MODE=0` (Dokploy app env, BRAWUKA-1043): the nightly QA matrix
  needs the open product, and the gate's own states are covered by the integration and
  `test:e2e:beta` suites.
- Owner credential/account actions remain outstanding; both edge Workers
  (`poi-service`, `image-service`) are deployed to staging and production, so what
  is left there is the POI Google Places key, a Cloudflare deploy API token, and
  custom domains — see `docs/agent/pending-user-actions.md`.
- BRAWUKA-370/473 UI density program: the BRAWUKA-370 audit's four sub-issues
  (418/419/420/421) merged via #514/#516/#517; the follow-up density pass
  (BRAWUKA-473, PRs #518/#519) unified concentric radii, chip sizing, type pairing,
  44px hit areas, and skeleton geometry, and codified the rules in spec 0002
  §Spacing and radius. Design artifacts in `docs/design/` were harmonized to
  shipped code (see `docs/design/README.md` §Harmonization notes).
- Epic #827 / ADR-0012: Standalone Go API backend (`api-service/`, Cloudwego
  Hertz + `bytedance/sonic` + `pgx/v5` + `sqlc`) implements the full product
  `/api/*` surface with Spec 0011 error parity, real-PostGIS black-box
  integration suite (`api-service/tests/integration/`, S0–S6), and opt-in
  same-origin cutover via `API_SERVICE_URL` in `web/next.config.ts` (keeping
  `/api/auth/*` on `auth-service/`). Legacy `web/app/api/*` handlers remain
  intact until staging/production soak completes.
- BRAWUKA-1082 / ADR-0011: Supabase Auth is retired. Staging and production
  each run a standalone Better Auth container on the same origin under
  `/api/auth/*`; `auth_*` rows live in the environment Postgres with the same
  UUID as `profiles`. Sessions are opaque `cm_auth.session_token` cookies and a
  web verifier reads the shared row. Local dev runs `auth-service` against the
  compose Postgres. Staging journey suites run in per-suite scratch DBs via a
  serialized `staging-journey` workflow; prod promotion adds manual owner
  approval.
- BRAWUKA-475/476 nightly recompute migration: nightly work_stats recompute and Helpful ranking snapshot migrated from GitHub Actions (.github/workflows/nightly-recompute.yml deleted) to Dokploy VPS scheduled jobs (02:00 UTC daily) via deploy/dokploy/nightly-recompute.sh. Production DATABASE_URL stays confined to Dokploy environment variables without entering GitHub secrets. Failure alerting triggers Multica autopilot webhook (MULTICA_AUTOPILOT_WEBHOOK_URL). **Disabled 2026-09-21 (BRAWUKA-598)**: the schedule is bound to `coffeemode-web-prod`, which has never been deployed (BRAWUKA-500, owner-deferred), so every run aborted at container lookup before the command executed; re-enable with BRAWUKA-500.
- Open issues carry tier-0..3 labels mirroring the priority tiers in `docs/specs/0004` §Priority tiers (authority lives there, not in the harness). Fix order: tier-0 correctness/security/docs-truth first, then tier-1 launch gates.
- Issue #24's likes_count trigger (#57) and work_stats row locking (#56) are merged; #24 stays open (tier-0) until the gallery-merge convergence in #234 lands. JSONB normalization is deferred with a revisit trigger (0004 Post-MVP).
- Issue #114 established that Apple credentials do not block map-independent
  work. Design gates for those slices are now all cleared — every
  map-independent UI artifact is delivered and grilled (DG21–DG124); only the
  map-bound artifacts remain, waiting on Apple credentials (#131).

## What exists

```text
web/                     Next.js 16 + HeroUI v3 + Tailwind v4 + next-intl (the app)
api-service/             Standalone Go API backend (Hertz + sonic + pgx/v5 + sqlc, ADR-0012):
                         full product /api/* surface, pure-Go WebP processor, Spec 0011
                         errors, and real-PostGIS black-box integration suite (S0–S6)
web/db/migrations/       0001_init.sql — core schema (spec 0001);
                         0002_checkins_and_indexes.sql, 0003_rate_limits.sql,
                         0004_checkin_likes_trigger.sql, 0005_cafe_timezone.sql,
                         0006_image_upload_intents.sql, 0007_checkins_spec_alignment.sql,
                         0008_no_self_likes.sql, 0009_cafe_tombstones.sql,
                         0010_drop_min_spend.sql (DG125), 0011_cafe_tombstone_lifecycle.sql,
                         0012_drop_redundant_cafe_indexes.sql,
                         0013_search_city_index.sql,
                         0014_fk_indexes_and_partial_gist.sql,
                         0015_drop_dead_cafe_columns.sql (#253),
                         0016_seed_service_account.sql (DG125/#229),
                         0017_cafe_visibility.sql (DG147/#229),
                         0018_public_identity.sql (#139),
                         0019_checkin_idempotency.sql (DG61),
                         0020_navigation_prompt_queue.sql (#149),
                         0021_helpful_ranking.sql (DG148),
                         0022_profiles_onboarded.sql (DG122),
                         0023_runtime_config.sql (BRAWUKA-284),
                         0024_service_account_rename.sql (BRAWUKA-278),
                         0025_drop_cafes_cover.sql (BRAWUKA-307),
                         0026_drop_rate_limits.sql (BRAWUKA-378),
                         0027_navigation_unresolved_dedupe.sql (BRAWUKA-391),
                         0028_open_now_sql_function.sql (DG145-C/BRAWUKA-25),
                         0029_open_now_24h_window.sql (BRAWUKA-571),
                         0030_cafe_source.sql (BRAWUKA-620),
                         0031_profile_city_backfill_audit.sql (BRAWUKA-695),
                         0033_profile_current_city_name.sql (BRAWUKA-696)
web/lib/auth/            auth-service client, session verification, profile upsert logic
web/lib/db/              Postgres pool (server-side only), withTransaction, atomic like toggle,
                         cafes domain lib (fused create + first check-in + stats, nearby list, getCafe),
                         checkins/navigations libs, image upload intents (issue #33)
web/lib/hours.ts         Open-now evaluation in the cafe's IANA timezone (isOpenAt)
web/lib/stats/           Recency-weighted `work_stats` aggregation with `incrementalUpdateWorkStats`
                         and `recomputeWorkStats`; concurrent writes serialize via `FOR UPDATE`
web/shared/              Shared primitives: UUID, auth helpers, places types/constants, image constants/validation
web/app/auth/            sign-in route (OAuth start, carries the auth service state cookie),
                         signOut server action, SignInButton/SignOutButton client components,
                         OAuth callback route
web/lib/images/          image-service client + sharp processor + 10 MB upload size propagation,
                         plus `provisionPhotos` photo provisioning with atomic DB writes
web/app/api/images/      upload route handler with per-user rate limiting
poi-service/             POI cache microservice (Workers + D1 + KV) — stored search,
                         live Google Autocomplete → Details search, resolve, and
                         external-result persistence; Google field masks, KV hot
                         cache, D1 store, haversine search
image-service/           Image upload microservice (Cloudflare Worker + R2 presigned URLs,
                         10 MB cap, lifecycle guidance)
web/lib/places/          Server-only POI service client (stored search, autocomplete,
                         details, resolve, external persistence, get) + maps URL validator
web/app/api/places/      search + autocomplete + details + resolve + external-result route handlers with rate limiting,
                         10 km radius cap, and maps URL domain validation
web/app/api/cafes/       POST (fused create + first check-in, 409 dedupe), GET nearby list
                         (10 km cap), GET [id] detail, DELETE [id] (creator-only soft
                         delete, 401/404/403), GET [id]/checkins public feed,
                         GET [id]/recovery (gone-cafe 404 suggestions, DG111)
web/app/cafes/[id]/      SSR public cafe shell + client-loaded feed (seo-sharing #150):
                         JSON-LD, canonical/hreflang, OG + dynamic fallback card,
                         gone-cafe 404; app/sitemap.ts + app/robots.txt/route.ts
                         (DG154: AI crawlers denied, Content-Signal)
web/components/checkin/  Check-in drawer, sliders, photo uploader, and success feedback (PR #287)
web/lib/rate-limit.ts    In-memory token-bucket rate limiter with a shared client identifier helper
web/lib/observability/   Server-side observability: single-line JSON request/error logs
                         (server-log.ts), OTLP log shipping to Grafana Cloud Loki
                         (otlp-logs.ts, BRAWUKA-607), OpenTelemetry trace
                         registration (otel.ts, BRAWUKA-606), business counters and
                         the application pool gauge over OTLP (metrics.ts,
                         BRAWUKA-609/BRAWUKA-976), and the shared SIGTERM/SIGINT
                         flush that covers the log, metric, and trace providers
                         (shutdown.ts)
web/next.config.ts       Long immutable Cache-Control headers for static/PWA assets
web/app/sw.ts            Serwist runtime cache (CacheFirst for immutable assets, NetworkOnly for
                         dynamic pages and API routes)
web/shared/places/types.ts  POI types shared with the worker
docs/specs/              0001 Next.js rewrite, 0002 design system, 0003 testing/CI, 0005 Dokploy VPS deploy
docs/agent/              current state, planned-slice manifest, owner actions
.agents/                 Agent rules, workflows, skills, scripts, and review gates
```

## What's next

### Next unblocked work

```text
1. Owner actions (docs/agent/pending-user-actions.md §1–4): Google OAuth client for
   the standalone auth service, its reviewed image digest, production database
   provisioning, Apple Developer Program.
2. image-service residual (§6): both Workers are deployed; what remains is the
   `images.` / `staging-images.cafemood.app` custom domains once the zone is
   live, plus bucket defenses and orphan-cleanup scheduling.
3. poi-cache-service residual (§7): both environments are deployed and verified
   (2026-09-12) against their own D1/KV bindings; what remains is owner-side —
   install GOOGLE_PLACES_API_KEY (§5) and a Cloudflare deploy API token, then
   attach the custom domain once the zone is live.
4. Map-independent UI slices: helpful-ranking-snapshot (#140) is
   design-unblocked and READY. discovery-sheet (#133), checkin-system (#148),
   seo-sharing (#150), profile-page (#152, PR #209), search-filters (#135),
   navigation-prompt (#149), app-config (#189), and onboarding-geolocation
   (#153, PR #450) are COMPLETE — feature slices consume
   `web/lib/config.ts`, never hardcode. One writer per slice
```

### Map slices (map-home landed — BRAWUKA-311)

```text
- map-home — COMPLETE: MapLibre GL v5 + OpenFreeMap basemap on `/`; the
  Apple Developer blocker (#131) is eliminated — BRAWUKA-308's review
  pivoted the basemap to MapLibre. Tile host = the `map:` section in
  web/config/app.yaml; BRAWUKA-362 replaced the OFM liberty/dark styles
  with CoffeeMode's own two-ink vintage styles served same-origin from
  web/public/map/ (vector tiles + glyphs still on the public OFM instance;
  self-hosting permanently off the table per BRAWUKA-321 owner decision).
  The surface binds to `IMapProvider`, not MapLibre — a Google/Apple swap
  is a provider swap, not a rewrite.
  No MapKit fallback — the old implementation never shipped,
  there is nothing to fall back to.
- map-discovery-integration — PARTIAL: selection → flyTo, clustered pins,
  marker tap → URL sync landed with map-home; the map search overlay and
  external-result pins remain (#134).
- map-creation-entry — READY: map-tap creation + reverse geocoding
  (Nominatim/Photon picked at implementation time) (#136).
- deeplink-hydration — COMPLETE: /cafes/[id] SSR shell hydrates into the
  map app at FULL (DG124); /?cafe= 308s to the canonical URL (BRAWUKA-514).
```

### Blocked context (do not start yet)

```text
- deploy-vps — Docker + VPS + CDN + CI/CD [BLOCKED on domain + VPS + Cloudflare account]
```

## Known issues

```text
- AUTH_SERVICE_URL not set locally until `auth-service` is started (see `docs/agent/local-dev-stack.md`)
- NEXT_PUBLIC_SITE_URL not set; NEXT_PUBLIC_ALLOWED_HOSTS not configured
- DATABASE_URL for production not configured yet (#142; local dev uses `docker compose up -d --wait postgres` + `npm run db:migrate`)
- Google OAuth client for the auth service is not yet configured in staging/production (BRAWUKA-1084)
- The session verifier reads the shared `auth_session` row before any Postgres write; the proxy refreshes it at most once per day
- Postgres pool tuned with configurable `max`, idle/connection timeouts, error handling, and a graceful shutdown hook registered via Next.js `instrumentation.ts`
- Rate limiting enforces in memory on the single app container (BRAWUKA-378 deleted the Postgres backend outright — a future multi-instance deploy needs a new shared-store decision, see ADR-0006)
- `next build` warns about custom Cache-Control for `/_next/static/:path*` — intentional for production hashed chunks
- `/cafes/[id]` shell carries `s-maxage` (DG105); the bypass side is executable since BRAWUKA-184, not a comment: `seo.shellCache` in `web/config/app.yaml` owns TTLs + bypass values, `web/lib/cache-policy.ts` owns the predicates + edge-rule derivation, `web/proxy.ts` stamps `private, no-store` on session-refresh (Set-Cookie) responses, and `deploy/dokploy/cache-rules.json` (generated by `web/scripts/generate-cache-rules.mjs`, drift-pinned by `npm run check:cache-rules` in `application-static`) owns the policy contract and `deploy/dokploy/cloudflare-cache-rules.json` (same generator) the deployable ruleset — the Cloudflare edge caches `/cafes/*` only for requests that cannot resolve to a non-default locale: bypass on `locale=` cookie, `zh` Accept-Language (the cookie overrides Accept-Language in `i18n/request.ts`, BRAWUKA-821), `cm_auth.` / `cm_viewer` request cookies, Set-Cookie responses, the staging host, and non-200 statuses; custom cache keys are unavailable on the zone plan, so locale safety is a bypass contract, not a Vary. Live state: the pre-fix rule keyed on the URL alone (staging cached despite spec 0005 §3) — BRAWUKA-834's live mitigation is request phase `http_request_cache_settings` v11 and response phase `http_response_cache_settings` v2 (read back 2026-10-05); their rule arrays — descriptions, expressions, actions and action parameters — match the generated payload, which is the compared identity, not a full phase-body byte comparison. `scripts/devops/apply-cache-rules.sh` applies the payload and `scripts/devops/check-cache-policy.mjs` proves contract↔payload on every apply. `sitemap.xml` is cached with the same `s-maxage` (DG105/DG107).
- `maps_share_url` host validation, 10 km nearby-search cap, and 10 MB image-upload cap are active
- Issue #158 adds the safe orphan-original cleanup: `image-service/scripts/clean-orphan-originals.mjs` (npm run clean:orphan-originals) deletes `original/` objects older than RETENTION_DAYS that lack completion metadata OR are still in the "provision" stage (uploaded but never attached) AND are absent from the `web/scripts/export-live-image-keys.mjs` DB export (BRAWUKA-400 reference-aware: referenced stale-marker keys report `would-keep reason:"referenced"`, never deleted; BRAWUKA-725 extends the deletion to final-marked originals: a `checkin`/`cafe` marker proves attachment, not liveness, so an original absent from a COMPLETE export deletes with its `card`/`thumbnail` variants, a live-referenced one is kept, and a missing/empty/malformed export holds every final-marked original back (`finalHeld` in the JSON output — `ALLOW_EMPTY_LIVE_KEYS=1` does not extend to them); BRAWUKA-757 pins the export artifact contract — strict `original/<uuid>.webp` lines closed by a `# live-keys v1 total=<N>` trailer, anything else refuses the run before any listing). complete() now REQUIRES stage metadata: the creation flow sends provision + imageUuid (issue #86 pre-target processing); the post-commit attach leg (BRAWUKA-400) re-marks live originals to `checkin` via a metadata-preserving re-PUT, never blocking the committed creation. The delete paths (BRAWUKA-433) cover the other half: softDeleteCheckIn / deleteCafe / deleteAccount call `deleteUnreferencedPhotos` post-commit, which deletes `original/`+`card/`+`thumbnail/` for ids no LIVE row references (live-only gate `selectLivePhotoReferences` — tombstoned check-ins no longer protect their photos). DRY_RUN=1 default, cursor-paginated, batch-bounded, idempotent, structured JSON output; covered by the images integration suite. Production schedule (export + sweep)/least-privilege creds remain owner actions (#147, #154). Staged browser uploads (BRAWUKA-730) are a second scanned prefix: `staging/` objects delete on age alone (`stagingCandidates`/`stagingDeleted` in the JSON output) — no completion marker, no HEAD, no live-keys export can reference them.
- Apple Developer Program purchase pending (needed for MapKit JS and Apple live search only; #131)
- poi-service is deployed to both environments (its `poi-store`/`poi-cache` D1 + KV
  resources applied 2026-09-12) but still runs without `GOOGLE_PLACES_API_KEY`, so
  its Google-upstream routes answer 502 `upstream_error`; a Cloudflare deploy API
  token is owed too (pending-user-actions §5, §7). The wrangler.toml placeholder
  bindings remain the local-dev compose kit — image-service custom domains are
  likewise still owner actions (§6).
```
