/**
 * Session-lifecycle checks: sign-out and account switch (BRAWUKA-1117).
 *
 * Sign-out is the case the `__Secure-` deletion contract exists for: Chrome
 * ignores a `Set-Cookie` for a `__Secure-` name that omits `Secure`, so a
 * regression leaves a live cookie in the jar. The account switch is the cache
 * boundary: the viewer tag must change, and a persisted client owned by the
 * previous account must be dropped rather than hydrated.
 */
import { assert, shot } from "../../gate-assert.mjs";
import { SESSION_COOKIE, sessionCookie, signedInContext, viewerCookie } from "../browser.mjs";
import { plantPersistedCache, readPersistedCache } from "../idb.mjs";
import { assertViewer, expectSignedIn, scalar } from "../records.mjs";

/** Poll until the browser's session cookie is gone (or time out). */
async function waitForSessionCookieGone(context, base, timeoutMs = 20000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (!(await sessionCookie(context, base))) return;
    await new Promise((resolve) => setTimeout(resolve, 200));
  }
  throw new Error(`${SESSION_COOKIE} still present ${timeoutMs}ms after sign-out`);
}

/**
 * Sign out and prove the cookie, the row, and the next request all agree.
 *
 * Two legs, because the deletion has two independent sources:
 *   - with the auth service up, its `Set-Cookie` and the action's own clear
 *     both reach the browser;
 *   - with the auth service down, the action's fallback is the ONLY deletion,
 *     which is the case the `__Secure-` attribute rule actually guards (Chrome
 *     drops a `__Secure-` deletion that omits `Secure`).
 */
export async function signOutCheck({ base, db, browser, identity, slug, stack }) {
  await signOutWithServiceUp({ base, db, browser, identity, slug });
  await signOutFallback({ base, db, browser, identity, slug, stack });
}

/** Normal sign-out: the service answers and the next request is anonymous. */
async function signOutWithServiceUp({ base, db, browser, identity, slug }) {
  const { context, page } = await signedInContext(browser, identity, { base, slug });
  try {
    const rows = await expectSignedIn(db, page, identity, { base });
    assert(await sessionCookie(context, base), "no session cookie before sign-out");

    await page.getByRole("button", { name: /Sign out|退出登录/i }).click();
    // The action answers with the cookie deletions; wait on the jar, which is
    // the boundary the `__Secure-` rule governs. Under the beta gate the same
    // response also rewrites the next page request to `/beta`, so the
    // anonymous surface is asserted on a fresh navigation below.
    await waitForSessionCookieGone(context, base);
    assert(
      !(await scalar(db, "select id from auth_session where id = $1", [rows.session.id])),
      "the auth_session row survived sign-out",
    );

    const probe = await context.request.get(`${base}/api/profile/cafes`, { headers: { Origin: base } });
    assert(probe.status() === 401, `next API request returned ${probe.status()}, expected 401`);

    await page.goto(`${base}/settings`, { waitUntil: "domcontentloaded" });
    await page.getByRole("heading", { name: /in closed beta/i }).waitFor({ timeout: 20000 });
    await shot(page, slug, "signed-out");
  } finally {
    await context.close();
  }
}

/** Fallback sign-out: the auth service is down, the action still ends the session. */
async function signOutFallback({ base, db, browser, identity, slug, stack }) {
  const { context, page } = await signedInContext(browser, identity, { base, slug });
  try {
    const rows = await expectSignedIn(db, page, identity, { base });
    await stack.stopAuth();
    // Prove the service is really gone: the passthrough cannot reach it.
    const down = await context.request.get(`${base}/api/auth/ok`);
    assert(down.status() >= 500, `the auth service still answers (${down.status()}) — fallback not exercised`);

    const deletions = [];
    page.on("response", (response) => {
      // `headers()` omits `set-cookie`; `allHeaders()` keeps it (repeated
      // headers are joined with a newline).
      void response
        .allHeaders()
        .then((headers) => {
          const raw = headers["set-cookie"];
          if (!raw) return;
          for (const value of raw.split("\n")) {
            if (value.startsWith(`${SESSION_COOKIE}=`)) deletions.push(value);
          }
        })
        .catch(() => {});
    });

    await page.getByRole("button", { name: /Sign out|退出登录/i }).click();
    await waitForSessionCookieGone(context, base);
    await page.waitForTimeout(400);
    assert(
      !(await scalar(db, "select id from auth_session where id = $1", [rows.session.id])),
      "the local session delete did not run while the auth service was down",
    );
    assert(
      deletions.some((value) => /(?:^|;)\s*Secure(?:;|$)/i.test(value)),
      `${SESSION_COOKIE} was cleared without Secure — Chrome drops that deletion on a __Secure- name (headers: ${JSON.stringify(deletions.slice(0, 3))})`,
    );
    await shot(page, slug, "signed-out-fallback");
  } finally {
    await context.close();
    await stack.startAuth();
  }
}

/** Sign in as the first account, plant its cache entry, then switch accounts. */
export async function switchCheck({ base, db, browser, slug, identities }) {
  const [first, second] = identities;
  const ownerId = await seedFirstAccountAndCache({ base, db, browser, slug, identity: first });

  const next = await signedInContext(browser, second, { base, slug });
  try {
    const rows = await expectSignedIn(db, next.page, second, { base });
    assert(rows.user.id !== ownerId, "the second sign-in reused the first account");
    await assertViewer(next.context, base, rows.user.id);

    // Loading the app runs `restoreClient`; a foreign owner must be deleted.
    await next.page.goto(`${base}/`, { waitUntil: "domcontentloaded" });
    const persisted = await readPersistedCache(next.page);
    assert(
      !persisted || persisted.owner === rows.user.id,
      "the previous account's persisted query cache was hydrated for the new account",
    );
    await shot(next.page, slug, "account-switch");
  } finally {
    await next.context.close();
  }
}

/** First account session + a persisted cache entry it owns; returns its id. */
async function seedFirstAccountAndCache({ base, db, browser, slug, identity }) {
  const first = await signedInContext(browser, identity, { base, slug });
  try {
    const rows = await expectSignedIn(db, first.page, identity, { base });
    const viewer = await viewerCookie(first.context, base);
    assert(viewer?.value === rows.user.id, "the first account has no viewer cookie");
    await plantPersistedCache(first.page, rows.user.id);
    return rows.user.id;
  } finally {
    await first.context.close();
  }
}
