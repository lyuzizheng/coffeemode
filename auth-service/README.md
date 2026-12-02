# CafeMood Auth Service

Standalone Better Auth process (BRAWUKA-1082, ADR-0011). It owns Google OAuth,
the `auth_*` tables, and the session cookie. The web app and the proxy verify
the same opaque `cm_auth.session_token` against the same database row.

## Why a separate container

The Owner chose an independent auth container per environment. The service is
built from the official `better-auth` npm package on the Docker Official Node
image (BRAWUKA-1083 Option A); there is no community image and no hosted auth
project.

## Public contract

- Same origin: the browser calls `/api/auth/*` on the web origin, and the web
  passthrough `web/app/api/auth/[...all]/route.ts` forwards it here over
  `AUTH_SERVICE_URL`. The deployed auth-only Compose project has no Traefik
  router and no published port (BRAWUKA-1093); everything else stays on `web`.
- OAuth callback: `https://<site>/auth/callback` (unchanged Google console
  registration). The web route forwards to `/api/auth/callback/google`.
- Cookies: `cm_auth.session_token` (`__Secure-` on HTTPS), `HttpOnly`,
  `SameSite=Lax`, host-only. No shared parent-domain cookie.
- Session lifetime: 7 days, refreshed at most once per day. No cookie cache:
  a revoked row refuses the next request.
- Closed beta: `beta_allowlist` is read before user creation, account linking,
  returning sign-in, and session creation. The web gates re-read it too.

## Local run

```bash
docker compose -f ../docker-compose.yml up -d --wait postgres
DATABASE_URL=postgres://coffeemode:coffeemode@127.0.0.1:5432/coffeemode go -C ../api-service run ./cmd/migrate
cd ../auth-service && cp .env.example .env && npm ci && npm start
```

Then run the web app with `AUTH_SERVICE_URL=http://localhost:3001`.

## Tests

```bash
DATABASE_URL=postgres://coffeemode:coffeemode@localhost:5432/coffeemode npm test
```

The tests apply the real `api-service/db/migrations/0035_better_auth.up.sql` and exercise
the session read plus the beta/profile helpers on a real Postgres.

## Release

CI builds this Dockerfile and records the image digest. Staging and
production deploy that exact digest (`AUTH_IMAGE` in the Dokploy compose file).
Never deploy `latest`.
