# CafeMood Web

Thin Next.js 16 frontend (UI, SSR, and `/api/auth/[...all]` passthrough). All
product `/api/*` endpoints, Postgres/PostGIS queries, and schema migrations live
in `../api-service/` (`docs/adr/0012-go-api-backend-extraction.md`).
Spec: `../docs/specs/0001-nextjs-migration.md`.
Design system: `../docs/specs/0002-design-system.md`.

## Stack (pinned by spec)

- Next.js 16.3.6 (App Router, Turbopack default, async request APIs)
- React 19
- Tailwind CSS v4 + HeroUI v3 (no Provider needed; `@import "@heroui/styles"`)
- next-intl (en primary, zh secondary), next-themes (class strategy)
- Standalone Go `api-service` (proxied via `API_SERVICE_URL`) + standalone Better Auth `auth-service` (Google OAuth; ADR-0011, ADR-0012)

The Node baseline includes the `next/og` fix for
[CVE-2026-94545](https://github.com/vercel/next.js/security/advisories/GHSA-vcvr-r3jv-pc5j)
(BRAWUKA-808). Cafe names remain ordinary text beside the static cup SVG;
this dependency patch does not change the renderer or runtime. Backend
real-Postgres/HTTP regressions run in `make -C api-service itest` (from repo root).
After an authorized release, inspect the running container's image digest and
`/app/node_modules/next/package.json`; a main commit, health response or
`APP_VERSION` alone does not prove the installed version or full source revision.

## Commands

```bash
npm run dev            # next dev (Turbopack)
npm run build          # production build
npm run lint           # eslint
npm run typecheck      # tsc --noEmit
npm run test:unit      # vitest component contract tests (tests/components/**)
npm run test:devops    # vitest devops/infra contract tests (tests/devops/**)
npm run test:e2e       # playwright deterministic E2E smoke tests
npm run verify         # full static/type/lint/i18n/structure/build/bundle gate
npm run analyze        # bundle analysis (Next 16 diagnostics)
npm run check:bundle   # verify bundle chunk size budgets
npm run lhci           # lighthouse CI runs against production build
```

## Next.js 16 notes (read before editing)

The bundled docs at `node_modules/next/dist/docs/` are the source of truth
for this Next.js version. Breaking changes that matter here:

- Turbopack is default for dev and build; no custom webpack config.
- `params`/`searchParams`/`cookies`/`headers` are async — always `await`.
- `revalidateTag(tag)` now requires a cacheLife profile as second argument.

## MapKit JS

Apple MapKit JS loads from the Apple CDN via `<script>` — there is no npm
package. All map components must be client components. The creation search tab
uses `/api/mapkit-token`; configure `APPLE_MAPKIT_TEAM_ID`,
`APPLE_MAPKIT_KEY_ID`, and `APPLE_MAPKIT_PRIVATE_KEY` before enabling Apple
provider search in production. Map-pin creation remains deferred.
