/**
 * @vitest-environment node
 *
 * Browser-facing OAuth start (BRAWUKA-1110).
 *
 * The live failure was `state_security_mismatch`: the Google button used a
 * server action, and the auth service's state cookie never reached the browser
 * on the callback. These cases drive the real route handler against a real
 * local HTTP auth-service stub and assert the exact browser-facing response:
 * a 303 to Google that still carries every upstream `Set-Cookie`.
 */
import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from "vitest";

import { POST } from "@/app/auth/sign-in/route";

/** Node 22 exposes `getSetCookie`; the DOM lib type may lag it. */
function setCookies(headers: Headers): string[] {
  const maybe = headers as Headers & { getSetCookie?: () => string[] };
  return maybe.getSetCookie?.() ?? [];
}

const SITE_ORIGIN = "http://localhost:3000";
const AUTH_START_PATH = "/api/auth/sign-in/social";
const GOOGLE_URL = "https://accounts.google.com/o/oauth2/v2/auth?client_id=test-client&state=state-123";
const STATE_COOKIE =
  "__Secure-cm_auth.state=state-123.signature-456; Max-Age=300; Path=/; HttpOnly; Secure; SameSite=Lax";
const SECOND_COOKIE = "__Secure-cm_auth.pkce=verifier-789; Max-Age=300; Path=/; HttpOnly; Secure";

type StubMode = "ok" | "server-error" | "no-url" | "insecure-url";

interface StubRequest {
  method: string;
  url: string;
  headers: Record<string, string | string[] | undefined>;
  body: string;
}

let server: Server;
let authServiceBase = "";
let mode: StubMode = "ok";
const received: StubRequest[] = [];

function jsonResponse(): { status: number; headers: Record<string, string | string[]>; body: string } {
  switch (mode) {
    case "server-error":
      return { status: 500, headers: { "content-type": "application/json" }, body: "{}" };
    case "no-url":
      return { status: 200, headers: { "content-type": "application/json" }, body: "{}" };
    case "insecure-url":
      return {
        status: 200,
        headers: { "content-type": "application/json" },
        body: JSON.stringify({ url: "http://accounts.google.com/o/oauth2/v2/auth" }),
      };
    default:
      return {
        status: 200,
        headers: {
          "content-type": "application/json",
          "set-cookie": [STATE_COOKIE, SECOND_COOKIE],
        },
        body: JSON.stringify({ url: GOOGLE_URL }),
      };
  }
}

beforeAll(async () => {
  server = createServer((request, response) => {
    let body = "";
    request.setEncoding("utf8");
    request.on("data", (chunk: string) => {
      body += chunk;
    });
    request.on("end", () => {
      received.push({
        method: request.method ?? "",
        url: request.url ?? "",
        headers: request.headers,
        body,
      });
      const stub = jsonResponse();
      response.writeHead(stub.status, stub.headers);
      response.end(stub.body);
    });
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const address = server.address() as AddressInfo;
  authServiceBase = `http://127.0.0.1:${address.port}`;
});

afterAll(async () => {
  await new Promise<void>((resolve, reject) =>
    server.close((error) => (error ? reject(error) : resolve())),
  );
});

const previousEnv = {
  AUTH_SERVICE_URL: process.env.AUTH_SERVICE_URL,
  NEXT_PUBLIC_SITE_URL: process.env.NEXT_PUBLIC_SITE_URL,
  NEXT_PUBLIC_ALLOWED_HOSTS: process.env.NEXT_PUBLIC_ALLOWED_HOSTS,
};

beforeEach(() => {
  received.length = 0;
  mode = "ok";
  process.env.AUTH_SERVICE_URL = authServiceBase;
  process.env.NEXT_PUBLIC_SITE_URL = SITE_ORIGIN;
  delete process.env.NEXT_PUBLIC_ALLOWED_HOSTS;
});

afterEach(() => {
  for (const [key, value] of Object.entries(previousEnv)) {
    if (value === undefined) delete process.env[key];
    else process.env[key] = value;
  }
});

function signInRequest(
  fields: Record<string, string>,
  headers: Record<string, string | null> = {},
): Request {
  const merged = new Headers({
    origin: SITE_ORIGIN,
    "sec-fetch-site": "same-origin",
    "cf-connecting-ip": "203.0.113.7",
    cookie: "cm_auth.session_token=existing-token",
  });
  // `null` removes a default so a case can model a client that sends no header.
  for (const [key, value] of Object.entries(headers)) {
    if (value === null) merged.delete(key);
    else merged.set(key, value);
  }
  return new Request(`${SITE_ORIGIN}/auth/sign-in`, {
    method: "POST",
    headers: merged,
    body: new URLSearchParams(fields),
  });
}

describe("POST /auth/sign-in — browser-facing OAuth start", () => {
  it("keeps every auth-service Set-Cookie on the 303 to Google", async () => {
    const response = await POST(signInRequest({ provider: "google", next: "/profile" }));

    expect(response.status).toBe(303);
    expect(response.headers.get("location")).toBe(GOOGLE_URL);
    expect(response.headers.get("cache-control")).toBe("no-store");
    // The whole bug: a response with these headers is what the browser stores
    // before it reaches Google. Rebuild the cookie through a server action and
    // the callback fails with state_security_mismatch.
    expect(setCookies(response.headers)).toEqual([STATE_COOKIE, SECOND_COOKIE]);
  });

  it("forwards the provider, the safe callback URL, and the client hints", async () => {
    await POST(signInRequest({ provider: "google", next: "/cafes/abc?tab=feed" }));

    expect(received).toHaveLength(1);
    const [upstream] = received;
    expect(upstream.method).toBe("POST");
    expect(upstream.url).toBe(AUTH_START_PATH);
    expect(upstream.headers.origin).toBe(SITE_ORIGIN);
    expect(upstream.headers["cf-connecting-ip"]).toBe("203.0.113.7");
    expect(upstream.headers.cookie).toBe("cm_auth.session_token=existing-token");
    expect(JSON.parse(upstream.body)).toEqual({
      provider: "google",
      callbackURL: `${SITE_ORIGIN}/cafes/abc?tab=feed`,
      errorCallbackURL: `${SITE_ORIGIN}/auth/error`,
    });
  });

  it.each([
    { label: "protocol-relative", next: "//evil.example/steal" },
    { label: "absolute", next: "https://evil.example/steal" },
    { label: "backslash", next: "/\\evil.example/steal" },
    { label: "encoded slashes", next: "/%2f%2fevil.example/steal" },
  ])("drops an unsafe next path ($label) and returns to the site root", async ({ next }) => {
    const response = await POST(signInRequest({ provider: "google", next }));

    expect(response.status).toBe(303);
    expect(JSON.parse(received[0].body).callbackURL).toBe(`${SITE_ORIGIN}/`);
  });

  it("refuses a cross-site POST before touching the auth service", async () => {
    const response = await POST(
      signInRequest(
        { provider: "google" },
        { origin: "https://evil.example", "sec-fetch-site": "cross-site" },
      ),
    );

    expect(response.status).toBe(403);
    expect(received).toHaveLength(0);
  });

  it("rejects an unknown provider", async () => {
    const response = await POST(signInRequest({ provider: "github" }));

    expect(response.status).toBe(400);
    expect(received).toHaveLength(0);
  });

  it.each(["server-error", "no-url", "insecure-url"] as const)(
    "sends the visitor to the error banner on a %s upstream answer",
    async (stubMode) => {
      mode = stubMode;
      const response = await POST(signInRequest({ provider: "google" }));

      expect(response.status).toBe(303);
      expect(response.headers.get("location")).toBe("/?auth=error");
      expect(setCookies(response.headers)).toEqual([]);
    },
  );

  it("fails closed when AUTH_SERVICE_URL is not configured", async () => {
    delete process.env.AUTH_SERVICE_URL;
    const response = await POST(signInRequest({ provider: "google" }));

    expect(response.status).toBe(303);
    expect(response.headers.get("location")).toBe("/?auth=error");
    expect(received).toHaveLength(0);
  });
});

/**
 * The staging tunnel sends plain HTTP to Traefik, which re-sets
 * `X-Forwarded-Proto: http` (ADR-0009). The browser is still on https, so the
 * `Origin` header is the only input that carries the right scheme
 * (BRAWUKA-1113).
 */
describe("POST /auth/sign-in — behind the HTTP tunnel", () => {
  const STAGING_ORIGIN = "https://staging.cafemood.app";

  beforeEach(() => {
    process.env.NEXT_PUBLIC_SITE_URL = STAGING_ORIGIN;
    process.env.NEXT_PUBLIC_ALLOWED_HOSTS = "preview.cafemood.app";
  });

  it("prefers the https Origin over X-Forwarded-Proto: http", async () => {
    const response = await POST(
      signInRequest(
        { provider: "google" },
        {
          host: "staging.cafemood.app",
          origin: STAGING_ORIGIN,
          "x-forwarded-proto": "http",
        },
      ),
    );

    expect(response.status).toBe(303);
    expect(response.headers.get("location")).toBe(GOOGLE_URL);
    // The whole browser-facing response: redirect plus the state cookie that
    // the callback needs (BRAWUKA-1110).
    expect(setCookies(response.headers)).toEqual([STATE_COOKIE, SECOND_COOKIE]);

    expect(received).toHaveLength(1);
    const [upstream] = received;
    expect(upstream.headers.origin).toBe(STAGING_ORIGIN);
    expect(JSON.parse(upstream.body)).toEqual({
      provider: "google",
      callbackURL: `${STAGING_ORIGIN}/`,
      errorCallbackURL: `${STAGING_ORIGIN}/auth/error`,
    });
  });

  it("falls back to the header-derived origin when the client sends no Origin", async () => {
    const response = await POST(
      signInRequest(
        { provider: "google" },
        {
          host: "preview.cafemood.app",
          origin: null,
          referer: null,
          "x-forwarded-proto": "https",
        },
      ),
    );

    expect(response.status).toBe(303);
    // The preview host is allowed but is not NEXT_PUBLIC_SITE_URL, so this
    // origin can only come from getRedirectOrigin's host + proto path.
    expect(JSON.parse(received[0].body)).toEqual({
      provider: "google",
      callbackURL: "https://preview.cafemood.app/",
      errorCallbackURL: "https://preview.cafemood.app/auth/error",
    });
  });

  it("does not let an Origin outside the allowlist choose the callback origin", async () => {
    // `isSameOrigin` accepts this pair because Origin matches Host; only the
    // allowlist gate keeps the OAuth callback on a known site.
    await POST(
      signInRequest(
        { provider: "google" },
        {
          host: "unlisted.cafemood.app",
          origin: "https://unlisted.cafemood.app",
          "x-forwarded-proto": "http",
        },
      ),
    );

    expect(JSON.parse(received[0].body).callbackURL).toBe(`${STAGING_ORIGIN}/`);
  });
});
