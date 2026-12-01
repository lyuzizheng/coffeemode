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
import {
  clearPersisterDeletes,
  plantPersistedCache,
  waitForForeignCacheDropped,
  waitForPersisterDelete,
} from "../idb.mjs";
import { assertViewer, expectSignedIn, scalar } from "../records.mjs";

/** Poll until `read()` reports the condition, or fail. */
async function waitForCondition(check, message, timeoutMs = 10000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (await check()) return;
    await new Promise((resolve) => setTimeout(resolve, 200));
  }
  throw new Error(message);
}

/** Poll until the browser's session cookie is gone (or time out). */
async function waitForSessionCookieGone(context, base, timeoutMs = 20000) {
  await waitForCondition(
    async () => !(await sessionCookie(context, base)),
    `${SESSION_COOKIE} still present ${timeoutMs}ms after sign-out`,
    timeoutMs,
  );
}

/**
 * Record the session-cookie deletions carried by the sign-out server-action
 * response ONLY.
 *
 * Sampling every response lets the proxy's post-sign-out navigation mask the
 * action: `proxy-session.ts` finds no live row and emits its own `Secure`
 * deletion. The contract under test is the header the ACTION writes, so the
 * collector keeps POST responses and ignores the follow-up navigation.
 */
function collectActionDeletions(page) {
  const deletions = [];
  page.on("response", (response) => {
    if (response.request().method() !== "POST") return;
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
  return deletions;
}

/** True when a `Set-Cookie` value carries the `Secure` attribute. */
function hasSecureAttribute(value) {
  return /(?:^|;)\s*Secure(?:;|$)/i.test(value);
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

    const deletions = collectActionDeletions(page);
    await page.getByRole("button", { name: /Sign out|退出登录/i }).click();
    await waitForSessionCookieGone(context, base);
    await waitForCondition(
      async () => deletions.length > 0,
      "the sign-out action response carried no session-cookie deletion",
      5000,
    );
    assert(
      !(await scalar(db, "select id from auth_session where id = $1", [rows.session.id])),
      "the local session delete did not run while the auth service was down",
    );
    // Every deletion the ACTION writes must carry Secure: Chrome drops an
    // unsafe deletion of a `__Secure-` cookie, leaving the browser signed in.
    const unsafe = deletions.filter((value) => !hasSecureAttribute(value));
    assert(
      unsafe.length === 0,
      `${SESSION_COOKIE} was deleted without Secure by the sign-out action: ${JSON.stringify(unsafe)}`,
    );
    await shot(page, slug, "signed-out-fallback");
  } finally {
    await context.close();
    await stack.startAuth();
  }
}

/** Sign in as the first account, then prove the second never hydrates its cache. */
export async function switchCheck({ base, db, browser, slug, identities }) {
  const [first, second] = identities;
  const firstUserId = await signInFirstAccount({ base, db, browser, slug, identity: first });

  const next = await signedInContext(browser, second, { base, slug });
  try {
    const rows = await expectSignedIn(db, next.page, second, { base });
    assert(rows.user.id !== firstUserId, "the second sign-in reused the first account");
    await assertViewer(next.context, base, rows.user.id);

    // Stop the app before planting. The signed-in page persists its own cache
    // on a throttle; a trailing write between the fixture and the reload would
    // replace the foreign entry with the second account's own, which makes the
    // guard look idle. `/api/auth/ok` is same-origin, serves no app bundle, and
    // leaves IndexedDB and sessionStorage available.
    await next.page.goto(`${base}/api/auth/ok`, { waitUntil: "domcontentloaded" });

    // Each browser context has isolated storage, so the previous account's
    // cache must be PLANTED in this context: that is the only way the
    // foreign-owner drop in `lib/query/persister.ts` can be exercised. The
    // fixture is a real `PersistedClient` — TanStack deletes an invalid one on
    // restore, which would make the guard's absence invisible.
    const planted = await plantPersistedCache(next.page, firstUserId);
    assert(planted?.owner === firstUserId, "the foreign cache fixture was not written");
    assert(
      planted.client?.buster === "v1" && typeof planted.client?.timestamp === "number",
      "the foreign cache fixture is not a valid PersistedClient",
    );

    await clearPersisterDeletes(next.page);
    await next.page.goto(`${base}/`, { waitUntil: "domcontentloaded" });

    // The guard's own delete is the proof. Hydrating a valid payload leaves no
    // delete behind, and a later persist can still replace the entry, so "the
    // entry is gone" alone cannot attribute the outcome.
    const deletes = await waitForPersisterDelete(next.page);
    assert(
      deletes.length > 0,
      "the owner guard did not delete the foreign persisted client — expected IDBObjectStore.delete(coffeemode-persisted-client) during restore",
    );

    const after = await waitForForeignCacheDropped(next.page, firstUserId);
    assert(
      !after || after.owner === rows.user.id,
      "the first account's persisted query cache survived under the second account",
    );
    await shot(next.page, slug, "account-switch");
  } finally {
    await next.context.close();
  }
}

/** First account session (closed before the switch); returns its user id. */
async function signInFirstAccount({ base, db, browser, slug, identity }) {
  const first = await signedInContext(browser, identity, { base, slug });
  try {
    const rows = await expectSignedIn(db, first.page, identity, { base });
    const viewer = await viewerCookie(first.context, base);
    assert(viewer?.value === rows.user.id, "the first account has no viewer cookie");
    return rows.user.id;
  } finally {
    await first.context.close();
  }
}
