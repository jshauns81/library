#!/usr/bin/env node
// Screenshots of Book Hoard for each seeded Reader. TEST ONLY.
//
// For every Reader it walks a list of named steps at phone and desktop size,
// in light and dark, in Chromium and in WebKit (the household reads in
// Safari). It fails on a console error, a script error, or a request that
// fails or answers 400 or above, and writes one PNG per step to e2e/out/.
//
// Usage:
//   PLAYWRIGHT=/path/to/node_modules/playwright-core node e2e/shots.js
//
// Optional: BROWSERS=chromium,webkit  READERS=reader-one  OUT=/some/dir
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
};

// The sign-on stand-in (e2e/sso/nginx.conf) serves one Reader per port.
const readers = [
  { name: 'admin-reader', about: 'an Admin', url: origin(port('E2E_ADMIN_PORT', 18101)), steps: ['home'] },
  { name: 'reader-one', about: 'the existing Reader', url: origin(port('E2E_READER_ONE_PORT', 18102)), steps: ['home'] },
  { name: 'reader-two', about: 'signed in, no Service accounts', url: origin(port('E2E_READER_TWO_PORT', 18103)), steps: ['home'] },
  { name: 'young-reader', about: 'signed in, no Service accounts', url: origin(port('E2E_YOUNG_READER_PORT', 18104)), steps: ['home'] },
];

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
  const chosen = readers.filter((r) => !only.length || only.includes(r.name));
  const problems = [];
  let pictures = 0;

  for (const name of browsers) {
    if (!playwright[name]) throw new Error(`unknown browser ${name}`);
    const browser = await playwright[name].launch(name === 'chromium' ? { args: ['--no-sandbox'] } : {});
    for (const reader of chosen) for (const [size, device] of Object.entries(sizes)) for (const scheme of schemes) {
      // isMobile is a Chromium and WebKit option; Firefox would reject it.
      const context = await browser.newContext({ ...device, colorScheme: scheme });
      const page = await context.newPage();
      page.setDefaultTimeout(10000);
      const where = `${name}/${reader.name}/${size}/${scheme}`;
      const note = (what) => problems.push(`${where}: ${what}`);
      page.on('pageerror', (e) => note(`script error: ${e.message}`));
      // While it takes a picture, Playwright's WebKit adds a stylesheet of its
      // own, which the hub's style-src 'self' policy refuses. That one message
      // comes from the test tool, not the page, so it is not a failure.
      let picturing = false;
      page.on('console', (m) => {
        if (m.type() !== 'error') return;
        if (picturing && /^Refused to apply a stylesheet/.test(m.text())) return;
        note(`console error: ${m.text()}`);
      });
      page.on('requestfailed', (r) => note(`request failed: ${r.method()} ${r.url()} (${r.failure()?.errorText})`));
      page.on('response', (r) => { if (r.status() >= 400) note(`${r.status()} from ${r.request().method()} ${r.url()}`); });

      for (const step of reader.steps) {
        try {
          await steps[step](page, reader);
          await settle(page);
          const file = path.join(out, name, `${reader.name}-${step}-${size}-${scheme}.png`);
          fs.mkdirSync(path.dirname(file), { recursive: true });
          picturing = true;
          await page.screenshot({ path: file, fullPage: true });
          picturing = false;
          pictures++;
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
