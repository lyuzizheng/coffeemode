import { describe, expect, it } from "vitest";
import { cloudflareBeaconAllowed, contentSecurityPolicy } from "@/lib/security/headers";

/**
 * BRAWUKA-981: Cloudflare's zone-level Web Analytics `auto_install` injects
 * `beacon.min.js` into every hostname of the zone, staging included.
 * A CSP exception keyed on the production deploy alone therefore left every
 * staging page load logging a `script-src` violation. The exception follows
 * the deploy environment because that is what the edge actually does.
 *
 * BRAWUKA-1116 adds the OAuth provider `form-action` exception. The deployed
 * policy is pinned below so that exception cannot widen any other directive.
 */
const BEACON_SCRIPT = "https://static.cloudflareinsights.com";
const BEACON_CONNECT = "https://cloudflareinsights.com";

/** Serialized value of one directive (`policy` is joined with "; "). */
function directive(policy: string, name: string): string {
  return policy.split("; ").find((part) => part.startsWith(`${name} `)) ?? "";
}

describe("cloudflareBeaconAllowed", () => {
  it("grants the beacon on both deployed environments", () => {
    expect(cloudflareBeaconAllowed("production")).toBe(true);
    expect(cloudflareBeaconAllowed("staging")).toBe(true);
  });

  it("stays closed where no zone edge injects the beacon", () => {
    expect(cloudflareBeaconAllowed(undefined)).toBe(false);
    expect(cloudflareBeaconAllowed("")).toBe(false);
    expect(cloudflareBeaconAllowed("local")).toBe(false);
  });
});

describe("contentSecurityPolicy beacon exception", () => {
  it("allows the beacon hosts for a staging build", () => {
    const policy = contentSecurityPolicy(true, cloudflareBeaconAllowed("staging"));

    expect(directive(policy, "script-src")).toContain(BEACON_SCRIPT);
    expect(directive(policy, "connect-src")).toContain(BEACON_CONNECT);
  });

  it("leaves the policy closed without a deploy environment", () => {
    const policy = contentSecurityPolicy(true, cloudflareBeaconAllowed(undefined));

    expect(policy).not.toContain(BEACON_SCRIPT);
    expect(policy).not.toContain(BEACON_CONNECT);
  });

  it("never widens script-src past 'unsafe-inline'", () => {
    const policy = contentSecurityPolicy(true, cloudflareBeaconAllowed("production"));
    const scriptSrc = directive(policy, "script-src");

    expect(policy).not.toContain("'unsafe-eval'");
    expect(scriptSrc).not.toContain(BEACON_CONNECT);
  });
});

/**
 * BRAWUKA-1116: the sign-in form posts same-origin to `/auth/sign-in`, and the
 * route answers `303 Location: https://accounts.google.com/...` with the state
 * cookie. Chrome applies `form-action` to the redirect target of a form
 * submission, so `'self'` alone blocked the provider hop and the browser never
 * navigated.
 *
 * The deployed policy is duplicated here on purpose — this is the contract, not
 * a restatement of the implementation (same rationale as the agent list in
 * `ai-crawler-policy.test.ts`). A CSP edit is a security edit, so every
 * directive has to change on purpose, not by accident.
 */
const OAUTH_FORM_ACTION = "form-action 'self' https://accounts.google.com https://appleid.apple.com";

/** Deployed policy in order: `NODE_ENV=production`, no beacon (local/CI build). */
const DEPLOYED_POLICY = [
  "default-src 'self'",
  "script-src 'self' 'unsafe-inline' https://cdn.apple-mapkit.com https://challenges.cloudflare.com",
  "style-src 'self' 'unsafe-inline'",
  "img-src 'self' data: blob: https://images.cafemood.app https://staging-images.cafemood.app " +
    "https://tiles.openfreemap.org https://lh3.googleusercontent.com " +
    "https://cdn.apple-mapkit.com https://challenges.cloudflare.com",
  "font-src 'self' data:",
  "connect-src 'self' https://tiles.openfreemap.org https://cdn.apple-mapkit.com " +
    "https://api.apple-mapkit.com https://gsp10.apple-mapkit.com https://maps-api.apple.com " +
    "https://challenges.cloudflare.com https://*.r2.cloudflarestorage.com",
  "frame-src 'self' https://challenges.cloudflare.com",
  "worker-src 'self' blob:",
  "object-src 'none'",
  "base-uri 'self'",
  OAUTH_FORM_ACTION,
  "frame-ancestors 'self'",
  "upgrade-insecure-requests",
];

describe("contentSecurityPolicy form-action", () => {
  it("allows both OAuth provider origins the sign-in route redirects to", () => {
    const formAction = directive(contentSecurityPolicy(true, false), "form-action");

    expect(formAction).toBe(OAUTH_FORM_ACTION);
  });

  it("keeps every other deployed directive at its pre-change value", () => {
    expect(contentSecurityPolicy(true, false).split("; ")).toEqual(DEPLOYED_POLICY);
  });

  it("leaves form-action identical for every environment and beacon combination", () => {
    for (const isProduction of [true, false]) {
      for (const allowCloudflareBeacon of [true, false]) {
        const policy = contentSecurityPolicy(isProduction, allowCloudflareBeacon);

        expect(directive(policy, "form-action")).toBe(OAUTH_FORM_ACTION);
      }
    }
  });

  it("grants the provider origins to form-action only", () => {
    const policy = contentSecurityPolicy(true, cloudflareBeaconAllowed("staging"));

    for (const entry of policy.split("; ")) {
      if (entry.startsWith("form-action ")) continue;
      expect(entry).not.toContain("accounts.google.com");
      expect(entry).not.toContain("appleid.apple.com");
    }
  });
});
