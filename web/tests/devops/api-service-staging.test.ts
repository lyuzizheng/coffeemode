import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { describe, expect, it } from "vitest";

/**
 * BRAWUKA-1122: the product API cutover deploys `api-service` as its own
 * internal Dokploy Compose project, and the web image must be built with
 * `API_SERVICE_URL`. `next.config.ts` evaluates `rewrites()` during
 * `next build`, so the runtime environment variable alone leaves every product
 * `/api/*` answering 404 from the web image — the 2026-12-03 staging outage.
 *
 * This suite pins both halves of that contract.
 */
const REPO_ROOT = path.resolve(__dirname, "../../..");
const DEPLOY = path.join(REPO_ROOT, "deploy/dokploy");
const COMPOSE_FILE = path.join(DEPLOY, "docker-compose.api.staging.yml");
const WEB_DOCKERFILE = path.join(REPO_ROOT, "web/Dockerfile");
const NEXT_CONFIG = path.join(REPO_ROOT, "web/next.config.ts");

const DATABASE_URL = "postgres://app:stub@db.invalid:5432/coffeemode?sslmode=disable";

/** Every value the API Compose project environment must supply. */
const REQUIRED_VALUES = {
  DATABASE_URL,
  POI_SERVICE_URL: "https://poi.invalid",
  POI_SERVICE_TOKEN: "poi-token-value",
  IMAGE_SERVICE_URL: "https://images.invalid",
  IMAGE_SERVICE_TOKEN: "image-token-value",
  TURNSTILE_SECRET_KEY: "turnstile-secret-value",
} as const;

interface RenderedService {
  image?: string;
  restart?: string;
  build?: { context?: string; dockerfile?: string };
  environment?: Record<string, string>;
  networks?: Record<string, { aliases?: string[] }>;
  healthcheck?: { test?: string[] };
  ports?: unknown[];
  labels?: Record<string, string> | string[];
}

interface RenderedConfig {
  services: Record<string, RenderedService>;
  networks?: Record<string, { external?: boolean }>;
}

/**
 * Compose gives the shell environment precedence over `--env-file`; the
 * integration gate exports `DATABASE_URL`. Keep only what Docker needs so the
 * fixture stays authoritative.
 */
function dockerEnv(): NodeJS.ProcessEnv {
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

function writeFixture(
  tmp: string,
  { omitKey }: { omitKey?: keyof typeof REQUIRED_VALUES } = {},
): void {
  fs.copyFileSync(COMPOSE_FILE, path.join(tmp, "docker-compose.api.staging.yml"));
  const lines = Object.entries(REQUIRED_VALUES)
    .filter(([key]) => key !== omitKey)
    .map(([key, value]) => `${key}=${value}`);
  fs.writeFileSync(path.join(tmp, ".env"), `${lines.join("\n")}\n`);
}

function render(tmp: string): RenderedConfig {
  const rendered = execFileSync(
    "docker",
    ["compose", "-f", path.join(tmp, "docker-compose.api.staging.yml"), "--env-file", path.join(tmp, ".env"), "config", "--format", "json"],
    { encoding: "utf8", env: dockerEnv() },
  );
  return JSON.parse(rendered) as RenderedConfig;
}

describe("api-only staging Dokploy compose project", () => {
  const text = fs.readFileSync(COMPOSE_FILE, "utf8");

  it("declares exactly one internal service on the existing dokploy network", () => {
    expect(text).toMatch(/^services:\n {2}api-staging:\n/m);
    expect(text, "the API must not be published through Traefik").not.toMatch(/traefik\./);
    expect(text, "the API must not publish a port").not.toMatch(/^\s+ports:/m);
    expect(text, "container_name collides in Swarm").not.toMatch(/^\s+container_name:/m);
    expect(text, "Dokploy runs docker compose up; Swarm-only update_config is inert").not.toMatch(
      /^\s+update_config:/m,
    );
    expect(text, "the alias is how the web rewrite resolves the API").toMatch(
      /aliases:\n {10}- api-staging\n/,
    );
    expect(text, "dokploy-network must be the existing external network").toMatch(
      /dokploy-network:\n {4}external: true/,
    );
  });

  it("keeps boot migrations off until the legacy ledger is converted", () => {
    // The staging schema_migrations table is the retired web runner's
    // (name, applied_at) shape; golang-migrate expects (version, dirty).
    expect(text).toContain('RUN_MIGRATIONS_ON_BOOT: "false"');
  });

  it("fails closed on every missing project credential", () => {
    for (const key of Object.keys(REQUIRED_VALUES)) {
      expect(text).toContain(`\${${key}:?`);
    }
  });

  it.skipIf(!hasDocker)("renders the api service with the staging contract", () => {
    const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-api-compose-"));
    try {
      writeFixture(tmp);
      const config = render(tmp);
      expect(Object.keys(config.services)).toEqual(["api-staging"]);
      expect(config.networks?.["dokploy-network"]?.external).toBe(true);

      const api = config.services["api-staging"];
      expect(api?.environment?.SITE_URL).toBe("https://staging.cafemood.app");
      expect(api?.environment?.ALLOWED_HOSTS).toBe("staging.cafemood.app");
      expect(api?.environment?.AUTH_SERVICE_URL).toBe("http://auth-staging:3001");
      expect(api?.environment?.BETA_MODE).toBe("0");
      expect(api?.environment?.RUN_MIGRATIONS_ON_BOOT).toBe("false");
      for (const [key, value] of Object.entries(REQUIRED_VALUES)) {
        expect(api?.environment?.[key], `${key} must reach the container`).toBe(value);
      }
      expect(api?.networks?.["dokploy-network"]?.aliases).toContain("api-staging");
      expect(api?.healthcheck?.test?.join(" ")).toContain("/api/health");
      expect(api?.build?.context).toBeTruthy();
      expect(api?.ports, "no host port may be published").toBeUndefined();
    } finally {
      fs.rmSync(tmp, { recursive: true, force: true });
    }
  });

  it.skipIf(!hasDocker)("fails closed when a project credential is missing", () => {
    const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-api-compose-"));
    try {
      writeFixture(tmp, { omitKey: "TURNSTILE_SECRET_KEY" });
      expect(() => render(tmp)).toThrow(/TURNSTILE_SECRET_KEY/);
    } finally {
      fs.rmSync(tmp, { recursive: true, force: true });
    }
  });
});

describe("web image API cutover build argument", () => {
  const dockerfile = fs.readFileSync(WEB_DOCKERFILE, "utf8");
  const nextConfig = fs.readFileSync(NEXT_CONFIG, "utf8");

  it("reads the rewrite destination from API_SERVICE_URL", () => {
    expect(nextConfig).toContain("process.env.API_SERVICE_URL");
    expect(nextConfig).toContain("beforeFiles");
  });

  it("declares the build argument before next build", () => {
    const argIndex = dockerfile.indexOf("ARG API_SERVICE_URL");
    const buildIndex = dockerfile.indexOf("RUN npm run build");
    expect(argIndex, "web/Dockerfile must declare ARG API_SERVICE_URL").toBeGreaterThan(-1);
    expect(buildIndex).toBeGreaterThan(-1);
    expect(argIndex, "the argument must be in scope during next build").toBeLessThan(buildIndex);
    expect(dockerfile).toContain("ENV API_SERVICE_URL=${API_SERVICE_URL}");
  });

  it("fails closed instead of shipping an image with no product API", () => {
    expect(dockerfile).toMatch(/RUN test -n "\$\{API_SERVICE_URL\}"/);
  });
});
