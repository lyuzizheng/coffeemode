import { execFileSync, spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { describe, expect, it } from "vitest";

/**
 * BRAWUKA-1015: `deploy/dokploy/.env.prod` is a compose `env_file` mounted into
 * the web container, so every key in it is readable by the application process.
 * The Postgres bootstrap credentials and the recovery-role URL therefore live
 * outside it: `.env.prod.db` is referenced by `db-prod` alone, and RESTORE_URL
 * is operator-shell only. This suite is the regression contract for that split.
 */
const REPO_ROOT = path.resolve(__dirname, "../../..");
const DEPLOY = path.join(REPO_ROOT, "deploy/dokploy");
const APP_ENV = path.join(DEPLOY, ".env.prod.example");
const DB_ENV = path.join(DEPLOY, ".env.prod.db.example");
const AUTH_ENV = path.join(DEPLOY, ".env.auth.prod.example");
const STAGING_APP_ENV = path.join(DEPLOY, ".env.staging.example");
const COMPOSE = path.join(DEPLOY, "docker-compose.prod.yml");
const STAGING_COMPOSE = path.join(DEPLOY, "docker-compose.staging.yml");
const AUTH_SOURCE = path.join(REPO_ROOT, "auth-service/src/auth.mjs");
const WEB_META_SOURCE = path.join(REPO_ROOT, "web/lib/db/cafes/meta.ts");

const BOOTSTRAP_KEYS = ["POSTGRES_DB", "POSTGRES_USER", "POSTGRES_PASSWORD", "APP_DB_PASSWORD"];
const FORBIDDEN_IN_APP_ENV = [...BOOTSTRAP_KEYS, "RESTORE_URL", "STAGING_RESTORE_URL", "PROD_RESTORE_URL"];
const AUTH_SECRET_KEYS = ["BETTER_AUTH_SECRET", "GOOGLE_CLIENT_SECRET"];
const AUTH_SECRET_VALUES = ["auth-signing-secret-value", "google-client-secret-value"];
const NON_DEFAULT_SERVICE_ACCOUNT_ID = "8b6f0c3d-2a4e-4f5b-9c7d-1e2f3a4b5c6d";
const UUID_LITERAL = "[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}";

/** Keys defined in an env file (ignores comments and blank lines). */
function envKeys(file: string): string[] {
  return fs
    .readFileSync(file, "utf8")
    .split("\n")
    .filter((line) => /^[A-Za-z_][A-Za-z0-9_]*=/.test(line))
    .map((line) => line.slice(0, line.indexOf("=")));
}

/** Unquoted value of one key in an env file. */
function envValue(file: string, key: string): string | undefined {
  const line = fs
    .readFileSync(file, "utf8")
    .split("\n")
    .find((candidate) => candidate.startsWith(`${key}=`));
  return line?.slice(key.length + 1);
}

/** The YAML block of one service, from its two-space key to the next one. */
function serviceBlock(name: string): string {
  const text = fs.readFileSync(COMPOSE, "utf8");
  const start = text.indexOf(`\n  ${name}:\n`);
  expect(start, `service ${name} is missing from the prod compose`).toBeGreaterThan(-1);
  const rest = text.slice(start + 1);
  const next = rest.slice(1).search(/\n {2}[a-z0-9-]+:\n/);
  return next === -1 ? rest : rest.slice(0, next + 1);
}

function envFileEntries(block: string): string[] {
  const match = block.match(/\n {4}env_file:\n((?: {6}- .*\n)+)/);
  if (!match) return [];
  return match[1]
    .split("\n")
    .map((line) => line.trim().replace(/^- /, ""))
    .filter(Boolean);
}

/**
 * The inline default of `const DEFAULT_SERVICE_ACCOUNT_ID = "<uuid>"`.
 * BRAWUKA-1092: the exact shape is intentional. A rename or a computed value
 * fails this guard instead of silently skipping the drift check.
 */
function sourceDefault(file: string): string {
  const match = fs.readFileSync(file, "utf8").match(new RegExp(`const DEFAULT_SERVICE_ACCOUNT_ID = "(${UUID_LITERAL})";`));
  expect(match, `${path.relative(REPO_ROOT, file)} must declare DEFAULT_SERVICE_ACCOUNT_ID as an inline UUID literal`).not.toBeNull();
  return match?.[1] ?? "";
}

/** The inline fallback of `${SERVICE_ACCOUNT_ID:-<uuid>}` in a compose file. */
function composeDefault(file: string): string {
  const match = fs.readFileSync(file, "utf8").match(new RegExp(`\\$\\{SERVICE_ACCOUNT_ID:-(${UUID_LITERAL})\\}`));
  expect(match, `${path.relative(REPO_ROOT, file)} must default SERVICE_ACCOUNT_ID to an inline UUID`).not.toBeNull();
  return match?.[1] ?? "";
}

const hasDocker = (() => {
  try {
    execFileSync("docker", ["compose", "version"], { stdio: "ignore" });
    return true;
  } catch {
    return false;
  }
})();

/** Interpolation values for every `${VAR:?}` the given compose file declares. */
function interpolationEnv(composeFile: string = COMPOSE, extra: string[] = []): string {
  const composeText = fs.readFileSync(composeFile, "utf8");
  const names = [...composeText.matchAll(/\$\{([A-Z0-9_]+):\?/g)].map((match) => match[1]);
  return [...[...new Set(names)].map((name) => `${name}=stub`), ...extra].join("\n") + "\n";
}

/** Synthetic compose fixture; never real secrets. */
function writeProdFixture(tmp: string, { authEnv = true } = {}): void {
  fs.copyFileSync(COMPOSE, path.join(tmp, "docker-compose.prod.yml"));
  fs.writeFileSync(
    path.join(tmp, ".env.prod"),
    "DATABASE_URL=postgres://app:stub@db.invalid:5432/coffeemode?sslmode=disable\nDIRECT_URL=postgres://app:stub@db.invalid:5432/coffeemode?sslmode=disable\n",
  );
  fs.writeFileSync(
    path.join(tmp, ".env.prod.db"),
    "POSTGRES_DB=coffeemode\nPOSTGRES_USER=postgres\nPOSTGRES_PASSWORD=db-bootstrap-secret-value\nAPP_DB_PASSWORD=app-db-secret-value\n",
  );
  if (authEnv) {
    fs.writeFileSync(
      path.join(tmp, ".env.auth.prod"),
      "BETTER_AUTH_URL=https://cafemood.app\nBETTER_AUTH_SECRET=auth-signing-secret-value\nGOOGLE_CLIENT_ID=synthetic-google-client-id\nGOOGLE_CLIENT_SECRET=google-client-secret-value\n",
    );
  }
  fs.writeFileSync(
    path.join(tmp, ".env"),
    interpolationEnv(COMPOSE, [
      // Recovery enabled in the operator shell: the value must not surface in
      // the rendered web service, and neither must any bootstrap value.
      "PROD_RESTORE_URL=postgres://operator:restore-role-secret-value@db.invalid:5432/coffeemode",
    ]),
  );
}

/** Synthetic staging compose fixture; never real secrets. */
function writeStagingFixture(tmp: string): void {
  fs.copyFileSync(STAGING_COMPOSE, path.join(tmp, "docker-compose.staging.yml"));
  fs.writeFileSync(
    path.join(tmp, ".env.staging"),
    "DATABASE_URL=postgres://app:stub@db.invalid:5432/coffeemode?sslmode=disable\nDIRECT_URL=postgres://app:stub@db.invalid:5432/coffeemode?sslmode=disable\n",
  );
  fs.writeFileSync(
    path.join(tmp, ".env.auth.staging"),
    "BETTER_AUTH_URL=https://staging.invalid\nBETTER_AUTH_SECRET=auth-signing-secret-value\nGOOGLE_CLIENT_ID=synthetic-google-client-id\nGOOGLE_CLIENT_SECRET=google-client-secret-value\n",
  );
  fs.writeFileSync(path.join(tmp, ".env"), interpolationEnv(STAGING_COMPOSE));
}

describe("prod compose environment contract", () => {
  it("keeps bootstrap and recovery credentials out of the app env file", () => {
    const keys = envKeys(APP_ENV);
    for (const key of FORBIDDEN_IN_APP_ENV) {
      expect(keys, `${key} must not be in .env.prod: that file is passed to web-prod`).not.toContain(key);
    }
  });

  it("declares the bootstrap credentials in the db-only env file", () => {
    const keys = envKeys(DB_ENV);
    for (const key of BOOTSTRAP_KEYS) expect(keys).toContain(key);
    expect(keys).not.toContain("RESTORE_URL");
  });

  it("passes .env.prod.db to db-prod and never to web-prod", () => {
    expect(envFileEntries(serviceBlock("db-prod"))).toEqual([".env.prod.db"]);
    expect(envFileEntries(serviceBlock("web-prod"))).toEqual([".env.prod"]);
    // No other service may mount the bootstrap file either.
    const text = fs.readFileSync(COMPOSE, "utf8");
    const references = text.match(/^\s*- \.env\.prod\.db$/gm) ?? [];
    expect(references.length).toBe(1);
  });

  it("passes .env.auth.prod to auth-prod and never to web-prod", () => {
    expect(envFileEntries(serviceBlock("auth-prod"))).toEqual([".env.auth.prod"]);
    expect(envFileEntries(serviceBlock("web-prod"))).toEqual([".env.prod"]);
    const text = fs.readFileSync(COMPOSE, "utf8");
    const references = text.match(/^\s*- \.env\.auth\.prod$/gm) ?? [];
    expect(references.length).toBe(1);
  });

  it("keeps auth secrets out of the app env file and pins the mounted split", () => {
    const appKeys = envKeys(APP_ENV);
    for (const key of AUTH_SECRET_KEYS) {
      expect(appKeys, `${key} must not be in .env.prod: that file is passed to web-prod`).not.toContain(key);
    }
    expect(appKeys).toContain("AUTH_SERVICE_URL");
    const authKeys = envKeys(AUTH_ENV);
    for (const key of ["BETTER_AUTH_URL", "BETTER_AUTH_SECRET"]) {
      expect(authKeys, `${key} must be declared in .env.auth.prod`).toContain(key);
    }
    // BRAWUKA-1102: the deployed auth Compose project reads the Google pair
    // from its project environment (the Dokploy Environment tab), so the
    // mounted example no longer declares it. The whole-stack fixture above
    // still passes the pair through the mounted file for a manual run.
    expect(authKeys).not.toContain("GOOGLE_CLIENT_ID");
    expect(authKeys).not.toContain("GOOGLE_CLIENT_SECRET");
  });

  it.skipIf(!hasDocker)("fails closed when the auth env file is missing", () => {
    const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-compose-contract-"));
    try {
      writeProdFixture(tmp, { authEnv: false });
      const result = spawnSync(
        "docker",
        ["compose", "-f", path.join(tmp, "docker-compose.prod.yml"), "--env-file", path.join(tmp, ".env"), "config"],
        { encoding: "utf8" },
      );
      expect(result.status, "compose config must fail when .env.auth.prod is missing").not.toBe(0);
      expect(`${result.stderr}${result.stdout}`).toMatch(/\.env\.auth\.prod[^\n]*not found/);
    } finally {
      fs.rmSync(tmp, { recursive: true, force: true });
    }
  });

  it.skipIf(!hasDocker)("renders web-prod without any bootstrap or recovery key", () => {
    const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-compose-contract-"));
    try {
      writeProdFixture(tmp);

      const rendered = execFileSync(
        "docker",
        ["compose", "-f", path.join(tmp, "docker-compose.prod.yml"), "--env-file", path.join(tmp, ".env"), "config", "--format", "json"],
        { encoding: "utf8" },
      );
      const config = JSON.parse(rendered) as {
        services: Record<string, { environment?: Record<string, string> }>;
      };
      const web = config.services["web-prod"]?.environment ?? {};
      const db = config.services["db-prod"]?.environment ?? {};
      const auth = config.services["auth-prod"]?.environment ?? {};
      for (const key of FORBIDDEN_IN_APP_ENV) {
        expect(Object.keys(web), `${key} reached web-prod`).not.toContain(key);
      }
      for (const key of AUTH_SECRET_KEYS) {
        expect(Object.keys(web), `${key} reached web-prod`).not.toContain(key);
      }
      // Only the internal service URL is shared with the web process.
      expect(
        Object.keys(web).filter((key) => key.startsWith("AUTH_") || key.startsWith("BETTER_AUTH") || key.startsWith("GOOGLE_")),
      ).toEqual(["AUTH_SERVICE_URL"]);
      expect(web.AUTH_SERVICE_URL).toBe("http://auth-prod:3001");
      // The auth container is the only consumer of its two secrets.
      expect(auth.BETTER_AUTH_SECRET).toBe("auth-signing-secret-value");
      expect(auth.GOOGLE_CLIENT_SECRET).toBe("google-client-secret-value");
      // Names are not enough: a privileged value under a harmless key would leak
      // just as well. Check the rendered values too.
      const webValues = Object.values(web).join("\n");
      for (const secret of [
        "db-bootstrap-secret-value",
        "app-db-secret-value",
        "restore-role-secret-value",
        ...AUTH_SECRET_VALUES,
      ]) {
        expect(webValues, `${secret} reached web-prod`).not.toContain(secret);
      }
      expect(db.POSTGRES_PASSWORD).toBe("db-bootstrap-secret-value");
      expect(db.APP_DB_PASSWORD).toBe("app-db-secret-value");
    } finally {
      fs.rmSync(tmp, { recursive: true, force: true });
    }
  });

  it("pins AUTH_IMAGE to a sha256 digest in both environment examples", () => {
    for (const file of [APP_ENV, STAGING_APP_ENV]) {
      const value = envValue(file, "AUTH_IMAGE");
      expect(value, `${file} must set AUTH_IMAGE`).toBeTruthy();
      expect(value, `${file} must not deploy a mutable tag`).toMatch(
        /^ghcr\.io\/[^@\s]+@sha256:[0-9a-f]{64}$/,
      );
    }
    for (const file of [COMPOSE, STAGING_COMPOSE]) {
      expect(fs.readFileSync(file, "utf8")).toContain("image: ${AUTH_IMAGE:?");
    }
  });

  it("gives both auth services a Traefik load-balancer healthcheck", () => {
    for (const [file, service] of [
      [COMPOSE, "coffeemode-auth-prod-svc"],
      [STAGING_COMPOSE, "coffeemode-auth-staging-svc"],
    ] as const) {
      const text = fs.readFileSync(file, "utf8");
      for (const suffix of [
        "loadbalancer.healthcheck.path=/health",
        "loadbalancer.healthcheck.interval=10s",
        "loadbalancer.healthcheck.timeout=3s",
      ]) {
        expect(text, `${file} is missing ${service}.${suffix}`).toContain(
          `traefik.http.services.${service}.${suffix}`,
        );
      }
    }
  });

  it("keeps the service-account default identical in compose, auth and web", () => {
    // BRAWUKA-1092: three copies, one contract. The auth guard exempts only the
    // profile UUID it knows, and the web app labels cafes with the UUID it
    // knows. A change in any single copy would split them, so read every copy
    // from its source instead of restating the value here.
    const composeDefaults = {
      prod: composeDefault(COMPOSE),
      staging: composeDefault(STAGING_COMPOSE),
    };
    expect(composeDefaults.prod, "prod and staging compose must agree on the default").toBe(
      composeDefaults.staging,
    );
    expect(
      {
        "auth-service/src/auth.mjs": sourceDefault(AUTH_SOURCE),
        "web/lib/db/cafes/meta.ts": sourceDefault(WEB_META_SOURCE),
      },
      "auth and web defaults must match the compose default",
    ).toEqual({
      "auth-service/src/auth.mjs": composeDefaults.prod,
      "web/lib/db/cafes/meta.ts": composeDefaults.prod,
    });
  });

  it.skipIf(!hasDocker)("passes SERVICE_ACCOUNT_ID from the project env to both auth services", () => {
    // BRAWUKA-1090: the identity-backfill guard compares every profile against
    // the auth rows and only exempts this one UUID. The auth container must
    // therefore read the same SERVICE_ACCOUNT_ID the web container gets; a
    // silent fallback to the default would block every sign-in once the
    // project overrides it.
    const stacks = [
      {
        label: "prod",
        file: "docker-compose.prod.yml",
        source: COMPOSE,
        services: ["auth-prod"],
        writeFixture: writeProdFixture,
      },
      {
        label: "staging",
        file: "docker-compose.staging.yml",
        source: STAGING_COMPOSE,
        services: ["auth-staging"],
        writeFixture: writeStagingFixture,
      },
    ] as const;

    for (const { label, file, source, services, writeFixture } of stacks) {
      const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-compose-contract-"));
      try {
        writeFixture(tmp);
        const baseEnv = fs.readFileSync(path.join(tmp, ".env"), "utf8");
        for (const [override, expected] of [
          ["", composeDefault(source)],
          [`SERVICE_ACCOUNT_ID=${NON_DEFAULT_SERVICE_ACCOUNT_ID}\n`, NON_DEFAULT_SERVICE_ACCOUNT_ID],
        ] as const) {
          fs.writeFileSync(path.join(tmp, ".env"), baseEnv + override);
          const rendered = execFileSync(
            "docker",
            ["compose", "-f", path.join(tmp, file), "--env-file", path.join(tmp, ".env"), "config", "--format", "json"],
            { encoding: "utf8" },
          );
          const config = JSON.parse(rendered) as {
            services: Record<string, { environment?: Record<string, string> }>;
          };
          for (const service of services) {
            expect(
              config.services[service]?.environment?.SERVICE_ACCOUNT_ID,
              `${service} must receive SERVICE_ACCOUNT_ID in ${label}`,
            ).toBe(expected);
          }
        }
      } finally {
        fs.rmSync(tmp, { recursive: true, force: true });
      }
    }
  });

  it("keeps the real bootstrap env file out of Git and configuration archives", () => {
    // Git: the tracked example stays, the real credential file is ignored.
    expect(execFileSync("git", ["-C", REPO_ROOT, "ls-files", "deploy/dokploy/.env.prod.db.example"], { encoding: "utf8" }).trim()).not.toBe("");
    const ignored = spawnSync("git", ["-C", REPO_ROOT, "check-ignore", "-q", "deploy/dokploy/.env.prod.db"]);
    expect(ignored.status, "deploy/dokploy/.env.prod.db must be gitignored").toBe(0);

    // Configuration archive: a synthetic credential file must not be packaged.
    const marker = `synthetic-marker-${process.pid}-${Date.now()}`;
    const sandbox = fs.mkdtempSync(path.join(os.tmpdir(), "coffeemode-config-archive-"));
    try {
      fs.cpSync(path.join(REPO_ROOT, "scripts/devops"), path.join(sandbox, "scripts/devops"), { recursive: true });
      fs.mkdirSync(path.join(sandbox, "deploy/dokploy"), { recursive: true });
      fs.copyFileSync(COMPOSE, path.join(sandbox, "deploy/dokploy/docker-compose.prod.yml"));
      const authMarker = `auth-marker-${process.pid}-${Date.now()}`;
      fs.writeFileSync(path.join(sandbox, "deploy/dokploy/.env.prod.db"), `POSTGRES_PASSWORD=${marker}\n`);
      fs.writeFileSync(path.join(sandbox, "deploy/dokploy/.env.prod"), `DATABASE_URL=postgres://app:${marker}@db.invalid/coffeemode\n`);
      fs.writeFileSync(path.join(sandbox, "deploy/dokploy/.env.prod.db.example"), "POSTGRES_PASSWORD=CHANGE_ME\n");
      fs.writeFileSync(path.join(sandbox, "deploy/dokploy/.env.auth.prod"), `BETTER_AUTH_SECRET=${authMarker}\n`);
      fs.writeFileSync(path.join(sandbox, "deploy/dokploy/.env.auth.staging"), `GOOGLE_CLIENT_SECRET=${authMarker}\n`);
      const out = path.join(sandbox, "out");
      execFileSync(
        "bash",
        [path.join(sandbox, "scripts/devops/backup.sh"), "--env", "prod", "--type", "vol", "--no-upload-r2", "--output-dir", out],
        { encoding: "utf8", env: { ...process.env, R2_ACCESS_KEY_ID: "", R2_SECRET_ACCESS_KEY: "" } },
      );
      const archive = fs.readdirSync(out).filter((name) => name.endsWith(".tar.gz")).sort().pop();
      expect(archive, "configuration archive was not created").toBeDefined();
      const entries = execFileSync("tar", ["-tzf", path.join(out, archive ?? "")], { encoding: "utf8" });
      expect(entries).toContain("deploy/dokploy/docker-compose.prod.yml");
      expect(entries).toContain("deploy/dokploy/.env.prod.db.example");
      expect(entries).not.toContain("deploy/dokploy/.env.prod.db\n");
      expect(entries.split("\n")).not.toContain("deploy/dokploy/.env.prod.db");
      expect(entries.split("\n")).not.toContain("deploy/dokploy/.env.prod");
      expect(entries.split("\n")).not.toContain("deploy/dokploy/.env.auth.prod");
      expect(entries.split("\n")).not.toContain("deploy/dokploy/.env.auth.staging");
      // Not just the name: no packaged file may carry the marker value.
      const extracted = path.join(sandbox, "extracted");
      fs.mkdirSync(extracted);
      execFileSync("tar", ["-xzf", path.join(out, archive ?? ""), "-C", extracted]);
      const hit = spawnSync("grep", ["-rl", marker, extracted], { encoding: "utf8" });
      expect(hit.status, "the bootstrap marker leaked into the configuration archive").toBe(1);
      const authHit = spawnSync("grep", ["-rl", authMarker, extracted], { encoding: "utf8" });
      expect(authHit.status, "the auth secret marker leaked into the configuration archive").toBe(1);
    } finally {
      fs.rmSync(sandbox, { recursive: true, force: true });
    }
  });
});
