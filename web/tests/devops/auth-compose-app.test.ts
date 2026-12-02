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
 * one internal service, no ingress, the `auth-<env>` alias, and — BRAWUKA-1108
 * — every auth value from the Compose project environment with no mounted
 * secret file.
 */
const REPO_ROOT = path.resolve(__dirname, "../../..");
const DEPLOY = path.join(REPO_ROOT, "deploy/dokploy");
const AUTH_SERVICE_SOURCE = path.join(REPO_ROOT, "auth-service/src/auth.mjs");
const API_META_SOURCE = path.join(REPO_ROOT, "api-service/service/cafes/meta.go");
const NON_DEFAULT_SERVICE_ACCOUNT_ID = "8b6f0c3d-2a4e-4f5b-9c7d-1e2f3a4b5c6d";
const AUTH_IMAGE = `ghcr.io/example/coffeemode-auth@sha256:${"a".repeat(64)}`;
const DATABASE_URL = "postgres://app:stub@db.invalid:5432/coffeemode?sslmode=disable";
/**
 * BRAWUKA-1108: all four auth values are credentials of the auth Compose
 * project. The Dokploy Environment tab is the only source; the project mounts
 * no file, so the repo checkout carries no secret.
 */
const AUTH_VALUES = {
  BETTER_AUTH_URL: "https://auth.invalid",
  BETTER_AUTH_SECRET: "auth-signing-secret-value",
  GOOGLE_CLIENT_ID: "synthetic-google-client-id",
  GOOGLE_CLIENT_SECRET: "google-client-secret-value",
} as const;
const AUTH_KEYS = Object.keys(AUTH_VALUES) as Array<keyof typeof AUTH_VALUES>;

/** The single default UUID both services use; never duplicated in this file. */
function readDefaultServiceAccountId(file: string): string {
  const source = fs.readFileSync(file, "utf8");
  const match = source.match(
    /(?:const DEFAULT_SERVICE_ACCOUNT_ID|DefaultServiceAccountID)\s*=\s*"([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})"/i,
  );
  if (!match) throw new Error(`cannot read DefaultServiceAccountID from ${file}`);
  return match[1];
}

const AUTH_SERVICE_DEFAULT_SERVICE_ACCOUNT_ID =
  readDefaultServiceAccountId(AUTH_SERVICE_SOURCE);
const API_DEFAULT_SERVICE_ACCOUNT_ID = readDefaultServiceAccountId(API_META_SOURCE);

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

/** Project environment fixture: the only source of every auth value. */
function writeFixture(
  tmp: string,
  environment: Environment,
  {
    authImage = AUTH_IMAGE,
    databaseUrl = DATABASE_URL,
    serviceAccountId,
    omitAuthKey,
  }: {
    authImage?: string;
    databaseUrl?: string;
    serviceAccountId?: string;
    /** Omits one auth key, which is how a missing project credential renders. */
    omitAuthKey?: keyof typeof AUTH_VALUES;
  } = {},
): void {
  fs.copyFileSync(path.join(DEPLOY, environment.file), path.join(tmp, environment.file));
  const projectEnv = [`AUTH_IMAGE=${authImage}`, `DATABASE_URL=${databaseUrl}`];
  for (const [key, value] of Object.entries(AUTH_VALUES)) {
    if (key !== omitAuthKey) projectEnv.push(`${key}=${value}`);
  }
  if (serviceAccountId) projectEnv.push(`SERVICE_ACCOUNT_ID=${serviceAccountId}`);
  fs.writeFileSync(path.join(tmp, ".env"), `${projectEnv.join("\n")}\n`);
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

const MISSING_AUTH_CASES = ENVIRONMENTS.flatMap((environment) =>
  AUTH_KEYS.map((key) => ({ environment, key, label: environment.env })),
);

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

  it("reads every auth value from the project environment without a secret file", () => {
    // BRAWUKA-1108: Dokploy clones the repo into `code/`; an untracked
    // `.env.auth.<env>` disappears and a mounted env_file fails the deploy.
    for (const environment of ENVIRONMENTS) {
      const text = composeText(environment);
      expect(text, "the auth project must not mount a secret file").not.toMatch(
        /^\s+env_file:/m,
      );
      expect(text, "no auth secret file may be referenced").not.toContain(".env.auth");
      for (const key of AUTH_KEYS) {
        expect(text, `${key} must interpolate from the project environment`).toMatch(
          new RegExp(`^ {6}${key}: \\$\\{${key}:\\?${key} must be set in the auth compose project environment\\}$`, "m"),
        );
        expect(text, `${key} must not carry a literal value`).not.toContain(AUTH_VALUES[key]);
      }
      expect(text, "the whole-stack files remain the only mounted-file path").not.toContain(
        "env_file",
      );
    }
  });

  it("ships no auth env template", () => {
    // Deleting the tracked examples removes the file dependency from the
    // deploy path; a manual whole-stack run creates its file by hand.
    for (const environment of ENVIRONMENTS) {
      expect(
        fs.existsSync(path.join(DEPLOY, `.env.auth.${environment.env}.example`)),
        `${environment.env} must not ship an auth env template`,
      ).toBe(false);
    }
  });

  it("keeps the SERVICE_ACCOUNT_ID default in sync with both source constants", () => {
    // BRAWUKA-1092 owns the whole-stack guard; this one covers the auth-only files.
    expect(
      API_DEFAULT_SERVICE_ACCOUNT_ID,
      "api-service/service/cafes/meta.go and auth-service/src/auth.mjs must agree",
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
        // Clean-clone shape: no host file exists next to the compose file.
        expect(fs.existsSync(path.join(tmp, `.env.auth.${environment.env}`))).toBe(false);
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
          ...AUTH_VALUES,
          SERVICE_ACCOUNT_ID: AUTH_SERVICE_DEFAULT_SERVICE_ACCOUNT_ID,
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

    it.each(ENVIRONMENTS)("passes a SERVICE_ACCOUNT_ID from the project environment in $env", (environment) => {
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

    it.each(ENVIRONMENTS)("reads all four auth values from the project env for $env", (environment) => {
      const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-auth-compose-"));
      try {
        writeFixture(tmp, environment);
        const config = render(tmp, environment);
        const service = config.services[environment.service];
        // The Compose project environment is the only source of every auth value.
        expect(service.environment).toMatchObject(AUTH_VALUES);
        expect(Object.keys(service.environment ?? {})).toEqual(
          expect.arrayContaining([
            "NODE_ENV",
            "PORT",
            "HOST",
            "DATABASE_URL",
            "SERVICE_ACCOUNT_ID",
            ...AUTH_KEYS,
          ]),
        );
        const yaml = parseYaml(composeText(environment)) as {
          services: Record<
            string,
            { env_file?: string[]; environment?: Record<string, string> }
          >;
        };
        expect(yaml.services[environment.service].env_file).toBeUndefined();
        expect(Object.keys(yaml.services[environment.service].environment ?? {})).toEqual([
          "NODE_ENV",
          "PORT",
          "HOST",
          "DATABASE_URL",
          "BETTER_AUTH_URL",
          "BETTER_AUTH_SECRET",
          "GOOGLE_CLIENT_ID",
          "GOOGLE_CLIENT_SECRET",
          "SERVICE_ACCOUNT_ID",
        ]);
        // This project has one service and no web app. The web Dokploy
        // application is a separate resource whose only auth value is
        // AUTH_SERVICE_URL, so no auth secret can reach it.
        // compose-env-contract.test.ts pins that side of the boundary.
        expect(Object.keys(config.services)).toEqual([environment.service]);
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

    it.each(MISSING_AUTH_CASES)(
      "fails closed without $key in the $label project env",
      ({ environment, key }) => {
        const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-auth-compose-"));
        try {
          writeFixture(tmp, environment, { omitAuthKey: key });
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
          expect(result.status, `a missing ${key} must fail closed`).not.toBe(0);
          expect(`${result.stderr}${result.stdout}`).toMatch(
            new RegExp(`${key} must be set in the auth compose project environment`),
          );
        } finally {
          fs.rmSync(tmp, { recursive: true, force: true });
        }
      },
    );
  });
});
