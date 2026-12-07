importScripts('/assets/sw-saved.js');
/* Book Hoard: the service worker of the installable shell. Hand-written, no build step.

   It keeps what the bookcase needs to open without a connection:
     /assets/*?v=…   kept for good; the address changes when the file does
     /assets/font-*  kept, and fetched again behind the answer
     /covers/*       kept, and fetched again behind the answer
     /               from the network; the kept copy only when the network fails
   A redirect to the sign-on goes back to the browser untouched. /api/*, POSTs
   and every other page are never handled here. The line above adds the part
   that answers for Saved Books. */

const SHELL = 'shell-v1';
const COVERS = 'covers-v1';
const MOST_COVERS = 900;
const HOME = '/';

// Only this script's own caches, so a Saved Book is never swept away with them.
const mine = (name) => name.startsWith('shell-') || name.startsWith('covers-');

self.addEventListener('install', () => { self.skipWaiting(); });

self.addEventListener('activate', (event) => {
  event.waitUntil((async () => {
    for (const name of await caches.keys()) {
      if (mine(name) && name !== SHELL && name !== COVERS) await caches.delete(name);
    }
    await self.clients.claim();
  })());
});

// A page as the hub sent it to a signed-in Reader, not a redirect followed to the sign-on.
const whole = (response) => response.ok && response.type === 'basic' && !response.redirected;

async function versioned(request) {
  const cache = await caches.open(SHELL);
  const kept = await cache.match(request);
  if (kept) return kept;
  const response = await fetch(request);
  if (whole(response)) {
    await cache.put(request, response.clone());
    // the same file under an older version is no longer linked
    const url = new URL(request.url);
    for (const old of await cache.keys()) {
      const other = new URL(old.url);
      if (other.pathname === url.pathname && other.search !== url.search) await cache.delete(old);
    }
  }
  return response;
}

async function keptThenFresh(event, name, isKind, most) {
  const cache = await caches.open(name);
  const kept = await cache.match(event.request);
  const fresh = fetch(event.request).then(async (response) => {
    if (whole(response) && isKind(response.headers.get('Content-Type') || '')) {
      await cache.put(event.request, response.clone());
      if (most) {
        const keys = await cache.keys();
        for (const old of keys.slice(0, Math.max(0, keys.length - most))) await cache.delete(old);
      }
    }
    return response;
  });
  if (!kept) return fresh;
  event.waitUntil(fresh.catch(() => {}));
  return kept;
}

async function home(request) {
  let response;
  try {
    response = await fetch(request);
  } catch (error) {
    const kept = await (await caches.open(SHELL)).match(HOME);
    if (kept) return kept;
    throw error;
  }
  if (whole(response)) await (await caches.open(SHELL)).put(HOME, response.clone());
  return response;
}

self.addEventListener('fetch', (event) => {
  const request = event.request;
  if (request.method !== 'GET') return;
  const url = new URL(request.url);
  if (url.origin !== self.location.origin) return;
  if (url.pathname.startsWith('/assets/')) {
    if (url.searchParams.has('v')) event.respondWith(versioned(request));
    else if (/^\/assets\/font-[a-z0-9-]+\.woff2$/.test(url.pathname)) event.respondWith(keptThenFresh(event, SHELL, (type) => type.startsWith('font/')));
    return;
  }
  if (url.pathname.startsWith('/covers/')) {
    event.respondWith(keptThenFresh(event, COVERS, (type) => type.startsWith('image/'), MOST_COVERS));
    return;
  }
  if (request.mode === 'navigate' && url.pathname === HOME) event.respondWith(home(request));
});

// The first visit loads the bookcase before this worker is in control. The
// page then asks for a copy to be kept, so the app opens offline from the start.
self.addEventListener('message', (event) => {
  if (event.data !== 'keep-home') return;
  event.waitUntil((async () => {
    const cache = await caches.open(SHELL);
    if (await cache.match(HOME)) return;
    const response = await fetch(HOME, { credentials: 'same-origin', redirect: 'manual' });
    if (whole(response)) await cache.put(HOME, response);
  })().catch(() => {}));
});
