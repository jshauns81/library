/* Book Hoard: Save for offline. Hand-written, no build step.
   A Saved audiobook is its stream, fetched from the hub in pieces and kept in
   Cache Storage, where the service worker (sw-saved.js) finds it and answers
   byte ranges from it. What is kept, and how far a save has come, is recorded
   in IndexedDB so a save picks up where it stopped. A Saved Book is kept under
   the name of the Reader it was Saved for, and is nobody else's to play. */
(() => {
'use strict';
const CACHE = 'saved-audio-v1', DB = 'hoard.saved', STORE = 'books';
const PIECE = 4 * 1024 * 1024;
// room asked for beyond the Book itself, so a save never fills the device to the last byte
const SPARE = 8 * 1024 * 1024;
const supported = 'caches' in window && 'indexedDB' in window && 'serviceWorker' in navigator;
const REC = {}, LIVE = {};
// who is signed in, once the hub has said; nothing is saved, and no save goes on, before that
let reader = '';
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
/* Write a record only over itself, in one transaction, so a Book that was removed or begun
   again in another tab is never written back. Answers what the device held: this save's
   record, another's, or none. */
const keepOn = (rec, next = rec) => store('readwrite', s => {
  const q = s.get(rec.item);
  q.onsuccess = () => { if (q.result && q.result.id === rec.id) s.put(next); };
  return q;
}).catch(() => rec /* the save goes on; only its place is lost */);

async function wipe(item) {
  const cache = await caches.open(CACHE);
  // the marker goes first, so the service worker stops answering before a piece is missing
  await cache.delete(base(item) + 'meta');
  const keys = await cache.keys();
  await Promise.all(keys.filter(k => new URL(k.url).pathname.startsWith(base(item))).map(k => cache.delete(k)));
}

const fresh = m => ({
  item: m.item, id: Date.now().toString(36) + Math.random().toString(36).slice(2), reader, etag: m.stream.etag, size: m.stream.size, type: m.stream.type || 'audio/mpeg', url: m.stream.url,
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

/* What the cache really holds, set against what is recorded. A browser may clear pieces away,
   and another tab may have removed them: a Book is Saved only while its marker and every piece
   are there, and a save goes on from the first piece that is not. */
async function audit(only) {
  const cache = await caches.open(CACHE), have = new Set((await cache.keys()).map(k => new URL(k.url).pathname));
  for (const rec of only ? [only] : Object.values(REC)) {
    if (LIVE[rec.item] || REC[rec.item] !== rec) continue;
    let n = 0; while (n < rec.count && have.has(base(rec.item) + rec.etag + '/' + n)) n++;
    if (rec.complete) {
      if (n === rec.count && have.has(base(rec.item) + 'meta')) continue;
      await cache.delete(base(rec.item) + 'meta');
      rec.complete = false; rec.why = 'lost';
    } else if (n === rec.done) continue;
    rec.done = n;
    await keepOn(rec); tell(rec.item);
  }
}
/* before a Saved Book is played: is all of it still here? */
async function check(item) {
  await ready;
  const rec = REC[item]; if (!rec || !rec.complete) return false;
  try { await audit(rec); } catch (e) { /* the cache cannot be read: playing will say so */ }
  return REC[item] === rec && rec.complete;
}

/* fetch what is still missing, one piece at a time */
async function run(item) {
  if (LIVE[item]) return;
  let rec = REC[item]; if (!rec || rec.complete) return;
  const stop = new AbortController(); LIVE[item] = stop;
  // Stop and Remove may come while anything below waits, so this is asked again after every wait:
  // is the save still this one, and still going?
  const mine = () => !stop.signal.aborted && REC[item] === rec;
  const stood = kept => !!kept && kept.id === rec.id;
  const halt = why => { if (!mine()) return; rec.why = why; return keepOn(rec); };
  rec.why = ''; tell(item);
  try {
    const cache = await caches.open(CACHE);
    // The record on the device is not this save's: another tab removed the Book or began it
    // again. Nothing more is written here, and what was just written is taken back.
    const yielded = async (kept, key) => {
      if (REC[item] === rec) { if (kept) REC[item] = kept; else delete REC[item]; }
      if (key && (!kept || kept.etag !== rec.etag || key.endsWith('/meta'))) await cache.delete(key);
    };
    let changed = false, waited = 0;
    let kept = await keepOn(rec);
    if (!mine()) return;
    if (!stood(kept)) return void await yielded(kept);
    while (rec.done < rec.count) {
      // nothing runs in the background: a save waits while the app is hidden or offline
      if (document.hidden || navigator.onLine === false) { await halt('wait'); return; }
      const n = rec.done, a = n * rec.piece, b = Math.min(rec.size, a + rec.piece) - 1, key = base(item) + rec.etag + '/' + n;
      const r = await fetch(rec.url, { headers: { Range: 'bytes=' + a + '-' + b }, redirect: 'manual', cache: 'no-store', signal: stop.signal });
      if (!mine()) return;
      if (r.type === 'opaqueredirect' || r.status === 401 || r.status === 403) { await halt('signin'); return; }
      // the hub is still joining the Book (503), or this Reader has too many streams open (429): the piece is asked for again
      if ((r.status === 503 || r.status === 429) && waited < 90) {
        waited++;
        await wait(r.status === 429 ? Math.min(30, Math.max(1, +r.headers.get('Retry-After') || 5)) * 1000 : 2000);
        if (!mine()) return;
        continue;
      }
      if (r.status === 409 && !changed) {
        // the files behind the Book changed: start over from what the hub holds now
        changed = true;
        const again = await fetch('/api/listen/' + encodeURIComponent(item), { headers: { Accept: 'application/json' }, redirect: 'manual', cache: 'no-store', signal: stop.signal });
        const m = again.ok ? await again.json() : null;
        if (!mine()) return;
        if (!m || !m.stream || m.stream.state !== 'ready') { await halt('error'); return; }
        await wipe(item);
        if (!mine()) return;
        const next = fresh(m);
        kept = await keepOn(rec, next);
        if (!mine()) return;
        if (!stood(kept)) return void await yielded(kept);
        rec = REC[item] = next; tell(item);
        continue;
      }
      const whole = r.status === 200 && rec.count === 1;
      if (r.status !== 206 && !whole) { await halt('error'); return; }
      if (r.status === 206 && !(r.headers.get('Content-Range') || '').startsWith('bytes ' + a + '-' + b + '/')) { await halt('error'); return; }
      const blob = await r.blob();
      if (!mine()) return;
      if (blob.size !== b - a + 1) { await halt('error'); return; }
      try {
        // Cache Storage keeps no partial answers, so each piece is stored as a whole one of its own
        await cache.put(key, new Response(blob, { headers: { 'Content-Type': rec.type } }));
      } catch (e) { await halt(e && e.name === 'QuotaExceededError' ? 'room' : 'error'); return; }
      // stopped while the piece was written: it is not counted. Removed: it is not left behind.
      if (!mine()) { if (!REC[item] || REC[item].etag !== rec.etag) await cache.delete(key); return; }
      rec.done = n + 1; waited = 0;
      kept = await keepOn(rec);
      if (!stood(kept)) return void await yielded(kept, key);
      tell(item);
    }
    if (!mine()) return;
    const mark = base(item) + 'meta', meta = { item, reader: rec.reader, etag: rec.etag, size: rec.size, type: rec.type, piece: rec.piece, count: rec.count };
    await cache.put(mark, new Response(JSON.stringify(meta), { headers: { 'Content-Type': 'application/json' } }));
    // a marker says the Book is whole and Saved: it does not stay on a save that was stopped or removed
    if (!mine()) { await cache.delete(mark); return; }
    rec.complete = true; rec.why = ''; rec.at = Date.now();
    kept = await keepOn(rec);
    if (!stood(kept)) { rec.complete = false; await yielded(kept, mark); }
  } catch (e) {
    // a dropped connection is not a failure: the save goes on when the app is back
    await halt(e && e.name === 'QuotaExceededError' ? 'room' : 'wait');
  } finally {
    if (LIVE[item] === stop) delete LIVE[item];
    tell(item);
  }
}

/* Save a Book, or go on with a save that stopped. Answers {ok} or why not. */
async function save(m) {
  if (!supported || !reader || !m || !m.stream || m.stream.state !== 'ready' || !m.stream.size) return { ok: false, why: 'error' };
  await ready;
  const item = m.item;
  let rec = REC[item];
  if (rec && rec.complete) return { ok: true };
  const isNew = !rec || rec.etag !== m.stream.etag;
  if (isNew) { if (rec) { stopLive(item); await wipe(item); } rec = fresh(m); }
  // a save that goes on starts from what is really here, whatever was recorded
  else { try { await audit(rec); } catch (e) { /* the pieces are fetched as recorded */ } }
  // ask the browser not to clear this site's storage when space runs low
  try { if (navigator.storage && navigator.storage.persist) await navigator.storage.persist(); } catch (e) { /* asked, not required */ }
  const short = await room(rec);
  if (short) {
    if (!isNew) { rec.why = 'room'; await keepOn(rec); tell(item); }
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
  await keepOn(rec); tell(item);
}
async function remove(item) {
  stopLive(item); delete REC[item];
  // the record goes first: a save still running, here or in another tab, finds it gone and writes no more
  try { await store('readwrite', s => s.delete(item)); } catch (e) { /* nothing recorded */ }
  try { await wipe(item); } catch (e) { /* nothing left to free */ }
  tell(item);
}
/* saves that stopped by themselves go on; one the Reader stopped, or that ran out of room, waits to be asked */
function resume(all) {
  if (!reader) return;
  Object.values(REC).forEach(rec => {
    if (rec.complete || LIVE[rec.item]) return;
    if (rec.why === '' || rec.why === 'wait' || (all && (rec.why === 'signin' || rec.why === 'error'))) run(rec.item);
  });
}
/* The hub has said who is signed in. Nothing Saved for another Reader stays on this device,
   whatever else the device remembers, and this Reader's saves go on. */
async function as(name) {
  name = String(name || '').trim().toLowerCase();
  if (!supported || !name) return;
  await ready;
  const first = reader !== name; reader = name;
  await Promise.all(Object.values(REC).filter(rec => rec.reader !== name).map(rec => remove(rec.item)));
  if (first) resume(true);
}

const ready = !supported ? Promise.resolve() : (async () => {
  // the cache is read before the records, so a piece seen here has its record below
  const cache = await caches.open(CACHE), keys = await cache.keys();
  const all = await store('readonly', s => s.getAll());
  (all || []).forEach(rec => { REC[rec.item] = rec; });
  // pieces no record speaks for, left by a Remove that was cut short
  await Promise.all(keys.filter(k => { const m = /^\/_saved\/([^/]+)\//.exec(new URL(k.url).pathname); return m && !REC[m[1]]; }).map(k => cache.delete(k)));
  await audit();
})().catch(() => { /* private browsing: nothing can be Saved, and nothing is */ });
if (supported) {
  addEventListener('online', () => resume(false));
  document.addEventListener('visibilitychange', () => { if (!document.hidden) resume(false); });
}

window.hoardSaved = {
  supported, ready, as, check, save, stop, remove,
  // what is kept of a Book: undefined, or its record with `saving` and `bytes` filled in
  peek(item) { const rec = REC[item]; return rec && Object.assign({}, rec, { saving: !!LIVE[item], bytes: got(rec) }); }
};
})();
