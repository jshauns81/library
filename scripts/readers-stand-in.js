#!/usr/bin/env node
// A stand-in hub for the Readers page. TEST ONLY.
//
// It serves the real page assets from hub/app/assets, the real readers.html
// filled the way the hub fills it, and the routes the page calls as the page
// expects them: /api/readers, /api/share?reader=, and the POSTs under
// /readers/ and /share/. Every person, account and library is invented. It
// has no dependencies.
//
// Usage:
//   node scripts/readers-stand-in.js [port]        (default 19460, loopback only)
//
// Switches for a test, all GET and all under /stand-in/:
//   log                 every POST, as JSON
//   set?reset=1         forget every POST and every switch below
//   set?off=1|0         a hub whose Join requests are off because the Reader
//                       group is the Admins' group
//   set?sharing=1|0     whether Sharing is on (the default) or off
const http = require('http');
const fs = require('fs');
const path = require('path');
const crypto = require('crypto');

const APP = path.join(__dirname, '..', 'hub', 'app');
const TYPES = { '.css': 'text/css; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.png': 'image/png', '.webp': 'image/webp', '.woff2': 'font/woff2' };
// the page runs under the hub's own policy, so a script or style the hub would block is blocked here too
const CSP = (/contentSecurityPolicy = "([^"]+)"/.exec(fs.readFileSync(path.join(APP, 'server.go'), 'utf8')) || [])[1];
if (!CSP) throw new Error('could not read the content security policy from server.go');
// what the page says while Join requests are off, in the hub's own words
const OFF = (/return "(Join requests are off\.[^"]+)" \+\s+"([^"]+)"/.exec(fs.readFileSync(path.join(APP, 'join_routes.go'), 'utf8')) || []).slice(1).join('');
if (!OFF) throw new Error('could not read why Join requests are off from join_routes.go');

const step = (id, say, state, more) => Object.assign({ step: id, say, state, detail: '' }, more);
const done = [step('abs_user', 'Audiobookshelf user', 'done'), step('abs_key', 'Audiobookshelf key', 'done'), step('grimmory_user', 'Grimmory user', 'done'),
  step('sync_login', 'E-reader sync', 'done'), step('bridge', 'BookBridge reader', 'done'), step('sign_on', 'Sign-in switched on', 'done'), step('ready', 'Ready', 'done')];
// what /api/readers answers: one Join request with an account a Service holds, one Approve that waits for a choice, three Readers
const READERS = {
  sign_on: 'ok',
  requests: [{ reader: 'new-reader', name: 'New Reader', email: 'new-reader@example.org', asked: Date.UTC(2026, 0, 12), kind: 'new',
    found: [{ service: 'BookBridge', id: '4', username: 'new-reader', kind: 'user', linkable: true }], unchecked: [] }],
  readers: [
    { reader: 'linked-reader', name: 'Linked Reader', state: 'approving', young: false, shared: [], steps: [
      step('abs_user', 'Audiobookshelf user', 'done'), step('abs_key', 'Audiobookshelf key', 'done'),
      step('grimmory_user', 'Grimmory user', 'choice', { detail: 'found', why: 'A Grimmory user with this name is there already. Link it only if it is this person’s own. Linking gives it a new password that nobody types.',
        target: { service: 'Grimmory', id: '9', username: 'Linked-Reader', email: 'someone@example.org', kind: 'user', linkable: true } }),
      step('sync_login', 'E-reader sync', 'waiting'), step('bridge', 'BookBridge reader', 'waiting'), step('sign_on', 'Sign-in switched on', 'waiting'), step('ready', 'Ready', 'waiting')] },
    { reader: 'reader-two', name: 'Reader Two', state: 'ready', young: false, shared: [], steps: done },
    { reader: 'reader-three', name: 'Reader Three', state: 'ready', young: false, shared: [], steps: done },
    { reader: 'reader-four', name: 'A Reader With A Long Name', state: 'ready', young: true, shared: [], steps: done }
  ],
  libraries: []
};
const LIBRARIES = [{ source: 'abs', id: 'lib-house', name: 'Household audiobooks' }, { source: 'grimmory', id: '1', name: 'Household ebooks' }];
// what /api/share?reader= answers for each Reader
const SHARED = {
  // no library is marked as the household's
  'reader-two': { shares: [], household: 0 },
  // two are marked and none is held; the hub cannot narrow this Reader
  'reader-three': { shares: [{ id: 3, reader: 'reader-three', kind: 'book', format: 'ebook', title: 'The Salt Lantern', state: 'applied', say: '' }], libraries: LIBRARIES, household: 2,
    problems: ['Reader Three: their Audiobookshelf user is an administrator there, so the hub does not narrow it. It opens every audiobook it could open before, whatever is Shared here.'] },
  // two are marked and both are held whole
  'reader-four': { shares: [{ id: 4, reader: 'reader-four', kind: 'library', format: 'audiobook', title: 'Household audiobooks', state: 'applied', say: '' },
    { id: 5, reader: 'reader-four', kind: 'library', format: 'ebook', title: 'Household ebooks', state: 'applied', say: '' }], household: 2 }
};

const attr = s => String(s).replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));
/* the real readers.html, with the template's blanks filled the way the hub fills them */
function readersPage(view) {
  let html = fs.readFileSync(path.join(APP, 'readers.html'), 'utf8');
  html = html.replace(/^\{\{define "readers"\}\}/, '').replace(/\{\{end\}\}\s*$/, '');
  html = html.replace(/\{\{if not \.Off\}\}([\s\S]*?)\{\{end\}\}/, (_, on) => (view.off ? '' : on));
  html = html.replace(/\{\{if \.Sharing\}\}([\s\S]*?)\{\{end\}\}/, (_, on) => (view.sharing ? on : ''));
  html = html.replace(/\{\{if \.Off\}\}([\s\S]*?)\{\{else\}\}([\s\S]*?)\{\{end\}\}/, (_, off, on) => (view.off ? off : on));
  html = html.replace(/\{\{asset "([^"]+)"\}\}/g, '/assets/$1').replace('{{.CSRF}}', attr(view.csrf)).replace('{{.Off}}', attr(view.off));
  if (/\{\{/.test(html)) throw new Error('readers.html has a template action the stand-in does not fill');
  return html;
}

function start(port = 19460, host = '127.0.0.1') {
  let st;
  const reset = () => { st = { csrf: crypto.randomBytes(12).toString('hex'), off: false, sharing: true, log: [], asked: [] }; };
  reset();
  const origin = `http://${host}:${port}`;
  const head = (res, code, type, more) => res.writeHead(code, Object.assign({
    'Cache-Control': 'no-store', 'Content-Security-Policy': CSP, 'X-Content-Type-Options': 'nosniff', 'Referrer-Policy': 'no-referrer', 'Content-Type': type
  }, more));
  const text = (res, code, body, type = 'text/plain') => { head(res, code, type, { 'Content-Length': Buffer.byteLength(body) }); res.end(body); };
  const json = (res, code, body) => text(res, code, JSON.stringify(body), 'application/json');

  function change(req, res, p) {
    let raw = '';
    req.on('data', chunk => { raw += chunk; if (raw.length > 4096) req.destroy(); });
    req.on('end', () => {
      const f = new URLSearchParams(raw);
      // what the hub's validPost asks of a POST: a form, from this origin, with the token
      const ok = /^application\/x-www-form-urlencoded\b/.test(req.headers['content-type'] || '') && req.headers.origin === origin && f.get('csrf') === st.csrf;
      st.log.push(Object.assign({ route: p, ok }, Object.fromEntries([...f].filter(([k]) => k !== 'csrf'))));
      if (!ok) return text(res, 403, 'forbidden');
      if (p === '/share/take') { res.writeHead(204, { 'Cache-Control': 'no-store' }); return res.end(); }
      if (p === '/share/give') return json(res, 202, { ids: [9] });
      json(res, 202, { state: 'approving' });
    });
  }

  const server = http.createServer((req, res) => {
    const url = new URL(req.url, origin), p = url.pathname, q = url.searchParams;
    if (req.method !== 'GET' && req.method !== 'POST') return text(res, 501, 'unsupported method');
    if (p === '/stand-in/log') return json(res, 200, { posts: st.log, asked: st.asked });
    if (p === '/stand-in/set') {
      if (q.has('reset')) reset();
      if (q.has('off')) st.off = q.get('off') === '1';
      if (q.has('sharing')) st.sharing = q.get('sharing') !== '0';
      return json(res, 200, { off: st.off, sharing: st.sharing });
    }
    if (p.startsWith('/assets/')) {
      const name = p.slice(8), type = TYPES[path.extname(name)];
      if (!/^[A-Za-z0-9._-]+$/.test(name) || !type || !fs.existsSync(path.join(APP, 'assets', name))) return text(res, 404, 'not found');
      const body = fs.readFileSync(path.join(APP, 'assets', name));
      head(res, 200, type, { 'Content-Length': body.length });
      return res.end(body);
    }
    if (p === '/readers' && req.method === 'GET') return text(res, 200, readersPage({ csrf: st.csrf, off: st.off ? OFF : '', sharing: st.sharing }), 'text/html; charset=utf-8');
    if (req.method === 'GET') st.asked.push(p);
    // a hub whose Join requests are off answers nothing else of the part
    if (p === '/api/readers' && req.method === 'GET') return st.off ? text(res, 404, 'not found') : json(res, 200, Object.assign({ csrf: st.csrf }, READERS));
    if (p === '/api/share' && req.method === 'GET') {
      const mine = SHARED[q.get('reader')];
      if (!st.sharing || !mine) return text(res, 404, 'not found');
      return json(res, 200, Object.assign({ csrf: st.csrf, readers: [] }, mine));
    }
    if (p === '/share/' && req.method === 'GET') return text(res, 200, '<!doctype html><title>Sharing</title><h1>Sharing</h1>', 'text/html; charset=utf-8');
    if (req.method === 'POST' && /^\/(readers\/(approve|decline|retry|young)|share\/(give|take))$/.test(p)) return change(req, res, p);
    text(res, 404, 'not found');
  });
  return new Promise((ok, no) => { server.once('error', no); server.listen(port, host, () => ok({ server, origin, log: () => ({ posts: st.log.slice(), asked: st.asked.slice() }) })); });
}

module.exports = { start };
if (require.main === module) start(+process.argv[2] || 19460).then(({ origin }) => console.log('the Readers page stand-in is at ' + origin + '/readers'));
