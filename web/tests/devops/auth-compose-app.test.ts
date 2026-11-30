import { execFileSync, spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { parse as parseYaml } from "yaml";
import { describe, expect, it } from "vitest";

/**
 * BRAWUKA-1093: auth deploys as its own single-service Dokploy Compose project
 * per environment. The whole-stack files also declare web/tunnel (and prod db)
 * services and put auth on a `traefik-net` the host does not have, so they
 * cannot start next to the live stack. This suite pins the auth-only artifact:
 * one internal service, no ingress, mounted secrets, and the `auth-<env>` alias.
 */
const REPO_ROOT = path.resolve(__dirname, "../../..");
const DEPLOY = path.join(REPO_ROOT, "deploy/dokploy");
const AUTH_SERVICE_SOURCE = path.join(REPO_ROOT, "auth-service/src/auth.mjs");
const WEB_META_SOURCE = path.join(REPO_ROOT, "web/lib/db/cafes/meta.ts");
const NON_DEFAULT_SERVICE_ACCOUNT_ID = "8b6f0c3d-2a4e-4f5b-9c7d-1e2f3a4b5c6d";
const AUTH_IMAGE = `ghcr.io/example/coffeemode-auth@sha256:${"a".repeat(64)}`;
const DATABASE_URL = "postgres://app:stub@db.invalid:5432/coffeemode?sslmode=disable";
const AUTH_VALUES = {
  BETTER_AUTH_URL: "https://auth.invalid",
  BETTER_AUTH_SECRET: "auth-signing-secret-value",
  GOOGLE_CLIENT_ID: "synthetic-google-client-id",
  GOOGLE_CLIENT_SECRET: "google-client-secret-value",
} as const;
const AUTH_SECRET_KEYS = ["BETTER_AUTH_SECRET", "GOOGLE_CLIENT_SECRET"];

/** The single default UUID both services use; never duplicated in this file. */
function readDefaultServiceAccountId(file: string): string {
  const source = fs.readFileSync(file, "utf8");
  const match = source.match(
    /const DEFAULT_SERVICE_ACCOUNT_ID = "([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})";/i,
  );
  if (!match) throw new Error(`cannot read DEFAULT_SERVICE_ACCOUNT_ID from ${file}`);
  return match[1];
}

const AUTH_SERVICE_DEFAULT_SERVICE_ACCOUNT_ID =
  readDefaultServiceAccountId(AUTH_SERVICE_SOURCE);
const WEB_DEFAULT_SERVICE_ACCOUNT_ID = readDefaultServiceAccountId(WEB_META_SOURCE);

const ENVIRONMENTS = [
  {
    env: "staging",
    file: "docker-compose.auth.staging.yml",
    service: "auth-staging",
    wholeStack: "docker-compose.staging.yml",
    resources: {
      limits: { cpus: "0.50", memory: "512M" },
      reservations: { cpus: "0.10", memory: "64M" },
    },
  },
  {
    env: "prod",
    file: "docker-compose.auth.prod.yml",
    service: "auth-prod",
    wholeStack: "docker-compose.prod.yml",
    resources: {
      limits: { cpus: "1.00", memory: "512M" },
      reservations: { cpus: "0.20", memory: "128M" },
    },
  },
] as const;

type Environment = (typeof ENVIRONMENTS)[number];

interface RenderedService {
  image?: string;
  container_name?: string;
  restart?: string;
  environment?: Record<string, string>;
  networks?: Record<string, { aliases?: string[] }>;
  healthcheck?: {
    test?: string[];
    interval?: string;
    timeout?: string;
    retries?: number;
    start_period?: string;
  };
  deploy?: {
    resources?: {
      limits?: { cpus?: number; memory?: string };
      reservations?: { cpus?: number; memory?: string };
    };
  };
  ports?: unknown[];
  labels?: Record<string, string> | string[];
}

interface RenderedConfig {
  services: Record<string, RenderedService>;
  networks?: Record<string, { external?: boolean; name?: string }>;
}

/**
 * Compose gives the shell environment precedence over `--env-file`;
 * `integration-gate` exports `DATABASE_URL`. Keep only what Docker needs so the
 * fixture stays authoritative.
 */
function dockerEnv(): NodeJS.ProcessEnv {
  // Next's ambient types make NODE_ENV mandatory on ProcessEnv; forward the
  // test runner's value, which Docker Compose does not interpolate.
  const scrubbed: NodeJS.ProcessEnv = { NODE_ENV: process.env.NODE_ENV ?? "test" };
  for (const key of ["PATH", "HOME", "DOCKER_HOST", "DOCKER_CONFIG", "DOCKER_CONTEXT"]) {
    const value = process.env[key];
    if (value !== undefined) scrubbed[key] = value;
  }
  return scrubbed;
}

const hasDocker = (() => {
  try {
    execFileSync("docker", ["compose", "version"], { stdio: "ignore", env: dockerEnv() });
    return true;
  } catch {
    return false;
  }
})();

function composeText(environment: Environment): string {
  return fs.readFileSync(path.join(DEPLOY, environment.file), "utf8");
}

/** Split fixture: project `.env` for interpolation plus the mounted auth env. */
function writeFixture(
  tmp: string,
  environment: Environment,
  {
    authImage = AUTH_IMAGE,
    databaseUrl = DATABASE_URL,
    serviceAccountId,
    includeAuthEnv = true,
  }: {
    authImage?: string;
    databaseUrl?: string;
    serviceAccountId?: string;
    includeAuthEnv?: boolean;
  } = {},
): void {
  fs.copyFileSync(path.join(DEPLOY, environment.file), path.join(tmp, environment.file));
  const projectEnv = [`AUTH_IMAGE=${authImage}`, `DATABASE_URL=${databaseUrl}`];
  if (serviceAccountId) projectEnv.push(`SERVICE_ACCOUNT_ID=${serviceAccountId}`);
  fs.writeFileSync(path.join(tmp, ".env"), `${projectEnv.join("\n")}\n`);
  if (includeAuthEnv) {
    const entries = Object.entries(AUTH_VALUES);
    fs.writeFileSync(
      path.join(tmp, `.env.auth.${environment.env}`),
      `${entries.map(([key, value]) => `${key}=${value}`).join("\n")}\n`,
    );
  }
}

function render(tmp: string, environment: Environment, projectEnvFile = ".env"): RenderedConfig {
  const rendered = execFileSync(
    "docker",
    [
      "compose",
      "-f",
      path.join(tmp, environment.file),
      "--env-file",
      path.join(tmp, projectEnvFile),
      "config",
      "--format",
      "json",
    ],
    { encoding: "utf8", env: dockerEnv() },
  );
  return JSON.parse(rendered) as RenderedConfig;
}

describe("auth-only Dokploy compose project", () => {
  it("declares exactly one internal service per environment", () => {
    // Source anchors keep the contract even when Docker is unavailable.
    for (const environment of ENVIRONMENTS) {
      const text = composeText(environment);
      expect(text).toMatch(/^services:\n {2}[a-z0-9-]+:\n/m);
      expect(text, "auth must not be published through Traefik").not.toMatch(/traefik\./);
      expect(text, "auth must not publish a port").not.toMatch(/^\s+ports:/m);
      expect(text, "container_name collides in Swarm").not.toMatch(/^\s+container_name:/m);
      expect(text, "the alias is how the web passthrough resolves auth").toMatch(
        new RegExp(`aliases:\\n {10}- ${environment.service}\\n`),
      );
      expect(text).toContain(
        `SERVICE_ACCOUNT_ID: \${SERVICE_ACCOUNT_ID:-${AUTH_SERVICE_DEFAULT_SERVICE_ACCOUNT_ID}}`,
      );
      expect(text, "Dokploy runs docker compose up; Swarm-only update_config is inert").not.toMatch(
        /^\s+update_config:/m,
      );
      expect(text, "dokploy-network must be the existing external network").toMatch(
        /dokploy-network:\n {4}external: true/,
      );
    }
  });

  it("keeps the SERVICE_ACCOUNT_ID default in sync with both source constants", () => {
    // BRAWUKA-1092 owns the whole-stack guard; this one covers the auth-only files.
    expect(
      WEB_DEFAULT_SERVICE_ACCOUNT_ID,
      "web/lib/db/cafes/meta.ts and auth-service/src/auth.mjs must agree",
    ).toBe(AUTH_SERVICE_DEFAULT_SERVICE_ACCOUNT_ID);
    for (const environment of ENVIRONMENTS) {
      expect(composeText(environment)).toContain(
        `SERVICE_ACCOUNT_ID: \${SERVICE_ACCOUNT_ID:-${AUTH_SERVICE_DEFAULT_SERVICE_ACCOUNT_ID}}`,
      );
    }
  });

  describe.skipIf(!hasDocker)("rendered contract", () => {
    it.each(ENVIRONMENTS)("renders one internal auth service for $env", (environment) => {
      const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-auth-compose-"));
      try {
        writeFixture(tmp, environment);
        const config = render(tmp, environment);

        expect(Object.keys(config.services)).toEqual([environment.service]);
        const service = config.services[environment.service];
        expect(service.image).toBe(AUTH_IMAGE);
        expect(service.container_name).toBeUndefined();
        expect(service.restart).toBe("unless-stopped");
        expect(service.ports).toBeUndefined();
        expect(service.labels).toBeUndefined();

        expect(service.environment).toMatchObject({
          NODE_ENV: "production",
          PORT: "3001",
          HOST: "0.0.0.0",
          DATABASE_URL,
          SERVICE_ACCOUNT_ID: AUTH_SERVICE_DEFAULT_SERVICE_ACCOUNT_ID,
          ...AUTH_VALUES,
        });

        expect(service.networks).toEqual({
          "dokploy-network": { aliases: [environment.service] },
        });
        expect(config.networks?.["dokploy-network"]?.external).toBe(true);

        expect(service.healthcheck).toMatchObject({
          test: [
            "CMD-SHELL",
            "wget --no-verbose --tries=1 --spider http://127.0.0.1:3001/health",
          ],
        });
      } finally {
        fs.rmSync(tmp, { recursive: true, force: true });
      }
    });

    it.each(ENVIRONMENTS)("keeps $env resource limits equal to the whole-stack auth service", (environment) => {
      const authOnly = parseYaml(composeText(environment)) as {
        services: Record<string, { deploy?: { resources?: unknown } }>;
      };
      const wholeStack = parseYaml(
        fs.readFileSync(path.join(DEPLOY, environment.wholeStack), "utf8"),
      ) as { services: Record<string, { deploy?: { resources?: unknown } }> };

      const resources = authOnly.services[environment.service]?.deploy?.resources;
      expect(resources).toEqual(wholeStack.services[environment.service]?.deploy?.resources);
      expect(resources).toEqual(environment.resources);
    });

    it.each(ENVIRONMENTS)("honours the SERVICE_ACCOUNT_ID override in $env", (environment) => {
      const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-auth-compose-"));
      try {
        writeFixture(tmp, environment, { serviceAccountId: NON_DEFAULT_SERVICE_ACCOUNT_ID });
        const config = render(tmp, environment);
        expect(config.services[environment.service].environment?.SERVICE_ACCOUNT_ID).toBe(
          NON_DEFAULT_SERVICE_ACCOUNT_ID,
        );
      } finally {
        fs.rmSync(tmp, { recursive: true, force: true });
      }
    });

    it.each(ENVIRONMENTS)("keeps auth secrets in .env.auth.$env only", (environment) => {
      const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-auth-compose-"));
      try {
        writeFixture(tmp, environment);
        const config = render(tmp, environment);
        const service = config.services[environment.service];
        const environmentKeys = Object.keys(service.environment ?? {});
        // The mounted file is the only source of the signing and Google secrets:
        // the compose `environment` block never names them.
        expect(environmentKeys).toEqual(
          expect.arrayContaining(["NODE_ENV", "PORT", "HOST", "DATABASE_URL", "SERVICE_ACCOUNT_ID"]),
        );
        for (const key of AUTH_SECRET_KEYS) {
          expect(environmentKeys).toContain(key);
        }
        const text = composeText(environment);
        for (const key of AUTH_SECRET_KEYS) {
          expect(text, `${key} must not be inlined in the compose file`).not.toMatch(
            new RegExp(`^\\s+${key}:`, "m"),
          );
        }
        const yaml = parseYaml(text) as {
          services: Record<
            string,
            { env_file?: string[]; environment?: Record<string, string> }
          >;
        };
        expect(yaml.services[environment.service].env_file).toEqual([
          `.env.auth.${environment.env}`,
        ]);
        expect(Object.keys(yaml.services[environment.service].environment ?? {})).toEqual([
          "NODE_ENV",
          "PORT",
          "HOST",
          "DATABASE_URL",
          "SERVICE_ACCOUNT_ID",
        ]);
        expect(text.match(new RegExp(`^\\s+- \\.env\\.auth\\.${environment.env}$`, "gm"))).toHaveLength(1);
      } finally {
        fs.rmSync(tmp, { recursive: true, force: true });
      }
    });

    it.each(ENVIRONMENTS)("renders when the auth env file is also the project environment for $env", (environment) => {
      // The issue's manual check passes the auth env file itself as the compose
      // project environment. A deployment may instead use the Dokploy project
      // Environment tab; both shapes must resolve the same service contract.
      const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-auth-compose-"));
      try {
        fs.copyFileSync(path.join(DEPLOY, environment.file), path.join(tmp, environment.file));
        const composite = [
          `AUTH_IMAGE=${AUTH_IMAGE}`,
          `DATABASE_URL=${DATABASE_URL}`,
          ...Object.entries(AUTH_VALUES).map(([key, value]) => `${key}=${value}`),
        ];
        fs.writeFileSync(path.join(tmp, `.env.auth.${environment.env}`), `${composite.join("\n")}\n`);
        const config = render(tmp, environment, `.env.auth.${environment.env}`);

        expect(Object.keys(config.services)).toEqual([environment.service]);
        expect(config.services[environment.service].ports).toBeUndefined();
        expect(config.services[environment.service].labels).toBeUndefined();
        expect(config.services[environment.service].networks).toEqual({
          "dokploy-network": { aliases: [environment.service] },
        });
      } finally {
        fs.rmSync(tmp, { recursive: true, force: true });
      }
    });

    it.each(ENVIRONMENTS)("fails closed without the reviewed digest in $env", (environment) => {
      const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-auth-compose-"));
      try {
        writeFixture(tmp, environment, { authImage: "" });
        const result = spawnSync(
          "docker",
          [
            "compose",
            "-f",
            path.join(tmp, environment.file),
            "--env-file",
            path.join(tmp, ".env"),
            "config",
          ],
          { encoding: "utf8", env: dockerEnv() },
        );
        expect(result.status, "an empty AUTH_IMAGE must fail closed").not.toBe(0);
        expect(`${result.stderr}${result.stdout}`).toMatch(/AUTH_IMAGE must be the reviewed auth-service digest/);
      } finally {
        fs.rmSync(tmp, { recursive: true, force: true });
      }
    });

    it.each(ENVIRONMENTS)("fails closed when the auth env file is missing in $env", (environment) => {
      const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-auth-compose-"));
      try {
        writeFixture(tmp, environment, { includeAuthEnv: false });
        const result = spawnSync(
          "docker",
          [
            "compose",
            "-f",
            path.join(tmp, environment.file),
            "--env-file",
            path.join(tmp, ".env"),
            "config",
          ],
          { encoding: "utf8", env: dockerEnv() },
        );
        expect(result.status, "a missing .env.auth file must fail closed").not.toBe(0);
        expect(`${result.stderr}${result.stdout}`).toMatch(
          new RegExp(`\\.env\\.auth\\.${environment.env}[^\\n]*not found`),
        );
      } finally {
        fs.rmSync(tmp, { recursive: true, force: true });
      }
    });
  });
});
