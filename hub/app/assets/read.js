/* Book Hoard: the reader. Hand-written, no build step.
   Read on the bookcase opens here instead of leaving for Grimmory. A Book is
   read one chapter at a time. The hub rewrites each chapter and this page
   shows it in a frame that runs nothing: no script of the Book's, and none
   of the app's, is inside it. The frame is as tall as its chapter and never
   scrolls; the reader's own page does. So the Reader's place is read here,
   from this page's scroller: how far down the chapter the top of the screen
   stands. The place is written on the device first and sent to the hub when
   the chapter changes, while reading, when the app is hidden and when it
   comes back. A Saved Book is every file of it kept in Cache Storage, where
   the service worker (sw-read.js) finds it. */
(() => {
'use strict';
const R = document.getElementById('reader'), C = document.getElementById('case');
if (!R || !C) return;
const $ = (s, r = R) => r.querySelector(s), $$ = (s, r = R) => [...r.querySelectorAll(s)];
const esc = s => String(s == null ? '' : s).replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));
const BOOK = /^[0-9]{1,12}$/;
const CACHE = 'saved-read-v1', DB = 'hoard.read', STORE = 'books';
const SIZES = 5;
// the most targets laid over the links of one chapter
const LINKS = 1500;
const FACES = [['serif', 'Serif'], ['sans', 'Sans']];
const THEMES = [['auto', 'Device'], ['light', 'Light'], ['sepia', 'Sepia'], ['dark', 'Dark']];
const canSave = 'caches' in window && 'indexedDB' in window && 'serviceWorker' in navigator;

/* ───────── what the device remembers ───────── */
const mem = {
  get(k) { try { return localStorage.getItem(k); } catch (e) { return null; } },
  set(k, v) { try { localStorage.setItem(k, v); } catch (e) { /* private browsing: nothing is kept */ } }
};
// What is remembered belongs to one Reader, so it is kept under their name.
// each Book's place: h chapter, f how far through it (0 to 1), c the spot Grimmory's reader goes by,
// p how far through the Book (0 to 100), t when by this device's clock (ms), d finished,
// u not yet sent, hb when by the hub's clock, once the hub has taken it or sent it
let who = mem.get('hoard.read.reader') || '', AT = {}, SET = {};
function recall() {
  try { AT = JSON.parse(mem.get('hoard.read.at:' + who) || '{}') || {}; } catch (e) { AT = {}; }
  let s = {}; try { s = JSON.parse(mem.get('hoard.read.text:' + who) || '{}') || {}; } catch (e) { /* the usual text */ }
  SET = {
    size: Number.isInteger(s.size) && s.size >= 0 && s.size < SIZES ? s.size : 1,
    face: FACES.some(f => f[0] === s.face) ? s.face : 'serif',
    theme: THEMES.some(t => t[0] === s.theme) ? s.theme : 'auto'
  };
}
recall();
const keepAt = () => mem.set('hoard.read.at:' + who, JSON.stringify(AT));
const keepSet = () => mem.set('hoard.read.text:' + who, JSON.stringify(SET));

/* ───────── the page ───────── */
R.setAttribute('aria-label', 'Reader');
R.innerHTML = `<div class="r-top">
  <button class="r-bn" type="button" data-r="quit">Close</button>
  <div class="r-id"><b class="r-t"></b><span class="r-ch"></span></div>
  <button class="r-bn" type="button" data-r="contents" aria-haspopup="dialog" aria-expanded="false">Contents</button>
  <button class="r-bn" type="button" data-r="text" aria-haspopup="dialog" aria-expanded="false">Text</button>
</div>
<div class="r-scroll" tabindex="0" role="region" aria-label="The chapter"><div class="r-links" aria-hidden="true"></div></div>
<div class="r-note"><p class="r-say" role="status"></p><div class="r-do"></div></div>
<div class="r-else" hidden><p role="status"></p><button class="r-bn gold" type="button" data-r="there">Go there</button><button class="r-bn" type="button" data-r="stay">Stay here</button></div>
<div class="r-foot">
  <button class="r-bn" type="button" data-r="prev" aria-label="Previous chapter">Previous</button>
  <div class="r-where"><span class="r-pc"></span><span class="r-of"></span></div>
  <button class="r-bn" type="button" data-r="next" aria-label="Next chapter">Next</button>
</div>
<div class="r-veil" data-r="shut"></div>
<div class="r-sheet" data-sheet="contents" role="dialog" aria-modal="true" aria-label="Contents" hidden>
  <div class="r-head"><h2>Contents</h2><button class="r-bn" type="button" data-r="shut">Done</button></div>
  <ol class="r-toc"></ol>
</div>
<div class="r-sheet" data-sheet="text" role="dialog" aria-modal="true" aria-label="Text" hidden>
  <div class="r-head"><h2>Text</h2><button class="r-bn" type="button" data-r="shut">Done</button></div>
  <div class="r-set"><span class="r-lab" id="r-size">Size</span><span class="r-step" role="group" aria-labelledby="r-size"><button class="r-bn" type="button" data-size="-1">Smaller</button><button class="r-bn" type="button" data-size="1">Larger</button></span></div>
  <div class="r-set"><span class="r-lab" id="r-face">Typeface</span><span class="r-seg" role="group" aria-labelledby="r-face">${FACES.map(([k, w]) => `<button type="button" data-face="${k}" aria-pressed="false">${w}</button>`).join('')}</span></div>
  <div class="r-set"><span class="r-lab" id="r-theme">Page</span><span class="r-seg" role="group" aria-labelledby="r-theme">${THEMES.map(([k, w]) => `<button type="button" data-page="${k}" aria-pressed="false">${w}</button>`).join('')}</span></div>
  <div class="r-save" hidden></div>
  <p class="r-live" role="status"></p>
</div>`;
const scroller = $('.r-scroll'), over = $('.r-links');
const dark = window.matchMedia ? matchMedia('(prefers-color-scheme: dark)') : null;

/* ───────── state ───────── */
let csrf = C.dataset.csrf || '';
// whether the hub opens Books itself: ask (not yet known), on, off, away (no connection), lapsed (signed out)
let hub = 'ask', asking = null;
// whether the hub keeps a Grimmory login for this Reader: without one, Read is the link it always was
let account = false;
let M = null;                       // the manifest of the Book that is open
let S = blank();
let frame = null, tall = 0, pending = null, settle = null, expect = -1;
// the address of the page the frame last told of: a frame found somewhere else has moved by itself
let shown = '';
let queue = Promise.resolve(), timers = [], beat = 0, noted = 0, hushed = [];
// every opening, closing and turning takes the next number: a load that finds a later one has been overtaken
let turn = 0;
// bare: the frame carries no sandbox of its own (see show);
// from: where the Book stood when it was opened; touched: the Reader has scrolled or turned;
// moved: they are somewhere else than where the Book stood
function blank() { return { book: '', href: '', title: '', state: '', chapter: -1, off: false, saved: false, bare: false, again: false, retry: false, touched: false, moved: false, from: { chapter: 0, fraction: 0 }, navs: 0, pushed: false, other: null }; }

const bytes = n => n >= 1e9 ? (n / 1e9).toFixed(1) + ' GB' : n >= 1e6 ? (n / 1e6).toFixed(1) + ' MB' : Math.max(1, Math.round(n / 1e3)) + ' kB';
const spine = () => (M && Array.isArray(M.spine) ? M.spine : []);
const file = href => String(href || '').split('#')[0];
const pathOf = url => { try { return new URL(url, location.href).pathname; } catch (e) { return ''; } };
/* how far through the whole Book a place in one chapter is: a chapter counts for as much as its file is of the Book's text */
function percent(n, f) {
  const sizes = spine().map(c => Math.max(1, +c.size || 0)), total = sizes.reduce((a, b) => a + b, 0);
  if (!total || n < 0) return 0;
  return Math.round((sizes.slice(0, n).reduce((a, b) => a + b, 0) + f * sizes[n]) / total * 1000) / 10;
}

/* ───────── asking the hub ───────── */
async function ask(path) {
  try {
    const r = await fetch(path, { headers: { Accept: 'application/json' }, redirect: 'manual', cache: 'no-store' });
    // the sign-on took the request: the session has ended
    if (r.type === 'opaqueredirect' || r.status === 401) return { lapsed: true };
    let body = null; try { body = await r.json(); } catch (e) { /* not JSON: the status says enough */ }
    return { ok: r.ok, status: r.status, body };
  } catch (e) { return { away: true }; }
}
/* The hub's word that a Book is not this Reader's to open. A 404 without it is somebody else's:
   a proxy that lost its way, a hub part-way through starting. Nothing Saved is removed for that. */
const gone = r => r.status === 404 && !!r.body && r.body.error === 'gone';
/* GET /api/read says whether the hub opens Books for this Reader and renews the token */
function hello() {
  if (asking) return asking;
  asking = (async () => {
    const r = await ask('/api/read');
    if (r.away) hub = 'away';
    else if (r.lapsed) hub = 'lapsed';
    else if (!r.ok || !r.body || !r.body.enabled) hub = 'off';
    else {
      hub = 'on'; csrf = r.body.csrf || csrf; account = !!r.body.account;
      const now = String(r.body.reader || '');
      if (now && now !== who) {
        // another Reader on this device: the last one's places are not theirs, nor the Book that was open
        const other = who !== '';
        who = now; mem.set('hoard.read.reader', who); recall();
        if (other && S.book) quit(true);
      }
      // the worker and the Saved Books go by what the hub says, not by what this device remembers
      if (now && window.hoardShell) window.hoardShell.reader(now);
      if (now) await savedAs(now);
    }
    asking = null;
    return hub;
  })();
  return asking;
}

/* ───────── Saved Books ───────── */
const REC = {};
let saving = null, refused = '';
function store(mode, work) {
  return new Promise((ok, no) => {
    const open = indexedDB.open(DB, 1);
    open.onupgradeneeded = () => open.result.createObjectStore(STORE, { keyPath: 'book' });
    open.onerror = () => no(open.error);
    open.onsuccess = () => {
      const db = open.result, tx = db.transaction(STORE, mode), q = work(tx.objectStore(STORE));
      tx.oncomplete = () => { db.close(); ok(q && q.result); };
      tx.onerror = tx.onabort = () => { db.close(); no(tx.error); };
    };
  });
}
const marker = book => '/_read/' + book;
/* One Book is saved or removed by one tab at a time: the browser's own lock is held for it, which
   every tab of this site shares. A browser without locks takes the turns within this page only,
   and there save() counts on its last look at the cache, made after the marker is written. */
const turns = {};
function alone(book, work) {
  if (navigator.locks && navigator.locks.request) return navigator.locks.request('hoard.read.saved:' + book, () => work());
  const mine = (turns[book] || Promise.resolve()).then(() => work());
  turns[book] = mine.catch(() => { /* the next turn is taken all the same */ });
  return mine;
}
/* Another tab is told when a Book is Saved or removed here, and looks at what the device holds. */
const CHANGED = 'hoard.read.changed';
const tell = book => mem.set(CHANGED, book + ' ' + Date.now());
async function recheck(book) {
  try {
    const rec = await (await caches.open(CACHE)).match(marker(book)) ? await store('readonly', s => s.get(book)) : null;
    if (rec && rec.reader === who) REC[book] = rec; else delete REC[book];
  } catch (e) { return; }
  markSaved();
  if (S.book === book && !(saving && saving.book === book)) drawSave();
}
addEventListener('storage', e => {
  const book = e.key === CHANGED && e.newValue ? e.newValue.split(' ')[0] : '';
  if (canSave && BOOK.test(book)) recheck(book);
});
/* Is every one of these files in the cache? Asked of the cache itself, not of what was put there. */
async function whole(cache, urls) {
  const key = u => { const at = new URL(u, location.href); return at.pathname + at.search; };
  const have = new Set((await cache.keys()).map(k => key(k.url)));
  return urls.every(u => have.has(key(u)));
}
async function wipe(book) {
  const cache = await caches.open(CACHE);
  // the marker goes first, so the service worker stops answering before a file is missing
  await cache.delete(marker(book));
  const dir = '/api/read/' + book + '/file/';
  await Promise.all((await cache.keys()).filter(k => new URL(k.url).pathname.startsWith(dir)).map(k => cache.delete(k)));
}
/* What is recorded, set against what the cache really holds: a browser may clear a Book away. */
const ready = !canSave ? Promise.resolve() : (async () => {
  const cache = await caches.open(CACHE);
  const all = await store('readonly', s => s.getAll());
  for (const rec of all || []) {
    if (await cache.match(marker(rec.book))) REC[rec.book] = rec;
    else await store('readwrite', s => s.delete(rec.book)).catch(() => {});
  }
})().catch(() => { /* private browsing: nothing can be Saved, and nothing is */ });
async function unsave(book) {
  delete REC[book];
  try {
    // after a save of the same Book that is under way, in this tab or another, never in the middle of it
    await alone(book, async () => {
      delete REC[book];
      try { await store('readwrite', s => s.delete(book)); } catch (e) { /* nothing recorded */ }
      try { await wipe(book); } catch (e) { /* nothing left to free */ }
    });
  } catch (e) { /* the turn could not be taken: nothing was removed */ }
  tell(book); markSaved();
}
/* The hub has said who is signed in: nothing Saved for another Reader stays on this device. */
async function savedAs(name) {
  if (!canSave) return;
  await ready;
  await Promise.all(Object.values(REC).filter(rec => rec.reader !== name).map(rec => unsave(rec.book)));
  markSaved();
}
/* Every file of the Book is fetched from the hub and kept as the hub answered it, with the
   policy it came with. The marker is written last, and only when the cache is seen to hold every
   file that was fetched: a Book is Saved only when all of it is here. */
async function save() {
  if (!canSave || !M || !who || saving) return;
  const m = M, book = S.book, list = spine().map(c => [c.url, true]).concat((m.files || []).map(c => [c.url, false]));
  saving = { book, n: 0, of: list.length }; refused = ''; drawSave();
  let failed = '';
  const why = e => e && e.message === 'signin' ? 'Sign in again to save this Book.'
    : e && e.message === 'changed' ? 'This Book has changed. Close it and open it again to save it.'
      : e && e.name === 'QuotaExceededError' ? 'Not enough room on this device.'
        : navigator.onLine === false ? 'Saving needs a connection.' : 'Couldn’t save this Book.';
  try {
    // ask the browser not to clear this site's storage when space runs low
    try { if (navigator.storage && navigator.storage.persist) await navigator.storage.persist(); } catch (e) { /* asked, not required */ }
    await alone(book, async () => {
      try {
        await wipe(book);
        const cache = await caches.open(CACHE), kept = [];
        let size = 0, style = '';
        for (const [url, must] of list) {
          const r = await fetch(url, { redirect: 'manual' });
          if (r.type === 'opaqueredirect' || r.status === 401) throw new Error('signin');
          if (r.status === 409) throw new Error('changed');
          // a chapter must be here; a picture the hub cannot pass on is left out, as it is when reading
          if (!r.ok && must) throw new Error('error');
          if (r.ok) {
            const copy = r.clone(), blob = await r.blob();
            size += blob.size;
            if (must && !style) { const at = /\/assets\/read-page\.css\?v=[A-Za-z0-9_-]+/.exec(await blob.text()); if (at) style = at[0]; }
            await cache.put(url, copy);
            kept.push(url);
          }
          saving.n++; drawSave();
        }
        // the stylesheet every chapter links: fetched through the worker, which keeps it with the app's own files
        if (style) { try { await fetch(style); } catch (e) { /* kept already, or the chapters open plain */ } }
        // something else may have cleared files away meanwhile: no marker goes on a copy with a file missing
        if (!await whole(cache, kept)) throw new Error('error');
        await cache.put(marker(book), new Response(JSON.stringify({ book, reader: who, version: m.version }), { headers: { 'Content-Type': 'application/json' } }));
        const rec = { book, reader: who, version: m.version, size, at: Date.now(), manifest: Object.assign({}, m, { csrf: '', place: null }) };
        await store('readwrite', s => s.put(rec));
        // and once more with the marker written, for a browser where nothing held the other tabs back
        if (!await whole(cache, kept.concat(marker(book)))) throw new Error('error');
        REC[book] = rec;
      } catch (e) {
        failed = why(e);
        delete REC[book];
        try { await wipe(book); } catch (x) { /* nothing was kept */ }
        try { await store('readwrite', s => s.delete(book)); } catch (x) { /* nothing recorded */ }
      }
    });
  } catch (e) { failed = failed || why(e); }
  saving = null; refused = failed;
  tell(book);
  drawSave(failed || 'Saved'); markSaved();
}
/* A Read control on the bookcase says when its Book is Saved: offline, that is the Book that
   still opens. */
function markSaved() {
  document.querySelectorAll('a[data-read]').forEach(a => {
    const on = !!REC[a.dataset.read];
    if (on === a.hasAttribute('data-saved')) return;
    const name = a.getAttribute('aria-label');
    a.toggleAttribute('data-saved', on);
    if (name) a.setAttribute('aria-label', on ? name + ', Saved' : name.replace(/, Saved$/, ''));
  });
}

/* ───────── the Reader's place ───────── */
/* how far down the chapter the top of the screen stands: 0 at its head, 1 with its foot at the foot of the screen */
function where() {
  const max = scroller.scrollHeight - scroller.clientHeight;
  return max > 4 ? Math.round(Math.min(1, Math.max(0, scroller.scrollTop / max)) * 10000) / 10000 : 0;
}
const page = () => { try { return frame && frame.contentDocument && frame.contentDocument.body ? frame.contentDocument : null; } catch (e) { return null; } };
const INLINE = /^(a|abbr|b|bdi|bdo|br|cite|code|dfn|em|i|img|kbd|mark|q|rp|rt|ruby|s|samp|small|span|strong|sub|sup|u|var|wbr|svg|image)$/;
/* The spot Grimmory's own reader goes by: the chapter, then the way down through its elements
   to the block at the top of the screen. The page reads the chapter's layout; nothing runs in it. */
function spot() {
  const doc = page();
  if (!doc || S.chapter < 0 || S.off) return '';
  const y = scroller.scrollTop + 1;
  let el = doc.body, steps = '';
  for (let depth = 0; depth < 24; depth++) {
    const kids = el.children; let hit = -1;
    for (let i = 0; i < kids.length; i++) { const r = kids[i].getBoundingClientRect(); if (r.height > 0 && r.bottom > y) { hit = i; break; } }
    if (hit < 0 || INLINE.test(kids[hit].localName)) break;
    steps += '/' + 2 * (hit + 1); el = kids[hit];
  }
  return 'epubcfi(/6/' + 2 * (S.chapter + 1) + '!/4' + steps + ')';
}
/* where on the page the block a spot names stands, or null when it is not in this chapter or cannot be followed */
function spotTop(cfi) {
  const doc = page(), m = /^epubcfi\(\/6\/(\d+)(?:\[[^\]]*\])?!\/4(?:\[[^\]]*\])?((?:\/\d+(?:\[[^\]]*\])?)*)/.exec(cfi || '');
  if (!doc || !m || +m[1] !== 2 * (S.chapter + 1)) return null;
  let el = doc.body;
  for (const step of m[2].match(/\/\d+/g) || []) {
    const n = +step.slice(1);
    // an odd step is a run of text inside the element: the element is close enough
    if (n % 2) break;
    el = el.children[n / 2 - 1];
    if (!el) return null;
  }
  if (el === doc.body) return null;
  const r = el.getBoundingClientRect();
  return { top: r.top, foot: r.bottom };
}
const atEnd = f => { const max = scroller.scrollHeight - scroller.clientHeight; return S.chapter === spine().length - 1 && (max <= 4 || f >= .98); };
function remember() {
  if (S.state !== 'ready' || !M || S.off || S.chapter < 0 || !frame || frame.classList.contains('wait')) return;
  // opening a Book and closing it is not reading: nothing is written until the Reader has moved,
  // so a finished Book stays finished and a Book begun elsewhere is not set back
  if (!S.touched) return;
  const f = where(), last = AT[S.book], href = spine()[S.chapter].href;
  if (!S.moved && S.chapter === S.from.chapter && Math.abs(f - S.from.fraction) < .005) return;
  S.moved = true;
  const done = atEnd(f) ? 1 : 0;
  if (last && last.h === href && Math.abs(last.f - f) < .002 && (last.d || 0) === done) return;
  AT[S.book] = { h: href, f, c: spot(), p: percent(S.chapter, f), t: Date.now(), d: done, u: 1 };
  keepAt();
}
/* Is the place the hub holds the later one? The two clocks are never set side by side: this
   device's stamp is first put into the hub's time, by how far apart the clocks stood when the
   hub answered (skew). A place not yet sent stands unless the hub's is more than five seconds
   later; one the hub already has gives way to anything it took after. */
function hubLater(local, at, skew) {
  if (skew === null) return !(local.t > at);
  if (local.u) return at > local.t + skew + 5000;
  return !(local.hb >= at);
}
const skewOf = m => m && typeof m.now === 'number' ? m.now - Date.now() : null;
// age: how long ago the place was recorded, worked out as it is sent, so the hub can order places by its own clock
const form = rec => new URLSearchParams({ csrf, href: rec.h, fraction: String(rec.f), cfi: rec.c || '', percent: String(rec.p), age: String(Math.max(0, Math.round(Date.now() - rec.t))), finished: rec.d ? '1' : '0' });
const progressURL = book => '/api/read/' + book + '/progress';
const fromHub = p => ({ h: p.href, f: +p.fraction || 0, c: p.cfi || '', p: +p.percent || 0, t: +p.updated || 0, hb: +p.updated || 0, d: p.finished ? 1 : 0, u: 0 });
/* send one Book's place; how is '', 'keep' (the app is being hidden) or 'leave' (the page is going away) */
function push(book, how) {
  const rec = AT[book];
  if (!rec || !rec.u || hub === 'off' || !BOOK.test(book)) return;
  if (how === 'leave') {
    // a fetch that outlives the page, not sendBeacon: from a page that sends no referrer, WebKit's
    // beacon names its origin as "null", and the hub refuses a POST that does not come from itself
    try { fetch(progressURL(book), { method: 'POST', body: form(rec), redirect: 'manual', keepalive: true }).catch(() => { /* it stays unsent and goes next time */ }); } catch (e) { /* as above */ }
    return;
  }
  queue = queue.then(() => send(book, how === 'keep')).catch(() => {});
}
async function send(book, keepalive) {
  for (let go = 0; go < 2; go++) {
    const rec = AT[book];
    if (!rec || !rec.u || navigator.onLine === false) return;
    const t = rec.t;
    let r;
    try { r = await fetch(progressURL(book), { method: 'POST', body: form(rec), headers: { Accept: 'application/json' }, redirect: 'manual', keepalive }); } catch (e) { return; }
    if (r.type === 'opaqueredirect' || r.status === 401) { hub = 'lapsed'; return; }
    if (r.status === 403) {
      // a token from before the hub restarted: fetch a new one and send once more
      if (go || await hello() !== 'on') return;
      continue;
    }
    const now = AT[book];
    if (r.ok) {
      let b = null; try { b = await r.json(); } catch (e) { /* sent all the same */ }
      if (now && now.t === t) { now.u = 0; now.hb = b && +b.updated || 0; keepAt(); }
      // the Reader has read further somewhere else since: that place stands, and they are asked before the page moves
      if (b && b.applied === false && b.place && now && now.t === t) {
        AT[book] = fromHub(b.place); keepAt();
        if (S.book === book && S.state === 'ready') offer(b.place);
      }
      return;
    }
    // a Book that is gone or was never the Reader's, or a place the hub cannot read, will not be taken later either
    let code = ''; try { code = (await r.json()).error || ''; } catch (e) { /* not the hub's answer */ }
    if ((r.status === 400 || (r.status === 404 && code === 'gone') || r.status === 409 || r.status === 415) && now && now.t === t) { now.u = 0; keepAt(); }
    return;
  }
}
const flush = () => Object.keys(AT).forEach(book => push(book, ''));

/* ───────── opening a Book ───────── */
function open(book, href, title) {
  if (S.book === book && S.state === 'ready') return;
  leave(); drop();
  S = blank(); M = null; refused = ''; S.book = book; S.href = href; S.title = title || '';
  S.state = 'loading';
  R.hidden = false; document.body.classList.add('reading');
  // the bookcase behind the reader takes no taps and no keys while a Book is open
  hushed = [...document.body.children].filter(e => e !== R && !e.inert);
  hushed.forEach(e => { e.inert = true; });
  draw();
  $('[data-r="quit"]').focus({ preventScroll: true });
  load();
}
/* back to the link Read always was: the hub does not open this Book for this Reader */
function link() { const href = S.href; quit(true); if (href) location.assign(href); }
async function load() {
  const book = S.book, mine = ++turn, overtaken = () => mine !== turn;
  if (hub !== 'on') await hello();
  await ready;
  if (overtaken()) return;
  if (hub === 'off' || (hub === 'on' && !account)) return link();
  const kept = REC[book] && REC[book].reader === who ? REC[book] : null;
  const r = hub === 'on' ? await ask('/api/read/' + book) : hub === 'lapsed' ? { lapsed: true } : { away: true };
  if (overtaken()) return;
  if (r.lapsed) hub = 'lapsed';
  const m = r.ok && r.body && Array.isArray(r.body.spine) && r.body.spine.length ? r.body : null;
  if (m) {
    if (m.csrf) csrf = m.csrf;
    return start(m, false, skewOf(m));
  }
  const code = r.body && r.body.error;
  // the Book is no longer this Reader's to open: a copy Saved here goes with it
  if (gone(r)) { if (kept) await unsave(book); delete AT[book]; keepAt(); return notice('gone'); }
  if (r.status === 503 && code === 'off') { hub = 'off'; return link(); }
  if (r.status === 409 && code === 'no_account') { account = false; return link(); }
  // not an EPUB: Grimmory's own reader opens it
  if (r.status === 415) return S.href ? link() : notice('none');
  // no answer from the hub: a Saved copy opens as it was Saved, at the place this device remembers
  if (kept && (r.away || r.lapsed || r.ok || r.status >= 500 || r.status === 404)) return start(kept.manifest, true, null);
  // an answer that is no manifest, with nothing wrong said: the sign-on's own page, shown where a session has ended
  if (r.lapsed || r.ok) { hub = 'lapsed'; return notice('signin'); }
  if (r.away) return notice('offline');
  notice('service');
}
function start(m, saved, skew) {
  M = m; S.state = 'ready'; S.saved = S.bare = saved; S.title = m.title || S.title;
  const local = AT[S.book], held = m.place || null, at = held ? +held.updated || 0 : 0;
  // the later of the two places wins: this device's, or the one the hub holds
  let p = local && (!held || !hubLater(local, at, skew)) ? local : null;
  if (!p && held) { p = AT[S.book] = fromHub(held); keepAt(); }
  let n = p ? spine().findIndex(c => c.href === file(p.h)) : 0, then = { fraction: p ? p.f : 0, cfi: p ? p.c : '' };
  // a Book that was read to the end starts again from the beginning
  if (n < 0 || (p && p.d)) { n = 0; then = { fraction: 0 }; }
  S.from = { chapter: n, fraction: then.fraction };
  // Back closes the Book: a step is put in the browser's history for it to undo, unless one is still there from the last Book
  if (!S.pushed) { try { if (!(history.state && history.state.hoardRead)) history.pushState({ hoardRead: 1 }, ''); S.pushed = true; } catch (e) { /* Back leaves the app, as before */ } }
  clearInterval(beat);
  beat = setInterval(() => { if (S.state === 'ready' && !document.hidden) { remember(); push(S.book, ''); } }, 30000);
  draw(); drawSets(); drawSave();
  go(n, then, true);
}
function notice(kind) {
  if (S.state === 'ready') remember();
  S.state = kind;
  $('.r-else').hidden = true; S.other = null;
  drop(); shut(); draw();
}
/* the chapter is taken off the screen */
function drop() {
  timers.forEach(clearTimeout); timers = [];
  if (frame) {
    // A link to a place in the same chapter moves the frame without a word, and leaves the browser a
    // step back to where it was. Such steps are counted, because Back then has more to undo than this page's own.
    if (shown) { try { if (frame.contentWindow.location.href !== shown) S.navs++; } catch (e) { S.navs++; } }
    frame.remove(); frame = null;
  }
  shown = ''; over.textContent = '';
  pending = settle = null; tall = 0; expect = -1;
}
/* the Book that was open is put down: its place is kept and sent */
function leave() {
  if (S.state === 'ready') { remember(); push(S.book, ''); }
}
/* silent: the Book is put down and its place neither kept nor sent */
function quit(silent) {
  if (!silent) leave();
  shut(); drop();
  const navs = S.navs;
  clearInterval(beat);
  turn++;
  const pushed = S.pushed;
  S = blank(); M = null;
  R.hidden = true; document.body.classList.remove('reading');
  hushed.forEach(e => { e.inert = false; }); hushed = [];
  $('.r-else').hidden = true;
  // The step into the reader is taken back out of the history. Where the frame added steps of its own,
  // Back would undo one of those instead, so the step is left: the next Book uses it, and one Back does nothing.
  if (pushed && !navs && history.state && history.state.hoardRead) { try { history.back(); } catch (e) { /* it stays */ } }
}

/* ───────── a chapter ───────── */
/* Is the chapter there to be shown? Asked before the frame is, because a frame cannot say why it stayed empty. */
async function fetched(url) {
  let r;
  try { r = await fetch(url, { redirect: 'manual' }); } catch (e) { return 'away'; }
  if (r.type === 'opaqueredirect' || r.status === 401) return 'lapsed';
  if (r.status === 409) return 'changed';
  if (r.status === 404) return 'gone';
  if (!r.ok) return 'service';
  // every chapter the hub serves comes with its own policy; a page without one is somebody else's, and is not framed
  if (!/\bsandbox\b/.test(r.headers.get('Content-Security-Policy') || '')) return 'what';
  // read to the end, so the frame is answered from what the browser now holds
  try { await r.arrayBuffer(); } catch (e) { return 'away'; }
  return '';
}
/* A link in the Book that leads to another of its pages is followed by this page, not by the
   frame: the chapter is asked for first, as every chapter is, and the frame is made anew. Nothing
   can listen inside a chapter, so the tap is taken just above it: a target of this page's own lies
   over each such link, where the chapter's layout says the link is. Everything else in a chapter,
   its words to select and its links to places in the same chapter, is left to the browser. */
function links() {
  const doc = page();
  over.textContent = '';
  if (!doc) return;
  const made = document.createDocumentFragment();
  let n = 0, looked = 0;
  for (const a of doc.links) {
    // A chapter can hold more links than a page can carry targets for, and one written to do harm
    // holds nothing else. Past the limit a link is left to the frame, which follows it by itself.
    if (n >= LINKS || ++looked > 20 * LINKS) break;
    const to = a.getAttribute('href') || '';
    if (!to || to.startsWith('#')) continue;
    for (const r of a.getClientRects()) {
      if (n >= LINKS) break;
      n++;
      const t = document.createElement('i');
      t.className = 'r-link'; t.dataset.to = to;
      t.style.left = r.left + 'px'; t.style.top = r.top + 'px'; t.style.width = r.width + 'px'; t.style.height = r.height + 'px';
      made.appendChild(t);
    }
  }
  over.appendChild(made);
}
async function follow(to) {
  let u; try { u = new URL(to, location.href); } catch (e) { return; }
  if (S.state !== 'ready' || u.origin !== location.origin || !u.pathname.startsWith('/api/read/' + S.book + '/file/')) return;
  let hash = ''; try { hash = decodeURIComponent(u.hash.slice(1)); } catch (e) { /* the head of the page */ }
  const n = spine().findIndex(c => pathOf(c.url) === u.pathname);
  if (n >= 0) return go(n, { hash });
  // a page of the Book that is not in its reading order: notes at the back, a list of plates
  remember(); S.touched = true;
  const mine = ++turn, url = u.pathname + u.search;
  if (frame) frame.classList.add('wait');
  const bad = await fetched(url);
  if (mine !== turn) return;
  if (bad) return trouble(bad === 'gone' ? 'missing' : bad);
  show(url + (hash ? '#' + encodeURIComponent(hash) : ''), { hash });
}
/* then: where to stand in the chapter (fraction and cfi, or hash). quiet: the Reader did not ask for this turn. */
async function go(n, then, quiet) {
  if (!M || n < 0 || n >= spine().length) return;
  if (!quiet) { remember(); S.touched = true; }
  const mine = ++turn;
  if (frame) frame.classList.add('wait');
  const url = spine()[n].url, bad = await fetched(url);
  if (mine !== turn) return;
  if (bad) return trouble(bad);
  S.chapter = n; S.off = false;
  show(url + (then && then.hash ? '#' + encodeURIComponent(then.hash) : ''), then || { fraction: 0 });
  draw();
}
/* Nothing runs in a chapter. Two things see to that, and either is enough: the policy the hub
   sends with every chapter (sandbox, no scripts), which fetched() has just seen on this one, and
   the sandbox on the frame itself. A chapter keeps the hub's origin so the service worker answers
   for a Saved Book, the sign-on admits its pictures, and this page can read its layout.

   The frame's own sandbox is left off in one case. WebKit does not let a service worker answer
   for a frame whose scripts the frame itself forbids, so there a Saved Book would never open
   without a connection. A Book opened from its Saved copy, and a chapter that did not arrive in
   a sandboxed frame though it was there to fetch, are shown in a bare frame, and the chapter's
   own policy, kept with the Saved copy, is what holds it. */
function show(url, then) {
  drop();
  pending = then;
  const f = document.createElement('iframe');
  f.className = 'r-frame wait';
  if (!S.bare) f.setAttribute('sandbox', 'allow-same-origin');
  f.setAttribute('referrerpolicy', 'no-referrer');
  f.title = S.title || 'The Book';
  f.addEventListener('load', () => { if (f === frame) loaded(); });
  f.src = url;
  frame = f; scroller.appendChild(f);
  // A frame that stays empty says nothing. The chapter was fetched a moment ago, so it should be
  // here at once: after four seconds it is tried bare, and if that stays empty the hub is asked why.
  timers.push(setTimeout(() => {
    if (f !== frame || !f.classList.contains('wait')) return;
    if (S.bare) return trouble('');
    S.bare = true; show(url, then);
  }, S.bare ? 15000 : 4000));
}
/* The frame has a page in it: the chapter that was asked for, or one a link in the Book led to. */
function loaded() {
  let doc = null, path = '', hash = '';
  try { doc = frame.contentDocument; path = frame.contentWindow.location.pathname; hash = frame.contentWindow.location.hash; } catch (e) { /* not the hub's page */ }
  if (doc && path === 'blank') return;
  const dir = '/api/read/' + S.book + '/file/';
  // a chapter the hub served links the reader's own stylesheet: anything else in the frame is not a chapter
  if (!doc || !doc.body || doc.contentType !== 'text/html' || !path.startsWith(dir) || !doc.querySelector('link[href^="/assets/read-page.css"]')) return trouble('');
  const then = pending; pending = null;
  const n = spine().findIndex(c => pathOf(c.url) === path);
  if (!then) {
    // the frame itself followed a link, as it does for a key pressed on one: the Reader has moved,
    // and the browser has a step back to where they were
    S.touched = true; S.navs++;
  }
  S.off = n < 0;
  if (n >= 0) S.chapter = n;
  S.again = S.retry = false;
  try { shown = frame.contentWindow.location.href; } catch (e) { shown = ''; }
  dress(doc); tall = 0; fit();
  let named = '';
  try { named = decodeURIComponent(hash.slice(1)); } catch (e) { /* no such place: the head of the chapter */ }
  settle = then && then.hash == null ? then : { hash: then ? then.hash : named };
  stand(settle); links();
  frame.classList.remove('wait');
  // pictures arrive and the page grows: it is measured again, and the place kept, until the Reader scrolls
  timers.forEach(clearTimeout);
  timers = [60, 200, 500, 1000, 2000, 4000, 8000].map(ms => setTimeout(() => { if (fit() && settle) stand(settle); links(); }, ms));
  draw();
  // a turn the Reader made is a place to keep, and to send
  if (S.touched) { note(); push(S.book, ''); }
  if (!R.classList.contains('sheet')) scroller.focus({ preventScroll: true });
}
/* the Reader's typeface, size and colours are set on the chapter from outside it */
function theme() {
  if (SET.theme !== 'auto') return SET.theme;
  const set = document.documentElement.dataset.theme;
  return set === 'dark' || set === 'light' ? set : dark && dark.matches ? 'dark' : 'light';
}
function dress(doc) {
  if (SET.theme === 'auto') R.removeAttribute('data-theme'); else R.dataset.theme = SET.theme;
  if (doc) doc.documentElement.className = 'r-' + theme() + ' r-' + SET.face + ' r-s' + SET.size;
}
/* the frame is made as tall as its chapter, so it never scrolls by itself; says whether that changed */
function fit() {
  const doc = page(); if (!doc) return false;
  const h = Math.max(1, Math.ceil(doc.body.getBoundingClientRect().height));
  if (h === tall) return false;
  tall = h; frame.style.height = h + 'px';
  expect = scroller.scrollTop;
  return true;
}
function scrollTo(top) { scroller.scrollTop = Math.max(0, Math.round(top)); expect = scroller.scrollTop; }
function stand(t) {
  const doc = page(); if (!doc) return;
  const max = Math.max(0, scroller.scrollHeight - scroller.clientHeight);
  if (t.hash != null) {
    let el = null;
    if (t.hash) { el = doc.getElementById(t.hash); if (!el) { try { el = doc.querySelector('a[name="' + t.hash.replace(/["\\]/g, '') + '"]'); } catch (e) { /* no such place */ } } }
    return scrollTo(el ? el.getBoundingClientRect().top : 0);
  }
  const byFraction = (t.fraction || 0) * max, block = t.cfi ? spotTop(t.cfi) : null;
  // On the screen it was written from, the fraction is exact and falls inside the block the spot
  // names: the Reader is put back where they were. On another screen the lines break elsewhere,
  // and the head of that block is the better place. A spot far from the fraction is not believed:
  // the chapter the hub serves is not always laid out as the reader that wrote the spot saw it.
  if (!block || (byFraction >= block.top - 2 && byFraction <= block.foot)) return scrollTo(byFraction);
  scrollTo(!(t.fraction > 0) || Math.abs(block.top - byFraction) <= .2 * Math.max(max, 1) ? block.top : byFraction);
}
/* something went wrong showing a chapter; why says what, or is empty when the hub has to be asked */
async function trouble(why) {
  const mine = turn, book = S.book;
  remember();
  if (!why || why === 'what') {
    const r = await ask('/api/read/' + book);
    if (mine !== turn || S.book !== book) return;
    why = r.lapsed ? 'lapsed' : r.away ? 'away' : gone(r) ? 'gone' : !r.ok ? 'service' : !(r.body && r.body.version) ? 'lapsed' : M && r.body.version !== M.version ? 'changed' : 'missing';
  }
  if (why === 'lapsed') { hub = 'lapsed'; return notice('signin'); }
  if (why === 'away') return notice('offline');
  if (why === 'gone') {
    // one chapter is missing, or the whole Book is gone: the hub says which
    const r = await ask('/api/read/' + book);
    if (mine !== turn || S.book !== book) return;
    if (gone(r)) { if (REC[book]) await unsave(book); delete AT[book]; keepAt(); return notice('gone'); }
    why = r.ok ? 'changed' : r.lapsed ? 'lapsed' : r.away ? 'away' : 'service';
    if (why === 'lapsed') { hub = 'lapsed'; return notice('signin'); }
    if (why === 'away') return notice('offline');
  }
  // the Book's files changed under it: it is opened once more, at the place this device remembers
  if (why === 'changed' && !S.again) { S.again = true; S.state = 'loading'; drop(); draw(); return load(); }
  // a link in the Book led nowhere: back to the chapter it was in
  if (why === 'missing' && !S.retry && S.chapter >= 0) { S.retry = true; return go(S.chapter, { fraction: 0 }, true); }
  notice('service');
}
/* read further on another device since: said, and the Reader chooses */
function offer(place) {
  const n = spine().findIndex(c => c.href === file(place.href));
  if (n < 0 || (n === S.chapter && Math.abs((+place.fraction || 0) - where()) < .02)) return;
  S.other = place;
  $('.r-else p').textContent = 'You’ve read further on another device: ' + Math.round(+place.percent || 0) + '% of the Book.';
  $('.r-else').hidden = false;
}
function settleOffer(goThere) {
  const place = S.other; S.other = null;
  $('.r-else').hidden = true;
  if (!place || S.state !== 'ready') return;
  if (goThere) {
    const n = spine().findIndex(c => c.href === file(place.href));
    AT[S.book] = fromHub(place); keepAt();
    S.from = { chapter: n, fraction: +place.fraction || 0 }; S.touched = S.moved = false;
    return go(n, { fraction: +place.fraction || 0, cfi: place.cfi || '' }, true);
  }
  // this place is the Reader's choice, made now
  S.touched = S.moved = true; delete AT[S.book]; remember(); push(S.book, '');
  scroller.focus({ preventScroll: true });
}

/* ───────── drawing ───────── */
const SAY = {
  loading: ['Opening…'],
  none: ['This Book can’t be opened here.'],
  gone: ['This Book is no longer on your shelves.'],
  service: ['Grimmory isn’t answering.', 'again'],
  offline: ['You’re offline, and this Book isn’t Saved here.', 'again'],
  signin: ['Sign in again to keep reading.', 'signin']
};
/* the name the Book's contents give the chapter that is open */
function chapterName() {
  const toc = M && Array.isArray(M.toc) ? M.toc : [], order = spine().map(c => c.href);
  let name = '';
  for (const e of toc) { const n = order.indexOf(file(e.href)); if (n >= 0 && n <= S.chapter) name = e.label || name; }
  return name;
}
function draw() {
  R.dataset.state = S.state;
  $('.r-t').textContent = S.title;
  if (frame) frame.title = S.title || 'The Book';
  if (S.state !== 'ready') {
    const [words, does] = SAY[S.state] || [''];
    $('.r-ch').textContent = '';
    $('.r-say').textContent = words;
    $('.r-do').innerHTML = does === 'again' ? '<button class="r-bn" type="button" data-r="again">Try again</button>'
      : does === 'signin' ? '<a class="r-bn gold" href="/">Sign in again</a>' : '';
    return;
  }
  const n = S.chapter, count = spine().length;
  $('.r-ch').textContent = chapterName();
  $('[data-r="prev"]').disabled = n <= 0;
  $('[data-r="next"]').disabled = n < 0 || n >= count - 1;
  drawWhere();
}
function drawWhere() {
  if (S.state !== 'ready' || S.chapter < 0) return;
  const n = S.chapter, count = spine().length, p = S.off ? null : percent(n, where());
  $('.r-pc').textContent = p === null ? '' : Math.round(p) + '%';
  $('.r-of').textContent = 'Section ' + (n + 1) + ' of ' + count;
  $('.r-where').setAttribute('aria-label', (p === null ? '' : Math.round(p) + ' percent of the Book, ') + 'section ' + (n + 1) + ' of ' + count);
}
function drawSets() {
  $('#r-size').textContent = 'Size ' + (SET.size + 1) + ' of ' + SIZES;
  $('[data-size="-1"]').disabled = SET.size <= 0;
  $('[data-size="1"]').disabled = SET.size >= SIZES - 1;
  $$('[data-face]').forEach(b => b.setAttribute('aria-pressed', String(b.dataset.face === SET.face)));
  $$('[data-page]').forEach(b => b.setAttribute('aria-pressed', String(b.dataset.page === SET.theme)));
}
const STALE = 'The Saved copy is out of date';
function drawSave(said) {
  const box = $('.r-save');
  if (!canSave || S.state !== 'ready' || !M) { box.hidden = true; return; }
  const k = REC[S.book], busy = saving && saving.book === S.book ? saving : null;
  const size = k ? k.size : spine().concat(M.files || []).reduce((a, c) => a + (+c.size || 0), 0);
  // a whole copy of files that have since changed: the hub's Book is open, and the copy can be saved again or removed
  const stale = k && !S.saved && k.version !== M.version;
  const mode = busy ? 'saving' : stale ? 'stale' : k ? 'saved' : 'none:' + refused;
  if (box.dataset.mode !== mode) {
    const had = box.contains(document.activeElement);
    box.dataset.mode = mode;
    box.innerHTML = busy ? '<p>Saving · <span class="r-sz"></span></p>'
      : stale ? `<p>${STALE} · <span class="r-sz"></span></p><button class="r-bn" type="button" data-r="save">Save again</button><button class="r-bn" type="button" data-r="unsave">Remove</button>`
        : k ? '<p><b>Saved</b> · <span class="r-sz"></span></p><button class="r-bn" type="button" data-r="unsave">Remove</button>'
          : `<p>${refused ? esc(refused) : '<span class="r-sz"></span>'}</p><button class="r-bn" type="button" data-r="save">Save for offline</button>`;
    if (had) { const b = $('button', box) || $('[data-sheet="text"] [data-r="shut"]'); if (b) b.focus({ preventScroll: true }); }
    if (!said && stale) said = STALE;
  }
  if (said) $('.r-live').textContent = said;
  box.hidden = false;
  const sz = $('.r-sz', box);
  if (sz) sz.textContent = busy ? busy.n + ' of ' + busy.of + ' files' : bytes(size);
}
function drawContents() {
  const toc = M && Array.isArray(M.toc) ? M.toc : [], order = spine().map(c => c.href);
  // only what can be opened is listed; a Book with no contents of its own lists its sections
  let rows = toc.map(e => ({ label: e.label, n: order.indexOf(file(e.href)), hash: String(e.href || '').split('#')[1] || '', depth: Math.min(3, +e.depth || 0) })).filter(e => e.n >= 0 && e.label);
  if (!rows.length) rows = order.map((h, n) => ({ label: 'Section ' + (n + 1), n, hash: '', depth: 0 }));
  let here = -1;
  rows.forEach((e, i) => { if (e.n <= S.chapter) here = i; });
  $('.r-toc').innerHTML = rows.map((e, i) => `<li><button type="button" class="d${e.depth}" data-ch="${e.n}" data-hash="${esc(e.hash)}"${i === here ? ' aria-current="true"' : ''}>${esc(e.label)}</button></li>`).join('');
}

/* ───────── Contents and Text ───────── */
const sheetOpen = () => R.classList.contains('sheet');
function unfold(which) {
  if (S.state !== 'ready') return;
  shut(true);
  if (which === 'contents') drawContents(); else { drawSets(); drawSave(); }
  const sheet = $(`[data-sheet="${which}"]`);
  sheet.hidden = false; R.classList.add('sheet'); R.dataset.sheet = which;
  $(`[data-r="${which}"]`).setAttribute('aria-expanded', 'true');
  // the Book behind the sheet takes no taps and no keys while it is open
  [$('.r-top'), scroller, $('.r-foot'), $('.r-else')].forEach(e => { e.inert = true; });
  sheet.scrollTop = 0;
  const cur = $('[aria-current="true"]', sheet);
  if (cur) cur.scrollIntoView({ block: 'center' });
  (cur || $('[data-r="shut"]', sheet)).focus({ preventScroll: true });
}
function shut(quiet) {
  if (!sheetOpen()) return;
  const which = R.dataset.sheet;
  $$('.r-sheet').forEach(s => { s.hidden = true; });
  R.classList.remove('sheet'); delete R.dataset.sheet;
  $$('[aria-expanded]').forEach(b => b.setAttribute('aria-expanded', 'false'));
  [$('.r-top'), scroller, $('.r-foot'), $('.r-else')].forEach(e => { e.inert = false; });
  if (!quiet && !R.hidden) { const b = $(`[data-r="${which}"]`); if (b) b.focus({ preventScroll: true }); }
}
/* a change of size or typeface makes the chapter longer or shorter: the Reader stays where they were in it */
function reset(change) {
  const f = where();
  change(); keepSet(); drawSets();
  dress(page());
  if (page()) { fit(); const max = Math.max(0, scroller.scrollHeight - scroller.clientHeight); scrollTo(f * max); settle = null; links(); }
}

/* ───────── taps and keys ───────── */
// Read on the bookcase is taken here, before the link is followed
document.addEventListener('click', e => {
  const a = e.target.closest && e.target.closest('a[data-read]');
  if (!a || hub === 'off' || (hub === 'on' && !account) || !BOOK.test(a.dataset.read)) return;
  if (e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
  e.preventDefault(); e.stopPropagation();
  const pulled = a.closest('#pull'), title = pulled ? (pulled.querySelector('h2') || {}).textContent : (a.getAttribute('aria-label') || '').replace(/^Read /, '').replace(/, Saved$/, '');
  // a Book pulled off the shelf goes back, as it does when the Reader taps beside it
  const veil = document.getElementById('veil'); if (pulled && veil) veil.click();
  open(a.dataset.read, a.href, title);
}, true);
R.addEventListener('click', e => {
  const t = e.target.closest('[data-r],[data-size],[data-face],[data-page],[data-ch],[data-to]'); if (!t || t.disabled) return;
  if (t.dataset.to) return follow(t.dataset.to);
  if (t.dataset.size) return reset(() => { SET.size = Math.max(0, Math.min(SIZES - 1, SET.size + +t.dataset.size)); });
  if (t.dataset.face) return reset(() => { SET.face = t.dataset.face; });
  if (t.dataset.page) return reset(() => { SET.theme = t.dataset.page; });
  if (t.dataset.ch) { const n = +t.dataset.ch, hash = t.dataset.hash; shut(); return go(n, hash ? { hash } : { fraction: 0 }); }
  switch (t.dataset.r) {
    case 'quit': return quit();
    case 'contents': return sheetOpen() && R.dataset.sheet === 'contents' ? shut() : unfold('contents');
    case 'text': return sheetOpen() && R.dataset.sheet === 'text' ? shut() : unfold('text');
    case 'shut': return shut();
    case 'prev': return go(S.chapter - 1, { fraction: 0 });
    case 'next': return go(S.chapter + 1, { fraction: 0 });
    case 'again': S.state = 'loading'; draw(); return load();
    case 'save': return save();
    case 'unsave': refused = ''; return unsave(S.book).then(() => drawSave('Removed'));
    case 'there': return settleOffer(true);
    case 'stay': return settleOffer(false);
  }
});
/* The page moved. A move this script made is the one it expects; any other is the Reader's. */
function note() {
  noted = 0;
  if (S.state !== 'ready') return;
  drawWhere(); remember();
}
scroller.addEventListener('scroll', () => {
  if (S.state !== 'ready' || !frame || frame.classList.contains('wait')) return;
  if (Math.abs(scroller.scrollTop - expect) > 2) { S.touched = true; settle = null; expect = -1; }
  if (!noted) noted = setTimeout(note, 250);
}, { passive: true });
document.addEventListener('keydown', e => {
  if (R.hidden) return;
  // the bookcase's own keys (type to search, Escape) wait while a Book is open
  e.stopPropagation();
  if (e.key === 'Escape' && sheetOpen()) { e.preventDefault(); shut(); }
}, true);
addEventListener('resize', () => {
  if (S.state !== 'ready' || !page()) return;
  const f = where();
  if (fit()) scrollTo(f * Math.max(0, scroller.scrollHeight - scroller.clientHeight));
  links();
});
if (dark && dark.addEventListener) dark.addEventListener('change', () => { if (S.state === 'ready') dress(page()); });
// Back closes the Book, as it would leave a page
addEventListener('popstate', () => { if (S.book && S.pushed && !(history.state && history.state.hoardRead)) { S.pushed = false; quit(); } });

/* ───────── hidden, back, gone, online ───────── */
document.addEventListener('visibilitychange', async () => {
  if (document.hidden) { if (S.state === 'ready') { remember(); push(S.book, 'keep'); } return; }
  if (S.state === 'ready') remember();
  flush();
  // back from somewhere else: if the Reader read on another device meanwhile, they are told
  if (S.state !== 'ready' || hub !== 'on' || S.saved) return;
  const book = S.book, r = await ask('/api/read/' + book);
  if (S.book !== book || S.state !== 'ready') return;
  if (r.lapsed) { hub = 'lapsed'; return; }
  const m = r.ok && r.body, local = AT[book], at = m && m.place ? +m.place.updated || 0 : 0;
  if (m && m.place && at && (!local || hubLater(local, at, skewOf(m)))) { AT[book] = fromHub(m.place); keepAt(); offer(m.place); }
});
addEventListener('pagehide', () => { if (S.state === 'ready') { remember(); push(S.book, 'leave'); } });
addEventListener('online', async () => {
  if (hub !== 'on') await hello();
  flush();
  if (S.state === 'offline') { S.state = 'loading'; draw(); load(); }
});
document.addEventListener('hoard:case', markSaved);
document.addEventListener('hoard:pull', markSaved);

ready.then(markSaved);
hello().then(flush);
})();
