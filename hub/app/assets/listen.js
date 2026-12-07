/* Book Hoard: the player. Hand-written, no build step.
   Listen on the bookcase opens here instead of leaving for Audiobookshelf.
   One audio element plays one stream per Book, from the hub or from a Saved
   copy. The Reader's place is written on the device first and sent to the hub
   when listening pauses, when the app is hidden and when it comes back. */
(() => {
'use strict';
const P = document.getElementById('player'), C = document.getElementById('case');
if (!P || !C) return;
const SV = window.hoardSaved && window.hoardSaved.supported ? window.hoardSaved : null;
const $ = (s, r = P) => r.querySelector(s), $$ = (s, r = P) => [...r.querySelectorAll(s)];
const esc = s => String(s == null ? '' : s).replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));
const ITEM = /^[A-Za-z0-9_-]+$/;
const BACK = 15, FORWARD = 30;
const SPEEDS = [0.75, 1, 1.25, 1.5, 1.75, 2];
const SLEEPS = [['off', 'Off'], ['15', '15 min'], ['30', '30 min'], ['60', '1 hour'], ['end', 'Chapter end']];

const svg = (inner, fill) => `<svg viewBox="0 0 24 24" fill="${fill ? 'currentColor' : 'none'}" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${inner}</svg>`;
const ICON = {
  play: svg('<path d="M8 5v14l11-7z" stroke-width="1.6"/>', true),
  pause: svg('<path d="M8 5v14M16 5v14" stroke-width="3.4"/>'),
  back: svg('<path d="M4.500 13a7.500 7.500 0 1 0 7.500-7.500"/><path class="tip" d="M12.500 2.200v6.600l-4.500-3.300z"/><text x="12" y="15.800">15</text>'),
  fwd: svg('<path d="M19.500 13a7.500 7.500 0 1 1-7.500-7.500"/><path class="tip" d="M11.500 2.200v6.600l4.500-3.300z"/><text x="12" y="15.800">30</text>'),
  down: svg('<path d="M5 9l7 7 7-7" stroke-width="2.4"/>'),
  x: svg('<path d="M6 6l12 12M18 6L6 18" stroke-width="2.2"/>'),
  ear: svg('<path d="M4 15v-3a8 8 0 0 1 16 0v3"/><rect x="2.500" y="14" width="5" height="7" rx="2" fill="currentColor"/><rect x="16.500" y="14" width="5" height="7" rx="2" fill="currentColor"/>')
};

/* ───────── what the device remembers ───────── */
const mem = {
  get(k) { try { return localStorage.getItem(k); } catch (e) { return null; } },
  set(k, v) { try { localStorage.setItem(k, v); } catch (e) { /* private browsing: nothing is kept */ } }
};
// What is remembered belongs to one Reader, so it is kept under their name: a
// place one Reader has not sent yet is never sent as another.
// each Book's place: p seconds, d duration, t when by this device's clock (ms), f finished,
// u not yet sent, h when by the hub's clock, once the hub has taken it or sent it
let who = mem.get('hoard.listen.reader') || '', POS = {}, speed = 1;
function recall() {
  try { POS = JSON.parse(mem.get('hoard.listen.at:' + who) || '{}') || {}; } catch (e) { POS = {}; }
  speed = +mem.get('hoard.listen.speed:' + who); if (!SPEEDS.includes(speed)) speed = 1;
}
recall();
const keepPos = () => mem.set('hoard.listen.at:' + who, JSON.stringify(POS));

/* ───────── the page ───────── */
P.setAttribute('aria-label', 'Player');
P.innerHTML = `<audio preload="metadata"></audio>
<div class="l-bar">
  <i class="l-line"><b></b></i>
  <button class="l-open" type="button" data-l="open" aria-haspopup="dialog" aria-expanded="false">
    <span class="l-cv">${ICON.ear}</span>
    <span class="l-what"><b class="l-t"></b><span class="l-sub"></span></span>
  </button>
  <div class="l-note"><span class="l-what"><b class="l-t"></b><span class="l-say" role="status"></span></span><span class="l-do"></span></div>
  <button class="l-ib k-back" type="button" data-l="back" aria-label="Back ${BACK} seconds">${ICON.back}</button>
  <button class="l-ib l-play" type="button" data-l="toggle" aria-label="Play">${ICON.play}</button>
  <button class="l-ib k-fwd" type="button" data-l="fwd" aria-label="Forward ${FORWARD} seconds">${ICON.fwd}</button>
  <button class="l-ib k-quit" type="button" data-l="quit" aria-label="Close the player">${ICON.x}</button>
</div>
<div class="l-veil" data-l="shut"></div>
<div class="l-sheet" role="dialog" aria-modal="true" aria-label="Player" aria-hidden="true">
  <div class="l-head"><button class="l-ib" type="button" data-l="shut" aria-label="Hide the player">${ICON.down}</button><button class="l-bn" type="button" data-l="quit">Close the player</button></div>
  <div class="l-id"><span class="l-cv">${ICON.ear}</span><div><h2 class="l-t"></h2><p class="l-by"></p><p class="l-ch"></p></div></div>
  <div class="l-scrub"><input class="l-range" type="range" min="0" max="1" step="1" value="0" aria-label="Place in the Book"><span class="l-now"></span><span class="l-left"></span></div>
  <div class="l-keys">
    <button class="l-ib" type="button" data-l="back" aria-label="Back ${BACK} seconds">${ICON.back}</button>
    <button class="l-ib l-play" type="button" data-l="toggle" aria-label="Play">${ICON.play}</button>
    <button class="l-ib" type="button" data-l="fwd" aria-label="Forward ${FORWARD} seconds">${ICON.fwd}</button>
  </div>
  <div class="l-set"><span class="l-lab" id="l-speed">Speed</span><span class="l-seg" role="group" aria-labelledby="l-speed">${SPEEDS.map(v => `<button type="button" data-speed="${v}" aria-pressed="false">${v}×</button>`).join('')}</span></div>
  <div class="l-set"><span class="l-lab" id="l-sleep">Sleep timer</span><span class="l-seg" role="group" aria-labelledby="l-sleep">${SLEEPS.map(([k, w]) => `<button type="button" data-sleep="${k}" aria-pressed="false">${w}</button>`).join('')}</span></div>
  <div class="l-save" hidden></div>
  <p class="l-live" role="status"></p>
  <div class="l-chap" hidden><h3>Chapters</h3><ol class="l-chs"></ol></div>
</div>`;
const A = $('audio'), bar = $('.l-bar'), sheet = $('.l-sheet'), range = $('.l-range'), PULL = document.getElementById('pull');

/* ───────── state ───────── */
let csrf = C.dataset.csrf || '';
// whether the hub plays Books itself: ask (not yet known), on, off, away (no connection), lapsed (signed out)
let hub = 'ask', asking = null;
let M = null;                       // the Listen manifest being played
let S = blank();
let chapter = -1, queue = Promise.resolve(), pollTimer = 0;
// every opening, closing and asking again takes the next number: a load that finds a later one has been overtaken
let turn = 0;
// from: where the Book stood when it was opened; moved: the Reader has listened or moved since
function blank() { return { item: '', href: '', title: '', state: '', pos: 0, dur: 0, want: null, drag: false, saved: false, again: false, buffering: false, sleep: 'off', sleepAt: 0, sleepEnd: 0, kept: 0, sent: 0, from: 0, moved: false }; }

const clock = s => { s = Math.max(0, Math.floor(s)); const h = Math.floor(s / 3600), m = Math.floor(s % 3600 / 60), x = s % 60; return (h ? h + ':' + String(m).padStart(2, '0') : m) + ':' + String(x).padStart(2, '0'); };
const spoken = s => { s = Math.max(0, Math.floor(s)); const h = Math.floor(s / 3600), m = Math.floor(s % 3600 / 60); return (h ? h + (h === 1 ? ' hour ' : ' hours ') : '') + m + (m === 1 ? ' minute ' : ' minutes ') + (h ? '' : s % 60 + ' seconds'); };
const bytes = n => n >= 1e9 ? (n / 1e9).toFixed(1) + ' GB' : n >= 1e6 ? Math.round(n / 1e6) + ' MB' : Math.max(1, Math.round(n / 1e3)) + ' kB';
const chapters = () => (M && Array.isArray(M.chapters) ? M.chapters : []);
const chapterAt = t => { const cs = chapters(); let n = -1; for (let i = 0; i < cs.length; i++) if (t >= cs[i].start - .05) n = i; return n; };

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
/* GET /api/listen says whether the hub plays Books for this Reader and renews the token */
function hello() {
  if (asking) return asking;
  asking = (async () => {
    const r = await ask('/api/listen');
    if (r.away) hub = 'away';
    else if (r.lapsed) hub = 'lapsed';
    else if (!r.ok || !r.body || !r.body.enabled) hub = 'off';
    else {
      hub = 'on'; csrf = r.body.csrf || csrf;
      const now = String(r.body.reader || '');
      if (now && now !== who) {
        // another Reader on this device: the last one's places are not theirs, nor the Book that was open
        const other = who !== '';
        who = now; mem.set('hoard.listen.reader', who); recall(); drawSets();
        // put down without a word: its place was the last Reader's, and must not be kept or sent as this one's
        if (other && S.item) quit(true);
      }
      // the worker and the Saved Books go by what the hub says, not by what this device remembers
      if (now && window.hoardShell) window.hoardShell.reader(now);
      if (now && SV) await SV.as(now);
    }
    asking = null;
    return hub;
  })();
  return asking;
}

/* ───────── the Reader's place ───────── */
function remember(finished) {
  if (S.state !== 'ready' || !M || S.want !== null) return;
  const last = POS[S.item], p = finished ? S.dur : Math.min(S.pos, S.dur);
  // opening a Book and closing it is not listening: nothing is written until the place has moved,
  // so a finished Book stays finished and a Book begun elsewhere is not set back
  if (!finished && !S.moved && Math.abs(p - S.from) < 1) return;
  if (last && !finished && !last.f && Math.abs(last.p - p) < 1) return;
  S.moved = true;
  POS[S.item] = { p: Math.round(p * 10) / 10, d: S.dur, t: Date.now(), f: finished ? 1 : 0, u: 1 };
  S.kept = Date.now(); keepPos();
}
/* Is the place the hub holds the later one? The two clocks are never set side by side: this
   device's stamp is first put into the hub's time, by how far apart the clocks stood when the
   hub answered (skew). A place not yet sent stands unless the hub's is more than five seconds
   later; one the hub already has gives way to anything it took after. A hub that does not say
   the time (skew null) is believed as before. */
function hubLater(local, at, skew) {
  if (skew === null) return !(local.t > at);
  if (local.u) return at > local.t + skew + 5000;
  return !(local.h >= at);
}
const skewOf = m => m && typeof m.now === 'number' ? m.now - Date.now() : null;
// age: how long ago the place was recorded, worked out as it is sent, so the hub can order places by its own clock
const form = rec => new URLSearchParams({ csrf, position: String(rec.p), duration: String(rec.d), at: String(rec.t), age: String(Math.max(0, Math.round(Date.now() - rec.t))), finished: rec.f ? '1' : '0' });
const progressURL = item => '/api/listen/' + encodeURIComponent(item) + '/progress';
/* send one Book's place; how is '', 'keep' (the app is being hidden) or 'beacon' (the page is going away) */
function push(item, how) {
  const rec = POS[item];
  if (!rec || !rec.u || hub === 'off' || !ITEM.test(item)) return;
  if (how === 'beacon') {
    // a fetch that outlives the page, not sendBeacon: from a page that sends no referrer, WebKit's
    // beacon names its origin as "null", and the hub refuses a POST that does not come from itself
    try { fetch(progressURL(item), { method: 'POST', body: form(rec), redirect: 'manual', keepalive: true }).catch(() => { /* it stays unsent and goes next time */ }); } catch (e) { /* as above */ }
    return;
  }
  queue = queue.then(() => send(item, how === 'keep')).catch(() => {});
}
async function send(item, keepalive) {
  for (let turn = 0; turn < 2; turn++) {
    const rec = POS[item];
    if (!rec || !rec.u || navigator.onLine === false) return;
    const t = rec.t;
    let r;
    try { r = await fetch(progressURL(item), { method: 'POST', body: form(rec), headers: { Accept: 'application/json' }, redirect: 'manual', keepalive }); } catch (e) { return; }
    if (r.type === 'opaqueredirect' || r.status === 401) return signedOut();
    if (r.status === 403) {
      // a token from before the hub restarted: fetch a new one and send once more
      if (turn || await hello() !== 'on') return signedOut();
      continue;
    }
    const now = POS[item];
    if (r.ok) {
      let b = null; try { b = await r.json(); } catch (e) { /* sent all the same */ }
      if (now && now.t === t) { now.u = 0; now.h = b && +b.updated || 0; keepPos(); }
      // the Reader has listened further somewhere else since: that place stands
      if (b && b.applied === false && typeof b.position === 'number' && now && now.t === t) {
        POS[item] = { p: b.position, d: now.d, t: +b.updated || Date.now(), h: +b.updated || 0, f: b.finished ? 1 : 0, u: 0 }; keepPos();
        if (S.item === item && S.state === 'ready' && A.paused) seekTo(b.position, true);
      }
      return;
    }
    // a Book that is gone or was never the Reader's, or a place the hub cannot read, will not be taken later either
    if ((r.status === 400 || r.status === 404 || r.status === 409) && now && now.t === t) { now.u = 0; keepPos(); }
    return;
  }
}
const flush = () => Object.keys(POS).forEach(item => push(item, ''));
function signedOut() {
  hub = 'lapsed';
  // a Saved copy plays on without the hub; a stream cannot
  if (S.state === 'ready' && !S.saved) notice('signin');
}

/* ───────── opening a Book ───────── */
function open(item, href, title) {
  if (S.item === item && S.state === 'ready') { play(); return; }
  // the Book that was playing is put down before the next is fetched: it does not play on under it
  leave(); hush();
  S = blank(); M = null; refused = ''; S.item = item; S.href = href; S.title = title || '';
  S.state = 'loading';
  P.hidden = false; document.body.classList.add('listening');
  draw();
  load(true);
}
async function load(auto) {
  const item = S.item, mine = ++turn, overtaken = () => mine !== turn;
  clearTimeout(pollTimer);
  if (hub !== 'on') await hello();
  if (SV) await SV.ready;
  if (overtaken()) return;
  // the hub does not play Books itself: Listen is the link it always was
  if (hub === 'off') { const href = S.href; quit(); if (href) location.assign(href); return; }
  // a Saved copy is looked over before it is played: one that has lost a piece is not played
  if (SV && (SV.peek(item) || {}).complete) await SV.check(item);
  if (overtaken()) return;
  const kept = SV && SV.peek(item), copy = kept && kept.complete ? kept.manifest : null;
  const r = hub === 'on' ? await ask('/api/listen/' + encodeURIComponent(item)) : hub === 'lapsed' ? { lapsed: true } : { away: true };
  if (overtaken()) return;
  if (r.lapsed) hub = 'lapsed';
  const m = r.ok && r.body && r.body.stream ? r.body : null, skew = skewOf(m);
  if (m && m.csrf) csrf = m.csrf;
  // the files behind the Book changed after it was Saved: the hub's stream is the Book now
  const stale = copy && m && m.stream.state === 'ready' && m.stream.url && m.stream.etag && m.stream.etag !== kept.etag;
  if (copy && !stale) {
    // a Saved copy plays as it was saved; where the Reader is comes from the hub when it answers
    const where = m ? { position: m.position, updated: m.updated, finished: m.finished } : { position: copy.position, updated: 0, finished: false };
    return start(Object.assign({}, copy, where), true, auto, skew);
  }
  if (m) {
    S.title = m.title || S.title;
    if (m.stream.state === 'ready' && m.stream.url) return start(m, false, auto, skew);
    if (m.stream.state === 'joining') return poll(auto);
    // the hub has too many Books to join at once: nothing is held against this one, so it is asked for again, slowly
    if (m.stream.state === 'failed' && m.stream.reason === 'busy') return poll(auto, 'busy');
    return notice(m.stream.state === 'unsupported' ? 'unsupported' : 'failed');
  }
  if (r.lapsed) return notice('signin');
  if (r.away) return notice('offline');
  const code = r.body && r.body.error;
  if (r.status === 503 && code === 'joining') return poll(auto);
  if (r.status === 503 && code === 'off') { hub = 'off'; return load(auto); }
  if (r.status === 409 && code === 'no_account') return notice('account');
  // a copy this Reader cannot open here: Listen is the link it always was
  if (r.status === 404 && S.href) { const href = S.href; quit(); location.assign(href); return; }
  if (r.status === 404) return notice('none');
  notice('service');
}
/* the hub is joining the Book's files into one: ask again every two seconds, or every ten while it is too busy to begin */
function poll(auto, state = 'joining') {
  S.state = state; draw();
  const mine = turn;
  clearTimeout(pollTimer);
  pollTimer = setTimeout(() => { if (mine === turn && S.state === state) load(auto); }, state === 'busy' ? 10000 : 2000);
}
function start(m, saved, auto, skew) {
  M = m; S.state = 'ready'; S.saved = saved; S.title = m.title || S.title;
  S.dur = Math.max(0, +m.duration || 0);
  const local = POS[S.item], at = +m.updated || 0;
  let pos = +m.position || 0, done = !!m.finished;
  // the later of the two places wins: this device's, or the one the hub holds
  if (local && !hubLater(local, at, skew)) { pos = local.p; done = !!local.f; }
  else { POS[S.item] = { p: pos, d: S.dur, t: at, h: at, f: done ? 1 : 0, u: 0 }; keepPos(); }
  // a Book that was listened to the end starts again from the beginning
  if (done || pos > S.dur - 5) pos = 0;
  S.pos = S.from = pos; S.want = pos; chapter = -1;
  A.src = m.stream.url + (pos > 0 ? '#t=' + pos.toFixed(1) : '');
  A.defaultPlaybackRate = A.playbackRate = speed;
  range.max = String(Math.max(1, Math.floor(S.dur)));
  drawChapters(); draw(); drawSave(); session();
  if (auto) play();
}
function notice(kind) {
  clearTimeout(pollTimer);
  if (S.state === 'ready') remember();
  S.state = kind;
  hush();
  shut(); draw();
}
/* the sound stops and the stream is let go */
function hush() { A.pause(); A.removeAttribute('src'); A.load(); }
/* the Book that was playing is put down: its place is kept and sent */
function leave() {
  clearTimeout(pollTimer);
  if (S.state === 'ready') { remember(); push(S.item, ''); }
}
/* silent: the Book is put down and its place neither kept nor sent */
function quit(silent) {
  if (silent) clearTimeout(pollTimer); else leave();
  shut();
  turn++;
  S = blank(); M = null;
  hush();
  P.hidden = true; document.body.classList.remove('listening');
  if (navigator.mediaSession) { try { navigator.mediaSession.metadata = null; navigator.mediaSession.playbackState = 'none'; } catch (e) { /* not kept by this browser */ } }
}

/* ───────── playing ───────── */
function play() {
  if (S.state !== 'ready') return;
  // a browser may refuse to start sound by itself: the Play button is then the way in
  const p = A.play(); if (p && p.catch) p.catch(() => drawKeys());
}
function seekTo(t, quiet) {
  if (S.state !== 'ready') return;
  t = Math.max(0, Math.min(S.dur ? S.dur - .25 : t, t));
  S.pos = t;
  // a place taken from the hub is where the Book now stands; one the Reader chose is theirs to keep
  if (quiet) { if (!S.moved) S.from = t; } else S.moved = true;
  if (A.readyState > 0) { S.want = null; try { A.currentTime = t; } catch (e) { S.want = t; } } else S.want = t;
  // a timer set to the end of the chapter follows the Reader to the chapter they moved to
  if (S.sleep === 'end') { const cs = chapters(), n = chapterAt(t); S.sleepEnd = n >= 0 && cs[n].end ? cs[n].end : S.dur; }
  if (!quiet) remember();
  drawTime(); place();
}
const skip = by => seekTo(S.pos + by);
function setSleep(kind) {
  const cs = chapters(), n = chapterAt(S.pos);
  S.sleep = kind;
  S.sleepAt = +kind ? Date.now() + kind * 60000 : 0;
  S.sleepEnd = kind === 'end' ? (n >= 0 && cs[n].end ? cs[n].end : S.dur) : 0;
  drawSets(); drawTime();
}
function setSpeed(v) {
  speed = v; mem.set('hoard.listen.speed:' + who, String(v));
  A.defaultPlaybackRate = A.playbackRate = v;
  drawSets(); place();
}

A.addEventListener('loadedmetadata', () => {
  if (S.want === null) return;
  if (Math.abs(A.currentTime - S.want) > 1.5) { try { A.currentTime = S.want; } catch (e) { /* it plays from where it can */ } }
  S.want = null;
});
A.addEventListener('timeupdate', () => {
  if (S.state !== 'ready' || S.want !== null || S.drag || A.seeking) return;
  // time that moves is sound that plays, whatever the browser last said about waiting
  if (!A.paused && A.currentTime > S.pos) S.buffering = false;
  S.pos = A.currentTime;
  const now = Date.now();
  // the timer goes by the clock on the wall, so a slower or faster reading speed does not stretch it
  if ((S.sleepAt && now >= S.sleepAt) || (S.sleepEnd && S.pos >= S.sleepEnd - .3)) { setSleep('off'); A.pause(); }
  if (!A.paused && now - S.kept > 5000) remember();
  if (!A.paused && now - S.sent > 60000) { S.sent = now; push(S.item, ''); }
  drawTime();
});
A.addEventListener('play', () => { S.sent = Date.now(); drawKeys(); place(); });
A.addEventListener('playing', () => { S.again = false; S.buffering = false; drawKeys(); drawTime(); });
A.addEventListener('waiting', () => { S.buffering = true; drawTime(); });
A.addEventListener('pause', () => {
  S.buffering = false; drawKeys(); place();
  if (S.state !== 'ready' || A.ended) return;
  remember(); push(S.item, '');
});
A.addEventListener('ended', () => {
  if (S.state !== 'ready') return;
  S.pos = S.dur; setSleep('off'); remember(true); push(S.item, '');
  drawKeys(); drawTime();
});
A.addEventListener('seeked', place);
A.addEventListener('ratechange', place);
A.addEventListener('error', async () => {
  if (S.state !== 'ready' || !A.getAttribute('src')) return;
  const item = S.item, was = !A.paused;
  remember();
  // why did the stream stop? Ask the hub something small and see who answers
  asking = null; await hello();
  if (S.item !== item || S.state !== 'ready') return;
  // the connection or the sign-in went while a stream was playing: a Saved copy takes over
  const kept = SV && SV.peek(item);
  if (hub !== 'on' && kept && kept.complete && !S.saved) { S.state = 'loading'; draw(); return load(was); }
  if (hub === 'lapsed') return notice('signin');
  if (hub === 'away') return notice('offline');
  // the Book's files may have changed under it: open it once more before giving up
  if (!S.again) { S.again = true; S.state = 'loading'; draw(); return load(was); }
  notice('stopped');
});

/* ───────── lock screen, headphones, the car ───────── */
function session() {
  const ms = navigator.mediaSession; if (!ms || !M) return;
  try { ms.metadata = new MediaMetadata({ title: M.title || '', artist: M.author || '', artwork: M.cover ? [{ src: M.cover }] : [] }); } catch (e) { /* no lock-screen card on this browser */ }
  const on = (name, f) => { try { ms.setActionHandler(name, f); } catch (e) { /* this browser has no such button */ } };
  on('play', play);
  on('pause', () => A.pause());
  on('seekto', d => { if (d && typeof d.seekTime === 'number') seekTo(d.seekTime); });
  on('seekforward', () => skip(FORWARD)); on('nexttrack', () => skip(FORWARD));
  on('seekbackward', () => skip(-BACK)); on('previoustrack', () => skip(-BACK));
}
function place() {
  const ms = navigator.mediaSession; if (!ms || S.state !== 'ready') return;
  try {
    ms.playbackState = A.paused ? 'paused' : 'playing';
    if (S.dur > 0 && ms.setPositionState) ms.setPositionState({ duration: S.dur, playbackRate: A.playbackRate || 1, position: Math.max(0, Math.min(S.pos, S.dur)) });
  } catch (e) { /* the place is still shown in the app */ }
}

/* ───────── drawing ───────── */
const SAY = {
  loading: ['Opening…'],
  joining: ['Getting this Book ready to play…'],
  busy: ['Busy getting other Books ready. Trying again shortly…'],
  unsupported: ['This Book can’t play here yet.', 'abs'],
  failed: ['This Book couldn’t be made ready to play.', 'abs'],
  none: ['Couldn’t find this Book to play.', 'abs'],
  account: ['Listen isn’t set up for you yet.', 'abs'],
  service: ['Audiobookshelf isn’t answering.', 'again'],
  offline: ['You’re offline, and this Book isn’t Saved here.', 'again'],
  stopped: ['Playback stopped.', 'again'],
  signin: ['Sign in again to keep listening.', 'signin']
};
function cover(box) {
  const old = $('img', box); if (old) old.remove();
  if (!M || !M.cover) return;
  const im = new Image(); im.alt = ''; im.decoding = 'async';
  im.addEventListener('error', () => im.remove());
  im.src = M.cover; box.appendChild(im);
}
function draw() {
  P.dataset.state = S.state;
  $$('.l-t').forEach(e => { e.textContent = S.title; });
  const ready = S.state === 'ready';
  $('.l-open').setAttribute('aria-label', 'Open the player' + (S.title ? ': ' + S.title : ''));
  if (!ready) {
    const [words, does] = SAY[S.state] || [''];
    $('.l-say').textContent = words;
    $('.l-do').innerHTML = does === 'abs' && S.href ? `<a class="l-bn" href="${esc(S.href)}" rel="noreferrer">Open in Audiobookshelf</a>`
      : does === 'again' ? '<button class="l-bn" type="button" data-l="again">Try again</button>'
        : does === 'signin' ? '<a class="l-bn gold" href="/">Sign in again</a>' : '';
    return;
  }
  $('.l-by').textContent = M.author || '';
  $$('.l-cv').forEach(cover);
  drawSets(); drawKeys(); drawTime();
}
function drawKeys() {
  const on = S.state === 'ready' && !A.paused && !A.ended;
  $$('.l-play').forEach(b => {
    if (b.dataset.on === String(on)) return;
    b.dataset.on = String(on); b.innerHTML = on ? ICON.pause : ICON.play; b.setAttribute('aria-label', on ? 'Pause' : 'Play');
  });
}
function drawTime() {
  if (S.state !== 'ready') return;
  const d = S.dur || 1, t = Math.max(0, Math.min(S.pos, d)), cs = chapters(), n = chapterAt(t);
  const left = clock(d - t) + ' left', name = n >= 0 ? cs[n].title || 'Chapter ' + (n + 1) : '';
  $('.l-sub').textContent = S.buffering ? 'Loading…' : left + (name ? ' · ' + name : '');
  $('.l-ch').textContent = name;
  $('.l-now').textContent = clock(t); $('.l-left').textContent = '−' + clock(d - t);
  $('.l-line').style.setProperty('--p', (t / d).toFixed(4));
  if (!S.drag) range.value = String(Math.floor(t));
  range.style.setProperty('--p', (100 * t / d).toFixed(2) + '%');
  range.setAttribute('aria-valuetext', spoken(t).trim() + ' of ' + spoken(d).trim());
  const lab = $('#l-sleep');
  lab.textContent = 'Sleep timer' + (S.sleepAt ? ' · ' + clock(Math.max(0, (S.sleepAt - Date.now()) / 1000)) + ' left' : S.sleepEnd ? ' · ' + clock(Math.max(0, S.sleepEnd - t)) + ' left' : '');
  if (n !== chapter) {
    chapter = n;
    $$('.l-chs button').forEach((b, i) => { if (i === n) b.setAttribute('aria-current', 'true'); else b.removeAttribute('aria-current'); });
  }
}
function drawSets() {
  $$('[data-speed]').forEach(b => b.setAttribute('aria-pressed', String(+b.dataset.speed === speed)));
  $$('[data-sleep]').forEach(b => b.setAttribute('aria-pressed', String(b.dataset.sleep === S.sleep)));
}
function drawChapters() {
  const cs = chapters();
  $('.l-chap').hidden = cs.length < 2;
  $('.l-chs').innerHTML = cs.map((c, i) => `<li><button type="button" data-ch="${i}"><span class="n">${i + 1}</span><span class="t">${esc(c.title || 'Chapter ' + (i + 1))}</span><span class="s">${clock(c.start)}</span></button></li>`).join('');
}

/* ───────── Save for offline ───────── */
const WHY = { wait: 'Saving waits for a connection', held: 'Saving stopped', signin: 'Sign in again to go on saving', room: 'Not enough room on this device', error: 'Couldn’t save this Book', lost: 'Part of the Saved copy is missing' };
const STALE = 'The Saved copy is out of date';
let refused = '';
function drawSave(said) {
  const box = $('.l-save');
  if (!SV || S.state !== 'ready' || !M || !M.stream || !M.stream.size) { box.hidden = true; return; }
  const k = SV.peek(S.item), size = k ? k.size : M.stream.size;
  let live = said || '';
  // a whole copy of files that have since changed: the hub's stream is playing, and the copy can only be removed
  const stale = k && k.complete && !S.saved && M.stream.etag && k.etag !== M.stream.etag;
  const mode = stale ? 'stale' : k && k.complete ? 'saved' : k && k.saving ? 'saving' : k ? 'stopped:' + k.why : 'none:' + refused;
  if (box.dataset.mode !== mode) {
    const had = box.contains(document.activeElement);
    box.dataset.mode = mode;
    box.innerHTML = mode === 'saved' ? '<p><b>Saved</b> · <span class="l-sz"></span></p><button class="l-bn" type="button" data-l="unsave">Remove</button>'
      : stale ? `<p>${STALE} · <span class="l-sz"></span></p><button class="l-bn" type="button" data-l="unsave">Remove</button>`
      : mode === 'saving' ? '<p>Saving · <span class="l-sz"></span></p><button class="l-bn" type="button" data-l="hold">Stop</button><i class="l-meter"><b></b></i>'
        : k ? `<p>${WHY[k.why] || WHY.held} · <span class="l-sz"></span></p><button class="l-bn" type="button" data-l="save">Resume</button><button class="l-bn" type="button" data-l="unsave">Remove</button><i class="l-meter"><b></b></i>`
          : `<p>${refused ? esc(refused) : '<span class="l-sz"></span>'}</p><button class="l-bn" type="button" data-l="save">Save for offline</button>`;
    if (had) { const b = $('button', box); if (b) b.focus({ preventScroll: true }); }
    if (!live) live = mode === 'saved' ? 'Saved' : stale ? STALE : mode.startsWith('stopped') ? WHY[k.why] || '' : '';
  }
  if (live) $('.l-live').textContent = live;
  box.hidden = false;
  const sz = $('.l-sz', box), meter = $('.l-meter b', box);
  if (sz) sz.textContent = k && !k.complete ? bytes(k.bytes) + ' of ' + bytes(size) : bytes(size);
  if (meter) meter.style.setProperty('--p', (k ? k.bytes / size : 0).toFixed(4));
}
async function saveBook() {
  if (!SV || !M) return;
  refused = '';
  const r = await SV.save(M);
  if (!r.ok && r.why === 'room') refused = `Not enough room on this device. This Book needs ${bytes(r.need)} and ${bytes(r.free)} is free.`;
  else if (!r.ok) refused = WHY.error + '.';
  drawSave(refused);
}
document.addEventListener('hoard:saved', e => { if (e.detail && e.detail.item === S.item) drawSave(); });
/* A Listen control on the bookcase says when its Book is Saved: offline, that is
   the Book that still opens. The bookcase redraws its controls, so they are
   looked over again whenever it does. */
function markSaved() {
  document.querySelectorAll('a[data-listen]').forEach(a => {
    const k = SV.peek(a.dataset.listen), on = !!(k && k.complete);
    if (on === a.hasAttribute('data-saved')) return;
    const name = a.getAttribute('aria-label');
    a.toggleAttribute('data-saved', on);
    if (name) a.setAttribute('aria-label', on ? name + ', Saved' : name.replace(/, Saved$/, ''));
  });
}
if (SV) {
  SV.ready.then(markSaved);
  document.addEventListener('hoard:saved', markSaved);
  const redrawn = new MutationObserver(markSaved);
  [C, PULL].forEach(e => { if (e) redrawn.observe(e, { childList: true, subtree: true }); });
}

/* ───────── the sheet ───────── */
const isOpen = () => P.classList.contains('open');
function unfold() {
  if (S.state !== 'ready' || isOpen()) return;
  P.classList.add('open'); sheet.setAttribute('aria-hidden', 'false'); $('.l-open').setAttribute('aria-expanded', 'true');
  // the bookcase behind the sheet takes no taps and no keys while it is open
  C.inert = bar.inert = true; if (PULL) PULL.inert = true;
  sheet.scrollTop = 0;
  $('.l-head .l-ib').focus({ preventScroll: true });
}
function shut() {
  if (!isOpen()) return;
  const inside = sheet.contains(document.activeElement);
  P.classList.remove('open'); sheet.setAttribute('aria-hidden', 'true'); $('.l-open').setAttribute('aria-expanded', 'false');
  C.inert = bar.inert = false; if (PULL) PULL.inert = false;
  if (inside && !P.hidden) $('.l-open').focus({ preventScroll: true });
}

/* ───────── taps and keys ───────── */
// Listen on the bookcase is taken here, before the link is followed
document.addEventListener('click', e => {
  const a = e.target.closest && e.target.closest('a[data-listen]');
  if (!a || hub === 'off' || !ITEM.test(a.dataset.listen)) return;
  if (e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
  e.preventDefault(); e.stopPropagation();
  const pulled = a.closest('#pull'), title = pulled ? ($('h2', pulled) || {}).textContent : (a.getAttribute('aria-label') || '').replace(/^Listen /, '').replace(/, Saved$/, '');
  // a Book pulled off the shelf goes back, as it does when the Reader taps beside it
  const veil = document.getElementById('veil'); if (pulled && veil) veil.click();
  open(a.dataset.listen, a.href, title);
}, true);
P.addEventListener('click', e => {
  const t = e.target.closest('[data-l],[data-speed],[data-sleep],[data-ch]'); if (!t) return;
  if (t.dataset.speed) return setSpeed(+t.dataset.speed);
  if (t.dataset.sleep) return setSleep(t.dataset.sleep);
  if (t.dataset.ch) { const c = chapters()[+t.dataset.ch]; if (c) { seekTo(c.start); play(); } return; }
  switch (t.dataset.l) {
    case 'open': return unfold();
    case 'shut': return shut();
    case 'quit': return quit();
    case 'toggle': return A.paused || A.ended ? play() : A.pause();
    case 'back': return skip(-BACK);
    case 'fwd': return skip(FORWARD);
    case 'again': S.state = 'loading'; draw(); return load(true);
    case 'save': return saveBook();
    case 'hold': return SV && SV.stop(S.item);
    case 'unsave': refused = ''; return SV && SV.remove(S.item).then(() => drawSave('Removed'));
  }
});
range.addEventListener('input', () => {
  // while the Reader drags, the numbers follow the thumb; the sound follows when they let go
  S.drag = true; S.pos = +range.value; drawTime();
});
range.addEventListener('change', () => { S.drag = false; seekTo(+range.value); });
document.addEventListener('keydown', e => {
  if (!isOpen()) return;
  // the bookcase's own keys (type to search, Escape) wait while the sheet is open
  e.stopPropagation();
  if (e.key === 'Escape') { e.preventDefault(); shut(); }
}, true);

/* ───────── hidden, back, gone, online ───────── */
document.addEventListener('visibilitychange', async () => {
  if (document.hidden) { if (S.state === 'ready') { remember(); push(S.item, 'keep'); } return; }
  if (S.state === 'ready') remember();
  flush();
  // back from somewhere else: if the Reader listened on another device meanwhile, take up that place
  if (S.state !== 'ready' || !A.paused || hub !== 'on') return;
  const item = S.item, r = await ask('/api/listen/' + encodeURIComponent(item));
  if (S.item !== item || S.state !== 'ready' || !A.paused) return;
  if (r.lapsed) return signedOut();
  const m = r.ok && r.body, local = POS[item], at = m && +m.updated || 0;
  if (m && typeof m.position === 'number' && (!local || hubLater(local, at, skewOf(m))) && Math.abs(m.position - S.pos) > 1) {
    POS[item] = { p: m.position, d: S.dur, t: at, h: at, f: m.finished ? 1 : 0, u: 0 }; keepPos();
    seekTo(m.position, true);
  }
});
addEventListener('pagehide', () => { if (S.state === 'ready') { remember(); push(S.item, 'beacon'); } });
addEventListener('online', async () => {
  if (hub !== 'on') await hello();
  flush();
  if (S.state === 'offline') { S.state = 'loading'; draw(); load(false); }
});

hello().then(flush);
})();
