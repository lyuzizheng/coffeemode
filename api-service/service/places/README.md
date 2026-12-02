# Places Service (`service/places`)

Handles POI search/autocomplete/details proxying, external Apple MapKit POI batch persistence, Google/Apple Maps share-link resolution (fail-closed Turnstile + URL host allowlist), Apple MapKit JS ES256 token issuance, and provider reference/proximity verification.

## Dependencies

- `integration/poiservice`: outbound HTTP client for the `poi-service` Cloudflare Worker.
- `integration/turnstile`: fail-closed Cloudflare Turnstile siteverify client (`places-resolve` action).
- `integration/mapkit`: ES256 JWT signer with 15-minute TTL / 60-second skew memoization.
- `util/validation` & `util/geo`: Maps URL host allowlist, control-character checks, WGS-84 validation, and haversine proximity checks.
