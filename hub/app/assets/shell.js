/* Book Hoard: the installable shell. Hand-written, no build step.
   It registers the service worker and tells it who is signed in. The worker
   keeps a bookcase, covers and Saved Books for one Reader, whose name it writes
   in Cache Storage beside them, because the kept bookcase opens without
   sign-in. When another Reader is named it empties them, and this script
   empties the list of Saved Books. */
(() => {
'use strict';
if (!('serviceWorker' in navigator)) return;

// the lists of Saved Books: audiobooks, and ebooks
const SAVED_BOOKS = ['hoard.saved', 'hoard.read'];

async function ask(path) {
  const r = await fetch(path, { headers: { Accept: 'application/json' }, redirect: 'manual', cache: 'no-store' });
  return { status: r.status, body: r.ok ? await r.json() : null };
}

/* Who is signed in, or '' when that cannot be told: offline, or sign-in lapsed.
   /api/listen answers 404 or 503 on a hub without Listen, and /api/status then says. */
async function reader() {
  try {
    let a = await ask('/api/listen');
    if (a.body && a.body.reader) return String(a.body.reader);
    if (a.status !== 404 && a.status !== 503) return '';
    a = await ask('/api/status');
    return a.body && a.body.user && a.body.user.username ? String(a.body.user.username) : '';
  } catch (e) { return ''; }
}

function forget() {
  if (!window.indexedDB) return Promise.resolve();
  return Promise.all(SAVED_BOOKS.map((name) => new Promise((done) => {
    const gone = indexedDB.deleteDatabase(name);
    gone.onsuccess = gone.onerror = gone.onblocked = () => done();
  })));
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

/* Tell the worker who is signed in, each time the hub says. The worker answers whether that is
   another Reader than the one the device was kept for; it has then emptied what it kept, and
   what this page showed is fetched again so it is kept for the Reader who is here now. */
let line = Promise.resolve();
function named(name) {
  name = String(name || '').trim().toLowerCase();
  if (!name) return line;
  line = line.then(async () => {
    const worker = (await navigator.serviceWorker.ready).active;
    if (!worker) return;
    const said = await new Promise((done) => {
      const pipe = new MessageChannel();
      pipe.port1.onmessage = (e) => done(e.data || {});
      setTimeout(() => done({}), 5000);
      worker.postMessage({ reader: name }, [pipe.port2]);
    });
    if (said.other) { await forget(); keep().catch(() => {}); }
  }).catch(() => { /* told again the next time the hub says */ });
  return line;
}
window.hoardShell = { reader: named };

(async () => {
  const controlled = !!navigator.serviceWorker.controller;
  try { await navigator.serviceWorker.register('/assets/sw.js', { scope: '/', updateViaCache: 'none' }); } catch (e) { return; }
  await named(await reader());
  if (!controlled) keep().catch(() => {});
})();
})();
