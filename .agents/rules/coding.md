# Coding Rules

Canonical, tool-neutral coding rules for CoffeeMode. Product and API contracts
remain in `docs/specs/`; this file owns coding procedure and style only.

## Stack boundaries

- Active application code is split across:
  - `web/` — thin Next.js 16 frontend (UI, SSR, HeroUI v3, Tailwind v4,
    next-intl, and `/api/auth/[...all]` passthrough to `auth-service/`; zero
    runtime `pg` imports).
  - `api-service/` — standalone Go Hertz API backend owning all product
    `/api/*` endpoints, Postgres/PostGIS queries & migrations, R2/WebP uploads,
    POI client, and rate limiting (see `.agents/rules/go-backend.md` and
    `docs/adr/0012-go-api-backend-extraction.md`).
  - `auth-service/` — standalone Better Auth service (`docs/adr/0011-standalone-better-auth.md`).
  - `poi-service/` and `image-service/` — Cloudflare Workers.
- Do not introduce Shadcn, Radix, or Material. Follow
  `docs/specs/0002-design-system.md`.
- Clients call same-origin `/api/*` endpoints (product APIs proxied to
  `api-service/` via `API_SERVICE_URL`; auth proxied to `auth-service/` via
  `web/app/api/auth/[...all]/route.ts`); they never connect to Postgres directly.

## Style

- Read `web/README.md` and the task-relevant specs before writing code.
- Prefer early returns and shallow control flow.
- Use descriptive names; event handlers use a `handle` prefix.
- Prefer `const` and explicit types where they improve clarity.
- Use Tailwind classes rather than inline styles or one-off CSS files.
- Preserve accessibility on interactive elements.
- Comment why, not what. Do not add speculative abstractions, options, TODOs, or
  placeholders.

### Decidable structure checks

Pass/fail items for everyday decisions. Threshold numbers are owned by
`docs/specs/0009-code-quality-and-module-boundaries.md` §3 (machine mirror:
`web/structure.config.mjs`, enforced by `npm run check:structure` from `web/`);
this file mirrors them and MUST NOT fork them — change numbers only via the 0009
改数规则 (spec §3 + `structure.config.mjs` + `.jscpd.json` + this file, same PR).

- File ≤400 lines hard / ≤250 soft; function ≤80 lines; complexity ≤15;
  depth ≤4; params ≤5. A commit crossing a hard limit MUST split in the same
  commit (0009 §4). ❌ adding a 10-line branch to a 410-line file "to split later".
- No second copy: identical body ≥3 lines, or a block ≥5 lines / ≥50 tokens,
  MUST be extracted to a helper on its 2nd occurrence (0009 §5).
  ❌ pasting a coordinate check into a second route instead of sharing it.
- Repeated shape → factory/composition function with differences as parameters
  (0009 §5). ❌ cloning a whole handler skeleton and tweaking two fields.
- New abstractions name the pattern (Factory / Strategy / Adapter / Facade / DI)
  plus the rejected alternative; one call site is rejected unless the 2nd
  implementation is named (0009 §6). ❌ wrapping a single call in a class "for DI".
- One layer, one job: no runtime `pg` imports in `web/` (`web-runtime-no-pg`),
  no business/DB logic in `web/components`, and strict `handler -> service -> dal -> db`
  layering in `api-service/` (0009 §§1–2).
  ❌ importing `pg` in a Next.js page or putting SQL in a Go handler.

## Route handlers & API endpoints

- All product `/api/*` endpoints live in Go `api-service/` (`handler -> service -> dal`)
  and follow `.agents/rules/go-backend.md` (typed `*errs.APIError`, Spec 0011 flat
  JSON error envelope, rate-limit middleware configured from
  `web/config/rate-limits.yaml`).
- `web/app/api/` contains only the thin `/api/auth/[...all]` passthrough to
  `auth-service/`; do not add new product API route handlers in `web/`.
- Handle expected failures with early returns. Log unexpected failures safely and
  return 500 without exposing upstream bodies or secrets.
- Update the owning spec when a public route contract changes.

## Structure

- Module boundaries, size thresholds, split/extract rules, pattern selection,
  and exemptions live in `docs/specs/0009-code-quality-and-module-boundaries.md`.
  The `### Decidable structure checks` above mirrors the §3 numbers for daily
  use; threshold changes MUST sync this file in the same PR (0009 §3 改数规则).

## Tests

Follow `docs/specs/0003-testing-and-ci.md` and
`.agents/workflows/testing.md`. Tests encode the intended contract, not a buggy
implementation. Mocks cannot prove SQL or trigger behavior; use the real-Postgres
gate for those boundaries.
