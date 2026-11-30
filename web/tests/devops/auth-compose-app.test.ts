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
 * one internal service, no ingress, the `auth-<env>` alias, and every credential
 * from the Compose project environment.
 *
 * BRAWUKA-1107: the file used to be mounted with `env_file`. Dokploy clones the
 * repository into a fresh `code/` directory at each deploy, and the gitignored
 * file is not in that clone, so the deploy failed with
 * `env file ... not found` before the container could start. The mounted shape
 * is gone; the signing pair is a project credential like the Google pair.
 */
const REPO_ROOT = path.resolve(__dirname, "../../..");
const DEPLOY = path.join(REPO_ROOT, "deploy/dokploy");
const AUTH_SERVICE_SOURCE = path.join(REPO_ROOT, "auth-service/src/auth.mjs");
const WEB_META_SOURCE = path.join(REPO_ROOT, "web/lib/db/cafes/meta.ts");
const NON_DEFAULT_SERVICE_ACCOUNT_ID = "8b6f0c3d-2a4e-4f5b-9c7d-1e2f3a4b5c6d";
const AUTH_IMAGE = `ghcr.io/example/coffeemode-auth@sha256:${"a".repeat(64)}`;
const DATABASE_URL = "postgres://app:stub@db.invalid:5432/coffeemode?sslmode=disable";
/**
 * BRAWUKA-1107: the signing pair is a credential of the auth Compose project
 * (the Dokploy Environment tab), not of a file inside the checkout.
 */
const AUTH_PROJECT_VALUES = {
  BETTER_AUTH_URL: "https://auth.invalid",
  BETTER_AUTH_SECRET: "auth-signing-secret-value",
} as const;
const AUTH_PROJECT_KEYS = Object.keys(AUTH_PROJECT_VALUES) as Array<
  keyof typeof AUTH_PROJECT_VALUES
>;
/**
 * BRAWUKA-1102: the Google pair is a credential of the auth Compose project,
 * not of the mounted `.env.auth.<env>` file. The Dokploy Environment tab is the
 * only place an operator sets it.
 */
const GOOGLE_VALUES = {
  GOOGLE_CLIENT_ID: "synthetic-google-client-id",
  GOOGLE_CLIENT_SECRET: "google-client-secret-value",
} as const;
const GOOGLE_KEYS = Object.keys(GOOGLE_VALUES) as Array<keyof typeof GOOGLE_VALUES>;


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

/** Split fixture: one project `.env` for interpolation, no mounted auth file. */
function writeFixture(
  tmp: string,
  environment: Environment,
  {
    authImage = AUTH_IMAGE,
    databaseUrl = DATABASE_URL,
    serviceAccountId,
    authUrl = AUTH_PROJECT_VALUES.BETTER_AUTH_URL,
    authSecret = AUTH_PROJECT_VALUES.BETTER_AUTH_SECRET,
    googleClientId = GOOGLE_VALUES.GOOGLE_CLIENT_ID,
    googleClientSecret = GOOGLE_VALUES.GOOGLE_CLIENT_SECRET,
  }: {
    authImage?: string;
    databaseUrl?: string;
    serviceAccountId?: string;
    /** `null` omits the key, which is how a missing project credential renders. */
    authUrl?: string | null;
    authSecret?: string | null;
    googleClientId?: string | null;
    googleClientSecret?: string | null;
  } = {},
): void {
  fs.copyFileSync(path.join(DEPLOY, environment.file), path.join(tmp, environment.file));
  const projectEnv = [`AUTH_IMAGE=${authImage}`, `DATABASE_URL=${databaseUrl}`];
  if (authUrl !== null) projectEnv.push(`BETTER_AUTH_URL=${authUrl}`);
  if (authSecret !== null) projectEnv.push(`BETTER_AUTH_SECRET=${authSecret}`);
  if (googleClientId !== null) projectEnv.push(`GOOGLE_CLIENT_ID=${googleClientId}`);
  if (googleClientSecret !== null) projectEnv.push(`GOOGLE_CLIENT_SECRET=${googleClientSecret}`);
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
      expect(
        text,
        "a file in the checkout cannot hold a secret: Dokploy re-clones it (BRAWUKA-1107)",
      ).not.toMatch(/^\s+env_file:/m);
      expect(text, "the auth-only project must not mount .env.auth.<env>").not.toMatch(
        /^\s*-\s*\.env\.auth\./m,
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

  it("keeps the auth env examples for manual whole-stack runs only", () => {
    // BRAWUKA-1102/1107: the Dokploy Environment tab supplies all four auth
    // credentials to the auth-only project. The example files document the
    // legacy whole-stack manual run, which still mounts them.
    for (const environment of ENVIRONMENTS) {
      const example = fs.readFileSync(
        path.join(DEPLOY, `.env.auth.${environment.env}.example`),
        "utf8",
      );
      const keys = example
        .split("\n")
        .filter((line) => /^[A-Za-z_][A-Za-z0-9_]*=/.test(line))
        .map((line) => line.slice(0, line.indexOf("=")));
      expect(keys, `${environment.env} example must not carry the Google pair`).toEqual([
        "BETTER_AUTH_URL",
        "BETTER_AUTH_SECRET",
      ]);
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
          ...AUTH_PROJECT_VALUES,
          ...GOOGLE_VALUES,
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

    it.each(ENVIRONMENTS)("reads every auth credential from the project env for $env", (environment) => {
      const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-auth-compose-"));
      try {
        writeFixture(tmp, environment);
        const config = render(tmp, environment);
        const service = config.services[environment.service];
        const environmentKeys = Object.keys(service.environment ?? {});
        // The Compose project environment is the only source of every credential.
        expect(service.environment).toMatchObject({
          ...AUTH_PROJECT_VALUES,
          ...GOOGLE_VALUES,
        });
        expect(environmentKeys).toEqual(
          expect.arrayContaining([
            "NODE_ENV",
            "PORT",
            "HOST",
            "DATABASE_URL",
            "SERVICE_ACCOUNT_ID",
            ...AUTH_PROJECT_KEYS,
            ...GOOGLE_KEYS,
          ]),
        );
        const text = composeText(environment);
        for (const key of [...AUTH_PROJECT_KEYS, ...GOOGLE_KEYS]) {
          expect(text, `${key} must interpolate from the project environment`).toMatch(
            new RegExp(`^ {6}${key}: \\$\\{${key}:\\?`, "m"),
          );
        }
        const yaml = parseYaml(text) as {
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
          "BETTER_AUTH_URL",
          "BETTER_AUTH_SECRET",
          "DATABASE_URL",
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

    it.each(ENVIRONMENTS)("renders from the project environment alone for $env", (environment) => {
      // BRAWUKA-1107 reproduction: the deploy checkout carries only tracked
      // files, so `.env.auth.<env>` is absent. The project environment alone
      // must be enough to render the service.
      const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-auth-compose-"));
      try {
        writeFixture(tmp, environment);
        expect(fs.readdirSync(tmp).filter((name) => name.startsWith(".env.auth."))).toEqual([]);
        const config = render(tmp, environment);
        const service = config.services[environment.service];
        expect(service.environment).toMatchObject({
          BETTER_AUTH_URL: AUTH_PROJECT_VALUES.BETTER_AUTH_URL,
          BETTER_AUTH_SECRET: AUTH_PROJECT_VALUES.BETTER_AUTH_SECRET,
        });
        expect(service.ports).toBeUndefined();
        expect(service.labels).toBeUndefined();
        expect(service.networks).toEqual({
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

    it.each(ENVIRONMENTS)("fails closed without the Google pair in the $env project env", (environment) => {
      const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-auth-compose-"));
      try {
        writeFixture(tmp, environment, { googleClientId: null, googleClientSecret: null });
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
        expect(result.status, "a missing Google pair must fail closed").not.toBe(0);
        // Compose reports whichever `:?` guard it interpolates first, and that
        // order is not stable across environments (BRAWUKA-1105). Accept
        // either name; the per-variable tests below pin each guard.
        expect(`${result.stderr}${result.stdout}`).toMatch(
          /GOOGLE_CLIENT_(ID|SECRET) must be set in the auth compose project environment/,
        );
      } finally {
        fs.rmSync(tmp, { recursive: true, force: true });
      }
    });

    it.each(ENVIRONMENTS)("fails closed without the Google client id in $env", (environment) => {
      const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-auth-compose-"));
      try {
        writeFixture(tmp, environment, { googleClientId: null });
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
        expect(result.status, "a missing Google client id must fail closed").not.toBe(0);
        expect(`${result.stderr}${result.stdout}`).toMatch(
          /GOOGLE_CLIENT_ID must be set in the auth compose project environment/,
        );
      } finally {
        fs.rmSync(tmp, { recursive: true, force: true });
      }
    });

    it.each(ENVIRONMENTS)("fails closed without the Google client secret in $env", (environment) => {
      const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-auth-compose-"));
      try {
        writeFixture(tmp, environment, { googleClientSecret: null });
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
        expect(result.status, "a missing Google client secret must fail closed").not.toBe(0);
        expect(`${result.stderr}${result.stdout}`).toMatch(
          /GOOGLE_CLIENT_SECRET must be set in the auth compose project environment/,
        );
      } finally {
        fs.rmSync(tmp, { recursive: true, force: true });
      }
    });

    it.each(ENVIRONMENTS)("fails closed without BETTER_AUTH_URL in the $env project env", (environment) => {
      const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-auth-compose-"));
      try {
        writeFixture(tmp, environment, { authUrl: null });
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
        expect(result.status, "a missing BETTER_AUTH_URL must fail closed").not.toBe(0);
        expect(`${result.stderr}${result.stdout}`).toMatch(
          /BETTER_AUTH_URL must be set in the auth compose project environment/,
        );
      } finally {
        fs.rmSync(tmp, { recursive: true, force: true });
      }
    });

    it.each(ENVIRONMENTS)("fails closed without BETTER_AUTH_SECRET in the $env project env", (environment) => {
      const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-auth-compose-"));
      try {
        writeFixture(tmp, environment, { authSecret: null });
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
        expect(result.status, "a missing BETTER_AUTH_SECRET must fail closed").not.toBe(0);
        expect(`${result.stderr}${result.stdout}`).toMatch(
          /BETTER_AUTH_SECRET must be set in the auth compose project environment/,
        );
      } finally {
        fs.rmSync(tmp, { recursive: true, force: true });
      }
    });
  });
});
