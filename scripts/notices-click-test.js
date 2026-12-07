#!/usr/bin/env node
// Headless click test for Notices. TEST ONLY.
//
// It starts a small stand-in hub (below) that serves the real page assets
// from hub/app/assets, the real case.html with a made-up bookcase of
// synthetic Books, and the Notices routes as the page expects them. It then
// drives the real notices.js at phone and desktop size, in both themes: the
// corner, the sheet, what is marked New and seen, "Tell me on this phone",
// "Send a test" and a second one too soon, "Stop", a Notice that arrives
// while the page is open, and the corner of an Admin. It fails on a script error, a blocked inline
// style, a control under 44px, a corner that lies over a Book, a page that
// scrolls sideways, or permission asked for without a tap.
//
// Then, once for each browser on a phone: a Reader who refuses, a browser
// that cannot be told, a push service the hub does not send to, a hub that
// keeps Notices in the app only, a hub with Notices off, a second Reader on
// the device, a hub whose key changed, and a Notice whose words are markup.
//
// A headless browser has no push service, so the browser's own
// Notification and PushManager are replaced by stand-ins that record what
// the page asks of them. The service worker's part, sw-notices.js, is run
// here in Node against a made-up worker scope: a push shown, a tap on it.
//
// Usage, in the pinned Playwright image as e2e/shots.sh runs it:
//   PLAYWRIGHT=/tmp/node_modules/playwright-core node scripts/notices-click-test.js
//
// PORT picks the loopback port (default 19500). BROWSERS is "chromium" (the
// default) or "chromium,webkit". SHOTS names a directory for screenshots.
const playwright = require(process.env.PLAYWRIGHT || 'playwright-core');
const http = require('http');
const fs = require('fs');
const path = require('path');
const vm = require('vm');
const crypto = require('crypto');

const port = +process.env.PORT || 19500;
const shots = process.env.SHOTS || '';
const browsers = (process.env.BROWSERS || 'chromium').split(',').map(s => s.trim()).filter(Boolean);
const sizes = { phone: { width: 390, height: 844 }, desktop: { width: 1440, height: 900 } };
let failed = 0;
const check = (where, ok, what) => { if (!ok) { failed++; console.log(`FAIL ${where}: ${what}`); } return ok; };

/* ───────── the stand-in hub ───────── */
const APP = path.join(__dirname, '..', 'hub', 'app');
const TYPES = { '.css': 'text/css; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.png': 'image/png', '.webmanifest': 'application/manifest+json', '.webp': 'image/webp', '.woff2': 'font/woff2' };
// the page runs under the hub's own policy, so a script or style the hub would block is blocked here too
const CSP = (/contentSecurityPolicy = "([^"]+)"/.exec(fs.readFileSync(path.join(APP, 'server.go'), 'utf8')) || [])[1];
if (!CSP) throw new Error('could not read the content security policy from server.go');
// the hosts the hub sends to, read from the hub's own list
const SERVICES = [...(/var pushServices = \[\]string\{([\s\S]*?)\n\}/.exec(fs.readFileSync(path.join(APP, 'push.go'), 'utf8')) || ['', ''])[1].matchAll(/"([^"]+)"/g)].map(m => m[1]);
if (SERVICES.length < 3) throw new Error('could not read the push services from push.go');
const known = address => { try { const u = new URL(address); return u.protocol === 'https:' && SERVICES.some(s => u.hostname === s || (s.startsWith('.') && u.hostname.endsWith(s))); } catch (e) { return false; } };
const signingKey = () => crypto.createECDH('prime256v1').generateKeys().toString('base64url');
const attr = s => String(s).replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));

function bookcase(admin) {
  const book = (id, title, more) => Object.assign({ id, title, st: title, author: 'Mara Example', e: 'no', a: 'no', v: id.length + title.length }, more);
  const books = [
    book('b1', 'The Salt Lantern', { num: '1', of: 4, series: 's1', e: 'have', a: 'have', finished: true, pages: 412 }),
    book('b2', 'Ember Ledger', { num: '2', of: 4, series: 's1', e: 'have', reading: 40, lead: 'e', pages: 388, read: '/stand-in/elsewhere' }),
    book('b3', 'Glass Tide', { num: '3', of: 4, series: 's1', a: 'have', pages: 440, listen: '/stand-in/elsewhere' }),
    book('b4', 'The Quiet Meridian', { num: '4', of: 4, series: 's1', pages: 520 }),
    book('b5', 'Small Hours', { author: 'Ines Sample', e: 'have', pages: 180, read: '/stand-in/elsewhere' }),
    book('b6', 'North of the Weir', { author: 'Tomas Placeholder', e: 'have', pages: 260, read: '/stand-in/elsewhere' })
  ];
  return {
    books: Object.fromEntries(books.map(b => [b.id, b])),
    shelves: [{ id: 's1', name: 'The Lantern Road', style: 1, books: ['b1', 'b2', 'b3', 'b4'] }, { id: 'loose', style: -1, books: ['b5', 'b6'] }],
    pile: [{ id: 'b1', title: 'The Salt Lantern', style: 1, v: 3 }], pileTotal: 1, current: 'b2', admin, find: false, down: []
  };
}
/* the real case.html, with the template's blanks filled the way the hub fills them */
function casePage(csrf, admin) {
  let html = fs.readFileSync(path.join(APP, 'case.html'), 'utf8');
  html = html.replace(/^\{\{define "case"\}\}/, '').replace(/\{\{end\}\}\s*$/, '').replace(/<noscript>[\s\S]*?<\/noscript>\n?/, '');
  html = html.replace(/\{\{asset "([^"]+)"\}\}/g, '/assets/$1');
  html = html.replace('{{.Version}}', 'stand-in').replace('{{.CSRF}}', attr(csrf)).replace('{{.Admin}}', String(admin)).replace('{{.JSON}}', attr(JSON.stringify(bookcase(admin))));
  if (/\{\{/.test(html)) throw new Error('case.html has a template action the stand-in does not fill');
  return html;
}

const HOUR = 3600;
function startStandIn() {
  const origin = `http://127.0.0.1:${port}`;
  let st;
  // the Notices of a Reader a few days in: two not yet seen
  const reset = more => {
    const now = Math.floor(Date.now() / 1000);
    st = Object.assign({ csrf: crypto.randomBytes(12).toString('hex'), reader: 'reader-one', admin: false, on: true, push: true, key: signingKey(), now, next: 10,
      posts: [], devices: [], tested: {}, notices: [
        { id: 3, to: 'reader-one', kind: 'book_here', title: 'Glass Tide is here', body: 'The audiobook you asked for is on your bookcase.', url: '/', at: now - 240, seen: false },
        { id: 2, to: 'reader-one', kind: 'shared', title: 'Ember Ledger is Shared with you', body: 'The ebook is on your bookcase.', url: '/', at: now - 5 * HOUR, seen: false },
        { id: 1, to: 'reader-one', kind: 'ready', title: 'Your library is ready', body: 'Find a Book or a Series and ask for it.', url: '/', at: now - 3 * 24 * HOUR, seen: true }
      ] }, more);
  };
  reset();
  const mine = () => st.notices.filter(n => n.to === st.reader || (st.admin && n.to === '*admin')).sort((a, b) => b.at - a.at || b.id - a.id);
  const head = (res, code, type, more) => res.writeHead(code, Object.assign({
    'Cache-Control': 'no-store', 'Content-Security-Policy': CSP, 'X-Content-Type-Options': 'nosniff', 'Referrer-Policy': 'no-referrer', 'Content-Type': type
  }, more));
  const text = (res, code, body, type = 'text/plain') => { head(res, code, type, { 'Content-Length': Buffer.byteLength(body) }); res.end(body); };
  const json = (res, code, body) => text(res, code, JSON.stringify(body), 'application/json');

  function posted(req, res, p) {
    let raw = '';
    req.on('data', c => { if (raw.length <= 4096) raw += c; });
    req.on('end', () => {
      const f = new URLSearchParams(raw), entry = { path: p, reader: st.reader, fields: Object.fromEntries(f) };
      st.posts.push(entry);
      // what the hub's validPost asks of a POST: a form, from this origin, with the token, in 4096 bytes
      const ok = raw.length <= 4096 && /^application\/x-www-form-urlencoded\b/.test(req.headers['content-type'] || '') && req.headers.origin === origin && f.get('csrf') === st.csrf;
      if (!ok) { entry.status = 403; return text(res, 403, 'invalid form token'); }
      const done = (code, error) => { entry.status = code; if (error) return json(res, code, { error }); head(res, code, 'text/plain'); res.end(); };
      if (p === '/notices/seen') {
        const ids = f.get('all') === '1' ? mine().map(n => n.id) : (f.get('ids') || '').split(',').map(Number);
        if (!ids.length || ids.some(id => !(id > 0))) return done(400, 'invalid');
        mine().forEach(n => { if (ids.includes(n.id)) n.seen = true; });
        return done(204);
      }
      if (p === '/notices/subscribe') {
        if (!st.push) return done(503, 'off');
        if (!f.get('endpoint') || !f.get('p256dh') || !f.get('auth')) return done(400, 'invalid');
        if (!known(f.get('endpoint'))) return done(422, 'unknown_service');
        st.devices = st.devices.filter(d => d.endpoint !== f.get('endpoint')).concat({ reader: st.reader, endpoint: f.get('endpoint') });
        return done(204);
      }
      if (p === '/notices/unsubscribe') { st.devices = st.devices.filter(d => !(d.reader === st.reader && d.endpoint === f.get('endpoint'))); return done(204); }
      if (p === '/notices/test') {
        if (!st.push) return done(503, 'off');
        // as the hub: one test a minute for each Reader
        if (Date.now() - (st.tested[st.reader] || 0) < 60000) return done(429, 'too_soon');
        st.tested[st.reader] = Date.now();
        return done(202);
      }
      done(404, 'not_found');
    });
  }

  const server = http.createServer((req, res) => {
    const url = new URL(req.url, origin), p = url.pathname;
    if (req.method !== 'GET' && req.method !== 'POST') return text(res, 501, 'unsupported method');
    if (p.startsWith('/assets/')) {
      const name = p.slice(8), type = TYPES[path.extname(name)];
      if (!/^[A-Za-z0-9._-]+$/.test(name) || !type || !fs.existsSync(path.join(APP, 'assets', name))) return text(res, 404, 'not found');
      const body = fs.readFileSync(path.join(APP, 'assets', name));
      head(res, 200, type, Object.assign({ 'Content-Length': body.length }, name === 'sw.js' ? { 'Cache-Control': 'no-cache', 'Service-Worker-Allowed': '/' } : {}));
      return res.end(body);
    }
    if (req.method === 'POST') return p.startsWith('/notices/') && st.on ? posted(req, res, p) : text(res, 404, 'not found');
    if (p === '/') return text(res, 200, casePage(st.csrf, st.admin), 'text/html; charset=utf-8');
    if (p === '/readers' || p === '/stand-in/elsewhere') return text(res, 200, '<!doctype html><title>Stand-in</title><p id="elsewhere">Another page of the stand-in</p>', 'text/html; charset=utf-8');
    if (p === '/api/case') return json(res, 200, bookcase(st.admin));
    // the stand-in plays no Books: the shell still learns who is signed in from here
    if (p === '/api/listen') return json(res, 200, { enabled: false, reader: st.reader, csrf: st.csrf });
    if (p === '/api/status') return json(res, 200, { user: { username: st.reader }, status: {} });
    if (p === '/api/notices') {
      if (!st.on) return text(res, 404, 'not found');
      const list = mine();
      return json(res, 200, { csrf: st.csrf, reader: st.reader, now: Math.floor(Date.now() / 1000), unseen: list.filter(n => !n.seen).length,
        notices: list.slice(0, 50).map(({ id, kind, title, body, url, at, seen }) => ({ id, kind, title, body, url, at, seen })), push: st.push ? { on: true, key: st.key } : { on: false } });
    }
    text(res, 404, 'not found');
  });
  return new Promise((ok, no) => {
    server.once('error', no);
    server.listen(port, '127.0.0.1', () => ok({ server, origin, reset, state: () => st,
      add: n => { st.notices.push(Object.assign({ id: st.next++, to: st.reader, kind: 'shared', body: '', url: '/', at: Math.floor(Date.now() / 1000), seen: false }, n)); } }));
  });
}

/* ───────── the browser's push, replaced ─────────
   What the page asks of Notification and PushManager is written to
   localStorage under "stand-in.push", so it is still there after a reload,
   as a real subscription is. `mode` is how the stand-in browser behaves. */
function fakePush(mode) {
  const KEY = 'stand-in.push';
  const read = () => { try { return JSON.parse(localStorage.getItem(KEY)) || {}; } catch (e) { return {}; } };
  const write = change => { const s = Object.assign(read(), change); localStorage.setItem(KEY, JSON.stringify(s)); return s; };
  const b64 = bytes => btoa(String.fromCharCode(...new Uint8Array(bytes))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  const unb64 = text => Uint8Array.from(atob(text.replace(/-/g, '+').replace(/_/g, '/')), c => c.charCodeAt(0));
  // what this page load asked for; what is in localStorage runs over reloads
  window.standInPush = { asked: 0, subscribed: 0, state: read };
  // a browser with no push at all, as Safari is on an iPhone until the app is on the home screen
  if (mode === 'cannot') { delete window.PushManager; return; }
  class Notification {
    static get permission() { return read().permission || 'default'; }
    static requestPermission() {
      window.standInPush.asked++;
      const s = write({ permission: mode === 'refuse' ? 'denied' : 'granted', asked: (read().asked || 0) + 1 });
      return Promise.resolve(s.permission);
    }
  }
  Object.defineProperty(window, 'Notification', { value: Notification, configurable: true, writable: true });
  if (!window.PushManager) window.PushManager = function PushManager() {};
  const subscription = s => s && {
    endpoint: s.endpoint, options: { userVisibleOnly: true, applicationServerKey: unb64(s.key).buffer },
    toJSON: () => ({ endpoint: s.endpoint, keys: { p256dh: s.p256dh, auth: s.auth } }),
    unsubscribe: () => { write({ sub: null, unsubscribed: (read().unsubscribed || 0) + 1 }); return Promise.resolve(true); }
  };
  const manager = {
    getSubscription: () => Promise.resolve(subscription(read().sub) || null),
    subscribe: options => {
      window.standInPush.subscribed++;
      if (read().permission !== 'granted') return Promise.reject(new DOMException('permission was not given', 'NotAllowedError'));
      const host = mode === 'unknown' ? 'push.example.org' : 'fcm.googleapis.com';
      const sub = { endpoint: `https://${host}/fcm/send/stand-in-device-${(read().made || 0) + 1}`, key: b64(options.applicationServerKey), p256dh: b64(crypto.getRandomValues(new Uint8Array(65))), auth: b64(crypto.getRandomValues(new Uint8Array(16))) };
      write({ sub, made: (read().made || 0) + 1 });
      return Promise.resolve(subscription(sub));
    }
  };
  Object.defineProperty(ServiceWorkerRegistration.prototype, 'pushManager', { get: () => manager, configurable: true });
}

// script errors of a page, less the noise each browser makes
function watch(page, browserName) {
  const errors = [];
  const webkitNoise = t => browserName === 'webkit' && /Refused to apply a stylesheet/.test(t);
  page.on('pageerror', e => { if (!webkitNoise(String(e))) errors.push(String(e)); });
  page.on('console', m => { if (m.type() !== 'error' || /Failed to load resource/.test(m.text()) || webkitNoise(m.text())) return; errors.push(m.text()); });
  page.on('dialog', d => { errors.push('the page opened a dialog: ' + d.message()); d.dismiss().catch(() => {}); });
  return errors;
}

// what a step does to a page and asks of it
function kit({ page, hub, browserName, name, scheme }) {
  const shot = async what => { if (shots) await page.screenshot({ path: path.join(shots, `${browserName === 'chromium' ? '' : browserName + '-'}${name}-${scheme}-${what}.png`) }); };
  const small = scope => page.evaluate(sel => [...document.querySelectorAll(sel + ' button,' + sel + ' a,' + sel + ' input')].filter(e => {
    const r = e.getBoundingClientRect(); return r.width && getComputedStyle(e).visibility !== 'hidden' && (r.width < 43.5 || r.height < 43.5);
  }).map(e => (e.getAttribute('aria-label') || e.textContent || e.className).trim()).join(', '), scope);
  const load = async () => {
    await page.goto(hub.origin + '/');
    await page.evaluate(() => document.fonts.ready);
    return page.waitForSelector('#corner .n-open', { timeout: 5000 }).then(() => true, () => false);
  };
  const open = async () => { await page.locator('#corner .n-open').click(); await page.waitForSelector('#notices.open', { state: 'attached', timeout: 3000 }).catch(() => {}); await page.waitForTimeout(400); };
  const shut = async () => { await page.keyboard.press('Escape'); await page.waitForTimeout(400); };
  const posts = (p, from = 0) => hub.state().posts.slice(from).filter(e => e.path === p);
  const says = (sel, want, ms = 4000) => page.waitForFunction(([sel, want]) => { const e = document.querySelector(sel); return !!e && e.textContent.trim() === want; }, [sel, want], { timeout: ms }).then(() => true, () => false);
  const has = (sel, ms = 4000) => page.waitForSelector(sel, { timeout: ms }).then(() => true, () => false);
  const push = () => page.evaluate(() => Object.assign(window.standInPush.state(), { asked: window.standInPush.asked, subscribed: window.standInPush.subscribed }));
  const count = () => page.evaluate(() => { const b = document.querySelector('#corner .n-count'); return b && !b.hidden ? b.textContent : ''; });
  // the corner is on the wall: it lies over no shelf, and the page does not scroll sideways
  const layout = () => page.evaluate(() => {
    const hit = (a, b) => a.left < b.right - 1 && b.left < a.right - 1 && a.top < b.bottom - 1 && b.top < a.bottom - 1;
    const controls = [...document.querySelectorAll('#corner button, #corner a')].map(e => e.getBoundingClientRect());
    const shelves = [...document.querySelectorAll('#case, .bay, #lair')].map(e => e.getBoundingClientRect());
    return { over: controls.some(c => shelves.some(s => hit(c, s))), off: controls.some(c => c.left < 0 || c.right > innerWidth || c.top < 0),
      sideways: document.documentElement.scrollWidth > innerWidth + 1, controls: controls.length };
  });
  return { shot, small, load, open, shut, posts, says, has, push, count, layout };
}

/* Every size and theme: the corner, the sheet, telling this device, an Admin. */
async function tour({ browser, browserName, hub, name, scheme }) {
  const where = `${browserName}/${name}/${scheme}`;
  hub.reset();
  const context = await browser.newContext({ viewport: sizes[name], colorScheme: scheme, hasTouch: name === 'phone' });
  await context.addInitScript(fakePush, 'grant');
  const page = await context.newPage(), errors = watch(page, browserName);
  const t = kit({ page, hub, browserName, name, scheme });

  // ── the corner
  check(where, await t.load(), 'the Notices control did not appear');
  check(where, await t.count() === '2', `the count is "${await t.count()}", not 2`);
  check(where, await page.locator('#corner .n-open').getAttribute('aria-label') === 'Notices, 2 new', 'the control does not say how many are new');
  check(where, await page.locator('#corner .n-link').count() === 0, 'a Reader who is no Admin has a Readers link');
  let look = await t.layout();
  check(where, look.controls === 1 && !look.over && !look.off, `the corner lies over the case or off the screen: ${JSON.stringify(look)}`);
  check(where, !look.sideways, 'the page scrolls sideways');
  check(where, await t.small('#corner') === '', `under 44px in the corner: ${await t.small('#corner')}`);
  let push = await t.push();
  check(where, push.asked === 0 && push.subscribed === 0 && !push.permission, `permission was asked for on load: ${JSON.stringify(push)}`);
  check(where, t.posts('/notices/subscribe').length === 0 && t.posts('/notices/seen').length === 0, 'the page posted before any tap');
  await t.shot('corner');

  // ── the sheet
  await t.open();
  check(where, await page.evaluate(() => document.activeElement && document.activeElement.textContent === 'Close'), 'the sheet did not take the focus');
  check(where, await page.evaluate(() => document.getElementById('case').inert && document.querySelector('.n-sheet').getAttribute('aria-hidden') === 'false' &&
    document.querySelector('#corner .n-open').getAttribute('aria-expanded') === 'true'), 'the bookcase behind the sheet still takes taps, or the sheet is not announced');
  const rows = await page.evaluate(() => [...document.querySelectorAll('.n-item')].map(li => ({ title: li.querySelector('.n-t').textContent, isNew: li.classList.contains('new'),
    word: !!li.querySelector('.n-when b'), when: li.querySelector('time').textContent, href: li.querySelector('a').getAttribute('href') })));
  check(where, rows.length === 3 && rows[0].title === 'Glass Tide is here' && rows[2].title === 'Your library is ready', `the list is ${JSON.stringify(rows.map(r => r.title))}`);
  check(where, rows.length === 3 && rows[0].isNew && rows[0].word && rows[1].isNew && !rows[2].isNew && !rows[2].word, 'what is new is not marked, or what is seen is');
  check(where, rows.length === 3 && rows[0].when === '4 minutes ago' && rows[1].when === '5 hours ago' && rows[2].when === '3 days ago', `the times read ${JSON.stringify(rows.map(r => r.when))}`);
  const seen = t.posts('/notices/seen');
  check(where, seen.length === 1 && seen[0].fields.ids === '3,2' && seen[0].status === 204, `opening the sheet posted ${JSON.stringify(seen)}`);
  check(where, await t.count() === '', 'the count stayed after the Notices were seen');
  check(where, await t.small('#notices') === '', `under 44px on the sheet: ${await t.small('#notices')}`);
  check(where, await t.says('.n-do', 'Tell me on this phone'), 'the sheet does not offer to tell this phone');
  check(where, (await t.push()).asked === 0, 'permission was asked for by opening the sheet');
  await t.shot('sheet');

  // ── tell me on this phone
  await page.locator('[data-n="tell"]').click();
  check(where, await t.says('.n-say', 'This phone is told of Notices.'), 'the sheet does not say this phone is told');
  push = await t.push();
  check(where, push.asked === 1 && push.subscribed === 1 && push.permission === 'granted', `the tap asked ${JSON.stringify(push)}`);
  check(where, !!push.sub && push.sub.key === hub.state().key, 'the device subscribed with another key than the hub signs with');
  let told = t.posts('/notices/subscribe');
  check(where, told.length === 1 && told[0].status === 204 && told[0].fields.endpoint === push.sub.endpoint && told[0].fields.p256dh === push.sub.p256dh && told[0].fields.auth === push.sub.auth,
    `the hub was told ${JSON.stringify(told)}`);
  check(where, hub.state().devices.length === 1, 'the hub keeps no device');
  check(where, await t.small('#notices') === '', `under 44px once told: ${await t.small('#notices')}`);
  await page.locator('[data-n="test"]').click();
  check(where, await t.says('.n-say', 'Sent. It should reach this phone in a moment.'), 'Send a test said nothing');
  check(where, t.posts('/notices/test').length === 1 && t.posts('/notices/test')[0].status === 202, 'Send a test did not reach the hub');
  await t.shot('told');
  // a second test within the minute is turned away, and the Reader is told why
  await page.locator('[data-n="test"]').click();
  check(where, await t.says('.n-say', 'A test was sent a moment ago. Try again in a minute.'), `a test too soon after the last said "${await page.locator('.n-say').textContent()}"`);
  check(where, t.posts('/notices/test').length === 2 && t.posts('/notices/test')[1].status === 429, 'the second test was not turned away');
  check(where, await page.locator('[data-n="test"]').isEnabled() && await t.small('#notices') === '', `after a test too soon: under 44px ${await t.small('#notices')}`);

  // ── shut with Escape; what was new is new no longer; the device is still told after a reload, without asking
  await t.shut();
  check(where, await page.evaluate(() => !document.getElementById('notices').classList.contains('open') && !document.getElementById('case').inert &&
    document.activeElement === document.querySelector('#corner .n-open')), 'Escape did not shut the sheet and hand the bookcase back');
  check(where, await page.evaluate(() => getComputedStyle(document.querySelector('.n-sheet')).visibility === 'hidden'), 'the shut sheet can still be reached');
  check(where, await t.load(), 'the Notices control did not come back after a reload');
  await t.open();
  check(where, await page.locator('.n-item.new').count() === 0, 'a Notice seen before is marked New again');
  check(where, await t.says('.n-say', 'This phone is told of Notices.'), 'after a reload the sheet no longer says this phone is told');
  push = await t.push();
  check(where, push.asked === 0 && push.subscribed === 0, `a reload asked for permission again: ${JSON.stringify(push)}`);
  check(where, t.posts('/notices/subscribe').length === 2, 'after a reload the hub was not told of the device again');

  // ── a Notice arrives while the sheet is open, and one while it is shut
  hub.add({ title: 'The Quiet Meridian is Shared with you', body: 'The ebook is on your bookcase.' });
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  check(where, await t.has('.n-item.new'), 'a Notice that came while the sheet was open is not listed');
  check(where, await page.locator('.n-item').first().locator('.n-t').textContent() === 'The Quiet Meridian is Shared with you', 'the newest Notice is not first');
  await page.waitForFunction(() => !document.querySelector('#corner .n-count') || document.querySelector('#corner .n-count').hidden, null, { timeout: 3000 }).catch(() => {});
  check(where, await t.count() === '' && t.posts('/notices/seen').length === 2, 'a Notice read on the open sheet still counts as unseen');
  await page.locator('.n-veil').click({ position: { x: 20, y: 20 } });
  await page.waitForTimeout(400);
  check(where, await page.evaluate(() => !document.getElementById('notices').classList.contains('open')), 'a tap beside the sheet did not shut it');
  hub.add({ title: 'Small Hours is here', body: 'The audiobook you asked for is on your bookcase.', kind: 'book_here' });
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await page.waitForFunction(() => { const b = document.querySelector('#corner .n-count'); return b && !b.hidden; }, null, { timeout: 3000 }).catch(() => {});
  check(where, await t.count() === '1', `a Notice that came while the sheet was shut is counted as "${await t.count()}"`);

  // ── stop
  await t.open();
  const before = hub.state().posts.length;
  await page.locator('[data-n="stop"]').click();
  check(where, await t.says('.n-do', 'Tell me on this phone'), 'Stop did not offer to tell this phone again');
  push = await t.push();
  check(where, !push.sub && push.unsubscribed === 1, `Stop left the device subscribed: ${JSON.stringify(push)}`);
  check(where, t.posts('/notices/unsubscribe', before).length === 1 && hub.state().devices.length === 0, 'the hub still keeps the device');
  await t.shut();

  // ── an Admin: the Admins' Notice, and the way to Readers
  const admin = hub.state();
  admin.admin = true;
  admin.notices.push({ id: 9, to: '*admin', kind: 'join_request', title: 'new-reader asks to join', body: 'Open Readers to answer.', url: '/readers', at: Math.floor(Date.now() / 1000) - 30, seen: false });
  check(where, await t.load(), 'the Notices control did not appear for an Admin');
  check(where, await page.locator('#corner .n-link').getAttribute('href') === '/readers' && (await page.locator('#corner .n-link').textContent()) === 'Readers', 'an Admin has no Readers link');
  look = await t.layout();
  check(where, look.controls === 2 && !look.over && !look.off && !look.sideways, `an Admin's corner lies over the case or off the screen: ${JSON.stringify(look)}`);
  check(where, await t.small('#corner') === '', `under 44px in an Admin's corner: ${await t.small('#corner')}`);
  await t.shot('admin-corner');
  await t.open();
  check(where, await page.locator('.n-item.new a').first().getAttribute('href') === '/readers', 'the Join request does not open Readers');
  await t.shot('admin-sheet');
  await page.locator('.n-item.new a').first().click();
  check(where, await t.has('#elsewhere'), 'a tap on the Join request did not open Readers');

  // ── nothing yet
  hub.reset({ notices: [] });
  check(where, await t.load(), 'the Notices control did not appear with no Notices');
  check(where, await t.count() === '' && await page.locator('#corner .n-open').getAttribute('aria-label') === 'Notices', 'no Notices are counted as some');
  await t.open();
  check(where, await page.evaluate(() => !document.querySelector('.n-none').hidden && document.querySelector('.n-none').textContent === 'Nothing yet.'), 'an empty list says nothing');
  await t.shot('empty');

  check(where, errors.length === 0, errors.join(' | '));
  await context.close();
  console.log(`${where} done`);
}

/* What needs no second look at every size and theme: once for each browser, on a phone. */
async function once({ browser, browserName, hub }) {
  const phone = async (label, mode, more) => {
    hub.reset(more);
    const context = await browser.newContext({ viewport: sizes.phone, hasTouch: true });
    await context.addInitScript(fakePush, mode);
    const page = await context.newPage(), errors = watch(page, browserName), where = `${browserName}/once/${label}`;
    const done = async () => { check(where, errors.length === 0, errors.join(' | ')); await context.close(); console.log(`${where} done`); };
    return Object.assign({ page, where, done }, kit({ page, hub, browserName, name: 'phone', scheme: 'light' }));
  };

  { // ── a Reader who says no: nothing is kept, and the sheet says where the block is
    const t = await phone('refused', 'refuse'), { page, where } = t;
    await t.load(); await t.open();
    await page.locator('[data-n="tell"]').click();
    check(where, await t.says('.n-say', 'Notices from Book Hoard are blocked in this phone’s settings.'), 'a refusal is not explained');
    check(where, await page.locator('.n-do button').count() === 0 && t.posts('/notices/subscribe').length === 0 && (await t.push()).subscribed === 0, 'a refusal still subscribed');
    await t.shot('refused');
    await t.load(); await t.open();
    check(where, await t.says('.n-say', 'Notices from Book Hoard are blocked in this phone’s settings.') && (await t.push()).asked === 0, 'a reload asked a Reader who refused again');
    await t.done();
  }
  { // ── a browser with no push: said in words, nothing to press
    const t = await phone('cannot', 'cannot'), { page, where } = t;
    await t.load(); await t.open();
    check(where, await t.has('.n-say') && /^This browser cannot show Notices from Book Hoard\./.test(await page.locator('.n-say').textContent()), 'a browser that cannot be told is not explained');
    check(where, await page.locator('.n-do button').count() === 0, 'a browser that cannot be told is offered a button');
    check(where, await page.locator('.n-item').count() === 3, 'the list needs push to work');
    await t.shot('cannot');
    await t.done();
  }
  { // ── a push service the hub does not send to: refused by the hub, and the device does not stay subscribed
    const t = await phone('unknown-service', 'unknown'), { page, where } = t;
    await t.load(); await t.open();
    await page.locator('[data-n="tell"]').click();
    check(where, await t.says('.n-say', 'Book Hoard does not send to this browser’s push service.'), 'a refused push service is not explained');
    const told = t.posts('/notices/subscribe'), push = await t.push();
    check(where, told.length === 1 && told[0].status === 422 && hub.state().devices.length === 0, `the hub answered ${JSON.stringify(told.map(e => e.status))}`);
    check(where, !push.sub && push.unsubscribed === 1, 'the device stayed subscribed to a service the hub does not send to');
    check(where, await t.says('.n-do', 'Tell me on this phone'), 'the Reader cannot try again');
    await t.done();
  }
  { // ── a hub with no address to name itself by: the list works, and nothing is said about this phone
    const t = await phone('in-the-app-only', 'grant', { push: false }), { page, where } = t;
    check(where, await t.load() && await t.count() === '2', 'the count needs push to work');
    await t.open();
    check(where, await page.locator('.n-item').count() === 3 && await page.evaluate(() => document.querySelector('.n-tell').hidden), 'a hub that tells no device offers to');
    check(where, (await t.push()).asked === 0, 'permission was asked for on a hub that tells no device');
    await t.done();
  }
  { // ── a hub with Notices off: no corner, and the bookcase is where it was
    const t = await phone('off', 'grant', { on: false }), { page, where } = t;
    check(where, !(await t.load()), 'a hub with Notices off shows the control');
    check(where, await page.evaluate(() => document.getElementById('corner').childElementCount === 0 && getComputedStyle(document.getElementById('corner')).display === 'none' &&
      document.getElementById('notices').hidden && !document.body.classList.contains('has-corner') && document.getElementById('case').getBoundingClientRect().top === 0),
      'a hub with Notices off moved the bookcase or left an empty corner');
    await t.done();
  }
  { // ── a second Reader on the device: it stops being told, and they are not signed up unasked
    const t = await phone('second-reader', 'grant'), { page, where } = t;
    await t.load(); await t.open();
    await page.locator('[data-n="tell"]').click();
    check(where, await t.says('.n-say', 'This phone is told of Notices.'), 'the first Reader could not be told');
    const st = hub.state(), before = st.posts.length;
    st.reader = 'reader-two';
    st.notices.push({ id: 20, to: 'reader-two', kind: 'ready', title: 'Your library is ready', body: '', url: '/', at: st.now, seen: false });
    check(where, await t.load(), 'the control did not appear for the second Reader');
    check(where, await t.count() === '1', `the second Reader's count is "${await t.count()}"`);
    await t.open();
    check(where, await page.locator('.n-item').count() === 1, 'the second Reader sees the first Reader’s Notices');
    check(where, await t.says('.n-do', 'Tell me on this phone'), 'the second Reader is told on a device they never asked for');
    const push = await t.push();
    check(where, !push.sub && push.unsubscribed === 1 && push.asked === 0, `the device is still subscribed: ${JSON.stringify(push)}`);
    check(where, t.posts('/notices/subscribe', before).length === 0, 'the device was handed to the hub as the second Reader’s');
    await t.done();
  }
  { // ── the hub signs with another key (its secret changed): the device subscribes again, and the Reader is not asked twice
    const t = await phone('key-changed', 'grant'), { page, where } = t;
    await t.load(); await t.open();
    await page.locator('[data-n="tell"]').click();
    check(where, await t.says('.n-say', 'This phone is told of Notices.'), 'the Reader could not be told');
    const st = hub.state(), before = st.posts.length, first = (await t.push()).sub.endpoint;
    st.key = signingKey(); st.devices = [];
    await t.load(); await t.open();
    check(where, await t.says('.n-say', 'This phone is told of Notices.'), 'after the key changed the device is no longer told');
    const push = await t.push(), told = t.posts('/notices/subscribe', before);
    check(where, push.asked === 0 && push.subscribed === 1 && push.sub.key === st.key && push.sub.endpoint !== first, `the device did not subscribe again with the new key: ${JSON.stringify(push)}`);
    check(where, told.length === 1 && told[0].fields.endpoint === push.sub.endpoint && st.devices.length === 1, 'the hub was not told of the new subscription');
    await t.done();
  }
  { // ── a token from before a hub restart is renewed, once
    const t = await phone('token', 'grant'), { page, where } = t;
    await t.load();
    hub.state().csrf = crypto.randomBytes(12).toString('hex');
    await t.open();
    await page.waitForFunction(() => { const b = document.querySelector('#corner .n-count'); return b && b.hidden; }, null, { timeout: 3000 }).catch(() => {});
    const seen = t.posts('/notices/seen');
    check(where, seen.length === 2 && seen[0].status === 403 && seen[1].status === 204 && await t.count() === '', `with an old token the page posted ${JSON.stringify(seen.map(e => e.status))}`);
    await t.done();
  }
  { // ── a Notice whose words are markup, and whose address is another site: shown as words, opening the bookcase
    const now = Math.floor(Date.now() / 1000);
    const t = await phone('markup', 'grant', { notices: [
      { id: 1, to: 'reader-one', kind: 'shared', title: '<img src=x onerror="alert(1)"> is Shared', body: '<script>alert(2)</script>"><b>bold</b>', url: '//elsewhere.example.org/', at: now, seen: false },
      { id: 2, to: 'reader-one', kind: 'shared', title: 'A', body: '', url: 'javascript:alert(3)', at: now - 1, seen: false },
      { id: 3, to: 'reader-one', kind: 'shared', title: 'B', body: '', url: '/\\elsewhere.example.org', at: now - 2, seen: false },
      { id: 4, to: 'reader-one', kind: 'shared', title: 'A title long enough to wrap onto a second and a third line of the sheet on a phone, as a Series name can', body: 'Averyveryverylongwordwithnobreaksinitatallthatwouldotherwisepushthesheetwiderthanthephone'.repeat(2), url: '/', at: now - 3, seen: true }
    ] }), { page, where } = t;
    await t.load(); await t.open();
    const rows = await page.evaluate(() => [...document.querySelectorAll('.n-item')].map(li => ({ title: li.querySelector('.n-t').textContent, href: li.querySelector('a').getAttribute('href'),
      made: li.querySelectorAll('img, script, .n-b b').length })));
    check(where, rows.length === 4 && rows[0].title === '<img src=x onerror="alert(1)"> is Shared' && rows.every(r => r.made === 0), `markup in a Notice was not shown as words: ${JSON.stringify(rows)}`);
    check(where, rows.every(r => r.href === '/'), `a Notice opens another site: ${JSON.stringify(rows.map(r => r.href))}`);
    check(where, await page.evaluate(() => document.querySelector('.n-sheet').scrollWidth <= document.querySelector('.n-sheet').clientWidth + 1 && document.documentElement.scrollWidth <= innerWidth + 1), 'a long word makes the sheet scroll sideways');
    check(where, await t.small('#notices') === '', `under 44px with long words: ${await t.small('#notices')}`);
    await t.shot('long-words');
    await t.done();
  }
  { // ── many Notices: the sheet scrolls inside itself and Close stays reachable; a count past 99 is said so
    const now = Math.floor(Date.now() / 1000);
    const t = await phone('many', 'grant', { notices: Array.from({ length: 120 }, (_, i) => ({ id: i + 1, to: 'reader-one', kind: 'shared', title: `Book ${i + 1} is Shared with you`, body: 'The ebook is on your bookcase.', url: '/', at: now - i * 600, seen: false })) }), { page, where } = t;
    await t.load();
    check(where, await t.count() === '99+', `a count past 99 reads "${await t.count()}"`);
    await t.shot('many-corner');
    await t.open();
    check(where, await page.evaluate(() => { const s = document.querySelector('.n-sheet'), r = s.getBoundingClientRect(); return r.top >= 0 && r.bottom <= innerHeight + 1 && s.scrollHeight > s.clientHeight && document.querySelectorAll('.n-item').length === 50; }),
      'a long list does not scroll inside the sheet');
    await t.shot('many');
    await t.done();
  }
}

/* ───────── the service worker's part, run here ─────────
   sw-notices.js in a made-up worker scope: what it shows for a push, and what
   a tap on a notification does. */
async function workerPart() {
  const where = 'worker';
  const origin = 'https://hoard.example.org';
  const source = fs.readFileSync(path.join(APP, 'assets', 'sw-notices.js'), 'utf8');
  const scope = whose => {
    const handlers = {}, shown = [], opened = [], focused = [], told = [];
    const windows = [];
    const self = {
      location: { origin }, hoardReader: async () => whose,
      addEventListener: (name, handler) => { handlers[name] = handler; },
      registration: { showNotification: async (title, options) => { shown.push(Object.assign({ title }, options)); } },
      clients: { matchAll: async () => windows, openWindow: async url => { opened.push(url); } }
    };
    vm.runInNewContext(source, { self, URL });
    const fire = async (name, event) => { const waits = []; handlers[name](Object.assign({ waitUntil: p => waits.push(p) }, event)); await Promise.all(waits); return waits.length; };
    const client = url => { const c = { url, focus: async () => { focused.push(url); }, postMessage: m => told.push([url, m]) }; windows.push(c); return c; };
    return { handlers, shown, opened, focused, told, fire, client, self };
  };
  const data = value => ({ json: () => { if (typeof value !== 'string') return value; throw new SyntaxError('not JSON'); } });

  let w = scope('reader-one');
  check(where, Object.keys(w.handlers).sort().join() === 'notificationclick,push', `the worker's part handles ${Object.keys(w.handlers)}`);
  check(where, Object.keys(w.self).length === 5, 'the worker\'s part left a name of its own in the worker\'s scope');
  // a push is shown as the hub wrote it, and an open bookcase is told
  w.client(origin + '/');
  let waited = await w.fire('push', { data: data({ title: 'Glass Tide is here', body: 'The audiobook you asked for is on your bookcase.', url: '/', tag: 'notice-3', for: 'reader-one' }) });
  check(where, waited === 1 && w.shown.length === 1 && w.shown[0].title === 'Glass Tide is here' && w.shown[0].body === 'The audiobook you asked for is on your bookcase.' &&
    w.shown[0].tag === 'notice-3' && w.shown[0].data.url === '/' && w.shown[0].icon === '/assets/icon-192.png', `a push showed ${JSON.stringify(w.shown)}`);
  check(where, w.told.length === 1 && w.told[0][1].notice === true, 'the open bookcase was not told of the push');
  // a push that cannot be read, or says nothing, is still shown: a phone ends the subscription of an app that shows nothing
  for (const [name, event] of [['no data', {}], ['not JSON', { data: data('plain words') }], ['a number', { data: data(7) }], ['nothing in it', { data: data({}) }]]) {
    w = scope('reader-one');
    await w.fire('push', event);
    check(where, w.shown.length === 1 && w.shown[0].title === 'Book Hoard' && w.shown[0].data.url === '/', `a push with ${name} showed ${JSON.stringify(w.shown)}`);
  }
  // the address a tap opens is a page of the hub, whatever the push says
  for (const [given, want] of [['/readers', '/readers'], ['/readers?x=1', '/readers?x=1'], ['https://elsewhere.example.org/a', '/'], ['//elsewhere.example.org/a', '/'], ['javascript:alert(1)', '/'], [origin + '/readers', '/readers'], [7, '/'], ['', '/']]) {
    w = scope('reader-one');
    await w.fire('push', { data: data({ title: 'News', url: given }) });
    check(where, w.shown.length === 1 && w.shown[0].data.url === want, `a push for ${JSON.stringify(given)} opens ${w.shown[0] && w.shown[0].data.url}`);
  }
  // long words are cut, not shown whole
  w = scope('reader-one');
  await w.fire('push', { data: data({ title: 'T'.repeat(500), body: 'B'.repeat(900), tag: 'x'.repeat(200) }) });
  check(where, w.shown[0].title.length === 120 && w.shown[0].body.length === 300 && w.shown[0].tag.length === 64, 'a long push is shown whole');
  // a Notice for another Reader than the one this device is kept for says only that there is one
  w = scope('reader-two');
  await w.fire('push', { data: data({ title: 'Ember Ledger is Shared with you', body: 'The ebook is on your bookcase.', url: '/readers', tag: 'notice-2', for: 'reader-one' }) });
  check(where, w.shown.length === 1 && w.shown[0].title === 'Book Hoard' && w.shown[0].body === 'There is news for another Reader.' && w.shown[0].data.url === '/' &&
    !JSON.stringify(w.shown).includes('Ember'), `another Reader's Notice showed ${JSON.stringify(w.shown)}`);
  // a device nobody is known on yet shows the Notice as it came
  w = scope('');
  await w.fire('push', { data: data({ title: 'Your library is ready', for: 'reader-one' }) });
  check(where, w.shown[0].title === 'Your library is ready', 'a device with no Reader named hid a Notice');

  // a tap: the notification closes; a window at that page comes forward; otherwise the page is opened
  const tap = async (w, url) => { let closed = 0; const waited = await w.fire('notificationclick', { notification: { close: () => { closed++; }, data: url === undefined ? undefined : { url } } }); return closed === 1 && waited === 1; };
  w = scope('reader-one');
  w.client(origin + '/readers'); w.client(origin + '/');
  check(where, await tap(w, '/') && w.focused.join() === origin + '/' && w.opened.length === 0, `a tap with the bookcase open focused ${w.focused} and opened ${w.opened}`);
  w = scope('reader-one');
  w.client(origin + '/');
  check(where, await tap(w, '/readers') && w.focused.length === 0 && w.opened.join() === '/readers', `a tap for Readers with only the bookcase open focused ${w.focused} and opened ${w.opened}`);
  w = scope('reader-one');
  w.client('https://elsewhere.example.org/');
  check(where, await tap(w, '/') && w.focused.length === 0 && w.opened.join() === '/', 'a tap focused a window of another site');
  for (const bad of ['https://elsewhere.example.org/', '//elsewhere.example.org/', undefined, 7]) {
    w = scope('reader-one');
    check(where, await tap(w, bad) && w.opened.join() === '/', `a tap on a notification for ${JSON.stringify(bad)} opened ${w.opened}`);
  }
  console.log('worker done');
}

(async () => {
  if (shots) fs.mkdirSync(shots, { recursive: true });
  await workerPart();
  const hub = await startStandIn();
  try {
    for (const browserName of browsers) {
      const browser = await playwright[browserName].launch(browserName === 'chromium' ? { args: ['--no-sandbox'] } : {});
      for (const name of Object.keys(sizes)) for (const scheme of ['light', 'dark']) await tour({ browser, browserName, hub, name, scheme });
      await once({ browser, browserName, hub });
      await browser.close();
    }
  } finally { hub.server.close(); hub.server.closeAllConnections(); }
  console.log(failed ? `${failed} failed` : 'notices click test passed');
  process.exit(failed ? 1 : 0);
})().catch(e => { console.error(e); process.exit(1); });
