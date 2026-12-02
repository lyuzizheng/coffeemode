# service/checkins

Domain service for CoffeeMode's Check-ins lifecycle.

## Responsibilities
- **Idempotent check-in creation (`Create`)**: fast-path + transactional idempotency-key dedupe (201 fresh / 200 deduped), viewer-scoped cafe gate, DG64 revisit-window duplicate check (409 `duplicate_checkin`), photo provisioning + gallery merge, incremental `work_stats` fold (`service/stats.IncrementalUpdateWorkStatsTx`), and auto-resolving unresolved `navigations`.
- **Last check-in lookup (`GetLastForCafe`)**: returns the caller's latest live check-in for a cafe plus `revisit_window_hours`.
- **Edit & soft-delete (`Update`, `SoftDelete`)**: cafe-first row locking (`cafe -> checkin` order), author-only ownership enforcement (404/403), photo delta cap enforcement & gallery sync, full `work_stats` recompute (`service/stats.RecomputeWorkStatsTx`), and post-commit unreferenced R2 photo cleanup.
- **Atomic like toggle (`ToggleLike`)**: single-statement CTE toggle on `checkin_likes` with DB trigger sync (`trg_checkin_likes_sync`, `trg_checkin_likes_no_self`), mapping self-likes to 403 `self_like_forbidden`.
- **Public feeds (`ListPublicFeed`)**: cursor-paginated `newest` and `helpful` (v2 snapshot with `410 cursor_version_expired` on stale runs, v1 live fallback) feeds with `liked_by_viewer`, `owned_by_viewer`, stripped photo `by`, and consented public author projection.
