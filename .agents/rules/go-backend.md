# Go Backend Rules (`api-service/`)

Canonical, tool-neutral rules for working in `api-service/`. Product and API contracts stay in `docs/specs/`; service architecture and detailed coding standards live in `api-service/docs/ARCHITECTURE.md`, `api-service/docs/BACKEND_CODING_STANDARDS.md`, and `api-service/docs/CODE_CONVENTIONS.md`.

## Reading Order

Before editing `api-service/`, read:

1. `api-service/README.md`
2. `api-service/docs/ARCHITECTURE.md` and `api-service/docs/CODE_CONVENTIONS.md`
3. The target domain's `api-service/service/<domain>/README.md` (and `api-service/handler/README.md` for HTTP changes)
4. Relevant specs in `docs/specs/` and `docs/adr/0012-go-api-backend-extraction.md`

## Architecture & Conventions

- **Strict layering**: `handler -> service -> dal -> db`. `handler/` never imports `dal/` or `integration/`; `integration/` is called only from `service/`.
- **HTTP & JSON**: Cloudwego Hertz (`handler.WrapHandler`, `WrapCustomHandler`, `WrapCreatedHandler`) and `bytedance/sonic` via `api-service/util/json.go`. Never import `encoding/json` in production code.
- **Logging**: Always use `coffeemode-api/common/logger` (`logger.Ctx*` / `logger.Ctx*f`). Never call `hlog.*` directly outside `common/logger/` and `main.go`.
- **Async**: Always use `util/async.Go` or `util/async.GoWithTimeout` in `service/`. Never spawn raw `go func()` in `service/`.
- **Context keys**: Use typed private keys via `util/context.go` or `common/meta`. Never pass raw string keys to `context.WithValue` / `ctx.Value`.
- **Errors**: Return typed `*errs.APIError` from `common/errs` (1:1 parity with `web/shared/errors.ts` and Spec 0011 flat JSON envelope). Wrap DAL/DB errors with `util/dbutil.Wrap*`.
- **Database & migrations**: Use `pgx/v5` + `sqlc` (`api-service/dal/model/`). Never hand-edit `dal/model/`; edit `api-service/db/query/*.sql` and run `make -C api-service generate`. `api-service/db/migrations/` is the single source of truth for schema migrations (applied via `api-service/cmd/migrate`). Shipped `api-service/db/migrations/*.up.sql` files are immutable — add a new numbered migration for any schema change. Multi-table writes must use an explicit transaction (`Begin` -> `WithTx(tx)` -> `Commit`).
- **File size budget**: Keep production `.go` files ≤400 lines (matching `docs/specs/0009-code-quality-and-module-boundaries.md` §3); split by concern in the same commit if a file approaches the limit.
- **Product config**: Read thresholds, TTLs, and rate-limit buckets from `config.ProductConfig` (`web/config/app.yaml`, `web/config/rate-limits.yaml`), never hardcode them.
- **Service READMEs**: Every `api-service/service/<domain>/` package must maintain a concise `README.md` covering responsibilities, invariants, and side effects (enforced by `api-service/scripts/lint-comprehensive.sh`).

## Integration-First Testing & Verification Gates

- Run `make -C api-service ci` (`fmt-check`, `golangci-lint`, `scripts/lint-comprehensive.sh`, `go build ./...`, `go test -race -cover ./...`) before finishing any Go change.
- Prefer real-Postgres / real-HTTP integration tests (`api-service/tests/integration/`, suites `S0`–`S7`) over mocked unit tests for DB-backed flows, SQL queries, migrations, transactions, and auth/beta middleware.
- Run `make -C api-service itest` against real Docker PostGIS (`api-service/tests/integration/README.md`) for any change touching SQL, migrations, transactions, middleware, or HTTP handlers; use `make -C api-service itest-cover` to collect `GOCOVERDIR` integration coverage.
- Never bypass a failing gate or silence real bugs with `//nolint`; fix the root cause.
