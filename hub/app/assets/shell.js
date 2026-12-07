/* Book Hoard: the installable shell. Hand-written, no build step.
   It registers the service worker, and empties what this device keeps when a
   different Reader signs in, because the kept bookcase opens without sign-in. */
(() => {
'use strict';
if (!('serviceWorker' in navigator)) return;

const READER = 'hoard.reader';
const SAVED_BOOKS = 'hoard.saved';
const recall = () => { try { return localStorage.getItem(READER); } catch (e) { return null; } };
const remember = (name) => { try { localStorage.setItem(READER, name); } catch (e) { /* private mode */ } };

async function ask(path) {
  const r = await fetch(path, { headers: { Accept: 'application/json' }, redirect: 'manual', cache: 'no-store' });
  return { status: r.status, body: r.ok ? await r.json() : null };
}

/* Who is signed in, or '' when that cannot be told: offline, or sign-in lapsed.
   /api/listen answers 404 or 503 on a hub without Listen, and /api/status then says. */
async function reader() {
  try {
    let a = await ask('/api/listen');
    if (a.body && a.body.reader) return String(a.body.reader).trim().toLowerCase();
    if (a.status !== 404 && a.status !== 503) return '';
    a = await ask('/api/status');
    return a.body && a.body.user && a.body.user.username ? String(a.body.user.username).trim().toLowerCase() : '';
  } catch (e) { return ''; }
}

async function forget() {
  if (window.caches) for (const name of await caches.keys()) await caches.delete(name);
  if (window.indexedDB) await new Promise((done) => {
    const gone = indexedDB.deleteDatabase(SAVED_BOOKS);
    gone.onsuccess = gone.onerror = gone.onblocked = () => done();
  });
}

/* The first visit loads before the worker is in control, so nothing it fetched
   was kept. Fetch the same files again through the worker, and ask for the page. */
async function keep() {
  await navigator.serviceWorker.ready;
  if (!navigator.serviceWorker.controller) await new Promise((done) => navigator.serviceWorker.addEventListener('controllerchange', done, { once: true }));
  const worker = navigator.serviceWorker.controller;
  if (!worker) return;
  if (location.pathname === '/') worker.postMessage('keep-home');
  const seen = performance.getEntriesByType('resource').map((e) => e.name)
    .filter((u) => u.startsWith(location.origin + '/assets/') || u.startsWith(location.origin + '/covers/'));
  for (const u of new Set(seen)) { try { await fetch(u); } catch (e) { /* kept on a later visit */ } }
}

(async () => {
  const controlled = !!navigator.serviceWorker.controller;
  try { await navigator.serviceWorker.register('/assets/sw.js', { scope: '/', updateViaCache: 'none' }); } catch (e) { return; }
  const now = await reader(), before = recall();
  let emptied = false;
  if (now && before && now !== before) { try { await forget(); emptied = true; } catch (e) { /* try again next visit */ return; } }
  if (now) remember(now);
  if (!controlled || emptied) keep().catch(() => {});
})();
})();
