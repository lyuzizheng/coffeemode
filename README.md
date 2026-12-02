# coffeemode

CafeMood MonoRepo (repo name `lyuzizheng/coffeemode` keeps its pre-rename name)

## Components

- `/web` — Thin Next.js 16 frontend (App Router UI, SSR, `/api/auth/[...all]` passthrough; zero runtime `pg`)
- `/api-service` — Standalone Go Hertz API backend (all product `/api/*`, Postgres/PostGIS, migrations, R2/WebP, POI client, rate limiting)
- `/auth-service` — Standalone Better Auth service (Google OAuth, `auth_*` tables, `cm_auth.session_token`)
- `/poi-service` — Cloudflare Worker POI cache service
- `/image-service` — Cloudflare Worker image upload service

## Tech Stack

- Frontend: Next.js 16 (App Router) + React 19 + TypeScript + TailwindCSS v4 + HeroUI v3
- API Backend: Go 1.25 + Cloudwego Hertz + `bytedance/sonic` + `pgx/v5` + `sqlc`
- Data & Auth: Dokploy PostGIS for app data + standalone Better Auth (Google OAuth)
- Edge Workers: Cloudflare Workers (Wrangler) for `poi-service` and `image-service`

Coding rules: `.agents/rules/coding.md` and `.agents/rules/go-backend.md`.
