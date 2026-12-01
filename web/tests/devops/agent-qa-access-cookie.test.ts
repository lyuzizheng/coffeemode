import { describe, expect, it } from "vitest";
import {
  ACCESS_COOKIE_NAME,
  AGENT_QA_EGO_PROFILE_ID,
  AGENT_QA_VERIFY_PATH,
  accessCookiePurgeDomains,
  assertSingleHostOnlyAccessCookie,
  cookieDomainApplies,
  ensureSingleAccessCookie,
  fetchAccessCookie,
  isCookieReadGatedError,
  isHostOnlyCookieFor,
  purgeKnownAccessCookieDomains,
  readAccessCookieValue,
  readAccessTokenIssuer,
  resolveAgentQaProfile,
  shadowingAccessCookies,
  stampHostOnlyAccessCookie,
  verifySingleAccessCookie,
} from "../../../scripts/agent-qa/access-cookie.mjs";

// BRAWUKA-1026: the nightly QA runner stopped at the Cloudflare Access login
// page because its browser profile was the shared one. A session
// `CF_Authorization` scoped to `.cafemood.app` was sent ahead of the host-only
// cookie the runner stamped, Cloudflare answered 302, and zero journeys ran.
//
// The contract under test: QA runs on a dedicated profile, deletes every
// same-name cookie that would shadow the staging host, stamps a host-only
// cookie, and fails closed (`env-failure:access-cookie-shadowed`) when the jar
// still holds more than one — instead of spending a round on the login page.

const STAGING_HOST = "staging.cafemood.app";
const STAGING_URL = `https://${STAGING_HOST}/api/health`;
const PAIR = { clientId: "access-id-sentinel", clientSecret: "access-secret-sentinel" };

type CdpCookie = { name: string; value?: string; domain: string; path?: string };

type CdpCall = { method: string; params?: Record<string, unknown> };

type FakePageOptions = {
  ignoreDeletes?: boolean;
  /** Reproduce ego lite 0.6.4.23 with `allow-ego-node-cdp-cookie-reads` off. */
  gated?: boolean;
  error?: string;
  /** Document the verification navigation lands on. */
  landing?: string;
  contentType?: string;
};

/**
 * In-memory Chromium jar for the CDP methods this module uses. `deleteCookies`
 * honours (name, domain, path) like the real Network domain; `getCookies`
 * filters by domain applicability, which is the part the bug depended on. With
 * `gated` the jar cannot be read (the 0.6.4.23 gate) but deletes and stamps
 * still work — the shape the fallback has to handle.
 */
function fakePage(initial: CdpCookie[], options: FakePageOptions = {}) {
  const { ignoreDeletes = false, gated = false, error, landing, contentType = "application/json" } = options;
  const jar = initial.map((cookie) => ({ path: "/", value: "", ...cookie })) as Required<CdpCookie>[];
  const calls: CdpCall[] = [];
  const navigations: string[] = [];
  let currentUrl = "about:blank";

  const page = {
    async cdp(method: string, params?: unknown): Promise<unknown> {
      const p = (params ?? {}) as Record<string, unknown>;
      calls.push({ method, params: p });
      if (method === "Network.getAllCookies") {
        if (error) throw new Error(error);
        if (gated) throw new Error("Reading cookies is not allowed");
        return { cookies: jar.map((cookie) => ({ ...cookie })) };
      }
      if (method === "Network.deleteCookies") {
        if (ignoreDeletes) return {};
        // A domain-only delete removes every path, like Chromium's
        // CookieDeletionInfo with no path filter.
        for (let index = jar.length - 1; index >= 0; index -= 1) {
          const cookie = jar[index];
          if (cookie.name !== p.name || cookie.domain !== p.domain) continue;
          if (p.path !== undefined && cookie.path !== p.path) continue;
          jar.splice(index, 1);
        }
        return {};
      }
      if (method === "Network.setCookie") {
        const host = new URL(String(p.url)).hostname;
        const cookie = {
          name: String(p.name),
          value: String(p.value),
          domain: host,
          path: String(p.path ?? "/"),
        };
        const index = jar.findIndex((c) => c.name === cookie.name && c.domain === host && c.path === cookie.path);
        if (index >= 0) jar[index] = cookie;
        else jar.push(cookie);
        return { success: true };
      }
      throw new Error(`fakePage does not implement ${method}`);
    },
    async goto(url: string): Promise<unknown> {
      navigations.push(url);
      currentUrl = landing ?? url;
      return {};
    },
    async url(): Promise<string> {
      return currentUrl;
    },
    async evaluate(): Promise<unknown> {
      return contentType;
    },
  };

  return { page, jar, calls, navigations };
}

function fakeResponse(status: number, setCookies: string[] = []): Response {
  const headers = new Headers();
  for (const cookie of setCookies) headers.append("set-cookie", cookie);
  return new Response(null, { status, headers });
}

describe("agent-QA Access cookie bootstrap (BRAWUKA-1026)", () => {
  describe("dedicated profile", () => {
    it("resolves the built-in Default profile from profiles()", () => {
      const profile = resolveAgentQaProfile([
        { id: "Profile 1", name: "Zizheng Lyu", isDefault: true },
        { id: AGENT_QA_EGO_PROFILE_ID, name: "Your ego" },
      ]);

      expect(profile.id).toBe(AGENT_QA_EGO_PROFILE_ID);
    });

    it("fails closed instead of falling back to the personal profile", () => {
      expect(() => resolveAgentQaProfile([{ id: "Profile 1", name: "Zizheng Lyu", isDefault: true }])).toThrow(
        /env-failure:qa-profile-missing/,
      );
      expect(() => resolveAgentQaProfile(undefined)).toThrow(/env-failure:qa-profile-missing/);
    });
  });

  describe("cookie domain matching", () => {
    it("matches a leading-dot domain against subdomains and a bare domain exactly", () => {
      expect(cookieDomainApplies(STAGING_HOST, STAGING_HOST)).toBe(true);
      expect(cookieDomainApplies(`.${STAGING_HOST}`, STAGING_HOST)).toBe(true);
      expect(cookieDomainApplies(".cafemood.app", STAGING_HOST)).toBe(true);
      expect(cookieDomainApplies(".app", STAGING_HOST)).toBe(true);
      // Host-only cookie on the parent: Chromium never sends it to a subdomain.
      expect(cookieDomainApplies("cafemood.app", STAGING_HOST)).toBe(false);
      expect(cookieDomainApplies("cafemood.app", "cafemood.app")).toBe(true);
    });

    it("rejects unrelated, empty, and production-host domains for the staging host", () => {
      expect(cookieDomainApplies(".cafemood.com", STAGING_HOST)).toBe(false);
      expect(cookieDomainApplies("staging-images.cafemood.app", STAGING_HOST)).toBe(false);
      expect(cookieDomainApplies("", STAGING_HOST)).toBe(false);
      expect(cookieDomainApplies(".cafemood.app", "")).toBe(false);
      expect(cookieDomainApplies(".cafemood.app", "cafemood.app")).toBe(true);
    });

    it("accepts only the bare host as host-only", () => {
      expect(isHostOnlyCookieFor({ domain: STAGING_HOST }, STAGING_HOST)).toBe(true);
      expect(isHostOnlyCookieFor({ domain: `.${STAGING_HOST}` }, STAGING_HOST)).toBe(false);
      expect(isHostOnlyCookieFor({ domain: ".cafemood.app" }, STAGING_HOST)).toBe(false);
    });
  });

  describe("shadow detection", () => {
    it("flags the parent-domain cookie that shadowed the host-only one", () => {
      const cookies = [
        { name: ACCESS_COOKIE_NAME, domain: ".cafemood.app" },
        { name: ACCESS_COOKIE_NAME, domain: STAGING_HOST },
        { name: "theme", domain: STAGING_HOST },
        { name: ACCESS_COOKIE_NAME, domain: ".other.app" },
      ];

      expect(shadowingAccessCookies(cookies, STAGING_HOST).map((c) => c.domain)).toEqual([".cafemood.app"]);
    });

    it("flags a dotted host-scoped duplicate too", () => {
      const cookies = [{ name: ACCESS_COOKIE_NAME, domain: `.${STAGING_HOST}` }];

      expect(shadowingAccessCookies(cookies, STAGING_HOST)).toHaveLength(1);
    });

    it("leaves a single canonical cookie alone", () => {
      expect(shadowingAccessCookies([{ name: ACCESS_COOKIE_NAME, domain: STAGING_HOST }], STAGING_HOST)).toEqual([]);
    });

    it("leaves a host-only cookie for another host alone", () => {
      expect(shadowingAccessCookies([{ name: ACCESS_COOKIE_NAME, domain: "cafemood.app" }], STAGING_HOST)).toEqual([]);
    });

    it("flags a same-name cookie on another path", () => {
      const cookies = [{ name: ACCESS_COOKIE_NAME, domain: STAGING_HOST, path: "/api" }];

      expect(shadowingAccessCookies(cookies, STAGING_HOST)).toHaveLength(1);
    });
  });

  describe("single host-only invariant", () => {
    it("accepts exactly one host-only cookie", () => {
      expect(() =>
        assertSingleHostOnlyAccessCookie(
          [
            { name: ACCESS_COOKIE_NAME, domain: STAGING_HOST },
            { name: "theme", domain: STAGING_HOST },
          ],
          STAGING_HOST,
        ),
      ).not.toThrow();
    });

    it("fails closed on zero, two, or a lone parent-domain cookie", () => {
      expect(() => assertSingleHostOnlyAccessCookie([], STAGING_HOST)).toThrow(/found 0/);
      expect(() =>
        assertSingleHostOnlyAccessCookie(
          [
            { name: ACCESS_COOKIE_NAME, domain: ".cafemood.app" },
            { name: ACCESS_COOKIE_NAME, domain: STAGING_HOST },
          ],
          STAGING_HOST,
        ),
      ).toThrow(/found 2 \(domains: \.cafemood\.app, staging\.cafemood\.app; paths: \/, \//);

      // A second cookie on another path is sent to that path and can shadow there.
      expect(() =>
        assertSingleHostOnlyAccessCookie(
          [{ name: ACCESS_COOKIE_NAME, domain: STAGING_HOST, path: "/api" }],
          STAGING_HOST,
        ),
      ).toThrow(/found 1 \(domains: staging\.cafemood\.app; paths: \/api\)/);
      expect(() =>
        assertSingleHostOnlyAccessCookie([{ name: ACCESS_COOKIE_NAME, domain: ".cafemood.app" }], STAGING_HOST),
      ).toThrow(/env-failure:access-cookie-shadowed/);
    });
  });

  describe("bootstrap response parsing", () => {
    it("picks CF_Authorization out of a multi-cookie response", () => {
      const headers = new Headers();
      headers.append("set-cookie", "cf_clearance=other-value; Path=/; Secure");
      headers.append("set-cookie", `${ACCESS_COOKIE_NAME}=jwt.value.sentinel; Domain=${STAGING_HOST}; Path=/; HttpOnly`);
      headers.append("set-cookie", "theme=dark; Path=/");

      expect(readAccessCookieValue(headers)).toBe("jwt.value.sentinel");
    });

    it("returns null when the cookie is absent or empty", () => {
      const headers = new Headers();
      headers.append("set-cookie", "theme=dark; Path=/");

      expect(readAccessCookieValue(headers)).toBeNull();
      expect(readAccessCookieValue(undefined)).toBeNull();

      const empty = new Headers();
      empty.append("set-cookie", `${ACCESS_COOKIE_NAME}=; Path=/`);
      expect(readAccessCookieValue(empty)).toBeNull();
    });
  });

  describe("Access login origin from the session JWT (BRAWUKA-1047)", () => {
    function jwt(payload: Record<string, unknown>): string {
      return `header.${Buffer.from(JSON.stringify(payload)).toString("base64url")}.signature`;
    }

    it("reads the team origin, normalized to https without a trailing slash", () => {
      expect(readAccessTokenIssuer(jwt({ iss: "https://QA-Team.cloudflareaccess.com/" }))).toBe(
        "https://qa-team.cloudflareaccess.com",
      );
    });

    it("returns null for an opaque token, a malformed payload, and a non-https issuer", () => {
      expect(readAccessTokenIssuer("fresh-token")).toBeNull();
      expect(readAccessTokenIssuer("a.@@@.c")).toBeNull();
      expect(readAccessTokenIssuer("a.b.c")).toBeNull();
      expect(readAccessTokenIssuer(jwt({ iss: "http://qa-team.cloudflareaccess.com" }))).toBeNull();
      expect(readAccessTokenIssuer(jwt({ sub: "user" }))).toBeNull();
    });
  });

  describe("token-pair trade", () => {
    it("keeps the pair on an Access host and never follows a redirect", async () => {
      const requests: Array<{ url: string; init?: RequestInit }> = [];
      const fetchImpl = (async (url: string | URL | Request, init?: RequestInit) => {
        requests.push({ url: String(url), init });
        return fakeResponse(200, [`${ACCESS_COOKIE_NAME}=fresh-token; Domain=${STAGING_HOST}; Path=/; HttpOnly`]);
      }) as typeof fetch;

      await expect(fetchAccessCookie(STAGING_URL, PAIR, { fetchImpl })).resolves.toBe("fresh-token");

      expect(requests).toHaveLength(1);
      expect(requests[0].url).toBe(STAGING_URL);
      expect(requests[0].init?.redirect).toBe("manual");
      const headers = requests[0].init?.headers as Record<string, string>;
      expect(headers["CF-Access-Client-Id"]).toBe(PAIR.clientId);
      expect(headers["CF-Access-Client-Secret"]).toBe(PAIR.clientSecret);
      expect(headers).not.toHaveProperty("user-agent");
    });

    it("keeps the probe's own client identity instead of impersonating a browser", async () => {
      const requests: Array<{ init?: RequestInit }> = [];
      const fetchImpl = (async (_url: string | URL | Request, init?: RequestInit) => {
        requests.push({ init });
        return fakeResponse(200, [`${ACCESS_COOKIE_NAME}=fresh-token; Path=/`]);
      }) as typeof fetch;

      await fetchAccessCookie(STAGING_URL, PAIR, { fetchImpl });

      const headers = requests[0].init?.headers as Record<string, string>;
      expect(headers).not.toHaveProperty("user-agent");
    });

    it("stops on a bot challenge without stamping anything", async () => {
      for (const response of [
        new Response(null, { status: 403 }),
        new Response(null, { status: 403, headers: { "cf-mitigated": "challenge" } }),
      ]) {
        const fetchImpl = (async () => response) as typeof fetch;

        await expect(fetchAccessCookie(STAGING_URL, PAIR, { fetchImpl })).rejects.toThrow(
          /env-failure:access-probe-blocked/,
        );
      }
    });

    it("stops on a cf-mitigated challenge even with a 2xx status", async () => {
      const fetchImpl = (async () =>
        new Response(null, { status: 200, headers: { "cf-mitigated": "challenge" } })) as typeof fetch;

      await expect(fetchAccessCookie(STAGING_URL, PAIR, { fetchImpl })).rejects.toThrow(
        /env-failure:access-probe-blocked/,
      );
    });

    it("stops on a redirect status without following it", async () => {
      const fetchImpl = (async () => fakeResponse(302)) as typeof fetch;

      await expect(fetchAccessCookie(STAGING_URL, PAIR, { fetchImpl })).rejects.toThrow(/HTTP 302/);
    });

    it("stops when the response carries no CF_Authorization", async () => {
      const fetchImpl = (async () => fakeResponse(200, ["theme=dark; Path=/"])) as typeof fetch;

      await expect(fetchAccessCookie(STAGING_URL, PAIR, { fetchImpl })).rejects.toThrow(
        /no CF_Authorization \(env-failure:access-token-rejected\)/,
      );
    });

    it.each([
      ["http://staging.cafemood.app/api/health", "plaintext"],
      ["https://staging.cafemood.app:8443/api/health", "an alternate port"],
      ["https://coffeemode.cloudflareaccess.com/api/health", "an unconfigured Access tenant"],
      ["https://staging-images.cafemood.app/health", "a sibling staging host"],
      ["https://cafemood.app/api/health", "the apex host"],
    ])("refuses %s (%s) before sending the pair", async (url) => {
      let called = false;
      const fetchImpl = (async () => {
        called = true;
        return fakeResponse(200);
      }) as typeof fetch;

      await expect(fetchAccessCookie(url, PAIR, { fetchImpl })).rejects.toThrow(/refused (protocol|origin)/);
      expect(called).toBe(false);
    });


    it("refuses a blob: URL before sending the pair, even with the approved inner origin", async () => {
      let called = false;
      const fetchImpl = (async () => {
        called = true;
        return fakeResponse(200);
      }) as typeof fetch;

      await expect(fetchAccessCookie(`blob:${STAGING_URL}/1a2b`, PAIR, { fetchImpl })).rejects.toThrow(
        /refused protocol "blob:"/,
      );
      expect(called).toBe(false);
    });

    it("accepts the exact credential origin", async () => {
      const fetchImpl = (async () => fakeResponse(200, [`${ACCESS_COOKIE_NAME}=cookie-value; Path=/`])) as typeof fetch;

      await expect(fetchAccessCookie(STAGING_URL, PAIR, { fetchImpl })).resolves.toBe("cookie-value");
    });
  });

  describe("per-round bootstrap", () => {
    it("purges the shadow, stamps host-only, and verifies one cookie", async () => {
      const { page, jar, calls } = fakePage([
        { name: ACCESS_COOKIE_NAME, domain: ".cafemood.app", value: "stale-parent-domain" },
        { name: ACCESS_COOKIE_NAME, domain: STAGING_HOST, value: "stale-api", path: "/api" },
        { name: "theme", domain: STAGING_HOST, value: "dark" },
      ]);
      const fetchHeaders: Array<Record<string, string>> = [];
      const fetchImpl = (async (_url: string | URL | Request, init?: RequestInit) => {
        fetchHeaders.push(init?.headers as Record<string, string>);
        return fakeResponse(200, [`${ACCESS_COOKIE_NAME}=fresh-token; Path=/`]);
      }) as typeof fetch;

      await expect(ensureSingleAccessCookie(page, { stagingUrl: STAGING_URL, pair: PAIR, fetchImpl })).resolves.toEqual(
        { purgedDomains: [".cafemood.app", STAGING_HOST], accessLoginOrigin: null, verification: "cookie-jar" },
      );

      expect(jar.filter((cookie) => cookie.name === ACCESS_COOKIE_NAME)).toEqual([
        { name: ACCESS_COOKIE_NAME, value: "fresh-token", domain: STAGING_HOST, path: "/" },
      ]);
      expect(jar.find((cookie) => cookie.name === "theme")).toEqual({
        name: "theme",
        value: "dark",
        domain: STAGING_HOST,
        path: "/",
      });

      const stamp = calls.find((call) => call.method === "Network.setCookie");
      expect(stamp?.params).toMatchObject({ url: `https://${STAGING_HOST}/`, path: "/", secure: true, httpOnly: true });
      expect(stamp?.params).not.toHaveProperty("domain");
    });

    it("returns the JWT issuer origin so the 302 can be pinned to the configured tenant", async () => {
      const { page } = fakePage([]);
      const token = `header.${Buffer.from(JSON.stringify({ iss: "https://qa-team.cloudflareaccess.com" })).toString(
        "base64url",
      )}.signature`;
      const fetchImpl = (async () => fakeResponse(200, [`${ACCESS_COOKIE_NAME}=${token}; Path=/`])) as typeof fetch;

      const result = await ensureSingleAccessCookie(page, { stagingUrl: STAGING_URL, pair: PAIR, fetchImpl });

      expect(result.accessLoginOrigin).toBe("https://qa-team.cloudflareaccess.com");
    });


    it("refuses a blob: URL before touching the jar", async () => {
      const { page, calls } = fakePage([]);
      let fetched = false;
      const fetchImpl = (async () => {
        fetched = true;
        return fakeResponse(200);
      }) as typeof fetch;

      await expect(
        ensureSingleAccessCookie(page, { stagingUrl: `blob:${STAGING_URL}#x`, pair: PAIR, fetchImpl }),
      ).rejects.toThrow(/refused protocol/);
      expect(calls).toEqual([]);
      expect(fetched).toBe(false);
    });

    it("refuses a blob: URL before Network.setCookie", async () => {
      const { page, calls } = fakePage([]);

      await expect(stampHostOnlyAccessCookie(page, `blob:${STAGING_URL}#x`, "v")).rejects.toThrow(
        /refused protocol/,
      );
      expect(calls).toEqual([]);
    });

    it("refuses an off-origin URL before touching the jar", async () => {
      const { page, calls } = fakePage([]);
      const fetchImpl = (async () => fakeResponse(200)) as typeof fetch;

      await expect(
        ensureSingleAccessCookie(page, {
          stagingUrl: "https://staging.cafemood.app:8443/",
          pair: PAIR,
          fetchImpl,
        }),
      ).rejects.toThrow(/refused origin/);
      expect(calls).toEqual([]);
    });

    it("fails closed when a same-name cookie is scoped to another path", async () => {
      const { page } = fakePage([
        { name: ACCESS_COOKIE_NAME, domain: STAGING_HOST, value: "root", path: "/" },
        { name: ACCESS_COOKIE_NAME, domain: STAGING_HOST, value: "api", path: "/api" },
      ]);

      await expect(verifySingleAccessCookie(page, STAGING_URL)).rejects.toThrow(
        /found 2 \(domains: staging\.cafemood\.app, staging\.cafemood\.app; paths: \/, \/api\)/,
      );
    });

    it("ends the round on a bot challenge without stamping a cookie", async () => {
      const { page, calls } = fakePage([]);
      const fetchImpl = (async () =>
        new Response(null, { status: 403, headers: { "cf-mitigated": "challenge" } })) as typeof fetch;

      await expect(ensureSingleAccessCookie(page, { stagingUrl: STAGING_URL, pair: PAIR, fetchImpl })).rejects.toThrow(
        /env-failure:access-probe-blocked/,
      );

      expect(calls.some((call) => call.method === "Network.setCookie")).toBe(false);
    });

    it("fails closed with the run-log signature when a shadow survives deletion", async () => {
      const { page } = fakePage([{ name: ACCESS_COOKIE_NAME, domain: ".cafemood.app", value: "stale-parent-domain" }], {
        ignoreDeletes: true,
      });
      const fetchImpl = (async () => fakeResponse(200, [`${ACCESS_COOKIE_NAME}=fresh-token; Path=/`])) as typeof fetch;

      await expect(ensureSingleAccessCookie(page, { stagingUrl: STAGING_URL, pair: PAIR, fetchImpl })).rejects.toThrow(
        /env-failure:access-cookie-shadowed — 1 non-canonical CF_Authorization cookie\(s\) survived/,
      );
    });

    it("never reports a cookie value in the failure it raises", async () => {
      const { page } = fakePage([{ name: ACCESS_COOKIE_NAME, domain: ".cafemood.app", value: "secret-value" }], {
        ignoreDeletes: true,
      });
      const fetchImpl = (async () => fakeResponse(200, [`${ACCESS_COOKIE_NAME}=fresh-token; Path=/`])) as typeof fetch;

      const error = await ensureSingleAccessCookie(page, { stagingUrl: STAGING_URL, pair: PAIR, fetchImpl }).then(
        () => null,
        (reason: Error) => reason,
      );

      expect(error?.message).toContain("env-failure:access-cookie-shadowed");
      expect(error?.message).not.toContain("secret-value");
    });
  });

  // BRAWUKA-1121: ego lite 0.6.4.23 gates `Network.getAllCookies` behind
  // `allow-ego-node-cdp-cookie-reads` (off by default), so the 2026-12-02
  // scheduled round stopped before its first navigation. The bootstrap must
  // keep the one-host-only-cookie guarantee without reading the jar: delete
  // every domain that can reach the host, stamp, then prove the cookie on a
  // real navigation to the JSON probe.
  describe("unreadable jar fallback (BRAWUKA-1121)", () => {
    it("covers the host and every parent domain that can send a cookie", () => {
      expect(accessCookiePurgeDomains(STAGING_HOST)).toEqual([STAGING_HOST, `.${STAGING_HOST}`, ".cafemood.app"]);
      expect(accessCookiePurgeDomains("a.b.cafemood.app")).toEqual([
        "a.b.cafemood.app",
        ".a.b.cafemood.app",
        ".b.cafemood.app",
        ".cafemood.app",
      ]);
      // The parent's host-only form never reaches a subdomain; a public suffix
      // is refused by the browser, so neither belongs in the purge.
      expect(accessCookiePurgeDomains("cafemood.app")).toEqual(["cafemood.app", ".cafemood.app"]);
      expect(accessCookiePurgeDomains("")).toEqual([]);
      expect(accessCookiePurgeDomains("staging..cafemood.app")).toEqual([]);
    });

    it("recognises the 0.6.4.23 capability gate and nothing else", () => {
      expect(isCookieReadGatedError(new Error("Reading cookies is not allowed"))).toBe(true);
      expect(isCookieReadGatedError(new Error("Network.getAllCookies failed"))).toBe(false);
      expect(isCookieReadGatedError(undefined)).toBe(false);
    });

    it("deletes every domain-only shape without a path filter", async () => {
      const { page, calls } = fakePage([], { gated: true });

      await expect(purgeKnownAccessCookieDomains(page, STAGING_HOST)).resolves.toEqual([
        STAGING_HOST,
        `.${STAGING_HOST}`,
        ".cafemood.app",
      ]);
      const deletes = calls.filter((call) => call.method === "Network.deleteCookies");
      expect(deletes.map((call) => call.params)).toEqual([
        { name: ACCESS_COOKIE_NAME, domain: STAGING_HOST },
        { name: ACCESS_COOKIE_NAME, domain: `.${STAGING_HOST}` },
        { name: ACCESS_COOKIE_NAME, domain: ".cafemood.app" },
      ]);
    });

    it("purges, stamps, and proves the cookie by navigation when the jar is gated", async () => {
      const { page, jar, calls, navigations } = fakePage(
        [
          { name: ACCESS_COOKIE_NAME, domain: ".cafemood.app", value: "stale-parent-domain" },
          { name: ACCESS_COOKIE_NAME, domain: STAGING_HOST, value: "stale-api", path: "/api" },
          { name: ACCESS_COOKIE_NAME, domain: `.${STAGING_HOST}`, value: "stale-dotted-host" },
          { name: "theme", domain: STAGING_HOST, value: "dark" },
        ],
        { gated: true, landing: STAGING_URL },
      );
      const fetchImpl = (async () => fakeResponse(200, [`${ACCESS_COOKIE_NAME}=fresh-token; Path=/`])) as typeof fetch;

      await expect(ensureSingleAccessCookie(page, { stagingUrl: STAGING_URL, pair: PAIR, fetchImpl })).resolves.toEqual({
        purgedDomains: [STAGING_HOST, `.${STAGING_HOST}`, ".cafemood.app"],
        accessLoginOrigin: null,
        verification: "navigation",
      });

      expect(jar.filter((cookie) => cookie.name === ACCESS_COOKIE_NAME)).toEqual([
        { name: ACCESS_COOKIE_NAME, value: "fresh-token", domain: STAGING_HOST, path: "/" },
      ]);
      expect(jar.find((cookie) => cookie.name === "theme")).toEqual({
        name: "theme",
        value: "dark",
        domain: STAGING_HOST,
        path: "/",
      });
      expect(navigations).toEqual([`https://${STAGING_HOST}${AGENT_QA_VERIFY_PATH}`]);
      expect(calls.filter((call) => call.method === "Network.setCookie")).toHaveLength(1);
    });

    it("stops when the proving navigation lands on the Access login page", async () => {
      const { page } = fakePage([], {
        gated: true,
        landing: `https://${STAGING_HOST}/cdn-cgi/access/login/${STAGING_HOST}?redirect_url=%2Fapi%2Fhealth`,
      });
      const fetchImpl = (async () => fakeResponse(200, [`${ACCESS_COOKIE_NAME}=fresh-token; Path=/`])) as typeof fetch;

      const error = await ensureSingleAccessCookie(page, { stagingUrl: STAGING_URL, pair: PAIR, fetchImpl }).then(
        () => null,
        (reason: Error) => reason,
      );

      expect(error?.message).toContain("env-failure:access-cookie-shadowed");
      expect(error?.message).toContain(`/cdn-cgi/access/login/${STAGING_HOST}`);
      // The login URL's query is dropped from the report.
      expect(error?.message).not.toContain("redirect_url");
    });

    it("stops when the probe answers HTML at the health path", async () => {
      const { page } = fakePage([], { gated: true, landing: STAGING_URL, contentType: "text/html" });
      const fetchImpl = (async () => fakeResponse(200, [`${ACCESS_COOKIE_NAME}=fresh-token; Path=/`])) as typeof fetch;

      await expect(ensureSingleAccessCookie(page, { stagingUrl: STAGING_URL, pair: PAIR, fetchImpl })).rejects.toThrow(
        /answered content type "text\/html" instead of application\/json/,
      );
    });

    it("propagates a jar error that is not the capability gate without stamping", async () => {
      const { page, calls } = fakePage([], { error: "socket hang up" });
      const fetchImpl = (async () => fakeResponse(200, [`${ACCESS_COOKIE_NAME}=fresh-token; Path=/`])) as typeof fetch;

      await expect(ensureSingleAccessCookie(page, { stagingUrl: STAGING_URL, pair: PAIR, fetchImpl })).rejects.toThrow(
        /socket hang up/,
      );
      expect(calls.some((call) => call.method === "Network.setCookie")).toBe(false);
    });

    it("rejects an off-origin URL before any purge or navigation", async () => {
      const { page, calls, navigations } = fakePage([], { gated: true });
      const fetchImpl = (async () => fakeResponse(200)) as typeof fetch;

      await expect(
        ensureSingleAccessCookie(page, { stagingUrl: `https://${STAGING_HOST}:8443/`, pair: PAIR, fetchImpl }),
      ).rejects.toThrow(/refused origin/);
      expect(calls).toEqual([]);
      expect(navigations).toEqual([]);
    });
  });
});
