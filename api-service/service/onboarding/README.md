# service/onboarding

Implements first-visit geolocation city resolution (`POST /api/onboarding/locate`), matching `web/lib/onboarding.ts` and `web/app/api/onboarding/locate/route.ts`.

## Responsibilities
- **Locate (`Locate`)**: Validates WGS-84 coordinates, resolves to the nearest launch city inside `onboarding.cityCoverageKm` or derives an `rt-<zone>` runtime city via offline timezone boundaries (`util/cities.ResolveLocatedCity`).
- **Signed-in persistence**: When called by an authenticated user, persists `onboarded = true`, `last_location`, and (when a city resolved) `current_city` while clearing `current_city_name` in one write via `service/profile`. Anonymous callers receive resolution only.
