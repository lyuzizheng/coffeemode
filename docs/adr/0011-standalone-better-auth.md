# 0011. Standalone Better Auth container, Supabase Auth retired

## Status

Accepted

2026-11-30, BRAWUKA-1080 / BRAWUKA-1082. Supersedes the "Supabase keeps Auth
only" decision in ADR-0010 and the Auth sections of spec 0001 and spec 0010.
Google sign-in stays the only provider.

## Context

1. **The Owner chose an independent auth container per environment.** Auth
   leaves the hosted Supabase project. Staging and production each run their
   own container, with their own signing secret and Google client, on the
   same host as the web app.
2. **Identity is the UUID.** `profiles.id`, `checkins.user_id`,
   `cafes.created_by`, `navigations.user_id`, `checkin_likes.user_id`, and
   `image_upload_intents.user_id` all carry the Supabase user id. A migration
   that re-issues ids breaks every ownership row; a merge by email silently
   combines two people.
3. **Auth is isolated today.** No application table joins `auth.users`; the
   app data already lives in Dokploy Postgres (ADR-0010). Retiring the hosted
   service removes the last external dependency, not a data migration.
4. **No upstream auth-server image exists.** The official guide documents the
   `better-auth` npm package and HTTP handler (BRAWUKA-1083). CoffeeMode
   therefore builds and pins its own image from the official package on the
   Docker Official Node base.
5. **Same-origin is a hard requirement.** Cookies must stay host-only, Google
   callback URLs must keep working, and the web app needs server-side session
   verification. A separate auth subdomain would force cross-site cookies and
   CORS.

## Decision

### 1. Runtime boundary

- `auth-service/` is a Node 22 process built from the `better-auth` npm
  package. It owns Google OAuth, the state/PKCE cookies, and the `auth_*`
  tables.
- `auth-service/` is deployed once per environment on Dokploy as an auth-only
  Compose project (BRAWUKA-1093). It has no Traefik router and no published
  port; it listens on `dokploy-network` as `auth-<env>:3001`. The browser
  calls same-origin `/api/auth/*`, and the web passthrough
  `web/app/api/auth/[...all]/route.ts` forwards the request to
  `AUTH_SERVICE_URL` (`http://auth-<env>:3001`). The browser therefore sees
  one origin for both the app and auth.
- The web container does not receive `BETTER_AUTH_SECRET` or the Google client
  secret. It reaches the auth service only as `AUTH_SERVICE_URL` on the
  internal network, and only to start or end a sign-in.
- A sign-in starts with a native `POST /auth/sign-in` form on the web origin
  (`web/app/auth/sign-in/route.ts`). The route forwards to the auth service and
  copies its `Set-Cookie` headers onto its 303 to Google, so the browser stores
  the OAuth state cookie on a real navigation response. Re-creating that cookie
  through a server action's `cookies().set()` did not deliver it; the callback
  then failed with `state_security_mismatch` (BRAWUKA-1110).
- The web app verifies a session by reading the shared `auth_session` row with
  its existing `pg` pool. A read path does not depend on the auth service
  being up; an interactive sign-in does.
- `/auth/callback` on the web origin forwards to
  `/api/auth/callback/google`. The Google console registration is unchanged.

### 2. Data model

- Migration `0035_better_auth.sql` creates `public.auth_user`,
  `auth_session`, `auth_account`, and `auth_verification` with snake_case
  columns mapped by Better Auth.
- `auth_user.id` is `uuid`; the cutover copies the Supabase user id verbatim.
  `profiles.id` keeps the same value. No foreign key binds `profiles` to
  `auth_user`: account deletion owns the order explicitly, and rollback must
  be able to restore auth rows without rewriting domain rows.
- `auth_account` is keyed by `(provider_id, account_id)`, where `account_id`
  is the provider's stable subject (`sub`). That pair is what returns a
  Google login to the original profile.
- The duplicate-email, duplicate-subject, and id-collision checks run in a
  dry-run planner before any write. The planner never merges accounts by
  email.

### 3. Session contract

- Cookie: `cm_auth.session_token` (`__Secure-` on HTTPS), `HttpOnly`,
  `SameSite=Lax`, host-only, 7-day absolute lifetime, refreshed at most once
  per day.
- The value is signed by the auth service. The web app strips the signature
  and looks the opaque token up in `auth_session`; the signing secret stays in
  the auth container. A forged suffix cannot name a row that does not exist.
- No cookie cache. A revoked or expired row refuses the next request, which is
  the closed-beta revocation contract.
- `cm_viewer` is a separate non-secret, non-HttpOnly cookie holding the user
  id for IndexedDB cache scoping. It is never an authority.

### 4. Closed beta

- The auth service reads `beta_allowlist` before user creation, account
  linking, returning OAuth sign-in, and session creation. `user.validateUserInfo`
  and `session.create.before` both refuse an uninvited address.
- The web proxy and every API wrapper re-read the same roster per request.
- `beta-allowlist.mjs remove` retires the roster row and deletes the address's
  live sessions in one transaction.

### 5. Cutover and rollback

- The mandatory order is: web image + migration 0035 → backfill dry-run →
  backfill `--apply` → verify 0 conflicts and that every non-service-account
  profile has an `auth_user` row → start auth. Starting auth first would mint a
  new UUID on first sign-in and make the later backfill abort with
  `email_bound_to_other_user`.
- The auth service enforces that order: `validateUserInfo` and
  `session.create.before` return/throw `identity_backfill_pending` while any
  non-service-account profile has no `auth_user` row. A fresh database passes
  the guard.
- Backfill (`auth-identity-migration.mjs`) is dry-run by default. Apply runs in
  one transaction, is idempotent, and verifies that every planned user and
  account exists after the write.
- Post-cutover rollback keeps the current database and restores the web image
  and the previous auth setup only after exporting post-cutover users. A
  pre-cutover database restore is not a rollback: it would destroy new
  check-ins.
- The old Supabase projects stay read-only and access-controlled until the
  soak window in BRAWUKA-1084 ends. Irreversible deletion needs explicit Owner
  approval.

### 6. Deployment

- `auth-service/Dockerfile` builds from `node:22-alpine` and the official npm
  package. `auth-image.yml` publishes one image; both environments deploy the
  same reviewed digest (`AUTH_IMAGE`). No `v*` release tag exists yet, so the
  operative publish path is a manual workflow dispatch; the run summary records
  the digest.
- `deploy/dokploy/docker-compose.{staging,prod}.yml` define `auth-staging` /
  `auth-prod` with no published port, a `/health` check, and the path router.
  Those whole-stack files are manual/local only; the deployed auth-only
  Compose project has no router and no published port (BRAWUKA-1093).
- Auth configuration is project-scoped (BRAWUKA-1102/1108): all four values —
  `BETTER_AUTH_URL`, `BETTER_AUTH_SECRET`, `GOOGLE_CLIENT_ID` and
  `GOOGLE_CLIENT_SECRET` — live in the Dokploy Environment tab of the auth-only
  Compose project (`coffeemode-auth-<env>`) and are interpolated into the
  service. The project mounts no secret file, so a clean clone deploy needs no
  host file. The web env carries only the internal URL. A manual whole-stack
  run still reads `.env.auth.<env>` from a hand-created file
  (`deploy/dokploy/README.md`).

## Rejected options

| Option | Why rejected |
| --- | --- |
| Keep Supabase Auth | The goal is the complete Supabase exit; the free-tier pause risk and the two-store `beta-allowlist` sync disappear only when the hosted dependency goes. |
| Auth embedded in the Next.js process | Owner selected an independent container. A separate process also keeps the signing and Google secrets out of the web image and lets auth restart independently. |
| Auth on its own subdomain | Host-only cookies cannot be shared across subdomains; the app would need CORS, a wildcard cookie, or a token relay, and every Google callback would change. |
| Separate auth database | Re-creates two-store drift for profile creation, account deletion, and beta revocation. Auth and app rows share one Postgres and one transaction boundary. |
| Community auth images | Provenance cannot be verified. Build from the official npm package on the official Node base, or accept an Owner-provided upstream digest. |
| Merge accounts by email | Can combine two people and destroy ownership history. The planner refuses collisions. |

## Consequences and risks

| Risk | Mitigation | Residual exposure |
| --- | --- | --- |
| Auth container down | Web reads still verify sessions from the DB; only new sign-ins fail. Container healthcheck + restart policy. | Sign-in outage until the container recovers |
| Signing-secret leak | Secret only in the auth Compose project environment and the auth container; never in the web image or client bundle. Rotate with a new secret and force re-login. | A leaked secret plus a stolen token allows cookie forgery; revocation still requires a live row |
| OAuth client ownership | Staging and production use separate Google clients and callbacks; the existing `/auth/callback` registration is preserved. | A lost console credential blocks new sign-ins, not existing sessions |
| UUID backfill conflict | Dry-run planner aborts on duplicate email/subject, id mismatch, or an account bound to another user. | Manual adjudication is required for a real collision |
| Rollback after new users | Export post-cutover users before reverting; never restore a pre-cutover database over live writes. | Manual export/replay for the users created during the soak |
| Auth table growth | A session read that finds an expired row deletes it; `beta-allowlist remove` deletes live sessions; account deletion cascades. A scheduled purge of unread `auth_session` / `auth_verification` rows is still to add. | Expired rows nobody reads remain until a purge exists |

## Verification

- `auth-service/test/auth.test.mjs` — real Postgres: session read, next-request
  revocation, sign-out, beta decision, avatar/name sanitization.
- `web/tests/integration/auth-session.integration.test.ts` — the web verifier
  against real rows, including revocation and expiry.
- `web/tests/integration/auth-identity-migration.integration.test.ts` — dry run,
  UUID/profile preservation, repeat run, conflict abort.
- `web/tests/integration/http-beta-gate.integration.test.ts` — page and API
  admission, revoked next request, cookie expiry, CLI session teardown.
- `web/tests/devops/auth-identity-migration.test.ts` — planner collision matrix.
- `web/tests/devops/cache-rules-drift.test.ts` — `cm_auth.` / `cm_viewer` always
  bypass the shared cache.
- `web/tests/devops/agent-qa-preconditions.test.ts` — QA sessions now depend on
  `STAGING_DATABASE_URL`, not hosted keys.
- CI `auth-service-gate` — real-DB service tests plus a Docker build;
  `.github/workflows/auth-image.yml` publishes the digest.
