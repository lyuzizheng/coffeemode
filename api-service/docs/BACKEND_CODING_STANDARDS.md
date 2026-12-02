# Backend Coding Standards (`api-service`)

Code-level implementation standards for CoffeeMode's Go API service. Read [ARCHITECTURE.md](./ARCHITECTURE.md) for package boundaries and startup order, [CODE_CONVENTIONS.md](./CODE_CONVENTIONS.md) for the lint-enforced quick reference, and the nearest `service/<domain>/README.md` for local side effects and invariants.

## Lint Priorities

Treat lint and review findings in this order:

1. Correctness, data safety, and concurrency hygiene (`-race`, row locking, transactions)
2. Architecture boundaries and Spec 0011 API contract parity
3. Maintainability and local readability (production `.go` files `<= 400` lines, `funlen <= 80`, `gocyclo <= 15`, `gocognit <= 20`)
4. Formatting and cosmetic style (`goimports -local coffeemode-api`, `gofmt -s`)

Never bypass a failing gate or silence a real bug with `//nolint`; fix the root cause. When a narrowly scoped `//nolint:<linter>` is genuinely warranted, include a concrete inline justification.

## Enums (`common/enums`)

Define shared domain string enums in `common/enums/enums.go` with typed constants and an `IsValid()` method:

```go
type CafeVisibility string

const (
	CafeVisibilityPublic  CafeVisibility = "public"
	CafeVisibilityPrivate CafeVisibility = "private"
)

func (v CafeVisibility) IsValid() bool {
	return v == CafeVisibilityPublic || v == CafeVisibilityPrivate
}
```

Never scatter raw enum string literals across handlers or services.

## Error Handling (`common/errs` + `util/dbutil`)

- **`common/errs`** is the single API error vocabulary matching `web/shared/errors.ts` 1:1.
- **`util/dbutil`** wraps all database errors so SQL details are logged internally and never leaked to clients, and provides shared `pgtype` conversion helpers (`util/dbutil/pgtype.go`: `ParsePgUUID`, `ParsePgUUIDOptional`, `IsUniqueViolation`, etc.):
  - `dbutil.Wrap(ctx, "Op.Step", err)` -> `errs.ErrDatabase`
  - `dbutil.WrapWithResult(ctx, "Op.Step", val, err)` -> `(val, nil)` or `(zero, errs.ErrDatabase)`
  - `dbutil.WrapNotFound(ctx, "Op.Step", val, err)` -> `(val, found, err)` distinguishing `pgx.ErrNoRows`
  - `dbutil.WrapWithNotFoundError(ctx, "Op.Step", "cafe", val, err)` -> `errs.NewNotFoundError("cafe")` on `pgx.ErrNoRows`
- **`util/validation`** centralizes shared input validation (including `util/validation/checkin.go` for check-in scores, timestamps, `max_stay`, and photo arrays) so handlers and services never duplicate parsing rules.
- Preserve error identity when adding context (`fmt.Errorf("load cafe: %w", err)`) and use static sentinel errors for reusable helper validation failures (`err113`).
- Never classify errors by matching substrings in handlers; return typed `*errs.APIError` from services and let `handler.MapServiceError` / wrapper helpers map them.

Layer expectations:

| Layer | Error Responsibility |
| --- | --- |
| `handler/` | Return typed errors from services; do not write ad-hoc error JSON directly when using wrappers |
| `service/` | Return canonical `*errs.APIError` for expected business/validation paths; wrap unexpected infra errors |
| `dal/` | Convert storage errors with `dbutil.Wrap*`; return explicit `(val, found, err)` instead of ambiguous `(nil, nil)` |
| `util/` | Export stable sentinel errors for reusable parse/validation failures |

## Logging (`common/logger`)

Always use `coffeemode-api/common/logger` — never `hlog.*` directly outside `common/logger/` and `main.go` (enforced by both `golangci-lint` `forbidigo` and `scripts/lint-comprehensive.sh`).

```go
logger.CtxInfo(ctx, "search.telemetry", zap.String("mode", mode))
logger.CtxInfof(ctx, "[service/cafes] created cafe id=%s", cafeID)
logger.CtxWarnf(ctx, "[handler] client error: code=%s", apiErr.Code)
logger.CtxErrorf(ctx, "[service/checkins] recompute failed: %v", err)
```

`logger.Ctx*` enriches structured Zap logs with `request_id` from `common/meta`. Never log secrets, raw session tokens, or upstream authorization headers.

## Context Keys (`util/context.go` & `common/meta`)

Never pass raw string literals to `context.WithValue` or `ctx.Value` (enforced by `revive` `context-keys-type` and `scripts/lint-comprehensive.sh`).

```go
// Standard context.Context — typed private keys via util helpers
ctx = util.WithAuthContext(ctx, authCtx)
authCtx, err := util.RequireAuthContext(ctx)

// Hertz *app.RequestContext — shared constants via util helpers
util.CtxSetAuthContext(c, authCtx)
authCtx := util.CtxGetAuthContext(c)
```

Always use checked type assertions (`val, ok := x.(T)`) so bad callers cannot panic the process.

## JSON Serialization (`util/json.go`)

Use `coffeemode-api/util` (backed by `github.com/bytedance/sonic`) for all JSON marshaling and unmarshaling in production code. Importing `encoding/json` in production code (outside `dal/model/` and `*_test.go`) is blocked by `scripts/lint-comprehensive.sh`.

```go
raw, err := util.MarshalToBytes(payload)
err := util.Unmarshal(raw, &target)
obj, err := util.UnmarshalToMap(raw)
str := util.ToJSONString(payload)
```

## Async Tasks (`util/async`)

Use `async.Go` or `async.GoWithTimeout` for fire-and-forget work in `service/` (panic recovery, `sync.WaitGroup` tracking, and duration logging):

```go
async.GoWithTimeout(ctx, "delete-unreferenced-photos", 10*time.Second, func(ctx context.Context) {
	if err := s.images.DeleteUnreferencedPhotos(ctx, photoIDs); err != nil {
		logger.CtxErrorf(ctx, "[service/cafes] photo cleanup failed: %v", err)
	}
})
```

Never spawn raw `go func()` in `service/`.

## Naming

Follow standard Go acronym casing for new symbols: `ID`, `URL`, `API`, `POI`, `JSON`, `HTTP`, `UUID` (not `Id`, `Url`, `Api`). Keep exported names concise and idiomatic to their package (`servicecafes.Service`, not `CafeServiceInterface`).

## Side Effects Checklist

Before completing any state-changing service method, verify:

- [ ] Multi-table writes run in a single transaction (`Begin` -> `WithTx(tx)` -> `Commit`, deferred `Rollback`).
- [ ] Row lock order is preserved (`cafe -> checkin`, ascending `cafe.id` on multi-cafe operations).
- [ ] `work_stats` is incrementally updated or recomputed inside the transaction when check-ins change.
- [ ] External R2 photo attach/cleanup runs **post-commit** (never holding a DB transaction open over network I/O), with rollback compensation if provisioning fails before commit.
- [ ] Unresolved `navigations` are auto-resolved on check-in/cafe creation where applicable.
- [ ] Prometheus business counters (`common/metrics`) and structured telemetry logs are emitted where required.
- [ ] Domain `service/<domain>/README.md` is updated if responsibilities or invariants changed.

## Anti-Patterns (Never Do)

| Don't | Do Instead |
| --- | --- |
| `hlog.CtxErrorf(...)` | `logger.CtxErrorf(ctx, ...)` |
| `go func() { ... }()` in `service/` | `async.Go()` / `async.GoWithTimeout()` |
| Import `dal/` or `integration/` in `handler/` | Call `service/` from `handler/` |
| Import `encoding/json` in production code | Use `util/json.go` (`bytedance/sonic`) |
| `context.WithValue(ctx, "key", v)` | Typed private key helpers in `util/context.go` |
| Hand-edit `dal/model/*.go` | Edit `db/query/*.sql` and run `make generate` |
| Edit shipped `db/migrations/*.up.sql` | Add a new numbered migration in `api-service/db/migrations/` |
| Return `fmt.Errorf(...)` for API errors | Return typed `*errs.APIError` from `common/errs` |
| Mutate `config.AppConfig` in `t.Parallel()` tests | Run sequentially or inject config/dependencies |
| Hold DB transactions open during R2/HTTP calls | Run upstream I/O before `Begin` or post-commit |
