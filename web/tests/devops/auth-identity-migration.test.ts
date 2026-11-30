import { describe, expect, it } from "vitest";

import {
  normalizeExport,
  planIdentityMigration,
} from "../../scripts/lib/auth-identity-plan.mjs";

const U1 = "11111111-1111-4111-8111-111111111111";
const U2 = "22222222-2222-4222-8222-222222222222";
const U3 = "33333333-3333-4333-8333-333333333333";
const U4 = "44444444-4444-4444-8444-444444444444";
const A1 = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
const A2 = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";

function user(overrides: Record<string, unknown> = {}) {
  return {
    id: U1,
    email: "one@example.com",
    created_at: "2025-01-01T00:00:00Z",
    updated_at: "2025-02-01T00:00:00Z",
    email_confirmed_at: "2025-01-01T00:00:00Z",
    raw_user_meta_data: { full_name: "First Nomad", avatar_url: "https://lh3.googleusercontent.com/a/x" },
    is_anonymous: false,
    ...overrides,
  };
}

function identity(overrides: Record<string, unknown> = {}) {
  return {
    id: A1,
    user_id: U1,
    provider: "google",
    provider_id: "google-sub-1",
    identity_data: { sub: "google-sub-1", email: "one@example.com" },
    created_at: "2025-01-01T00:00:00Z",
    updated_at: "2025-01-01T00:00:00Z",
    ...overrides,
  };
}

describe("planIdentityMigration", () => {
  it("preserves every UUID and provider subject", () => {
    const plan = planIdentityMigration({
      users: [user(), user({ id: U2, email: "two@example.com" })],
      identities: [
        identity(),
        identity({ id: A2, user_id: U2, provider_id: "google-sub-2", identity_data: { sub: "google-sub-2" } }),
      ],
    });

    expect(plan.conflicts).toEqual([]);
    expect(plan.users.map((row) => row.id)).toEqual([U1, U2]);
    expect(plan.accounts.map((row) => [row.userId, row.providerId, row.accountId])).toEqual([
      [U1, "google", "google-sub-1"],
      [U2, "google", "google-sub-2"],
    ]);
    expect(plan.users[0]).toMatchObject({
      email: "one@example.com",
      emailVerified: true,
      image: "https://lh3.googleusercontent.com/a/x",
    });
  });

  it("accepts nested identities and normalizes provider casing", () => {
    const plan = planIdentityMigration({
      users: [
        user({
          identities: [identity({ provider: "Google", user_id: undefined })],
        }),
      ],
    });

    expect(normalizeExport({ users: [{ ...user(), identities: [identity()] }] }).identities).toHaveLength(1);
    expect(plan.conflicts).toEqual([]);
    expect(plan.accounts).toHaveLength(1);
    expect(plan.accounts[0].providerId).toBe("google");
  });

  it("skips invitees with no provider identity and no profile", () => {
    const plan = planIdentityMigration({
      users: [user({ id: U3, email: "invitee@example.com" })],
      identities: [],
    });

    expect(plan.conflicts).toEqual([]);
    expect(plan.users).toEqual([]);
    expect(plan.skipped.inviteeOnly).toBe(1);
  });

  it("keeps a profile-owned user without a provider identity", () => {
    const plan = planIdentityMigration(
      { users: [user({ id: U3, email: "history@example.com" })], identities: [] },
      { profiles: [{ id: U3 }] },
    );

    expect(plan.conflicts).toEqual([]);
    expect(plan.users).toHaveLength(1);
    expect(plan.accounts).toEqual([]);
    expect(plan.stats.withProfile).toBe(1);
  });

  it("refuses duplicate emails instead of merging", () => {
    const plan = planIdentityMigration({
      users: [user(), user({ id: U2, email: "ONE@example.com" })],
      identities: [identity()],
    });

    expect(plan.conflicts.map((row) => row.kind)).toContain("duplicate_email");
    expect(plan.users).toEqual([]);
  });

  it("refuses the same provider subject on two users", () => {
    const plan = planIdentityMigration({
      users: [user(), user({ id: U2, email: "two@example.com" })],
      identities: [identity(), identity({ id: A2, user_id: U2 })],
    });

    expect(plan.conflicts.map((row) => row.kind)).toContain("duplicate_provider_subject");
  });

  it("refuses an identity whose user is absent", () => {
    const plan = planIdentityMigration({
      users: [user()],
      identities: [identity(), identity({ id: A2, user_id: U4 })],
    });

    expect(plan.conflicts.map((row) => row.kind)).toContain("identity_user_missing");
  });

  it("refuses a provider subject already bound to another user", () => {
    const plan = planIdentityMigration(
      { users: [user()], identities: [identity()] },
      { accounts: [{ providerId: "google", accountId: "google-sub-1", userId: U2 }] },
    );

    expect(plan.conflicts.map((row) => row.kind)).toContain("provider_subject_bound_to_other_user");
  });

  it("refuses an email already bound to another user", () => {
    const plan = planIdentityMigration(
      { users: [user()], identities: [identity()] },
      { users: [{ id: U2, email: "one@example.com" }] },
    );

    expect(plan.conflicts.map((row) => row.kind)).toContain("email_bound_to_other_user");
  });

  it("is a no-op on a repeated run", () => {
    const input = { users: [user()], identities: [identity()] };
    const first = planIdentityMigration(input);
    const repeated = planIdentityMigration(input, {
      users: [{ id: U1, email: "one@example.com" }],
      accounts: [{ providerId: "google", accountId: "google-sub-1", userId: U1 }],
      profiles: [{ id: U1 }],
    });

    expect(first.users).toHaveLength(1);
    expect(repeated.users).toEqual([]);
    expect(repeated.accounts).toEqual([]);
    expect(repeated.stats.alreadyMigrated).toBe(1);
  });

  it("skips anonymous identities without touching their profile rows", () => {
    const plan = planIdentityMigration(
      { users: [user({ id: U4, is_anonymous: true, email: null })], identities: [] },
      { profiles: [{ id: U4 }] },
    );

    expect(plan.conflicts).toEqual([]);
    expect(plan.users).toEqual([]);
    expect(plan.skipped.anonymous).toBe(1);
  });

  it("rejects malformed user ids", () => {
    const plan = planIdentityMigration({
      users: [user({ id: "not-a-uuid" })],
      identities: [],
    });

    expect(plan.conflicts.map((row) => row.kind)).toContain("invalid_user_id");
  });
});
