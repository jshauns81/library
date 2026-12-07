#!/usr/bin/env node
// A stand-in hub for the player and Save for offline. TEST ONLY.
//
// It serves the real page assets from hub/app/assets, the real case.html with
// a made-up bookcase of synthetic Books, and the Listen routes of the hub as
// the page expects them: /api/listen, the Listen manifest, a stream that
// answers byte ranges, and progress. The audio is a quiet tone generated at
// start, so no recording is kept in the repository. It has no dependencies.
//
// Usage:
//   node scripts/listen-stand-in.js [port]        (default 19210, loopback only)
//
// Switches for a test, all GET and all under /stand-in/:
//   log                      everything asked of the Listen routes, as JSON
//   set?reset=1              forget progress, the log and every switch below
//   set?slow=<ms>            wait this long before each stream answer
//   set?lapsed=1|0           answer as the sign-on does once a session has ended
//   set?rotate=1             change the token, as a hub restart used to
//   set?elsewhere=<seconds>  the Reader listened to this place on another device
const http = require('http');
const fs = require('fs');
const path = require('path');
const crypto = require('crypto');

const APP = path.join(__dirname, '..', 'hub', 'app');
const TYPES = { '.css': 'text/css; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.png': 'image/png', '.webmanifest': 'application/manifest+json', '.webp': 'image/webp', '.woff2': 'font/woff2' };
// the page runs under the hub's own policy, so a script or style the hub would block is blocked here too
const CSP = (/contentSecurityPolicy = "([^"]+)"/.exec(fs.readFileSync(path.join(APP, 'server.go'), 'utf8')) || [])[1];
if (!CSP) throw new Error('could not read the content security policy from server.go');
const ITEM = /^[A-Za-z0-9_-]+$/;
const ELSEWHERE = '/stand-in/audiobookshelf/';

/* ───────── the audio: a quiet tone, 8 kHz mono 16-bit ───────── */
function tone(seconds) {
  const rate = 8000, n = rate * seconds, wav = Buffer.alloc(44 + n * 2);
  wav.write('RIFF', 0); wav.writeUInt32LE(36 + n * 2, 4); wav.write('WAVEfmt ', 8);
  wav.writeUInt32LE(16, 16); wav.writeUInt16LE(1, 20); wav.writeUInt16LE(1, 22);
  wav.writeUInt32LE(rate, 24); wav.writeUInt32LE(rate * 2, 28); wav.writeUInt16LE(2, 32); wav.writeUInt16LE(16, 34);
  wav.write('data', 36); wav.writeUInt32LE(n * 2, 40);
  for (let i = 0; i < n; i++) wav.writeInt16LE(Math.round(900 * Math.sin(2 * Math.PI * 220 * i / rate)), 44 + i * 2);
  return wav;
}
const etagOf = buf => crypto.createHash('sha256').update(buf).digest('hex').slice(0, 16);

/* ───────── synthetic Books ───────── */
const chaptersOf = (names, each) => names.map((title, i) => ({ start: i * each, end: (i + 1) * each, title }));
function library() {
  const long = tone(600), short = tone(90);
  return {
    'item-ready': { title: 'Ember Tide', author: 'Mara Example', cover: '/covers/cabs:item-ready', audio: long, duration: 600, position: 240,
      chapters: chaptersOf(['The Tide Table', 'A Lamp in the Reeds', 'Salt and Ash', 'The Ferryman’s Ledger', 'What the Water Kept'], 120) },
    'item-joining': { title: 'Glass Orchard', author: 'Mara Example', cover: '/covers/cabs:item-joining', audio: short, duration: 90, position: 0, joining: 2,
      chapters: chaptersOf(['Grafting', 'First Frost', 'The Glasshouse'], 30) },
    'item-multi': { title: 'The Quiet Meridian', author: 'Mara Example', cover: '/covers/cabs:item-multi', state: 'unsupported', reason: 'several_files', duration: 5400 },
    'item-failed': { title: 'A Harbour of Bells', author: 'Mara Example', cover: '/covers/cabs:item-failed', state: 'failed', reason: 'join', duration: 4200 },
    // its cover is named, as the hub names every cover, but there is none to serve
    'item-short': { title: 'Small Hours', author: 'Ines Sample', cover: '/covers/cabs:item-short', audio: short, duration: 90, position: 0, chapters: [] }
  };
}
function bookcase(origin) {
  const abs = id => origin + ELSEWHERE + id;
  const book = (id, title, more) => Object.assign({ id, title, st: title, author: 'Mara Example', e: 'no', a: 'no', v: id.length + title.length }, more);
  const books = [
    book('b1', 'The Salt Lantern', { num: '1', of: 6, series: 's1', e: 'have', a: 'have', finished: true, pages: 412 }),
    book('b2', 'Ember Tide', { num: '2', of: 6, series: 's1', e: 'have', a: 'have', reading: 40, lead: 'a', pages: 388, cover: '/covers/cabs:item-ready', listen: abs('item-ready'), read: abs('ebook-2'), play: 'item-ready' }),
    book('b3', 'Glass Orchard', { num: '3', of: 6, series: 's1', a: 'have', pages: 440, cover: '/covers/cabs:item-joining', listen: abs('item-joining'), play: 'item-joining' }),
    book('b4', 'The Quiet Meridian', { num: '4', of: 6, series: 's1', a: 'have', pages: 520, cover: '/covers/cabs:item-multi', listen: abs('item-multi'), play: 'item-multi' }),
    book('b5', 'A Harbour of Bells', { num: '5', of: 6, series: 's1', a: 'have', pages: 366, cover: '/covers/cabs:item-failed', listen: abs('item-failed'), play: 'item-failed' }),
    // a Book the hub does not play itself: Listen stays the link it was
    book('b6', 'Winter Ledger', { num: '6', of: 6, series: 's1', a: 'have', pages: 298, listen: abs('item-link') }),
    book('b7', 'Small Hours', { author: 'Ines Sample', a: 'have', pages: 180, listen: abs('item-short'), play: 'item-short' }),
    book('b8', 'The Cartographer’s Niece', { author: 'Ines Sample', e: 'have', pages: 350, read: abs('ebook-8') }),
    // a copy this Reader cannot open: the hub answers 404 and Listen falls back to the link
    book('b10', 'The Borrowed Atlas', { author: 'Tomas Placeholder', a: 'have', pages: 310, listen: abs('item-gone'), play: 'item-gone' }),
    book('b9', 'North of Nowhere', { author: 'Tomas Placeholder', e: 'have', a: 'no', pages: 260, read: abs('ebook-9') })
  ];
  return {
    books: Object.fromEntries(books.map(b => [b.id, b])),
    shelves: [{ id: 's1', name: 'The Lantern Road', style: 1, books: ['b1', 'b2', 'b3', 'b4', 'b5', 'b6'] }, { id: 'loose', style: -1, books: ['b7', 'b8', 'b9', 'b10'] }],
    pile: [{ id: 'b1', title: 'The Salt Lantern', style: 1, v: 3 }], pileTotal: 1, current: 'b2', admin: false, find: false, down: []
  };
}
const attr = s => String(s).replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));
/* the real case.html, with the template's blanks filled the way the hub fills them */
function casePage(origin, csrf) {
  let html = fs.readFileSync(path.join(APP, 'case.html'), 'utf8');
  html = html.replace(/^\{\{define "case"\}\}/, '').replace(/\{\{end\}\}\s*$/, '');
  html = html.replace(/<noscript>[\s\S]*?<\/noscript>\n?/, '');
  html = html.replace(/\{\{asset "([^"]+)"\}\}/g, '/assets/$1');
  html = html.replace('{{.Version}}', 'stand-in').replace('{{.CSRF}}', attr(csrf)).replace('{{.JSON}}', attr(JSON.stringify(bookcase(origin))));
  if (/\{\{/.test(html)) throw new Error('case.html has a template action the stand-in does not fill');
  // the shell registers the service worker on the real page; here a stand-in does, so Save for offline can be tried
  return html.replace('</head>', '<script src="/stand-in/register.js" defer></script>\n</head>');
}
const REGISTER = "if ('serviceWorker' in navigator) navigator.serviceWorker.register('/assets/sw.js', { scope: '/', updateViaCache: 'none' });\n";
const coverArt = n => `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 400 600"><rect width="400" height="600" fill="hsl(${(n * 67) % 360} 38% 30%)"/><rect x="28" y="28" width="344" height="544" fill="none" stroke="hsl(${(n * 67) % 360} 45% 72%)" stroke-width="5"/><circle cx="200" cy="250" r="${60 + n * 7}" fill="hsl(${(n * 67 + 40) % 360} 55% 62%)"/></svg>`;

function start(port = 19210, host = '127.0.0.1') {
  const books = library();
  let st;
  const reset = () => { st = { csrf: crypto.randomBytes(12).toString('hex'), slow: 0, lapsed: false, log: [], progress: {}, joins: {} }; };
  reset();
  const origin = `http://${host}:${port}`;

  const head = (res, code, type, more) => res.writeHead(code, Object.assign({
    'Cache-Control': 'no-store', 'Content-Security-Policy': CSP, 'X-Content-Type-Options': 'nosniff', 'Referrer-Policy': 'no-referrer', 'Content-Type': type
  }, more));
  const text = (res, code, body, type = 'text/plain') => { head(res, code, type, { 'Content-Length': Buffer.byteLength(body) }); res.end(body); };
  const json = (res, code, body, more) => { const b = JSON.stringify(body); head(res, code, 'application/json', Object.assign({ 'Content-Length': Buffer.byteLength(b) }, more)); res.end(b); };
  const fail = (res, code, error, more) => json(res, code, { error }, more);

  function manifest(item) {
    const b = books[item], held = st.progress[item] || { position: b.position || 0, updated: 1765000000000, finished: false };
    const m = { item, title: b.title, author: b.author, cover: b.cover, duration: b.duration, chapters: b.chapters || [], position: held.position, finished: held.finished, updated: held.updated, csrf: st.csrf };
    if (b.state) m.stream = { state: b.state, reason: b.reason };
    else if (b.joining && (st.joins[item] = (st.joins[item] || 0) + 1) <= b.joining) { const etag = etagOf(b.audio); m.stream = { state: 'joining', url: `/api/listen/${item}/stream?v=${etag}`, type: 'audio/wav', etag }; }
    else { const etag = etagOf(b.audio); m.stream = { state: 'ready', url: `/api/listen/${item}/stream?v=${etag}`, size: b.audio.length, type: 'audio/wav', etag }; }
    return m;
  }
  function stream(req, res, item, url) {
    const b = books[item], audio = b.audio, size = audio.length, etag = etagOf(audio);
    const range = req.headers.range || '', entry = { route: 'stream', item, range };
    st.log.push(entry);
    const slow = st.slow;
    if (slow) return void setTimeout(() => { if (!res.destroyed) answer(); }, slow);
    answer();
    function answer() {
      const done = (code, more, body) => { entry.status = code; head(res, code, 'audio/wav', Object.assign({ 'Accept-Ranges': 'bytes', 'ETag': `"${etag}"`, 'Cache-Control': 'private, no-store' }, more)); res.end(body); };
      if (url.searchParams.get('v') !== etag) { entry.status = 409; return fail(res, 409, 'changed'); }
      const m = /^bytes=(\d*)-(\d*)$/.exec(range.trim()), ifRange = req.headers['if-range'];
      // several ranges, or an If-Range that does not match, get the whole Book
      if (!m || (!m[1] && !m[2]) || (ifRange && ifRange !== `"${etag}"`)) return done(200, { 'Content-Length': size }, audio);
      let a, z;
      if (m[1]) { a = +m[1]; z = m[2] ? Math.min(+m[2], size - 1) : size - 1; } else { a = Math.max(0, size - +m[2]); z = size - 1; }
      if (a >= size || a > z) return done(416, { 'Content-Range': `bytes */${size}`, 'Content-Length': 0 });
      done(206, { 'Content-Range': `bytes ${a}-${z}/${size}`, 'Content-Length': z - a + 1 }, audio.subarray(a, z + 1));
    }
  }
  function progress(req, res, item) {
    let raw = '', over = false;
    req.on('data', c => { raw += c; if (raw.length > 4096) over = true; });
    req.on('end', () => {
      const f = new URLSearchParams(raw), entry = { route: 'progress', item, accept: req.headers.accept || '', position: +f.get('position'), duration: +f.get('duration'), at: +f.get('at'), finished: f.get('finished') };
      st.log.push(entry);
      // what the hub's validPost asks of a POST: a form, from this origin, with the token
      const ok = !over && /^application\/x-www-form-urlencoded\b/.test(req.headers['content-type'] || '') && req.headers.origin === origin && f.get('csrf') === st.csrf;
      if (!ok) { entry.status = 403; return text(res, 403, 'forbidden'); }
      const fields = Number.isFinite(entry.position) && Number.isFinite(entry.duration) && entry.at > 0 && /^[01]$/.test(entry.finished || '');
      if (!fields) { entry.status = 400; return fail(res, 400, 'invalid'); }
      const held = st.progress[item];
      // the newer place wins: a device that was offline does not undo listening done since
      if (held && held.updated > entry.at) { entry.status = 200; entry.applied = false; return json(res, 200, { applied: false, position: held.position, finished: held.finished, updated: held.updated }); }
      const now = Date.now();
      st.progress[item] = { position: entry.position, updated: now, finished: entry.finished === '1' };
      entry.status = 200; entry.applied = true;
      json(res, 200, { applied: true, position: entry.position, finished: entry.finished === '1', updated: now });
    });
  }

  const server = http.createServer((req, res) => {
    const url = new URL(req.url, origin), p = url.pathname;
    if (req.method !== 'GET' && req.method !== 'POST') return text(res, 501, 'unsupported method');

    if (p === '/stand-in/log') return json(res, 200, st.log);
    if (p === '/stand-in/set') {
      const q = url.searchParams;
      if (q.has('reset')) reset();
      if (q.has('slow')) st.slow = +q.get('slow') || 0;
      if (q.has('lapsed')) st.lapsed = q.get('lapsed') === '1';
      if (q.has('rotate')) st.csrf = crypto.randomBytes(12).toString('hex');
      if (q.has('elsewhere')) st.progress['item-ready'] = { position: +q.get('elsewhere'), updated: Date.now() + 1000, finished: false };
      return json(res, 200, { slow: st.slow, lapsed: st.lapsed });
    }
    if (p === '/stand-in/register.js') return text(res, 200, REGISTER, TYPES['.js']);
    if (p === '/stand-in/sign-on') return text(res, 200, '<!doctype html><title>Sign-on stand-in</title><p>Sign-on stand-in</p>', 'text/html; charset=utf-8');
    if (p.startsWith(ELSEWHERE)) return text(res, 200, '<!doctype html><title>Audiobookshelf stand-in</title><p id="elsewhere">Audiobookshelf stand-in</p>', 'text/html; charset=utf-8');

    if (p.startsWith('/assets/')) {
      const name = p.slice(8), type = TYPES[path.extname(name)];
      if (!/^[A-Za-z0-9._-]+$/.test(name) || !type || !fs.existsSync(path.join(APP, 'assets', name))) return text(res, 404, 'not found');
      const more = name === 'sw.js' ? { 'Cache-Control': 'no-cache', 'Service-Worker-Allowed': '/' } : {};
      const body = fs.readFileSync(path.join(APP, 'assets', name));
      head(res, 200, type, Object.assign({ 'Content-Length': body.length }, more));
      return res.end(body);
    }
    // a session that has ended: the sign-on answers every other request with a redirect to itself
    if (st.lapsed) { res.writeHead(302, { Location: '/stand-in/sign-on', 'Cache-Control': 'no-store' }); return res.end(); }

    if (p === '/' && req.method === 'GET') return text(res, 200, casePage(origin, st.csrf), 'text/html; charset=utf-8');
    if (p === '/api/case') return json(res, 200, bookcase(origin));
    const cover = /^\/covers\/cabs:([A-Za-z0-9_-]+)$/.exec(decodeURIComponent(p));
    if (cover) return cover[1] === 'item-short' || !books[cover[1]] ? text(res, 404, 'not found') : text(res, 200, coverArt(Object.keys(books).indexOf(cover[1]) + 2), 'image/svg+xml');
    if (p === '/api/listen') return json(res, 200, { enabled: true, reader: 'reader-one', csrf: st.csrf });

    const m = /^\/api\/listen\/([^/]+)(\/stream|\/progress)?$/.exec(p);
    if (m) {
      const item = m[1], b = ITEM.test(item) && books[item];
      if (!b) return fail(res, 404, 'not_found');
      if (!m[2] && req.method === 'GET') { const answer = manifest(item); st.log.push({ route: 'manifest', item, state: answer.stream.state }); return json(res, 200, answer); }
      if (m[2] === '/stream' && req.method === 'GET') {
        if (!b.audio) return b.state === 'failed' ? fail(res, 502, 'service') : fail(res, 404, 'unsupported');
        return stream(req, res, item, url);
      }
      if (m[2] === '/progress' && req.method === 'POST') return progress(req, res, item);
    }
    text(res, 404, 'not found');
  });
  // log: what was asked so far, for a test that has stopped the server and cannot ask it
  return new Promise((ok, no) => { server.once('error', no); server.listen(port, host, () => ok({ server, origin, log: () => st.log.slice() })); });
}

module.exports = { start };
if (require.main === module) {
  start(+process.argv[2] || 19210).then(s => console.log(`listen stand-in on ${s.origin}/ (TEST ONLY; Ctrl-C stops it)`), e => { console.error(String(e)); process.exit(1); });
}
