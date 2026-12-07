#!/usr/bin/env node
// Headless check of the installable shell and the sign-in trial page. TEST ONLY.
//
// It puts a sign-on stand-in in front of a running hub and drives Chromium
// through it. The stand-in adds the sign-on headers for one Reader, and can
// lapse (answer every hub path with a redirect to a sign-on page) or go dark
// (drop every connection), which a page behind a service worker sees as no
// network. The hub must trust loopback peers, which is its default.
//
// It fails unless: the worker registers for the whole site without the HTTP
// cache and takes control; the bookcase reloads from the kept copy when the
// network is gone; a lapsed sign-in reaches the sign-on page and leaves the kept
// copy alone, whether the sign-on redirects or answers 200 with its own page;
// the kept bookcase is marked with the Reader's name; another Reader signing in
// empties what the device kept, even when localStorage no longer says who was
// here; and the trial page says "still signed in", "sign-in lapsed" and "no connection" at
// the right times.
//
// Usage:
//   PLAYWRIGHT=/path/to/node_modules/playwright-core node scripts/shell-check.js http://127.0.0.1:8080
//
// FRONT_PORT is the stand-in's loopback port (default 19311). SHOTS names a
// directory for pictures of the trial page at phone and desktop size, light
// and dark. CHROMIUM may name the browser binary.
const http = require('node:http');
const path = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT || 'playwright-core');

const hub = process.argv[2];
if (!hub) { console.error('usage: shell-check.js <hub url>'); process.exit(2); }
const frontPort = Number(process.env.FRONT_PORT || 19311);
const front = `http://127.0.0.1:${frontPort}`;
const SIGN_ON = '/sign-on-stand-in';

// ───────── the sign-on stand-in ─────────
const door = { reader: 'reader-one', lapsed: false, page: false, dark: false, gone: false, noCover: false };
const proxy = http.createServer((req, res) => {
  if (door.dark) { req.socket.destroy(); return; }
  // a proxy whose hub is stopped still answers, with its own page
  if (door.gone && !req.url.startsWith('/assets/')) { res.writeHead(502, { 'Content-Type': 'text/html' }); res.end('<h1>502 Bad Gateway</h1>'); return; }
  // the hub no longer has this cover: the Book left the Reader's bookcase
  if (door.noCover && req.url.startsWith('/covers/')) { res.writeHead(404, { 'Content-Type': 'text/plain' }); res.end('not found'); return; }
  if (req.url === SIGN_ON) { res.writeHead(200, { 'Content-Type': 'text/html' }); res.end('<!doctype html><title>Sign-on stand-in</title><h1 id="sign-on">Sign in</h1>'); return; }
  // like the sign-on proxy: static files need no session, everything else does
  if (door.lapsed && !req.url.startsWith('/assets/')) { res.writeHead(302, { Location: SIGN_ON }); res.end(); return; }
  // a sign-on that answers an ended session in place, with its page and 200
  if (door.page && !req.url.startsWith('/assets/')) { res.writeHead(200, { 'Content-Type': 'text/html' }); res.end('<!doctype html><title>Sign-on stand-in</title><h1 id="sign-on">Sign in</h1>'); return; }
  const headers = { ...req.headers, host: new URL(hub).host };
  for (const name of Object.keys(headers)) if (name.startsWith('x-authentik-')) delete headers[name];
  if (!req.url.startsWith('/assets/')) Object.assign(headers, { 'x-authentik-username': door.reader, 'x-authentik-name': door.reader === 'reader-one' ? 'Reader One' : 'Reader Two' });
  const up = http.request(hub + req.url, { method: req.method, headers }, (answer) => { res.writeHead(answer.statusCode, answer.headers); answer.pipe(res); });
  up.on('error', () => { res.writeHead(502); res.end(); });
  req.pipe(up);
});

let failed = 0;
const check = (ok, what) => { if (!ok) { failed++; console.log(`FAIL ${what}`); } else console.log(`ok   ${what}`); };
const until = async (page, fn, arg, what) => {
  try { await page.waitForFunction(fn, arg, { timeout: 15000 }); check(true, what); return true; } catch (e) { check(false, `${what} (waited 15 s)`); return false; }
};
const kept = (page) => page.evaluate(async () => { const r = await (await caches.open('shell-v1')).match('/'); return !!r && (await r.text()).includes(' data-case="'); });
// whose bookcase the device keeps, as the worker wrote it in Cache Storage
const whose = (page) => page.evaluate(async () => { const r = await (await caches.open('shell-v1')).match('/'); return r ? r.headers.get('X-Hoard-Reader') : null; });

async function shell(browser) {
  const context = await browser.newContext({ viewport: { width: 390, height: 844 } });
  const page = await context.newPage();
  const errors = [];
  page.on('pageerror', (e) => errors.push(String(e)));

  // first visit: the worker registers and takes control without a second load
  await page.goto(front + '/');
  if (!await until(page, () => !!navigator.serviceWorker.controller, null, 'the worker controls the bookcase')) return context.close();
  const reg = await page.evaluate(async () => { const r = await navigator.serviceWorker.ready; return { scope: r.scope, cache: r.updateViaCache, script: r.active.scriptURL }; });
  check(reg.scope === front + '/' && reg.cache === 'none' && reg.script === front + '/assets/sw.js',
    `the worker is /assets/sw.js for the whole site, checked past the HTTP cache (${JSON.stringify(reg)})`);
  await until(page, async () => !!(await (await caches.open('shell-v1')).match('/')), null, 'the first visit keeps the bookcase');
  await until(page, async () => (await (await caches.open('shell-v1')).keys()).some((r) => r.url.includes('/assets/case.js?v=')), null, 'the first visit keeps the versioned files');
  await until(page, async () => { const r = await (await caches.open('shell-v1')).match('/'); return !!r && r.headers.get('X-Hoard-Reader') === 'reader-one'; }, null, 'the kept bookcase is marked with the Reader it is kept for');
  const live = await page.evaluate(() => document.getElementById('case').dataset.case);

  // no network: the kept bookcase opens, with its script and styles
  door.dark = true;
  await page.reload();
  check(await page.evaluate(() => !!document.getElementById('case') && document.getElementById('case').childElementCount > 0), 'with no network the kept bookcase opens and its script runs');
  check(await page.evaluate(() => document.getElementById('case').dataset.case) === live, 'the kept bookcase is the one last seen');
  check(await page.evaluate(() => getComputedStyle(document.getElementById('case')).position) === 'relative', 'the kept bookcase has its styles');
  check(await page.evaluate(async () => { await document.fonts.ready; return document.fonts.check('16px "Instrument Sans"'); }), 'the kept bookcase has its font');
  check(await page.evaluate(() => fetch('/api/case').then(() => false, () => true)), 'with no network /api/case fails: the worker never answers for the API');
  const other = await context.newPage();
  check(await other.goto(front + '/trial').then(() => false, () => true), 'with no network another page fails: only the bookcase is kept');
  await other.close();
  door.dark = false;

  // the hub stopped behind its proxy: the proxy's 502 is no bookcase either
  door.gone = true;
  await page.reload();
  check(await page.evaluate(() => { const c = document.getElementById('case'); return !!c && c.dataset.case; }) === live, 'with the hub stopped behind its proxy the kept bookcase opens');
  check(await kept(page), 'the proxy\'s 502 page did not replace the kept bookcase');
  door.gone = false;

  // a kept cover: a proxy's 502 leaves it, and the hub's own 404 takes it away
  const COVER = '/covers/cabs:fixture-not-on-the-bookcase';
  const cover = () => page.evaluate(async (at) => !!(await (await caches.open('covers-v1')).match(at)), COVER);
  const ask = () => page.evaluate(async (at) => { const r = await fetch(at); return r.status + ' ' + await r.text(); }, COVER);
  await page.goto(front + '/');
  await page.evaluate(async (at) => { await (await caches.open('covers-v1')).put(at, new Response('kept-cover', { headers: { 'Content-Type': 'image/png' } })); }, COVER);
  door.gone = true;
  check(await ask() === '200 kept-cover', 'a kept cover is answered from the device');
  await page.waitForTimeout(500);
  check(await cover(), 'a proxy\'s 502 leaves a kept cover where it is');
  door.gone = false;
  door.noCover = true;
  check(await ask() === '200 kept-cover', 'a kept cover is answered once more while the hub is asked');
  await until(page, async (at) => !(await (await caches.open('covers-v1')).match(at)), COVER, 'a kept cover the hub answers 404 for is forgotten');
  check(/^404 /.test(await ask()), 'and is not answered again');
  door.noCover = false;

  // lapsed: the redirect to the sign-on goes through, and the kept copy stays
  door.lapsed = true;
  await page.goto(front + '/');
  check(page.url() === front + SIGN_ON && await page.locator('#sign-on').count() === 1, `a lapsed sign-in lands on the sign-on page (${page.url()})`);
  await page.goto(front + '/assets/app.webmanifest');
  check(await kept(page), 'the sign-on page did not replace the kept bookcase');
  door.lapsed = false;
  door.page = true;
  await page.goto(front + '/');
  check(page.url() === front + '/' && await page.locator('#sign-on').count() === 1, 'a sign-on that answers 200 in place shows its page');
  await page.waitForTimeout(500);
  await page.goto(front + '/assets/app.webmanifest');
  check(await kept(page), 'a sign-on page answered with 200 did not replace the kept bookcase');
  door.page = false;

  // another Reader: everything the device kept goes, and the bookcase is kept again
  await page.goto(front + '/');
  await page.evaluate(async () => {
    await (await caches.open('saved-audio-v1')).put('/_saved/fixture/0', new Response('fixture'));
    await new Promise((done, fail) => { const open = indexedDB.open('hoard.saved'); open.onupgradeneeded = () => open.result.createObjectStore('books'); open.onsuccess = () => { open.result.close(); done(); }; open.onerror = fail; });
  });
  // nothing in localStorage says who was here: the worker's own record does
  await page.evaluate(() => localStorage.clear());
  door.reader = 'reader-two';
  await page.reload();
  await until(page, async () => { const r = await (await caches.open('shell-v1')).match('/'); return !!r && r.headers.get('X-Hoard-Reader') === 'reader-two'; }, null, 'the device notices the other Reader');
  await until(page, async () => !(await caches.has('saved-audio-v1')), null, "the other Reader does not inherit the last Reader's Saved Books");
  await until(page, async () => !(await indexedDB.databases()).some((d) => d.name === 'hoard.saved'), null, 'the list of Saved Books is gone too');
  check(await kept(page) && await whose(page) === 'reader-two', "the other Reader's bookcase is kept in its place");
  door.reader = 'reader-one';

  check(errors.length === 0, `no script errors (${errors.join(' | ')})`);
  await context.close();
}

async function trial(browser) {
  const sizes = { phone: { width: 390, height: 844 }, desktop: { width: 1440, height: 900 } };
  for (const [name, viewport] of Object.entries(sizes)) for (const scheme of ['light', 'dark']) {
    const where = `trial ${name}/${scheme}`;
    const context = await browser.newContext({ viewport, colorScheme: scheme, hasTouch: name === 'phone' });
    const page = await context.newPage();
    const errors = [];
    page.on('pageerror', (e) => errors.push(String(e)));
    page.on('console', (m) => { if (m.type() === 'error' && !/Failed to load resource/.test(m.text())) errors.push(m.text()); });
    await page.goto(front + '/trial');
    await page.evaluate(() => document.fonts.ready);
    const status = page.locator('#signin');
    await until(page, () => /^Still signed in/.test(document.getElementById('signin').textContent), null, `${where}: opening the page says still signed in`);
    await until(page, () => document.getElementById('f-worker').textContent === 'In control of this page', null, `${where}: the page reports the worker in control`);
    check((await page.locator('main').innerText()).includes('Reader One'), `${where}: the page names the Reader`);
    check(await page.locator('#f-mode').innerText() === 'Browser tab', `${where}: a browser tab is not called a home-screen app`);
    check(/ used of /.test(await page.locator('#f-space').innerText()), `${where}: the page reports space`);
    check(await page.locator('#f-last').innerText() === 'This is the first time', `${where}: a first opening is called the first`);
    check(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), `${where}: the page does not scroll sideways`);
    const small = await page.evaluate(() => [...document.querySelectorAll('#trial button:not([hidden]), #trial a:not([hidden]), #steps label')]
      .filter((e) => e.getBoundingClientRect().height < 44).map((e) => e.textContent.trim()));
    check(small.length === 0, `${where}: every control is at least 44px tall (${small.join(', ')})`);

    await page.locator('#steps input[value="worked"]').first().check();
    await page.locator('#steps input[value="failed"]').nth(1).check();
    if (process.env.SHOTS) await page.screenshot({ path: path.join(process.env.SHOTS, `trial-${name}-${scheme}.png`), fullPage: true });

    door.lapsed = true;
    await page.locator('#check').click();
    await until(page, () => /^Sign-in lapsed/.test(document.getElementById('signin').textContent), null, `${where}: a lapsed sign-in is reported`);
    check(await page.locator('#again').isVisible(), `${where}: a lapsed sign-in offers to sign in again`);
    if (process.env.SHOTS && name === 'phone') await page.locator('#trial section').first().screenshot({ path: path.join(process.env.SHOTS, `trial-lapsed-${scheme}.png`) });
    door.lapsed = false;
    door.dark = true;
    await page.locator('#check').click();
    await until(page, () => /^No connection/.test(document.getElementById('signin').textContent), null, `${where}: no network is not called a lapse`);
    door.dark = false;
    await page.locator('#check').click();
    await until(page, () => /^Still signed in/.test(document.getElementById('signin').textContent), null, `${where}: signing in again is reported`);
    check(await status.getAttribute('data-result') === 'signed-in' && await page.locator('#again').isHidden(), `${where}: the offer to sign in again goes away`);

    const text = await page.locator('#result').inputValue();
    check(['Opened as: browser tab', '- Worked: Sign in with your password', '- Did not work: Sign in with a passkey', '- Not tried: Open the app the next day',
      ': sign-in lapsed', ': no connection, not checked', 'asked, browser tab: still signed in'].every((line) => text.includes(line)), `${where}: the result records the checks and the checklist`);
    check(!/reader/i.test(text), `${where}: the result does not name the Reader`);

    await page.reload();
    await until(page, () => document.getElementById('f-opens').textContent === '2', null, `${where}: a second opening is counted`);
    check(await page.locator('#f-last').innerText() !== 'This is the first time', `${where}: the earlier opening is remembered`);
    check(await page.locator('#steps input[value="worked"]').first().isChecked(), `${where}: the checklist is remembered`);
    check(errors.length === 0, `${where}: no script errors (${errors.join(' | ')})`);
    await context.close();
  }
}

(async () => {
  await new Promise((done) => proxy.listen(frontPort, '127.0.0.1', done));
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM || undefined, args: ['--no-sandbox'] });
  try {
    await shell(browser);
    await trial(browser);
  } finally {
    await browser.close();
    proxy.close();
    proxy.closeAllConnections();
  }
  console.log(failed ? `${failed} check(s) failed` : 'shell-check: all checks passed');
  process.exit(failed ? 1 : 0);
})().catch((e) => { console.error(e); process.exit(1); });
