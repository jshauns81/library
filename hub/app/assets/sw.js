importScripts('/assets/sw-saved.js');
importScripts('/assets/sw-read.js', '/assets/sw-notices.js');
/* Book Hoard: the service worker of the installable shell. Hand-written, no build step.

   It keeps what the bookcase needs to open without a connection:
     /assets/*?v=…   kept for good; the address changes when the file does
     /assets/font-*  kept, and fetched again behind the answer
     /covers/*       kept, and fetched again behind the answer; a kept cover the
                     hub then answers 404 for is forgotten
     /               from the network; the kept copy only when the network fails
                     or a proxy answers 502, 503 or 504 for a hub it cannot reach
   A redirect to the sign-on goes back to the browser untouched. /api/*, POSTs
   and every other page are never handled here. The lines above add the parts
   that answer for Saved Books, for a Saved ebook's pages, and for a Notice
   sent to this device.

   Nothing is kept unless it is what its address says: a script is a script and
   the bookcase is the bookcase. A sign-on that answers an ended session with
   its own page and 200 is shown, and never kept.

   What is kept is one Reader's. The page says who is signed in each time the
   hub tells it, and the name is written here in Cache Storage, beside the
   bookcase it belongs to. The kept bookcase and Saved Books are answered only
   for that Reader, and when the page names another they are emptied first. A
   worker that starts with no connection goes by the name it last wrote. */

const SHELL = 'shell-v1';
const COVERS = 'covers-v1';
const MOST_COVERS = 900;
const HOME = '/';
// inside SHELL: the bookcase as it was last fetched, until the page says whose it is; and the Reader's name
const FETCHED = '/_fetched';
const READER = '/_reader';
const WHOSE = 'X-Hoard-Reader';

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
const type = (response) => response.headers.get('Content-Type') || '';
// What a file of the app is, by the end of its name. A file of no kind named here is not kept.
const KINDS = { js: 'javascript', css: 'text/css', woff2: 'font/', png: 'image/', webp: 'image/', webmanifest: 'application/manifest+json' };
const kind = (pathname) => KINDS[pathname.slice(pathname.lastIndexOf('.') + 1)];

/* ───────── whose device this is ───────── */
// Setting a fetched bookcase aside, naming the Reader and keeping a copy are done one at a time,
// in the order they were asked for: a page is set aside before it can say whose it is.
let line = Promise.resolve();
const inLine = (work) => { line = line.then(work).catch(() => {}); return line; };
let reader;
// the Reader this device is kept for, or '' when no page has ever said
self.hoardReader = async () => {
  if (reader === undefined) {
    const kept = await (await caches.open(SHELL)).match(READER);
    reader = kept ? await kept.text() : '';
  }
  return reader;
};

/* The body of the bookcase and the headers it came with, or null for anything else. The case
   page always carries its Books in data-case on <main id="case">; a sign-on page never does. */
async function bookcase(response) {
  if (!whole(response) || !type(response).startsWith('text/html')) return null;
  const text = await response.text(), at = text.indexOf('<main id="case"');
  if (at < 0 || !text.slice(at, at + 600).includes(' data-case="')) return null;
  const headers = new Headers(response.headers);
  // the body is kept as text: what was said about its bytes on the wire no longer holds
  headers.delete('Content-Encoding'); headers.delete('Content-Length');
  return { text, headers };
}
const put = async (key, page) => (await caches.open(SHELL)).put(key, new Response(page.text, { headers: page.headers }));

/* The page has said who is signed in. */
async function named(name, event) {
  const cache = await caches.open(SHELL), last = await self.hoardReader();
  if (last !== name) {
    // another Reader: the last one's bookcase, covers and Saved Books go before anything is answered for this one
    reader = name;
    await cache.delete(HOME);
    await caches.delete(COVERS);
    // every Saved Book, whichever Format: each kind is kept in a cache named saved-…
    for (const kept of await caches.keys()) if (kept.startsWith('saved-')) await caches.delete(kept);
    await cache.put(READER, new Response(name));
  }
  // the bookcase that page was loaded from is this Reader's, and becomes the kept one
  const fetched = await cache.match(FETCHED);
  if (fetched) {
    const client = fetched.headers.get('X-Hoard-Client'), from = event.source && event.source.id;
    const theirs = client && from ? client === from : Date.now() - fetched.headers.get('X-Hoard-At') < 120000;
    if (theirs) {
      const headers = new Headers(fetched.headers);
      headers.set(WHOSE, name);
      await put(HOME, { text: await fetched.text(), headers });
      await cache.delete(FETCHED);
    }
  }
  if (event.ports[0]) event.ports[0].postMessage({ other: !!last && last !== name });
}

async function versioned(request) {
  const cache = await caches.open(SHELL);
  const kept = await cache.match(request);
  if (kept) return kept;
  const response = await fetch(request);
  const url = new URL(request.url), want = kind(url.pathname);
  if (whole(response) && want && type(response).includes(want)) {
    await cache.put(request, response.clone());
    // the same file under an older version is no longer linked
    for (const old of await cache.keys()) {
      const other = new URL(old.url);
      if (other.pathname === url.pathname && other.search !== url.search) await cache.delete(old);
    }
  }
  return response;
}

/* gone says a kept copy is forgotten when the hub answers 404 for it: a cover of a Book that is
   no longer on this Reader's bookcase. Any other failure leaves the kept copy where it is. */
async function keptThenFresh(event, name, isKind, most, gone) {
  const cache = await caches.open(name);
  const kept = await cache.match(event.request);
  const fresh = fetch(event.request).then(async (response) => {
    if (whole(response) && isKind(type(response))) {
      await cache.put(event.request, response.clone());
      if (most) {
        const keys = await cache.keys();
        for (const old of keys.slice(0, Math.max(0, keys.length - most))) await cache.delete(old);
      }
    } else if (gone && response.status === 404 && response.type === 'basic' && !response.redirected) {
      await cache.delete(event.request);
    }
    return response;
  });
  if (!kept) return fresh;
  event.waitUntil(fresh.catch(() => {}));
  return kept;
}

async function home(event) {
  const keptCopy = async () => {
    const kept = await (await caches.open(SHELL)).match(HOME), whose = await self.hoardReader();
    return kept && whose && kept.headers.get(WHOSE) === whose ? kept : null;
  };
  let response;
  try {
    response = await fetch(event.request);
  } catch (error) {
    const kept = await keptCopy();
    if (kept) return kept;
    throw error;
  }
  // A proxy in front of a hub that is stopped answers for it. That is no connection too.
  if (response.status === 502 || response.status === 503 || response.status === 504) {
    const kept = await keptCopy();
    if (kept) return kept;
  }
  // Whose bookcase this is, the page it becomes will say. Until then it is set aside,
  // and the kept one stays as it was.
  const copy = response.clone(), client = event.resultingClientId || '';
  event.waitUntil(inLine(async () => {
    const page = await bookcase(copy);
    if (!page) return;
    page.headers.set('X-Hoard-Client', client); page.headers.set('X-Hoard-At', String(Date.now()));
    await put(FETCHED, page);
  }));
  return response;
}

/* The first visit loads the bookcase before this worker is in control. The page then names
   the Reader and asks for a copy to be kept, so the app opens offline from the start. */
async function keepHome() {
  const whose = await self.hoardReader();
  if (!whose) return;
  const kept = await (await caches.open(SHELL)).match(HOME);
  if (kept && kept.headers.get(WHOSE) === whose) return;
  const page = await bookcase(await fetch(HOME, { credentials: 'same-origin', redirect: 'manual' }));
  if (!page) return;
  page.headers.set(WHOSE, whose);
  await put(HOME, page);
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
    event.respondWith(keptThenFresh(event, COVERS, (type) => type.startsWith('image/'), MOST_COVERS, true));
    return;
  }
  if (request.mode === 'navigate' && url.pathname === HOME) event.respondWith(home(event));
});

self.addEventListener('message', (event) => {
  const said = event.data;
  const name = said && typeof said.reader === 'string' ? said.reader.trim().toLowerCase() : '';
  if (said !== 'keep-home' && !name) return;
  event.waitUntil(inLine(() => (name ? named(name, event) : keepHome())));
});
