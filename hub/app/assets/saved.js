/* Book Hoard: Save for offline. Hand-written, no build step.
   A Saved audiobook is its stream, fetched from the hub in pieces and kept in
   Cache Storage, where the service worker (sw-saved.js) finds it and answers
   byte ranges from it. What is kept, and how far a save has come, is recorded
   in IndexedDB so a save picks up where it stopped. */
(() => {
'use strict';
const CACHE = 'saved-audio-v1', DB = 'hoard.saved', STORE = 'books';
const PIECE = 4 * 1024 * 1024;
// room asked for beyond the Book itself, so a save never fills the device to the last byte
const SPARE = 8 * 1024 * 1024;
const supported = 'caches' in window && 'indexedDB' in window && 'serviceWorker' in navigator;
const REC = {}, LIVE = {};
const base = item => '/_saved/' + item + '/';
const tell = item => document.dispatchEvent(new CustomEvent('hoard:saved', { detail: { item } }));
const wait = ms => new Promise(ok => setTimeout(ok, ms));

function store(mode, work) {
  return new Promise((ok, no) => {
    const open = indexedDB.open(DB, 1);
    open.onupgradeneeded = () => open.result.createObjectStore(STORE, { keyPath: 'item' });
    open.onerror = () => no(open.error);
    open.onsuccess = () => {
      const db = open.result, tx = db.transaction(STORE, mode), q = work(tx.objectStore(STORE));
      tx.oncomplete = () => { db.close(); ok(q && q.result); };
      tx.onerror = tx.onabort = () => { db.close(); no(tx.error); };
    };
  });
}
const keep = rec => store('readwrite', s => s.put(rec)).catch(() => { /* the save goes on; only its place is lost */ });

async function wipe(item) {
  const cache = await caches.open(CACHE);
  // the marker goes first, so the service worker stops answering before a piece is missing
  await cache.delete(base(item) + 'meta');
  const keys = await cache.keys();
  await Promise.all(keys.filter(k => new URL(k.url).pathname.startsWith(base(item))).map(k => cache.delete(k)));
}

const fresh = m => ({
  item: m.item, etag: m.stream.etag, size: m.stream.size, type: m.stream.type || 'audio/mpeg', url: m.stream.url,
  piece: PIECE, count: Math.max(1, Math.ceil(m.stream.size / PIECE)), done: 0, complete: false, why: '', manifest: m, at: Date.now()
});
const got = rec => Math.min(rec.size, rec.done * rec.piece);

async function room(rec) {
  if (!navigator.storage || !navigator.storage.estimate) return null;
  try {
    const e = await navigator.storage.estimate(), free = Math.max(0, (e.quota || 0) - (e.usage || 0)), need = rec.size - got(rec);
    return free < need + SPARE ? { need, free } : null;
  } catch (e) { return null; }
}

/* fetch what is still missing, one piece at a time */
async function run(item) {
  if (LIVE[item]) return;
  let rec = REC[item]; if (!rec || rec.complete) return;
  const stop = new AbortController(); LIVE[item] = stop;
  const halt = why => { rec.why = why; return keep(rec); };
  rec.why = ''; tell(item);
  try {
    const cache = await caches.open(CACHE);
    let changed = false, waited = 0;
    while (rec.done < rec.count) {
      if (stop.signal.aborted) return;
      // nothing runs in the background: a save waits while the app is hidden or offline
      if (document.hidden || navigator.onLine === false) { await halt('wait'); return; }
      const n = rec.done, a = n * rec.piece, b = Math.min(rec.size, a + rec.piece) - 1;
      const r = await fetch(rec.url, { headers: { Range: 'bytes=' + a + '-' + b }, redirect: 'manual', cache: 'no-store', signal: stop.signal });
      if (r.type === 'opaqueredirect' || r.status === 401 || r.status === 403) { await halt('signin'); return; }
      if (r.status === 503 && waited < 90) { waited++; await wait(2000); continue; }
      if (r.status === 409 && !changed) {
        // the files behind the Book changed: start over from what the hub holds now
        changed = true;
        const again = await fetch('/api/listen/' + encodeURIComponent(item), { headers: { Accept: 'application/json' }, redirect: 'manual', cache: 'no-store', signal: stop.signal });
        const m = again.ok ? await again.json() : null;
        if (!m || !m.stream || m.stream.state !== 'ready') { await halt('error'); return; }
        await wipe(item);
        rec = REC[item] = fresh(m); await keep(rec); tell(item);
        continue;
      }
      const whole = r.status === 200 && rec.count === 1;
      if (r.status !== 206 && !whole) { await halt('error'); return; }
      if (r.status === 206 && !(r.headers.get('Content-Range') || '').startsWith('bytes ' + a + '-' + b + '/')) { await halt('error'); return; }
      const blob = await r.blob();
      if (blob.size !== b - a + 1) { await halt('error'); return; }
      if (stop.signal.aborted) return;
      try {
        // Cache Storage keeps no partial answers, so each piece is stored as a whole one of its own
        await cache.put(base(item) + rec.etag + '/' + n, new Response(blob, { headers: { 'Content-Type': rec.type } }));
      } catch (e) { await halt(e && e.name === 'QuotaExceededError' ? 'room' : 'error'); return; }
      rec.done = n + 1; waited = 0;
      await keep(rec); tell(item);
    }
    const meta = { item, etag: rec.etag, size: rec.size, type: rec.type, piece: rec.piece, count: rec.count };
    await cache.put(base(item) + 'meta', new Response(JSON.stringify(meta), { headers: { 'Content-Type': 'application/json' } }));
    rec.complete = true; rec.why = ''; rec.at = Date.now();
    await keep(rec);
  } catch (e) {
    // a dropped connection is not a failure: the save goes on when the app is back
    if (!stop.signal.aborted) await halt(e && e.name === 'QuotaExceededError' ? 'room' : 'wait');
  } finally {
    if (LIVE[item] === stop) delete LIVE[item];
    tell(item);
  }
}

/* Save a Book, or go on with a save that stopped. Answers {ok} or why not. */
async function save(m) {
  if (!supported || !m || !m.stream || m.stream.state !== 'ready' || !m.stream.size) return { ok: false, why: 'error' };
  await ready;
  const item = m.item;
  let rec = REC[item];
  if (rec && rec.complete) return { ok: true };
  const isNew = !rec || rec.etag !== m.stream.etag;
  if (isNew) { if (rec) { stopLive(item); await wipe(item); } rec = fresh(m); }
  // ask the browser not to clear this site's storage when space runs low
  try { if (navigator.storage && navigator.storage.persist) await navigator.storage.persist(); } catch (e) { /* asked, not required */ }
  const short = await room(rec);
  if (short) {
    if (!isNew) { rec.why = 'room'; await keep(rec); tell(item); }
    else if (REC[item]) { delete REC[item]; await store('readwrite', s => s.delete(item)).catch(() => {}); tell(item); }
    return Object.assign({ ok: false, why: 'room' }, short);
  }
  rec.why = ''; REC[item] = rec;
  await keep(rec);
  run(item);
  return { ok: true };
}
function stopLive(item) { if (LIVE[item]) { LIVE[item].abort(); delete LIVE[item]; } }
async function stop(item) {
  const rec = REC[item]; if (!rec || rec.complete) return;
  stopLive(item); rec.why = 'held';
  await keep(rec); tell(item);
}
async function remove(item) {
  stopLive(item); delete REC[item];
  try { await wipe(item); await store('readwrite', s => s.delete(item)); } catch (e) { /* nothing left to free */ }
  tell(item);
}
/* another Reader signed in on this device: nothing Saved for the last one stays */
async function clearAll() {
  Object.keys(LIVE).forEach(stopLive);
  const items = Object.keys(REC); items.forEach(i => delete REC[i]);
  try { await caches.delete(CACHE); await store('readwrite', s => s.clear()); } catch (e) { /* nothing left to free */ }
  items.forEach(tell);
}
/* saves that stopped by themselves go on; one the Reader stopped, or that ran out of room, waits to be asked */
function resume(all) {
  Object.values(REC).forEach(rec => {
    if (rec.complete || LIVE[rec.item]) return;
    if (rec.why === '' || rec.why === 'wait' || (all && (rec.why === 'signin' || rec.why === 'error'))) run(rec.item);
  });
}

const ready = !supported ? Promise.resolve() : store('readonly', s => s.getAll()).then(all => {
  (all || []).forEach(rec => { REC[rec.item] = rec; });
  resume(true);
}).catch(() => { /* private browsing: nothing can be Saved, and nothing is */ });
if (supported) {
  addEventListener('online', () => resume(false));
  document.addEventListener('visibilitychange', () => { if (!document.hidden) resume(false); });
}

window.hoardSaved = {
  supported, ready, save, stop, remove, clearAll,
  // what is kept of a Book: undefined, or its record with `saving` and `bytes` filled in
  peek(item) { const rec = REC[item]; return rec && Object.assign({}, rec, { saving: !!LIVE[item], bytes: got(rec) }); }
};
})();
