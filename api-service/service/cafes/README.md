# service/cafes

Cafes domain business logic covering nearby discovery, fused cafe + first check-in creation, detail projection, creator-only deletion/handoff, visibility toggling, tombstone recovery, and sitemap export.

## Responsibilities

- **ListNearby (`GET /api/cafes`)**: validates coordinates, clamps `radius_km <= 10` and `limit <= 50`, runs PostGIS `ST_DWithin` / `<->` nearby query, strips `created_by`, sets `maintained_by_service`.
- **Create (`POST /api/cafes`)**: validates fused cafe + creation check-in payload, verifies external POI references and proximity (`<= 5km`) via `service/places`, checks external ID dedupe (`409 cafe_exists`), provisions photos via `service/images`, executes transactional cafe + first check-in + gallery merge + navigation auto-resolve + `work_stats` incremental fold, runs post-commit photo attach or rollback compensation, and records `coffeemode_cafes_created_total`.
- **GetDetail (`GET /api/cafes/:id`)**: returns `PublicCafeDetail` with stripped `created_by` / `gallery[].by`, `owned_by_viewer`, and consented `author`; private cafes return 404 to non-owners.
- **Delete (`DELETE /api/cafes/:id`)**: creator-only, check-in-scoped deletion under `FOR UPDATE` lock; returns `409 cafe_has_other_checkins` with `{ "n": others }` when `!confirm`, transfers ownership to service account `00000000-0000-4000-a000-000000000001` when other users have live check-ins, recomputes `work_stats`, and runs post-commit `DeleteUnreferencedPhotos`.
- **GetRecovery (`GET /api/cafes/:id/recovery`)**: finds nearby live cafes around a cafe's last known location (including tombstones).
- **SetVisibility (`PATCH /api/cafes/:id/visibility`)**: reversible, idempotent, creator-only `"public" | "private"` toggle; non-owners probing private cafes receive 404.
- **ListSitemap (`GET /api/cafes/sitemap`)**: returns all public live cafes `{ id, updated_at, lastmod }` for Next.js `sitemap.ts`.
