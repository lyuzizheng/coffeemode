import { execFileSync } from "node:child_process";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { AGENT_QA_JOURNEYS, planRound } from "../../../scripts/agent-qa/journeys.mjs";
import {
  AGENT_QA_PRECONDITION_NAMES,
  evaluateAgentQaPreconditions,
} from "../../../scripts/agent-qa/preconditions.mjs";

// BRAWUKA-1082: staging auth lives in the staging Postgres. The QA runner's
// only secret-bearing input is STAGING_DATABASE_URL; the precondition
// evaluator must name a missing variable without ever printing its value.

const REPO_ROOT = path.resolve(__dirname, "../../..");
const SCRIPT = path.join(REPO_ROOT, "scripts/agent-qa/preconditions.mjs");

const DB_SENTINEL = "postgres://qa:secret_sentinel@staging.invalid:5432/coffeemode";

const AUTH_DB_ENV = { STAGING_DATABASE_URL: DB_SENTINEL };

const ACCESS_PAIR = {
  CF_ACCESS_CLIENT_ID: "access-id-sentinel",
  CF_ACCESS_CLIENT_SECRET: "access-secret-sentinel",
};

function cliEnv(env: Record<string, string>): NodeJS.ProcessEnv {
  return { PATH: process.env.PATH ?? "/usr/bin:/bin", NODE_ENV: "test", ...env };
}

describe("agent-QA preconditions (BRAWUKA-955 / BRAWUKA-1082)", () => {
  describe("staging-auth-db", () => {
    it("is satisfied when STAGING_DATABASE_URL is set", () => {
      const result = evaluateAgentQaPreconditions(AUTH_DB_ENV);
      expect(result.satisfied).toContain("staging-auth-db");
      expect(result.missing).not.toContain("staging-auth-db");
    });

    it("names the variable when it is absent", () => {
      const result = evaluateAgentQaPreconditions({});
      expect(result.missing).toContain("staging-auth-db");
      expect(result.missingVariables["staging-auth-db"]).toEqual(["STAGING_DATABASE_URL"]);
    });

    it("accepts DATABASE_URL as the local fallback", () => {
      const result = evaluateAgentQaPreconditions({
        DATABASE_URL: "postgres://coffeemode:coffeemode@localhost:5432/coffeemode",
      });
      expect(result.satisfied).toContain("staging-auth-db");
    });
  });

  describe("access-token", () => {
    it("is satisfied when both Access variables are set", () => {
      const result = evaluateAgentQaPreconditions(ACCESS_PAIR);
      expect(result.satisfied).toContain("access-token");
    });

    it("names both variables when the pair is absent", () => {
      const result = evaluateAgentQaPreconditions({});
      expect(result.missingVariables["access-token"]).toEqual([
        "CF_ACCESS_CLIENT_ID",
        "CF_ACCESS_CLIENT_SECRET",
      ]);
    });
  });

  it("classifies every precondition the registry declares", () => {
    const registryNames = [
      ...new Set(
        AGENT_QA_JOURNEYS.flatMap((journey) => journey.preconditions.map((entry) => entry.name)),
      ),
    ];
    expect([...AGENT_QA_PRECONDITION_NAMES]).toEqual(registryNames);

    const result = evaluateAgentQaPreconditions({ ...AUTH_DB_ENV, ...ACCESS_PAIR });
    const classified = [...result.satisfied, ...result.missing, ...result.unverified];
    expect([...classified].sort()).toEqual([...registryNames].sort());
    expect(new Set(classified).size).toBe(classified.length);
  });

  it("reports preconditions with no env contract as unverified, never satisfied", () => {
    const result = evaluateAgentQaPreconditions({ ...AUTH_DB_ENV, ...ACCESS_PAIR });
    expect(result.satisfied).toEqual(["access-token", "staging-auth-db"]);
    expect(result.unverified).toEqual([
      "image-service-staging",
      "turnstile-present",
      "second-persona",
    ]);
  });

  it("makes every auth-db journey runnable once the contract resolves", () => {
    const result = evaluateAgentQaPreconditions({ ...AUTH_DB_ENV, ...ACCESS_PAIR });
    const { runnable, blocked } = planRound(result.satisfied);

    expect(runnable.map((journey) => journey.id)).toEqual([
      "p0-anonymous-discovery",
      "p1-login-checkin",
      "p1-profile",
      "p2-search",
      "p2-create-cafe",
      "p3-lifecycle-delete-cafe",
    ]);
    expect(blocked.map((entry) => [entry.journey.id, entry.missing])).toEqual([
      ["p2-photo-upload", ["image-service-staging"]],
      ["p3-maps-link-import", ["turnstile-present"]],
      ["p3-social-like", ["second-persona"]],
    ]);
  });

  describe("CLI", () => {
    it("prints the satisfied set and never a value", () => {
      const stdout = execFileSync(process.execPath, [SCRIPT], {
        encoding: "utf8",
        env: cliEnv({ ...AUTH_DB_ENV, ...ACCESS_PAIR }),
      });
      const result = JSON.parse(stdout);

      expect(result.satisfied).toEqual(["access-token", "staging-auth-db"]);
      expect(result.missing).toEqual([]);
      expect(stdout).not.toContain(DB_SENTINEL);
      expect(stdout).not.toContain(ACCESS_PAIR.CF_ACCESS_CLIENT_ID);
      expect(stdout).not.toContain(ACCESS_PAIR.CF_ACCESS_CLIENT_SECRET);
    });

    it("reports a precise gap without failing the evaluation", () => {
      const stdout = execFileSync(process.execPath, [SCRIPT], {
        encoding: "utf8",
        env: cliEnv(ACCESS_PAIR),
      });
      const result = JSON.parse(stdout);
      expect(result.missing).toContain("staging-auth-db");
      expect(result.missingVariables["staging-auth-db"]).toEqual(["STAGING_DATABASE_URL"]);
    });

    it("prints usage with --help", () => {
      const stdout = execFileSync(process.execPath, [SCRIPT, "--help"], {
        encoding: "utf8",
        env: cliEnv({}),
      });
      expect(stdout).toContain("planRound");
      expect(stdout).toContain("missingVariables");
    });

    it("fails fast on an unknown flag", () => {
      let status: number | undefined;
      try {
        execFileSync(process.execPath, [SCRIPT, "--bogus"], { encoding: "utf8", env: cliEnv({}) });
      } catch (error) {
        if (error instanceof Error && "status" in error && typeof error.status === "number") {
          status = error.status;
        }
      }
      expect(status).toBe(2);
    });
  });
});
