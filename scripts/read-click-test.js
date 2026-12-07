#!/usr/bin/env node
// Headless click test for the app's own reader and its Save for offline.
//
// It starts scripts/read-stand-in.js (a stand-in hub with one synthetic Book)
// and drives the real page assets against it at phone and desktop size, in
// both themes: Read, a chapter in its frame, the Reader's place kept and sent,
// Next and Previous, Contents, a link inside the Book, text size, typeface and
// page colour. It fails on a script error, a blocked inline style, a control
// under 44px, a frame that is not sandboxed without scripts, or any request
// to another origin.
//
// Then, once for each browser on a phone: opening and closing without reading,
// a Book read to the end, a place read further on another device, a hub that
// refuses the place, Save for offline and reading with the hub out of reach,
// Remove, two tabs that save the same Book at once, a Book whose files
// changed, a Book taken away, a 404 that is not the hub's, a chapter the
// browser kept of a Book since taken away, a lapsed sign-in, a sign-on that
// answers 200 with its page, a PDF, a Reader with no Grimmory login, a second
// Reader on the device, and a hostile page, with more links than a page can
// carry, that the chapter policy and the sandbox must hold without the
// sanitiser's help.
//
// Usage, in the pinned Playwright image as e2e/shots.sh runs it:
//   PLAYWRIGHT=/tmp/node_modules/playwright-core node scripts/read-click-test.js
//
// ONCE=1 leaves out the pass over every size and theme. PORT picks the loopback port (default 19550; the port after it is taken as
// well, for an origin that is not the hub's). BROWSERS is "chromium" (the
// default) or "chromium,webkit". SHOTS names a directory for screenshots.
//
// "The hub out of reach" is the stand-in really stopped, in every browser:
// Playwright's own offline switch fails a page's requests in WebKit before the
// service worker is asked, so a Saved Book could never answer there.
const playwright = require(process.env.PLAYWRIGHT || 'playwright-core');
const path = require('path');
const { start } = require('./read-stand-in.js');

const port = +process.env.PORT || 19550;
const shots = process.env.SHOTS || '';
const browsers = (process.env.BROWSERS || 'chromium').split(',').map(s => s.trim()).filter(Boolean);
const sizes = { phone: { width: 390, height: 844 }, desktop: { width: 1440, height: 900 } };
let failed = 0;
const check = (where, ok, what) => { if (!ok) { failed++; console.log(`FAIL ${where}: ${what}`); } return ok; };
const near = (x, want, slack) => Math.abs(x - want) <= slack;

// What a page did that it should not have. refusals: the browser saying what it blocked, which
// is wanted of the hostile page and nowhere else.
function watch(page, browserName, origin) {
  const seen = { errors: [], refusals: [], outside: [] };
  // WebKit's words for a request that found no network, and the stylesheet Playwright's WebKit adds to take a picture
  const noise = t => /Failed to load resource|ERR_INTERNET_DISCONNECTED|ERR_CONNECTION_REFUSED/.test(t) ||
    (browserName === 'webkit' && /Fetch API cannot load |FetchEvent\.respondWith received an error|Refused to apply a stylesheet|Could not connect to the server|Load failed/.test(t));
  const refusal = t => /Refused to |Blocked script execution|Content Security Policy|sandbox|Blocked form submission|Not allowed to load/i.test(t);
  const take = t => { if (noise(t)) return; (refusal(t) ? seen.refusals : seen.errors).push(t); };
  page.on('pageerror', e => take(String(e)));
  page.on('console', m => { if (m.type() === 'error') take(m.text()); });
  // nothing the page or a chapter asks for may leave the hub's own origin
  page.on('request', r => { const u = r.url(); if (!u.startsWith(origin + '/') && !/^(data|blob|about):/.test(u)) seen.outside.push(u); });
  return seen;
}

// what a step does to a page and asks of it
function kit({ page, browserName, server, name, scheme, get }) {
  const shot = async what => { if (shots) await page.screenshot({ path: path.join(shots, `${browserName === 'chromium' ? '' : browserName + '-'}${name}-${scheme}-${what}.png`) }); };
  const state = (want, ms = 8000) => page.waitForSelector(`#reader[data-state="${want}"]`, { timeout: ms, state: 'attached' }).then(() => true, () => false);
  // the chapter is on the screen: its frame is shown and holds the page of that name
  const chapter = (file, ms = 8000) => page.waitForFunction(file => {
    const f = document.querySelector('#reader .r-frame');
    try { return !!f && !f.classList.contains('wait') && f.contentWindow.location.pathname.endsWith('/' + file) && !!f.contentDocument.body; } catch (e) { return false; }
  }, file, { timeout: ms }).then(() => true, () => false);
  const says = (sel, want, ms = 4000) => page.waitForFunction(([sel, want]) => { const e = document.querySelector(sel); return !!e && e.textContent === want; }, [sel, want], { timeout: ms }).then(() => true, () => false);
  const small = () => page.evaluate(() => [...document.querySelectorAll('#reader button, #reader a')].filter(e => {
    const r = e.getBoundingClientRect(); return r.width && getComputedStyle(e).visibility !== 'hidden' && (r.width < 43.5 || r.height < 43.5);
  }).map(e => (e.getAttribute('aria-label') || e.textContent || e.className).trim()).join(', '));
  // where the Reader is, as the page itself would measure it
  const at = () => page.evaluate(() => {
    const s = document.querySelector('.r-scroll'), f = document.querySelector('.r-frame'), max = s.scrollHeight - s.clientHeight;
    return { top: s.scrollTop, max, screen: s.clientHeight, fraction: max > 4 ? s.scrollTop / max : 0, tall: f ? f.getBoundingClientRect().height : 0, pc: document.querySelector('.r-pc').textContent, of: document.querySelector('.r-of').textContent };
  });
  // the Reader scrolls: the page is moved as a finger or a wheel would move it, to a fraction of the chapter
  const scroll = async fraction => {
    await page.evaluate(f => { const s = document.querySelector('.r-scroll'); s.scrollTop = Math.round(f * (s.scrollHeight - s.clientHeight)); }, fraction);
    await page.waitForTimeout(450);
  };
  // Nothing runs inside the frame, the test's own script included: the chapter is read from the page, as the reader reads it
  const inFrame = fn => page.evaluate(`(fn => { const f = document.querySelector('#reader .r-frame'); return fn(f.contentDocument, f.contentWindow); })(${fn.toString()})`);
  // a tap on something inside the chapter: it is scrolled to, as a Reader would, and tapped where it stands on the screen
  const tapIn = async (sel, words) => {
    const spot = await page.evaluate(([sel, words]) => {
      const s = document.querySelector('.r-scroll'), f = document.querySelector('#reader .r-frame');
      const el = [...f.contentDocument.querySelectorAll(sel)].find(e => !words || e.textContent.includes(words));
      if (!el) return null;
      s.scrollTop = Math.max(0, el.getBoundingClientRect().top - 200);
      const box = f.getBoundingClientRect(), r = el.getBoundingClientRect();
      return { x: box.left + r.left + Math.min(r.width / 2, 20), y: box.top + r.top + r.height / 2 };
    }, [sel, words || '']);
    if (!spot) return false;
    await page.waitForTimeout(150);
    await page.mouse.click(spot.x, spot.y);
    return true;
  };
  const pull = async id => {
    for (let n = 0; n < 6 && !(await page.locator(`.bay [data-id="${id}"]`).count()); n++) { await page.locator('.bay:not(#find) .fold:not(.shut)').first().click(); await page.waitForTimeout(450); }
    const el = page.locator(`.bay [data-id="${id}"] [data-open], .bay [data-id="${id}"][data-open]`).first(); await el.scrollIntoViewIfNeeded(); await el.click(); await page.waitForTimeout(380);
  };
  const read = async () => { await pull('b2'); await page.locator('#pull a[data-read="7"]').click(); };
  const close = async () => { await page.locator('#reader [data-r="quit"]').click(); await page.waitForSelector('#reader', { state: 'hidden' }); await page.waitForTimeout(250); };
  const sheet = async which => { await page.locator(`#reader .r-top [data-r="${which}"]`).click(); await page.waitForSelector(`#reader [data-sheet="${which}"]`, { state: 'visible' }); await page.waitForTimeout(260); };
  const done = async () => { await page.locator('#reader .r-sheet:not([hidden]) [data-r="shut"]').click(); await page.waitForTimeout(260); };
  const posts = async () => (await get('/stand-in/log')).filter(e => e.route === 'progress');
  // the hub out of reach, and back: the stand-in is really stopped
  const reach = async on => {
    if (!on) return new Promise(ok => { server.close(ok); server.closeAllConnections(); });
    await new Promise(ok => server.listen(port, '127.0.0.1', ok));
    await page.evaluate(() => dispatchEvent(new Event('online'))).catch(() => { /* a page that never loaded has nothing to tell */ });
  };
  return { shot, state, chapter, says, small, at, scroll, inFrame, tapIn, pull, read, close, sheet, done, posts, reach };
}

// what this device holds of Saved ebooks: the files in the cache, the records, and what the bookcase says
const held = page => page.evaluate(async () => {
  const files = await caches.has('saved-read-v1') ? (await (await caches.open('saved-read-v1')).keys()).map(k => new URL(k.url).pathname) : [];
  const records = await new Promise(ok => {
    const open = indexedDB.open('hoard.read', 1);
    open.onupgradeneeded = () => open.result.createObjectStore('books', { keyPath: 'book' });
    open.onerror = () => ok(['unreadable']);
    open.onsuccess = () => {
      const db = open.result, all = db.transaction('books').objectStore('books').getAll();
      all.onsuccess = () => { db.close(); ok(all.result.map(r => r.book + ' ' + r.reader)); };
      all.onerror = () => { db.close(); ok(['unreadable']); };
    };
  });
  return { files, records, marked: document.querySelectorAll('a[data-read][data-saved]').length };
});

/* A phone that has just opened the bookcase, under the service worker where there is one. */
async function phone({ browser, browserName, standIn, get }, label, init) {
  await get('/stand-in/set?reset=1');
  const context = await browser.newContext({ viewport: sizes.phone, hasTouch: true });
  if (init) await context.addInitScript(init);
  const page = await context.newPage(), seen = watch(page, browserName, standIn.origin);
  await page.goto(standIn.origin + '/');
  const worker = await page.evaluate(() => 'serviceWorker' in navigator ? Promise.race([navigator.serviceWorker.ready.then(() => true), new Promise(ok => setTimeout(() => ok(false), 4000))]) : false);
  if (worker) await page.reload();
  await page.waitForTimeout(500);
  const where = `${browserName}/once/${label}`;
  return Object.assign({ context, page, seen, where, worker }, kit({ page, browserName, server: standIn.server, name: 'once', scheme: label, get }));
}
const clean = (where, seen) => { check(where, seen.errors.length === 0, seen.errors.join(' | ')); check(where, seen.refusals.length === 0, 'the browser refused: ' + seen.refusals.join(' | ')); check(where, seen.outside.length === 0, 'asked of another origin: ' + seen.outside.join(' | ')); };

/* What needs no second look at every size and in both themes: once for each browser, on a phone. */
async function once(env) {
  const { browserName, get, standIn } = env;

  // ── opening a Book and closing it is not reading; reading is kept, sent and found again
  {
    const t = await phone(env, 'place'), { page, where } = t;
    await t.read();
    check(where, await t.state('ready') && await t.chapter('chapter-1.xhtml'), 'the Book did not open at its first chapter');
    await page.waitForTimeout(600);
    await t.close();
    await page.waitForTimeout(600);
    check(where, (await t.posts()).length === 0, 'opening and closing a Book wrote a place: ' + JSON.stringify(await t.posts()));
    check(where, await page.evaluate(() => !document.querySelector('#case').inert && !document.body.classList.contains('reading')), 'the bookcase stayed shut away after the reader closed');

    await t.read(); await t.chapter('chapter-1.xhtml');
    await t.scroll(.5);
    const mid = await t.at();
    check(where, near(mid.fraction, .5, .02) && /^\d+%$/.test(mid.pc) && mid.of === 'Section 1 of 3', `half way down chapter 1 the reader says ${JSON.stringify(mid)}`);
    await t.close();
    await page.waitForTimeout(700);
    let posts = await t.posts(), last = posts[posts.length - 1];
    check(where, posts.length >= 1 && last && last.href === 'OEBPS/chapter-1.xhtml' && near(last.fraction, .5, .02) && last.applied === true && last.age >= 0 && last.age < 5000 && last.finished === '0',
      'closing after reading did not send the place: ' + JSON.stringify(posts));
    check(where, last && /^epubcfi\(\/6\/2!\/4\/\d+\)$/.test(last.cfi), `the spot sent is ${last && last.cfi}`);
    // the place is measured on the page, from its own scroller, with the frame as tall as the chapter
    check(where, near(mid.tall, mid.max + mid.screen, 2), `the frame is ${mid.tall} tall and the page it scrolls in ${mid.max + mid.screen}`);

    // found again: from this device at once, and from the hub on a device that remembers nothing
    await t.read(); await t.chapter('chapter-1.xhtml'); await page.waitForTimeout(500);
    const again = await t.at();
    check(where, near(again.top, mid.top, 40), `opened again at ${again.top}, left at ${mid.top}`);
    await t.close();
    await page.evaluate(() => { Object.keys(localStorage).filter(k => k.startsWith('hoard.read.at:')).forEach(k => localStorage.removeItem(k)); });
    await page.reload(); await page.waitForTimeout(500);
    await t.read(); await t.chapter('chapter-1.xhtml'); await page.waitForTimeout(500);
    const fromHub = await t.at();
    check(where, near(fromHub.top, mid.top, 40), `the hub's place opened at ${fromHub.top}, left at ${mid.top}`);

    // a turn of the chapter is sent as it is made
    const before = (await t.posts()).length;
    await page.locator('#reader [data-r="next"]').click();
    check(where, await t.chapter('chapter-2.xhtml') && (await t.at()).of === 'Section 2 of 3', 'Next did not turn to chapter 2');
    await page.waitForTimeout(600);
    posts = await t.posts(); last = posts[posts.length - 1];
    check(where, posts.length > before && last.href === 'OEBPS/chapter-2.xhtml' && last.fraction === 0 && last.cfi.startsWith('epubcfi(/6/4!/4'), 'turning the chapter did not send the place: ' + JSON.stringify(last));

    // read to the end: finished, and a finished Book opens at its beginning without being started again
    await page.locator('#reader [data-r="next"]').click(); await t.chapter('chapter-3.xhtml');
    check(where, await page.locator('#reader [data-r="next"]').isDisabled(), 'Next is offered after the last chapter');
    await t.scroll(1);
    await t.close(); await page.waitForTimeout(700);
    posts = await t.posts(); last = posts[posts.length - 1];
    check(where, last.href === 'OEBPS/chapter-3.xhtml' && last.finished === '1', 'the end of the Book was not sent as finished: ' + JSON.stringify(last));
    const sent = posts.length;
    await t.read(); await t.chapter('chapter-1.xhtml'); await page.waitForTimeout(500);
    check(where, (await t.at()).top === 0 && await page.locator('#reader [data-r="prev"]').isDisabled(), 'a finished Book did not open at its beginning');
    await t.close(); await page.waitForTimeout(600);
    check(where, (await t.posts()).length === sent, 'opening a finished Book and closing it wrote a place');

    // Back closes the Book
    await t.read(); await t.chapter('chapter-1.xhtml');
    await page.goBack(); await page.waitForTimeout(400);
    check(where, await page.locator('#reader').isHidden() && page.url() === standIn.origin + '/', 'Back did not close the Book');
    clean(where, t.seen);
    await t.context.close(); console.log(`${where} done`);
  }

  // ── read further on another device: said, and the Reader chooses; a hub that refuses keeps the place for later
  {
    const t = await phone(env, 'elsewhere'), { page, where } = t;
    await t.read(); await t.chapter('chapter-1.xhtml');
    await t.scroll(.32);
    // the place this device holds waits unsent; six seconds on, the Reader reads to 80% somewhere else
    await page.waitForTimeout(6000);
    await get('/stand-in/set?elsewhere=80');
    await page.evaluate(() => { document.dispatchEvent(new Event('visibilitychange')); });
    check(where, await t.says('.r-else p', 'You’ve read further on another device: 80% of the Book.', 6000), 'reading further elsewhere is not said: ' + await page.locator('.r-else p').textContent());
    check(where, near((await t.at()).fraction, .32, .03), 'the page moved under the Reader before they chose');
    check(where, (await t.small()) === '', 'controls under 44px: ' + await t.small());
    await t.shot('elsewhere');
    await page.locator('.r-else [data-r="there"]').click();
    check(where, await t.chapter('chapter-3.xhtml') && near(Math.round(parseFloat((await t.at()).pc)), 80, 3), 'Go there did not go to the other place: ' + JSON.stringify(await t.at()));
    check(where, await page.locator('.r-else').isHidden(), 'the choice stayed on the screen');

    // Stay here: this place becomes the newer one
    await get('/stand-in/set?elsewhere=20');
    await page.evaluate(() => { document.dispatchEvent(new Event('visibilitychange')); });
    check(where, await t.says('.r-else p', 'You’ve read further on another device: 20% of the Book.', 6000), 'a second place elsewhere is not said');
    await page.locator('.r-else [data-r="stay"]').click();
    await page.waitForTimeout(700);
    let posts = await t.posts(), last = posts[posts.length - 1];
    check(where, last && last.href === 'OEBPS/chapter-3.xhtml' && last.applied === true, 'Stay here did not make this place the one kept: ' + JSON.stringify(last));

    // the hub cannot reach Grimmory: the place waits on the device and goes when it can
    await get('/stand-in/set?refuse=1');
    await page.locator('#reader [data-r="prev"]').click(); await t.chapter('chapter-2.xhtml');
    await t.scroll(.4); await page.waitForTimeout(500);
    await t.close(); await page.waitForTimeout(600);
    posts = await t.posts(); last = posts[posts.length - 1];
    check(where, last.status === 502 && await page.evaluate(() => { const k = Object.keys(localStorage).find(k => k.startsWith('hoard.read.at:')); return JSON.parse(localStorage.getItem(k))['7'].u === 1; }), 'a place the hub refused is not kept to send later');
    await get('/stand-in/set?refuse=0');
    await page.evaluate(() => dispatchEvent(new Event('online'))); await page.waitForTimeout(700);
    posts = await t.posts(); last = posts[posts.length - 1];
    check(where, last.status === 200 && last.applied && last.href === 'OEBPS/chapter-2.xhtml' && near(last.fraction, .4, .03) && last.age >= 600, 'the kept place was not sent when the hub could take it: ' + JSON.stringify(last));

    // a token from before the hub restarted: a new one is fetched and the place sent once more
    await get('/stand-in/set?rotate=1');
    await t.read(); await t.chapter('chapter-2.xhtml');
    await get('/stand-in/set?rotate=1');
    await t.scroll(.6); await t.close(); await page.waitForTimeout(900);
    posts = await t.posts();
    check(where, posts[posts.length - 2].status === 403 && posts[posts.length - 1].status === 200, 'a place refused for an old token was not sent again: ' + JSON.stringify(posts.slice(-2).map(p => p.status)));
    clean(where, t.seen);
    await t.context.close(); console.log(`${where} done`);
  }

  // ── Save for offline: the Book opens with the hub out of reach, pictures and all; Remove frees it
  {
    const t = await phone(env, 'saved'), { page, where } = t;
    const can = t.worker && await page.evaluate(() => !!navigator.serviceWorker.controller);
    check(where, can, 'the service worker does not control the page, so nothing can be Saved');
    if (can) {
      await t.read(); await t.chapter('chapter-1.xhtml');
      await t.sheet('text');
      check(where, await page.locator('.r-save [data-r="save"]').innerText() === 'Save for offline' && /^\d+ kB$/.test(await page.locator('.r-save .r-sz').innerText()), 'Save for offline is not offered with the size of the Book');
      await page.locator('.r-save [data-r="save"]').click();
      check(where, await page.waitForSelector('.r-save[data-mode="saved"]', { timeout: 8000 }).then(() => true, () => false), 'the Book was not Saved');
      check(where, /^Saved · \d+ kB$/.test(await page.locator('.r-save p').innerText()) && await page.locator('.r-save [data-r="unsave"]').innerText() === 'Remove', 'a Saved Book does not say so: ' + await page.locator('.r-save').innerText());
      check(where, (await t.small()) === '', 'controls under 44px: ' + await t.small());
      await t.shot('saved');
      let h = await held(page);
      check(where, h.records.join() === '7 reader-one' && h.files.includes('/_read/7') && h.files.filter(f => f.startsWith('/api/read/7/file/')).length === 7, 'what is kept: ' + JSON.stringify(h));
      await t.done();
      await t.scroll(.25);
      const left = await t.at();
      await t.close(); await page.waitForTimeout(600);
      check(where, h.marked >= 0 && await page.locator('a[data-read="7"][data-saved]').count() > 0, 'the bookcase does not say the Book is Saved');

      // the hub is gone: the Book opens from what the device keeps
      await t.reach(false);
      await t.read();
      check(where, await t.state('ready') && await t.chapter('chapter-1.xhtml'), 'the Saved Book did not open with the hub out of reach: ' + await page.evaluate(() => {
        const r = document.getElementById('reader'), f = r.querySelector('.r-frame'); let inside = 'no frame';
        try { if (f) inside = f.className + ' ' + f.contentWindow.location.href + ' ' + f.contentDocument.contentType; } catch (e) { inside = 'a frame that cannot be read: ' + e; }
        return r.dataset.state + ' "' + r.querySelector('.r-say').textContent + '" ' + inside + ' controlled=' + !!navigator.serviceWorker.controller;
      }));
      await page.waitForTimeout(500);
      check(where, near((await t.at()).top, left.top, 40), `the Saved Book opened at ${(await t.at()).top}, left at ${left.top}`);
      check(where, await t.inFrame(doc => getComputedStyle(doc.body).maxWidth !== 'none' && getComputedStyle(doc.documentElement).overflowY === 'hidden'), 'the Saved chapter came without the reader’s stylesheet');
      await page.locator('#reader [data-r="next"]').click();
      check(where, await t.chapter('chapter-2.xhtml'), 'the Saved Book did not turn to chapter 2');
      check(where, await page.waitForFunction(() => { const im = document.querySelector('.r-frame').contentDocument.querySelector('img'); return im && im.complete && im.naturalWidth === 320; }, null, { timeout: 5000 }).then(() => true, () => false), 'the Saved Book’s picture did not load');
      await t.sheet('contents');
      await page.locator('.r-toc button', { hasText: 'Part Two' }).click();
      check(where, await t.chapter('chapter-3.xhtml'), 'Contents did not open chapter 3 of the Saved Book');
      await t.scroll(.5); await t.close();
      await t.reach(true); await page.waitForTimeout(900);
      const posts = await t.posts(), last = posts[posts.length - 1];
      check(where, last && last.href === 'OEBPS/chapter-3.xhtml' && near(last.fraction, .5, .03) && last.applied, 'the place read offline was not sent when the hub came back: ' + JSON.stringify(last));

      // the files of the Book change: the Saved copy is out of date, and can be saved again
      await get('/stand-in/set?changed=1');
      await t.read(); await t.chapter('chapter-3.xhtml');
      await t.sheet('text');
      check(where, await page.locator('.r-save p').innerText().then(s => s.startsWith('The Saved copy is out of date')), 'an out-of-date Saved copy is not said: ' + await page.locator('.r-save').innerText());
      await page.locator('.r-save [data-r="save"]').click();
      check(where, await page.waitForSelector('.r-save[data-mode="saved"]', { timeout: 8000 }).then(() => true, () => false), 'the Book was not Saved again');
      // Remove
      await page.locator('.r-save [data-r="unsave"]').click();
      check(where, await page.waitForSelector('.r-save[data-mode="none:"]', { timeout: 4000 }).then(() => true, () => false), 'Remove did not remove the Saved copy');
      h = await held(page);
      check(where, h.files.length === 0 && h.records.length === 0 && h.marked === 0, 'after Remove the device still holds ' + JSON.stringify(h));

      // a second Reader on the device inherits nothing
      await page.locator('.r-save [data-r="save"]').click();
      await page.waitForSelector('.r-save[data-mode="saved"]', { timeout: 8000 });
      await t.done(); await t.close();
      await get('/stand-in/set?reader=reader-two');
      await page.reload(); await page.waitForTimeout(1500);
      h = await held(page);
      check(where, h.files.length === 0 && h.records.length === 0 && h.marked === 0, 'another Reader on the device finds ' + JSON.stringify(h));
      check(where, await page.evaluate(() => !Object.keys(JSON.parse(localStorage.getItem('hoard.read.at:reader-two') || '{}')).length), 'another Reader was given the last one’s place');

      // a Saved Book that is taken away goes from the device too
      await t.read(); await t.chapter('chapter-1.xhtml', 8000);
      await t.sheet('text'); await page.locator('.r-save [data-r="save"]').click();
      await page.waitForSelector('.r-save[data-mode="saved"]', { timeout: 8000 });
      await t.done(); await t.close();
      // a 404 that is not the hub's word, as a proxy that lost its way gives, takes nothing: the Saved copy opens
      await get('/stand-in/set?lost=1');
      await t.read();
      // at the chapter this Reader left it in, which is the stand-in's one place for the Book
      check(where, await t.state('ready') && await t.chapter('chapter-3.xhtml'), 'a 404 that was not the hub’s did not open the Saved copy: ' + await page.evaluate(() => {
        const r = document.getElementById('reader'), f = r.querySelector('.r-frame'); let inside = 'no frame';
        try { if (f) inside = f.className + ' ' + f.contentWindow.location.href; } catch (e) { inside = 'a frame that cannot be read'; }
        return r.dataset.state + ' "' + r.querySelector('.r-say').textContent + '" ' + inside;
      }));
      h = await held(page);
      check(where, h.records.join() === '7 reader-two' && h.files.includes('/_read/7') && h.files.length === 8, 'a 404 that was not the hub’s removed the Saved Book: ' + JSON.stringify(h));
      await t.close();
      await get('/stand-in/set?lost=0');
      // the hub's own word does
      await get('/stand-in/set?gone=1');
      await t.read();
      check(where, await t.state('gone') && await t.says('.r-say', 'This Book is no longer on your shelves.'), 'a Book taken away is not said');
      await t.shot('gone');
      h = await held(page);
      check(where, h.files.length === 0 && h.records.length === 0, 'a Book taken away is still kept: ' + JSON.stringify(h));
      await t.close();
    }
    clean(where, t.seen);
    await t.context.close(); console.log(`${where} done`);
  }

  // ── two tabs save the same Book at once: the marker never stands on part of a copy. Once with the
  //    browser's locks, which make the second tab wait, and once without, where the save looks again.
  for (const locks of [true, false]) {
    const noLocks = () => { try { Object.defineProperty(Navigator.prototype, 'locks', { get() { return undefined; }, configurable: true }); } catch (e) { /* the browser keeps its locks */ } };
    const t = await phone(env, locks ? 'tabs' : 'tabs-no-locks', locks ? null : noLocks), { page, where } = t;
    if (t.worker && await page.evaluate(() => !!navigator.serviceWorker.controller)) {
      const second = await t.context.newPage(), seen2 = watch(second, browserName, standIn.origin);
      await second.goto(standIn.origin + '/'); await second.waitForTimeout(500);
      const u = kit({ page: second, browserName, server: standIn.server, name: 'once', scheme: 'tabs', get });
      check(where, await page.evaluate(() => !!(navigator.locks && navigator.locks.request)) === locks, 'the browser’s locks are not as this pass wants them');
      await t.read(); await t.chapter('chapter-1.xhtml'); await t.sheet('text');
      await u.read(); await u.chapter('chapter-1.xhtml'); await u.sheet('text');
      await get('/stand-in/set?slow=200');
      // the cache is looked at over and over while the two save: a marker with a file missing is a torn copy
      await page.evaluate(() => {
        window.torn = [];
        window.looking = setInterval(async () => {
          const keys = (await (await caches.open('saved-read-v1')).keys()).map(k => new URL(k.url).pathname);
          const files = keys.filter(k => k.startsWith('/api/read/7/file/')).length;
          if (keys.includes('/_read/7') && files < 7) window.torn.push(files);
        }, 25);
      });
      await page.locator('.r-save [data-r="save"]').click();
      // the second tab starts when the first is most of the way through, and clears what the first has kept
      check(where, await page.waitForFunction(() => /^[5] of 7 files/.test((document.querySelector('.r-save .r-sz') || {}).textContent || ''), null, { timeout: 8000, polling: 20 }).then(() => true, () => false), 'the first tab did not get most of the way through its save');
      await second.locator('.r-save [data-r="save"]').click();
      const settled = p => p.waitForFunction(() => { const b = document.querySelector('.r-save'); return b && b.dataset.mode && b.dataset.mode !== 'saving'; }, null, { timeout: 20000 }).then(() => true, () => false);
      await page.waitForTimeout(300);
      check(where, await settled(page) && await settled(second), 'the two tabs did not finish saving');
      await page.waitForTimeout(300);
      const torn = await page.evaluate(() => { clearInterval(window.looking); return window.torn; });
      check(where, torn.length === 0, `the marker stood on a copy with only ${torn.join(', ')} of its 7 files`);
      const h = await held(page), modes = [await page.locator('.r-save').getAttribute('data-mode'), await second.locator('.r-save').getAttribute('data-mode')];
      const files = h.files.filter(f => f.startsWith('/api/read/7/file/')).length;
      check(where, h.files.includes('/_read/7') ? files === 7 && h.records.join() === '7 reader-one' : h.records.length === 0, 'what is kept after the two saves: ' + JSON.stringify(h));
      // with locks the second save waits its turn and both end Saved, and each tab says what the device holds
      if (locks) check(where, modes.join() === 'saved,saved' && h.files.includes('/_read/7'), `after the two saves the tabs say ${modes.join()} and the device holds ${JSON.stringify(h.files)}`);
      else check(where, modes.every(m => (m === 'saved') === h.files.includes('/_read/7')), `the tabs say ${modes.join()} and the device holds ${JSON.stringify(h.files)}`);
      // Remove in one tab is known in the other
      if (locks) {
        await page.locator('.r-save [data-r="unsave"]').click();
        check(where, await second.waitForSelector('.r-save[data-mode="none:"]', { timeout: 4000 }).then(() => true, () => false), 'the other tab still says the Book is Saved after Remove');
        const after = await held(second);
        check(where, after.files.length === 0 && after.records.length === 0, 'after Remove the device still holds ' + JSON.stringify(after));
      }
      await get('/stand-in/set?slow=0');
      clean(where, seen2);
    }
    clean(where, t.seen);
    await t.context.close(); console.log(`${where} done`);
  }

  // ── what the reader says when it cannot show the Book, and the Books it leaves to Grimmory
  {
    const t = await phone(env, 'refused'), { page, where } = t;
    // with the hub out of reach and nothing Saved
    await t.reach(false);
    await t.read();
    check(where, await t.state('offline') && await t.says('.r-say', 'You’re offline, and this Book isn’t Saved here.'), 'an unreachable hub is not said: ' + await page.locator('.r-say').textContent());
    check(where, (await t.small()) === '', 'controls under 44px: ' + await t.small());
    await t.shot('offline');
    await t.reach(true);
    check(where, await t.state('ready') && await t.chapter('chapter-1.xhtml'), 'the Book did not open when the hub came back');
    await t.close();

    // the sign-in has lapsed: before a Book is opened, and in the middle of one
    await get('/stand-in/set?lapsed=1');
    await t.read();
    check(where, await t.state('signin') && await t.says('.r-say', 'Sign in again to keep reading.'), 'a lapsed sign-in is not said');
    check(where, await page.locator('.r-do a').innerText() === 'Sign in again' && await page.locator('.r-do a').getAttribute('href') === '/', 'there is no Sign in again');
    check(where, (await t.small()) === '', 'controls under 44px: ' + await t.small());
    await t.shot('signin');
    await get('/stand-in/set?lapsed=0');
    await t.close();
    await t.read(); await t.chapter('chapter-1.xhtml');
    await get('/stand-in/set?lapsed=1');
    await page.locator('#reader [data-r="next"]').click();
    check(where, await t.state('signin'), 'a sign-in that lapsed while reading is not said');
    await get('/stand-in/set?lapsed=0');
    await t.close();
    // a sign-on that answers with its own page and 200 is not shown as a chapter
    await t.read(); await t.chapter('chapter-1.xhtml');
    await get('/stand-in/set?signon=1');
    await page.locator('#reader [data-r="next"]').click();
    check(where, await t.state('signin'), 'a sign-on page answered with 200 is not taken for a lapsed sign-in');
    check(where, await page.locator('#reader .r-frame').count() === 0, 'the sign-on page was left in the frame');
    await get('/stand-in/set?signon=0');
    await t.close();

    // the files changed while the Book was open: it is opened again where the Reader was
    await t.read(); await t.chapter('chapter-1.xhtml');
    await t.scroll(.5);
    await get('/stand-in/set?changed=1');
    await page.locator('#reader [data-r="next"]').click();
    check(where, await t.state('ready') && await t.chapter('chapter-1.xhtml'), 'a Book whose files changed did not open again');
    await page.waitForTimeout(600);
    check(where, near((await t.at()).fraction, .5, .08) && await t.inFrame(doc => doc.body.textContent.includes('A line added since.')), 'the Book that changed did not open where the Reader was, in its new text');
    await t.close();

    // the Book is taken away while it is open: a chapter the browser has from a moment ago is not shown again
    await t.read(); await t.chapter('chapter-1.xhtml');
    await page.locator('#reader [data-r="next"]').click(); await t.chapter('chapter-2.xhtml');
    await page.locator('#reader [data-r="prev"]').click(); await t.chapter('chapter-1.xhtml');
    await get('/stand-in/set?gone=1');
    await page.locator('#reader [data-r="next"]').click();
    check(where, await t.state('gone') && await page.locator('#reader .r-frame').count() === 0, 'a chapter the browser kept was shown after the Book was taken away: the reader is ' + await page.locator('#reader').getAttribute('data-state'));
    await get('/stand-in/set?gone=0');
    await t.close();

    // a PDF, and a Book the hub does not find: Read is the link it always was, or the Book is said to be gone
    await t.pull('b3');
    await page.locator('#pull a[data-read="8"]').click();
    check(where, await page.waitForURL(u => String(u).includes('/stand-in/grimmory/book-8'), { timeout: 5000 }).then(() => true, () => false), 'Read on a PDF did not go to Grimmory');
    await page.goto(standIn.origin + '/'); await page.waitForTimeout(500);
    // a Reader the hub keeps no Grimmory login for: Read is never taken from the link
    await get('/stand-in/set?account=0');
    await page.reload(); await page.waitForTimeout(700);
    await t.pull('b2');
    await page.locator('#pull a[data-read="7"]').click();
    check(where, await page.waitForURL(u => String(u).includes('/stand-in/grimmory/book-7'), { timeout: 5000 }).then(() => true, () => false), 'a Reader with no Grimmory login did not keep the link');
    await get('/stand-in/set?account=1');
    clean(where, t.seen);
    await t.context.close(); console.log(`${where} done`);
  }

  // ── a hostile page: the chapter policy and the sandbox hold without the sanitiser's help
  {
    const t = await phone(env, 'hostile'), { page, where, seen } = t;
    await t.read(); await t.chapter('chapter-1.xhtml');
    await t.sheet('contents');
    await page.locator('.r-toc button', { hasText: 'Part Two' }).click();
    await t.chapter('chapter-3.xhtml');
    clean(where, seen);
    await t.tapIn('a', 'A page that should not be trusted');
    check(where, await t.chapter('hostile.xhtml'), 'the link to the hostile page was not followed');
    await page.waitForTimeout(800);
    const targets = await page.evaluate(() => document.querySelectorAll('#reader .r-links .r-link').length);
    check(where, targets > 0 && targets <= 1500, `a page of 4000 links has ${targets} targets laid over it`);
    check(where, await t.tapIn('#lure') && await t.tapIn('#send'), 'the hostile page has nothing to tap');
    await page.waitForTimeout(800);
    check(where, await page.title() === 'Book Hoard', `the page's title is now "${await page.title()}"`);
    check(where, await t.inFrame((doc, win) => !win.ran && doc.title === 'Hostile'), 'a script ran inside the chapter');
    check(where, await t.inFrame(doc => { const s = getComputedStyle(doc.getElementById('styled')); return s.position === 'static' && s.color !== 'rgb(255, 0, 0)' && s.letterSpacing === 'normal'; }), 'a style of the chapter’s own was applied');
    check(where, await t.inFrame(doc => [...doc.images].every(im => !im.naturalWidth)), 'a picture from outside the Book was shown');
    check(where, await t.inFrame((doc, win) => win.frames.length === 0 || (() => { try { return !win.frames[0].document.body.children.length; } catch (e) { return true; } })()), 'a frame inside the chapter was filled');
    check(where, await t.chapter('hostile.xhtml', 500), 'the hostile page took the frame somewhere else');
    // the browser may name a request it then blocks; what counts is what reached the other origin
    check(where, standIn.reached().length === 0, 'the hostile page reached another origin: ' + standIn.reached().join(' | '));
    check(where, seen.errors.length === 0, seen.errors.join(' | '));
    check(where, !(await t.posts()).some(p => p.href === null), 'the hostile page’s form was sent: ' + JSON.stringify(await t.posts()));
    // every browser says what it blocked; none of it may be about anything but the hostile page
    check(where, seen.refusals.length > 0, 'the browser refused nothing of the hostile page');
    // the Reader's way out is still theirs
    await page.locator('#reader [data-r="prev"]').click();
    check(where, await t.chapter('chapter-2.xhtml'), 'Previous did not lead out of the hostile page');

    // From a Saved copy, with the hub out of reach, the frame carries no sandbox of its own (WebKit
    // would not let the service worker answer it): the policy kept with the chapter holds it alone.
    if (t.worker && await page.evaluate(() => !!navigator.serviceWorker.controller)) {
      await t.sheet('text'); await page.locator('.r-save [data-r="save"]').click();
      await page.waitForSelector('.r-save[data-mode="saved"]', { timeout: 8000 });
      await t.done(); await t.close();
      await t.reach(false);
      await t.read();
      check(where, await t.chapter('chapter-2.xhtml'), 'the Saved Book did not open with the hub out of reach');
      await page.locator('#reader [data-r="next"]').click(); await t.chapter('chapter-3.xhtml');
      await t.tapIn('a', 'A page that should not be trusted');
      check(where, await t.chapter('hostile.xhtml'), 'the Saved hostile page was not opened');
      await page.waitForTimeout(800);
      await t.tapIn('#lure'); await t.tapIn('#send');
      await page.waitForTimeout(800);
      check(where, await page.evaluate(() => document.querySelector('#reader .r-frame').getAttribute('sandbox')) === null, 'the frame of a Saved Book is not the bare one this step is about');
      check(where, await page.title() === 'Book Hoard' && await t.inFrame((doc, win) => !win.ran && doc.title === 'Hostile'), 'a script ran inside the Saved chapter');
      check(where, await t.inFrame(doc => { const s = getComputedStyle(doc.getElementById('styled')); return s.position === 'static' && s.color !== 'rgb(255, 0, 0)' && s.letterSpacing === 'normal'; }), 'a style of the Saved chapter’s own was applied');
      check(where, await t.inFrame(doc => [...doc.images].every(im => !im.naturalWidth)), 'a picture from outside the Saved Book was shown');
      check(where, await t.chapter('hostile.xhtml', 500), 'the Saved hostile page took the frame somewhere else');
      check(where, standIn.reached().length === 0, 'the Saved hostile page reached another origin: ' + standIn.reached().join(' | '));
      check(where, seen.errors.length === 0, seen.errors.join(' | '));
      await t.reach(true);
    }
    await t.close();
    await t.context.close(); console.log(`${where} done`);
  }
}

async function run(browserName, standIn) {
  const browser = await playwright[browserName].launch();
  const get = async at => (await fetch(standIn.origin + at)).json();
  for (const [name, viewport] of process.env.ONCE ? [] : Object.entries(sizes)) for (const scheme of ['light', 'dark']) {
    await get('/stand-in/set?reset=1');
    const context = await browser.newContext({ viewport, colorScheme: scheme, hasTouch: name === 'phone' });
    const page = await context.newPage(), seen = watch(page, browserName, standIn.origin), where = `${browserName}/${name}/${scheme}`;
    const t = kit({ page, browserName, server: standIn.server, name, scheme, get });
    await page.goto(standIn.origin + '/');
    await page.evaluate(() => 'serviceWorker' in navigator ? Promise.race([navigator.serviceWorker.ready, new Promise(ok => setTimeout(ok, 4000))]) : null);
    await page.reload(); await page.waitForTimeout(500);

    // ── Read opens the Book here, in a frame that runs nothing
    await t.read();
    check(where, await t.state('ready') && await t.chapter('chapter-1.xhtml'), 'Read did not open the Book');
    check(where, page.url() === standIn.origin + '/', 'Read left the bookcase page for ' + page.url());
    const frame = await page.evaluate(() => { const f = document.querySelector('#reader .r-frame'); return { sandbox: f.getAttribute('sandbox'), referrer: f.getAttribute('referrerpolicy'), style: f.getAttribute('style') || '', title: f.title }; });
    check(where, frame.sandbox === 'allow-same-origin' && frame.referrer === 'no-referrer', 'the frame is ' + JSON.stringify(frame));
    check(where, await page.locator('.r-t').innerText() === 'The Lamp Road' && await page.locator('.r-ch').innerText() === 'The Arrival', 'the bar names ' + await page.locator('.r-id').innerText());
    const first = await t.at();
    check(where, first.top === 0 && first.pc === '0%' && first.of === 'Section 1 of 3' && first.max > 500, 'the first page says ' + JSON.stringify(first));
    check(where, await page.locator('#reader [data-r="prev"]').isDisabled() && await page.locator('#reader [data-r="next"]').isEnabled(), 'Previous and Next are not as the first chapter needs them');
    check(where, (await t.small()) === '', 'controls under 44px: ' + await t.small());
    // the chapter is set in the Reader's type, on the Reader's page, whatever the Book's stylesheet says
    const type = await t.inFrame((doc, win) => { const b = win.getComputedStyle(doc.body), para = win.getComputedStyle(doc.querySelector('p')), r = doc.body.getBoundingClientRect();
      return { size: b.fontSize, face: b.fontFamily, leading: parseFloat(para.lineHeight) / parseFloat(para.fontSize), color: para.color, page: win.getComputedStyle(doc.documentElement).backgroundColor, width: r.width, cls: doc.documentElement.className, scroll: doc.documentElement.scrollTop + doc.body.scrollTop }; });
    const want = scheme === 'dark' ? { page: 'rgb(38, 39, 45)', color: 'rgb(238, 234, 226)' } : { page: 'rgb(251, 250, 246)', color: 'rgb(28, 26, 34)' };
    check(where, type.size === '18px' && /Charter/.test(type.face) && !/fantasy/.test(type.face) && near(type.leading, name === 'phone' ? 1.5 : 1.6, .01) && type.color === want.color && type.page === want.page && type.scroll === 0,
      'the chapter is set as ' + JSON.stringify(type));
    check(where, name === 'phone' ? near(type.width, 390, 1) : near(type.width, 34 * 18 + 40, 1), `the measure is ${type.width}px`);
    check(where, type.cls === `r-${scheme} r-serif r-s1`, 'the chapter wears ' + type.cls);
    check(where, await page.evaluate(() => { const s = document.querySelector('.r-scroll'); return s.scrollWidth <= s.clientWidth; }), 'the chapter is wider than the screen');
    await t.shot('reader');

    // ── the place: scrolled, shown, and kept through a change of text size
    await t.scroll(.4);
    const mid = await t.at();
    check(where, near(mid.fraction, .4, .02) && parseFloat(mid.pc) > 0, 'two fifths down the chapter the reader says ' + JSON.stringify(mid));
    await t.sheet('text');
    check(where, await page.locator('#r-size').innerText() === 'Size 2 of 5' && await page.locator('[data-face="serif"]').getAttribute('aria-pressed') === 'true' && await page.locator('[data-page="auto"]').getAttribute('aria-pressed') === 'true', 'the Text sheet does not show what is set');
    check(where, (await t.small()) === '', 'controls under 44px in Text: ' + await t.small());
    await t.shot('text');
    await page.locator('[data-size="1"]').click(); await page.locator('[data-size="1"]').click();
    await page.locator('[data-face="sans"]').click();
    await page.locator('[data-page="sepia"]').click();
    await page.waitForTimeout(300);
    const big = await t.at();
    const set = await t.inFrame((doc, win) => ({ size: win.getComputedStyle(doc.body).fontSize, face: win.getComputedStyle(doc.body).fontFamily, page: win.getComputedStyle(doc.documentElement).backgroundColor, cls: doc.documentElement.className }));
    check(where, set.size === '22px' && /Instrument Sans/.test(set.face) && set.page === 'rgb(243, 234, 215)' && set.cls === 'r-sepia r-sans r-s3', 'after Larger twice, Sans and Sepia the chapter is ' + JSON.stringify(set));
    check(where, big.tall > mid.tall && near(big.fraction, mid.fraction, .03), `larger text moved the Reader from ${mid.fraction} to ${big.fraction}`);
    check(where, await page.evaluate(() => getComputedStyle(document.querySelector('.r-top')).backgroundColor) === 'rgb(243, 234, 215)' && await page.locator('#r-size').innerText() === 'Size 4 of 5', 'the bars did not take the page colour');
    await t.shot('sepia');
    await page.locator('[data-page="dark"]').click(); await page.locator('[data-size="-1"]').click(); await page.locator('[data-size="-1"]').click(); await page.locator('[data-face="serif"]').click();
    await t.done();
    await t.shot('dark-page');
    await t.sheet('text'); await page.locator('[data-page="auto"]').click(); await t.done();

    // ── Contents: the chapter that is open is marked, and a place inside a chapter is found
    await t.sheet('contents');
    const rows = await page.locator('.r-toc button').allInnerTexts();
    check(where, rows.join('|') === 'Part One|The Arrival|The Lamp|What the lamp showed|Part Two', 'Contents lists ' + rows.join('|'));
    check(where, await page.locator('.r-toc [aria-current="true"]').innerText() === 'The Arrival', 'Contents marks ' + await page.locator('.r-toc [aria-current="true"]').allInnerTexts());
    check(where, (await t.small()) === '', 'controls under 44px in Contents: ' + await t.small());
    await t.shot('contents');
    await page.keyboard.press('Escape'); await page.waitForTimeout(200);
    check(where, await page.locator('[data-sheet="contents"]').isHidden() && await page.locator('#reader').isVisible(), 'Escape did not shut Contents and nothing else');
    await t.sheet('contents');
    await page.locator('.r-toc button', { hasText: 'What the lamp showed' }).click();
    check(where, await t.chapter('chapter-2.xhtml'), 'Contents did not open chapter 2');
    await page.waitForTimeout(500);
    const lamp = await page.evaluate(() => { const s = document.querySelector('.r-scroll'), f = document.querySelector('.r-frame'); return { top: s.scrollTop, lamp: f.contentDocument.getElementById('lamp').getBoundingClientRect().top, inner: f.contentWindow.scrollY }; });
    check(where, lamp.top > 200 && near(lamp.top, lamp.lamp, 3) && lamp.inner === 0, 'a place inside a chapter was not found: ' + JSON.stringify(lamp));
    check(where, await page.locator('.r-ch').innerText() === 'What the lamp showed' && (await t.at()).of === 'Section 2 of 3', 'the bars did not follow to chapter 2');
    check(where, await page.waitForFunction(() => { const im = document.querySelector('.r-frame').contentDocument.querySelector('img'); return im && im.complete && im.naturalWidth === 320; }, null, { timeout: 5000 }).then(() => true, () => false), 'the picture in the Book did not load');
    await t.shot('picture');

    // ── Previous and Next, and a link inside the Book
    await page.locator('#reader [data-r="prev"]').click();
    check(where, await t.chapter('chapter-1.xhtml') && (await t.at()).top === 0, 'Previous did not turn back to the head of chapter 1');
    check(where, await t.inFrame(doc => [...doc.links].length === 2 && [...doc.links].every(a => a.getAttribute('href').startsWith('/api/read/7/file/'))), 'the chapter links somewhere other than the Book');
    await t.tapIn('a', 'in the next chapter');
    check(where, await t.chapter('chapter-2.xhtml'), 'a link inside the Book was not followed');
    await page.waitForTimeout(500);
    const linked = await page.evaluate(() => { const s = document.querySelector('.r-scroll'), f = document.querySelector('.r-frame'); return { top: s.scrollTop, lamp: f.contentDocument.getElementById('lamp').getBoundingClientRect().top, sandbox: f.getAttribute('sandbox') }; });
    check(where, near(linked.top, linked.lamp, 3) && linked.sandbox === 'allow-same-origin' && (await t.at()).of === 'Section 2 of 3', 'the link did not land at its place: ' + JSON.stringify(linked));
    // a page of the Book that is not in its reading order
    await page.locator('#reader [data-r="prev"]').click(); await t.chapter('chapter-1.xhtml');
    await t.tapIn('a', 'at the back');
    check(where, await t.chapter('notes.xhtml') && (await t.at()).pc === '', 'the notes at the back did not open: ' + JSON.stringify(await t.at()));
    await t.tapIn('a', 'Back to the beginning');
    check(where, await t.chapter('chapter-1.xhtml') && (await t.at()).of === 'Section 1 of 3', 'the way back from the notes did not open chapter 1');

    await t.close();
    check(where, await page.locator('#reader').isHidden() && await page.evaluate(() => !document.querySelector('#case').inert), 'Close did not give the bookcase back');
    // nothing but the hub was asked, nothing was refused, and no inline style was needed
    clean(where, seen);
    const files = (await get('/stand-in/log')).filter(e => e.route === 'file');
    // a file the browser has kept is asked for again before each use, and confirmed without being sent twice
    const fine = e => e.status === 200 || e.status === 304;
    check(where, files.length > 0 && files.every(fine) && files.some(e => e.status === 304), 'files asked: ' + JSON.stringify(files.filter(e => !fine(e))));
    await context.close();
    console.log(`${where} done`);
  }
  await once({ browser, browserName, standIn, get });

  // the veil does not fade for a Reader who asked for less motion
  const calm = await browser.newContext({ viewport: sizes.phone, reducedMotion: 'reduce' });
  const page = await calm.newPage();
  await page.goto(standIn.origin + '/');
  check(browserName, await page.evaluate(() => getComputedStyle(document.querySelector('.r-veil')).transitionDuration.split(',').every(d => parseFloat(d) === 0)), 'the veil still fades under prefers-reduced-motion');
  await calm.close();
  await browser.close();
}

(async () => {
  const standIn = await start(port), server = standIn.server;
  try { for (const name of browsers) await run(name, standIn); }
  catch (e) { failed++; console.log(`FAIL the test itself stopped: ${e && e.stack || e}`); }
  server.close(); if (server.closeAllConnections) server.closeAllConnections();
  standIn.other.close(); if (standIn.other.closeAllConnections) standIn.other.closeAllConnections();
  console.log(failed ? `${failed} failed` : 'all passed');
  process.exit(failed ? 1 : 0);
})();
