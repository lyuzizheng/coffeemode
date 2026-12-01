# Handler Layer Conventions (`api-service/handler`)

Thin HTTP adapters bridging Cloudwego Hertz routes (`router.go`) to domain services (`service/*`).

## Core Rules

1. **Handlers never import `dal/` or `integration/`** (enforced by `scripts/lint-comprehensive.sh`).
2. **Use the generic wrappers** (`WrapHandler`, `WrapCustomHandler`, `WrapCreatedHandler`) whenever a route returns standard JSON with a fixed 200/201 status.
3. **Return typed `*errs.APIError` values** — let the wrapper map errors and render the Spec 0011 flat JSON envelope via `common/response.WriteError`.
4. **Keep business logic in `service/`** — handlers only bind/extract request inputs, invoke the service, and set any route-specific response headers (e.g. `Cache-Control`, `Content-Disposition`).

## Wrapper Functions (`handler/handler.go`)

| Wrapper | Signature | Success Status | When to Use |
| --- | --- | --- | --- |
| `WrapHandler` | `func(context.Context, *Req) (*Resp, error)` | `200 OK` | Standard JSON/query/path bound requests needing no `*app.RequestContext` |
| `WrapCustomHandler` | `func(context.Context, *app.RequestContext, *Req) (*Resp, error)` | `200 OK` | Needs `*app.RequestContext` (path params, query strings, headers, multipart files, cookies) |
| `WrapCreatedHandler` | `func(context.Context, *app.RequestContext, *Req) (*Resp, error)` | `201 Created` | Resource creation endpoints (`POST /api/cafes`, `POST /api/navigations`) |

All three wrappers share `wrapHandlerCommon`:

1. Calls `c.BindAndValidate(&req)`; on failure logs a warning and writes `400 invalid_request`.
2. Invokes the handler function.
3. On error, calls `MapServiceError(err)` -> `errs.APIErrorOf(...)` (defaulting to `errs.ErrInternal`), logs `CtxErrorf` for `5xx` or `CtxWarnf` for `4xx`, and writes the Spec 0011 envelope via `response.WriteError`.
4. On success, serializes `resp` with `bytedance/sonic` via `response.WriteJSON`.

### Raw Hertz Handlers (Documented Exceptions)

A small set of routes use raw `app.HandlerFunc` directly in `router.go` because they need dynamic success statuses, custom binary/attachment responses, or response headers before writing:

- `handlersystem.HealthHead` (`HEAD /api/health`) — empty `200` body.
- `handlercheckins.Create` (`POST /api/checkins`) — returns `201 Created` on fresh creation or `200 OK` on idempotency replay.
- `handlersearch.Search` (`GET /api/search`) — stamps `X-Search-Mode`, `X-Search-Cache`, and `Cache-Control` headers.
- `handlerprofile.Export` (`GET /api/profile/export`) — streams JSON download with `Content-Disposition: attachment` and `Cache-Control: no-store`.

Raw handlers must still use `common/response.WriteJSON` / `common/response.WriteError` and `handler.MapServiceError` so every error conforms to Spec 0011.

## Service Call & Error Mapping Helpers (`handler/helper.go`)

```go
// Execute a service call with unified structured logging and error normalization
resp, err := handler.HandleServiceCallWithReq(ctx, "create cafe", req, svc.Create)

// Or normalize an error directly when additional branching is needed
if err != nil {
	return nil, handler.MapServiceError(err)
}
```

`MapServiceError` preserves any error wrapping `*errs.APIError` (`errs.APIErrorOf(err) != nil`) and normalizes unknown errors to `errs.ErrInternal` (`500 internal_error`), preventing internal error strings from leaking to clients.

## Middleware Composition

Route middleware is wired in `router.go` in this order:

1. `middleware.OriginMiddleware()` (mutations only: `POST`, `PATCH`, `DELETE`)
2. `middleware.AuthMiddleware()` or `middleware.OptionalAuthMiddleware()`
3. `middleware.BetaGateMiddleware()`
4. `middleware.RateLimitMiddleware("<bucket>", ...)`

Authenticated handlers read caller identity from `util.RequireAuthContext(ctx)` (or `util.GetAuthContext(ctx)` on optional-auth routes).

## Spec 0011 Error Mapping

All error responses serialize through `common/response.WriteError`:

```json
{
  "error": "<code>",
  "message": "<human-readable message>",
  "details": {},
  "request_id": "<uuid>"
}
```

- `request_id` comes from `common/meta.GetRequestID(ctx)` (guaranteed non-empty on `5xx`).
- `details` is omitted when empty.
- Every machine `error` code and canonical HTTP status is registered in `common/errs/errors.go` (matching `web/shared/errors.ts` 1:1).
