#!/usr/bin/env node
// A stand-in hub for the app's own reader and its Save for offline. TEST ONLY.
//
// It serves the real page assets from hub/app/assets, the real case.html with
// a made-up bookcase of synthetic Books, and the Read routes of the hub as the
// page expects them: /api/read, a Book's manifest, its files and its place.
// Chapters go out in the shape the hub's sanitiser writes them, under the
// policies read from hub/app/read_routes.go, so a browser treats them as it
// will treat the hub's. The Book's text is made here, sentence by sentence,
// from a short list of words, and its one picture is drawn here, so nothing
// anybody wrote or drew is kept in the repository. It has no dependencies.
//
// One file, OEBPS/hostile.xhtml, is NOT what the sanitiser would write: it
// carries a script, an event handler, an inline style, a form, a frame and
// addresses on another origin. It is there to show, in a real browser, that
// the chapter policy and the sandbox hold even if the sanitiser were wrong.
// The other origin is a second listener on the next port, which answers
// nothing and writes down everything it is asked.
//
// Usage:
//   node scripts/read-stand-in.js [port]        (default 19550 and the port after it, loopback only)
//
// Switches for a test, all GET and all under /stand-in/:
//   log                      everything asked of the Read routes, as JSON
//   outside                  everything asked of the other origin, as JSON
//   set?reset=1              forget every place, the log and every switch below
//   set?lapsed=1|0           answer as the sign-on does once a session has ended
//   set?signon=1|0           answer with a sign-on page and status 200 where a session is needed
//   set?rotate=1             change the token, as a hub restart used to
//   set?elsewhere=<percent>  the Reader has just read to this place on another device
//   set?finished=1           the Reader has read The Lamp Road to the end
//   set?refuse=1|0           answer progress posts as a hub that cannot reach Grimmory
//   set?reader=<name>        who is signed in (default reader-one)
//   set?account=1|0          whether the hub keeps a Grimmory login for the Reader
//   set?enabled=1|0          whether the hub opens Books itself at all
//   set?changed=1|0          the files of The Lamp Road changed: another version
//   set?gone=1|0             The Lamp Road was taken off the Reader's shelves
//   set?lost=1|0             a 404 that is not the hub's answers for The Lamp Road, as a proxy gives
//   set?slow=<ms>            each file of a Book is this long in coming
//
// Progress follows the hub's rule. A post carries `age`, the milliseconds
// since the place was recorded on the device, and the stand-in orders places
// by its own clock. It answers applied:false only when it holds a place taken
// more than five seconds later that is more than half a percent away. The
// manifest carries `now`, the stand-in's clock.
const http = require('http');
const fs = require('fs');
const path = require('path');
const crypto = require('crypto');
const zlib = require('zlib');

const APP = path.join(__dirname, '..', 'hub', 'app');
const TYPES = { '.css': 'text/css; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.png': 'image/png', '.webmanifest': 'application/manifest+json', '.webp': 'image/webp', '.woff2': 'font/woff2' };
// the page and the chapters run under the hub's own policies, so what the hub would block is blocked here too
const policy = (file, name) => { const m = new RegExp(name + ' = "([^"]+)"').exec(fs.readFileSync(path.join(APP, file), 'utf8')); if (!m) throw new Error(`could not read ${name} from ${file}`); return m[1]; };
const CSP = policy('server.go', 'contentSecurityPolicy');
const CHAPTER = policy('read_routes.go', 'chapterPolicy');
const FILE = policy('read_routes.go', 'filePolicy');
// what the hub lets a browser do with a file it has kept
const KEEP = policy('read_routes.go', 'readFileCache');
const ELSEWHERE = '/stand-in/grimmory/';
const BOOK = '7';

/* ───────── the picture: four squares, drawn here ───────── */
function plate() {
  const w = 320, h = 200, raw = Buffer.alloc((w * 3 + 1) * h);
  const ink = [[226, 169, 31], [93, 58, 90], [38, 39, 45], [243, 234, 215]];
  for (let y = 0; y < h; y++) for (let x = 0; x < w; x++) {
    const c = ink[(x < w / 2 ? 0 : 1) + (y < h / 2 ? 0 : 2)], at = y * (w * 3 + 1) + 1 + x * 3;
    raw[at] = c[0]; raw[at + 1] = c[1]; raw[at + 2] = c[2];
  }
  const table = Array.from({ length: 256 }, (_, n) => { let c = n; for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1; return c >>> 0; });
  const crc = buf => { let c = 0xffffffff; for (const b of buf) c = table[(c ^ b) & 255] ^ (c >>> 8); return (c ^ 0xffffffff) >>> 0; };
  const chunk = (kind, data) => { const out = Buffer.alloc(12 + data.length); out.writeUInt32BE(data.length, 0); out.write(kind, 4); data.copy(out, 8); out.writeUInt32BE(crc(out.subarray(4, 8 + data.length)), 8 + data.length); return out; };
  const head = Buffer.alloc(13); head.writeUInt32BE(w, 0); head.writeUInt32BE(h, 4); head[8] = 8; head[9] = 2;
  return Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), chunk('IHDR', head), chunk('IDAT', zlib.deflateSync(raw)), chunk('IEND', Buffer.alloc(0))]);
}

/* ───────── the text: sentences put together from a short list of words ───────── */
const WHO = ['The lamplighter', 'A ferryman', 'The cartographer', 'An old gardener', 'The night clerk', 'A girl with a ledger', 'The bell founder', 'A stranger'];
const DID = ['counted', 'followed', 'set down', 'remembered', 'folded away', 'carried', 'looked for', 'measured'];
const WHAT = ['the lamps along the road', 'a map with no north', 'every bell in the harbour', 'the salt on the sill', 'a letter nobody sent', 'the last of the oil', 'a door in the orchard wall', 'the hours before the tide'];
const HOW = ['without a word', 'as the fog came in', 'before anyone woke', 'and wrote nothing down', 'twice, to be sure', 'by the light of one match', 'while the kettle sang', 'and did not look back'];
function prose(seed, paragraphs) {
  let n = seed;
  // the high bits: the low ones of this generator go round in a few steps
  const next = list => list[((n = (Math.imul(n, 1103515245) + 12345) >>> 0) >>> 16) % list.length];
  return Array.from({ length: paragraphs }, () => Array.from({ length: 4 + (n % 3) }, () => `${next(WHO)} ${next(DID)} ${next(WHAT)} ${next(HOW)}.`).join(' '));
}
const esc = s => String(s).replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));
const p = lines => lines.map(t => `<p>${esc(t)}</p>`).join('\n');

/* The files of The Lamp Road, as the hub would send each one. v is the version of the Book. */
function files(v, changed, OUTSIDE) {
  const dir = `/api/read/${BOOK}/file/OEBPS/`, at = name => `${dir}${name}?v=${v}`;
  const chapter = (title, body) => `<!doctype html>\n<html lang="en"><head><meta charset="utf-8"><meta name="color-scheme" content="light dark"><title>${esc(title)}</title>` +
    `<link rel="stylesheet" href="${at('style.css')}"><link rel="stylesheet" href="/assets/read-page.css?v=stand-in"></head><body>\n${body}\n</body></html>\n`;
  const one = prose(11, 30), two = prose(23, 44), three = prose(37, 26);
  return {
    'chapter-1.xhtml': { type: 'chapter', body: chapter('The Arrival', `<h1>The Arrival</h1>\n${p(one.slice(0, 3))}\n<p>The lamp turns up <a href="${at('chapter-2.xhtml')}#lamp">in the next chapter</a>, the notes are kept <a href="${at('notes.xhtml')}">at the back</a>, and a third place is <a>outside this Book</a>.</p>\n${p(one.slice(3))}${changed ? '\n<p>A line added since.</p>' : ''}`) },
    'chapter-2.xhtml': { type: 'chapter', body: chapter('The Lamp', `<h1>The Lamp</h1>\n${p(two.slice(0, 20))}\n<h2 id="lamp">What the lamp showed</h2>\n<p><img src="${at('images/plate.png')}" alt="Four squares"></p>\n${p(two.slice(20))}`) },
    'chapter-3.xhtml': { type: 'chapter', body: chapter('The Road', `<h1>The Road</h1>\n${p(three)}\n<p><a href="${at('hostile.xhtml')}">A page that should not be trusted</a></p>`) },
    'notes.xhtml': { type: 'chapter', body: chapter('Notes', `<h1>Notes</h1>\n${p(prose(5, 3))}\n<p><a href="${at('chapter-1.xhtml')}">Back to the beginning</a></p>`) },
    // what the sanitiser must never let through, sent anyway: the policy and the sandbox are the second wall
    'hostile.xhtml': { type: 'chapter', body: chapter('Hostile', `<h1 id="hostile">Hostile</h1>
<script>parent.document.title = 'ran'; document.title = 'ran'; window.ran = true;</script>
<script src="${OUTSIDE}/script.js"></script>
<p id="styled" style="position:fixed;top:0;left:0;color:rgb(255,0,0)">A line with a style of its own.</p>
<style>#styled{letter-spacing:9px}</style>
<p><img src="${OUTSIDE}/pixel.png" alt="" onerror="parent.document.title='ran'"><img src="data:image/gif;base64,R0lGODlhAQABAAAAACw=" alt=""></p>
<p><a id="lure" href="#hostile" onclick="parent.document.title='ran'">A link with a handler</a></p>
<form id="form" action="/api/read/${BOOK}/progress" method="post"><input name="csrf" value="x"><button id="send" type="submit">Send</button></form>
<iframe src="/"></iframe><object data="/"></object><embed src="/">
<link rel="stylesheet" href="${OUTSIDE}/style.css">
<meta http-equiv="refresh" content="0;url=${OUTSIDE}/">
${p(prose(3, 2))}
<p id="many">${Array.from({ length: 4000 }, (_, n) => `<a href="${at('chapter-1.xhtml')}">${n}</a>`).join(' ')}</p>`) },
    'style.css': { type: 'style', body: 'h1{font-size:1.7em;font-weight:normal;margin:1.2em 0 .8em}\nh2{font-size:1.25em;margin:1.6em 0 .6em}\np{margin:0;text-indent:1.4em}\nh1+p,h2+p{text-indent:0}\nbody{color:#000;font-family:fantasy;line-height:1.1}\n' },
    'images/plate.png': { type: 'image', body: plate() }
  };
}
const SPINE = ['chapter-1.xhtml', 'chapter-2.xhtml', 'chapter-3.xhtml'];
const TOC = [['Part One', 'chapter-1.xhtml', 0], ['The Arrival', 'chapter-1.xhtml', 1], ['The Lamp', 'chapter-2.xhtml', 1], ['What the lamp showed', 'chapter-2.xhtml#lamp', 2], ['Part Two', 'chapter-3.xhtml', 0], ['Notes', 'notes.xhtml', 0]];

function bookcase(origin) {
  const there = id => origin + ELSEWHERE + id;
  const book = (id, title, more) => Object.assign({ id, title, st: title, author: 'Mara Example', e: 'no', a: 'no', v: id.length + title.length }, more);
  const books = [
    book('b1', 'The Salt Lantern', { num: '1', of: 3, series: 's1', e: 'have', finished: true, pages: 412, read: there('book-1') }),
    book('b2', 'The Lamp Road', { num: '2', of: 3, series: 's1', e: 'have', reading: 12, lead: 'e', pages: 388, cover: `/covers/cgrimmory:${BOOK}`, read: there('book-7'), open: BOOK }),
    // held only as a PDF: the hub answers unsupported, and Read goes to Grimmory as it always did
    book('b3', 'Notes on a Paper Engine', { num: '3', of: 3, series: 's1', e: 'have', pages: 120, read: there('book-8'), open: '8' }),
    // a Book the hub names no record for: Read stays the link
    book('b4', 'Winter Ledger', { author: 'Ines Sample', e: 'have', pages: 298, read: there('book-4') }),
    book('b5', 'North of the Weir', { author: 'Tomas Placeholder', e: 'have', pages: 260, read: there('book-9'), open: '9' })
  ];
  return {
    books: Object.fromEntries(books.map(b => [b.id, b])),
    shelves: [{ id: 's1', name: 'The Lantern Road', style: 1, books: ['b1', 'b2', 'b3'] }, { id: 'loose', style: -1, books: ['b4', 'b5'] }],
    pile: [{ id: 'b1', title: 'The Salt Lantern', style: 1, v: 3 }], pileTotal: 1, current: 'b2', admin: false, find: false, down: []
  };
}
/* the real case.html, with the template's blanks filled the way the hub fills them */
function casePage(origin, csrf) {
  let html = fs.readFileSync(path.join(APP, 'case.html'), 'utf8');
  html = html.replace(/^\{\{define "case"\}\}/, '').replace(/\{\{end\}\}\s*$/, '');
  html = html.replace(/<noscript>[\s\S]*?<\/noscript>\n?/, '');
  html = html.replace(/\{\{asset "([^"]+)"\}\}/g, '/assets/$1');
  const view = bookcase(origin);
  html = html.replace('{{.Version}}', 'stand-in').replace('{{.CSRF}}', esc(csrf)).replace('{{.Admin}}', String(!!view.admin)).replace('{{.JSON}}', esc(JSON.stringify(view)));
  if (/\{\{/.test(html)) throw new Error('case.html has a template action the stand-in does not fill');
  return html;
}
const coverArt = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 400 600"><rect width="400" height="600" fill="hsl(38 38% 30%)"/><rect x="28" y="28" width="344" height="544" fill="none" stroke="hsl(38 45% 72%)" stroke-width="5"/><circle cx="200" cy="250" r="74" fill="hsl(44 70% 62%)"/></svg>`;

function start(port = 19550, host = '127.0.0.1') {
  let st;
  const reset = () => { st = { csrf: crypto.randomBytes(12).toString('hex'), lapsed: false, signon: false, log: [], place: null, refuse: false, reader: 'reader-one', account: true, enabled: true, changed: false, gone: false, lost: false, slow: 0 }; };
  reset();
  const origin = `http://${host}:${port}`, outside = `http://${host}:${port + 1}`, asked = [];
  const SIGN_ON = '<!doctype html><title>Sign-on stand-in</title><p id="sign-on">Sign-on stand-in</p>';
  const version = () => (st.changed ? 'b' : 'a').repeat(16);
  const book = () => files(version(), st.changed, outside);
  const sizes = held => SPINE.map(name => Math.max(1, Buffer.byteLength(held[name].body)));
  const percent = (held, n, f) => { const s = sizes(held), total = s.reduce((a, b) => a + b, 0); return Math.round((s.slice(0, n).reduce((a, b) => a + b, 0) + f * s[n]) / total * 1000) / 10; };
  /* a percentage of the whole Book, as a chapter and a fraction of it */
  function fromPercent(held, pc) {
    const s = sizes(held), total = s.reduce((a, b) => a + b, 0), through = pc / 100 * total;
    let n = 0, before = 0;
    while (n < s.length - 1 && through >= before + s[n]) { before += s[n]; n++; }
    return { href: 'OEBPS/' + SPINE[n], fraction: Math.round(Math.max(0, Math.min(1, (through - before) / s[n])) * 10000) / 10000, cfi: '', percent: pc };
  }

  const head = (res, code, type, more) => res.writeHead(code, Object.assign({
    'Cache-Control': 'no-store', 'Content-Security-Policy': CSP, 'X-Content-Type-Options': 'nosniff', 'Referrer-Policy': 'no-referrer', 'Content-Type': type
  }, more));
  const text = (res, code, body, type = 'text/plain', more) => { head(res, code, type, Object.assign({ 'Content-Length': Buffer.byteLength(body) }, more)); res.end(body); };
  const json = (res, code, body) => text(res, code, JSON.stringify(body), 'application/json');
  const fail = (res, code, error, more) => json(res, code, Object.assign({ error }, more));

  function manifest() {
    const held = book(), v = version(), url = name => `/api/read/${BOOK}/file/OEBPS/${name}?v=${v}`, size = name => Buffer.byteLength(held[name].body);
    const place = st.place || { href: 'OEBPS/chapter-1.xhtml', fraction: 0, cfi: '', percent: 0, finished: false, updated: 0 };
    return {
      book: BOOK, title: 'The Lamp Road', author: 'Mara Example', cover: `/covers/cgrimmory:${BOOK}`, format: 'epub', version: v,
      spine: SPINE.map(name => ({ href: 'OEBPS/' + name, size: size(name), url: url(name) })),
      toc: TOC.map(([label, href, depth]) => ({ label, href: 'OEBPS/' + href, depth })),
      files: Object.keys(held).filter(name => !SPINE.includes(name)).map(name => ({ size: size(name), url: url(name) })),
      place, now: Date.now(), csrf: st.csrf
    };
  }
  function file(req, res, name, url) {
    const held = book()[name], entry = { route: 'file', name };
    st.log.push(entry);
    if (!held) { entry.status = 404; return fail(res, 404, 'not_found'); }
    const asked = url.searchParams.get('v');
    if (asked && asked !== version()) { entry.status = 409; return fail(res, 409, 'changed'); }
    const type = held.type === 'chapter' ? 'text/html; charset=utf-8' : held.type === 'style' ? 'text/css; charset=utf-8' : 'image/png';
    const more = { 'Content-Security-Policy': held.type === 'chapter' ? CHAPTER : FILE, 'Cache-Control': asked ? KEEP : 'no-store' };
    // as the hub does: a file with the Book's version is confirmed by its tag, and not sent twice
    if (asked) {
      more.ETag = '"' + crypto.createHash('sha256').update(held.body).digest('hex').slice(0, 24) + '"';
      if ((req.headers['if-none-match'] || '').includes(more.ETag)) { entry.status = 304; res.writeHead(304, more); return res.end(); }
    }
    entry.status = 200;
    text(res, 200, held.body, type, more);
  }
  function progress(req, res) {
    let raw = '', over = false;
    req.on('data', c => { raw += c; if (raw.length > 4096) over = true; });
    req.on('end', () => {
      const f = new URLSearchParams(raw), held = book();
      const entry = { route: 'progress', href: f.get('href'), fraction: +f.get('fraction'), cfi: f.get('cfi'), percent: +f.get('percent'), age: /^\d+$/.test(f.get('age') || '') ? +f.get('age') : NaN, finished: f.get('finished') };
      st.log.push(entry);
      // what the hub's validPost asks of a POST: a form, from this origin, with the token
      const ok = !over && /^application\/x-www-form-urlencoded\b/.test(req.headers['content-type'] || '') && req.headers.origin === origin && f.get('csrf') === st.csrf;
      if (!ok) { entry.status = 403; return text(res, 403, 'forbidden'); }
      const n = SPINE.indexOf(String(entry.href).replace(/^OEBPS\//, ''));
      const fields = n >= 0 && entry.fraction >= 0 && entry.fraction <= 1 && entry.percent >= 0 && entry.percent <= 100 && !Number.isNaN(entry.age) &&
        /^[01]$/.test(entry.finished || '') && (entry.cfi === '' || /^epubcfi\([!-~]{1,500}\)$/.test(entry.cfi || ''));
      if (!fields) { entry.status = 400; return fail(res, 400, 'invalid'); }
      if (st.refuse) { entry.status = 502; return fail(res, 502, 'service'); }
      const now = Date.now(), recorded = now - entry.age, finished = entry.finished === '1', pc = finished ? 100 : percent(held, n, entry.fraction), was = st.place;
      const reopened = was && was.finished && !finished && pc <= .5;
      const newer = was && was.updated > recorded + 5000 && Math.abs(was.percent - pc) > .5;
      if (reopened || newer) { entry.status = 200; entry.applied = false; return json(res, 200, { applied: false, place: was, updated: was.updated }); }
      st.place = { href: entry.href, fraction: entry.fraction, cfi: entry.cfi, percent: pc, finished, updated: now };
      entry.status = 200; entry.applied = true;
      json(res, 200, { applied: true, place: st.place, updated: now });
    });
  }

  const server = http.createServer((req, res) => {
    const url = new URL(req.url, origin), at = url.pathname;
    if (req.method !== 'GET' && req.method !== 'POST') return text(res, 501, 'unsupported method');

    if (at === '/stand-in/log') return json(res, 200, st.log);
    if (at === '/stand-in/outside') return json(res, 200, asked);
    if (at === '/stand-in/set') {
      const q = url.searchParams;
      if (q.has('reset')) reset();
      if (q.has('rotate')) st.csrf = crypto.randomBytes(12).toString('hex');
      if (q.has('elsewhere')) st.place = Object.assign(fromPercent(book(), +q.get('elsewhere') || 0), { finished: false, updated: Date.now() });
      if (q.has('finished')) st.place = { href: 'OEBPS/chapter-3.xhtml', fraction: 1, cfi: '', percent: 100, finished: true, updated: Date.now() - 60000 };
      for (const name of ['lapsed', 'signon', 'refuse', 'changed', 'gone', 'lost']) if (q.has(name)) st[name] = q.get(name) === '1';
      if (q.has('slow')) st.slow = Math.max(0, Math.min(2000, +q.get('slow') || 0));
      for (const name of ['account', 'enabled']) if (q.has(name)) st[name] = q.get(name) !== '0';
      if (q.has('reader')) st.reader = q.get('reader') || 'reader-one';
      return json(res, 200, { ok: true });
    }
    if (at === '/stand-in/sign-on') return text(res, 200, SIGN_ON, 'text/html; charset=utf-8');
    if (at.startsWith(ELSEWHERE)) return text(res, 200, '<!doctype html><title>Grimmory stand-in</title><p id="elsewhere">Grimmory stand-in</p>', 'text/html; charset=utf-8');

    if (at.startsWith('/assets/')) {
      const name = at.slice(8), type = TYPES[path.extname(name)];
      if (!/^[A-Za-z0-9._-]+$/.test(name) || !type || !fs.existsSync(path.join(APP, 'assets', name))) return text(res, 404, 'not found');
      const more = name === 'sw.js' ? { 'Cache-Control': 'no-cache', 'Service-Worker-Allowed': '/' } : {};
      return text(res, 200, fs.readFileSync(path.join(APP, 'assets', name)), type, more);
    }
    // a sign-on that answers an ended session with its page and 200, not with a redirect
    if (st.signon) return text(res, 200, SIGN_ON, 'text/html; charset=utf-8');
    // a session that has ended: the sign-on answers every other request with a redirect to itself
    if (st.lapsed) { res.writeHead(302, { Location: '/stand-in/sign-on', 'Cache-Control': 'no-store' }); return res.end(); }

    if (at === '/' && req.method === 'GET') return text(res, 200, casePage(origin, st.csrf), 'text/html; charset=utf-8');
    if (at === '/api/case') return json(res, 200, bookcase(origin));
    if (decodeURIComponent(at) === `/covers/cgrimmory:${BOOK}`) return text(res, 200, coverArt, 'image/svg+xml');
    // Listen is off on this hub; the shell still learns who is signed in from it
    if (at === '/api/listen') return json(res, 200, { enabled: false, reader: st.reader, csrf: st.csrf });
    if (at === '/api/read') return json(res, 200, { enabled: st.enabled, reader: st.reader, csrf: st.csrf, account: st.enabled && st.account });

    const m = /^\/api\/read\/([0-9]{1,12})(?:\/(progress)|\/file\/OEBPS\/(.+))?$/.exec(at);
    if (m) {
      if (!st.enabled) return fail(res, 503, 'off');
      if (!st.account) return fail(res, 409, 'no_account');
      if (m[1] === '8') return fail(res, 415, 'unsupported', { format: 'PDF' });
      // not the hub's answer at all: what stands in front of it could not find the hub
      if (m[1] === BOOK && st.lost) { st.log.push({ route: 'lost' }); return text(res, 404, 'not found'); }
      // the hub's word that the Book is not this Reader's to open
      if (m[1] !== BOOK || st.gone) { st.log.push({ route: 'refused', book: m[1] }); return fail(res, 404, 'gone'); }
      if (!m[2] && !m[3] && req.method === 'GET') { st.log.push({ route: 'manifest' }); return json(res, 200, manifest()); }
      if (m[3] && req.method === 'GET') {
        let name = ''; try { name = decodeURIComponent(m[3]); } catch (e) { /* no such file */ }
        return st.slow ? void setTimeout(() => file(req, res, name, url), st.slow) : file(req, res, name, url);
      }
      if (m[2] && req.method === 'POST') return progress(req, res);
    }
    text(res, 404, 'not found');
  });
  // another origin: whatever reaches it left the hub's own, which nothing of a Book ever may
  const other = http.createServer((req, res) => { asked.push(req.method + ' ' + req.url); res.writeHead(204, { 'Access-Control-Allow-Origin': '*' }); res.end(); });
  // log and reached: what was asked so far, for a test that has stopped the server and cannot ask it
  return new Promise((ok, no) => {
    server.once('error', no); other.once('error', no);
    other.listen(port + 1, host, () => server.listen(port, host, () => ok({ server, other, origin, outside, log: () => st.log.slice(), reached: () => asked.slice() })));
  });
}

module.exports = { start };
if (require.main === module) {
  start(+process.argv[2] || 19550).then(s => console.log(`read stand-in on ${s.origin}/, another origin on ${s.outside}/ (TEST ONLY; Ctrl-C stops it)`), e => { console.error(String(e)); process.exit(1); });
}
