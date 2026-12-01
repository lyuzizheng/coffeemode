/**
 * IndexedDB cache-scope probes for the OAuth regression suite (BRAWUKA-1117).
 *
 * The TanStack persister stores one dehydrated client under
 * `coffeemode-persisted-client`, tagged with the `cm_viewer` id that produced
 * it. A cache written by account A must never hydrate account B on a shared
 * device (BRAWUKA-573). These helpers plant and read that entry from the page.
 */
import { PERSISTER, PERSISTER_DELETES_KEY } from "./browser.mjs";

/**
 * Write a valid TanStack `PersistedClient` owned by `owner` into the page's
 * IndexedDB and return the stored entry.
 *
 * The payload must be valid: `timestamp`, the app's `buster` (see
 * `lib/query/persist-options.ts`) and a `clientState`. `persistQueryClientRestore`
 * calls `removeClient()` on an invalid payload, so an incomplete fixture would
 * disappear without the owner guard ever running and make the account-switch
 * check vacuous.
 *
 * Write and read happen in one page evaluation: a separate round trip lets the
 * live persister overwrite the fixture between them.
 */
export async function plantPersistedCache(page, owner, buster = "v1") {
  return page.evaluate(
    async ({ dbName, storeName, key, ownerId, busterValue }) => {
      return new Promise((resolve, reject) => {
        const open = indexedDB.open(dbName, 1);
        open.onupgradeneeded = () => open.result.createObjectStore(storeName);
        open.onerror = () => reject(open.error);
        open.onsuccess = () => {
          // Write and read back inside one transaction: the live persister
          // cannot interleave, so the returned entry proves what was stored.
          const tx = open.result.transaction(storeName, "readwrite");
          const store = tx.objectStore(storeName);
          const client = {
            timestamp: Date.now(),
            buster: busterValue,
            clientState: { mutations: [], queries: [] },
          };
          store.put({ owner: ownerId, client }, key);
          const get = store.get(key);
          let stored = null;
          get.onsuccess = () => {
            stored = get.result ?? null;
          };
          tx.oncomplete = () => resolve(stored);
          tx.onerror = () => reject(tx.error);
          tx.onabort = () => reject(tx.error ?? new Error("indexedDB transaction aborted"));
        };
      });
    },
    { ...PERSISTER, ownerId: owner, busterValue: buster },
  );
}

/** Read the persisted cache entry, or null when absent/unreadable. */
export async function readPersistedCache(page) {
  return page.evaluate(
    async ({ dbName, storeName, key }) =>
      new Promise((resolve) => {
        const open = indexedDB.open(dbName, 1);
        open.onupgradeneeded = () => open.result.createObjectStore(storeName);
        open.onerror = () => resolve(null);
        open.onsuccess = () => {
          try {
            const tx = open.result.transaction(storeName, "readonly");
            const get = tx.objectStore(storeName).get(key);
            get.onsuccess = () => resolve(get.result ?? null);
            get.onerror = () => resolve(null);
          } catch {
            resolve(null);
          }
        };
      }),
    PERSISTER,
  );
}

/**
 * Wait until the entry no longer carries `ownerId`.
 *
 * `restoreClient` deletes a foreign-owner entry while the app mounts and then
 * persists the current viewer's data, so the stable assertion is "the foreign
 * owner is gone" — not "the key is absent". Returns the final entry.
 */
export async function waitForForeignCacheDropped(page, ownerId, timeoutMs = 10000) {
  const deadline = Date.now() + timeoutMs;
  let entry = await readPersistedCache(page);
  while (Date.now() < deadline) {
    if (!entry || entry.owner !== ownerId) return entry;
    await new Promise((resolve) => setTimeout(resolve, 200));
    entry = await readPersistedCache(page);
  }
  throw new Error(`the cache entry owned by ${ownerId} survived ${timeoutMs}ms`);
}

/**
 * `IDBObjectStore.delete` calls for the persister key, as recorded by the
 * context init script in `browser.mjs`.
 */
export async function readPersisterDeletes(page) {
  return page.evaluate((recordKey) => {
    try {
      return JSON.parse(sessionStorage.getItem(recordKey) ?? "[]");
    } catch {
      return [];
    }
  }, PERSISTER_DELETES_KEY);
}

/** Drop the delete record before the navigation whose mount is under test. */
export async function clearPersisterDeletes(page) {
  await page.evaluate((recordKey) => {
    try {
      sessionStorage.removeItem(recordKey);
    } catch {
      // Opaque origin: nothing recorded.
    }
  }, PERSISTER_DELETES_KEY);
}

/**
 * Wait for the persister key's delete. Returns the observed timestamps, or an
 * empty array on timeout so the caller can assert with its own message.
 */
export async function waitForPersisterDelete(page, timeoutMs = 10000) {
  const deadline = Date.now() + timeoutMs;
  let deletes = await readPersisterDeletes(page);
  while (deletes.length === 0 && Date.now() < deadline) {
    await new Promise((resolve) => setTimeout(resolve, 100));
    deletes = await readPersisterDeletes(page);
  }
  return deletes;
}
