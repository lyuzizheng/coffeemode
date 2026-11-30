import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { afterAll, describe, expect, it } from "vitest";

/**
 * BRAWUKA-1091: the release boundary must pin the standalone auth image, not
 * only the web image and the database snapshot.
 *
 * `releases.log` rows are now `<timestamp>|<web tag>|<auth image>|<snapshot>`,
 * where the auth image is the reviewed digest that ran AFTER that release; an
 * empty field means the boundary predates the auth container. Rows written
 * before this change carry three fields and still resolve.
 *
 * Every case runs the real scripts inside a throwaway checkout. `docker`,
 * `curl`, `node`, `psql` and `restore.sh` are doubles: the assertions are about
 * the commands the scripts actually issue, never a live host.
 */
const REPO_ROOT = path.resolve(__dirname, "../../..");
const DIGEST_ZERO = `sha256:${"0".repeat(64)}`;

function image(n: number): string {
  return `ghcr.io/acme/coffeemode-auth@sha256:${String(n).padStart(64, "0")}`;
}

const DOCKER_STUB = `#!/usr/bin/env bash
printf 'docker %s\\n' "$*" >> "$STUB_LOG"
SD="\${STUB_STATE_DIR:?}"
say() { cat "$SD/$1" 2>/dev/null || true; }
put() { printf '%s\\n' "$2" > "$SD/$1"; }
is_auth() { case "$1" in *auth*) return 0 ;; *) return 1 ;; esac; }

case "$1" in
  info)
    printf '%s\\n' "\${STUB_SWARM_STATE:-inactive}"
    ;;
  ps)
    # Swarm tasks carry the service label. Compose containers carry the
    # project/service labels, and the -aq form also includes stopped containers.
    if [[ "$*" == *"com.docker.swarm.service.name="*auth* && -n "\${STUB_AUTH_RUNNING:-}" ]]; then
      printf '%s\\n' "auth-container-1"
    elif [[ "$*" == *"com.docker.compose.project="* && "$*" == *"com.docker.compose.service="* ]]; then
      if [[ "$*" == *"ps -aq"* ]]; then
        [[ -n "\${STUB_AUTH_EXISTS:-}" ]] && printf '%s\\n' "auth-container-1"
      elif [[ -n "\${STUB_AUTH_EXISTS:-}" ]] && { [ -f "$SD/auth_running" ] || [ -n "\${STUB_AUTH_RUNNING:-}" ]; }; then
        printf '%s\\n' "auth-container-1"
      fi
    fi
    ;;
  inspect)
    case "$*" in
      *"{{.State.Health.Status}}"*) printf '%s\\n' "\${STUB_AUTH_STATUS:-healthy}" ;;
      *"{{.Config.Image}}"*)
        if is_auth "$*"; then say auth_image; else say container_image; fi
        ;;
      *) exit 1 ;;
    esac
    ;;
  service)
    name="\${!#}"
    case "$2" in
      inspect)
        if [[ "$*" == *"{{.Spec.TaskTemplate.ContainerSpec.Image}}"* ]]; then
          if is_auth "$name"; then say auth_image; else say service_image; fi
        elif is_auth "$name"; then
          [ -n "\${STUB_AUTH_SERVICE_EXISTS:-}" ] || exit 1
        fi
        ;;
      update)
        image=""
        previous=""
        for arg in "$@"; do
          [ "$previous" = "--image" ] && image="$arg"
          previous="$arg"
        done
        if is_auth "$name"; then
          put auth_image "$image"
          put auth_running 1
        else
          put service_image "$image"
        fi
        ;;
      scale)
        put scale_auth "$*"
        ;;
    esac
    ;;
  compose)
    last="\${!#}"
    if is_auth "$last"; then
      put auth_image "\${AUTH_IMAGE:-}"
      put auth_running 1
    else
      put container_image "coffeemode-web-prod:\${IMAGE_TAG:-}"
    fi
    put compose "$*"
    ;;
  stop)
    put stop "$*"
    ;;
esac
exit 0
`;

const CURL_STUB = `#!/usr/bin/env bash
printf 'curl %s\\n' "$*" >> "$STUB_LOG"
url="\${!#}"
case "$url" in
  */api/health) body='{"ok":true,"version":"v9.9.9-stub","boot_time":"2026-11-30T00:00:00Z"}' ;;
  */api/auth/ok) body='{"ok":true}' ;;
  *) body='ok' ;;
esac
case "$*" in
  *'%{http_code}'*) printf '%s\\n200' "$body" ;;
  *) printf '%s' "$body" ;;
esac
`;

const NOOP_STUB = `#!/usr/bin/env bash
printf '%s %s\\n' "$(basename "$0")" "$*" >> "$STUB_LOG"
exit 0
`;

const RESTORE_STUB = `#!/usr/bin/env bash
printf 'restore %s\\n' "$*" >> "$STUB_RESTORE_LOG"
exit 0
`;

const BACKUP_STUB = `#!/usr/bin/env bash
printf 'Database Archive:    %s\\n' "\${STUB_SNAPSHOT_PATH:?}"
`;

interface Tree {
  root: string;
  run: (
    script: string,
    args: string[],
    env?: Record<string, string>,
  ) => {
    ok: boolean;
    output: string;
    log: string;
    restoreLog: string;
  };
  writeHistory: (rows: HistoryRow[]) => void;
  createSnapshot: (name: string) => string;
  readHistory: () => string;
  readState: (name: string) => string;
  writeState: (name: string, value: string) => void;
}

interface HistoryRow {
  tag: string;
  /** undefined writes the legacy 3-field row; "" writes a 4-field row with no auth. */
  auth?: string;
  snapshot?: string;
}

const trees: string[] = [];

function makeTree(): Tree {
  const root = fs.mkdtempSync(
    path.join(os.tmpdir(), "coffeemode-auth-boundary-"),
  );
  trees.push(root);
  const repo = path.join(root, "repo");
  const devops = path.join(repo, "scripts", "devops");
  const bin = path.join(root, "bin");
  const state = path.join(root, "state");
  fs.cpSync(path.join(REPO_ROOT, "scripts", "devops"), devops, {
    recursive: true,
  });
  fs.mkdirSync(bin, { recursive: true });
  fs.mkdirSync(state, { recursive: true });
  fs.mkdirSync(path.join(repo, "backups", "prod"), { recursive: true });
  fs.mkdirSync(path.join(repo, "deploy", "dokploy"), { recursive: true });
  fs.mkdirSync(path.join(repo, "web", "scripts"), { recursive: true });
  fs.writeFileSync(
    path.join(repo, "web", "scripts", "migrate.mjs"),
    "// stub\n",
  );
  fs.writeFileSync(
    path.join(repo, "web", "scripts", "check-migration-drift.mjs"),
    "// stub\n",
  );
  // The auth-only compose project (BRAWUKA-1093) and the stack env file.
  for (const envName of ["staging", "prod"]) {
    fs.writeFileSync(
      path.join(repo, "deploy", "dokploy", `docker-compose.auth.${envName}.yml`),
      "services: {}\n",
    );
  }
  fs.writeFileSync(
    path.join(repo, "deploy", "dokploy", ".env.prod"),
    "DATABASE_URL=postgres://stub\n",
  );
  fs.writeFileSync(path.join(devops, "restore.sh"), RESTORE_STUB, {
    mode: 0o755,
  });
  fs.writeFileSync(path.join(devops, "backup.sh"), BACKUP_STUB, {
    mode: 0o755,
  });

  for (const [name, body] of Object.entries({
    docker: DOCKER_STUB,
    curl: CURL_STUB,
    node: NOOP_STUB,
    psql: NOOP_STUB,
    sleep: NOOP_STUB,
  })) {
    fs.writeFileSync(path.join(bin, name), body, { mode: 0o755 });
  }

  const dockerLog = path.join(root, "docker.log");
  const restoreLog = path.join(root, "restore.log");
  fs.writeFileSync(dockerLog, "");
  fs.writeFileSync(restoreLog, "");

  const baseEnv: Record<string, string> = {
    PATH: `${bin}:/bin:/usr/bin`,
    HOME: path.join(root, "home"),
    STUB_LOG: dockerLog,
    STUB_RESTORE_LOG: restoreLog,
    STUB_STATE_DIR: state,
    STUB_SWARM_STATE: "active",
    STUB_AUTH_RUNNING: "1",
    STUB_AUTH_STATUS: "healthy",
    STUB_AUTH_EXISTS: "1",
    STUB_AUTH_SERVICE_EXISTS: "1",
    AUTH_SURFACE: "compose",
    AUTH_HEALTH_ATTEMPTS: "2",
    AUTH_HEALTH_INTERVAL: "0",
  };
  fs.mkdirSync(baseEnv.HOME);

  const cleared = [
    "AUTH_IMAGE",
    "AUTH_SWARM_SERVICE",
    "AUTH_CONTAINER_NAME",
    "AUTH_COMPOSE_FILE",
    "AUTH_ENV_FILE",
    "STAGING_DOMAIN",
    "PROD_DOMAIN",
    "STAGING_DIRECT_URL",
    "PROD_DIRECT_URL",
    "DOKPLOY_DEPLOY_URL",
    "DOKPLOY_STAGING_DEPLOY_URL",
    "DOKPLOY_PROD_DEPLOY_URL",
    "CF_ACCESS_CLIENT_ID",
    "CF_ACCESS_CLIENT_SECRET",
  ];

  const createSnapshot = (name: string): string => {
    const file = path.join(repo, "backups", "prod", name);
    fs.writeFileSync(file, `fixture ${name}\n`);
    return file;
  };

  const writeHistory = (rows: HistoryRow[]): void => {
    const body = rows
      .map((row, index) => {
        const ts = `20261130_1000${String(index).padStart(2, "0")}Z`;
        return row.auth === undefined
          ? `${ts}|${row.tag}|${row.snapshot ?? ""}`
          : `${ts}|${row.tag}|${row.auth}|${row.snapshot ?? ""}`;
      })
      .join("\n");
    fs.writeFileSync(
      path.join(repo, "backups", "prod", "releases.log"),
      `${body}\n`,
    );
  };

  const run = (
    script: string,
    args: string[],
    env: Record<string, string> = {},
  ) => {
    const merged: NodeJS.ProcessEnv = { ...process.env, ...baseEnv };
    for (const key of cleared) delete merged[key];
    for (const [key, value] of Object.entries(env)) merged[key] = value;
    fs.writeFileSync(dockerLog, "");
    fs.writeFileSync(restoreLog, "");

    let ok = true;
    let output = "";
    try {
      output = execFileSync("bash", [path.join(devops, script), ...args], {
        encoding: "utf8",
        timeout: 20_000,
        env: merged,
      });
    } catch (err) {
      const e = err as { stdout?: string; stderr?: string };
      ok = false;
      output = `${e.stdout ?? ""}${e.stderr ?? ""}`;
    }
    return {
      ok,
      output,
      log: fs.readFileSync(dockerLog, "utf8"),
      restoreLog: fs.readFileSync(restoreLog, "utf8"),
    };
  };

  return {
    root,
    run,
    writeHistory,
    createSnapshot,
    readHistory: () =>
      fs.readFileSync(
        path.join(repo, "backups", "prod", "releases.log"),
        "utf8",
      ),
    readState: (name: string) => {
      try {
        return fs.readFileSync(path.join(state, name), "utf8").trim();
      } catch {
        return "";
      }
    },
    writeState: (name: string, value: string) => {
      fs.writeFileSync(path.join(state, name), `${value}\n`);
    },
  };
}

afterAll(() => {
  for (const root of trees) fs.rmSync(root, { recursive: true, force: true });
});

const STAGING_ARGS = [
  "--skip-backup",
  "--skip-migrations",
  "--skip-smoke",
  "--image-tag",
  "v9.9.9",
  "--deploy-url",
  "https://dokploy.example.test/api/deploy/staging",
];
const STAGING_ENV = {
  CF_ACCESS_CLIENT_ID: "stub-client-id.access",
  CF_ACCESS_CLIENT_SECRET: "stub-client-secret",
};
const PROD_ARGS = [
  "--skip-staging-gate",
  "--force-skip-backup",
  "--skip-smoke",
  "--image-tag",
  "v9.9.9",
  "--deploy-url",
  "https://dokploy.example.test/api/deploy/prod",
];

function plan(tree: Tree, args: string[]) {
  const result = tree.run("rollback-prod.sh", ["--plan-only", ...args]);
  return {
    ...result,
    image: /^\s*image_tag:\s*(\S+)\s*$/m.exec(result.output)?.[1],
    auth: /^\s*auth_image:\s*(\S+)\s*$/m.exec(result.output)?.[1],
    snapshot: /^\s*snapshot:\s*(\S+)\s*$/m.exec(result.output)?.[1],
  };
}

describe("release history: the auth digest travels with the web tag and snapshot", () => {
  it("records all three fields and resolves them together for a rollback", () => {
    const tree = makeTree();
    const preA = tree.createSnapshot("pre-A.dump.gz");
    const preRelease = tree.createSnapshot("pre-v999.dump.gz");
    tree.writeHistory([{ tag: "A", auth: image(1), snapshot: preA }]);
    tree.writeState("auth_image", image(1));

    const upgrade = tree.run(
      "upgrade-prod.sh",
      PROD_ARGS.filter((arg) => arg !== "--force-skip-backup"),
      {
        PROD_DIRECT_URL: "postgresql://stub:stub@127.0.0.1:5432/stub",
        AUTH_IMAGE: image(2),
        STUB_SNAPSHOT_PATH: preRelease,
      },
    );
    expect(upgrade.ok).toBe(true);

    const rows = tree.readHistory().trim().split("\n");
    expect(rows).toHaveLength(2);
    const fields = rows[1].split("|");
    expect(fields).toHaveLength(4);
    expect(fields[1]).toBe("v9.9.9");
    expect(fields[2]).toBe(image(2));
    expect(fields[3]).toBe(preRelease);

    const rolled = plan(tree, []);
    expect(rolled.ok).toBe(true);
    expect(rolled.image).toBe("A");
    expect(rolled.auth).toBe(image(1));
    expect(rolled.snapshot).toBe(preRelease);
  });

  it("prints the auth digest in a dry-run release and its simulated history row", () => {
    const tree = makeTree();
    const preA = tree.createSnapshot("pre-A.dump.gz");
    tree.writeHistory([{ tag: "A", auth: image(1), snapshot: preA }]);

    const run = tree.run("upgrade-prod.sh", [...PROD_ARGS, "--dry-run"], {
      PROD_DIRECT_URL: "postgresql://stub:stub@127.0.0.1:5432/stub",
      AUTH_IMAGE: image(2),
    });

    expect(run.ok).toBe(true);
    expect(run.output).toContain("[DRY-RUN] Auth " + image(2));
    expect(run.output).toContain("(auth: " + image(2) + ")");
    // A dry run never writes the boundary.
    expect(tree.readHistory()).not.toContain("v9.9.9");
  });

  it("still resolves a legacy three-field row as a boundary without auth", () => {
    const tree = makeTree();
    const preA = tree.createSnapshot("pre-A.dump.gz");
    const preB = tree.createSnapshot("pre-B.dump.gz");
    const preC = tree.createSnapshot("pre-C.dump.gz");
    tree.writeHistory([
      { tag: "A", snapshot: preA },
      { tag: "B", snapshot: preB },
      { tag: "C", snapshot: preC },
    ]);

    const rolled = plan(tree, []);

    expect(rolled.ok).toBe(true);
    expect(rolled.image).toBe("B");
    expect(rolled.snapshot).toBe(preC);
    expect(rolled.auth).toBe("none");
  });

  it("inherits the last recorded auth image across a row that recorded none", () => {
    const tree = makeTree();
    const preA = tree.createSnapshot("pre-A.dump.gz");
    const preB = tree.createSnapshot("pre-B.dump.gz");
    const preC = tree.createSnapshot("pre-C.dump.gz");
    tree.writeHistory([
      { tag: "A", snapshot: preA },
      { tag: "B", auth: image(7), snapshot: preB },
      { tag: "C", auth: "", snapshot: preC },
    ]);

    const rolled = plan(tree, []);

    expect(rolled.ok).toBe(true);
    expect(rolled.image).toBe("B");
    // The boundary of C is the state after B: auth image 7 was still running.
    expect(rolled.auth).toBe(image(7));
    expect(rolled.snapshot).toBe(preC);
  });
});

describe("upgrade-staging.sh: recreate the auth container at the release boundary", () => {
  it("recreates auth when the configured digest differs from the running one", () => {
    const tree = makeTree();
    tree.writeState("auth_image", image(1));
    const run = tree.run("upgrade-staging.sh", STAGING_ARGS, {
      ...STAGING_ENV,
      AUTH_IMAGE: image(2),
    });

    expect(run.ok).toBe(true);
    // The Dokploy Compose project is addressed explicitly; without `-p` the
    // directory-derived project name would start a second container.
    expect(run.log).toContain("docker compose -p coffeemode-auth-staging");
    expect(run.log).toContain(
      "label=com.docker.compose.project=coffeemode-auth-staging",
    );
    expect(run.log).toContain(
      "label=com.docker.compose.service=auth-staging",
    );
    expect(run.log).toContain("up -d auth-staging");
    expect(run.output).toContain("coffeemode-auth-staging-auth-staging-1");
    expect(run.output).toContain("healthy");
  });

  it("uses the Swarm surface only when AUTH_SURFACE=swarm", () => {
    const tree = makeTree();
    tree.writeState("auth_image", image(1));
    const run = tree.run("upgrade-staging.sh", STAGING_ARGS, {
      ...STAGING_ENV,
      AUTH_IMAGE: image(2),
      AUTH_SURFACE: "swarm",
    });

    expect(run.ok).toBe(true);
    expect(run.log).toContain(
      `service update --image ${image(2)} coffeemode-auth-staging_auth-staging`,
    );
    expect(run.log).not.toContain("docker compose");
  });

  it("rejects an unknown auth surface instead of guessing from docker info", () => {
    const tree = makeTree();
    const run = tree.run("upgrade-staging.sh", STAGING_ARGS, {
      ...STAGING_ENV,
      AUTH_IMAGE: image(2),
      AUTH_SURFACE: "kubernetes",
    });

    expect(run.ok).toBe(false);
    expect(run.output).toContain("AUTH_SURFACE");
    expect(run.log).not.toContain("deploy/staging");
  });

  it("leaves auth in place when the digest already matches, but still waits for health", () => {
    const tree = makeTree();
    tree.writeState("auth_image", image(2));
    const run = tree.run("upgrade-staging.sh", STAGING_ARGS, {
      ...STAGING_ENV,
      AUTH_IMAGE: image(2),
    });

    expect(run.ok).toBe(true);
    expect(run.log).not.toContain("service update --image");
    expect(run.output).toContain("already");
    // The health wait is part of every managed auth release, not only recreates.
    expect(run.log).toContain("{{.State.Health.Status}}");
  });

  it("starts a stopped container when the digest already matches", () => {
    const tree = makeTree();
    tree.writeState("auth_image", image(2));
    // Docker still lists the stopped container (ps -aq), but ps -q is empty.
    const run = tree.run("upgrade-staging.sh", STAGING_ARGS, {
      ...STAGING_ENV,
      AUTH_IMAGE: image(2),
      STUB_AUTH_RUNNING: "",
    });

    expect(run.ok).toBe(true);
    expect(run.output).toContain("is stopped at");
    expect(run.log).toContain("docker compose -p coffeemode-auth-staging");
    expect(run.log).toContain("up -d auth-staging");
    expect(run.output).toContain("healthy");
  });

  it("fails the release when auth never becomes healthy on /health", () => {
    const tree = makeTree();
    tree.writeState("auth_image", image(1));
    const run = tree.run("upgrade-staging.sh", STAGING_ARGS, {
      ...STAGING_ENV,
      AUTH_IMAGE: image(2),
      STUB_AUTH_STATUS: "unhealthy",
    });

    expect(run.ok).toBe(false);
    expect(run.output).toContain("auth-staging");
    expect(run.output).toContain("did not become healthy");
    expect(run.output).not.toContain(
      "Staging Upgrade Pipeline Completed Successfully",
    );
  });

  it("refuses a mutable tag: a release boundary must be a reviewed digest", () => {
    const tree = makeTree();
    const run = tree.run("upgrade-staging.sh", STAGING_ARGS, {
      ...STAGING_ENV,
      AUTH_IMAGE: "ghcr.io/acme/coffeemode-auth:latest",
    });

    expect(run.ok).toBe(false);
    expect(run.output).toContain("@sha256:");
    // Fail closed before the deploy webhook can move the web image.
    expect(run.log).not.toContain("deploy/staging");
  });

  it("fails when a configured digest has no auth service to run it", () => {
    const tree = makeTree();
    const run = tree.run("upgrade-staging.sh", STAGING_ARGS, {
      ...STAGING_ENV,
      AUTH_IMAGE: image(2),
      STUB_AUTH_EXISTS: "",
    });

    expect(run.ok).toBe(false);
    expect(run.output).toContain("has no auth-staging container");
    expect(run.output).toContain("coffeemode-auth-staging");
  });

  it("skips the auth step before the container exists when the env still carries the placeholder", () => {
    const tree = makeTree();
    const run = tree.run("upgrade-staging.sh", STAGING_ARGS, {
      ...STAGING_ENV,
      AUTH_IMAGE: `ghcr.io/acme/coffeemode-auth@${DIGEST_ZERO}`,
      STUB_AUTH_EXISTS: "",
    });

    expect(run.ok).toBe(true);
    expect(run.output).toContain("placeholder");
    expect(run.log).not.toContain("service update --image");
  });
});

describe("rollback-prod.sh: restore or stop auth at the target boundary", () => {
  function abc(fixture: Tree) {
    const preA = fixture.createSnapshot("pre-A.dump.gz");
    const preB = fixture.createSnapshot("pre-B.dump.gz");
    const preC = fixture.createSnapshot("pre-C.dump.gz");
    fixture.writeHistory([
      { tag: "A", auth: image(1), snapshot: preA },
      { tag: "B", auth: image(2), snapshot: preB },
      { tag: "C", auth: image(3), snapshot: preC },
    ]);
    return { preA, preB, preC };
  }

  it("updates auth to the boundary digest before verification", () => {
    const tree = makeTree();
    const { preC } = abc(tree);
    fs.writeFileSync(
      path.join(tree.root, "state", "auth_image"),
      `${image(3)}\n`,
    );

    const run = tree.run("rollback-prod.sh", ["--yes", "--skip-smoke"]);

    expect(run.ok).toBe(true);
    // The default surface is the Dokploy Compose project, addressed with `-p`.
    expect(run.log).toContain("docker compose -p coffeemode-auth-prod");
    expect(run.log).toContain("docker-compose.auth.prod.yml up -d auth-prod");
    expect(run.output).toContain("coffeemode-auth-prod-auth-prod-1");
    expect(run.restoreLog).toContain(`--file ${preC}`);
    expect(tree.readState("auth_image")).toBe(image(2));
  });

  it("selects the Swarm path by AUTH_SURFACE, not by the host's node state", () => {
    const tree = makeTree();
    abc(tree);
    tree.writeState("auth_image", image(3));

    // Compose is the default even on an active Swarm host.
    const compose = tree.run("rollback-prod.sh", ["--yes", "--skip-smoke"], {
      STUB_SWARM_STATE: "active",
    });
    expect(compose.ok).toBe(true);
    expect(compose.log).toContain("docker compose -p coffeemode-auth-prod");
    expect(compose.log).not.toContain(
      "service update --image " + image(2) + " coffeemode-auth-prod_auth-prod",
    );

    // An explicit swarm surface works even when `docker info` reports inactive.
    tree.writeState("auth_image", image(3));
    const swarm = tree.run("rollback-prod.sh", ["--yes", "--skip-smoke"], {
      AUTH_SURFACE: "swarm",
      STUB_SWARM_STATE: "inactive",
    });
    expect(swarm.ok).toBe(true);
    expect(swarm.log).toContain(
      `service update --image ${image(2)} coffeemode-auth-prod_auth-prod`,
    );
    expect(swarm.log).not.toContain("docker compose -p coffeemode-auth-prod");
  });

  it("stops auth when the boundary predates the auth container", () => {
    const tree = makeTree();
    const preA = tree.createSnapshot("pre-A.dump.gz");
    const preB = tree.createSnapshot("pre-B.dump.gz");
    const preC = tree.createSnapshot("pre-C.dump.gz");
    tree.writeHistory([
      { tag: "A", snapshot: preA },
      { tag: "B", snapshot: preB },
      { tag: "C", snapshot: preC },
    ]);

    const run = tree.run("rollback-prod.sh", ["--yes", "--skip-smoke"]);

    expect(run.ok).toBe(true);
    // Compose surface: stop the container resolved by its project/service labels.
    expect(run.log).toContain("docker stop auth-container-1");
    expect(run.output).toContain("predates");

    // Swarm surface: scale the service to zero instead.
    tree.writeState("auth_image", image(3));
    const swarm = tree.run("rollback-prod.sh", ["--yes", "--skip-smoke"], {
      AUTH_SURFACE: "swarm",
    });
    expect(swarm.ok).toBe(true);
    expect(swarm.log).toContain("service scale coffeemode-auth-prod_auth-prod=0");
    expect(swarm.output).toContain("predates");
  });

  it("rejects an invalid AUTH_SURFACE before any mutation", () => {
    const tree = makeTree();
    abc(tree);

    const run = tree.run("rollback-prod.sh", ["--yes", "--skip-smoke"], {
      AUTH_SURFACE: "docker",
    });

    expect(run.ok).toBe(false);
    expect(run.output).toContain("AUTH_SURFACE");
    // No web update, no restore, no auth call.
    expect(run.log).toBe("");
    expect(run.restoreLog).toBe("");
  });

  it("fails closed when the boundary digest cannot be started", () => {
    const tree = makeTree();
    abc(tree);
    fs.writeFileSync(
      path.join(tree.root, "state", "auth_image"),
      `${image(3)}\n`,
    );

    const run = tree.run("rollback-prod.sh", ["--yes", "--skip-smoke"], {
      STUB_AUTH_STATUS: "unhealthy",
    });

    expect(run.ok).toBe(false);
    expect(run.output).toContain("did not become healthy");
    expect(run.output).not.toContain(
      "Production Rollback Completed Successfully",
    );
  });

  it("lets --auth-image override the derived boundary", () => {
    const tree = makeTree();
    abc(tree);

    const rolled = plan(tree, ["--auth-image", image(9)]);

    expect(rolled.ok).toBe(true);
    expect(rolled.auth).toBe(image(9));
    // Planning never reaches the host.
    expect(rolled.log).toBe("");
  });

  it("rejects the placeholder as an explicit auth boundary", () => {
    const tree = makeTree();
    abc(tree);

    const rolled = plan(tree, [
      "--auth-image",
      `ghcr.io/acme/coffeemode-auth@${DIGEST_ZERO}`,
    ]);

    expect(rolled.ok).toBe(false);
    expect(rolled.output).toContain("--auth-image");
  });

  it("routes every surface path through the shared auth_apply_boundary helper", () => {
    // Tripwire for P1-C: deleting the shared call and re-inlining the step
    // makes this fail, and the behaviour cases below then have no auth step.
    const scripts = ["upgrade-staging.sh", "upgrade-prod.sh", "rollback-prod.sh"];
    for (const script of scripts) {
      const source = fs.readFileSync(
        path.join(REPO_ROOT, "scripts/devops", script),
        "utf8",
      );
      expect(source).toContain("auth_apply_boundary");
    }
    for (const script of ["upgrade-staging.sh", "upgrade-prod.sh"]) {
      const source = fs.readFileSync(
        path.join(REPO_ROOT, "scripts/devops", script),
        "utf8",
      );
      expect(source).toContain("auth_resolve_requested");
    }
  });
});
