#!/usr/bin/env node
/**
 * HTTP entry for the standalone Better Auth service (BRAWUKA-1082).
 *
 * This process is NOT a general web server. Only `/api/auth/*` is meant to
 * reach it, forwarded by the web passthrough on the public origin; `/health`
 * exists for the container healthcheck on the internal network. Everything
 * else is 404.
 *
 * The public origin is `BETTER_AUTH_URL`. The request URL is rebuilt against
 * it instead of trusting the inbound Host header (Cloudflare does not strip
 * `x-forwarded-host`), so cookie scope, OAuth callbacks, and trusted origins
 * cannot be moved by a spoofed header.
 */
import { createServer } from "node:http";

import { createAuthService } from "./src/auth.mjs";

const service = createAuthService();
const { auth, pool, config } = service;

function log(line) {
  process.stdout.write(`${JSON.stringify(line)}\n`);
}

function readBody(req) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    req.on("data", (chunk) => chunks.push(chunk));
    req.on("end", () => resolve(Buffer.concat(chunks)));
    req.on("error", reject);
  });
}

function toHeaders(req) {
  const headers = new Headers();
  for (let i = 0; i < req.rawHeaders.length; i += 2) {
    headers.append(req.rawHeaders[i], req.rawHeaders[i + 1]);
  }
  return headers;
}

async function handleHealth(res, req) {
  try {
    // Readiness includes the schema: a fresh database that the web entrypoint
    // has not migrated yet must not report healthy and receive auth traffic.
    await pool.query("select 1 as auth_health from auth_user limit 1");
    res.writeHead(200, { "content-type": "application/json", "cache-control": "no-store" });
    res.end(JSON.stringify({ ok: true, service: "auth", method: req.method }));
  } catch (error) {
    res.writeHead(503, { "content-type": "application/json", "cache-control": "no-store" });
    res.end(JSON.stringify({ ok: false, error: "database_unavailable" }));
    log({ type: "auth.health_failed", message: error.message });
  }
}

function writeResponse(res, response, body) {
  res.statusCode = response.status;
  for (const [name, value] of response.headers.entries()) {
    if (name.toLowerCase() === "set-cookie") continue;
    res.setHeader(name, value);
  }
  const cookies = response.headers.getSetCookie?.() ?? [];
  if (cookies.length > 0) res.setHeader("set-cookie", cookies);
  res.end(body.length > 0 ? body : undefined);
}

const server = createServer(async (req, res) => {
  try {
    const path = req.url ?? "/";
    if (path === "/health" || path === "/health/") {
      await handleHealth(res, req);
      return;
    }
    if (path !== "/api/auth" && !path.startsWith("/api/auth/")) {
      res.writeHead(404, { "content-type": "application/json" });
      res.end(JSON.stringify({ error: "not_found" }));
      return;
    }

    const body = req.method === "GET" || req.method === "HEAD" ? undefined : await readBody(req);
    const request = new Request(new URL(path, config.baseURL), {
      method: req.method,
      headers: toHeaders(req),
      body,
      duplex: body ? "half" : undefined,
      redirect: "manual",
    });
    const response = await auth.handler(request);
    const buffer = Buffer.from(await response.arrayBuffer());
    writeResponse(res, response, buffer);
  } catch (error) {
    log({ type: "auth.unhandled", message: error instanceof Error ? error.message : String(error) });
    if (!res.headersSent) {
      res.writeHead(500, { "content-type": "application/json" });
      res.end(JSON.stringify({ error: "internal_error" }));
    } else {
      res.end();
    }
  }
});

server.listen(config.port, config.host, () => {
  log({ type: "auth.start", port: config.port, host: config.host, base_url: config.baseURL });
});

async function shutdown(signal) {
  log({ type: "auth.stop", signal });
  server.close(async () => {
    await service.close().catch(() => {});
    process.exit(0);
  });
  setTimeout(() => process.exit(1), 10_000).unref();
}

process.on("SIGTERM", () => void shutdown("SIGTERM"));
process.on("SIGINT", () => void shutdown("SIGINT"));
