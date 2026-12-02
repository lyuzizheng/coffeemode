# CoffeeMode Agent Entry Point

This file contains repository-wide invariants only. Detailed agent procedure lives
under `.agents/`.

## Start

1. Run `.agents/scripts/preflight.sh`.
2. Follow the reading order in `.agents/README.md`.
3. Route the task through `.agents/ROUTER.md`.
4. For issue-driven implementation, follow `.agents/workflows/closed-loop.md`.

## Source ownership

- Product, API, data, UI, and testing truth: `docs/specs/`.
- Accepted architecture rationale: status-bearing `docs/adr/` records.
- Current phase, blockers, and implementation plan: `docs/agent/`.
- Agent rules, workflows, skills, and deterministic gates: `.agents/`.
- Codex role/model/sandbox bindings: `.codex/`; these must point back to
  `.agents/` and must not restate the workflow.

Resolve conflicts through `docs/STRUCTURE.md`. The harness must never own product
priorities or decisions.

## Rules

- Make the smallest complete change and preserve unrelated work.
- Build shared behavior as segregated, reusable service components with clear
  module boundaries (e.g. the prompt queue, the rate limiter): feature code
  composes them, never embeds or duplicates them. No duplicated logic, no
  cross-feature coupling — the repo is expected to grow large (DG91).
- Product parameters (thresholds, TTLs, caps, limits) live in typed config
  files under `web/config/`, read through helpers (and loaded by
  `api-service/config/product.go` in Go) — never hardcoded or scattered through
  feature code (DG107).
- Go backend work under `api-service/` follows `.agents/rules/go-backend.md` and
  `api-service/docs/ARCHITECTURE.md`, gated by `make -C api-service ci` (plus
  `make -C api-service itest` for SQL/DB changes).
- Never bypass a failing gate; fix the root cause.
- One production-code writer per change. Reviewers do not author the patch;
  who holds the review gate when the designated reviewer agent is unavailable
  is defined in `.agents/workflows/review-code.md` §Review authority, and the
  substitution must be recorded with its own evidence on the issue thread.
- Run the narrowest test that proves the change, then the relevant package gate.
- Database migrations, embedded SQL, and DB-backed flows require the real-Postgres
  gate defined in `docs/specs/0003-testing-and-ci.md`.
- Any change to `docs/`, `.agents/`, `.codex/`, this file, or the CI/harness
  authority requires `.agents/scripts/docs-review-packet.sh <base>` and an
  independent verdict using `.agents/docs-semantic-review.md`.
- Always create a PR after completing a development cycle and follow the
  closed-loop workflow (`.agents/workflows/closed-loop.md`) until the PR is
  ready to merge. Do not merge without explicit authority.
- If no GitHub PR template exists, the PR body must include `## Context`.

## Testing

- NEVER write unit tests after you write code.
- In `web/`, the single unit-test exception is the component-contract family
  `web/tests/components/**` (rendered-component regressions, BRAWUKA-716/719):
  it runs via `npm run test:unit` (`vitest run tests/components`) as a blocking
  `application-static` step in CI. Do not add `*.test.*` files in `web/` outside
  `web/tests/components/**` and `web/tests/devops/**`.
- Highly prefer E2E and real-DB integration tests over mocked unit tests. Use
  them to verify complex features work. At the end of E2E tests, produce a
  verifiable and repeatable artifact.
- If you must test a system in isolation, FIRST write all the ways it could
  fail, THEN write the code.
- Backend verification lives in the Go real-Postgres / real-HTTP integration
  suites (`api-service/tests/integration/**`, run via `make -C api-service itest`
  and `make -C api-service itest-cover`) and infra/devops contract suites
  (`web/tests/devops/**`, run via `npm --prefix web run test:devops`) — these
  are server-side E2E, not unit tests. Browser E2E lives in
  `web/scripts/e2e-smoke.mjs` (`npm run test:e2e`).

## Secret scanning

- Pre-commit hook: `.pre-commit-config.yaml` runs `gitleaks protect --staged` on
  every commit. Install once per clone with `.agents/scripts/setup-hooks.sh`
  (requires `pre-commit` and `gitleaks` on PATH).
- CI: `.github/workflows/ci.yml` runs an incremental `gitleaks detect` on every
  push/PR; `.github/workflows/secret-scan.yml` runs a full-history scan weekly.
- GitHub Secret scanning and Push protection are enabled on the repository.
- Allowlist lives in `.gitleaks.toml` — only placeholders, `*.example` files,
  and test fixtures may be added; never disable a rule globally to silence noise.

## Structure and scale

- Canonical numbers live in `docs/specs/0009-code-quality-and-module-boundaries.md`
  §3; the machine mirror is `web/structure.config.mjs` (enforced by
  `npm run check:structure` from `web/`). This file states behavior only and
  MUST NOT fork those numbers.
- A commit that pushes any file past a hard threshold MUST complete the split
  inside the same commit (Extract Module / Extract Function / Parameter Object /
  Split by concern, per 0009 §4). NEVER "add one more line" to an already
  oversize (god) module, and NEVER defer the split to a follow-up.
- The 2nd occurrence of the same logic MUST be extracted to a helper; a repeated
  shape MUST become a factory/composition function with differences as
  parameters — never a copied structure (0009 §5).
- New abstractions MUST name the pattern (Factory / Strategy / Adapter / Facade /
  DI) and the rejected alternative in the PR; single-use abstractions are
  rejected (0009 §6).
- Oversize files ship only via a `[STRUCT-EXEMPT]` issue plus a ratchet entry
  (0009 §7). Reviewers reject unregistered over-threshold changes.
