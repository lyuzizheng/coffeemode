# Code Conventions (`api-service`)

Quick-reference mapping of CoffeeMode Go API conventions to their automated enforcers (`.golangci.yml` and `scripts/lint-comprehensive.sh`).

## Automated Enforcement Matrix

| Area | Rule | Enforcer |
| --- | --- | --- |
| Formatting | `goimports -local coffeemode-api` + `gofmt -s` | `make fmt-check` / `.golangci.yml` |
| Logging | Use `coffeemode-api/common/logger`; never `hlog.*` outside `common/logger/` and `main.go` | `forbidigo` + `scripts/lint-comprehensive.sh` (#1) |
| Async goroutines | Use `util/async.Go` / `GoWithTimeout`; never raw `go func()` in `service/` | `scripts/lint-comprehensive.sh` (#2) |
| Layering | `handler/` must not import `dal/` or `integration/` | `scripts/lint-comprehensive.sh` (#3) |
| JSON | Use `util/json.go` (`bytedance/sonic`); never `encoding/json` in production code | `scripts/lint-comprehensive.sh` (#4) |
| Context keys | Typed private keys (`util/context.go`, `common/meta`); never raw string keys | `revive` (`context-keys-type`) + `scripts/lint-comprehensive.sh` (#5) |
| Service docs | Every `service/<domain>/` package must have a `README.md` | `scripts/lint-comprehensive.sh` (#6) |
| Parallel test safety | Tests calling `t.Parallel()` must not mutate global `config.AppConfig` | `scripts/lint-comprehensive.sh` (#7) |
| File size | Production `.go` files `<= 400` lines (split by concern in same commit) | Spec 0009 §3 / code review |
| Function size | `<= 80` lines and `<= 50` statements per function | `.golangci.yml` (`funlen`) |
| Complexity | Cyclomatic `<= 15`, cognitive `<= 20` | `.golangci.yml` (`gocyclo`, `gocognit`) |
| Duplication | Token threshold `100` | `.golangci.yml` (`dupl`) |
| Error hygiene | Check all errors/type assertions; use static sentinels or `%w`; no `nil, nil` returns | `.golangci.yml` (`errcheck`, `err113`, `nilnil`, `nilerr`) |
| HTTP & security | Close HTTP response bodies; no `gosec` issues | `.golangci.yml` (`bodyclose`, `gosec`) |
| Race safety | All unit tests must pass under `-race` | `make test-cover` / `make ci-test` |

## Do / Don't Quick Examples

### Logging

```go
// DO
logger.CtxErrorf(ctx, "[service/cafes] create failed: %v", err)

// DON'T
hlog.CtxErrorf(ctx, "create failed: %v", err)
```

### Layering & Service Calls

```go
// DO (handler -> service -> dal)
func GetDetail(ctx context.Context, c *app.RequestContext, req *dto.CafeDetailRequest) (*dto.PublicCafeDetail, error) {
	return handler.HandleServiceCallWithReq(ctx, "get cafe detail", req, servicecafes.GetService().GetDetail)
}

// DON'T (handler calling dal directly)
q := model.New(postgres.GetPool())
```

### Error Handling

```go
// DO
if !visibility.IsValid() {
	return nil, errs.NewValidationError("visibility must be public or private")
}
row, found, err := dbutil.WrapNotFound(ctx, "cafes.GetByID", res, queryErr)

// DON'T
return nil, fmt.Errorf("invalid visibility: %s", visibility)
```

### JSON

```go
// DO
body, err := util.MarshalToBytes(payload)

// DON'T
body, err := json.Marshal(payload)
```

### Context Keys

```go
// DO
ctx = util.WithAuthContext(ctx, authCtx)
authCtx, err := util.RequireAuthContext(ctx)

// DON'T
ctx = context.WithValue(ctx, "auth_context", authCtx)
```

### Async Tasks

```go
// DO
async.GoWithTimeout(ctx, "refresh-session", 5*time.Second, func(ctx context.Context) {
	_ = s.repo.ExtendSessionExpiry(ctx, token, newExpiry)
})

// DON'T
go func() {
	_ = s.repo.ExtendSessionExpiry(ctx, token, newExpiry)
}()
```

## Running Checks Locally

```bash
make -C api-service fmt          # Format with goimports + gofmt
make -C api-service lint         # golangci-lint + scripts/lint-comprehensive.sh
make -C api-service lint-fix     # Auto-fix formatting and fixable lint issues
make -C api-service ci           # Full static quality + race-enabled unit test gate
make -C api-service itest        # Black-box integration suite (S0-S7) against real PostGIS
make -C api-service itest-cover  # Integration suite with GOCOVERDIR binary coverage report
go -C api-service run ./cmd/migrate # Apply embedded SQL migrations against DATABASE_URL
```

## Intentional Exclusions

Defined explicitly in `.golangci.yml` and `scripts/lint-comprehensive.sh`:

- `dal/model/` (`sqlc` generated) and `*_test.go` are excluded from `golangci-lint` style/complexity rules (`go build`, `go vet`, and `go test -race` still apply to tests).
- `common/logger/` and `main.go` are permitted to reference `hlog` solely to bridge Zap into Hertz's logger.
- `config/product.go` and `util/json.go` have narrow `funlen`/`err113` overrides documented in `.golangci.yml`.
