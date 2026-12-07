#!/usr/bin/env node
// Headless click test for the player and Save for offline.
//
// It starts scripts/listen-stand-in.js (a stand-in hub with synthetic Books
// and a generated tone) and drives the real page assets against it at phone
// and desktop size, in both themes: Listen, pause, the sheet, a chapter,
// speed, the sleep timer, progress posts, Save for offline, playing the Saved
// copy with the network off, Remove, and what the bar says when a Book cannot
// play or the sign-in has lapsed. It fails on a script error, a blocked
// inline style, a control under 44px or a bookcase that moves when the bar
// appears.
//
// Then, once for each browser on a phone: a finished Book that is opened and
// closed, a device whose clock is ten minutes behind, open-close-open in one
// breath, Remove in the middle of a save (in this tab and from another), a
// sign-on that answers 200 with its page, and a second Reader on the device.
//
// Usage, in the pinned Playwright image as e2e/shots.sh runs it:
//   PLAYWRIGHT=/tmp/node_modules/playwright-core node scripts/listen-click-test.js
//
// PORT picks the loopback port (default 19210). BROWSERS is "chromium" (the
// default) or "chromium,webkit". SHOTS names a directory for screenshots.
//
// "The network off" is Playwright's offline switch in Chromium. In Playwright's
// WebKit that switch fails every request of the page before the service worker
// is asked, so a Saved Book could never answer; there the stand-in itself is
// stopped, which is a hub that really cannot be reached, and the page is told
// by hand when it is back. The steps that run once for each browser stop the
// stand-in in Chromium too.
const playwright = require(process.env.PLAYWRIGHT || 'playwright-core');
const path = require('path');
const { start } = require('./listen-stand-in.js');

const port = +process.env.PORT || 19210;
const shots = process.env.SHOTS || '';
const browsers = (process.env.BROWSERS || 'chromium').split(',').map(s => s.trim()).filter(Boolean);
const sizes = { phone: { width: 390, height: 844 }, desktop: { width: 1440, height: 900 } };
let failed = 0;
const check = (where, ok, what) => { if (!ok) { failed++; console.log(`FAIL ${where}: ${what}`); } return ok; };
const near = (x, want, slack) => Math.abs(x - want) <= slack;

// script errors of a page, less the noise each browser makes when a request finds no network
function watch(page, browserName) {
  const errors = [];
  // WebKit's words for a request that found no network (it reports them as errors of the page too), and the
  // stylesheet Playwright's WebKit adds to take a picture
  const webkitNoise = t => browserName === 'webkit' && /Fetch API cannot load |FetchEvent\.respondWith received an error|Refused to apply a stylesheet/.test(t);
  page.on('pageerror', e => { if (!webkitNoise(String(e))) errors.push(String(e)); });
  page.on('console', m => { if (m.type() !== 'error' || /Failed to load resource|ERR_INTERNET_DISCONNECTED/.test(m.text())) return;
    if (webkitNoise(m.text())) return;
    errors.push(m.text());
  });
  return errors;
}

// what a step does to a page and asks of it
function kit({ page, context, browserName, server, name, scheme }) {
  const shot = async what => { if (shots) await page.screenshot({ path: path.join(shots, `${browserName === 'chromium' ? '' : browserName + '-'}${name}-${scheme}-${what}.png`) }); };
  const audio = () => page.evaluate(() => { const a = document.querySelector('#player audio'); return { paused: a.paused, t: a.currentTime, rate: a.playbackRate }; });
  const playing = (after, ms = 8000) => page.waitForFunction(t => { const a = document.querySelector('#player audio'); return !a.paused && !a.seeking && a.currentTime > t; }, after, { timeout: ms }).then(() => true, () => false);
  const paused = (ms = 8000) => page.waitForFunction(() => document.querySelector('#player audio').paused, null, { timeout: ms }).then(() => true, () => false);
  const state = (want, ms = 8000) => page.waitForSelector(`#player[data-state="${want}"]`, { timeout: ms, state: 'attached' }).then(() => true, () => false);
  const small = scope => page.evaluate(sel => [...document.querySelectorAll(sel + ' button,' + sel + ' a,' + sel + ' input')].filter(e => {
    const r = e.getBoundingClientRect(); return r.width && getComputedStyle(e).visibility !== 'hidden' && (r.width < 43.5 || r.height < 43.5);
  }).map(e => (e.getAttribute('aria-label') || e.textContent || e.className).trim()).join(', '), scope);
  const rects = () => page.evaluate(() => [...document.querySelectorAll('#case, #lair, .bay, .face.big, .bay .sp')].map(e => {
    const r = e.getBoundingClientRect(); return [r.x, r.y, r.width, r.height].map(Math.round).join(' ');
  }).join(' | '));
  const sheetOpen = async () => { if (!(await page.locator('#player.open').count())) { await page.locator('.l-open').click(); await page.waitForSelector('#player.open', { state: 'attached' }); await page.waitForTimeout(380); } };
  const pull = async id => {
    // on a narrow shelf the Book may be folded into a bundle: open bundles until it stands
    for (let n = 0; n < 6 && !(await page.locator(`.bay [data-id="${id}"]`).count()); n++) { await page.locator('.bay:not(#find) .fold:not(.shut)').first().click(); await page.waitForTimeout(450); }
    const el = page.locator(`.bay [data-id="${id}"] [data-open], .bay [data-id="${id}"][data-open]`).first(); await el.scrollIntoViewIfNeeded(); await el.click(); await page.waitForTimeout(380); };
  // the hub out of reach, and back: the stand-in is really stopped
  const reach = async on => {
    if (!on) return new Promise(ok => { server.close(ok); server.closeAllConnections(); });
    await new Promise(ok => server.listen(port, '127.0.0.1', ok));
    await page.evaluate(() => dispatchEvent(new Event('online'))).catch(() => { /* a page that never loaded has nothing to tell */ });
  };
  const network = async on => browserName === 'chromium' ? context.setOffline(!on) : reach(on);
  // a tap on something that may not be there: the step fails, the test goes on
  const tap = sel => page.locator(sel).click({ timeout: 3000 }).then(() => true, () => false);
  const says = (sel, want, ms = 4000) => page.waitForFunction(([sel, want]) => { const e = document.querySelector(sel); return !!e && e.textContent === want; }, [sel, want], { timeout: ms }).then(() => true, () => false);
  return { shot, audio, playing, paused, state, small, rects, sheetOpen, pull, reach, network, tap, says };
}

// what this device holds of Saved Books: the pieces in the cache, the records, and what the page says
const held = page => page.evaluate(async () => {
  const pieces = await caches.has('saved-audio-v1') ? (await (await caches.open('saved-audio-v1')).keys()).map(k => new URL(k.url).pathname) : [];
  const records = await new Promise(ok => {
    const open = indexedDB.open('hoard.saved', 1);
    open.onupgradeneeded = () => open.result.createObjectStore('books', { keyPath: 'item' });
    open.onerror = () => ok(['unreadable']);
    open.onsuccess = () => {
      const db = open.result, all = db.transaction('books').objectStore('books').getAll();
      all.onsuccess = () => { db.close(); ok(all.result.map(r => r.item + (r.complete ? ' complete' : ' ' + r.done + '/' + r.count))); };
      all.onerror = () => { db.close(); ok(['unreadable']); };
    };
  });
  const seen = window.hoardSaved && window.hoardSaved.peek('item-ready');
  return { pieces, records, seen: seen ? (seen.complete ? 'complete' : 'part') : 'none' };
});
const nothingHeld = h => h.pieces.length === 0 && h.records.length === 0 && h.seen === 'none';

/* What needs no second look at every size and in both themes: once for each browser, on a phone. */
async function once({ browser, browserName, server, origin, get, log, asked }) {
  // a phone that has just opened the bookcase, under the service worker where there is one
  const phone = async (label, init) => {
    await get('/stand-in/set?reset=1');
    const context = await browser.newContext({ viewport: sizes.phone, hasTouch: true });
    if (init) await context.addInitScript(init);
    const page = await context.newPage(), errors = watch(page, browserName);
    await page.goto(origin + '/');
    const worker = await page.evaluate(() => 'serviceWorker' in navigator ? Promise.race([navigator.serviceWorker.ready.then(() => true), new Promise(ok => setTimeout(() => ok(false), 4000))]) : false);
    if (worker) await page.reload();
    await page.waitForTimeout(500);
    const canSave = await page.evaluate(() => !!(window.hoardSaved && window.hoardSaved.supported && navigator.serviceWorker.controller));
    const where = `${browserName}/once/${label}`;
    if (browserName === 'chromium') check(where, canSave, 'the service worker does not control the page, so nothing can be Saved');
    const tab = page.locator('.now a.tab[data-listen="item-ready"]');
    const done = async () => { check(where, errors.length === 0, errors.join(' | ')); await context.close(); console.log(`${where} done`); };
    return Object.assign({ context, page, where, canSave, tab, done }, kit({ page, context, browserName, server, name: 'phone', scheme: 'light' }));
  };
  const hide = (page, hidden) => page.evaluate(hidden => { Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden }); document.dispatchEvent(new Event('visibilitychange')); }, hidden);

  { // ── a finished Book that is opened and closed stays finished
    const t = await phone('finished'), { page, where } = t;
    await get('/stand-in/set?finished=item-short');
    // a browser that will not start sound by itself, as a phone often will not
    await page.evaluate(() => { HTMLMediaElement.prototype.play = () => Promise.reject(new DOMException('not allowed', 'NotAllowedError')); });
    const mark = (await log()).length;
    await t.pull('b7');
    await page.locator('#pull a[data-listen="item-short"]').click();
    check(where, await t.state('ready'), 'the finished Book did not open');
    await page.waitForFunction(() => document.querySelector('#player audio').readyState > 0, null, { timeout: 5000 }).catch(() => {});
    await page.waitForTimeout(300);
    await hide(page, true);
    await hide(page, false);
    await t.sheetOpen();
    await t.tap('.l-sheet [data-l="quit"]');
    await page.waitForTimeout(700);
    const posts = (await log()).slice(mark).filter(e => e.route === 'progress');
    check(where, posts.length === 0, `opening and closing a finished Book sent a place: ${JSON.stringify(posts)}`);
    check(where, (await get('/api/listen/item-short')).finished === true, 'opening and closing a finished Book un-finished it');
    check(where, await page.evaluate(() => { const at = JSON.parse(localStorage.getItem('hoard.listen.at:reader-one') || '{}')['item-short']; return !!at && at.f === 1 && at.u === 0; }), 'the device no longer holds the Book as finished');
    await t.done();
  }

  { // ── a device whose clock is ten minutes behind still saves, and does not jump back
    const t = await phone('clock', () => { const real = Date.now.bind(Date); Date.now = () => real() - 600000; }), { page, where, tab } = t;
    const toggle = '.l-bar [data-l="toggle"]';
    await tab.click();
    check(where, await t.state('ready') && await t.playing(240.2), 'the Book did not play');
    await page.waitForTimeout(1200);
    let mark = (await log()).length;
    await t.tap(toggle); await t.paused();
    let post = await asked(mark, e => e.route === 'progress' && e.status === 200);
    check(where, post && post.applied && post.age >= 0 && post.age < 5000 && post.at < Date.now() - 500000, `the place was not sent with its age: ${JSON.stringify(post)}`);
    await t.tap(toggle);
    await t.playing((await t.audio()).t + 0.8);
    mark = (await log()).length;
    await t.tap(toggle); await t.paused();
    post = await asked(mark, e => e.route === 'progress' && e.status === 200);
    await page.waitForTimeout(400);
    check(where, post && post.applied && near((await t.audio()).t, post.position, 1.5), `with the clock behind, a second pause was not saved or the player jumped back: ${JSON.stringify(post)}, now at ${(await t.audio()).t}s`);

    // a place this device could not send stands when the Book is opened again
    await get('/stand-in/set?refuse=1');
    await t.sheetOpen();
    await t.tap('.l-sheet [data-l="fwd"]');
    await page.waitForTimeout(300);
    const skipped = (await t.audio()).t;
    mark = (await log()).length;
    await t.tap('.l-sheet [data-l="quit"]');
    check(where, await asked(mark, e => e.route === 'progress' && e.status === 503), 'the stand-in did not refuse the place, so nothing was tested');
    await get('/stand-in/set?refuse=0');
    await tab.click();
    check(where, await t.state('ready') && await t.playing(skipped - 1, 6000) && near((await t.audio()).t, skipped + 2, 6), `the place this device had not sent gave way to the hub’s older one: it plays from ${(await t.audio()).t}s, not ${skipped}s`);

    // ── pause, then 30 seconds forward before the hub has answered: the skip is kept
    await page.waitForTimeout(600);
    await get('/stand-in/set?late=1000');
    mark = (await log()).length;
    await t.tap(toggle); await t.paused();
    const stopped = (await t.audio()).t;
    await t.tap('.l-bar [data-l="fwd"]');
    await hide(page, true);
    post = await asked(mark, e => e.route === 'progress' && e.status === 200 && near(e.position, stopped + 30, 2), 8000);
    check(where, post && post.applied && post.age >= 100 && post.age < 6000, `the skip after a pause was not saved with the age it had when it was sent: ${JSON.stringify(post || (await log()).slice(mark))}`);
    await get('/stand-in/set?late=0');
    await hide(page, false);
    await page.waitForTimeout(800);
    check(where, near((await t.audio()).t, stopped + 30, 2) && near((await get('/api/listen/item-ready')).position, stopped + 30, 2), `the skip after a pause was lost: the player is at ${(await t.audio()).t}s, paused at ${stopped}s`);
    await t.done();
  }

  { // ── open, close, open again while the first is still loading: one Book starts, once
    const t = await phone('taps'), { page, where } = t;
    await get('/stand-in/set?wait=500');
    await page.evaluate(() => {
      const a = document.querySelector('#player audio'), tab = document.querySelector('.now a.tab[data-listen="item-ready"]'), quit = document.querySelector('.l-bar [data-l="quit"]');
      window.starts = 0; a.addEventListener('loadstart', () => { window.starts++; });
      tab.click(); quit.click(); tab.click();
    });
    check(where, await t.state('ready') && await t.playing(240.2), 'after open, close, open the Book did not play');
    await page.waitForTimeout(1200);
    const starts = await page.evaluate(() => window.starts);
    check(where, starts === 1, `open, close, open started the Book ${starts} times`);
    await get('/stand-in/set?wait=0');
    await t.done();
  }

  { // ── the hub is too busy to join a Book: said as passing, and asked again without a tap
    const t = await phone('busy'), { page, where } = t;
    await get('/stand-in/set?queue=1');
    const mark = (await log()).length;
    await t.pull('b3');
    await page.locator('#pull a[data-listen="item-joining"]').click();
    check(where, await t.state('busy', 4000) && await page.locator('.l-say').innerText() === 'Busy getting other Books ready. Trying again shortly…', `a hub too busy to join the Book is shown as "${await page.locator('.l-say').innerText()}"`);
    check(where, await page.locator('.l-do').innerText() === '' && await t.small('.l-bar') === '', 'a busy hub is shown with something to press, or with a small control');
    if (shots) for (const [name, viewport] of Object.entries(sizes)) for (const scheme of ['light', 'dark']) {
      await page.setViewportSize(viewport); await page.emulateMedia({ colorScheme: scheme }); await page.waitForTimeout(250);
      await page.screenshot({ path: path.join(shots, `${browserName === 'chromium' ? '' : browserName + '-'}${name}-${scheme}-busy.png`) });
    }
    check(where, await t.state('joining', 13000), 'the Book was not asked for again after the hub was busy');
    check(where, await t.state('ready', 9000) && await t.playing(0), 'the Book did not play once the hub had room');
    check(where, (await log()).slice(mark).filter(e => e.route === 'manifest' && e.item === 'item-joining').length === 4, 'the hub was not asked once while busy and then every two seconds');
    await t.done();
  }

  { // ── the hub closes a stream nobody reads: after a pause the Book plays on past what had arrived
    const t = await phone('stall'), { page, where, tab } = t;
    await get('/stand-in/set?stall=1');
    const mark = (await log()).length;
    await tab.click();
    check(where, await t.state('ready'), 'the Book did not open');
    await t.playing(240.2, 4000);
    await page.evaluate(() => document.querySelector('#player audio').pause());
    await page.waitForTimeout(2200);
    const stalled = (await log()).slice(mark).some(e => e.route === 'stream' && e.stalled);
    await t.tap('.l-bar [data-l="toggle"]');
    const from = (await t.audio()).t;
    if (stalled) check(where, await t.playing(Math.max(from, 240) + 4, 15000), `after the hub closed the stream, Play did not go on: at ${(await t.audio()).t}s`);
    else console.log(`${where}: this browser asked for no byte range, so the stall is not tried`);
    await t.done();
  }

  { // ── Remove in the middle of a save leaves nothing behind
    const t = await phone('remove'), { page, where, tab } = t;
    if (t.canSave) {
      await tab.click();
      check(where, await t.state('ready'), 'the Book did not open');
      await t.sheetOpen();
      // a device that is slow to write: the save is stopped and removed while a piece is on its way into the cache
      await page.evaluate(() => {
        const put = Cache.prototype.put; window.putting = 0;
        Cache.prototype.put = async function (key, response) {
          if (String(key && key.url || key).includes('/_saved/')) { window.putting++; await new Promise(ok => setTimeout(ok, 900)); }
          return put.call(this, key, response);
        };
      });
      await t.tap('.l-save [data-l="save"]');
      check(where, await page.waitForFunction(() => window.putting > 0, null, { timeout: 8000 }).then(() => true, () => false), 'the save never wrote a piece, so nothing was tested');
      await t.tap('.l-save [data-l="hold"]');
      await t.tap('.l-save [data-l="unsave"]');
      await page.waitForTimeout(1800);
      let left = await held(page);
      check(where, nothingHeld(left) && await t.says('.l-save button', 'Save for offline'), `Remove during a save left something behind: ${JSON.stringify(left)}`);

      // and a save removed in another tab is not finished by this one
      await page.reload();
      await page.waitForTimeout(500);
      await get('/stand-in/set?slow=1200');
      await tab.click();
      check(where, await t.state('ready'), 'the Book did not open again');
      await t.sheetOpen();
      await t.tap('.l-save [data-l="save"]');
      check(where, await t.says('.l-save p', 'Saving · 4 MB of 10 MB', 9000), `the save did not get under way: "${await page.locator('.l-save p').innerText()}"`);
      const other = await t.context.newPage();
      await other.goto(origin + '/');
      await other.evaluate(async () => { await window.hoardSaved.ready; await window.hoardSaved.remove('item-ready'); });
      await page.waitForTimeout(5000);
      left = await held(page);
      check(where, nothingHeld(left) && await t.says('.l-save button', 'Save for offline'), `a save removed in another tab went on in this one: ${JSON.stringify(left)}, "${await page.locator('.l-save p').innerText()}"`);
      await other.close();
      await get('/stand-in/set?slow=0');
    }
    await t.done();
  }

  { // ── a sign-on that answers an ended session with its page and 200 is never kept as the app
    const t = await phone('sign-on'), { page, where } = t;
    if (t.canSave) {
      const keptHome = () => page.evaluate(async () => { const r = await (await caches.open('shell-v1')).match('/'); return !r ? 'nothing' : (await r.text()).includes(' data-case="') ? 'the bookcase' : 'another page'; });
      const keptScript = () => page.evaluate(async () => { await fetch('/assets/case.js?v=review'); await new Promise(ok => setTimeout(ok, 300)); const s = await caches.open('shell-v1'), r = await s.match('/assets/case.js?v=review'); if (r) await s.delete('/assets/case.js?v=review'); return !!r; });
      await page.waitForFunction(async () => !!(await (await caches.open('shell-v1')).match('/')), null, { timeout: 6000 }).catch(() => {});
      check(where, await keptHome() === 'the bookcase', `the device keeps ${await keptHome()}, so nothing was tested`);
      check(where, await keptScript(), 'a script of the app is not kept');
      await get('/stand-in/set?signon=2');
      await page.goto(origin + '/');
      check(where, await page.locator('#sign-on').count() === 1, 'the sign-on page was not shown');
      await page.waitForTimeout(600);
      check(where, await keptHome() === 'the bookcase', `after a sign-on page answered with 200 the device keeps ${await keptHome()}`);
      check(where, !(await keptScript()), 'a sign-on page answered with 200 was kept as a script');
      await get('/stand-in/set?signon=0');
      await t.reach(false);
      await page.goto(origin + '/').catch(() => {});
      check(where, await page.evaluate(() => { const c = document.getElementById('case'); return !!c && !!c.dataset.case; }).catch(() => false), 'with the hub out of reach the kept bookcase did not open');
      await t.reach(true);
    }
    await t.done();
  }

  { // ── the sign-on changes Readers while a Book is open: its place is not kept or sent as the new Reader’s
    const t = await phone('other'), { page, where, tab } = t;
    await tab.click();
    check(where, await t.state('ready') && await t.playing(240.2), 'the Book did not play');
    await page.waitForTimeout(2500); // far enough that pausing has a place to send
    await get('/stand-in/set?reader=reader-two&rotate=1');
    const from = (await log()).length;
    await t.tap('.l-bar [data-l="toggle"]');
    check(where, await page.waitForFunction(() => true, null, { timeout: 100 }).then(async () => { for (let i = 0; i < 40; i++) { if ((await log()).slice(from).some(e => e.route === 'progress' && e.status === 403)) return true; await page.waitForTimeout(100); } return false; }), 'pausing sent no place with the old token, so nothing was tested');
    const down = await page.waitForFunction(() => !document.body.classList.contains('listening'), null, { timeout: 8000 }).then(() => true, () => false);
    check(where, down, 'the last Reader’s Book stayed open for the next Reader');
    await page.waitForTimeout(800);
    const taken = (await log()).slice(from).filter(e => e.route === 'progress' && e.status === 200);
    check(where, taken.length === 0, `the last Reader’s place was sent as the next Reader’s: ${JSON.stringify(taken)}`);
    const theirs = await page.evaluate(() => localStorage.getItem('hoard.listen.at:reader-two') || '{}');
    check(where, !theirs.includes('item-ready'), `the last Reader’s place was kept as the next Reader’s: ${theirs}`);
    await t.done();
  }

  { // ── what the device keeps is one Reader’s: the worker answers for no other, and another Reader starts clean
    const t = await phone('readers'), { page, where, tab } = t;
    if (t.canSave) {
      await tab.click();
      check(where, await t.state('ready') && await t.playing(240.2), 'the Book did not play');
      await t.tap('.l-bar [data-l="toggle"]'); await t.paused();
      await t.sheetOpen();
      // the hub says this Reader has too many streams open: the piece is asked for again, and the save goes on
      await get('/stand-in/set?busy=2');
      const from = (await log()).length;
      await t.tap('.l-save [data-l="save"]');
      check(where, await t.says('.l-save p', 'Saved · 10 MB', 20000), `the Book was not Saved after the hub was busy: "${await page.locator('.l-save p').innerText()}"`);
      check(where, (await log()).slice(from).some(e => e.route === 'stream' && e.status === 429), 'the stand-in never said it was busy, so nothing was tested');
      const names = () => page.evaluate(async () => {
        const meta = await (await caches.open('saved-audio-v1')).match('/_saved/item-ready/meta'), home = await (await caches.open('shell-v1')).match('/');
        return (meta ? (await meta.json()).reader : 'no marker') + ' / ' + (home ? home.headers.get('X-Hoard-Reader') : 'no bookcase');
      });
      check(where, await names() === 'reader-one / reader-one', `the Saved Book and the kept bookcase are marked "${await names()}", not with the Reader’s name`);
      const mark = reader => page.evaluate(async reader => {
        const c = await caches.open('saved-audio-v1'), meta = await (await c.match('/_saved/item-ready/meta')).json();
        meta.reader = reader;
        await c.put('/_saved/item-ready/meta', new Response(JSON.stringify(meta), { headers: { 'Content-Type': 'application/json' } }));
        const s = await caches.open('shell-v1'), home = await s.match('/'), headers = new Headers(home.headers);
        headers.set('X-Hoard-Reader', reader);
        await s.put('/', new Response(await home.text(), { headers }));
      }, reader);
      const piece = () => page.evaluate(async () => { try { return (await fetch(window.hoardSaved.peek('item-ready').url, { headers: { Range: 'bytes=0-9' } })).status; } catch (e) { return 0; } });
      const opens = async () => { const other = await t.context.newPage(), ok = await other.goto(origin + '/').then(() => true, () => false); await other.close(); return ok; };
      await t.reach(false);
      check(where, await piece() === 206 && await opens(), 'with the hub out of reach the Reader’s own Saved Book and bookcase did not answer');
      await mark('reader-nine');
      check(where, await piece() === 0, 'a Book Saved for another Reader was played');
      check(where, !(await opens()), 'a bookcase kept for another Reader was opened');
      await mark('reader-one');
      await t.reach(true);

      // another Reader signs in, and nothing in localStorage says who was here before
      await page.evaluate(() => localStorage.clear());
      await get('/stand-in/set?reader=reader-two');
      await page.reload();
      const clean = await page.waitForFunction(async () => {
        const pieces = await caches.has('saved-audio-v1') ? await (await caches.open('saved-audio-v1')).keys() : [], home = await (await caches.open('shell-v1')).match('/');
        return pieces.length === 0 && !!home && home.headers.get('X-Hoard-Reader') === 'reader-two' && !!window.hoardSaved && !window.hoardSaved.peek('item-ready') && !document.querySelector('a[data-listen][data-saved]');
      }, null, { timeout: 8000 }).then(() => true, () => false);
      const left = await held(page);
      check(where, clean && nothingHeld(left), `another Reader was left the last Reader’s Saved Book or bookcase: ${JSON.stringify(left)}, marked "${await names()}"`);
    }
    await t.done();
  }
}

async function run(browserName, { server, origin, log: asked0 }) {
  const browser = await playwright[browserName].launch(browserName === 'chromium'
    ? { executablePath: process.env.CHROMIUM || undefined, args: ['--no-sandbox', '--autoplay-policy=no-user-gesture-required'] } : {});
  const get = p => fetch(origin + p).then(r => r.json());
  const log = async () => asked0();
  // wait until the stand-in has been asked something that fits, among what came after `from`
  const asked = async (from, fits, ms = 6000) => {
    for (const until = Date.now() + ms; Date.now() < until;) {
      const hit = (await log()).slice(from).find(fits); if (hit) return hit;
      await new Promise(ok => setTimeout(ok, 100));
    }
    return null;
  };

  for (const [name, viewport] of Object.entries(sizes)) for (const scheme of ['light', 'dark']) {
    const where = `${browserName}/${name}/${scheme}`;
    await get('/stand-in/set?reset=1');
    const context = await browser.newContext({ viewport, colorScheme: scheme, hasTouch: name === 'phone' });
    const page = await context.newPage();
    const errors = watch(page, browserName);
    const { shot, audio, playing, paused, state, small, rects, sheetOpen, pull, network, tap, says } = kit({ page, context, browserName, server, name, scheme });
    const listenTab = page.locator('.now a.tab[data-listen="item-ready"]');

    await page.goto(origin + '/');
    const worker = await page.evaluate(() => 'serviceWorker' in navigator ? Promise.race([navigator.serviceWorker.ready.then(() => true), new Promise(ok => setTimeout(() => ok(false), 4000))]) : false);
    if (worker) await page.reload();
    await page.evaluate(() => document.fonts.ready);
    await page.waitForTimeout(500);
    const canSave = await page.evaluate(() => !!(window.hoardSaved && window.hoardSaved.supported && navigator.serviceWorker.controller));
    if (browserName === 'chromium') check(where, canSave, 'the service worker does not control the page, so nothing can be Saved');
    else if (!canSave) console.log(`${where}: no service worker here, Save for offline is not tried`);

    // ── Listen opens the player in the page, and the case does not move
    check(where, await page.locator('#player').isHidden(), 'the player shows before anything is played');
    check(where, await listenTab.count() === 1, 'the Listen tab does not carry the Book to play');
    const before = await rects();
    await listenTab.click();
    check(where, await state('ready'), 'Listen did not open the player');
    check(where, await playing(240.2), 'the Book did not start playing from the Reader’s place');
    check(where, near((await audio()).t, 244, 5), `it plays from ${(await audio()).t}s, not from the place the hub holds (240s)`);
    check(where, page.url() === origin + '/', 'Listen left the page');
    check(where, await rects() === before, `the bookcase moved when the bar appeared:\n  ${before}\n  ${await rects()}`);
    check(where, await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), 'the page scrolls sideways with the bar');
    const bar = await page.locator('.l-bar').boundingBox();
    check(where, bar && bar.x >= 0 && bar.x + bar.width <= viewport.width + 1 && near(bar.y + bar.height, viewport.height, 1), 'the bar is not whole at the foot of the screen');
    check(where, (await page.locator('.l-open .l-t').innerText()) === 'Ember Tide', 'the bar does not name the Book');
    check(where, /left · Salt and Ash$/.test(await page.locator('.l-sub').innerText()), `the bar says "${await page.locator('.l-sub').innerText()}"`);
    check(where, await small('.l-bar') === '', `bar controls under 44px: ${await small('.l-bar')}`);
    check(where, await page.evaluate(() => { const m = navigator.mediaSession && navigator.mediaSession.metadata; return !navigator.mediaSession || (m && m.title === 'Ember Tide' && m.artist === 'Mara Example'); }), 'the lock screen is not told what is playing');
    await page.waitForTimeout(1600);
    await shot('bar');

    // ── pausing sends the Reader's place
    let mark = (await log()).length;
    await page.locator('.l-bar [data-l="toggle"]').click();
    check(where, await paused(), 'the bar did not pause');
    let post = await asked(mark, e => e.route === 'progress' && e.status === 200);
    check(where, post && post.applied && near(post.position, (await audio()).t, 2) && post.duration === 600 && post.finished === '0' && post.at > 1.7e12, `pausing did not send the place: ${JSON.stringify(post || (await log()).slice(mark))}`);
    check(where, await page.evaluate(() => { const at = JSON.parse(localStorage.getItem('hoard.listen.at:reader-one') || '{}')['item-ready']; return at && at.p > 240 && at.u === 0; }), 'the place is not kept on the device, or is still marked unsent');

    // ── the sheet
    await sheetOpen();
    const sheet = await page.locator('.l-sheet').boundingBox();
    check(where, sheet && sheet.x >= 0 && sheet.x + sheet.width <= viewport.width + 1 && sheet.y >= 0, 'the sheet does not fit the screen');
    check(where, await page.evaluate(() => document.querySelector('.l-sheet').contains(document.activeElement) && document.getElementById('case').inert), 'the sheet did not take the focus from the bookcase');
    check(where, await small('.l-sheet') === '', `sheet controls under 44px: ${await small('.l-sheet')}`);
    await shot('sheet');
    await page.keyboard.press('Escape');
    await page.waitForTimeout(380);
    check(where, await page.evaluate(() => !document.querySelector('#player.open') && document.activeElement.classList.contains('l-open') && !document.getElementById('case').inert), 'Escape did not put the sheet away and give the bookcase back');
    await sheetOpen();

    // ── a chapter
    mark = (await log()).length;
    await page.locator('.l-chs button').nth(3).click();
    check(where, await playing(360), 'tapping a chapter did not play it');
    check(where, near((await audio()).t, 362, 4), `chapter 4 starts at 360s, the player is at ${(await audio()).t}s`);
    check(where, await page.locator('.l-chs button[aria-current="true"] .t').innerText() === 'The Ferryman’s Ledger' && await page.locator('.l-ch').innerText() === 'The Ferryman’s Ledger', 'the chapter being read is not marked');
    // WebKit on Linux reads a short file whole, so only Chromium is held to this
    check(where, browserName !== 'chromium' || await asked(mark, e => e.route === 'stream' && e.status === 206, 3000) || (await log()).some(e => e.route === 'stream' && e.status === 206), 'the stream was never asked for a byte range');

    // ── speed, remembered
    await page.locator('[data-speed="1.5"]').click();
    check(where, (await audio()).rate === 1.5 && await page.locator('[data-speed="1.5"]').getAttribute('aria-pressed') === 'true', 'the speed did not change');
    check(where, await page.evaluate(() => localStorage.getItem('hoard.listen.speed:reader-one')) === '1.5', 'the speed is not remembered');

    // ── 30 forward, 15 back, and the scrubber
    let t0 = (await audio()).t;
    await page.locator('.l-sheet [data-l="fwd"]').click();
    await page.waitForTimeout(300);
    check(where, near((await audio()).t - t0, 30, 3), `forward moved ${(await audio()).t - t0}s`);
    t0 = (await audio()).t;
    await page.locator('.l-sheet [data-l="back"]').click();
    await page.waitForTimeout(300);
    check(where, near((await audio()).t - t0, -15, 3), `back moved ${(await audio()).t - t0}s`);
    await page.locator('.l-range').evaluate(r => { r.value = '100'; r.dispatchEvent(new Event('input', { bubbles: true })); r.dispatchEvent(new Event('change', { bubbles: true })); });
    await page.waitForTimeout(300);
    check(where, near((await audio()).t, 101, 3) && /^1:4\d$/.test(await page.locator('.l-now').innerText()), `the scrubber set ${(await audio()).t}s, shown as ${await page.locator('.l-now').innerText()}`);

    // ── the sleep timer, to the end of the chapter
    await page.locator('[data-sleep="end"]').click();
    check(where, / left$/.test(await page.locator('#l-sleep').innerText()), 'the sleep timer does not say how long is left');
    mark = (await log()).length;
    await page.locator('.l-range').evaluate(r => { r.value = '116'; r.dispatchEvent(new Event('input', { bubbles: true })); r.dispatchEvent(new Event('change', { bubbles: true })); });
    check(where, await paused(9000), 'the sleep timer did not stop at the end of the chapter');
    check(where, near((await audio()).t, 120, 1.5), `the sleep timer stopped at ${(await audio()).t}s, the chapter ends at 120s`);
    check(where, await page.locator('[data-sleep="off"]').getAttribute('aria-pressed') === 'true', 'the sleep timer did not switch itself off');
    post = await asked(mark, e => e.route === 'progress' && e.status === 200 && near(e.position, 120, 2));
    check(where, post, 'the place was not sent when the sleep timer stopped the Book');

    // ── a token from before a hub restart is renewed and the place sent again
    await get('/stand-in/set?rotate=1');
    mark = (await log()).length;
    await page.locator('.l-sheet [data-l="toggle"]').click();
    check(where, await playing(121), 'Play in the sheet did not play');
    await page.waitForTimeout(900);
    await page.locator('.l-sheet [data-l="toggle"]').click();
    check(where, await asked(mark, e => e.route === 'progress' && e.status === 403), 'the old token was not refused, so nothing was tested');
    check(where, await asked(mark, e => e.route === 'progress' && e.status === 200 && e.applied), 'the place was not sent again with a new token');

    // ── hidden and back: the place goes out, and a place from another device comes in
    await page.locator('.l-sheet [data-l="toggle"]').click();
    await playing(0);
    await page.waitForTimeout(1200);
    mark = (await log()).length;
    await page.evaluate(() => { Object.defineProperty(document, 'hidden', { configurable: true, get: () => true }); document.dispatchEvent(new Event('visibilitychange')); });
    check(where, await asked(mark, e => e.route === 'progress' && e.status === 200), 'hiding the app did not send the place');
    await page.locator('.l-sheet [data-l="toggle"]').click();
    await paused();
    await get('/stand-in/set?elsewhere=480');
    await page.evaluate(() => { Object.defineProperty(document, 'hidden', { configurable: true, get: () => false }); document.dispatchEvent(new Event('visibilitychange')); });
    check(where, await page.waitForFunction(() => document.querySelector('.l-now').textContent === '8:00', null, { timeout: 5000 }).then(() => true, () => false), `coming back did not take up the place from another device: ${await page.locator('.l-now').innerText()}`);

    if (canSave) {
      // ── no room: said plainly, nothing kept
      const measured = await page.evaluate(() => { if (!navigator.storage || !navigator.storage.estimate) return false; navigator.storage.estimate = async () => ({ quota: 5e6, usage: 4e6 }); return true; });
      if (measured) await page.locator('.l-save [data-l="save"]').click();
      check(where, !measured || await page.waitForFunction(() => /^Not enough room on this device\. This Book needs 10 MB and 1 MB is free\.$/.test(document.querySelector('.l-save p').textContent), null, { timeout: 4000 }).then(() => true, () => false), `no room is not said plainly: "${await page.locator('.l-save p').innerText()}"`);
      if (measured) await page.evaluate(() => { delete navigator.storage.estimate; });

      // ── Save for offline, stopped and resumed on the way
      await get('/stand-in/set?slow=700');
      mark = (await log()).length;
      await page.locator('.l-save [data-l="save"]').click();
      check(where, await page.waitForFunction(() => /^Saving · [48] MB of 10 MB$/.test(document.querySelector('.l-save p').textContent), null, { timeout: 8000 }).then(() => true, () => false), `saving does not say how far it is: "${await page.locator('.l-save p').innerText()}"`);
      await page.locator('.l-save').scrollIntoViewIfNeeded();
      check(where, await small('.l-save') === '', `Save controls under 44px: ${await small('.l-save')}`);
      await shot('saving');
      await page.locator('.l-save [data-l="hold"]').click();
      check(where, await page.waitForFunction(() => /^Saving stopped · /.test(document.querySelector('.l-save p').textContent), null, { timeout: 4000 }).then(() => true, () => false), 'Stop did not stop the save');
      await get('/stand-in/set?slow=0');
      await page.locator('.l-save [data-l="save"]').click();
      check(where, await page.waitForFunction(() => document.querySelector('.l-save p').textContent === 'Saved · 10 MB', null, { timeout: 20000 }).then(() => true, () => false), `the save did not finish: "${await page.locator('.l-save p').innerText()}"`);
      check(where, await page.locator('.l-save button').allInnerTexts().then(t => t.join() === 'Remove'), 'a Saved Book does not offer Remove');
      await shot('saved');
      const pieces = (await log()).slice(mark).filter(e => e.route === 'stream' && e.status === 206).map(e => e.range);
      check(where, ['bytes=0-4194303', 'bytes=4194304-8388607', 'bytes=8388608-9600043'].every(r => pieces.includes(r)), `the stream was not fetched in 4 MiB pieces: ${pieces.join(' ')}`);
      check(where, await page.evaluate(async () => (await (await caches.open('saved-audio-v1')).keys()).length) === 4, 'the cache does not hold three pieces and their marker');

      // ── the Saved copy answers, not the hub: first online, then with the network off
      await page.locator('.l-sheet [data-l="quit"]').click();
      check(where, await page.locator('#player').isHidden(), 'Close the player did not close it');
      mark = (await log()).length;
      await listenTab.click();
      await state('ready'); await sheetOpen();
      await page.locator('.l-chs button').nth(4).click();
      check(where, await playing(480), 'the Saved Book did not play');
      await page.waitForTimeout(700);
      check(where, !(await log()).slice(mark).some(e => e.route === 'stream'), `a Saved Book was still streamed from the hub: ${JSON.stringify((await log()).slice(mark))}`);
      await page.locator('.l-sheet [data-l="quit"]').click();
      const left = await page.evaluate(() => JSON.parse(localStorage.getItem('hoard.listen.at:reader-one'))['item-ready'].p);
      await network(false);
      mark = (await log()).length;
      await listenTab.click();
      check(where, await state('ready'), 'offline, Listen did not open the Saved Book');
      check(where, await playing(left - 1), 'offline, the Saved Book did not play on from the Reader’s place');
      await sheetOpen();
      await page.locator('.l-chs button').nth(1).click();
      check(where, await playing(120), 'offline, a chapter of the Saved Book did not play');
      check(where, near((await audio()).t, 122, 4), `offline, chapter 2 starts at 120s, the player is at ${(await audio()).t}s`);
      await page.locator('.l-chs button').nth(3).click();
      check(where, await playing(360) && near((await audio()).t, 362, 4), 'offline, seeking across pieces of the Saved copy failed');
      await page.locator('.l-sheet [data-l="toggle"]').click();
      await paused();
      await page.waitForTimeout(500);
      check(where, !(await log()).slice(mark).length, 'offline, something still reached the hub');
      check(where, await page.evaluate(() => JSON.parse(localStorage.getItem('hoard.listen.at:reader-one'))['item-ready'].u === 1), 'listening done offline is not kept to send later');
      await network(true);
      post = await asked(mark, e => e.route === 'progress' && e.status === 200 && e.applied && near(e.position, 362, 6));
      check(where, post, 'listening done offline was not sent when the connection came back');

      // ── Remove frees the space
      await page.locator('.l-save [data-l="unsave"]').click();
      check(where, await page.waitForFunction(() => { const b = document.querySelector('.l-save button'); return b && b.textContent === 'Save for offline'; }, null, { timeout: 4000 }).then(() => true, () => false), 'Remove did not offer Save for offline again');
      check(where, await page.evaluate(async () => (await (await caches.open('saved-audio-v1')).keys()).length) === 0, 'Remove left pieces in the cache');
      check(where, await page.evaluate(() => window.hoardSaved.peek('item-ready')) === undefined, 'Remove left the Book recorded as Saved');

      // ── a Saved copy the browser cleared a piece of is not called Saved, on load and before it is played
      const saveWhole = async () => { await tap('.l-save [data-l="save"]'); return says('.l-save p', 'Saved · 10 MB', 20000); };
      const losePiece = () => page.evaluate(async () => { const c = await caches.open('saved-audio-v1'); for (const k of await c.keys()) if (/\/1$/.test(new URL(k.url).pathname)) await c.delete(k); });
      const saveSays = async () => (await page.locator('.l-save p').innerText()) + ' [' + (await page.locator('.l-save button').allInnerTexts()).join(', ') + ']';
      const missing = 'Part of the Saved copy is missing · 4 MB of 10 MB [Resume, Remove]';
      check(where, await saveWhole(), 'the Book could not be Saved again');
      await losePiece();
      await page.reload();
      await page.waitForFunction(() => !!window.hoardSaved && window.hoardSaved.ready.then(() => true));
      await page.waitForTimeout(400);
      check(where, await page.evaluate(() => !document.querySelector('a[data-listen="item-ready"][data-saved]') && !(window.hoardSaved.peek('item-ready') || {}).complete), 'a copy with a piece missing is still called Saved on the bookcase');
      mark = (await log()).length;
      await listenTab.click();
      check(where, await state('ready') && await playing(0), 'a Book whose Saved copy lost a piece did not play');
      check(where, await asked(mark, e => e.route === 'stream' && e.item === 'item-ready', 3000), 'a Book whose Saved copy lost a piece was not played from the hub');
      await tap('.l-bar [data-l="toggle"]'); await paused();
      await sheetOpen();
      check(where, await saveSays() === missing, `a copy with a piece missing is shown as "${await saveSays()}"`);
      await page.locator('.l-save').scrollIntoViewIfNeeded();
      check(where, await small('.l-save') === '', `Save controls under 44px: ${await small('.l-save')}`);
      await shot('missing');
      check(where, await saveWhole() && await page.evaluate(async () => (await (await caches.open('saved-audio-v1')).keys()).length) === 4, 'Resume did not make the copy whole again');
      await losePiece();
      await tap('.l-sheet [data-l="quit"]');
      await listenTab.click();
      check(where, await state('ready') && await playing(0), 'a Book whose Saved copy lost a piece while the app was open did not play');
      await tap('.l-bar [data-l="toggle"]'); await paused();
      await sheetOpen();
      check(where, await saveSays() === missing, `before it is played, a copy with a piece missing is shown as "${await saveSays()}"`);
      check(where, await saveWhole(), 'Resume did not make the copy whole a second time');

      // ── the Book's files changed after it was Saved: the hub's stream plays, and the copy is called out of date
      await get('/stand-in/set?changed=1');
      await tap('.l-sheet [data-l="quit"]');
      mark = (await log()).length;
      await listenTab.click();
      check(where, await state('ready') && await playing(0), 'a Book whose files changed did not play');
      check(where, await asked(mark, e => e.route === 'stream' && e.item === 'item-ready' && e.status < 300, 3000), 'the Saved copy of a Book whose files changed was played, not the hub’s stream');
      await tap('.l-bar [data-l="toggle"]'); await paused();
      await sheetOpen();
      check(where, await saveSays() === 'The Saved copy is out of date · 10 MB [Remove]', `a copy of files that changed is shown as "${await saveSays()}"`);
      await page.locator('.l-save').scrollIntoViewIfNeeded();
      check(where, await small('.l-save') === '', `Save controls under 44px: ${await small('.l-save')}`);
      await shot('out-of-date');
      await tap('.l-save [data-l="unsave"]');
      check(where, await says('.l-save button', 'Save for offline') && await page.evaluate(async () => (await (await caches.open('saved-audio-v1')).keys()).length) === 0, 'Remove did not free a copy that was out of date');
    }

    // ── leaving the page sends the place as a beacon; coming back plays on at the remembered speed
    await page.locator('.l-sheet [data-l="toggle"]').click();
    await playing(0);
    await page.waitForTimeout(1300);
    mark = (await log()).length;
    await page.goto(origin + '/stand-in/audiobookshelf/away');
    post = await asked(mark, e => e.route === 'progress' && !/json/.test(e.accept) && e.status === 200);
    check(where, post, `leaving the page did not send the place as a beacon: ${JSON.stringify((await log()).slice(mark))}`);
    await page.goto(origin + '/');
    await page.waitForTimeout(400);
    await listenTab.click();
    check(where, await state('ready') && await playing(post ? post.position - 1 : 0), 'coming back did not play on');
    check(where, (await audio()).rate === 1.5, 'the remembered speed was not used');

    // ── a Book the hub is still joining: the bar waits, asks again, then plays
    await page.waitForTimeout(1300);
    mark = (await log()).length;
    await pull('b3');
    await page.locator('#pull a[data-listen="item-joining"]').click();
    check(where, await state('joining', 3000), 'a Book being joined is not shown as getting ready');
    // the Book that was playing falls silent, and its place is sent
    check(where, await page.evaluate(() => { const a = document.querySelector('#player audio'); return a.paused && !a.getAttribute('src'); }), 'the Book that was playing went on playing under the next one');
    check(where, await asked(mark, e => e.route === 'progress' && e.item === 'item-ready' && e.status === 200), 'the place in the Book that was playing was not sent when another was opened');
    check(where, await page.locator('.l-say').innerText() === 'Getting this Book ready to play…' && await page.locator('.l-note .l-t').innerText() === 'Glass Orchard', 'the bar does not say the Book is being made ready');
    check(where, !(await page.evaluate(() => document.getElementById('pull').classList.contains('on'))), 'the Book stayed pulled out behind the player');
    await shot('joining');
    check(where, await state('ready', 9000) && await playing(0), 'the joined Book did not start');
    check(where, (await log()).slice(mark).filter(e => e.route === 'manifest' && e.item === 'item-joining').length === 3, 'the hub was not asked again every two seconds until the Book was ready');

    // ── Books that cannot play here keep the way to Audiobookshelf
    for (const [id, item, want, words] of [['b4', 'item-multi', 'unsupported', 'This Book can’t play here yet.'], ['b5', 'item-failed', 'failed', 'This Book couldn’t be made ready to play.']]) {
      await pull(id);
      await page.locator(`#pull a[data-listen="${item}"]`).click();
      check(where, await state(want, 4000) && await page.locator('.l-say').innerText() === words, `${item} is not shown as ${want}`);
      const link = page.locator('.l-do a');
      check(where, await link.innerText() === 'Open in Audiobookshelf' && (await link.getAttribute('href')).endsWith('/stand-in/audiobookshelf/' + item), `${item} lost its Audiobookshelf link`);
      check(where, await small('.l-bar') === '', `controls under 44px when a Book cannot play: ${await small('.l-bar')}`);
      if (want === 'unsupported') { await page.waitForTimeout(400); await shot('cant'); }
    }
    await page.locator('.l-bar [data-l="quit"]').click();
    check(where, await page.locator('#player').isHidden() && !(await page.evaluate(() => document.body.classList.contains('listening'))), 'the bar did not close');
    await pull('b6');
    check(where, await page.locator('#pull a.btn').first().getAttribute('data-listen') === null, 'a Book the hub does not play was given to the player');
    await page.keyboard.press('Escape');
    await page.waitForTimeout(300);

    // ── a copy this Reader cannot open: Listen is the link it always was
    await pull('b10');
    await page.locator('#pull a[data-listen="item-gone"]').click();
    check(where, await page.waitForURL(u => u.pathname === '/stand-in/audiobookshelf/item-gone', { timeout: 4000 }).then(() => true, () => false), 'a Book the hub will not play for this Reader did not fall back to its link');
    await page.goto(origin + '/');
    await page.waitForTimeout(500);

    // ── a Book with no chapters and no cover
    await pull('b7');
    await page.locator('#pull a[data-listen="item-short"]').click();
    check(where, await state('ready') && await playing(0), 'a Book without chapters did not play');
    await sheetOpen();
    check(where, await page.locator('.l-chap').isHidden() && await page.locator('.l-sub').textContent().then(t => / left$/.test(t)), 'a Book without chapters shows a chapter list');
    await page.locator('.l-sheet [data-l="quit"]').click();

    // ── the sign-in has lapsed: before a Book is opened, and in the middle of one
    await get('/stand-in/set?lapsed=1');
    await listenTab.click();
    check(where, await state('signin', 4000) && await page.locator('.l-say').innerText() === 'Sign in again to keep listening.', 'a lapsed sign-in is not said');
    check(where, await page.locator('.l-do a').innerText() === 'Sign in again' && await page.locator('.l-do a').getAttribute('href') === '/', 'there is no Sign in again');
    await shot('signin');
    await get('/stand-in/set?lapsed=0');
    await page.locator('.l-bar [data-l="quit"]').click();
    await listenTab.click();
    check(where, await state('ready') && await playing(0), 'after signing in again the Book did not play');
    await page.waitForTimeout(1200);
    await get('/stand-in/set?lapsed=1');
    await page.locator('.l-bar [data-l="toggle"]').click();
    check(where, await state('signin', 4000), 'a sign-in that lapsed while listening is not said');
    await get('/stand-in/set?lapsed=0');
    await page.locator('.l-bar [data-l="quit"]').click();

    // ── the sleep timer in minutes goes by the clock on the wall
    await listenTab.click();
    await state('ready'); await playing(0);
    await sheetOpen();
    await page.locator('[data-sleep="15"]').click();
    await page.waitForTimeout(600);
    check(where, /^Sleep timer · 14:5\d left$/.test(await page.locator('#l-sleep').innerText()), `the timer says "${await page.locator('#l-sleep').innerText()}"`);
    check(where, !(await audio()).paused, 'the sleep timer stopped the Book at once');
    await page.evaluate(() => { const real = Date.now.bind(Date); Date.now = () => real() + 16 * 60000; });
    check(where, await paused(4000), 'the sleep timer did not stop the Book after its time');

    check(where, errors.length === 0, errors.join(' | '));
    await context.close();
    console.log(`${where} done`);
  }

  // the sheet does not slide for a Reader who asked for less motion
  await once({ browser, browserName, server, origin, get, log, asked });

  const calm = await browser.newContext({ viewport: sizes.phone, reducedMotion: 'reduce' });
  const page = await calm.newPage();
  await page.goto(origin + '/');
  check(browserName, await page.evaluate(() => getComputedStyle(document.querySelector('.l-sheet')).transitionDuration.split(',').every(d => parseFloat(d) === 0)), 'the sheet still moves under prefers-reduced-motion');
  await calm.close();
  await browser.close();
}

(async () => {
  const standIn = await start(port), server = standIn.server;
  try { for (const name of browsers) await run(name, standIn); }
  catch (e) { failed++; console.log(`FAIL the test itself stopped: ${e && e.stack || e}`); }
  server.close(); if (server.closeAllConnections) server.closeAllConnections();
  console.log(failed ? `${failed} failed` : 'all passed');
  process.exit(failed ? 1 : 0);
})();
