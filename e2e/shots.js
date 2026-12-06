#!/usr/bin/env node
// Screenshots of Book Hoard for each seeded Reader. TEST ONLY.
//
// For every Reader it walks a list of named steps at phone and desktop size,
// in light and dark, in Chromium and in WebKit (the household reads in
// Safari). It fails on a console error, a script error, or a request that
// fails or answers 400 or above, and writes one PNG per step to e2e/out/.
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
};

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
  return wrong;
}

// The sign-on stand-in (e2e/sso/nginx.conf) serves one Reader per port.
const readers = [
  // The seed gives these two a Book in progress held as an ebook too, which
  // has a Book cover, and one held only as an audiobook, whose cover is square.
  { name: 'admin-reader', about: 'an Admin', url: origin(port('E2E_ADMIN_PORT', 18101)), steps: ['home', 'workshop'], expect: 'both' },
  { name: 'reader-one', about: 'the existing Reader', url: origin(port('E2E_READER_ONE_PORT', 18102)), steps: ['home', 'workshop'], expect: 'both' },
  { name: 'reader-two', about: 'signed in, no Service accounts', url: origin(port('E2E_READER_TWO_PORT', 18103)), steps: ['home'] },
  { name: 'young-reader', about: 'signed in, no Service accounts', url: origin(port('E2E_YOUNG_READER_PORT', 18104)), steps: ['home'] },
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
async function settle(page) {
  await page.waitForLoadState('networkidle');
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
    for (const reader of chosen) for (const [size, device] of Object.entries(sizes)) for (const scheme of schemes) {
      // isMobile is a Chromium and WebKit option; Firefox would reject it.
      const context = await browser.newContext({ ...device, colorScheme: scheme, ...session });
      const page = await context.newPage();
      page.setDefaultTimeout(10000);
      const where = `${name}/${reader.name}/${size}/${scheme}`;
      const note = (what) => problems.push(`${where}: ${what}`);
      page.on('pageerror', (e) => note(`script error: ${e.message}`));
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
        note(`console error: ${m.text()}`);
      });
      page.on('requestfailed', (r) => note(`request failed: ${r.method()} ${r.url()} (${r.failure()?.errorText})`));
      page.on('response', (r) => { if (r.status() >= 400 && !noCover(r.url(), r.status())) note(`${r.status()} from ${r.request().method()} ${r.url()}`); });

      for (const step of reader.steps) {
        try {
          await steps[step](page, reader);
          await settle(page);
          const file = path.join(out, name, `${reader.name}-${step}-${size}-${scheme}.png`);
          fs.mkdirSync(path.dirname(file), { recursive: true });
          for (const what of await page.evaluate(measure, { COVER, WIDEST, expect: step === 'home' ? reader.expect : '' })) note(`${step}: ${what}`);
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
    }
    await browser.close();
  }

  for (const problem of problems) console.log(`FAIL ${problem}`);
  console.log(`${pictures} pictures in ${out}; ${problems.length} problem(s)`);
  process.exit(problems.length ? 1 : 0);
}

main().catch((e) => { console.error(e); process.exit(1); });
