/**
 * Sign-in checks: the provider start and the synthetic completion
 * (BRAWUKA-1117).
 *
 * `start` is the check the two live regressions would have failed. `complete`
 * proves the round-trip actually produces the rows and the session the product
 * depends on, so a start that "looks right" cannot pass alone.
 */
import { assert, shot } from "../../gate-assert.mjs";
import { completeSignIn, newOAuthContext, startGoogleSignIn } from "../browser.mjs";
import { assertSessionCookie, assertViewer, expectSignedIn } from "../records.mjs";
import { startOAuthStack } from "../stack.mjs";

/**
 * Click "Continue with Google" and stop at the provider.
 *
 * The context is handed to `complete` when both checks run; a filtered run
 * closes it here so no browser is left behind.
 */
export async function startCheck({ base, browser, identity, slug, state, shouldRun }) {
  const context = await newOAuthContext(browser);
  try {
    const started = await startGoogleSignIn(context, identity, { base, slug });
    state.signedIn = { context, page: started.page, state: started.state };
  } catch (error) {
    await context.close();
    throw error;
  }
  if (!shouldRun("complete")) await context.close();
}

/** Finish the callback and assert the browser + database state. */
export async function completeCheck({ base, db, slug, identity, state }) {
  assert(state.signedIn, "the start check did not produce a browser session");
  const { context, page, state: flowState } = state.signedIn;
  try {
    await completeSignIn(page, identity, { base, state: flowState });
    const rows = await expectSignedIn(db, page, identity, { base });
    await assertSessionCookie(context, base);
    await assertViewer(context, base, rows.user.id);
    await shot(page, slug, "signed-in");
  } finally {
    await context.close();
  }
}

/**
 * The staging origin condition: `X-Forwarded-Proto: http` on the POST while
 * the visitor is on `https`.
 *
 * This is the BRAWUKA-1113 shape: the tunnel reaches Traefik over plain HTTP
 * and Traefik re-sets the header from that hop (ADR-0009), so the callback
 * origin must come from the validated `Origin` header. A regression to
 * `getRedirectOrigin` would put `http://…` in `redirect_uri` and fail
 * `startGoogleSignIn`'s assertion. The main stack announces `https`; this
 * variant reproduces the deployed header set.
 */
export async function startHttpProtoCheck({ dbUrl, certDir, browser, slug, identity }) {
  const stack = await startOAuthStack({
    dbUrl,
    certDir,
    betaMode: "1",
    writeProto: "http",
  });
  try {
    const context = await newOAuthContext(browser);
    try {
      const started = await startGoogleSignIn(context, identity, { base: stack.base, slug });
      const redirectUri = new URL(started.googleUrl).searchParams.get("redirect_uri");
      assert(
        redirectUri === `${stack.base}/auth/callback`,
        `redirect_uri is ${redirectUri} with X-Forwarded-Proto: http — the validated Origin did not win`,
      );
    } finally {
      await context.close();
    }
  } finally {
    await stack.stop();
  }
}
