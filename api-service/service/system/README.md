# System Service (`service/system`)

Owns operational probes and public runtime configuration reads:

- `Health`: in-memory liveness probe (`ok`, `version`, `boot_time`) — touches no DB.
- `Heartbeat`: database readiness probe (`SELECT 1`) — returns `503 db_unavailable` on DB failure.
- `GetRuntimeConfig`: reads `runtime_config` (`key = 'banners'`), filters malformed and expired banners to match `web/lib/runtime-banners.ts`, and computes the `Cache-Control` header from `app.yaml` (`runtimeConfig.responseCache`).

## Side Effects

| Method | DB Read | DB Write | External Call |
| --- | --- | --- | --- |
| `Health` | No | No | No |
| `Heartbeat` | Yes (`Ping`) | No | No |
| `GetRuntimeConfig` | Yes (`ListActiveRuntimeConfig`) | No | No |

## Testing

Inject a fake `dalsystem.Repository` and `Clock` into `NewService(...)`.
