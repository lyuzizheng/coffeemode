#!/usr/bin/env bash
# Classify changed repository paths into relevant CI jobs.
#
# Usage:
#   ... | classify-ci-paths.sh            # print the 5 gate flags for stdin paths
#   classify-ci-paths.sh --all            # force every gate
#   ... | classify-ci-paths.sh --strict    # same output, but exit 1 when any input
#                                          # path matched no rule (see "Rule coverage")
#
# Rule coverage (BRAWUKA-173): every tracked path must match exactly one rule
# below — including the deliberately ungated families, which get an explicit
# no-op arm instead of falling through silently. `--strict` turns a fall-through
# into a failure, and `.agents/scripts/check-ci-classification.sh` runs it over
# `git ls-files` on every CI run, so a new path family cannot ship without an
# explicit routing decision. A path that holds a `RUN_INTEGRATION=1` suite, or
# that such a suite consumes, MUST set `integration=true` — and inside
# `web/tests/**` that is the *default*, not something each new harness file has
# to be added for: a suite's fixture can be reached by static import, dynamic
# import, or an `fs` read by path, so no import-based rule is complete there
# (BRAWUKA-206). The same self-check derives the import-reachable set from
# `web/package.json`, the test sources, and the vitest config, asserts it over
# the sources rather than the arms below, and fails on a specifier it cannot
# resolve instead of silently shrinking the set.
set -euo pipefail

application=false
integration=false
image_service=false
poi_service=false
docs=false

mode="classify"
case "${1:-}" in
  "") ;;
  --all) mode="all" ;;
  --strict) mode="strict" ;;
  *)
    echo "classify-ci-paths.sh: unknown argument: $1" >&2
    exit 2
    ;;
esac

mark_all() {
  application=true
  integration=true
  image_service=true
  poi_service=true
  docs=true
}

unmatched=()

if [[ "$mode" == "all" ]]; then
  mark_all
else
  while IFS= read -r path; do
    [[ -n "$path" ]] || continue
    case "$path" in
      .github/workflows/*|.agents/scripts/classify-ci-paths.sh)
        mark_all
        ;;
      web/AGENTS.md|web/CLAUDE.md)
        docs=true
        ;;
      AGENTS.md|.agents/*|.codex/*|docs/*|.github/ISSUE_TEMPLATE/*|.github/pull_request_template.md|.github/prompts/*|.windsurf/*|README.md)
        docs=true
        ;;
      packages/common/*)
        application=true
        integration=true
        image_service=true
        poi_service=true
        ;;
      # Structure-guard exemption ratchet (spec 0009 §7): web runs it inside
      # `check:structure`, and both Workers run the same script against their
      # own registries (`npm run check:suppressions`), so a change must re-run
      # all three gates (application + the two service gates) — same policy as
      # `web/structure.config.mjs` below.
      web/scripts/check-suppressions.mjs)
        application=true
        image_service=true
        poi_service=true
        ;;
      # Integration-gated web paths: real Postgres/PostGIS or real MinIO/R2.
      # `web/db/*`, `web/lib/*`, and `web/app/api/*`, `web/app/auth/*` are the layers the gated
      # suites exercise (`web/proxy.ts` owns the verified-user spoof strip the
      # handoff boundary suite drives via the real `proxy()` entry,
      # BRAWUKA-750); `web/shared/*` and `web/types/*` are the runtime modules
      # they import (same policy as `packages/common/*`); `web/config/*` is the
      # product configuration `web/lib/config.ts` loads at import time (rate
      # limits and budgets the HTTP suites assert on); `web/scripts/*` is gate and
      # migration machinery the suites invoke by path (`migrate.mjs`,
      # `cleanup-stale-test-dbs.mjs`), the same policy as repo-level `scripts/*`.
      # BRAWUKA-808's PNG suite also exercises the real cafe OG renderer.
      web/db/*|web/lib/*|web/app/api/*|web/app/auth/*|web/app/cafes/*/og-image/*|web/shared/*|web/types/*|web/config/*|web/scripts/*|web/package*.json|web/proxy.ts)
        application=true
        integration=true
        ;;
      # The gated suites plus the harness they are known to read:
      # `web/tests/integration/*` are the suites, `helpers/*` and `fixtures/*`
      # their harness, `devops/*` and `db-helpers.test.ts` carry their own
      # `RUN_INTEGRATION` cases, `setup.ts` runs ahead of every suite (vitest
      # `setupFiles`), and `mocks/*` is reached through the `server-only` alias.
      # This arm is matched before the unit-only allowlist below so a gated
      # suite nested in a unit-only family cannot fall through to it.
      web/tests/integration/*|web/tests/helpers/*|web/tests/fixtures/*|web/tests/devops/*|web/tests/mocks/*|web/tests/db-helpers.test.ts|web/tests/setup.ts)
        application=true
        integration=true
        ;;
      # Unit-only test files (explicit allowlist): a `*.test.ts(x)` here outside
      # the gated arm passes without Postgres, so scheduling the DB-backed gate
      # for it would only cost CI minutes. Matched by test-file pattern, not by
      # directory, so a *non-test* file dropped into one of these families stays
      # in the fail-safe default arm below instead of inheriting unit-only
      # (BRAWUKA-206 review). Four levels covers the deepest suite in the tree;
      # anything deeper falls to the default, which is the safe direction.
      web/tests/*.test.ts|web/tests/*.test.tsx|web/tests/*/*.test.ts|web/tests/*/*.test.tsx|web/tests/*/*/*.test.ts|web/tests/*/*/*.test.tsx|web/tests/*/*/*/*.test.ts|web/tests/*/*/*/*.test.tsx)
        application=true
        ;;
      # Fail-safe default for the rest of the test tree: anything under
      # `web/tests/**` that is neither a gated suite nor a unit-only test file is
      # harness — a fixture, helper, snapshot, or data file some suite reads.
      # A suite's result is only proven where the suite runs, and a fixture can
      # be reached by static import, dynamic import, or an `fs` read by path, so
      # no import-based rule can be complete here. Gating the whole family by
      # default makes the failure direction safe: a new harness file starts
      # `integration-gate` immediately instead of landing ungated, and
      # `.agents/scripts/check-ci-classification.sh` asserts the same property
      # over every tracked non-test file under `web/tests/**`.
      web/tests/*)
        application=true
        integration=true
        ;;
      # Structure-guard config (spec 0009): its LIMITS/STRUCTURE_RULES are
      # imported by web's linter and both Worker-service linters alike, so a
      # threshold change must re-run all three gates (application +
      # the two service gates).
      web/structure.config.mjs)
        application=true
        image_service=true
        poi_service=true
        ;;
      web/*)
        application=true
        ;;
      # Repo-level structure-guard config (spec 0009): `application-static` reads it
      # through `npm run check:structure`, and nothing else does.
      .jscpd.json)
        application=true
        ;;
      image-service/*)
        image_service=true
        integration=true
        ;;
      # Standalone auth service (BRAWUKA-1082): its own Node package, real-DB
      # tests, and the image both environments deploy.
      auth-service/*)
        integration=true
        ;;
      # Standalone Go API service (Epic #827): its own Go module, quality gates,
      # and Postgres/PostGIS-backed API surface.
      api-service/*)
        integration=true
        ;;
      poi-service/*)
        poi_service=true
        ;;
      # Agent-QA harness (BRAWUKA-408): deterministic, non-LLM scaffold an
      # agent-QA run uses (Access injection, session bootstrap, personas,
      # ledger, allowlist guard, quotas, cleanup) plus its unit tests — the
      # same convention as the deploy/devops helpers below: harness-side, so
      # it rides `integration=true` rather than the `application` gate.
      # (BRAWUKA-503: the password-grant journey helper it once reached was
      # deleted; nothing under web/ statically imports this core anymore, so
      # the closure check in `check-ci-classification.sh` §4b no longer sees
      # it — the `integration=true` routing stays as harness convention, the
      # same as the deploy/devops helpers below.)
      scripts/agent-qa/*)
        integration=true
        ;;
      # Dokploy deployment definitions and the devops forwarders they ship with
      # delegate to `scripts/devops/*` (already integration-gated); the compose
      # stacks define the environments the DB-backed suites run against.
      # Shared file-budget guard for both Workers (spec 0009): each service's
      # `check:file-size` executes it, so a change must re-run both service gates.
      scripts/check-service-file-size.mjs)
        image_service=true
        poi_service=true
        ;;
      deploy/*|docker-compose.yml|scripts/*)
        integration=true
        ;;
      # Secret-scanning config: `.gitleaks.toml` is read by the `secret-scan` job
      # in `ci.yml` and by `secret-scan.yml`; `.pre-commit-config.yaml` is the
      # local hook manifest. Neither is a product gate input, but both must be
      # classified so `check-ci-classification.sh` does not flag them.
      .gitleaks.toml|.pre-commit-config.yaml)
        ;;
      # Explicitly ungated — no product code, script, or gate input reads these.
      #   database-data/
      #       raw dataset snapshot with no reader in this repository
      #   .gitignore, .DS_Store
      #       repository hygiene files
      database-data/*|.gitignore|.DS_Store|*.DS_Store)
        ;;
      *)
        unmatched+=("$path")
        ;;
    esac
  done
fi

printf 'application=%s\n' "$application"
printf 'integration=%s\n' "$integration"
printf 'image_service=%s\n' "$image_service"
printf 'poi_service=%s\n' "$poi_service"
printf 'docs=%s\n' "$docs"

if [[ "$mode" == "strict" && ${#unmatched[@]} -gt 0 ]]; then
  printf 'classify-ci-paths.sh: %d path(s) matched no rule:\n' "${#unmatched[@]}" >&2
  printf '  %s\n' "${unmatched[@]}" >&2
  printf 'Add a case arm (an explicit empty arm records "intentionally ungated").\n' >&2
  exit 1
fi
