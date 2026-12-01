# 0003. Testing and CI

## Goal

Define the canonical test layers, gate selection, and CI behavior for CafeMood
without making unrelated packages or external services part of every change.

## Status

Accepted

## Stable decisions

### Test layers

| Layer | Tool | Proves |
| --- | --- | --- |
| Type | `tsc --noEmit` | Type contracts compile |
| Component contract | `npm run test:unit` (Vitest + React Testing Library, `tests/components/**` only, jsdom) | Rendered component behavior for the surviving contract family (BRAWUKA-716; `--passWithNoTests`, so an empty family stays green) |
| Real DB | Vitest + local Postgres/PostGIS | Migrations, SQL, triggers, transactions, and stored state |
| Staging journey | `scripts/devops/run-staging-journey.sh` against a runner-local PostGIS Postgres (auth rows seeded in the same DB) | User journeys against a real Postgres, in per-suite scratch databases (spec 0010 §4) |
| Agent QA | Multica autopilot + ego-browser on <staging-site-host> | Exploratory real-browser user journeys on staging; report + defect filing, never a merge gate |
| Browser/manual | Playwright or an inspected local build | User-visible route and interaction behavior |
| Visual comparison | Playwright screenshots with reviewed baselines | Optional visual regression evidence; non-blocking until a baseline policy is accepted |

### Test policy

- CI never depends on live backend services, provider keys, private data, or live
  LLM calls.
- Fixtures only ever write test databases; the dev database is owned by
  `check:visual`, never seeded (fail-closed guard: `assertSafeSeedTarget` in
  `web/scripts/lib/test-db-policy.mjs`, shared by `web/tests/helpers/db.ts` and
  the script-side seeders, cleanup via
  `web/scripts/clean-dev-fixtures.mjs --apply`; override with
  `ALLOW_SEED_DEV_DB=1`).
- Staging-bound suites never write the shared staging business schema: each
  provisions a scratch database (`{prefix}{pid}_{uuid}`, template-cloned,
  dropped in `afterAll`) and the run sweeps orphans via
  `web/scripts/cleanup-stale-test-dbs.mjs --apply`. Isolation rules and the
  `ALLOW_REMOTE_INTEGRATION_DB=1` opt-in are canonical in spec 0010 §4.
- Agent QA never gates merges; deterministic failures file defects
  automatically, LLM-semantic failures require two consecutive rounds before
  filing.
- Test sessions: component-contract suites mint identity with `web/tests/helpers/auth.ts:fakeJwt`
  while integration suites drive real handlers (`web/tests/helpers/http-client.ts` programs the
  `get-user` mock per simulated identity); staging journey suites acquire real sessions
  non-interactively (Admin API test user + password grant). The full auth
  policy and the `service_role` boundary are canonical in spec 0010 §3.
- Map and external-service tests use static fixtures or the POI seam (spec 0008 §5: the worker transport is mocked, Postgres/MinIO stay real).
- Tests encode intended contracts, not the current implementation.
- A bug fix adds a regression test that fails on the reproduced defect when the
  affected boundary is testable.
- Only real Postgres proves SQL semantics. Changes to migrations, embedded SQL,
  triggers, transactions, or DB-backed flows require `npm run test:integration`
  against real Postgres/PostGIS and assertions on returned and stored state.
- User-visible behavior requires browser/manual evidence. Automated pixel
  comparison is optional and non-blocking until canonical baselines exist.

### Relevant local gates

| Changed area | Required local gate |
| --- | --- |
| `web/` logic/UI | focused test, then `cd web && npm run verify` |
| `web/db/`, `web/lib/`, DB-backed routes or integration suite | web gate plus `cd web && npm run test:integration` |
| `image-service/` | `npm run typecheck` in `image-service/`; storage-boundary changes also `cd web && npm run test:integration:images` (real MinIO via docker compose) |
| `web/lib/images/` | web gate plus `cd web && npm run test:integration:images` |
| `poi-service/` | `npm run typecheck` in `poi-service/` |
| docs, `.agents/`, `.codex/`, CI authority | preflight + harness self-test + required independent semantic review |

Risk and independent-review requirements are defined only in
`.agents/workflows/development-cycle.md`.

### Commands

```text
web: npm run typecheck, lint, check:structure, check:duplication, check:file-size, check:i18n, build, check:bundle, check:buckets, gen:buckets, check:cache-rules, gen:cache-rules, verify, lhci
web component tests: npm run test:unit (vitest run tests/components --passWithNoTests — scoped so RUN_INTEGRATION-gated suites stay out; an empty family is a legal state, not a failure)
web real DB: npm run db:migrate, npm run test:integration, npm run test:integration:journey, npm run test:integration:http, npm run test:integration:images, npm run test:integration:all, npm run test:coverage:integration
web browser smoke: npm run test:e2e (Playwright MVP smoke suite), npm run lhci (Lighthouse CI performance budgets), npm run check:visual (local visual render evidence)
web browser auth E2E: npm run test:e2e:auth (browser-level OAuth: provider start with the state cookie + CSP form-action + PKCE, synthetic callback, sign-out with the auth service up and down, account switch, allowlist revocation; needs a production build and a Postgres/PostGIS database; AUTH_E2E_ONLY=<check> selects one check), npm run test:e2e:auth:mutations (reintroduces the four regressions the suite exists for and requires each to fail the owning check), npm run test:smoke:auth:staging (the same start checks against a deployed origin, stopping at the provider consent page; needs CF_ACCESS_CLIENT_ID / CF_ACCESS_CLIENT_SECRET)
services: npm run typecheck, lint, check:file-size, check:suppressions
staging journey: STAGING_DATABASE_URL=<postgres with CREATEDB> scripts/devops/run-staging-journey.sh --suite <journey|http|db|all> (migrations via web/scripts/migrate.mjs, auth_* schema check, cleanup via web/scripts/cleanup-stale-test-dbs.mjs --apply)
agent harness: .agents/scripts/preflight.sh, .agents/scripts/harness-self-test.sh, .agents/scripts/check-runtime-pins.sh
```

### CI design

`.github/workflows/ci.yml` runs on every pull request and push to `main`.
`.agents/scripts/classify-ci-paths.sh` classifies the base/head diff, then stable
jobs run only when relevant. Every tracked path matches exactly one rule in that
classifier — including the deliberately ungated families (`database-data/`,
repository hygiene files), which carry an explicit empty arm
so "no gate" is a recorded decision rather than an omission. A path that holds a
`RUN_INTEGRATION=1` suite, or that such a suite reads, sets `integration=true` —
inside `web/tests/**` that is the default for every non-test file, because a
suite can reach a fixture by static import, dynamic import, or an `fs` read by
path and no import-based rule covers the last two; the allowlist that keeps
`*.test.ts(x)` files unit-only matches test files alone (BRAWUKA-206).
`.agents/scripts/check-ci-classification.sh` runs on every PR (cheap: no
dependency install) and derives the out-of-tree set from the sources, the
registered suites, and the import closure rooted at them — failing on a specifier
it cannot resolve instead of shrinking the set quietly — while asserting over the
tracked files that every non-test path under `web/tests/**` is gated regardless of
how it is reached. It fails when a new gated test file, a new path family, an
ungated harness file, or a registered suite the coverage ratchet does not measure
appears without a routing decision, or when a unit-only path starts scheduling the
DB-backed gate:

- `application-static`: `web/` changes (typecheck, structure guard — file/function budget, duplication budget, layer boundaries, exemption ratchet — route guard (`npm run check:guards`, apiRoute/origin allowlists), generated-artifact freshness (`npm run check:buckets`: re-renders `web/lib/api/rate-limit-buckets.generated.ts` from `web/config/rate-limits.yaml`; `npm run check:cache-rules`: re-renders `deploy/dokploy/cache-rules.json` from `web/config/app.yaml` `seo.shellCache` — both compare in memory and fail on a byte difference without rewriting the file), lint, i18n key parity, component unit tests (`npm run test:unit`, `tests/components/**`), build, bundle budget check, bundle analysis, PWA validation);
- `application-e2e`: `web/` changes (build, Playwright E2E smoke suite, and Lighthouse CI performance budgets against seeded fixtures) — runs in parallel with `application-static`;
- `auth-e2e`: `web/` and auth-boundary changes (build, then `npm run test:e2e:auth`): the browser-level OAuth suite — a production build behind a local HTTPS terminator, the real auth service, a real `postgis` database, and a fake Google that replaces only the consent navigation and the server-side token exchange. It covers the provider start (state cookie, CSP `form-action`, PKCE), the synthetic callback, sign-out with the auth service up and down, account switch, and allowlist revocation. The `auth-e2e-mutations` job runs the same suite against four deliberately reintroduced regressions and is `workflow_dispatch`-only because each mutation rebuilds the bundle;
- `integration-gate`: DB/SQL-capable web boundaries and shared-package changes — runs real Postgres DB tests (`npm run test:integration`), real Postgres user-journey tests (`npm run test:integration:journey`), real Postgres HTTP lifecycle tests (`npm run test:integration:http`), and real MinIO/R2 image round-trip (`npm run test:integration:images`) sequentially on one `postgis` service + `docker compose up minio` (merged for efficiency; was `integration-gate` + `images-integration-gate`), then the real-DB coverage ratchet (`npm run test:coverage:integration`) against the same live stack. Branch protection that still requires the legacy `images-integration-gate` name should migrate to `integration-gate` + `ci-gate` (see migration note below);
- `image-service-gate`: image-service and shared-package changes (typecheck, structural lint, file budget, exemption ratchet, deploy config guard);
- `poi-service-gate`: poi-service and shared-package changes (typecheck, structural lint, file budget, exemption ratchet);
- `ci-gate`: always aggregates selected job results.

Post-merge verification lives outside the PR gates: the `staging-journey`
workflow (`.github/workflows/staging-journey.yml`) runs
`scripts/devops/run-staging-journey.sh` on `push` to `main`, nightly, and on
`workflow_dispatch`, serialized by `concurrency: staging-journey`
(`cancel-in-progress: false`) with secrets scoped to the GitHub Environment
`staging`. It verifies the merge commit against a runner-local PostGIS
Postgres (`postgis/postgis:16-3.4`, BRAWUKA-525) plus a seeded
smoke check — not the deployed staging stack: the deployed app and the staging
app database are verified by the deploy path's `smoke-test.sh` (spec 0005
§CI/CD), never by this workflow. It never gates a merge, and a staging outage
must never block a PR. Production promotion additionally requires a green
`staging-journey` run on the promoted commit plus manual owner approval — the
boundary is canonical in spec 0010 §5, the release mechanics in spec 0005.

The component job names remain stable so existing branch protection receives a
reported success or skipped result on every PR. `ci-gate` is the preferred single
required context after repository protection is migrated. The `images-integration-gate`
was merged into `integration-gate` for efficiency — if a branch protection rule still
lists `images-integration-gate` as required, update it to `integration-gate` (or to
`ci-gate` alone) before removing the legacy name; new PRs need no migration.

The old separate workflows and the PR `visual-gate` are removed. The visual job
had no pixel baseline, duplicated install/build work, and could block indefinitely
while installing Chromium. Local browser evidence remains available through
`npm run check:visual` for UI work — it boot-checks the route matrix and scores
every rendered text sample against the spec 0002 WCAG AA thresholds (body
>= 4.5:1, large >= 3:1) from the browser's painted bytes, so a token or class
misuse that only exists on a page is caught there rather than in CI
(BRAWUKA-219). No token-pair unit proof survives in CI (the
`design-tokens-contrast` suite was deleted with the mocked layer) — contrast
is proven only by the `check:visual` painted-byte audit via
`web/scripts/lib/contrast-audit.mjs`.

### Browser-level auth regression suite

Two auth regressions reached the owner because every probe before them was a
server-side request: the OAuth state cookie was dropped on the browser-facing
sign-in hop (BRAWUKA-1110) and CSP `form-action 'self'` blocked the provider
redirect (BRAWUKA-1116). Neither is visible to `fetch`/`curl`; both need a
browser that submits the real form and follows the real redirect.

`npm run test:e2e:auth` (`web/scripts/auth-oauth-e2e.mjs`) runs a production
build behind a local self-signed HTTPS terminator, the real `auth-service`
process, a real Postgres and a fake Google that replaces exactly two
boundaries: the browser's navigation to the consent page (Chromium's
`--host-resolver-rules` maps the host to a loopback stub) and the service's
server-side token exchange (`google-fetch-shim.mjs`). The HTTPS origin is not
cosmetic: the `__Secure-` cookie contract only exists there, and a plain-http
harness would accept a deletion that production rejects.

Checks, each selectable with `AUTH_E2E_ONLY`:

| Check | Proves |
| --- | --- |
| `start` | the form reaches `accounts.google.com` with `client_id`, `redirect_uri=<origin>/auth/callback`, `state` and a PKCE S256 challenge, the `__Secure-cm_auth.state` cookie is stored (Path=/, HttpOnly, Secure), and no CSP `form-action` violation fired |
| `complete` | the callback writes `auth_user`, `auth_account`, `auth_session` and the profile row, stores the session cookie and renders the signed-in surface |
| `start-http-proto` | the staging origin condition: the POST carries `X-Forwarded-Proto: http` while the visitor is on `https` (ADR-0009), and `redirect_uri` still comes from the validated `Origin` header (the BRAWUKA-1113 class) |
| `signout` | every `__Secure-` session-cookie deletion written by the sign-out server-action response itself carries `Secure`, the session row is deleted, and the next request is anonymous — with the auth service up and down. The follow-up navigation is not sampled: its proxy deletion would mask a missing attribute on the action |
| `switch` | a second account gets a new `cm_viewer` cache key, and a valid `PersistedClient` planted in its context under the first account's owner id is deleted by the owner guard (`IDBObjectStore.delete` observed) before it can hydrate |
| `revoke` | revoking the allowlist row refuses the very next page request and API call (no cached "allowed") |
| `operator` | `beta-allowlist.mjs remove` deletes the live `auth_session` rows |

`npm run test:e2e:auth:mutations` reintroduces the five defects the suite
exists for — dropped state cookie, `form-action 'self'`, a sign-out deletion
without `Secure`, an admission decision that ignores a revoked row, and an
owner guard that hydrates a foreign account's cache — and fails unless the
owning check fails. It rebuilds the bundle per mutation, so it runs on
`workflow_dispatch` (`auth-e2e-mutations`) rather than on every PR.

`npm run test:smoke:auth:staging` runs the `start` checks against a deployed
origin and stops at the consent page; the local suite owns the callback. Staging
is behind Cloudflare Access, so it needs a service token
(`CF_ACCESS_CLIENT_ID` / `CF_ACCESS_CLIENT_SECRET`) and prints one pass/fail
line with no email address or secret.

### Runtime pins

`engines.node`, the `typescript` version, and each Worker's
`compatibility_date` are a declared, machine-checked contract, not a property of
whichever machine ran the install. `.agents/scripts/check-runtime-pins.sh` (in
preflight, and in the always-running `changes` CI job alongside the classifier
check — no dependencies, so it never self-skips) enforces:

- **Node floor**: `web/`, `poi-service/`, and `image-service/` each declare the
  same `engines.node` floor as a `>=MAJOR[.MINOR[.PATCH]]` range, and that major
  matches every workflow job that installs into a package, the `node:*` images in
  `docker-compose.yml`, and `web/Dockerfile`. The gate walks every file in
  `.github/workflows/` instead of naming one: each `node-version` is attributed
  to the package(s) that job installs into — its `defaults.run.working-directory`
  or a step's, the setup-node step's `cache-dependency-path`, a `cd <package>`
  inside the install step, or a manager dir flag (`npm --prefix <package>`,
  `pnpm --dir <package>`, `yarn --cwd <package>`) — and compared with that
  package's own floor. An install is any `npm`/`pnpm`/`yarn`/`bun` install verb
  (`ci`, `clean-install`, `install`, `i`, with flags and their values allowed
  between manager and verb) or a manager command carrying a frozen install flag
  (`yarn --frozen-lockfile`, `yarn --immutable`); `corepack` only enables the
  manager named after it, and tool
  runners that never fetch dependencies (`npx`, `pnpm dlx`, `yarn run`, `bunx`)
  do not count as installs.
  So workflows such as `staging-journey.yml` (and historically `nightly-recompute.yml`),
  which install in `web/` on schedule, cannot silently keep a stale Node major. A
  `node-version` the gate cannot attribute to a package, a job that installs into
  a package and pins no `node-version` at all, and a range the gate cannot read
  as a floor (a caret, a disjunction, `*`) each fail rather than passing as
  consistent. Known residuals, accepted and recorded here rather than left open:
  an install hidden behind a script wrapper (`run: node scripts/install-web.mjs`)
  or a composite/reusable action (`uses: ./.github/actions/...`) names no
  manager or directory the parser reads, so such a pin SKIP-passes — acceptable
  while the repo holds only plain-manager workflows. An expression-valued
  directory (`working-directory: ${{ inputs.dir }}`) resolves to no known
  package and fails closed (BAD) instead.
- **TypeScript**: one declared range across the three packages, one version
  resolved in all three lockfiles, and the declared range's major equal to the
  resolved version's — so "aligned" is a property of the installed tree, not
  just of `package.json`. A deliberate fork must be recorded here first.
- **Worker runtime**: both `wrangler.toml` files pin a valid ISO
  `compatibility_date` that is not in the future. A future date does not fail the
  build; it silently adopts compatibility flags as Cloudflare ships them, which
  is exactly the drift the pin prevents. The two services are not required to
  share a date: image-service enables `nodejs_compat` (which needs
  `compatibility_date >= 2024-09-23` for v2 semantics) and poi-service does not.

`engine-strict` is deliberately **not** enabled. Measured on npm 11: an
unsatisfiable `engines` range without it is an `EBADENGINE` warning and `npm ci`
still exits 0. Enabling it would hard-fail a contributor's local install on an
older Node while changing nothing in CI, where the version is controlled — so the
pin is enforced by this gate instead of by the installer.

### Branch protection & PR review contract

Repository branch protection on `main` enforces stability without blocking automated agent delivery:

- **Required status checks**: `ci-gate` is the mandatory required check context with `strict: true`. Every pull request must be synchronized with the latest `main` branch HEAD and obtain a green `ci-gate` aggregate result before merging.
- **Administrator enforcement**: `enforce_admins: true` ensures administrator credentials cannot bypass the `ci-gate` requirement.
- **GitHub PR approvals**: `requiresApprovingReviews: false` (disabled). In the current Multica workspace environment, all agents push branches and author pull requests using the repository owner's GitHub credentials (`lyuzizheng`). Because GitHub strictly forbids PR self-approval (`Review Can not approve your own pull request`), enabling GitHub-native `required_approving_review_count` would structurally block all automated PR merges.
- **Review enforcement boundary**: Independent code review is enforced semantically and procedurally at Layer 2 within the Multica closed loop (`.agents/workflows/closed-loop.md` and `.agents/workflows/review-code.md`). An independent reviewer agent audits the cumulative diff and test gate evidence, delivering an explicit `Review verdict: APPROVED` on the Multica issue thread before merge authority is granted. Agents MUST NOT invoke `gh pr review --approve` on PRs created under the shared workspace credentials. Which agent holds the gate when the designated reviewer is unavailable is defined in `.agents/workflows/review-code.md` §Review authority; a substitute reviewer is still a non-author and must record its substitution and its own evidence on the issue thread.
- **Future upgrade path**: If GitHub-native approval enforcement (`required_approving_review_count: 1`) is introduced in the future, a dedicated GitHub App or bot account must first be provisioned for Reviewer & Architect so that the reviewer identity differs from the PR author identity.

### Agent harness

`.agents/scripts/preflight.sh` checks required sources, script syntax, spec shape,
links, planned slices, skill frontmatter, Codex bindings, changed-path
classification, runtime pins, CI structure, and the web structure guard (via
`.agents/scripts/check-structure.sh`, self-skipping when web dependencies are
absent).
`.agents/scripts/harness-self-test.sh` fault-injects those checks and verifies CI
path classification. Deterministic checks do not self-attest semantic correctness;
agent/docs/CI authority changes require independent semantic review.

### Structure gate

`cd web && npm run check:structure` runs four checks in parallel and exits
non-zero if any fails:

- **ESLint structural rules** (`web/eslint.config.mjs`): per-file and per-function
  line budgets, block nesting depth, positional parameter count, cognitive
  complexity, identical function bodies, and layer boundaries — `app/api` may not
  import the database driver or embed raw SQL, `components` may not import
  `lib/db` at runtime, `lib/db` may not import `components`. `npm run lint`
  reports the same rules, so a violation is never visible in only one gate.
- **Suppression ratchet** (`npm run check:suppressions`): the rule-level registry
  `web/eslint-suppressions.json` may only shrink. ESLint reads its own
  suppressions file, so without this check `npx eslint --suppress-all` would
  silence the structural rules in one command. The check compares the registry
  against the `eslintSuppressions` budget in `web/structure-baseline.json` (any
  growth fails), re-runs ESLint against a committed empty registry
  (`web/scripts/empty-suppressions.json`) to fail entries whose rule no longer
  fires, requires the `max-lines` exemptions to match the file-size registry
  exactly, and prints `suppressed violations: N (budget M)` so the frozen debt is
  visible in CI logs. Each Worker service runs the same script against its own
  registries (`npm run check:suppressions` = `web/scripts/check-suppressions.mjs --root .`
  in `poi-service/` / `image-service/`) with identical assertions; their
  baselines carry no `files` size registry, so a service `max-lines`
  suppression can never satisfy the parity check — Workers register zero
  file-size exemptions.
- **`npm run check:duplication`**: jscpd over hand-written code with the budget in
  `.jscpd.json`; tests, generated output, and the archived apps are excluded.
- **`npm run check:file-size`**: per-file budgets plus the grandfathered registry
  in `web/structure-baseline.json` — a listed file may shrink but never grow, a
  listed file that shrank below its recorded count fails until the registry's
  `lines` is lowered to match (the registry is down-only too, so the ceiling
  actually tightens), an unlisted file over budget fails, and an exemption
  without a file fails.

Both registries are only-shrink and are read by the checks above, never by
`web/eslint.config.mjs` (no rule is switched off by path): file size lives in
`structure-baseline.json.files`, rule-level exemptions live in
`eslint-suppressions.json` with their budget alongside. Granting an exemption
therefore edits both files in one commit and is visible in review.

Thresholds are single-sourced in `web/structure.config.mjs`; policy, pattern
selection, and the exception process are canonical in the code-quality and
module-boundaries spec (`0009`). Pre-existing violations live in
`web/eslint-suppressions.json` (ESLint bulk suppressions), so new code is held to
the full rules while existing debt stays recorded and prunable with
`npx eslint --prune-suppressions`. The `application-static` job runs this gate
as a blocking step and `.agents/scripts/check-ci-workflow.sh` fails preflight if the
step disappears from `ci.yml`. Locally, `.agents/scripts/preflight.sh` runs it
through `.agents/scripts/check-structure.sh`, which self-skips when
`web/node_modules` is absent (docs-only jobs, harness self-test fixture); CI is
authoritative.

### Coverage gate

Unit tests were retired in BRAWUKA-682 (owner directive: E2E is the sole
testing mechanism) — the `npm test`/`test:coverage` scripts, the v8 unit
ratchet, and all mocked `*.test.*` suites under `web/tests/**` (outside
`integration/` and `devops/`) and `*/tests/` in the workers are deleted.
The one surviving exception is the component-contract family
`web/tests/components/**` (BRAWUKA-716): `npm run test:unit`
(`vitest run tests/components --passWithNoTests`, jsdom) runs it as a blocking
`application-static` step, and `.agents/scripts/check-ci-workflow.sh` fails
preflight if that step is deleted from `ci.yml`. The directory is an allowed
location, not a mandated population: `--passWithNoTests` keeps the gate green
when the family is empty, so deleting a defunct contract test (PR #737 did)
never fails every `web/**` PR — the gate guards where such tests may live, not
how many exist. Coverage measurement survives only at the real-DB layer below.

`npm run test:coverage:integration` runs the registered
real-DB suites once more under the live Postgres/PostGIS + MinIO stack and
enforces its own floors — declared in `web/vitest.integration-coverage.config.mts`
and scoped to `web/lib/db/**`, the layer whose contract is SQL semantics. It runs
blocking in `integration-gate` (reusing the stack that job already starts) and
uploads `web/coverage-integration`; `check-ci-workflow.sh` fails preflight if the
step or its artifact is removed. Registration and measurement are the same
set: every file registered in a `test:integration:*` script must be measured
by this ratchet, and every file the ratchet measures must be reachable through
a registered script — `measured ⊆ registered` and `registered ⊆ measured`,
asserted by `.agents/scripts/check-ci-classification.sh` (BRAWUKA-341 closes
the two currently unregistered `RUN_INTEGRATION` files).

### Test maintenance contract

How tests evolve when features land (one writer per change, per `AGENTS.md`):

- New user trace → new row in `docs/agent/test-coverage.md` (§5 slice index
  must cover every READY slice) plus a proving test at the cheapest layer
  that can prove the contract: `integration` (real Postgres/HTTP) for
  server-side behavior, `browser` evidence (`npm run test:e2e` /
  `npm run check:visual`) when user-visible behavior changes, `component`
  only for a rendered contract that HTTP cannot reach. The mocked layer is
  retired — do not add `*.test.*` files outside `tests/integration/`,
  `tests/devops/`, and `tests/components/` (component contracts, run by
  `npm run test:unit`; see AGENTS.md §Testing).
  The row's proving files must exist and its gate cell must name a
  `web/package.json` script whose layer matches the row's declared layers —
  `.agents/scripts/check-coverage-matrix.sh` enforces this on every change
  (BRAWUKA-746). A row that is not backed by a runnable gate must say `manual`
  in the gate cell (it is then reported as unenforced) and be justified in §4;
  historical or deleted paths never belong in a §1 row.
- New production helper used by ≥2 suites → move it to `web/tests/helpers/*`
  (infra: `db`/`r2`; service: `auth`/`fixtures`) instead of duplicating it;
  helpers never embed product logic.
- New integration suite → provision via `provisionTestDatabase` and drop via
  `cleanupIntegrationDatabase` in `afterAll`; gate the file on
  `RUN_INTEGRATION` with `describe.skip` by default so a flagless run stays
  Docker-free, and register the file in the matching `test:integration:*` script
  (CI `integration-gate` runs only registered files) plus in
  `test:coverage:integration`, which the real-DB ratchet measures —
  `.agents/scripts/check-ci-classification.sh` fails when the two disagree.
- New staging-affecting flow → extend `scripts/devops/run-staging-journey.sh`
  suites and `docs/devops/LIFECYCLE.md`, never point integration helpers at
  staging without `ALLOW_REMOTE_INTEGRATION_DB=1`.
- Bug fix → regression test that fails on the reproduced defect when the
  affected boundary is testable (real-DB for SQL, browser E2E for UI).


### Observability

Runtime observability is out of the test gate's scope but shares its
evidence discipline: search telemetry is emitted as structured stdout lines
(`search.telemetry`, five frozen fields) and shipped to Grafana Cloud Loki over
OTLP (BRAWUKA-613) per
[ADR-0005](../adr/0005-metrics-search-observability.md), which owns the
metric 口径, alert thresholds, dashboard spec, and the Stage 3 promotion
criteria. Telemetry fields are a frozen contract — changing them requires
amending the ADR, and they must never carry user content (`q`, coordinates,
`viewer_id`). No separate metrics pipeline is added without a second consumer.

### Appendix — Coverage traceability

The traceability matrix lives at `docs/agent/test-coverage.md` (S3 testkit-coverage-doc). It maps every user trace — login Apple/Google, session refresh (`web/proxy.ts`), cafe create, nearby list, detail, check-in lifecycle (create/edit/delete), likes, navigations, image upload/complete, POI search/resolve, 404 recovery, SEO (sitemap/OG), rate limiting — to `Trace × Spec × Layer (integration/component/browser) × Proving file × Gate`. Efficiency notes record no-duplication via `web/tests/helpers/*` and the infra (`db`/`r2`) vs service (`auth`/`fixtures`/`mocks`/`http-client`/`live-keys`) helper split; residual gaps (real OAuth provider round-trip and real Turnstile loop stay staging-manual; POI billing shape is Google-console-only) are listed there. The deterministic gate `.agents/scripts/check-coverage-matrix.sh` validates completeness (every `READY` slice has ≥1 row) and the map's references against the tree (BRAWUKA-746): backticked proving files in §1 rows and the §3 helper table must exist under the canonical roots, gate aliases must be `web/package.json` scripts, declared layers must equal the gate classes that run them, and non-runnable rows must carry the explicit `manual` marker (reported as unenforced) instead of reading as coverage. See §Acceptance criteria. It runs in preflight and is exercised by `.agents/scripts/harness-self-test.sh` fault injection.

## Acceptance criteria

- `npm run verify` remains the full web type/lint/i18n/build/bundle-budget gate, plus generated-artifact freshness: `npm run check:buckets` runs `scripts/generate-rate-limit-buckets.mjs --check` first, so a `web/config/rate-limits.yaml` edit without a re-run of `npm run gen:buckets` fails locally with the stale bytes left in place.
- A stale `web/lib/api/rate-limit-buckets.generated.ts` fails the `application-static` step `npm run check:buckets` without being rewritten, and deleting that exact `run:` line from `ci.yml` fails preflight (`.agents/scripts/check-ci-workflow.sh`, BRAWUKA-746). The same contract covers the CDN edge rule: a stale `deploy/dokploy/cache-rules.json` fails `npm run check:cache-rules`, and deleting that `run:` line fails preflight (BRAWUKA-821).
- Lighthouse CI enforces performance (>= 80 on cafe detail per spec 0001:1182), accessibility, best practices, and SEO budgets against seeded deterministic fixtures.
- The bundle budget measures the clean build output across all of `.next/static` against typed limits in `web/config/app.yaml`.
- Real Postgres remains required for DB/SQL behavior.
- `npm run test:coverage:integration` enforces the real-DB `web/lib/db/**` floors in `web/vitest.integration-coverage.config.mts` under `RUN_INTEGRATION=1`; removing that step or its uploaded report from `ci.yml` fails preflight.
- Each `integration-gate` step is pinned individually by exact `run:` command in `.agents/scripts/check-ci-workflow.sh`: deleting `npm run test:integration`, `test:integration:journey`, `test:integration:http`, `test:integration:images`, or `test:coverage:integration` from `ci.yml` fails preflight, and a shorter command never satisfies a longer one's requirement.
- The component unit suite is pinned by the same script: deleting the `npm run test:unit` step from `application-static` fails preflight (BRAWUKA-719).
- A changed path that holds (or feeds) a `RUN_INTEGRATION` suite schedules `integration-gate`; `.agents/scripts/check-ci-classification.sh` asserts this on every PR — non-test files under `web/tests/**` by default however they are consumed, import-reachable paths by closure, failing on a specifier it cannot resolve — and fails on any tracked path with no routing rule.
- The set of files registered in `test:integration:*` scripts equals the set
  measured by `test:coverage:integration` (`measured ⊆ registered` and
  `registered ⊆ measured`); `.agents/scripts/check-ci-classification.sh`
  asserts both directions on every PR.
- The `staging-journey` workflow runs `run-staging-journey.sh` on push to
  `main`, nightly, and on dispatch, serialized by its `concurrency` group with
  secrets scoped to the `staging` GitHub Environment; it is never a required
  PR check, and production promotion requires its green run on the promoted
  commit (spec 0010 §5).
- The traceability matrix's references are validated, not trusted
  (BRAWUKA-746): `.agents/scripts/check-coverage-matrix.sh` fails when a §1 row
  or §3 helper-table entry cites a backticked `.ts`/`.tsx`/`.mjs` proving file
  that does not exist under its canonical roots (a `*` glob must match at least
  one file), when a gate alias in a §1 row's gate cell is not a
  `web/package.json` script, or when a row's declared layers are not exactly the
  layer classes of the gates it names. A row whose gate cell carries the explicit
  `manual` marker (bare or backticked) is exempt from the runnable-proof checks
  and is reported as unenforced, so manual or historical evidence cannot read as
  CI coverage — non-runnable material belongs in §4 (residual gaps) prose, which
  is exempt. The validated sections are located by number (`## 1.`, `## 3.`) and
  validation is fail-closed: a section that is absent, renamed away or empty
  fails the gate instead of reporting an empty validation as success.
- All three packages declare the same `engines.node` floor as CI and the container images; `.agents/scripts/check-runtime-pins.sh` fails on any divergence, on a missing declaration, or on a floor it cannot parse.
- All three packages declare and resolve one TypeScript version; a per-package major bump fails.
- Both Workers pin a valid, non-future `compatibility_date`; removing it or pushing it into the future fails.
- CI emits stable required component checks but executes only relevant jobs.
- A docs-only change does not install application/service dependencies.
- A UI-only web change does not start Postgres.
- Browser/visual verification cannot hold a PR indefinitely.
- Agent/docs/CI changes run preflight, harness self-test, and independent semantic
  review.
