# service/stats

Recency-weighted `work_stats` aggregation engine and transactional Postgres persistence.

## Responsibilities

- **Pure math (`work_stats.go`)**:
  - 6 work dimensions (`wifi`, `outlets`, `seats`, `temp`, `coffee`, `overall`).
  - Geometric recency decay (`stats.recencyDecay`, default `0.6`) with optional social like weighting.
  - Canonical deterministic tie-breaking `(visited_at DESC, created_at DESC, id DESC)`.
  - Weighted composite score (`stats.dimWeights`) and overall experience score.
  - `max_stay` frequency map and consensus extraction.
  - O(1) `ApplyUserContributionDiff` with zero-clamping guards + full `ComputeCafeStats`.
- **Postgres persistence (`aggregate.go`)**:
  - `IncrementalUpdateWorkStatsTx` / `IncrementalUpdateWorkStats`: acquires `SELECT work_stats FROM cafes WHERE id = $1 FOR UPDATE`, computes user contribution diff, and persists updated `work_stats`.
  - `RecomputeWorkStatsTx` / `RecomputeWorkStats`: acquires `SELECT id FROM cafes WHERE id = $1 FOR UPDATE` and recomputes from all live check-ins.
  - `RecomputeAllWorkStats`: 4-worker concurrent pass over all live cafes using `util/async.Go`.
