# service/navigations

Implements navigation intent recording and the return-visit prompt queue (`POST /api/navigations`, `GET /api/navigations/prompt`, `POST /api/navigations/:id/resolve`), matching `web/lib/db/navigations.ts` and `web/lib/prompt-queue.ts`.

## Responsibilities
- **Record (`Record`)**: Single-statement visibility-gated upsert deduplicating on `(user_id, cafe_id) WHERE resolved = false`; returns `404 not_found` when the cafe is deleted or private to another user.
- **Next prompt (`NextPrompt`)**: Returns the most recent eligible unresolved prompt according to `app.yaml` `promptQueue` (`minAgeHours`, `expiryDays`, `reaskDelayHours`, `maxReasks`). Guests skip Postgres and receive `{ "prompt": null }`.
- **Resolve (`Resolve`)**: Applies `visited` / `wont_go` / `not_yet` across all unresolved rows for the same `(user_id, cafe_id)` stack. `not_yet` increments `ask_count`, stamps `last_asked_at`, and auto-resolves past `maxReasks`. Repeat answers are idempotent and preserve the stored outcome (including `auto`).
