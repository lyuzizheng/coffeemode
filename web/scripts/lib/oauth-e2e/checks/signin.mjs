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
