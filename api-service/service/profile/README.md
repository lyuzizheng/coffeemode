# service/profile

Implements user profile reads/updates, paginated visit & check-in lists, opt-in public identity handles, GDPR data export, and atomic account deletion (`/api/profile*`), matching `web/lib/db/profile/*` and `web/lib/db/identity.ts`.

## Responsibilities
- **Profile read/patch (`GetProfile`, `UpdateProfile`, `MarkOnboarded`)**: Returns `{ profile, stats }` (`404 profile_not_found` when absent). On `PATCH /api/profile`, non-launch `currentCity` values are always re-derived from coordinates on the server (`cities.ResolveLocatedCity`), and `currentCityName` is cleared for launch cities or unresolvable coordinates.
- **Paginated lists (`ListCafes`, `ListCheckIns`)**: Keyset cursor pagination (`<UTC-microsecond-ts>_<uuid>`) ordered by `visited_at DESC, id DESC`.
- **Public identity (`UpdateIdentity`)**: Enforces handle regex, case-insensitive uniqueness, 7-day cooldown (after user-chosen edits), auto-generation on first opt-in (`slug(display_name)-xxxx`), and handle reservation on opt-out.
- **GDPR export (`GetExport`)**: Bundles profile, all check-ins (including soft-deleted), created cafes, navigations, check-in likes, and pending image upload intents.
- **Account teardown (`DeleteAccount`)**: Acquires the transaction-scoped account advisory lock (`pg_advisory_xact_lock`), locks affected cafes in ascending ID order, soft-deletes/detaches check-ins, purges gallery entries + recomputes `work_stats`, transfers created cafes to the service account, deletes likes/navigations/upload intents/profile/`auth_user`, commits, and runs best-effort post-commit R2 photo cleanup.
