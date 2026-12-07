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
// by hand when it is back.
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
    const errors = [];
    // WebKit's words for a request that found no network (it reports them as errors of the page too), and the
    // stylesheet Playwright's WebKit adds to take a picture
    const webkitNoise = t => browserName === 'webkit' && /Fetch API cannot load |Refused to apply a stylesheet/.test(t);
    page.on('pageerror', e => { if (!webkitNoise(String(e))) errors.push(String(e)); });
    page.on('console', m => { if (m.type() !== 'error' || /Failed to load resource|ERR_INTERNET_DISCONNECTED/.test(m.text())) return;
      if (webkitNoise(m.text())) return;
      errors.push(m.text());
    });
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
    const listenTab = page.locator('.now a.tab[data-listen="item-ready"]');
    const network = async on => {
      if (browserName === 'chromium') return context.setOffline(!on);
      if (!on) return new Promise(ok => { server.close(ok); server.closeAllConnections(); });
      await new Promise(ok => server.listen(port, '127.0.0.1', ok));
      await page.evaluate(() => dispatchEvent(new Event('online')));
    };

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
    await page.locator('.l-bar [data-l="toggle"]').click();

    // ── a Book the hub is still joining: the bar waits, asks again, then plays
    mark = (await log()).length;
    await pull('b3');
    await page.locator('#pull a[data-listen="item-joining"]').click();
    check(where, await state('joining', 3000), 'a Book being joined is not shown as getting ready');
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
