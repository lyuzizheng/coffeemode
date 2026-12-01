# service/auth

Domain service for Better Auth session verification, sliding expiry refresh, session teardown, and closed-beta allowlist admission.

## Responsibilities
- **Session resolution (`ResolveSession`)**: strips Better Auth's `.signature` suffix from the session cookie value, queries `auth_session JOIN auth_user`, deletes expired rows on read, triggers an async 24h sliding expiry refresh (7-day TTL) via `util/async.GoWithTimeout`, and returns `*util.AuthContext`.
- **Beta allowlist (`IsBetaAllowed`)**: normalizes email (`trim + lowercase`) and queries `beta_allowlist` with no process-local cache so revocations take effect on the very next request.
- **Session deletion (`DeleteSession`)**: removes a session row by opaque token on sign-out or refusal fallback.
