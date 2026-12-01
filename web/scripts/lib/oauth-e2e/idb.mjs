/**
 * IndexedDB cache-scope probes for the OAuth regression suite (BRAWUKA-1117).
 *
 * The TanStack persister stores one dehydrated client under
 * `coffeemode-persisted-client`, tagged with the `cm_viewer` id that produced
 * it. A cache written by account A must never hydrate account B on a shared
 * device (BRAWUKA-573). These helpers plant and read that entry from the page.
 */
import { PERSISTER } from "./browser.mjs";

/** Write a cache entry owned by `owner` into the page's IndexedDB. */
export async function plantPersistedCache(page, owner) {
  await page.evaluate(
    async ({ dbName, storeName, key, ownerId }) => {
      await new Promise((resolve, reject) => {
        const open = indexedDB.open(dbName, 1);
        open.onupgradeneeded = () => open.result.createObjectStore(storeName);
        open.onerror = () => reject(open.error);
        open.onsuccess = () => {
          const tx = open.result.transaction(storeName, "readwrite");
          tx.objectStore(storeName).put({ owner: ownerId, client: { queries: [] } }, key);
          tx.oncomplete = () => resolve(undefined);
          tx.onerror = () => reject(tx.error);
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
