/* Book Hoard: Notices. Hand-written, no build step.
   A Notice is one thing the hub tells a Reader: a Book is here, something
   was Shared, their library is ready, or, for an Admin, a Join request came.
   The corner of the bookcase holds a "Notices" control with the number not
   yet seen, and "Readers" for an Admin. The sheet lists the Notices, the
   newest first; opening it marks them seen.
   A Notice can also be sent to this device. The Reader is asked for that
   permission only on a tap on "Tell me on this phone", never on load. */
(() => {
'use strict';
const K = document.getElementById('corner'), N = document.getElementById('notices'), C = document.getElementById('case');
if (!K || !N || !C) return;
const $ = (s, r = N) => r.querySelector(s);
const esc = s => String(s == null ? '' : s).replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));
const wide = () => matchMedia('(min-width:900px)').matches;
const mem = {
  get(k) { try { return localStorage.getItem(k); } catch (e) { return null; } },
  set(k, v) { try { if (v === null) localStorage.removeItem(k); else localStorage.setItem(k, v); } catch (e) { /* private browsing: nothing is kept */ } }
};
// the Reader who asked for this device to be told
const ASKED = 'hoard.notices.reader';
const EVERY = 60000;

let csrf = C.dataset.csrf || '';
let L = null;            // what the hub last said: its list, the count, and whether a device can be told
// telling this device: none (the hub does not), cannot (the browser does not), blocked, off, on
let tell = 'none', said = '', busy = false;
// while the sheet is open: the Notices it shows as new, and the ones the hub has been told were seen
const fresh = new Set(), sent = new Set();

/* ───────── asking the hub ───────── */
async function ask() {
  try {
    const r = await fetch('/api/notices', { headers: { Accept: 'application/json' }, redirect: 'manual', cache: 'no-store' });
    if (!r.ok) return null;
    const body = await r.json();
    return body && Array.isArray(body.notices) ? body : null;
  } catch (e) { return null; }
}
// a POST as the hub asks for one: a form, from this page, with the token; a token from before a restart is renewed once
async function post(path, fields, again) {
  let r;
  try {
    r = await fetch(path, { method: 'POST', headers: { 'Content-Type': 'application/x-www-form-urlencoded', Accept: 'application/json' },
      body: new URLSearchParams(Object.assign({ csrf }, fields)).toString(), redirect: 'manual', cache: 'no-store' });
  } catch (e) { return { away: true }; }
  if (r.type === 'opaqueredirect' || r.status === 401) return { lapsed: true };
  if (r.status === 403 && !again) { const got = await ask(); if (got) { csrf = got.csrf || csrf; return post(path, fields, true); } }
  let code = ''; try { code = (await r.json()).error || ''; } catch (e) { /* no body: the status says enough */ }
  return { ok: r.ok, status: r.status, code };
}
const trouble = r => r.lapsed ? 'Sign in again to change this.' : r.away ? 'Book Hoard could not be reached. Try again.' : 'That did not work. Try again.';

/* ───────── the page ───────── */
N.innerHTML = `<div class="n-veil" data-n="shut"></div>
<div class="n-sheet" role="dialog" aria-modal="true" aria-labelledby="n-title" aria-hidden="true">
  <div class="n-head"><h2 id="n-title">Notices</h2><button class="n-bn" type="button" data-n="shut">Close</button></div>
  <ol class="n-list"></ol>
  <p class="n-none" hidden>Nothing yet.</p>
  <div class="n-tell" hidden><p class="n-say" role="status"></p><span class="n-do"></span></div>
</div>`;
const sheet = $('.n-sheet'), list = $('.n-list');
const isOpen = () => N.classList.contains('open');

function when(at, now) {
  const s = Math.max(0, now - at), m = Math.floor(s / 60), h = Math.floor(s / 3600), d = Math.floor(s / 86400);
  if (m < 1) return 'just now';
  if (h < 1) return m + (m === 1 ? ' minute ago' : ' minutes ago');
  if (d < 1) return h + (h === 1 ? ' hour ago' : ' hours ago');
  if (d < 7) return d === 1 ? 'yesterday' : d + ' days ago';
  return new Date(at * 1000).toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: d > 300 ? 'numeric' : undefined });
}
// a page of the hub, or the bookcase
const local = u => (typeof u === 'string' && /^\/(?![/\\])/.test(u) ? u : '/');

function drawCorner() {
  const n = L.unseen > 99 ? '99+' : String(L.unseen);
  const admin = C.dataset.admin === 'true';
  const open = K.querySelector('.n-open');
  // drawn once and then changed in place, so the control keeps the focus it has
  if (!open) {
    K.innerHTML = `<button class="n-open" type="button" aria-haspopup="dialog" aria-expanded="false">Notices<b class="n-count" hidden></b></button>` +
      (admin ? `<a class="n-link" href="/readers">Readers</a>` : '');
  }
  const b = K.querySelector('.n-count');
  b.textContent = n; b.hidden = !L.unseen;
  K.querySelector('.n-open').setAttribute('aria-label', L.unseen ? `Notices, ${n} new` : 'Notices');
}

function drawList() {
  const isNew = n => !n.seen || fresh.has(n.id);
  list.innerHTML = L.notices.map(n => `<li class="n-item${isNew(n) ? ' new' : ''}"><a href="${esc(local(n.url))}">
<span class="n-t">${esc(n.title)}</span>${n.body ? `<span class="n-b">${esc(n.body)}</span>` : ''}
<span class="n-when">${isNew(n) ? '<b>New</b> · ' : ''}<time datetime="${esc(new Date(n.at * 1000).toISOString())}">${esc(when(n.at, L.now))}</time></span></a></li>`).join('');
  $('.n-none').hidden = L.notices.length > 0;
}

const TELL = {
  cannot: 'This browser cannot show Notices from Book Hoard. On an iPhone, add Book Hoard to the Home Screen and open it there.',
  blocked: 'Notices from Book Hoard are blocked in this phone’s settings.',
  on: 'This phone is told of Notices.'
};
function drawTell() {
  const box = $('.n-tell');
  box.hidden = tell === 'none';
  $('.n-say').textContent = said || TELL[tell] || '';
  const off = busy ? ' disabled' : '';
  $('.n-do').innerHTML = tell === 'off' ? `<button class="n-bn gold" type="button" data-n="tell"${off}>Tell me on this phone</button>`
    : tell === 'on' ? `<button class="n-bn" type="button" data-n="test"${off}>Send a test</button><button class="n-bn" type="button" data-n="stop"${off}>Stop</button>` : '';
}
function draw() { if (!L) return; drawCorner(); drawList(); drawTell(); }

/* ───────── what the hub says ───────── */
async function load() {
  const got = await ask();
  if (!got) return;
  const first = !L, other = L && L.reader !== got.reader;
  L = got; csrf = got.csrf || csrf;
  if (first) {
    N.hidden = false;
    // the corner takes a strip of the wall above the case; on a wide screen the case is drawn again in the room left
    document.body.classList.add('has-corner');
    if (wide()) dispatchEvent(new Event('resize'));
  }
  if (isOpen()) L.notices.forEach(n => { if (!n.seen) fresh.add(n.id); });
  draw();
  if (first || other) await look();
  if (isOpen()) see();
}

/* The Notices on the sheet have been seen: the count goes, and the word New stays beside them until the sheet is shut. */
async function see() {
  const ids = L.notices.filter(n => !n.seen && !sent.has(n.id)).map(n => n.id);
  if (!ids.length) return;
  ids.forEach(id => sent.add(id));
  const r = await post('/notices/seen', { ids: ids.join(',') });
  if (!r.ok) { ids.forEach(id => sent.delete(id)); return; }
  // the hub may have answered with a newer list meanwhile: what was seen is seen in that one too
  let counted = 0;
  L.notices.forEach(n => { if (ids.includes(n.id) && !n.seen) { n.seen = true; counted++; } });
  L.unseen = Math.max(0, L.unseen - counted);
  drawCorner();
}

/* ───────── telling this device ───────── */
const can = () => 'serviceWorker' in navigator && 'PushManager' in window && 'Notification' in window;
const b64 = bytes => btoa(String.fromCharCode(...new Uint8Array(bytes))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
const unb64 = text => Uint8Array.from(atob(text.replace(/-/g, '+').replace(/_/g, '/')), c => c.charCodeAt(0));
// the worker shell.js registers; a browser where it never comes cannot be told
const worker = () => Promise.race([navigator.serviceWorker.ready, new Promise(done => setTimeout(() => done(null), 5000))]);
const setTell = (state, words) => { tell = state; said = words || ''; busy = false; drawTell(); };

function hand(sub) {
  const keys = (sub.toJSON() || {}).keys || {};
  return post('/notices/subscribe', { endpoint: sub.endpoint, p256dh: keys.p256dh || '', auth: keys.auth || '' });
}
async function join(reg) {
  let sub;
  try { sub = await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: unb64(L.push.key) }); }
  catch (e) { return setTell(window.Notification && Notification.permission === 'denied' ? 'blocked' : 'off', 'This phone would not take that. Try again.'); }
  const r = await hand(sub);
  if (r.ok) { mem.set(ASKED, L.reader); return setTell('on'); }
  try { await sub.unsubscribe(); } catch (e) { /* the hub does not hold it either way */ }
  setTell('off', r.code === 'unknown_service' ? 'Book Hoard does not send to this browser’s push service.' : trouble(r));
}
/* What this device is set to, looked at without asking the Reader anything. */
async function look() {
  if (!L.push || !L.push.on || !L.push.key) return setTell('none');
  if (!can()) return setTell('cannot');
  if (Notification.permission === 'denied') return setTell('blocked');
  try {
    const reg = await worker();
    if (!reg) return setTell('cannot');
    const sub = await reg.pushManager.getSubscription();
    if (!sub) return setTell('off');
    const mine = mem.get(ASKED) === L.reader, key = sub.options && sub.options.applicationServerKey;
    if (mine && key && b64(key) === L.push.key) {
      // the hub is told again, in case it no longer holds this device
      const r = await hand(sub);
      return setTell(r.ok || r.away || r.lapsed ? 'on' : 'off');
    }
    await sub.unsubscribe();
    // the hub signs with another key than this device subscribed to: the Reader already agreed, so it is renewed
    if (mine && Notification.permission === 'granted') return join(reg);
    // another Reader asked on this device: it stops being told, and this Reader may ask
    mem.set(ASKED, null);
    setTell('off');
  } catch (e) { setTell('off'); }
}
async function tellMe() {
  busy = true; said = ''; drawTell();
  // the one place permission is asked for, on this tap
  let allowed = 'default';
  try { allowed = await Notification.requestPermission(); } catch (e) { /* refused: left as it was */ }
  if (allowed !== 'granted') return setTell(allowed === 'denied' ? 'blocked' : 'off');
  const reg = await worker();
  if (!reg) return setTell('cannot');
  await join(reg);
}
async function stop() {
  busy = true; drawTell();
  try {
    const reg = await worker(), sub = reg && await reg.pushManager.getSubscription();
    if (sub) { await sub.unsubscribe(); await post('/notices/unsubscribe', { endpoint: sub.endpoint }); }
  } catch (e) { /* the device is no longer told; the hub forgets it when its push service says so */ }
  mem.set(ASKED, null);
  setTell('off');
}
async function test() {
  busy = true; said = ''; drawTell();
  const r = await post('/notices/test', {});
  // the hub sends one test a minute
  setTell('on', r.ok ? 'Sent. It should reach this phone in a moment.' : r.code === 'too_soon' ? 'A test was sent a moment ago. Try again in a minute.' : trouble(r));
}

/* ───────── the sheet ───────── */
const behind = () => [C, K, document.getElementById('pull'), document.querySelector('#player .l-bar')].filter(Boolean);
function unfold() {
  if (!L || isOpen()) return;
  fresh.clear(); sent.clear();
  L.notices.forEach(n => { if (!n.seen) fresh.add(n.id); });
  if (said && !busy) said = '';
  draw();
  N.classList.add('open'); sheet.setAttribute('aria-hidden', 'false'); K.querySelector('.n-open').setAttribute('aria-expanded', 'true');
  // the bookcase behind the sheet takes no taps and no keys while it is open
  behind().forEach(e => { e.inert = true; });
  sheet.scrollTop = 0;
  $('.n-head .n-bn').focus({ preventScroll: true });
  see();
  load();
}
function shut() {
  if (!isOpen()) return;
  N.classList.remove('open'); sheet.setAttribute('aria-hidden', 'true');
  // the player's own sheet may be open behind this one: then the bookcase stays as that sheet left it
  const player = document.getElementById('player');
  if (!(player && player.classList.contains('open'))) behind().forEach(e => { e.inert = false; });
  K.inert = false;
  const open = K.querySelector('.n-open');
  if (open) { open.setAttribute('aria-expanded', 'false'); open.focus({ preventScroll: true }); }
}

/* ───────── taps and keys ───────── */
K.addEventListener('click', e => { if (e.target.closest('.n-open')) unfold(); });
N.addEventListener('click', e => {
  const t = e.target.closest('[data-n]'); if (!t || t.disabled) return;
  switch (t.dataset.n) {
    case 'shut': return shut();
    case 'tell': return tellMe();
    case 'test': return test();
    case 'stop': return stop();
  }
});
document.addEventListener('keydown', e => {
  if (!isOpen()) return;
  // the bookcase's own keys (type to search, Escape) wait while the sheet is open
  e.stopPropagation();
  if (e.key === 'Escape') { e.preventDefault(); shut(); }
}, true);

/* ───────── keeping up ───────── */
document.addEventListener('visibilitychange', () => { if (!document.hidden) load(); });
addEventListener('online', load);
setInterval(() => { if (!document.hidden && L) load(); }, EVERY);
// the worker says when a Notice has just reached this device
if ('serviceWorker' in navigator) navigator.serviceWorker.addEventListener('message', e => { if (e.data && e.data.notice) load(); });

load();
})();
