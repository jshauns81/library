#!/usr/bin/env node
// Headless click test for the Readers page.
//
// It starts scripts/readers-stand-in.js (a stand-in hub with invented people)
// and drives the real page assets against it at phone and desktop size, in
// both themes: the way to the Sharing page, a Reader with no household
// library marked, a Reader the hub cannot narrow, a Reader who holds every
// household library, a link that names its account, and a hub whose Join
// requests are off. It fails on a script error, a blocked inline style, a
// page that scrolls sideways or a control under 44px.
//
// Usage, in the pinned Playwright image as e2e/shots.sh runs it:
//   PLAYWRIGHT=/tmp/node_modules/playwright-core node scripts/readers-click-test.js
//
// PORT picks the loopback port (default 19460). BROWSERS is "chromium" (the
// default) or "webkit". SHOTS names a directory for screenshots.
const playwright = require(process.env.PLAYWRIGHT || 'playwright-core');
const path = require('path');
const { start } = require('./readers-stand-in.js');

const port = +process.env.PORT || 19460;
const shots = process.env.SHOTS || '';
const sizes = { phone: { width: 390, height: 844 }, desktop: { width: 1440, height: 900 } };
let failed = 0;
const check = (where, ok, what) => { if (!ok) { failed++; console.log(`FAIL ${where}: ${what}`); } return ok; };

(async () => {
  const { server, origin, log } = await start(port);
  const set = q => fetch(`${origin}/stand-in/set?${q}`).then(r => r.json());
  const engine = (process.env.BROWSERS || 'chromium').trim();
  if (engine !== 'chromium' && engine !== 'webkit') throw new Error(`unknown browser ${engine}`);
  const browser = await playwright[engine].launch(engine === 'chromium' ? { executablePath: process.env.CHROMIUM || undefined, args: ['--no-sandbox'] } : {});
  try {
    for (const [name, viewport] of Object.entries(sizes)) for (const scheme of ['light', 'dark']) {
      const where = `${name}/${scheme}`;
      await set('reset=1');
      const context = await browser.newContext({ viewport, colorScheme: scheme, hasTouch: name === 'phone' });
      const page = await context.newPage();
      const errors = [];
      page.on('pageerror', e => errors.push(String(e)));
      page.on('console', m => { if (m.type() === 'error' && !/Failed to load resource/.test(m.text())) errors.push(m.text()); });
      const shot = async what => { if (shots) { await page.waitForTimeout(300); await page.screenshot({ path: path.join(shots, `readers-${name}-${scheme}-${what}.png`), fullPage: true }); } };
      // the controls that are smaller than 44px either way
      const small = () => page.evaluate(() => [...document.querySelectorAll('#readers button, #readers label, #readers a, #readers select')].filter(e => e.getClientRects().length)
        .map(e => { const r = e.getBoundingClientRect(); return r.width < 43.5 || r.height < 43.5 ? `${e.textContent.trim().slice(0, 30)} ${Math.round(r.width)}x${Math.round(r.height)}` : ''; }).filter(Boolean).join(', '));
      const sideways = () => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      const row = reader => page.locator(`#ready article[data-reader="${reader}"]`);
      const open = async () => { await page.goto(origin + '/readers'); await page.evaluate(() => document.fonts.ready); };

      /* ───────── the page of a hub with Join requests and Sharing on ───────── */
      await open();
      await page.waitForSelector('#ready article[data-reader="reader-four"] .shared');
      await page.waitForSelector('#ready article[data-reader="reader-two"] .shared');
      await page.waitForSelector('#ready article[data-reader="reader-three"] .shared');
      check(where, await page.locator('#readers > header a[href="/share/"]').textContent() === 'Sharing', 'the page has no way to the Sharing page');

      // no library is marked: the page says so and sends the Admin to the Sharing page
      const two = await row('reader-two').textContent();
      check(where, /No library is marked as the household’s yet/.test(two), `with no household library the row says "${two}"`);
      check(where, await row('reader-two').locator('.none a[href="/share/"]').count() === 1, 'with no household library there is no link to the Sharing page');
      check(where, await row('reader-two').locator('button[data-do="give-library"], button[data-do="give-all"], select').count() === 0, 'with no household library a library or everything is still offered');

      // what the hub cannot narrow is said under the Reader, beside what can be Shared
      const three = await row('reader-three').textContent();
      check(where, /Not narrowed\. Reader Three: their Audiobookshelf user is an administrator there/.test(three), `the row of a Reader the hub cannot narrow says "${three}"`);
      check(where, await row('reader-three').locator('select option').count() === 2 && await row('reader-three').locator('button[data-do="give-library"]').count() === 1
        && await row('reader-three').locator('button[data-do="give-all"]').count() === 1, 'a Reader with household libraries to share is not offered them');
      check(where, !/No library is marked/.test(three), 'a hub with household libraries says none is marked');

      // every household library is held whole: none is offered, and everything still is
      const four = await row('reader-four').textContent();
      check(where, !/No library is marked/.test(four) && await row('reader-four').locator('select, button[data-do="give-library"]').count() === 0
        && await row('reader-four').locator('button[data-do="give-all"]').count() === 1, `a Reader who holds every household library is shown "${four}"`);
      check(where, await small() === '', `controls under 44px: ${await small()}`);
      check(where, await sideways() <= 0, `the page scrolls sideways by ${await sideways()}px`);
      await shot('1-readers');

      // a link is for the account the page names: its id in the Service goes with the choice
      const link = page.locator('#approving button[data-do="link"]');
      check(where, await link.textContent() === 'Link Linked-Reader', `the Link button says "${await link.textContent().catch(() => '')}"`);
      let asked = '';
      page.once('dialog', d => { asked = d.message(); d.accept(); });
      await link.click();
      await page.waitForTimeout(400);
      const sent = (await log()).posts.find(l => l.route === '/readers/approve');
      check(where, /Link the Grimmory account Linked-Reader to Linked Reader\?/.test(asked), `the question before a link was "${asked}"`);
      check(where, !!sent && sent.ok && sent.reader === 'linked-reader' && sent.link_grimmory === '1' && sent.link_grimmory_account === '9', `a link sent ${JSON.stringify(sent)}`);

      // the way to the Sharing page is a link the Admin can follow
      await page.locator('#readers > header a[href="/share/"]').click();
      await page.waitForURL(origin + '/share/');

      /* ───────── Sharing off: no way to a page that is not there ───────── */
      await set('sharing=0'); await open();
      await page.waitForSelector('#ready article[data-reader="reader-two"]');
      check(where, await page.locator('#readers a[href="/share/"]').count() === 0, 'a hub with Sharing off links to the Sharing page');

      /* ───────── Join requests off: the page says so and why, and asks the hub nothing ───────── */
      await set('reset=1'); await set('off=1'); await open();
      const off = await page.locator('#notice').textContent();
      check(where, /^Join requests are off\. HUB_READER_GROUP names the Admins’ group/.test(off.replace(/'/g, '’')) && /Set HUB_READER_GROUP to another group/.test(off), `with Join requests off the page says "${off}"`);
      check(where, await page.locator('#notice').isVisible() && await page.locator('#requests, #ready, #approving').count() === 0, 'with Join requests off the lists are still drawn');
      await page.waitForTimeout(300);
      check(where, !(await log()).asked.includes('/api/readers'), 'with Join requests off the page still asks for /api/readers');
      check(where, await small() === '' && await sideways() <= 0, 'with Join requests off a control is small or the page scrolls sideways');
      await shot('2-off');

      check(where, errors.length === 0, `script errors: ${errors.join(' | ')}`);
      await context.close();
    }
  } finally {
    await browser.close();
    await new Promise(ok => server.close(ok));
  }
  console.log(failed ? `${failed} check(s) failed` : 'the Readers page passed every check');
  process.exit(failed ? 1 : 0);
})().catch(e => { console.error(e); process.exit(1); });
