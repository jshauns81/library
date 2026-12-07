#!/usr/bin/env node
// A stand-in hub for the Share sheet. TEST ONLY.
//
// It serves the real page assets from hub/app/assets, the real case.html with
// a made-up bookcase of synthetic Books, and the Sharing routes of the hub as
// the page expects them: /api/share, /share/give and /share/take. A share is
// "Being Shared" when it is given and "Shared" the second time it is read, as
// the hub's is once its Services have caught up. It has no dependencies.
//
// Usage:
//   node scripts/sharing-stand-in.js [port]        (default 19450, loopback only)
//
// Switches for a test, all GET and all under /stand-in/:
//   log                 every give and take, as JSON
//   set?reset=1         forget every share and every switch below
//   set?who=admin|reader|plain   an Admin (the default), a Reader who may ask
//                       for Books, or a Reader who may not
//   set?readers=0|1     whether any Reader is set up
//   set?refuse=<code>   answer the next give 409 with this code
//   set?down=1|0        answer /api/share as a hub that cannot read its shares
//   set?limit=1|0       answer /case/ask and /case/ask-series 429 with the words
//                       the hub gives a Reader at a limit on asking
//   set?asked=<reader>:<format>[,...]   these Readers asked for The Salt
//                       Lantern, which the household held already, so each
//                       ask waits for an Admin
const http = require('http');
const fs = require('fs');
const path = require('path');
const crypto = require('crypto');

const APP = path.join(__dirname, '..', 'hub', 'app');
const TYPES = { '.css': 'text/css; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.png': 'image/png', '.webmanifest': 'application/manifest+json', '.webp': 'image/webp', '.woff2': 'font/woff2' };
// the page runs under the hub's own policy, so a script or style the hub would block is blocked here too
const CSP = (/contentSecurityPolicy = "([^"]+)"/.exec(fs.readFileSync(path.join(APP, 'server.go'), 'utf8')) || [])[1];
if (!CSP) throw new Error('could not read the content security policy from server.go');

const READERS = [{ reader: 'reader-one', name: 'Reader One' }, { reader: 'reader-two', name: 'Reader Two' }, { reader: 'reader-three', name: 'A Reader With A Long Name' }];
// what the household holds of each Book: can, as /api/share answers it
const BOOKS = {
  h1: { title: 'The Salt Lantern', can: { ebook: 'book', audiobook: 'book', why: '' } },
  h2: { title: 'Ember Tide', can: { ebook: 'series_only', audiobook: 'book', why: 'The ebook shares its folder with another Book, so it can be Shared only with its Series.' } },
  h3: { title: 'Glass Orchard', can: { ebook: 'none', audiobook: 'none', why: 'This Book is not in a library marked as the household’s.' } },
  h4: { title: 'The Cartographer’s Niece and the Long Road North', can: { ebook: 'book', audiobook: 'none', why: '' } }
};
const SERIES = { 45: 'The Lantern Road' };
// what the hub tells a Reader who has asked for as many Books as a day allows
const LIMIT = 'You can ask for 20 Books a day. Ask again tomorrow, or ask an Admin.';

function bookcase(who) {
  const book = (id, title, more) => Object.assign({ id, title, st: title, author: 'Mara Example', e: 'no', a: 'no', v: id.length + title.length }, more);
  const books = [
    book('h1', BOOKS.h1.title, { num: '1', of: 3, series: '45', e: 'have', a: 'have', reading: 40, lead: 'e', pages: 412 }),
    book('h2', BOOKS.h2.title, { num: '2', of: 3, series: '45', e: 'have', a: 'have', pages: 388 }),
    book('h3', BOOKS.h3.title, { num: '3', of: 3, series: '45', offer: true, pages: 440 }),
    book('h4', BOOKS.h4.title, { author: 'Ines Sample', e: 'have', reading: 12, lead: 'e', pages: 350 })
  ];
  return {
    books: Object.fromEntries(books.map(b => [b.id, b])),
    shelves: [Object.assign({ id: '45', name: SERIES[45], style: 1, books: ['h1', 'h2', 'h3'] }, who === 'admin' ? { connected: '/series/45?weave=1#weave' } : {}), { id: 'loose', style: -1, books: ['h4'] }],
    pile: [], pileTotal: 0, current: 'h1', down: [],
    admin: who === 'admin', share: who === 'admin', ask: who === 'reader', find: who !== 'plain'
  };
}
const attr = s => String(s).replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));
/* the real case.html, with the template's blanks filled the way the hub fills them */
function casePage(view, csrf) {
  let html = fs.readFileSync(path.join(APP, 'case.html'), 'utf8');
  html = html.replace(/^\{\{define "case"\}\}/, '').replace(/\{\{end\}\}\s*$/, '');
  html = html.replace(/<noscript>[\s\S]*?<\/noscript>\n?/, '');
  html = html.replace(/\{\{asset "([^"]+)"\}\}/g, '/assets/$1');
  html = html.replace('{{.Version}}', 'stand-in').replace('{{.CSRF}}', attr(csrf)).replace('{{.Admin}}', String(!!view.admin)).replace('{{.JSON}}', attr(JSON.stringify(view)));
  if (/\{\{/.test(html)) throw new Error('case.html has a template action the stand-in does not fill');
  return html;
}

function start(port = 19450, host = '127.0.0.1') {
  let st;
  const reset = () => { st = { csrf: crypto.randomBytes(12).toString('hex'), who: 'admin', readers: true, refuse: '', down: false, shares: [], asked: [], next: 1, log: [] }; };
  reset();
  const origin = `http://${host}:${port}`;
  const head = (res, code, type, more) => res.writeHead(code, Object.assign({
    'Cache-Control': 'no-store', 'Content-Security-Policy': CSP, 'X-Content-Type-Options': 'nosniff', 'Referrer-Policy': 'no-referrer', 'Content-Type': type
  }, more));
  const text = (res, code, body, type = 'text/plain') => { head(res, code, type, { 'Content-Length': Buffer.byteLength(body) }); res.end(body); };
  const json = (res, code, body) => text(res, code, JSON.stringify(body), 'application/json');
  const fail = (res, code, error) => json(res, code, { error });

  // a share as the sheet lists it; reading it is what moves it on
  const entry = s => {
    const seen = s.seen++;
    const state = s.fails ? 'failed' : seen ? 'applied' : 'pending';
    const say = s.fails ? 'Not Shared: Grimmory did not answer. The hub will try again' : seen ? '' : 'Being Shared';
    return { id: s.id, reader: s.reader, kind: s.kind, format: s.kind === 'all' ? '' : s.format, title: s.kind === 'series' ? SERIES[s.series] : s.kind === 'all' ? 'Everything' : BOOKS[s.book].title, state, say };
  };
  function sheet(q) {
    const view = { csrf: st.csrf, readers: st.readers ? READERS : [], shares: [] };
    if (q.has('book')) {
      const b = BOOKS[q.get('book')]; if (!b) return null;
      view.title = b.title; view.can = b.can;
      // an ask that waits for an Admin, until the Book is Shared with the Reader
      if (q.get('book') === 'h1') view.asks = st.asked.filter(a => !st.shares.some(s => s.reader === a.reader && s.kind === 'book' && s.book === 'h1' && s.format === a.format))
        .map(a => ({ reader: a.reader, name: (READERS.find(r => r.reader === a.reader) || {}).name || a.reader, book: 'h1', title: b.title, format: a.format }));
      view.shares = st.shares.filter(s => s.kind === 'all' || s.kind === 'book' && s.book === q.get('book') || s.kind === 'series' && q.get('book') !== 'h4').map(entry);
    } else if (q.has('series')) {
      if (!SERIES[q.get('series')]) return null;
      view.title = SERIES[q.get('series')]; view.can = { ebook: 'series', audiobook: 'series', why: '' };
      view.shares = st.shares.filter(s => s.kind === 'all' || s.kind === 'series').map(entry);
    } else return null;
    return view;
  }
  function change(req, res, p) {
    let raw = '';
    req.on('data', chunk => { raw += chunk; if (raw.length > 4096) req.destroy(); });
    req.on('end', () => {
      const f = new URLSearchParams(raw);
      // what the hub's validPost asks of a POST: a form, from this origin, with the token
      const ok = st.who === 'admin' && /^application\/x-www-form-urlencoded\b/.test(req.headers['content-type'] || '') && req.headers.origin === origin && f.get('csrf') === st.csrf;
      const asked = Object.fromEntries([...f].filter(([k]) => k !== 'csrf'));
      st.log.push(Object.assign({ route: p, ok }, asked));
      if (!ok) return text(res, st.who === 'admin' ? 403 : 404, st.who === 'admin' ? 'forbidden' : 'not found');
      if (p === '/share/take') {
        const at = st.shares.findIndex(s => String(s.id) === f.get('share'));
        if (at < 0) return fail(res, 404, 'not_found');
        st.shares.splice(at, 1);
        res.writeHead(204, { 'Cache-Control': 'no-store' }); return res.end();
      }
      if (st.refuse) { const code = st.refuse; st.refuse = ''; return fail(res, 409, code); }
      const share = { id: st.next++, reader: f.get('reader'), kind: f.get('kind'), format: f.get('format') || '', book: f.get('book'), series: f.get('series'), seen: 0 };
      if (!READERS.some(r => r.reader === share.reader)) return fail(res, 409, 'not_ready');
      if (share.kind === 'book' && !BOOKS[share.book] || share.kind === 'series' && !SERIES[share.series]) return fail(res, 404, 'not_found');
      st.shares.push(share);
      json(res, 202, { ids: [share.id] });
    });
  }

  const server = http.createServer((req, res) => {
    const url = new URL(req.url, origin), p = url.pathname, q = url.searchParams;
    if (req.method !== 'GET' && req.method !== 'POST') return text(res, 501, 'unsupported method');
    if (p === '/stand-in/log') return json(res, 200, st.log);
    if (p === '/stand-in/set') {
      if (q.has('reset')) reset();
      if (q.has('who')) st.who = q.get('who');
      if (q.has('readers')) st.readers = q.get('readers') !== '0';
      if (q.has('refuse')) st.refuse = q.get('refuse');
      if (q.has('down')) st.down = q.get('down') === '1';
      if (q.has('limit')) st.limit = q.get('limit') === '1';
      if (q.has('asked')) st.asked = q.get('asked').split(',').filter(Boolean).map(one => { const [reader, format] = one.split(':'); return { reader, format }; });
      // given: shares that stand already, as reader:kind:format[:failed], comma separated
      if (q.has('given')) for (const one of q.get('given').split(',')) {
        const [reader, kind, format, fails] = one.split(':');
        st.shares.push({ id: st.next++, reader, kind, format, book: 'h1', series: '45', seen: 1, fails: fails === 'failed' });
      }
      return json(res, 200, { who: st.who });
    }
    if (p.startsWith('/assets/')) {
      const name = p.slice(8), type = TYPES[path.extname(name)];
      if (!/^[A-Za-z0-9._-]+$/.test(name) || !type || !fs.existsSync(path.join(APP, 'assets', name))) return text(res, 404, 'not found');
      const body = fs.readFileSync(path.join(APP, 'assets', name));
      head(res, 200, type, Object.assign({ 'Content-Length': body.length }, name === 'sw.js' ? { 'Cache-Control': 'no-cache', 'Service-Worker-Allowed': '/' } : {}));
      return res.end(body);
    }
    if (p === '/' && req.method === 'GET') return text(res, 200, casePage(bookcase(st.who), st.csrf), 'text/html; charset=utf-8');
    if (p === '/api/case') return json(res, 200, bookcase(st.who));
    if (p === '/api/share' && req.method === 'GET') {
      if (st.who !== 'admin') return text(res, 404, 'not found');
      if (st.down) return fail(res, 503, 'busy');
      const view = sheet(q);
      return view ? json(res, 200, view) : fail(res, 404, 'not_found');
    }
    if ((p === '/share/give' || p === '/share/take' || p === '/case/ask' || p === '/case/ask-series') && req.method === 'POST') {
      if (p.startsWith('/case/')) {
        st.log.push({ route: p, limited: !!st.limit });
        if (st.limit) return json(res, 429, { error: 'too_many_today', message: LIMIT });
        res.writeHead(204, { 'Cache-Control': 'no-store' }); return res.end();
      }
      return change(req, res, p);
    }
    text(res, 404, 'not found');
  });
  return new Promise((ok, no) => { server.once('error', no); server.listen(port, host, () => ok({ server, origin, log: () => st.log.slice() })); });
}

module.exports = { start };
if (require.main === module) start(+process.argv[2] || 19450).then(({ origin }) => console.log('the Share sheet stand-in is at ' + origin));
