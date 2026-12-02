import { createHash } from "node:crypto";
import type { SessionStatusResponse } from "@/lib/api-client";
import { emitTelemetryLine } from "@/lib/observability/server-log";

/**
 * Closed-beta admission helpers (BRAWUKA-970, spec 0001 §Closed beta).
 *
 * The authoritative allowlist check lives in `api-service` (`GET /api/session`).
 * This module translates `SessionStatusResponse` into the page gate's decision
 * shape and writes the privacy-preserving `beta.denied` audit line.
 */

export type BetaDenialReason = "not_allowlisted" | "no_email";
export type BetaDecision =
  | { allowed: true }
  | { allowed: false; reason: BetaDenialReason };

/** Derive a beta admission decision from `GET /api/session` status. */
export function betaDecisionFromSession(
  status: SessionStatusResponse | null | undefined,
  email: string | null | undefined,
): BetaDecision {
  if (status?.beta_allowed) return { allowed: true };
  const normalized = email?.trim().toLowerCase() ?? "";
  if (normalized === "") return { allowed: false, reason: "no_email" };
  return { allowed: false, reason: "not_allowlisted" };
}

/**
 * Audit trail for a refused attempt (`beta.denied`, spec 0011 D6/D7).
 *
 * The address is recorded only as a truncated SHA-256 digest: the log answers
 * "did this person try, and why were they refused" without writing personal
 * data — or any token, session, or provider payload — into stdout, Loki, or a
 * terminal transcript.
 */
export function recordBetaDenied(fields: {
  email: string | null | undefined;
  reason: BetaDenialReason;
  route: string;
  requestId?: string | null;
}): void {
  const email = fields.email?.trim().toLowerCase() ?? "";
  emitTelemetryLine({
    type: "beta.denied",
    request_id: fields.requestId ?? null,
    route: fields.route,
    reason: fields.reason,
    email_hash: email === "" ? null : hashBetaEmail(email),
  });
}

/** Stable, non-reversible audit digest of an address (16 hex chars). */
export function hashBetaEmail(email: string): string {
  return createHash("sha256").update(email.trim().toLowerCase()).digest("hex").slice(0, 16);
}
