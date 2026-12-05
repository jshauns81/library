#!/usr/bin/env node
// Headless click test for the bookcase (Home).
//
// It drives a running hub in Chromium at phone and desktop size, in both
// themes, and fails on a script error, a sideways-scrolling page, a spine
// title under 10px, or a control that does not answer a tap.
//
// It reads only what the page shows and never sends a write: taps stop at the
// pulled-out Book.
//
// Usage:
//   PLAYWRIGHT=/path/to/node_modules/playwright-core \
//   HUB_HEADERS='{"X-authentik-username":"reader","X-authentik-groups":"authentik Admins"}' \
//   node scripts/bookcase-click-test.js http://127.0.0.1:8080/
//
// CHROMIUM may name the browser binary when Playwright has not installed one.
const { chromium } = require(process.env.PLAYWRIGHT || 'playwright-core');

const url = process.argv[2];
if (!url) { console.error('usage: bookcase-click-test.js <hub url>'); process.exit(2); }
const headers = process.env.HUB_HEADERS ? JSON.parse(process.env.HUB_HEADERS) : {};
const sizes = { phone: { width: 390, height: 844 }, desktop: { width: 1440, height: 900 } };
let failed = 0;
const check = (where, ok, what) => { if (!ok) { failed++; console.log(`FAIL ${where}: ${what}`); } };

(async () => {
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM || undefined, args: ['--no-sandbox'] });
  for (const [name, viewport] of Object.entries(sizes)) for (const scheme of ['light', 'dark']) {
    const where = `${name}/${scheme}`;
    const context = await browser.newContext({ viewport, colorScheme: scheme, hasTouch: name === 'phone', extraHTTPHeaders: headers });
    const page = await context.newPage();
    const errors = [];
    page.on('pageerror', e => errors.push(String(e)));
    page.on('console', m => { if (m.type() === 'error' && !/Failed to load resource/.test(m.text())) errors.push(m.text()); });
    page.on('request', r => { if (r.method() !== 'GET') errors.push(`the test sent ${r.method()} ${r.url()}`); });
    await page.goto(url);
    await page.evaluate(() => document.fonts.ready);
    await page.waitForTimeout(500);
    const escape = async () => { await page.keyboard.press('Escape'); await page.waitForTimeout(350); };
    const open = () => page.evaluate(() => document.getElementById('pull').classList.contains('on'));

    check(where, await page.locator('#case .bay').count() >= 2, 'the case has no shelves');
    check(where, await page.locator('#dragon').evaluate(i => i.complete && i.naturalWidth > 0), 'the dragon did not load');
    check(where, await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), 'the page scrolls sideways');
    const small = await page.evaluate(() => [...document.querySelectorAll('.bay .sp .t')]
      .filter(t => t.offsetParent && parseFloat(getComputedStyle(t).fontSize) < 10).length);
    check(where, small === 0, `${small} spine titles are under 10px`);
    const banned = await page.evaluate(() => (document.getElementById('case').innerText.match(
      /\b(Journey|Format|Owned|Match|Position|Weave|Stale|Bookdrop|Proposal|Wanted|Snatched|Needs attention|Admin)\b|\p{Extended_Pictographic}/gu) || []).join(', '));
    check(where, banned === '', `banned words on the case: ${banned}`);

    // the Book he is in: on the first screen, with a way in
    const big = page.locator('.face.big');
    if (await big.count()) {
      const box = await big.boundingBox();
      check(where, box && box.y >= 0 && box.y + box.height <= viewport.height, 'the Book he is in is not whole on the first screen');
      if (name === 'phone') check(where, box && box.height >= 300, `the opening cover is only ${box && Math.round(box.height)}px tall`);
      const tab = page.locator('.now a.tab').first();
      if (await tab.count()) {
        const t = await tab.boundingBox();
        check(where, t && t.x >= 0 && t.x + t.width <= viewport.width + 1, 'Listen or Read is cut off');
        check(where, /^https?:/.test(await tab.getAttribute('href') || ''), 'Listen or Read has no address');
      }
      await big.locator('.cv').click();
      await page.waitForTimeout(350);
      check(where, await open(), 'tapping the cover did not pull the Book out');
      await escape();
      check(where, !(await open()), 'Escape did not put the Book back');
    }

    // every kind of spine answers a tap with the Book
    for (const kind of ['.sp.here', '.sp.fin', '.sp.look', '.sp.dl', '.sp.fail', '.sp.offer .tb', '.hw .hs', '.sp.soon']) {
      const spine = page.locator(`.bay:not(#find) ${kind}`).first();
      if (!(await spine.count())) continue;
      await spine.scrollIntoViewIfNeeded();
      await spine.click();
      await page.waitForTimeout(350);
      check(where, await open(), `${kind} did not pull its Book out`);
      if (kind === '.sp.fail') {
        const words = await page.locator('#pull .acts').innerText();
        check(where, /Try again/.test(words) && /I’ll find it myself/.test(words), 'a failed Book does not offer both answers');
        check(where, await page.locator('#pull .say').count() === 1, 'a failed Book does not say what happened');
      }
      await escape();
    }

    // a bundle opens and folds again
    const fold = page.locator('.bay:not(#find) .fold:not(.shut)').first();
    if (await fold.count()) {
      const bay = fold.locator('xpath=ancestor::section');
      const before = await bay.locator('.sp, .hw').count();
      await fold.scrollIntoViewIfNeeded();
      await fold.click();
      await page.waitForTimeout(450);
      check(where, await bay.locator('.sp, .hw').count() > before, 'a bundle did not open');
      const shut = bay.locator('.fold.shut').first();
      if (await shut.count()) { await shut.click(); await page.waitForTimeout(450); }
      check(where, await bay.locator('.sp, .hw').count() === before, 'a bundle did not fold again');
    }

    // the pile of finished Books opens and folds again
    const older = page.locator('#older');
    if (await older.count()) {
      const before = await page.locator('#pile .flat').count();
      await page.evaluate(() => scrollTo(0, 0));
      await older.click();
      await page.waitForTimeout(450);
      check(where, await page.locator('#pile .flat').count() > before, 'the pile did not open');
      await page.locator('#older').click();
      await page.waitForTimeout(450);
      check(where, await page.locator('#pile .flat').count() === before, 'the pile did not fold again');
    }

    // the empty shelf: nonsense finds nothing and says so with empty slots
    const q = page.locator('#q');
    await q.fill('zzqxj');
    await page.waitForTimeout(2600);
    check(where, await page.locator('#find.none .slot').count() === 3 || await page.locator('#find.busy').count() === 1, 'a search with no answer shows nothing');
    // a title on the case is found on the case
    const title = await page.evaluate(() => { const t = document.querySelector('.bay:not(#find) .sp.here .t'); return t ? t.textContent.trim().split(/\s+/).slice(0, 2).join(' ') : ''; });
    if (title.length > 3) {
      await q.fill(title);
      await page.waitForTimeout(1200);
      check(where, await page.locator('#find .vrow .sp, #find .vrow .hw, .bay.lit').count() > 0, `typing "${title}" found nothing`);
      if (name === 'phone') check(where, await q.evaluate(e => { const r = e.getBoundingClientRect(); return r.top >= 0 && r.bottom <= innerHeight; }), 'what he typed scrolled out of sight');
    }
    await page.locator('#x').click();
    await page.waitForTimeout(400);
    check(where, await page.locator('#find.has').count() === 0 && await q.inputValue() === '', 'clearing the search left something behind');

    check(where, errors.length === 0, errors.join(' | '));
    await context.close();
    console.log(`${where} done`);
  }
  await browser.close();
  console.log(failed ? `${failed} failed` : 'all passed');
  process.exit(failed ? 1 : 0);
})();
