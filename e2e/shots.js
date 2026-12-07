#!/usr/bin/env node
// Screenshots of Book Hoard for each seeded Reader. TEST ONLY.
//
// For every Reader it walks a list of named steps at phone and desktop size,
// in light and dark, in Chromium and in WebKit (the household reads in
// Safari). It fails on a console error, a script error, or a request that
// fails or answers 400 or above, and writes one PNG per step to e2e/out/.
//
// As the Reader who has audiobooks it also plays a Book in the page: the
// player bar, the open sheet, Save for offline, the kept bookcase with the
// hub out of reach and the Saved Book playing from its copy, then the place
// put back where it was. See `player` below for how the hub is put out of reach.
//
// As an Admin it opens the Readers page, with a Join request whose name an
// Audiobookshelf account already carries, the Sharing page, a Book's Share
// sheet and the Notices. For the picture of a Reader being set up it has
// reader-two ask to join and Approves them; the set-up then waits at the
// Grimmory folder only a person can make, before the sign-in is switched on,
// and reader-two is left there, which is also the page a person sees while
// they wait (`setup`).
//
// As new-reader it opens the app's own reader: the page, Contents, Text and
// the Book Saved for offline, then removes the Saved copy. That needs
// new-reader Approved and an EPUB Shared with them, which e2e/household.py
// does when up.sh runs; without it that Reader is left out, and a SKIP line
// says so.
//
// It also measures every page (see `measure`): each cover is the one portrait
// shape, no image shown as a cover is square, the Book facing out and every
// Listen and Read control lie inside the screen and their shelf, and the page
// does not scroll sideways.
//
// Usage:
//   PLAYWRIGHT=/path/to/node_modules/playwright-core node e2e/shots.js
//
// Optional: BROWSERS=chromium,webkit  READERS=reader-one  OUT=/some/dir
//
// Against a running hub instead of the test stack (see e2e/README.md):
//   LIVE_URL=https://hub.example.org LIVE_STATE=/private/state.json node e2e/shots.js
// LIVE_STATE is a Playwright storage state holding one signed-in Reader's
// session. It is a credential: keep it outside the repository.
// The ports follow e2e/compose.yaml; E2E_*_PORT overrides them as it does there.
const fs = require('node:fs');
const net = require('node:net');
const path = require('node:path');
const playwright = require(process.env.PLAYWRIGHT || 'playwright-core');

const port = (name, fallback) => process.env[name] || fallback;
const origin = (p) => `http://127.0.0.1:${p}`;

// A step gets the page and the Reader, does something, and returns when the
// page is ready for its picture. Add steps here and name them under a Reader.
const steps = {
  home: async (page, reader) => {
    await page.goto(reader.url + '/', { waitUntil: 'networkidle' });
    await page.locator('#case').waitFor({ state: 'attached' });
  },
  // The page that was Home before the bookcase, with its drawn covers.
  workshop: async (page, reader) => {
    await page.goto(reader.url + '/workshop', { waitUntil: 'networkidle' });
  },
  // Listen on a Book: the bar at the foot of the bookcase, playing.
  bar: async (page, reader, run) => {
    await page.goto(reader.url + '/', { waitUntil: 'networkidle' });
    // the worker keeps the bookcase on the first visit; the offline step needs it
    await page.waitForFunction(async () => navigator.serviceWorker.controller && !!(await (await caches.open('shell-v1')).match('/')));
    await page.waitForLoadState('networkidle');
    // the first Book on Home this browser can decode: Playwright's Chromium has no AAC, so no .m4b
    run.book = await page.evaluate(async () => {
      const audio = document.createElement('audio');
      for (const item of new Set([...document.querySelectorAll('a[data-listen]')].map((a) => a.dataset.listen))) {
        const r = await fetch('/api/listen/' + item, { headers: { Accept: 'application/json' } });
        if (!r.ok) continue;
        const m = await r.json(), type = (m.stream && m.stream.type) || 'audio/mpeg';
        if (m.stream && /^(ready|joining)$/.test(m.stream.state) && audio.canPlayType(type === 'audio/mp4' ? 'audio/mp4; codecs="mp4a.40.2"' : type)) return { item, position: m.position };
      }
      return null;
    });
    if (!run.book) throw new Error('no Book on Home can be played by this browser');
    await run.listen(page);
    if (!await run.plays(page, run.book.position)) throw new Error('Listen did not play the Book from the Reader’s place');
  },
  // The bar opened: chapters, speed, the sleep timer and Save for offline.
  sheet: async (page) => {
    await page.locator('.l-open').click();
    await page.locator('#player.open').waitFor({ state: 'attached' });
  },
  // The Book kept on the device.
  saved: async (page) => {
    await page.locator('.l-save [data-l="save"]').click();
    await page.waitForFunction(() => /^Saved · /.test(document.querySelector('.l-save p').textContent), null, { timeout: 30000 });
    await page.locator('.l-save').scrollIntoViewIfNeeded();
  },
  // The hub out of reach: the kept bookcase opens and marks the Saved Book.
  offline: async (page, reader, run) => {
    await page.locator('.l-sheet [data-l="quit"]').click();
    await page.waitForLoadState('networkidle');
    await run.cut();
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.locator(`a[data-listen="${run.book.item}"][data-saved]`).first().waitFor({ state: 'attached' });
  },
  // The Saved Book plays from its copy; then the hub is back and the place returns to where the seed left it.
  kept: async (page, reader, run) => {
    await run.listen(page);
    if (!await run.plays(page, 0)) throw new Error('with the hub out of reach, the Saved Book did not play');
    await page.locator('.l-bar [data-l="toggle"]').click();
    await run.mend(page);
    await run.listen(page);
    await run.plays(page, 0);
    await page.locator('.l-bar [data-l="toggle"]').click();
    await page.locator('.l-open').click();
    await page.locator('.l-range').evaluate((r, at) => { r.value = String(at); r.dispatchEvent(new Event('input', { bubbles: true })); r.dispatchEvent(new Event('change', { bubbles: true })); }, Math.round(run.book.position));
    await page.locator('.l-save [data-l="unsave"]').click();
    await page.locator('.l-save [data-l="save"]').waitFor();
    const sent = page.waitForResponse((r) => /\/progress$/.test(new URL(r.url()).pathname));
    await page.locator('.l-sheet [data-l="quit"]').click();
    if (!(await sent).ok()) throw new Error('the place was not put back');
  },
  // The Readers page: Join requests, Readers being set up, and what is Shared with each.
  readers: async (page, reader) => {
    await page.goto(reader.url + '/readers', { waitUntil: 'networkidle' });
    await page.locator('#requests > *').first().waitFor();
    await page.locator('#ready > *').first().waitFor();
    // early-reader's name is carried by an Audiobookshelf account already: the request says so before Approve
    await page.locator('#requests article[data-reader="early-reader"] .held li').first().waitFor();
    // what is Shared with new-reader, read after the page is drawn
    await page.locator('#ready article[data-reader="new-reader"] button[data-do="take"]').first().waitFor();
  },
  // The Sharing page: the household libraries, what is Shared with whom, and what waits for an Admin.
  sharing: async (page, reader) => {
    await page.goto(reader.url + '/share/', { waitUntil: 'networkidle' });
    await page.locator('#sharing h2').first().waitFor();
    if (!/Marked as the household/.test(await page.locator('#sharing').textContent())) throw new Error('no library is marked as the household’s; run e2e/household.py');
  },
  // A Reader part-way through being set up. reader-two asks, an Admin
  // Approves, and the set-up waits at the Grimmory folder only a person makes.
  approving: async (page, reader) => {
    const two = origin(port('E2E_READER_TWO_PORT', 18103));
    const asked = await (await page.request.get(two + '/api/setup')).json();
    if (asked.state === 'none') await page.request.post(two + '/join', { form: { csrf: asked.csrf }, headers: { Origin: two } });
    await page.goto(reader.url + '/readers', { waitUntil: 'networkidle' });
    const row = page.locator('article[data-reader="reader-two"]');
    await row.first().waitFor();
    if (await row.locator('button[data-do="approve"]').count()) await row.locator('button[data-do="approve"]').click();
    // a step that waits for a person carries a control; the sign-in is not switched on before it
    await page.locator('#approving article[data-reader="reader-two"] .steps button').first().waitFor({ timeout: 60000 });
    const steps = (await (await page.request.get(reader.url + '/api/readers')).json()).readers.find((r) => r.reader === 'reader-two').steps;
    if (steps.find((s) => s.step === 'sign_on').state === 'done') throw new Error('the sign-in was switched on before the set-up was whole');
    await page.locator('#setting').scrollIntoViewIfNeeded();
  },
  // What a person who is not a Reader yet sees: Ask to join, or the wait between asking and being set up.
  setup: async (page, reader) => {
    await page.goto(reader.url + '/', { waitUntil: 'networkidle' });
  },
  // A Book's Share sheet, from the Book pulled off the shelf.
  share: async (page, reader) => {
    await page.goto(reader.url + '/', { waitUntil: 'networkidle' });
    await page.locator('.face.big .cv').first().click();
    await page.locator('#pull.on').waitFor();
    await page.locator('#pull [data-share]').click();
    await page.locator('.s-body .s-list, .s-body .s-note').first().waitFor();
    await page.waitForFunction(() => !/Reading what is Shared/.test(document.querySelector('.s-body').textContent));
  },
  // The Notices, open from the corner of the bookcase.
  notices: async (page, reader) => {
    await page.goto(reader.url + '/', { waitUntil: 'networkidle' });
    await page.locator('.n-open').click();
    await page.locator('#notices.open').waitFor();
  },
  // The app's own reader on the first Book with a Read control.
  reader: async (page, reader, run) => {
    await page.goto(reader.url + '/', { waitUntil: 'networkidle' });
    // the open reader sends the Reader's place as it goes, so the network is not waited on until it is closed
    run.reading = true;
    await page.waitForFunction(() => navigator.serviceWorker.controller);
    let read = page.locator('a.tab[data-read]').first();
    if (!await read.count()) {
      // a Book outside a Series: its Read control is on the Book pulled off the shelf
      for (const cover of await page.locator('.bay [data-id][data-open], .bay [data-id] [data-open]').all()) {
        await cover.scrollIntoViewIfNeeded(); await cover.click();
        await page.locator('#pull.on').waitFor();
        read = page.locator('#pull a[data-read]').first();
        if (await read.count()) break;
        await page.keyboard.press('Escape');
        await page.locator('#pull.on').waitFor({ state: 'detached' }).catch(() => {});
      }
    }
    if (!await read.count()) throw new Error('no Book on the bookcase has a Read control');
    await read.click();
    await page.locator('#reader:not([hidden]) iframe').waitFor();
    await page.waitForFunction(() => { try { return document.querySelector('#reader iframe').contentDocument.body.textContent.length > 50; } catch (e) { return false; } });
  },
  contents: async (page) => {
    await page.locator('#reader .r-top [data-r="contents"]').click();
    await page.locator('#reader [data-sheet="contents"]').waitFor();
  },
  text: async (page) => {
    await page.locator('#reader .r-sheet:not([hidden]) [data-r="shut"]').first().click();
    await page.locator('#reader .r-top [data-r="text"]').click();
    await page.locator('#reader [data-sheet="text"]').waitFor();
  },
  // The Book kept on the device.
  'read-saved': async (page) => {
    await page.locator('.r-save [data-r="save"]').click();
    await page.locator('.r-save[data-mode="saved"]').waitFor({ timeout: 30000 });
    await page.locator('.r-save').scrollIntoViewIfNeeded();
  },
  // Not pictured: the Saved copy is removed and the reader closed, so the next pass starts as this one did.
  'read-done': async (page, reader, run) => {
    run.reading = false;
    await page.locator('.r-save [data-r="unsave"]').click();
    await page.locator('.r-save [data-r="save"]').waitFor();
    await page.locator('#reader .r-sheet:not([hidden]) [data-r="shut"]').first().click();
    await page.locator('#reader [data-r="quit"]').first().click();
    await page.locator('#reader').waitFor({ state: 'hidden' });
  },
  // The sign-in trial page for a phone.
  trial: async (page, reader) => {
    await page.goto(reader.url + '/trial', { waitUntil: 'networkidle' });
  },
};

// The steps that play a Book, in the order they depend on each other.
const player = ['bar', 'sheet', 'saved', 'offline', 'kept'];

// A Reader who plays a Book is reached through a relay on a loopback port of
// its own, so the hub can be put out of reach by closing the relay. Both
// browsers then see a real refused connection. (Playwright's offline switch is
// not used: in its WebKit a page that is "offline" has every request failed
// before the service worker is asked, so a Saved Book could never answer.)
function relay(port, to) {
  const open = new Set();
  const server = net.createServer((near) => {
    const far = net.connect(to, '127.0.0.1');
    const end = () => { near.destroy(); far.destroy(); open.delete(near); open.delete(far); };
    open.add(near); open.add(far);
    for (const socket of [near, far]) { socket.on('error', end); socket.on('close', end); }
    near.pipe(far); far.pipe(near);
  });
  return {
    up: () => new Promise((done, fail) => { server.once('error', fail); server.listen(port, '127.0.0.1', done); }),
    down: () => new Promise((done) => { server.close(done); for (const socket of open) socket.destroy(); }),
  };
}

// Width over height of every cover (ADR 0022), and the widest image the hub
// may serve as one (hub/app/covers.go).
const COVER = 2 / 3;
const WIDEST = 4 / 5;

// Measured inside the page. Returns what is wrong, as sentences.
function measure({ COVER, WIDEST, expect }) {
  const wrong = [];
  const box = (e) => e.getBoundingClientRect();
  const name = (e) => (e.getAttribute('aria-label') || e.className || e.tagName).toString().trim().slice(0, 60);
  const shown = (e) => { const r = box(e); return r.width > 0 && r.height > 0 && getComputedStyle(e).visibility !== 'hidden'; };
  const inside = (r, o) => r.left >= o.left - 1 && r.top >= o.top - 1 && r.right <= o.right + 1 && r.bottom <= o.bottom + 1;
  const screen = { left: 0, top: 0, right: innerWidth, bottom: innerHeight };
  const at = (r) => `${Math.round(r.left)},${Math.round(r.top)} ${Math.round(r.width)}x${Math.round(r.height)}`;

  if (document.documentElement.scrollWidth > innerWidth + 1) wrong.push(`the page scrolls sideways (${document.documentElement.scrollWidth}px in ${innerWidth}px)`);
  // the Readers page hides what runs past its edge, so each control is looked at
  for (const e of document.querySelectorAll('#readers button, #readers select, #readers label')) {
    const r = e.getBoundingClientRect();
    if (r.width && (r.right > innerWidth + 1 || r.left < -1)) wrong.push(`Readers control "${(e.innerText || e.getAttribute('aria-label') || e.tagName).trim().slice(0, 30)}" runs off the screen (${Math.round(r.left)} to ${Math.round(r.right)} of ${innerWidth}px)`);
    if (r.width && r.height < 43.5) wrong.push(`Readers control "${(e.innerText || e.tagName).trim().slice(0, 30)}" is ${Math.round(r.height)}px high: smaller than 44px`);
  }

  // one shape for every cover: on the case, pulled out, and drawn on the older pages
  const covers = [...document.querySelectorAll('.face .cv, .p-cv, .cover')].filter(shown);
  for (const c of covers) {
    const w = c.offsetWidth, h = c.offsetHeight;
    if (Math.abs(w - h * COVER) > 1) wrong.push(`cover "${name(c)}" is ${w}x${h}, not ${Math.round(h * COVER)}x${h}`);
  }
  // no image stands in a cover unless it is a Book's portrait cover, and it fills the cover
  const images = [...document.querySelectorAll('img[data-cover]')].filter((i) => i.complete && i.naturalWidth);
  for (const i of images) {
    if (i.naturalWidth > i.naturalHeight * WIDEST + 0.5) wrong.push(`cover image ${i.dataset.cover} is ${i.naturalWidth}x${i.naturalHeight}: not a Book cover`);
    const r = box(i), host = box(i.parentElement);
    if (Math.abs(r.width - host.width) > 1 || Math.abs(r.height - host.height) > 1 || getComputedStyle(i).objectFit !== 'cover')
      wrong.push(`cover image ${i.dataset.cover} does not fill its cover`);
  }
  if (expect === 'both') {
    const faces = [...document.querySelectorAll('.bay .face')];
    const real = faces.filter((f) => f.querySelector('img.art.ok')).length;
    if (!real) wrong.push('no Book in progress shows a Book cover: the seed should hold one as an ebook');
    if (real === faces.length) wrong.push('every Book in progress shows a Book cover: the seed should hold one as an audiobook only');
  }

  // the Book facing out and its Listen and Read controls: on screen, on their shelf
  const big = document.querySelector('.face.big');
  if (big) {
    const bay = box(big.closest('.bay'));
    for (const e of [big, ...document.querySelectorAll('.now .tab')]) {
      const r = box(e), what = e === big ? 'the Book facing out' : `control "${name(e)}"`;
      if (!inside(r, screen)) wrong.push(`${what} is not whole on the screen (${at(r)})`);
      if (!inside(r, bay)) wrong.push(`${what} is not inside its shelf (${at(r)} in ${at(bay)})`);
      if (e !== big && (r.width < 44 || r.height < 44)) wrong.push(`${what} is ${at(r)}: smaller than 44px`);
    }
  }
  // every other Book of a shelf, and its controls, can be brought on screen inside its shelf
  for (const e of document.querySelectorAll('.bay:not(#find) .bk, .bay:not(#find) .face .tabs .tab')) {
    if (!shown(e)) continue;
    e.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    const r = box(e), bay = box(e.closest('.bay')), what = e.matches('.tab') ? `control "${name(e)}"` : `Book "${name(e.querySelector('[aria-label]') || e)}"`;
    if (!inside(r, bay) || r.left < -1 || r.right > innerWidth + 1) wrong.push(`${what} cannot be brought onto its shelf (${at(r)} in ${at(bay)})`);
    if (e.matches('a.tab') && (r.width < 44 || r.height < 44)) wrong.push(`${what} is ${at(r)}: smaller than 44px`);
  }
  document.querySelectorAll('.bay > .run').forEach((r) => { r.scrollLeft = 0; r.scrollTop = 0; });
  scrollTo(0, 0);

  // the player: every control big enough to tap, and the bar whole at the foot of the screen, clear of Listen and Read
  const player = document.getElementById('player');
  if (player && !player.hidden) {
    for (const e of player.querySelectorAll('button, a, input')) {
      const r = box(e);
      if (shown(e) && (r.width < 43.5 || r.height < 43.5)) wrong.push(`player control "${name(e)}" is ${at(r)}: smaller than 44px`);
    }
    const bar = player.querySelector('.l-bar');
    if (bar && shown(bar)) {
      const r = box(bar);
      if (!inside(r, screen)) wrong.push(`the player bar is not whole on the screen (${at(r)})`);
      for (const t of document.querySelectorAll('.now .tab')) {
        const o = box(t);
        if (o.bottom > r.top + 1 && o.top < r.bottom - 1 && o.right > r.left + 1 && o.left < r.right - 1) wrong.push(`the player bar covers control "${name(t)}"`);
      }
    }
  }
  return wrong;
}

// The sign-on stand-in (e2e/sso/nginx.conf) serves one Reader per port.
const readers = [
  // The seed gives these two a Book in progress held as an ebook too, which
  // has a Book cover, and one held only as an audiobook, whose cover is square.
  { name: 'admin-reader', about: 'an Admin', url: origin(port('E2E_ADMIN_PORT', 18101)), steps: ['home', 'workshop', 'readers', 'approving', 'sharing', 'share', 'notices'], expect: 'both' },
  { name: 'reader-one', about: 'the existing Reader', url: origin(port('E2E_READER_ONE_PORT', 18102)), steps: ['home', 'workshop', ...player, 'trial'], expect: 'both', relay: port('E2E_RELAY_PORT', 18192) },
  { name: 'reader-two', about: 'asked to join, being set up', url: origin(port('E2E_READER_TWO_PORT', 18103)), steps: ['setup'] },
  // Signed in at the sign-on and not a Reader yet: the page that offers Ask to join.
  { name: 'young-reader', about: 'signed in, has not asked to join', url: origin(port('E2E_YOUNG_READER_PORT', 18104)), steps: ['setup'] },
  // Left out unless e2e/household.py has had them Approved (see `needs` in main).
  { name: 'new-reader', about: 'Approved, with an ebook and an audiobook Shared', url: origin(port('E2E_NEW_READER_PORT', 18105)), steps: ['home', 'notices', 'reader', 'contents', 'text', 'read-saved', 'read-done'], needs: 'ready' },
];

// A running hub is looked at as the one Reader whose session LIVE_STATE holds.
const live = process.env.LIVE_URL
  ? [{ name: 'live-reader', about: 'a Reader of the running hub', url: process.env.LIVE_URL.replace(/\/+$/, ''), steps: ['home'] }]
  : null;

const sizes = {
  phone: { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, deviceScaleFactor: 2 },
  desktop: { viewport: { width: 1440, height: 900 } },
};
const schemes = ['light', 'dark'];

// Let fonts, images and late layout finish before the picture is taken.
async function settle(page, idle = true) {
  if (idle) await page.waitForLoadState('networkidle');
  await page.evaluate(async () => {
    await document.fonts.ready;
    await Promise.all([...document.images].filter((i) => !i.complete)
      .map((i) => new Promise((done) => { i.onload = i.onerror = done; })));
  });
  await page.waitForTimeout(400);
}

async function main() {
  const out = path.resolve(process.env.OUT || path.join(__dirname, 'out'));
  const browsers = (process.env.BROWSERS || 'chromium,webkit').split(',').map((b) => b.trim()).filter(Boolean);
  const only = (process.env.READERS || '').split(',').map((r) => r.trim()).filter(Boolean);
  const chosen = live || readers.filter((r) => !only.length || only.includes(r.name));
  const session = live && process.env.LIVE_STATE ? { storageState: process.env.LIVE_STATE } : {};
  const problems = [];
  let pictures = 0;

  for (const name of browsers) {
    if (!playwright[name]) throw new Error(`unknown browser ${name}`);
    const browser = await playwright[name].launch(name === 'chromium' ? { args: ['--no-sandbox'] } : {});
    for (const seeded of chosen) for (const [size, device] of Object.entries(sizes)) for (const scheme of schemes) {
      if (seeded.needs) {
        const state = await fetch(seeded.url + '/api/setup').then((r) => r.json()).then((b) => b.state, () => '');
        if (state !== seeded.needs) {
          if (size === 'phone' && scheme === 'light') console.log(`SKIP ${name}/${seeded.name}: the hub has not set them up (${state || 'no answer'}); see e2e/README.md`);
          continue;
        }
      }
      const link = seeded.relay ? relay(+seeded.relay, +new URL(seeded.url).port) : null;
      const reader = link ? { ...seeded, url: origin(seeded.relay) } : seeded;
      if (link) await link.up();
      // what the player steps share: the Book being played, and the way to and from the hub
      const run = {
        away: false, reading: false,
        cut: async () => { run.away = true; await link.down(); },
        mend: async (page) => { await link.up(); await page.reload({ waitUntil: 'networkidle' }); run.away = false; },
        // the Book may stand along the shelf: bring its Listen into reach, tap it, and let the shelf run back
        listen: async (page) => {
          const tab = page.locator(`a.tab[data-listen="${run.book.item}"]`).first();
          await tab.scrollIntoViewIfNeeded(); await tab.click();
          await page.evaluate(() => document.querySelectorAll('.bay > .run').forEach((r) => { r.scrollLeft = 0; }));
        },
        plays: (page, after) => page.waitForFunction((t) => { const a = document.querySelector('#player audio'); return !a.paused && !a.seeking && a.currentTime > t; }, after, { timeout: 20000 }).then(() => true, () => false),
      };
      // isMobile is a Chromium and WebKit option; Firefox would reject it.
      const context = await browser.newContext({ ...device, colorScheme: scheme, ...session });
      const page = await context.newPage();
      page.setDefaultTimeout(10000);
      const where = `${name}/${reader.name}/${size}/${scheme}`;
      const note = (what) => problems.push(`${where}: ${what}`);
      // With the hub out of reach, WebKit reports each load the worker could not
      // answer as an error on the page, in two lines: the failure, then the address.
      page.on('pageerror', (e) => { if (!(run.away && /^(TypeError: Load failed|\/[^ ]+\.)$/.test(e.message))) note(`script error: ${e.message}`); });
      // While it takes a picture, Playwright's WebKit adds a stylesheet of its
      // own, which the hub's style-src 'self' policy refuses. That one message
      // comes from the test tool, not the page, so it is not a failure.
      // A Book with no Book cover answers 404 by design: the page then keeps
      // the cover it drew. Anything else at 400 or above is a failure.
      const noCover = (address, status) => status === 404 && new URL(address).pathname.startsWith('/covers/');
      let picturing = false;
      page.on('console', (m) => {
        if (m.type() !== 'error') return;
        if (picturing && /^Refused to apply a stylesheet/.test(m.text())) return;
        if (/^Failed to load resource/.test(m.text()) && /404/.test(m.text()) && noCover(m.location().url || reader.url, 404)) return;
        // with the hub out of reach, what the device does not keep fails to load, as it should
        if (run.away && /^Failed to load resource/.test(m.text())) return;
        note(`console error: ${m.text()}`);
      });
      // A stream the player let go of, or a place it was sending when the page
      // was left, is a request given up, not one that failed.
      const givenUp = (r) => /^\/api\/listen\/[^/]+\/(stream|progress)$/.test(new URL(r.url()).pathname) && /ERR_ABORTED|cancelled/.test(r.failure()?.errorText || '');
      // Chromium also calls a request aborted when its answer came and the page had no use for the body.
      const answered = async (r) => /ERR_ABORTED/.test(r.failure()?.errorText || '') && !!(await r.response().catch(() => null));
      page.on('requestfailed', async (r) => { if (!run.away && !givenUp(r) && !await answered(r)) note(`request failed: ${r.method()} ${r.url()} (${r.failure()?.errorText})`); });
      page.on('response', (r) => { if (r.status() >= 400 && !noCover(r.url(), r.status())) note(`${r.status()} from ${r.request().method()} ${r.url()}`); });

      for (const step of reader.steps) {
        try {
          await steps[step](page, reader, run);
          if (!run.away) await settle(page, !run.reading); else await page.waitForTimeout(1500);
          const file = path.join(out, name, `${reader.name}-${step}-${size}-${scheme}.png`);
          fs.mkdirSync(path.dirname(file), { recursive: true });
          for (const what of await page.evaluate(measure, { COVER, WIDEST, expect: step === 'home' ? reader.expect : '' })) note(`${step}: ${what}`);
          if (step === 'kept' || step === 'read-done') continue;   // nothing new to see
          if (live && !await page.locator('#case').count()) note(`${step}: the bookcase is not there; the session in LIVE_STATE is probably signed out`);
          // on a running hub, say how many Books facing out still show the cover the page drew
          if (live) {
            const [drawn, faces] = await page.evaluate(() => { const f = [...document.querySelectorAll('.face .cv')]; return [f.filter((c) => !c.querySelector('img.art.ok')).length, f.length]; });
            console.log(`INFO ${where}: ${faces - drawn} of ${faces} Books facing out show a real cover`);
          }
          picturing = true;
          await page.screenshot({ path: file, fullPage: true });
          picturing = false;
          pictures++;
          // a Book pulled off the shelf has the same cover
          const cover = page.locator('.face.big .cv');
          if (step === 'home' && await cover.count()) {
            await cover.click();
            await page.locator('#pull.on').waitFor();
            await page.waitForTimeout(400);
            for (const what of await page.evaluate(measure, { COVER, WIDEST })) note(`${step}, a Book pulled out: ${what}`);
            await page.keyboard.press('Escape');
          }
        } catch (e) {
          note(`step ${step}: ${e.message.split('\n')[0]}`);
        }
      }
      await context.close();
      if (link && !run.away) await link.down();
    }
    await browser.close();
  }

  for (const problem of problems) console.log(`FAIL ${problem}`);
  console.log(`${pictures} pictures in ${out}; ${problems.length} problem(s)`);
  process.exit(problems.length ? 1 : 0);
}

main().catch((e) => { console.error(e); process.exit(1); });
