# 0007. E2E Backend User Journey Matrix

## Goal

Prove the full CafeMood backend behaves as one coherent product from
real multi-user journeys — not just isolated module contracts. Six user
paths (discovery → creation → identity → check-ins → likes → lifecycle)
run in dependency order against real Postgres/PostGIS in a single
integration suite, seeded by one shared multi-city mock dataset. When
this suite is green, it becomes the authoritative backend regression
signal; the legacy fragmentary tests it subsumes are listed for
retirement in `## Stable decisions` §8.

## Stable decisions

### 1. Suite location and gate

> **Post-ADR-0012 note (2026-12-02):** Following Go `api-service/` extraction and Phase 2 cutover (Epic #838), the active real-PostGIS proving suites for these journeys live in `api-service/tests/integration/` (scenarios `S0`–`S7`, run via `make -C api-service itest` and `make -C api-service itest-cover` in `api-service-gate`). Historical TypeScript paths below (`web/tests/integration/*`) are retired and retained only as journey-contract history.

- Service-layer suites (historical): Path 1–3 core journey ran in `user-journey-discovery-creation.integration.test.ts` (BRAWUKA-143); Path 4–6 social/lifecycle ran in `user-journey-social-lifecycle.integration.test.ts` (BRAWUKA-144). The monolithic prototype `user-journey.integration.test.ts` was safely retired in Stage 3 (BRAWUKA-150 / spec 0008 §12) as pure duplication of the two split suites and the 5 HTTP suites.
- Runs under the real-DB gate only (`RUN_INTEGRATION=1`), provisioned per
  run via `web/tests/helpers/db.ts` (`provisionTestDatabase` + template
  clone), same as `db.integration.test.ts`. Skipped otherwise so
  `npm test` stays green without Docker.
- Gate: `cd web && npm run test:integration:journey` (dedicated journey suite
  under GitHub Actions CI `integration-gate`; `npm run test:integration` covers
  DB foundation; `npm run test:integration:all` runs full suite).
  `.agents/scripts/classify-ci-paths.sh` routes the gated suites themselves
  (`web/tests/integration/**`, `web/tests/helpers/**`, `web/tests/devops/**`,
  `web/tests/db-helpers.test.ts`) and everything they read to `integration-gate`.
  Suites and their harness are inseparable: a fixture-only change must still run
  the suites that read it. What the classifier and
  `.agents/scripts/check-ci-classification.sh` guarantee between them
  (BRAWUKA-206), and where each guarantee stops:

  - **Inside `web/tests/**` the default is gated.** Every path there that is not
    a `*.test.ts(x)` file — fixtures (`fixtures/mock-dataset.ts`, this spec's
    seed), helpers, `setup.ts` (vitest `setupFiles`), `mocks/**`, JSON data — is
    harness some suite reads, and a suite reaches its harness by static import,
    dynamic import, or an `fs` read by path. No import-based rule covers the last
    two, so the family defaults to `integration=true` and a new fixture cannot
    land ungated whichever way it is consumed. Only `*.test.ts(x)` files stay
    unit-only (the application gates alone), by an explicit allowlist that matches
    test files and nothing else — so a non-test file dropped into a unit-only
    family is gated, and a test file nested deeper than the allowlist spells out
    is over-gated rather than ungated. Unit-only is the right default for those
    because a suite that passes without Postgres does not need the DB-backed
    gate.
  - **Outside `web/tests/**`, reachability is derived, not listed.** The
    self-check walks the import closure rooted at the gated sources — the
    `RUN_INTEGRATION` files, the registered `test:integration*` suites, the files
    `test:coverage:integration` measures, and the vitest `setupFiles` — resolving
    relative specifiers (including a `.js`/`.mjs` specifier that names a `.ts`
    source) and the vitest `resolve.alias` table. Any closure member must select
    `integration=true`. A specifier the check cannot resolve, and a dynamic
    specifier whose static prefix lands outside `web/tests/**`, **fail the
    check** rather than shrinking the set quietly.
  - **Product and ops paths the suites execute are gated by their arms**:
    `web/lib/**`, `web/db/**`, `web/app/api/**`, `web/shared/**`, `web/types/**`,
    `web/config/**` (rate limits and budgets `web/lib/config.ts` loads at import
    time), `web/scripts/**`, and repo-level `scripts/**`. A file outside
    `web/tests/**` that a gated suite reads only through a computed path is gated
    if one of those arms covers its family; the check cannot enumerate that case,
    which is why the arms are stated as the boundary of the guarantee.
- Service-layer scope: the suite calls `web/lib/db/*`,
  `web/lib/discovery/feed.ts`, and `web/lib/images/provision-photos.ts` (via the creation/check-in write paths) directly.
  HTTP route shells (`requireSameOrigin`, rate-limit buckets) stay covered
  by the existing mocked route tests; duplicating them here would couple
  the journey to request plumbing instead of product behavior. The recovery
  route (`GET /api/cafes/[id]/recovery`) is the sanctioned exception, exercising
  real rate-limit buckets and tombstone fallback per the empty-result recovery
  requirement (DG111/DG112).

### 2. Shared mock dataset (single source)

- Source: `web/tests/fixtures/mock-dataset.ts` — exports `MOCK_USERS`,
  `MOCK_CAFES` (Singapore ×3, Tokyo ×2, London ×2 with real
  lat/lng + IANA tz), `MOCK_CHECKINS`, `MOCK_PHOTOS`, and
  `seedMockDataset(client)`.
- Deterministic fixed UUIDs (same convention as
  `web/tests/helpers/fixtures.ts`), one profile per journey persona
  (creator U1, visitor U2, solo U3) plus the community service account
  `00000000-0000-4000-a000-000000000001`.
- Seeded cafes carry `city`, `tz`, `opening_hours` (one venue uses an
  explicit `null` closed day), and `price_range` so filter/timezone
  assertions are meaningful; each cafe also carries archetype `scores`
  (0–100 per WORK_DIM) and descriptive `tags`
  (`wifi/outlets/quiet/natural_light/spacious`) as fixture metadata —
  `cafes` has no tags column, so these never touch the schema.
  `work_stats` is derived by the normal recompute path, never hand-written.
- `MOCK_CHECKINS` are `createCheckIn` input payloads (one per persona per
  city, `visitedDaysAgo` backdated clear of the DG64 same-window rule,
  `photoIds` referencing `MOCK_PHOTOS`); they are NOT auto-inserted, so
  journey `n_checkins` transition assertions stay exact. `MOCK_PHOTOS`
  are server-shaped `StoredImage` objects with no storage side effects.
- The dataset doubles as the local-dev seed shape: same rows can hydrate
  a dev database for manual browser verification.

### 3. Path 1 — discovery, map load, nomad filters

- `listCafesNearby({ lat, lng, radiusKm: 10, limit })` near central
  Singapore returns the seeded SG cafes closest-first and excludes the
  Tokyo rows (PostGIS `ST_DWithin` + distance ordering).
- `searchCafesInDb({ city: "tokyo" })` returns only Tokyo rows;
  keyword search (`q`) scopes by name.
- Nomad dimension filters (`filter_wifi`, `filter_outlets`) push down
  into SQL and narrow the set; `filter_max_stay` accepts only known
  labels (`acceptableMaxStayLabels`).

### 4. Path 2 — creation and photo pipeline

- Creation is the fused transaction `createCafeWithFirstCheckIn`
  (spec 0001): one call writes the cafe row (PostGIS geography point,
  `city`, `tz`) plus the creator's first check-in and recomputes
  `work_stats`.
- Photo mounting is proven through the live `createCheckIn` write path with
  the real `fakeProvisionPhotosDeps` seam (no network, no R2): record intent →
  create check-in with `photo_ids` → `checkins.photos` and `cafes.gallery`
  rows contain the stored image. Real MinIO round-trips stay in
  `test:integration:images`.
- Fresh cafes project `author: null` through `toPublicCafeDetail`
  (the "A nomad" default, spec 0006) until the creator opts in.

### 5. Path 3 — profile and public identity lifecycle

- `updateProfile` writes `displayName` / `currentCity`; `getProfile`
  reads them back.
- Opt-in via `updateProfileIdentity({ showPublicIdentity: true })`
  generates a `slug(display_name)-xxxx` handle and flips both
  `toPublicCafeDetail(...).author` and the feed's `PublicCheckIn.author`
  from `null` to the public handle in the same test.
- Opt-out (`showPublicIdentity: false`) restores `author: null`
  everywhere with rows intact (read-time `CASE WHEN`, no data rewrite);
  the handle stays reserved (`handle_taken` on reuse attempt by design,
  asserted only where stable).

### 6. Path 4 — check-in dynamics (DG64 revisit, DG61 idempotency)

- Second user `createCheckIn` on the journey cafe recomputes the
  weighted aggregate (`work_stats.n_checkins: 1 → 2`).
- DG64: a same-window second `createCheckIn` by the same user throws
  `DuplicateCheckInError` carrying the existing id (the route layer maps
  this to edit mode; the service contract is "no second row"). The
  journey then performs the edit via `updateCheckIn` and asserts the
  note/scores changed with still exactly one live row.
- DG61: two `createCheckIn` calls with the same `idempotency_key` on a
  cafe with no revisit conflict return the same id, the second with
  `deduped: true`, and exactly one row exists.
- `listPublicCheckIns` newest mode returns most-recent-first;
  helpful mode orders by `likes_count` after Path 5 runs.

### 7. Path 5 — like constraints (DG08)

- `toggleCheckInLike(visitor, creatorCheckin)` → `{ liked: true,
  likesCount: 1 }`; toggle again → `{ liked: false, likesCount: 0 }`.
- Self-like (`toggleCheckInLike(author, ownCheckin)`) throws
  `SelfLikeError` (backstopped by the `0008` BEFORE INSERT trigger).

### 8. Path 6 — cafe lifecycle and deletion (DG125)

- Solo cafe (creator U3, only own check-in): `deleteCafe(id, U3)` →
  `{ shell: true, owner_transferred: false }`; own check-ins soft-deleted;
  the id drops out of `listCafeSitemapEntries` (zero live check-ins).
- Community cafe (journey cafe with U1 + U2 check-ins): bare
  `deleteCafe(id, U1)` throws `CafeHasOtherCheckinsError`;
  `deleteCafe(id, U1, { confirm: true })` → `{ owner_transferred: true }`,
  `created_by` moves to the service account, and the public detail
  projects `author: null` (maintainer branding, spec 0006 correction 2).

### 9. Legacy test consolidation (phase 3 audit)

The journey subsumes these fragmentary suites. In Phase 3 (BRAWUKA-145),
redundant, fully-duplicated happy-path mock tests were safely retired while
all route-shell validation errors, body-parser edges, payload matrices, and
race/error conditions were strictly preserved:

| Legacy file | Journey coverage | Retired in Phase 3 / Stage 3 | Keep for |
| --- | --- | --- | --- |
| `tests/integration/user-journey.integration.test.ts` | Paths 1–6 duplicate of split + HTTP suites | retired completely in BRAWUKA-150 | — |
| `tests/cafes.test.ts` (48KB) | fused create, nearby, delete, sitemap | `listCafesNearby` mocked SQL check, `createCafeWithFirstCheckIn` happy-path mock, mocked delete happy-path | route-shell validation errors, body-parser edges, photo-intent/race/dupe errors |
| `tests/checkins.test.ts` (30KB) | DG64/DG61/likes/feed order | `createCheckIn` happy-path mock, `toggleCheckInLike` mock echoes | invalid-payload matrices, visitor filters, revisit/idempotency/self-like error edges |
| `tests/profile/identity-route.test.ts` | opt-in/out projection | mocked-route 200 happy paths retired in BRAWUKA-150 | handle regex/cooldown/rate-limit edges, camelCase DTO serialization |
| `tests/integration/db.integration.test.ts` (87KB) | triggers, recompute, handoff | (none; kept intact) | canonical SQL-semantics reference |
| `tests/cafes-recovery.test.ts` | Path 1 tombstone location + recovery recommendations (DG111/DG112) | (none; kept intact) | route 400 validation and rate-limit error edges |

Rule: no file is removed until the journey is green on `main` for one
full CI cycle; removals delete only fully-duplicated `it` blocks, never
whole files blindly (with the exception of `user-journey.integration.test.ts`
which was 100% superseded by the two split suites and the HTTP suites).
### 10. Mock-vs-real boundary contracts and Path I/O matrix

Stage-2 tests substitute fakes at exactly three seams
(`web/tests/helpers/mocks.ts`); everything else runs against real
Postgres/PostGIS. Pinned by `web/tests/helpers/mocks.test.ts`.

| Path | Input | Output | Boundary assertion | Mock seam |
| --- | --- | --- | --- | --- |
| 1 discovery | `{ lat, lng, radiusKm: 10, limit }` / `{ city, q, filter_* }` | closest-first cafe rows; city/keyword/dimension narrowing | Tokyo rows excluded from SG radius; unknown `filter_max_stay` ignored | none (real PostGIS rows) |
| 2 creation | fused `createCafeWithFirstCheckIn` + `createCheckIn` photo attach | cafe row + creation check-in + gallery image + recomputed `work_stats` | geography point + `city`/`tz` persisted; `author: null` pre-opt-in | `createMockGooglePlacesResponse` (POI inject), `createFakeImageUpload` (WebP bytes) + real provision seam |
| 3 identity | `updateProfile` / `updateProfileIdentity({ showPublicIdentity })` | profile row; `author` flips `null` ↔ public handle | opt-out restores `null` with rows intact; handle stays reserved | `createTestSessionUser` (session factory; suites program `getCurrentUser` via inline `vi.mock`) |
| 4 check-ins | `createCheckIn` / `updateCheckIn` w/ `idempotency_key` | weighted `work_stats` recompute; feed ordering | DG64 same-window → `DuplicateCheckInError`; DG61 replay → same id + `deduped: true`, one row | `MOCK_CHECKINS` payloads (service path, recompute intact) |
| 5 likes | `toggleCheckInLike(visitor, checkin)` | `{ liked, likesCount }` toggle symmetry | self-like → `SelfLikeError` (trigger backstop) | none (real trigger) |
| 6 lifecycle | `deleteCafe(id, user[, { confirm }])` | tombstone vs ownership transfer to service account | solo → shell + sitemap drop; community bare delete → `CafeHasOtherCheckinsError` | none (real lifecycle) |

- Google POI intercept format: the exact `POISearchResponse` shape
  the POI client returns — `place_id: ChIJ…`, `source: "google"`,
  `types` containing `cafe`, `business_status: "OPERATIONAL"`,
  `hours_json` as serialized Google `regularOpeningHours`
  (`weekdayDescriptions`), ISO `fetched_at`.
  Live Google stays behind the poi-service worker (cached); tests
  `vi.mock("@/lib/places/poi-client")` and never touch the network.
- Fake Image Buffer spec: minimal valid WebP bytes (`RIFF…WEBP` magic,
  same bytes as `tinyWebP`), `contentType: "image/webp"`, fresh v4
  `imageUuid`, `filename: <uuid>.webp`. Intent → complete runs with
  stubbed `getProcessUrls`/`processImage` (no R2, no sharp); real MinIO
  round-trips stay in `test:integration:images`.
- Session user spec: `{ id (v4), displayName, currentCity, jwt }` where
  `jwt` is the `fakeJwt` HS256 shape decoding to `sub === id`. Profile
  rows stay with the caller's seeder; suites program `getCurrentUser` to the
  id via inline `vi.mock("@/lib/auth/get-user", …)`.
  The hosted Supabase project is retired; sessions are real `auth_session` rows in the test database.

## Data/API/UI behavior when relevant

- All geospatial assertions use real `geography(POINT, 4326)` rows;
  distances come from the query (`distance_m`), never computed in-test.
- Timezone-dependent `open_now` filtering is intentionally NOT asserted
  on wall-clock time (flaky); asserted via injected instant (`executeSearch(filters, instant)`)
  against known IANA timezone and weekday opening hours, preserving anti-flakiness.
- Feed cursor pagination (`encodeFeedCursor`/`nextCursor`) is exercised
  only to first-page order; deep keyset paging stays in
  `tests/feed-cursor.test.ts`.

## Edge cases

1. Radius boundary: a cafe ~10km out vs one on another continent —
   asserts containment, not meter-exact thresholds (PostGIS spheroid
   noise).
2. DG64 vs DG61 interaction: idempotency replay is proven on a cafe
   with no revisit conflict; combining both keys on one cafe would make
   the failure ambiguous (revisit throws before idempotent insert).
3. Identity cache staleness (CDN `s-maxage 600`, spec 0006 Q6) is a
   read-path CDN property — unassertable at the service layer and
   excluded by design.
4. Concurrent double-tap likes: sequential toggles prove the counter
   symmetry; true race coverage belongs to a k6/loader step, not Vitest.

## Tests / acceptance criteria

- `RUN_INTEGRATION=1 npm run test:integration:journey` passes against `docker compose up -d --wait postgres`.
- `npm run test:integration` (extended) passes — old + new suites green
  together, proving no helper/template interference.
- `npm run typecheck` and `npm run lint` pass on the new files.
- Each `it` block names its Path (1–6) and DG code where applicable, so
  failures point at the product contract, not the test file.
