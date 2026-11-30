# 0004. Product Decisions and Backlog

## Goal

Capture the output of the batched subagent review covering frontend/UX design, check-in & social semantics, cafe creation & discovery, and auth/cache/perf/DB/deploy. This spec records **owner-confirmed** product and engineering decisions, surfaces the decisions that still need an owner call, and lines up the resulting implementation backlog by phase.

## Status

Confirmed — owner replied to the original open questions on 2026-08-08. Revised
2026-08-20 with discovery decisions DG1-DG20. Revised 2026-08-28 with priority tiers
(owner direction), the like/favorite split (decision 8a, from #254), the MVP hosting
posture (decision 34, amended by 34a per owner 2026-08-28: Supabase hosts the main DB,
rate limiting in-memory on the single app container), and Post-MVP revisit triggers (#247).
Revised 2026-09-07 with owner rulings from the BRAWUKA-109 thread: the launch-gate
definition, seed-content strategy, and sparse-data display semantics (decisions 35–37),
plus the K3 design-artifact supply route (decision 6b, amends 6a).
Decisions are projected into canonical specs `0001` and `0002`.

## Review scope

Four read-only subagent reviews ran in parallel against the current `main` tree (post-PWA code-quality cleanup):

1. **Frontend/UX design** — design-system consistency, `/profile`, check-in success card, creation flow.
2. **Check-in & social semantics** — "every review is a check-in", likes/favorites, scoring weight, profile records.
3. **Cafe creation & discovery** — entry methods (Google/Apple Maps link import and provider search), edge cases, POI service gaps.
4. **Auth/cache/perf/DB/deploy** — session middleware, caching, performance, database indexes, deploy pipeline.

## Stable decisions

### Design system

1. **HeroUI v3 is the canonical component library.** Remove the stale Shadcn directive in `.windsurf/rules/project-rule.md` so future agents do not introduce a second visual language.
2. **Add a real `--secondary` sage brand token.** Reconcile `docs/specs/0002-design-system.md` and `web/app/globals.css` so the palette is primary terracotta + secondary sage + status colors. Start with the original 0002 sage value `oklch(45.0% 0.080 155)` and adjust for contrast if needed.
3. **Use a small radius scale.** Codify `--radius-sm/md/lg/xl` in `globals.css` as small as practical for a dense mobile UI. Initial values: `2px / 4px / 6px / 8px`. `.card` uses `--radius-md` (4px).
4. **Shadow tokens must match spec or the spec must be updated.** Keep the warm espresso tint. Because `globals.css` already embodies the warm espresso shadows, update `docs/specs/0002-design-system.md` to match `globals.css`.
5. **In-app type scale ceiling is `text-2xl` (2rem).** Sandbox `theme-preview` hero sizes; page/screen titles, the brand wordmark, and cafe names use `font-display` inside the fixed scale (per the amended spec 0002 typography rule, DG22). Decorative watermark numerals (e.g. the PEEK Work-score watermark, DG43) may exceed the scale as non-content graphics: `aria-hidden`, pointer-events disabled, ≤8% opacity.
6. **Mount `<Toast.Provider>` in `web/app/providers.tsx`.** HeroUI toast is the canonical success/error surface.
6a. **Kimi K3 is the visual-design authority for new user-visible UI.** Each UI slice needs a slice-specific Kimi artifact before implementation or visual acceptance. Product behavior remains canonical in specs; agents must not invent the unresolved composition.
6b. **K3 design-artifact supply is agent-autonomous (owner 2026-09-07, BRAWUKA-109 thread).** Amends 6a's supply premise: agents are formally authorized to produce slice composition proposals on their own and submit them for owner review, replacing "owner provides the K3 artifact". The blocking premise of #141 (BRAWUKA-16) is lifted. 6a's gate itself is unchanged — a slice-specific artifact is still required before implementation or visual acceptance; only who drafts it changes.

### Check-in & social semantics

7. **"Every review is a check-in" stays literal.** No separate `reviews` table in MVP. A `checkins` row carries scores, policies, note, and photos.
8. **Likes preserve sorting/scoring design space.** A `checkin_likes` table (unique `user_id` + `checkin_id`) is included in the MVP schema. Discovery FULL offers Helpful and Newest modes with server-issued, mode-bound opaque cursors and 20 rows per page. MVP Helpful sorts by `likes_count DESC, visited_at DESC, id DESC`; Newest sorts by `visited_at DESC, id DESC`. Likes may move rows between requests, so clients deduplicate by check-in id. A daily versioned time-decayed ranking snapshot is deferred to V2 issue #140. `work_stats` scoring keeps the slider-only signal by default (`social_weight = 0`) but exposes a tunable hook so likes can influence the composite weight later without a schema migration. **Self-likes are not allowed** (owner, 2026-08-18): an author cannot like their own check-in, so `likes_count` and any future weighted signal stay social-only. Enforced in `toggleCheckInLike` (issue #107) and by a `checkin_likes` BEFORE INSERT trigger (migration 0008) for every write path.
8a. **Like ≠ favorite.** A like is a public Helpful vote on a check-in (`checkin_likes` only). A favorite is a private bookmark on a cafe: `cafe_favorites(user_id, cafe_id)` with a composite primary key — never a polymorphic `interactions(type, target)` table, which would lose FK cascade and the hot unique index. The table ships when the Favorites feature lands (#254, post-MVP per decision 10). Cafe-level likes are not planned: cafe popularity is already expressed through `work_stats` aggregation.
9. **Check-in `note` is a one-off review snippet.** Threaded replies are post-MVP.
10. **`/profile` shows four tabs: "My Check-ins" (default), "我的咖啡地图" (My Coffee Map), "Favorites", "Search History" (DG102).** "My Coffee Map" = distinct cafes the user has checked into at least once (derived from `checkins`), ordered by latest visit. Because creation is the first check-in, every cafe created by the user appears here. A "created by me" badge is shown where `is_creation=true`. "My Check-ins" = all check-in rows for the user, newest `visited_at` first. Favorites and Search History are designed tabs that ship with empty states until their features land (favorites remain post-MVP).
11. **Server-side browsing/view history is out of MVP scope; the profile "Search History" tab runs on lightweight client-side recent-searches storage only (DG102).** The search overlay itself still shows no recents (DG55).
12. **Check-ins support edit and soft delete.** Add `updated_at` and `deleted_at` to `checkins`. Delete sets `deleted_at` and recomputes `work_stats` from remaining non-deleted rows for that user.
13. **Photos from a deleted check-in are hidden from `cafes.gallery`.** Extend `StoredImage` with a `source` field (`{ type: "checkin", id }`) so the gallery query can filter out images whose source check-in is soft-deleted.

### Cafe creation & discovery

14. **Creation is the first check-in.** `POST /api/cafes` creates the cafe and a `checkins` row with `is_creation=true` in one transaction.
15. **Dedupe is mandatory.** Check `google_place_id` / `apple_poi_id` before insert. If a match exists, return `409` with the existing cafe and a "Check in here" prompt.
16. **MVP cafe-creation entrances:** (1) Google or Apple Maps link import, and (2) provider search in the creation sheet. Google search runs through the POI service; Apple search runs through MapKit JS when owner credentials are configured. Map-pin creation and a free-form manual form are deferred.
17. **Cross-source (Google ↔ Apple) duplicate resolution is undefined and post-MVP.** Physical location dedupe is intentionally not solved for MVP.
18. **Offline creation is disabled in MVP.** Show the offline banner and disable the creation CTA. No mutation queue.
18a. **MVP public author identity is anonymous.** Public cafe/check-in DTOs render “A nomad” and omit internal author identifiers. Explicit opt-in named identity is deferred to V2 issue #139.
18b. **Mobile sheet dismissal is stateful.** Downward gestures step FULL → HALF → PEEK; Close and browser Back clear selection directly to PEEK.
18c. **Sheet drag and detail scroll have separate ownership.** The handle/header drags; detail content scrolls and hands downward movement to the sheet only at scroll-top.
18d. **Discovery failures preserve useful state.** Refresh/pagination keeps the last successful content and shows a section-level error with Retry; it never replaces real content with fake cards.
18e. **Discovery is non-modal and reduced-motion safe.** Selection focuses the detail heading, Close restores focus to the source card, no focus trap is used, and reduced-motion state changes complete immediately.
18f. **Missing cafes have route-specific recovery.** Direct SSR requests return a real 404 with Back to discover. In-app misses clear selection, replace the URL with `/`, return to PEEK, and show a toast.
18g. **The desktop discovery breakpoint is 1024px.** Smaller viewports keep the mobile sheet; Kimi K3 validates tablet-landscape composition.

### Cafe lifecycle — delete guard, orphan shell & visibility (DG146 / DG147, owner 2026-09-02, replaces revive)

**DG146 — Delete is checkin-level, not cafe-level (irreversible).** No `revive`/`POST /revive`; old `reviveCafe` + tests removed, `cafes.deleted_at` kept only for legacy tombstones (404+recovery unchanged, no migration). Guard: `otherLiveCheckins = count(*) where cafe_id=$1 and user_id!=$caller and deleted_at is null` (no `cafes.is_deleted` — partial index on `checkins.deleted_at IS NULL` suffices; `is_deleted boolean` would duplicate it). `otherLiveCheckins>=1` → `DELETE` without `{confirm:true}` returns `403 {code: cafe_has_other_checkins, n}` with zero side effects (`FOR UPDATE` only on confirm path via `withTransaction`/`postgres.ts:115`). With confirm the transaction soft-deletes caller's live checkin (`deleted_at=now()`, `work_stats` recompute, gallery `source` filter) and if `cafes.created_by==caller` migrates it to `SERVICE_ACCOUNT_ID` (`00000000-0000-4000-a000-000000000001`, env `SERVICE_ACCOUNT_ID`, `profiles` seeded `INSERT ... ON CONFLICT DO NOTHING`; `profiles.id` has no FK to `auth.users` per `0001_init.sql:8`, later Supabase service account + admin site will own it). When `otherLiveCheckins==0` the same transaction leaves an orphan shell cafe with `n=0` — publicly visible (Q2 A) but excluded from `sitemap.xml` and detail sends `noindex` while thin. Same-POI re-create remains `409` because the shell occupies `idx_cafes_gplace`/`idx_cafes_apple_poi_id where deleted_at is null`. `created_by IS NULL` rows fallback to service account at read time (`toPublicCafeDetail`) (Q4).

**DG147 — Visibility is reversible hide, separate from delete.** `cafes.visibility text default 'public' check (visibility in ('public','private'))` (not PG enum). `PATCH /api/cafes/[id]/visibility` toggles it, owner only, `cafes-write` + `requireSameOrigin`. Read filter: `visibility='public' and deleted_at is null` for public lists/search/nearby/sitemap; `private` is owner-visible only (non-owner `GET [id]` → 404). `work_stats` not frozen while private. `SERVICE_ACCOUNT_ID` is env-owned (owner 06-18 overrides DG107 typed-config advice for this id).

### Helpful ranking — daily time-decayed snapshot (DG148, owner 2026-09-13, V2 #140)

**DG148 — Helpful ordering moves from the live `likes_count` tuple to a versioned daily snapshot.** Score: `score = likes_count × 0.5^(age_days / halfLifeDays)`, `halfLifeDays = 14`, age measured from `checkins.visited_at`. Zero-like check-ins score 0 and order among themselves by `visited_at DESC, id DESC` (degrades into Newest ordering). One global run per job execution — `helpful_ranking_runs(status building|active|superseded)` with a partial unique index enforcing at most one `active` run, plus `helpful_ranking_entries(run_id, cafe_id, checkin_id, score, likes_count, visited_at)` with frozen inputs. The nightly job (`web/scripts/snapshot-helpful-ranking.mjs`, second step of `nightly-recompute.yml` at 02:00 UTC) builds a `building` run, fills entries in one pass, then flips it `active` (superseding the prior run); reads join the active run's entries.

### Map chrome & settings (DG149–DG152, owner 2026-09-19, BRAWUKA-504)

**DG149 — Account deletion is a real product surface, not a stub.** `DELETE /api/profile` (bucket `profile-write`, `requireSameOrigin`) runs one `FOR UPDATE` transaction: soft-delete the caller's live checkins (`deleted_at=now()`, `work_stats` recompute per affected cafe, gallery filter), move `cafes.created_by` to `SERVICE_ACCOUNT_ID` (same orphan-shell rule as DG146), delete `checkin_likes`/`navigations`/`image_upload_intents` rows, detach tombstones (`checkins.user_id = null` — the FK has no ON DELETE clause and would otherwise roll the tx back), then the `profiles` row and `auth_user` row delete in the same transaction (auth rows cascade; BRAWUKA-1082). `GET /api/profile/export` (bucket `profile-export`, 5/min) returns the full account as one JSON document — profile, checkins (soft-deleted included), created cafes, navigations, checkin_likes — `Content-Disposition: attachment`, `Cache-Control: no-store`. Both live under `/settings` → Account; delete sits behind a `DangerConfirm` dialog.

**DG150 — The map chrome is a two-cluster system.** Bottom-right (mobile + desktop): the add-cafe FAB with the locate button stacked directly above it — the locate button leaves the sheet-peek slot and the desktop top-right corner it shared with the account chip. Top-right: the account/menu cluster (`MapAccountChip`) — avatar-initial → `/profile` when signed in, "Sign in" → `/profile` when not, plus the droplet `AppMenu`. `gateMapOverlay` still hides the whole cluster above PEEK.

**DG151 — The user-location dot is a first-class map layer.** `IMapProvider.setUserLocation(location | null)` renders the granted fix as the brand-accent dot (accuracy halo + core disc in `--accent` terracotta, separate source/layers from cafe pins — never folded into `CafeSummary`). Static, not pulsing: the pulse affordance lives on the locate glyph (one replay per tap / `?locate=1` hint), and a rAF-driven map-layer pulse costs battery for zero information gain. Session-persistent per DG120: the dot restores from `profiles.last_location` (signed-in) or the onboarding localStorage copy (anonymous) on launch; a locate-button re-tap recenters on it. The first user camera gesture latches `onCameraGesture` (DG119) so a late grant never steals the viewport.

**DG152 — `/settings` is the single home for preferences and account actions.** Grouped rows: Preferences (theme light/dark/system, theme variant, language en/zh, ranking), Account (profile link, export data, sign out, delete account), Legal (`/privacy`, `/terms`, `/about` — static bilingual pages sharing one `LegalPage` shell). Anonymous visitors keep Preferences + Legal; the Account group renders a sign-in gate instead of hiding the page. The droplet `AppMenu` (map + page variants) is the global entry: theme, language, settings, sign-in/out — it replaces every page-local ThemeToggle/SignOutButton pair.

**DG153 — Zero-data profile renders a starter card, not four empty tabs.** When a signed-in user's check-ins query returns an empty first page, `/profile` shows a three-step guide (locate → add a cafe → check in) deep-linking to `/?locate=1` and `/?create=1`. Skipping writes a localStorage dismissal (`profile-guide-store`) — the card never returns once dismissed or once data exists (DG39, no nag surfaces). `?locate=1` primes the locate button's pulse only — DG112 still requires a tap, never an auto-prompt.

### AI crawler & AI-agent policy (DG154, owner 2026-10-26, BRAWUKA-966)

**DG154 — The site refuses AI crawlers, AI training, AI answer input, and AI-agent operation.** Owner decision: the product is not mature enough for AI consumption; no AI feature entry point ships, and any AI integration is designed separately once the product matures. `robots.txt` names every AI crawler (GPTBot, ChatGPT-User, OAI-SearchBot, ClaudeBot, Claude-User, Claude-SearchBot, anthropic-ai, Google-Extended, Applebot-Extended, CCBot, Bytespider, PerplexityBot, Perplexity-User, Amazonbot, meta-externalagent, FacebookBot, cohere-ai, Diffbot, YouBot, ImagesiftBot, Omgilibot, Timpibot, PanguBot, Webzio-Extended, iaskspider, Ai2Bot) with `Disallow: /` and declares `Content-Signal: search=yes, ai-train=no, ai-input=no`. The `*` group keeps `/` and `/cafes/*` allowed and `/api/`, `/theme-preview` disallowed, so Googlebot/Bingbot remain eligible. Document responses carry `X-Robots-Tag: noai, noimageai`; API and static assets do not. `/llms.txt` is deleted and returns 404. The audit found no AI product surface: no AI SDK dependency, no chat widget, no `/api/ai/*` route, no AI/agent write endpoint, and no bot account. **Amends DG105**: its AI-search half (llms.txt, design-for-AI-search) is withdrawn; the SEO half (semantic HTML, JSON-LD, sitemap, crawlable cafe pages, CDN shell cache) stands. Cloudflare edge rules are a separate issue and not covered here.

### Search & filters

19. **Nearby search radius is 10 km.** `GET /api/cafes?lat=&lng=&r=` defaults to and caps at 10 km.
20. **Free-text / city search is not geo-radius search.** It filters by city (or current city if omitted) and supports nomad-style filters: min `wifi/outlets/seats/temp/coffee/overall` score thresholds, `max_stay`, `open_now`, plus future policy filters.
21. **Search filter UX is a first-class design task.** The filter surface must be thumb-friendly, clearly distinct from the map, and not a long modal form. Design in `theme-preview` before building.

### Auth/cache/perf/DB/deploy

22. **Session-refresh proxy is required.** Details live in `docs/specs/0001-nextjs-migration.md` §Auth; route handlers call `getUser()` for their own auth decisions.
23. **Static and PWA assets get long immutable cache headers in `next.config.ts`.** Apply to `/_next/static/*`, `/icons/*`, `/fonts/*`.
24. **Serwist runtime cache must be tuned.** `/_next/static/*` → `CacheFirst` 1-year; dynamic routes (`/cafes/*`, `/profile`) → `NetworkOnly`.
25. **Postgres pool needs config and error handling.** Set `max`, idle/connection timeouts, `on('error')`, and a graceful shutdown hook.
26. **Add missing indexes:** `idx_cafes_created_by`, GIN on `cafes.gallery` and `checkins.photos` for `@>` containment, `idx_checkins_user (user_id, visited_at desc)`, `idx_cafes_apple_poi_id`, `idx_profiles_current_city`, GIN or B-tree on `checkins.deleted_at` for soft-delete filtering.
27. **`work_stats` incremental aggregation must be implemented** per `0001:236-258` with a nightly full-recompute fallback. Soft-deleted check-ins are excluded.
28. **Image upload needs a size cap and R2 lifecycle rule.** Cap at 10 MB in presigned PUT conditions; document lifecycle for abandoned `original/` objects.
29. **VPS deploy needs a Dockerfile and GitHub workflow** before public beta.
30. **Worker deploy placeholders must be fixed and documented** (`R2_ACCOUNT_ID`, D1/KV IDs, secrets).
31. **Add DB migration runner to CI** (dry-run on PR, apply on release).
32. **Validate `maps_share_url` domain in `/api/places/resolve`** before proxying.
33. **Image and POI routes need rate limiting.** Upload, complete, and POI resolve/search should be per-user rate-limited.
34. **MVP hosting stays self-hosted VPS + Cloudflare Workers; managed Postgres is deferred.** The Supabase Pro vs Neon comparison (2026-08-27) showed a ≤$20/mo difference at MVP scale — not worth split-brain operations while Supabase Auth is already required. Hyperdrive is bundled into Workers plans, not a separate add-on. Move triggers are listed under Post-MVP. Rate limiting enforces in memory on the single container **(amended by 34a, backend deleted by BRAWUKA-378)**.
34a. **Owner decision (2026-08-28), amends 34: Supabase hosts the main Postgres (free tier first); Cloudflare Workers run the microservices; the single app container runs rate limiting in-memory.** One platform for auth + data removes split-brain operations, and the free tier covers MVP scale (current seed is 14 cafes / 28KB — far below the 500MB cliff). BRAWUKA-378 (owner 2026-09-18) deletes the Postgres rate-limit backend outright — a future multi-instance deploy needs a new shared-store decision. Known free-tier cliffs and mitigations: 7-day inactivity pause — the nightly recompute workflow doubles as keep-alive once `DATABASE_URL` is a GitHub secret; 500MB then…

34b. **BRAWUKA-637 acceptance (2026-09-22): single-instance in-memory is the standing constraint** — see ADR-0006. A multi-replica deploy is gated on a new shared-store decision (leading candidate Redis/Upstash); until then both stacks run one web container and per-process buckets are exact.

> **Superseded 2026-11-30 (ADR-0011, BRAWUKA-1082):** the hosted Supabase project is retired. Auth runs in the standalone auth container and all data, including `auth_*` rows, lives in the environment Postgres. Decisions 34/34a remain as the historical rationale; their hosting premise no longer applies.

### Launch gate, seeding & sparse data (owner 2026-09-07, BRAWUKA-109 thread)

35. **Launch gate = every external dependency integrated and the production loop verified bug-free; release form = silent.** The gate is: the basemap tile host (OpenFreeMap public instance — self-hosting permanently off the table per BRAWUKA-321 owner decision; the Apple Developer/MapKit requirement was eliminated by BRAWUKA-308/311), the production Postgres + standalone auth service, Google Places + the POI worker, and domain/VPS/Cloudflare all wired up, with the full production flow working without bugs. Once that holds, the product may ship immediately — no announcement, no marketing, no growth actions; the owner and friends use it first. A seed-density threshold is explicitly NOT part of the gate (supersedes the PM draft in BRAWUKA-109 question 4, which had proposed one).
36. **Seed content is produced by the owner checking in personally.** No bulk-import program, no scraped corpus, no growth mechanics — content density accrues from the owner's own check-ins.
37. **Sparse-data display semantics: whenever any rating data exists, show the score plus a plain check-in count.** There is no "insufficient data" hiding once at least one response exists (owner: show the score even with only two check-ins, plus a very simple count). Confirmed as current behavior on 2026-09-07: `web/components/discovery/scores.tsx` `ScorePair` renders "Not enough check-ins" only when both composite and experience scores are null and otherwise pairs the score with `n_checkins`; `WorkProfile` renders that line only for a zero-response dimension (`dimMean` is null only at `n=0`, `web/lib/stats/work-stats.ts:213`). Recorded to block any future "hide scores below a confidence threshold" regression.

## Priority tiers

Every open issue carries one `tier-*` label; this section is the authority and the labels
mirror it. The harness (`.agents/`) never owns product priorities.

| Tier | Meaning | Phase mapping |
| --- | --- | --- |
| tier-0 | Correctness, security, docs-truth blockers — fix before any feature work | Phase 1 blockers |
| tier-1 | Launch-gating hygiene: schema/index cleanup, fake or missing CI gates, owner deploy/credential actions | Phase 1 completion |
| tier-2 | Feature track and test-infra efficiency | Phase 2 |
| tier-3 | Deferred with an explicit revisit trigger | Phase 3 / Post-MVP |

Deferrals recorded from 2026-08-28 onward must name their re-entry condition (see Post-MVP);
a deferral without a trigger is an omission, not a decision. Legacy Post-MVP entries predate
this rule and restate owner-confirmed stable decisions.

## Data/API/UI behavior

This section is the implementation backlog. Tasks are grouped by phase.

### Phase 1 — now (no Apple Developer / map dependency)

These tasks can proceed while `map-home` is blocked and before live credentials are configured. Use mocked data for UI prototypes where needed.

| ID | Task | Area | Key files |
| --- | --- | --- | --- |
| F1 | Reconcile design tokens: add `--secondary` sage, codify small radius scale, align shadows, remove stale Shadcn rule | design | `.windsurf/rules/project-rule.md`, `web/app/globals.css`, `docs/specs/0002-design-system.md` |
| F2 | Mount `<Toast.Provider>` and wire auth success/error states | frontend | `web/app/providers.tsx`, `web/app/page.tsx`, `web/app/auth/actions.ts` |
| F3 | Build static UI prototypes in `theme-preview`: `ScoreSlider`, `PolicyChips`, `CheckInSuccessCard`, `ProfileHeader`, `SearchFilter` | design | `web/app/theme-preview/sections/*` |
| F4 | Add i18n namespaces: `profile`, `create`, `checkIn`, `success`, `search` | i18n | `web/messages/en.json`, `web/messages/zh.json` |
| S1 | Add `checkins.updated_at`, `checkins.deleted_at`, `checkin_likes` table, image `source` field, and missing indexes | schema | `web/db/migrations/0001_init.sql` or `0002_*` |
| S2 | Define `web/types/checkins.ts` and `web/types/profile.ts` | types | `web/types/*` |
| S3 | Design `web/lib/stats/aggregate.ts` algorithm (includes social-weight hook) | backend | `web/lib/stats/aggregate.ts` |
| A1 | Add session-refresh `web/proxy.ts` | auth | `web/proxy.ts` |
| A2 | Harden sign-in/sign-out UX with loading/error states | frontend | `web/app/page.tsx` |
| C1 | Add long-cache headers for static assets | perf | `web/next.config.ts` |
| C2 | Tune Serwist runtime cache for build assets and dynamic pages | pwa | `web/app/sw.ts` |
| C3 | Add query-persistence buster and restore-error handler | cache | `web/lib/query/persist-options.ts` |
| D1 | Tune Postgres pool config and error handling | db | `web/lib/db/postgres.ts` |
| D2 | Add `work_stats` incremental aggregation and recompute script | db | `web/lib/stats/*`, `web/db/migrations/*` |
| D3 | Add upload size cap and R2 lifecycle guidance | infra | `image-service/src/index.ts`, `image-service/src/r2.ts`, `image-service/wrangler.toml` |
| D4 | Fix Worker wrangler placeholders and add deploy docs | infra | `image-service/wrangler.toml`, `poi-service/wrangler.toml`, `docs/agent/pending-user-actions.md` |
| D5 | Validate `maps_share_url` domain in `/api/places/resolve` | security | `web/app/api/places/resolve/route.ts` |
| D6 | Cap nearby search at 10 km; add rate-limit placeholders for image/POI routes | security | `web/app/api/places/search/route.ts`, image routes |
| D7 | Add `checkin_likes` table and `likes_count` trigger or atomic increment helper | backend | `web/lib/db/checkins.ts` |

### Phase 2 — Map-independent feature track

The core track can proceed without Apple Developer / MapKit; Apple live-search
branches remain configuration-gated. Backend work may proceed independently,
but UI1–UI6 are design-gated on their slice-specific Kimi K3 artifact. PR #128's
creation UI was reviewed post-merge on 2026-08-23 (follow-ups #183–#185).

| ID | Task | Area | Key files |
| --- | --- | --- | --- |
| API1 | Implement `POST /api/cafes` (create + first check-in, dedupe 409) | backend | `web/app/api/cafes/route.ts` |
| API2 | Implement `GET /api/cafes`, `GET|DELETE|PATCH /api/cafes/[id]` + `PATCH /api/cafes/[id]/visibility` — **DG146/DG147 (owner 2026-09-02, revive veto)**: `DELETE` is checkin-level with guard otherLiveCheckins>=1 → without `{confirm:true}` 403 `{code: cafe_has_other_checkins,n}` zero changes; with confirm soft-deletes all of the caller's live checkins on that cafe (+ moves `created_by` to `SERVICE_ACCOUNT_ID` env `00000000-0000-4000-a000-000000000001` if caller was owner, in `FOR UPDATE` transaction), `work_stats` recompute, gallery filter; when only caller's checkin remains deletion leaves orphan shell (`n=0`) publicly visible but sitemap excluded + detail robots meta noindex (via Next `metadata.robots`) (Q2 A, no ranking demotion, thin content). Same POI re-create still 409 (shell occupies partial unique indexes). Old `cafes.deleted_at` tombstones stay 404+recovery, no migration. No `is_deleted` boolean — guard uses `checkins.deleted_at IS NULL` partial indexes (existing `idx_checkins_* where deleted_at is null`); `is_deleted` would be redundant. `PATCH /visibility` toggles `public|private` (`text+CHECK`, owner only, `cafes-write`, `requireSameOrigin`, read-filter only, `work_stats` not frozen). Legacy `reviveCafe` removed in S1. (Tracks #229) | backend | `web/app/api/cafes/[id]/route.ts`, `web/app/api/cafes/[id]/visibility/route.ts` |
| API3 | Implement `POST /api/checkins` and `PATCH|DELETE /api/checkins/[id]` (soft delete) | backend | `web/app/api/checkins/*` |
| API4 | Implement `POST /api/checkins/[id]/like` and `DELETE` to toggle like | backend | `web/app/api/checkins/[id]/like/route.ts` |
| API5 | Implement `POST /api/navigations` and pending-prompt endpoint *(implemented in #149: record + `GET /api/navigations/prompt` + `POST /api/navigations/[id]/resolve`)* | backend | `web/app/api/navigations/*` |
| API6 | Add server-side image processing for creation | backend | `web/lib/images/creation-processor.ts` |
| API7 | Implement `/api/places/external` proxy and extend worker endpoints *(implemented in #130)* | backend | `web/app/api/places/external/route.ts`, `poi-service/src/handlers.ts` |
| API8 | Extend `poi-service/src/url.ts` to parse Apple Maps share links *(implemented in #130)* | backend | `poi-service/src/url.ts` |
| API9 | Implement `/api/search` (city + filters) merging own cafes, saved POIs, optional live results | backend | `web/app/api/search/route.ts` |
| UI1 | Build `CreationSheet` (Google/Apple link import, provider search, dedupe prompt; map-pin/manual deferred) *(implemented in #130)* | frontend | `web/components/cafe/*` |
| UI2 | Build `CheckInDrawer` with sliders, policy chips, note, photo grid | frontend | `web/components/checkin/*` |
| UI3 | Implement `CheckInSuccessCard` and button-morph animation | frontend | `web/components/checkin/*` |
| UI4 | Build `/profile` page (hero header, stats, four tabs: My Check-ins default / 我的咖啡地图 / Favorites / Search History — DG102) | frontend | `web/app/profile/page.tsx` |
| UI5 | Build `/cafes/[id]` SSR deep-link page with OG meta and onboarding banner | frontend | `web/app/cafes/[id]/page.tsx` |
| UI6 | Design and build `SearchFilter` surface (city + nomad filters) | frontend | `web/components/search/*` |
| STAT | Integrate `work_stats` update into check-in write/edit/soft-delete paths | backend | `web/lib/stats/aggregate.ts`, route handlers |

### Phase 3 — MapKit integration after `map-home`

These are map-bound integration tasks that need Apple MapKit and their Kimi K3
design artifact. Map-independent behavior and backend contracts can proceed earlier;
only the MapKit integration belongs in this phase. The full-screen map is tracked in #132;
MAP2 consumes the #133 discovery-sheet core, and MAP4 consumes the #135 base search-filters
surface. These issues remain separate from the Apple credential owner action #131.

| ID | Task | Area | Key files |
| --- | --- | --- | --- |
| MAP2 | Bind the discovery sheet (PEEK/HALF/FULL) to MapKit selection and URL sync *(#134)* | frontend | `web/components/cafe/discovery-sheet.tsx` |
| MAP3 | Add map-tap creation and reverse geocoding *(#136)* | frontend | `web/components/map/*` |
| MAP4 | Bind the existing search/filter surface to MapKit and live external result overlays *(#134)* | frontend | `web/components/search/*` |
| MAP5 | Bind existing cafe-creation entry points to the map FAB and auth gate *(#136)* | frontend | `web/components/layout/*` |

### Phase 4 — public beta readiness

The release gate for this phase is decision 35 (owner 2026-09-07): ship silently once
every external dependency is integrated and the production loop is verified bug-free —
no announcement or growth actions at launch.

| ID | Task | Area | Key files |
| --- | --- | --- | --- |
| DEP1 | Create `web/Dockerfile` and `docker-compose.yml` | deploy | repo root / `web/` |
| DEP2 | Add VPS and Worker deploy GitHub workflows | deploy | `.github/workflows/deploy-*.yml` |
| DEP3 | Add DB migration runner to CI | deploy | `.github/workflows/ci.yml` |
| DEP4 | Add bundle analyzer and Lighthouse CI | perf | `web/package.json`, CI workflows |
| DEP5 | Add e2e smoke tests for auth and image flows | tests | `web/e2e/*` |

### Post-MVP

- Favorites/collections and "my favorites" list — private cafe bookmarks via `cafe_favorites(user_id, cafe_id)` composite PK (#254). Trigger: the Favorites tab feature enters a slice (the tab ships empty per decision 10).
- Server-side browsing history or enhanced local recent views.
- Threaded replies on check-in notes.
- User-customizable Work Score dimension weights.
- Owner claims via `cafes.owner_id`.
- Cross-source POI merge / Apple↔Google duplicate resolution.
- Opt-in named public author identity for cafe creators/check-ins (#139).
- Daily time-decayed Helpful ranking snapshots (#140).
- Xiaohongshu link import.
- Offline mutation queue.
- Normalize `cafes.gallery` / `checkins.photos` JSONB into a dedicated `images` table (#24 residual). Trigger: >100k stored images, or a feature needing per-photo operations (moderation, reorder, per-image metadata).
- Generic history-service (Worker + D1/KV + Cron) for prompt queues and event history. Trigger: a second event type beyond the navigations prompt queue. Rejected for now (owner-confirmed 2026-08-28): a standalone service for one 5-column log is overengineering; the prompt queue ships as an in-process module per DG91 (`web/lib/prompt-queue`, #149).
- Relocate `image_upload_intents` from Postgres into image-service (D1, never KV — KV has no atomic single-use consume and is eventually consistent). Trigger: image-service needs independent deployment. Until then, same-transaction consume with cafe creation is a feature, not a bug. (Deferral owner-confirmed 2026-08-28.)
- (Historical, superseded by ADR-0011) Supabase Pro upgrade ($25/mo) for the main database (decision 34a). Triggers: the 7-day pause bites real usage, the 500MB read-only cliff or 5GB egress approaches, backup/PITR becomes a requirement, or a multi-instance deploy lands (which also needs a new shared rate-limit store decision — the Postgres backend was deleted by BRAWUKA-378, see ADR-0006). Hyperdrive edge pooling (bundled in Workers plans) only if edge read latency becomes a measured problem.
- Friendly slug URLs (`/cafes/[id]/[slug]` as a 302 alias). Canonical stays the stable id `/cafes/[id]` (locale-independent canonical + hreflang x-default, DG110). Trigger: an SEO/CTR experiment after public beta.

## Edge cases

| Scenario | Proposed handling |
| --- | --- |
| User pastes a Google/Apple Maps link for an already-imported cafe | `409` from `/api/cafes` with existing cafe; UI prompts to check in. |
| Signed-out user taps "Add cafe" | Show auth gate before creation sheet. |
| No geolocation permission | Default to `profiles.current_city` (Singapore) with a manual locate button; app never blocks. |
| Network offline during creation | Disable creation CTA and show `OfflineBanner`; no mutation queue. |
| User checks in 20 times at the same cafe | Recency-weighted per-user contribution (`0.6^rank`) plus optional social-weight hook. |
| User soft-deletes their latest check-in | Recompute that user's contribution from remaining non-deleted rows; images from the deleted check-in are hidden from `cafes.gallery`. |
| Apple POI not in D1 | Client must `POST /poi/external` first; `GET /poi/:apple_id` returns 404 otherwise. |
| Expired session | `web/proxy.ts` refreshes a live `auth_session` row at most once per day; route handlers verify the same row. A revoked row refuses the next request. See `0001` §Auth. |
| Nearby search radius > 10 km | Cap at 10 km; for wider discovery use city search + filters. |
| Image upload > 10 MB | Presigned PUT rejects; UI shows size error before upload. |
| Duplicate `checkin_likes` row | Upsert/toggle: insert or delete; keep `likes_count` on `checkins` in sync via atomic update. |
| User likes their own check-in | Rejected: `POST /api/checkins/[id]/like` returns `403 self_like_forbidden`; a `checkin_likes` BEFORE INSERT trigger blocks self-likes for every writer, and un-liking a legacy self-like is still allowed. Migration 0008 retroactively deletes pre-existing self-likes (with `likes_count` kept in sync by the 0004 DELETE trigger). |

## Open questions requiring owner decision

None for the discovery implementation contract DG1-DG20.

## Tests / acceptance criteria

- [ ] `preflight.sh` passes after any docs/spec changes.
- [ ] Design-token reconciliation has a visual diff review (browser screenshot of `theme-preview`).
- [ ] `web/proxy.ts` unit test: expired token refreshes before reaching a protected route.
- [ ] `work_stats` aggregation has unit tests for first check-in, repeat check-in edit, soft delete, and social-weight hook.
- [ ] `/api/cafes` POST returns `409` for duplicate `google_place_id` and creates cafe + check-in for new POI.
- [ ] `/api/checkins` POST handles repeat-visit recency weighting and `social_weight = 0` by default.
- [ ] `/api/checkins/[id]/like` toggles like and updates `likes_count` without race conditions.
- [ ] `/api/checkins/[id]/like` rejects self-likes with `403 self_like_forbidden` and still toggles other users' check-ins.
- [ ] Helpful/Newest feeds use their accepted deterministic tuples and mode-bound opaque cursors.
- [ ] Discovery recovery, non-modal focus, reduced-motion, missing-cafe, and 1024px breakpoint behaviors have unit/E2E coverage.
- [ ] Soft-deleted check-in hides its photos from `/cafes/[id]` gallery.
- [ ] `/api/search` city + filters returns results and respects filter thresholds.
- [ ] Lighthouse performance score ≥ 80 on `/` and `/cafes/[id]` before public beta.
- [ ] Docker image builds and runs `next start` in CI.

## Related files

- `docs/specs/0001-nextjs-migration.md` — canonical architecture and data model.
- `docs/specs/0002-design-system.md` — canonical design tokens and components.
- `docs/specs/0003-testing-and-ci.md` — testing and CI gates.
- `docs/agent/implementation-slices.md` — slice status and dependencies.
- `docs/agent/current-state.md` — phase and active focus.
- `docs/agent/pending-user-actions.md` — owner-only credential/deployment checklist.
