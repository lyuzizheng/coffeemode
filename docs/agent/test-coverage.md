> **Note (2026-12-02, Epic #838 / Issue #841):** after cutting over Next.js SSR/proxy to the standalone Go `api-service` and deleting the legacy Next.js backend + `web/tests/integration/**`, real-Postgres/PostGIS API integration proofs live in `api-service/tests/integration/s0_boot_test.go` through `s7_concurrency_and_edges_test.go` (`api:itest` = `make -C api-service itest`), devops/contract real-DB suites live in `web/tests/devops/**` (`test:devops`), component contracts live in `web/tests/components/**` (`test:unit`), and browser E2E gates live in `web/scripts/e2e-smoke.mjs` + `web/scripts/lib/*-gate.mjs` (`test:e2e`, `test:e2e:beta`).

# Test Coverage — Traceability Matrix (S3)

Spec authority: `docs/specs/0003-testing-and-ci.md` layers · Slice manifest: `docs/agent/implementation-slices.md`.

## 1. Matrix

Every user trace from the product specs (0001 + 0004 + 0002) maps to a proving file and a gate — login Apple/Google, session refresh (`web/proxy.ts`), cafe create, nearby list, detail, check-in lifecycle (create/edit/delete), likes, navigations, image upload/complete, POI search/resolve, 404 recovery, SEO (sitemap/OG), rate limiting.

| # | Trace (user intent) | Spec ref | Layer(s) | Proving file(s) | Gate that enforces it |
|---|---|---|---|---|---|
| T1 | Login via enabled providers — gates render one button per `auth.providers` entry, sign-in entry submits `provider=google`, failure lands on `/?auth=error` | 0001 §Auth, 0004 D18a | `integration` + `browser` + `component` | `api-service/tests/integration/s1_auth_beta_origin_test.go` (`GET /api/session` live/expired/revoked session verification) · `auth-service/test/auth.test.mjs` · `web/tests/components/sign-in-providers.test.tsx` · `web/scripts/lib/auth-session-gate.mjs` | `api:itest` · `test:unit` · `test:e2e` |
| T2 | Login callback — code exchange + profile upsert, error → `/?auth=error` | 0001 §Auth | `integration` + `browser` | `api-service/tests/integration/s1_auth_beta_origin_test.go` (`GET /api/session` + beta status) · `auth-service/test/auth.test.mjs` · `web/scripts/e2e-smoke.mjs` + `web/scripts/lib/deeplink-hydration-gate.mjs` | `api:itest` · `test:e2e` |
| T3 | Sign out / account delete — session clear; sacrificial delete removes the profile row | 0001 §Auth | `browser` + `integration` | `web/scripts/lib/auth-session-gate.mjs` · `api-service/tests/integration/s5_profile_onboarding_test.go` (`DELETE /api/profile` cascade + cafe transfer) · `auth-service/test/auth.test.mjs` | `test:e2e` · `api:itest` |
| T4 | Session refresh — `web/proxy.ts` delegates session verification & rolling refresh to `GET /api/session`, forwards verified identity headers | 0001 §Auth A1, 0004 S22 | `integration` + `browser` | `api-service/tests/integration/s1_auth_beta_origin_test.go` (`GET /api/session` rolling refresh + `Set-Cookie`) · `web/tests/devops/verified-user-handoff.test.ts` · `web/scripts/lib/auth-session-gate.mjs` | `api:itest` · `test:devops` · `test:e2e` |
| T5 | Cafe create (= first check-in) — `POST /api/cafes` fused `cafes`+`checkins(is_creation)`+`work_stats`+gallery, 409 dedupe on `google_place_id`, tz derive | 0001 §Cafe creation, §Data layer, 0004 API1 | `integration` + `browser` | `api-service/tests/integration/s2_cafes_test.go` (`POST /api/cafes` auth/origin/validation/409 dedupe/tz derivation) · `api-service/tests/integration/s6_places_images_test.go` (photo intent consumption) · `web/scripts/lib/cafe-creation-gate.mjs` | `api:itest` · `test:e2e` |
| T6 | Nearby list — `GET /api/cafes?lat&lng&r` PostGIS distance sort, 10 km cap | 0001 §Search Nearby, 0004 D6 | `integration` + `browser` | `api-service/tests/integration/s2_cafes_test.go` (PostGIS distance sort, radius clamp, private visibility) · `api-service/tests/integration/s4_search_nav_test.go` · `web/scripts/e2e-smoke.mjs` + `web/scripts/lib/api-contract-gate.mjs` | `api:itest` · `test:e2e` |
| T7 | Cafe detail — `GET /api/cafes/[id]` + `/cafes/[id]` SSR aggregate shell; locale cookie is an SSR input | 0001 §Rendering `/cafes/[id]`, §Data layer | `integration` + `browser` | `api-service/tests/integration/s2_cafes_test.go` (`GET /api/cafes/:id` public detail + `owned_by_viewer` + `author`) · `web/tests/devops/cache-rules-drift.test.ts` · `web/scripts/e2e-smoke.mjs` · `web/scripts/lib/locale-switch-gate.mjs` | `api:itest` · `test:devops` · `test:e2e` |
| T8 | Check-in create — `POST /api/checkins` sliders+policies+server-derived `photo_ids`, revisit + idempotency semantics | 0001 §Check-in, §Image pipeline, 0004 API3 | `integration` + `browser` | `api-service/tests/integration/s3_checkins_test.go` (auth/origin/validation/404, 24h revisit 409 + `existing_checkin_id`, idempotency-key replay) · `api-service/tests/integration/s7_concurrency_and_edges_test.go` · `web/scripts/lib/checkin-submit-gate.mjs` + `web/scripts/lib/checkin-drawer-gate.mjs` | `api:itest` · `test:e2e` |
| T9 | Check-in edit — author-only PATCH recomputes the aggregate; `owned_by_viewer` bit gates edit controls | 0001 §Aggregation §Repeat weighting, 0004 D12 | `integration` + `browser` | `api-service/tests/integration/s3_checkins_test.go` (`PATCH /api/checkins/:id` recompute + non-author 403) · `web/scripts/lib/checkin-lifecycle-gate.mjs` | `api:itest` · `test:e2e` |
| T10 | Check-in soft delete — `deleted_at` set, hidden from feed + sitemap, `work_stats` recomputed | 0001 §Aggregation, 0004 D12 | `integration` + `browser` | `api-service/tests/integration/s3_checkins_test.go` (`DELETE /api/checkins/:id` soft delete + recompute) · `api-service/tests/integration/s5_profile_onboarding_test.go` (profile excludes soft-deleted) · `web/scripts/lib/checkin-lifecycle-gate.mjs` | `api:itest` · `test:e2e` |
| T11 | Likes — `POST /api/checkins/[id]/like` toggle, no-self-like 403, atomic `likes_count` sync trigger 0004 | 0001 §Data layer `checkin_likes`, 0004 D8/issue-107 | `component` + `integration` + `browser` | `api-service/tests/integration/s3_checkins_test.go` (symmetric toggle, self-like 403, anonymous 401) · `api-service/tests/integration/s7_concurrency_and_edges_test.go` (concurrent toggle invariant) · `web/tests/components/checkin-feed-like-retry.test.tsx` · `web/tests/components/retry-after-policy.test.ts` · `web/scripts/lib/checkin-lifecycle-gate.mjs` | `test:unit` · `api:itest` · `test:e2e` |
| T12 | Check-in feed — public `GET /api/cafes/[id]/checkins` Newest + Helpful, mode-bound opaque cursors 20/page, `owned_by_viewer` ownership bit | 0001 §Rendering PEEK/HALF/FULL, 0004 API3/Issue-133 | `integration` + `browser` | `api-service/tests/integration/s3_checkins_test.go` (newest/helpful ordering, keyset cursors, `owned_by_viewer` isolation) · `web/scripts/lib/feed-pagination-gate.mjs` | `api:itest` · `test:e2e` |
| T13 | Navigations — `POST /api/navigations` + outcome funnel, prompt queue | 0001 §Navigation→check-in prompt, 0004 API5 | `integration` + `browser` | `api-service/tests/integration/s4_search_nav_test.go` (create/prompt/resolve lifecycle, guest `{prompt:null}`) · `web/scripts/lib/navigation-prompt-gate.mjs` + `web/scripts/lib/api-contract-gate.mjs` | `api:itest` · `test:e2e` |
| T14 | Image upload — `POST /api/images/upload` auth-gated presigned R2 PUT, 10 MB cap, `image_upload_intents` binding | 0001 §Image pipeline, 0004 D28 | `integration` | `api-service/tests/integration/s6_places_images_test.go` (`POST /api/images/upload` intent creation, auth 401, size/mime validation) | `api:itest` |
| T15 | Photo provisioning — `photo_ids` intent pre-check + variant resize + atomic gallery tx via creation/check-in write paths | 0001 §Image pipeline §Auth, 0004 API6 | `integration` | `api-service/tests/integration/s6_places_images_test.go` (unissued/foreign `photo_ids` → 422 `invalid_photos`, single-use consume) · `api-service/tests/integration/s7_concurrency_and_edges_test.go` | `api:itest` |
| T16 | POI search — `GET /api/places/search` stored `q&lat&lng&r` haversine sort, 10 km cap, stored-only, control-character `q` rejected with 400 | 0001 §POI cache service, 0004 D32 | `integration` + `browser` | `api-service/tests/integration/s6_places_images_test.go` (`GET /api/places/search` stored search + control-char 400) · `web/scripts/lib/search-discovery-gate.mjs` | `api:itest` · `test:e2e` |
| T16b | Unified search surfaces — shared `?q&city&filter_*` contract across `GET /api/search` and SSR `/search` (noindex) | 0001 §Search/§SEO, search-filters-v1 §3/§6 | `component` + `integration` + `browser` | `web/tests/components/unified-search-panel.test.tsx` · `api-service/tests/integration/s4_search_nav_test.go` (`/api/search` filters, cache headers, validation) · `web/scripts/lib/search-discovery-gate.mjs` | `test:unit` · `api:itest` · `test:e2e` |
| T17 | POI resolve — `POST /api/places/resolve` maps share URL → POI | 0001 §POI resolve, 0004 #37 | `integration` + `browser` + `component` | `api-service/tests/integration/s6_places_images_test.go` (share-URL resolve + autocomplete + Turnstile enforcement) · `web/tests/components/cafe-place-search.test.tsx` · `web/tests/components/turnstile-client.test.ts` · `web/scripts/lib/search-discovery-gate.mjs` | `test:unit` · `api:itest` · `test:e2e` |
| T18 | `POST /api/cafes` verifies provider refs before any DB/R2 work (BRAWUKA-636) | 0001 §POI Apple | `integration` | `api-service/tests/integration/s2_cafes_test.go` · `api-service/tests/integration/s6_places_images_test.go` | `api:itest` |
| T19 | 404 recovery — `/cafes/[id]` unknown id commits a real 404, `GET /api/cafes/[id]/recovery` suggests nearby without geolocation prompt | 0001 §Rendering `/cafes/[id]` DG19/DG111, 0004 S18f | `integration` + `browser` | `api-service/tests/integration/s2_cafes_test.go` (`GET /api/cafes/:id/recovery` + private-cafe 404 oracle-free) · `web/scripts/e2e-smoke.mjs` + `web/scripts/lib/deeplink-hydration-gate.mjs` | `api:itest` · `test:e2e` |
| T20 | SEO — canonical `/cafes/[id]`, `hreflang x-default`, JSON-LD `CafeOrCoffeeShop` + `aggregateRating`, sitemap lastmod, robots.txt AI-crawler denial + Content-Signal, OG `overall+hook` + fallback card, shell CDN `s-maxage` | 0001 §Rendering SEO DG104–DG110/DG154, 0004 SUI5 | `integration` + `browser` | `api-service/tests/integration/s2_cafes_test.go` (`GET /api/cafes/sitemap` lastmod + tombstone exclusion) · `web/tests/devops/ai-crawler-policy.test.ts` · `web/scripts/e2e-smoke.mjs` | `api:itest` · `test:devops` · `test:e2e` |
| T21 | Rate limiting — 4 API buckets (`cafes-read`, `cafes-write`, `images`, `places`), token bucket, 429 + `Retry-After` | 0001 §Image/POI rate limit, 0004 S33, `web/config/rate-limits.yaml` | `integration` + `browser` | `api-service/tests/integration/s7_concurrency_and_edges_test.go` (rate limit 429 + `Retry-After`) · `web/scripts/lib/access-log-gate.mjs` | `api:itest` · `test:e2e` |
| T22 | Hours/timezone — `isOpenAt` in cafe-local IANA tz, `cafes.tz` on create; `open_now` pushed down via `cafe_is_open_at` on real Postgres | 0001 §Data layer `cafes.tz`, 0004 issue-77, BRAWUKA-25 | `integration` | `api-service/tests/integration/s2_cafes_test.go` (tz derivation) · `api-service/tests/integration/s4_search_nav_test.go` (`open_now` filter + cache invalidation) | `api:itest` |
| T23 | SW cache — `/api/*` + `/` network-only, no user-specific cache; `/cafes/*` network-only for document, RSC and prefetch requests | ADR-0003, 0001 §PWA | `browser` | `web/scripts/lib/sw-privacy-gate.mjs` | `test:e2e` |
| T24 | Config — product params from `web/config/*.yaml` consumed live, never hardcoded | 0001 §Image/POI caps, `docs/specs/app-config` | `integration` + `browser` | `api-service/tests/integration/s0_boot_test.go` (`GET /api/health`, `GET /api/heartbeat`, `GET /api/config` runtime banners + `mapkit_configured`) · `web/tests/devops/staging-journey.test.ts` · `web/scripts/e2e-smoke.mjs` | `api:itest` · `test:devops` · `test:e2e` |
| T25 | Cafe owner controls + private badge in-app — `owned_by_viewer` bit (no `created_by` leak), visibility Switch + checkin-scoped delete/handoff, `仅你可见` badge | 0004 DG146/DG147 | `integration` + `browser` | `api-service/tests/integration/s2_cafes_test.go` (`PATCH /api/cafes/:id/visibility`, `DELETE /api/cafes/:id` owner transfer, private 404) · `web/scripts/lib/owner-controls-gate.mjs` | `api:itest` · `test:e2e` |
| T26 | POI upstream passthrough registry — worker transport failures map to 404/413/422 passthrough, everything else clamps to 502; autocomplete + details forward caller session token | 0001 §Google Places API (retained), §POI cache service | `integration` | `api-service/tests/integration/s6_places_images_test.go` (stubbed POI/image upstream error mapping + session token forwarding) | `api:itest` |
| T27 | City scope client contracts — `displayCityName` precedence and `resolveSearchScope` rt-* routing | 0001 §Onboarding & city model, DG121/DG128, BRAWUKA-568/695/696/715 | `browser` + `integration` | `web/scripts/lib/city-scope-gate.mjs` · `api-service/tests/integration/s5_profile_onboarding_test.go` (`POST /api/onboarding/locate`, `GET/PATCH /api/profile`) | `test:e2e` · `api:itest` |
| T28 | Access log — one completion line per request over the real proxy → route pipeline; proxy lines scoped to proxy phase | spec 0011 D7 | `integration` + `browser` | `api-service/tests/integration/s0_boot_test.go` (`X-Request-ID` correlation & error envelope) · `web/scripts/lib/access-log-gate.mjs` | `api:itest` · `test:e2e` |
| T29 | Closed beta admission — `beta_allowlist` decides every page render and API call: anonymous → `/beta`, unlisted/revoked session → refusal + automatic sign-out + `beta.denied` audit line, allowlisted → product | 0001 §Closed beta, 0011 D6/D7 | `integration` + `browser` | `api-service/tests/integration/s1_auth_beta_origin_test.go` (`GET /api/session` + beta gate middleware + cookie expiry) · `auth-service/test/auth.test.mjs` · `web/scripts/beta-gate-e2e.mjs` | `api:itest` · `test:e2e:beta` · `test:e2e` |

## 2. Efficiency — no duplication via helpers (S1)

Shared harness helpers prevent test boilerplate across both Go (`api-service/tests/integration/harness.go`, `seed.go`, `http_helpers.go`, `stub_*.go`) and Node (`web/tests/helpers/db.ts`, `web/tests/helpers/fixtures.ts`, `web/tests/setup.ts`).

- One writer per production change still holds (`AGENTS.md`). Feature code composes shared helpers, never embeds or duplicates them (DG91).
- Product parameters remain in `web/config/*.yaml` and are consumed live through production readers (DG107).
- `npm run test:unit` (components, jsdom) needs no Docker; `make -C api-service itest` runs the full Go API integration suite against real PostGIS.

## 3. Infra vs service helpers split

| Helper | Kind | Owns | Used by |
|---|---|---|---|
| `api-service/tests/integration/harness.go` | **infra** (Postgres + Hertz) | isolated PostGIS test server boot, embedded migration runner, `MustTruncateAll`, HTTP test client | all `api-service/tests/integration/s*_test.go` suites |
| `api-service/tests/integration/seed.go` | **service** (domain) | seeded users, sessions, beta allowlist rows, cafes, check-ins | all `api-service/tests/integration/s*_test.go` suites |
| `api-service/tests/integration/http_helpers.go` | **service** (domain) | typed JSON request/response assertions + cookie forwarding | all `api-service/tests/integration/s*_test.go` suites |
| `api-service/tests/integration/stub_image.go` | **service** (stub) | hermetic image-service HTTP stub for upload/provision tests | `s6_places_images_test.go`, `s7_concurrency_and_edges_test.go` |
| `api-service/tests/integration/stub_poi.go` | **service** (stub) | hermetic POI-service HTTP stub for search/resolve/autocomplete tests | `s2_cafes_test.go`, `s4_search_nav_test.go`, `s6_places_images_test.go` |
| `api-service/tests/integration/stub_turnstile.go` | **service** (stub) | hermetic Turnstile siteverify stub | `s6_places_images_test.go` |
| `web/tests/helpers/db.ts` | **infra** (Postgres) | template-clone `provisionTestDatabase`, `cleanupIntegrationDatabase`, `runMigrations` against `api-service/db/migrations`, `setupTestDatabase` / `teardownTestDatabase` | `web/tests/devops/restore-drill.test.ts`, `clean-dev-fixtures.test.ts`, `staging-journey.test.ts` |
| `web/tests/helpers/fixtures.ts` | **service** (domain) | fixed UUIDs `U1/U2/CAFE_A/CHECKIN_A1`, `seedBaseData` | `web/tests/devops/restore-drill.test.ts` |
| `web/tests/setup.ts` | harness | `afterEach cleanup()` + `BETA_MODE` default for jsdom component tests | all Vitest suites |

Infra helpers never import domain logic; service helpers compose infra primitives.

## 4. Residual gaps — not yet integration-proven

| Gap | Current coverage | What's missing | Unblocks when |
|---|---|---|---|
| Auth E2E (real OAuth provider round-trip) | Proven: `auth-service/test/auth.test.mjs` covers the real session handler; `auth-session-gate.mjs` proves entry/banner/sign-out/delete in a real browser | The third-party Google dialog itself | Staging-manual only: no CI-runnable proof can click through Google's dialog |
| POI live search (Google Places API billing session) | Proven: `s6_places_images_test.go` proves upstream error passthrough and session-token forwarding | Real Google Cloud console billing observation | Google-Cloud-console manual only |
| Real Turnstile loop | Proven: `search-discovery-gate.mjs` Turnstile-UI half + `s6_places_images_test.go` server-side verify | Fresh `cf-turnstile-response` minted by a real browser challenge | Staging-manual only |
| Served SEO route bytes | Proven: `GET /api/cafes/sitemap` (`s2_cafes_test.go`), `web/tests/devops/ai-crawler-policy.test.ts`, SSR shell bytes (`e2e-smoke.mjs`) | Dedicated assertions on served `sitemap.xml` / `robots.txt` bytes | Integration- or browser-owed when those routes next change |

## 5. Slice → trace index (every READY slice has ≥1 row)

| Slice (status) | Traces that prove it |
|---|---|
| `search-filters` (COMPLETE) | T16 stored search + edge cache, T16b unified surfaces, T24 live config consumption |
| `poi-cache-service` (COMPLETE) | T16 stored search, T18 create-time ref verification, T26 passthrough registry |
| `checkin-system` (COMPLETE) | T8 create, T9 edit, T10 delete, T14/T15 intents + provisioning, T12 feed cursors |
| `navigation-prompt` (COMPLETE) | T13 prompt queue (real SQL) + browser answer flow |
| `onboarding-geolocation` (COMPLETE) | T4 proxy session + T6 nearby + T27 city-scope contracts |
| `helpful-ranking-snapshot` (READY) | T12 feed cursors + `s3_checkins_test.go` |
| `profile-page` (COMPLETE) | T2 session transport, T10 delete, T12 feed personal scope, `s5_profile_onboarding_test.go` |
| `issue-33-upload-intents` (COMPLETE) | T14/T15 intent single-use consume |
| `issue-86-server-derived-photos` (COMPLETE) | T8/T15 unissued + foreign `photo_ids` → 422, consumed-id reuse rejected |
| `issue-98-auth-error-feedback` etc. (COMPLETE) | T1/T2 missing-code/PKCE negatives + `/?auth=error` banner (browser) |
| `map-home` (COMPLETE) | e2e T1 + visual `home` entries both schemes |
| `map-discovery-integration` (READY) | e2e T1 + visual `home` entries |
| `map-creation-entry` (READY) | e2e T1 + visual `home` entries |
| `deeplink-hydration` (COMPLETE) | T2 SSR shell + `deeplink-hydration-gate.mjs` |

## 6. References

- `docs/specs/0003-testing-and-ci.md` §Test layers, §Relevant local gates, §Commands, Appendix Coverage traceability — this file.
- `api-service/tests/integration/README.md` — Go API real-PostGIS integration suite.
- `web/tests/helpers/*` — shared Postgres helpers for `web/tests/devops/*`.
