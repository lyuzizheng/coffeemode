/**
 * IndexedDB cache-scope probes for the OAuth regression suite (BRAWUKA-1117).
 *
 * The TanStack persister stores one dehydrated client under
 * `coffeemode-persisted-client`, tagged with the `cm_viewer` id that produced
 * it. A cache written by account A must never hydrate account B on a shared
 * device (BRAWUKA-573). These helpers plant and read that entry from the page.
 */
import { PERSISTER } from "./browser.mjs";

/**
 * Write a cache entry owned by `owner` into the page's IndexedDB and return
 * the owner read back.
 *
 * Write and read happen in one page evaluation: a separate round trip lets the
 * live persister overwrite the fixture between them, which would make the
 * account-switch check vacuous.
 */
export async function plantPersistedCache(page, owner) {
  return page.evaluate(
    async ({ dbName, storeName, key, ownerId }) => {
      return new Promise((resolve, reject) => {
        const open = indexedDB.open(dbName, 1);
        open.onupgradeneeded = () => open.result.createObjectStore(storeName);
        open.onerror = () => reject(open.error);
        open.onsuccess = () => {
          // Write and read back inside one transaction: the live persister
          // cannot interleave, so the returned owner proves what was stored.
          const tx = open.result.transaction(storeName, "readwrite");
          const store = tx.objectStore(storeName);
          store.put({ owner: ownerId, client: { queries: [] } }, key);
          const get = store.get(key);
          let owner = null;
          get.onsuccess = () => {
            owner = get.result?.owner ?? null;
          };
          tx.oncomplete = () => resolve(owner);
          tx.onerror = () => reject(tx.error);
          tx.onabort = () => reject(tx.error ?? new Error("indexedDB transaction aborted"));
        };
      });
    },
    { ...PERSISTER, ownerId: owner },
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
