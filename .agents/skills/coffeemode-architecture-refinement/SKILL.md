---
name: coffeemode-architecture-refinement
description: Refine CoffeeMode code structure and module boundaries without speculative abstraction. Use when improving architecture, module boundaries, repo structure, or maintainability.
---

# CoffeeMode Architecture Refinement

## Workflow

Run `.agents/workflows/refine-architecture.md` if present, otherwise follow the loop in `.agents/workflows/development-cycle.md` at the High tier. Read `docs/adr/` (status-bearing) and task-relevant specs first; the current multi-service layout — thin Next.js `web/` (UI, SSR, `/api/auth/[...all]` passthrough), standalone Go Hertz `api-service/` (all product `/api/*`, Postgres/PostGIS, R2/WebP, POI client, rate limiting; ADR-0012), standalone Better Auth `auth-service/` (ADR-0011), self-hosted PostGIS (ADR-0010), and Cloudflare Workers `poi-service/` + `image-service/` — are accepted decisions. Challenge them only with new evidence, and record any change as a new ADR.
