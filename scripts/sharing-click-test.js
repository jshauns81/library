#!/usr/bin/env node
// Headless click test for the Share sheet.
//
// It starts scripts/sharing-stand-in.js (a stand-in hub with synthetic Books
// and Readers) and drives the real page assets against it at phone and
// desktop size, in both themes: the Share buttons on a pulled Book, the sheet
// of a Book and of a Series, a give, a take, a give the hub refuses, a hub
// that cannot answer, no Reader set up, Escape, a Book a Reader asked for,
// and the words a Reader asks for a Book with. It fails on a script error, a blocked inline style or a
// control under 44px.
//
// Usage, in the pinned Playwright image as e2e/shots.sh runs it:
//   PLAYWRIGHT=/tmp/node_modules/playwright-core node scripts/sharing-click-test.js
//
// PORT picks the loopback port (default 19450). BROWSERS is "chromium" (the
// default) or "webkit". SHOTS names a directory for screenshots.
const playwright = require(process.env.PLAYWRIGHT || 'playwright-core');
const path = require('path');
const { start } = require('./sharing-stand-in.js');

const port = +process.env.PORT || 19450;
const shots = process.env.SHOTS || '';
const sizes = { phone: { width: 390, height: 844 }, desktop: { width: 1440, height: 900 } };
let failed = 0;
const check = (where, ok, what) => { if (!ok) { failed++; console.log(`FAIL ${where}: ${what}`); } return ok; };

(async () => {
  const { server, origin, log } = await start(port);
  const set = q => fetch(`${origin}/stand-in/set?${q}`).then(r => r.json());
  // BROWSERS is "chromium" (the default) or "webkit": one browser a run.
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
      const shot = async what => { if (shots) { await page.waitForTimeout(450); await page.screenshot({ path: path.join(shots, `${name}-${scheme}-${what}.png`) }); } };
      // the controls of a part of the page that are smaller than 44px either way
      const small = sel => page.evaluate(s => [...document.querySelectorAll(`${s} button, ${s} label, ${s} a`)].filter(e => e.getClientRects().length)
        .map(e => { const r = e.getBoundingClientRect(); return r.width < 43.5 || r.height < 43.5 ? `${e.textContent.trim()} ${Math.round(r.width)}x${Math.round(r.height)}` : ''; }).filter(Boolean).join(', '), sel);
      const open = async () => { await page.goto(origin + '/'); await page.evaluate(() => document.fonts.ready); await page.waitForSelector('.bay [data-id="h1"]'); };
      const pull = async id => {
        const el = page.locator(`.bay [data-id="${id}"] [data-open], .bay [data-id="${id}"][data-open]`).first();
        await el.scrollIntoViewIfNeeded(); await el.click(); await page.waitForSelector('#pull.on'); await page.waitForTimeout(380);
      };
      const sheet = page.locator('#share .s-sheet');
      const tick = (reader, format) => page.locator(`#share input[data-reader="${reader}"][data-format="${format}"]`);
      const says = reader => page.locator(`#share li:has(input[data-reader="${reader}"]) .s-say`).textContent().catch(() => '');
      const closed = () => page.waitForFunction(() => document.getElementById('share').hidden, null, { timeout: 3000 }).then(() => true, () => false);

      /* ───────── an Admin, a Book ───────── */
      await open(); await pull('h1');
      const one = page.locator('#pull button[data-share]'), all = page.locator('#pull button[data-share-series]');
      check(where, await one.textContent() === 'Share this Book' && await all.textContent() === 'Share the Series', 'the two Share buttons do not say what each shares');
      const sizeOf = async l => { const b = await l.boundingBox(); return b ? Math.min(b.width, b.height) : 0; };
      check(where, await sizeOf(one) >= 44 && await sizeOf(all) >= 44, `a Share button is under 44px: ${await sizeOf(one)}, ${await sizeOf(all)}`);
      await shot('1-pulled');

      await one.click();
      await sheet.waitFor(); await page.waitForSelector('#share .s-list'); await page.waitForTimeout(380);
      check(where, await page.locator('#s-title').textContent() === 'The Salt Lantern', 'the sheet is not named for the Book');
      check(where, await page.locator('#share .s-list li').count() === 3, 'the sheet does not list each Reader once');
      check(where, await small('#share') === '', `sheet controls under 44px: ${await small('#share')}`);
      check(where, await page.locator('#share .s-more a[href="/share/"]').count() === 1, 'the sheet has no way to the Sharing page');
      check(where, await page.evaluate(() => document.getElementById('case').inert && document.getElementById('pull').inert), 'the case behind the sheet can still be used');
      check(where, await page.evaluate(() => { const r = document.querySelector('#share .s-sheet').getBoundingClientRect(); return r.left >= 0 && r.right <= innerWidth + 1 && r.bottom <= innerHeight + 1; }), 'the sheet runs off the screen');
      await shot('2-sheet');

      // a give: Being Shared at once, Shared once the hub has caught up
      await tick('reader-two', 'ebook').click();
      await page.waitForFunction(() => /Ebook: Being Shared/.test(document.querySelector('#share').textContent), null, { timeout: 3000 }).catch(() => {});
      check(where, /^Ebook: Being Shared\.$/.test(await says('reader-two')), `after a give the row says "${await says('reader-two')}"`);
      await shot('3-being-shared');
      await page.waitForFunction(() => /Ebook: Shared\./.test(document.querySelector('#share').textContent), null, { timeout: 6000 }).catch(() => {});
      check(where, /^Ebook: Shared\.$/.test(await says('reader-two')), `once the hub has caught up the row says "${await says('reader-two')}"`);
      await tick('reader-two', 'audiobook').click();
      await page.waitForFunction(() => /Audiobook: Shared\./.test(document.querySelector('#share').textContent), null, { timeout: 6000 }).catch(() => {});
      const gave = (await log()).filter(l => l.route === '/share/give');
      check(where, gave.length === 2 && gave[0].ok && gave[0].reader === 'reader-two' && gave[0].kind === 'book' && gave[0].format === 'ebook' && gave[0].book === 'h1' && gave[1].format === 'audiobook',
        `the gives were ${JSON.stringify(gave)}`);
      await shot('4-shared');

      // a give the hub refuses: the tick goes back and the sheet says why
      await set('refuse=has_library');
      await tick('reader-one', 'ebook').click();
      await page.waitForFunction(() => document.querySelector('#share .s-word').textContent !== '', null, { timeout: 3000 }).catch(() => {});
      check(where, await page.locator('#share .s-word').textContent() === 'This Reader already has the library it is in.', `a refused give says "${await page.locator('#share .s-word').textContent()}"`);
      check(where, !(await tick('reader-one', 'ebook').isChecked()), 'a refused give left its tick on');
      await shot('5-refused');

      // a take
      await tick('reader-two', 'ebook').click();
      await page.waitForFunction(() => !/Ebook:/.test(document.querySelector('#share').textContent), null, { timeout: 3000 }).catch(() => {});
      const took = (await log()).filter(l => l.route === '/share/take');
      check(where, took.length === 1 && took[0].ok && took[0].share === '1' && !(await tick('reader-two', 'ebook').isChecked()), `the takes were ${JSON.stringify(took)}`);

      // Escape closes the sheet, leaves the Book pulled and gives the button back its focus
      await page.keyboard.press('Escape');
      check(where, await closed(), 'Escape did not close the sheet');
      check(where, await page.evaluate(() => document.getElementById('pull').classList.contains('on') && !document.getElementById('case').inert), 'Escape put the Book back, or left the case unusable');
      check(where, await page.evaluate(() => document.activeElement && document.activeElement.matches('#pull button[data-share]')), 'closing the sheet did not return to the Share button');

      /* ───────── a Book a Reader asked for, which the household held already ───────── */
      await set('asked=reader-three:ebook');
      await one.click(); await page.waitForSelector('#share .s-list');
      check(where, /^Ebook: asked for\.$/.test(await says('reader-three')), `a Book a Reader asked for says "${await says('reader-three')}"`);
      check(where, !(await tick('reader-three', 'ebook').isChecked()) && await tick('reader-three', 'ebook').isEnabled(), 'an ask shows as Shared, or cannot be answered with the tick');
      check(where, await page.evaluate(() => { const r = document.querySelector('#share .s-sheet').getBoundingClientRect(); return [...document.querySelectorAll('#share .s-list li, #share .s-more')].every(e => { const b = e.getBoundingClientRect(); return b.left >= r.left - 1 && b.right <= r.right + 1; }); }), 'a row runs outside the sheet');
      await shot('5b-asked-for');
      await page.keyboard.press('Escape');
      check(where, await closed(), 'Escape did not close the sheet of an asked Book');
      await set('asked=');

      /* ───────── a Series, with shares that stand ───────── */
      await set('given=reader-one:series:ebook,reader-three:all:,reader-two:series:audiobook:failed');
      await all.click(); await page.waitForSelector('#share .s-list');
      check(where, await page.locator('#share .s-kind').textContent() === 'Share the Series' && await page.locator('#s-title').textContent() === 'The Lantern Road', 'the sheet is not named for the Series');
      check(where, await tick('reader-one', 'ebook').isChecked() && await tick('reader-one', 'ebook').isEnabled(), 'a Series Shared does not show as a tick that can be taken');
      check(where, await tick('reader-three', 'ebook').isChecked() && await tick('reader-three', 'ebook').isDisabled() && /Shared with everything/.test(await says('reader-three')),
        `a Reader with everything shows as "${await says('reader-three')}"`);
      check(where, /Not Shared: Grimmory did not answer/.test(await says('reader-two')), `a share that failed says "${await says('reader-two')}"`);
      check(where, await small('#share') === '', `sheet controls under 44px: ${await small('#share')}`);
      await shot('6-series');
      await page.locator('#share .s-x').click();
      check(where, await closed(), 'Close did not close the sheet');

      /* ───────── a Book that cannot be Shared by itself, and one not here ───────── */
      await page.keyboard.press('Escape'); await pull('h2');
      await page.locator('#pull button[data-share]').click(); await page.waitForSelector('#share .s-list');
      check(where, await tick('reader-one', 'ebook').isDisabled() && await tick('reader-one', 'audiobook').isEnabled() && /only with its Series/.test(await page.locator('#share .s-note').textContent()),
        'a Book in a folder with another does not say so');
      // through the Series it shows as Shared, and cannot be taken from here
      check(where, await tick('reader-one', 'ebook').isChecked() && /Ebook: Shared with its Series/.test(await says('reader-one')), `a Book Shared with its Series says "${await says('reader-one')}"`);
      check(where, /^Audiobook, with its Series: Not Shared: /.test(await says('reader-two')), `a Book whose Series is not Shared yet says "${await says('reader-two')}"`);
      await shot('7-series-only');
      await page.locator('#share .s-veil').click({ position: { x: 5, y: 5 } });
      check(where, await closed(), 'a tap outside did not close the sheet');

      /* ───────── no Reader set up, and a hub that cannot answer ───────── */
      await set('readers=0');
      await page.locator('#pull button[data-share]').click(); await page.waitForSelector('#share .s-note');
      await page.waitForFunction(() => /No Reader is set up yet/.test(document.querySelector('#share').textContent), null, { timeout: 3000 }).catch(() => {});
      check(where, /No Reader is set up yet/.test(await sheet.textContent()), 'with no Reader the sheet does not say so');
      await shot('8-no-readers');
      await page.keyboard.press('Escape'); await closed();
      await set('readers=1'); await set('down=1');
      await page.locator('#pull button[data-share]').click();
      await page.waitForSelector('#share [data-share-again]');
      check(where, /Couldn’t read what is Shared/.test(await sheet.textContent()) && await small('#share') === '', 'a hub that cannot answer is not said, or its button is small');
      await shot('9-down');
      await set('down=0');
      await page.locator('#share [data-share-again]').click();
      check(where, await page.waitForSelector('#share .s-list', { timeout: 3000 }).then(() => true, () => false), 'Try again did not read the shares');
      await page.keyboard.press('Escape'); await closed();

      /* ───────── a Reader who may ask, and one who may not ───────── */
      await set('who=reader'); await open(); await pull('h3');
      check(where, await page.locator('#pull button[data-share], #pull button[data-share-series]').count() === 0, 'a Reader is offered Share');
      check(where, await page.locator('#pull .btn[data-act="get"]').textContent() === 'Ask for it', `a Reader's button says "${await page.locator('#pull .btn[data-act="get"]').textContent().catch(() => '')}"`);
      check(where, await page.evaluate(() => [...document.querySelectorAll('[data-get],[data-getall],#pull .mk.get')].every(e => !/^Get /.test(e.getAttribute('aria-label') || ''))), 'a control still says Get to a Reader');
      await shot('10-reader-asks');
      await page.locator('#pull .btn[data-act="get"]').click();
      await page.waitForTimeout(300);
      check(where, (await log()).some(l => l.route === '/case/ask'), 'asking did not reach /case/ask');
      // a Reader at a limit is told so in the hub's words, and the Book is offered again
      await set('limit=1'); await open(); await pull('h3');
      await page.locator('#pull .btn[data-act="get"]').click();
      await page.waitForSelector('#word.on', { timeout: 3000 }).catch(() => {});
      check(where, await page.locator('#word').textContent().catch(() => '') === 'You can ask for 20 Books a day. Ask again tomorrow, or ask an Admin.',
        `a Reader at a limit is told "${await page.locator('#word').textContent().catch(() => '')}"`);
      check(where, (await log()).some(l => l.route === '/case/ask' && l.limited), 'the ask at a limit did not reach /case/ask');
      await set('limit=0');
      await set('who=plain'); await open(); await pull('h3');
      check(where, await page.locator('#pull .btn[data-act="get"]').count() === 0, 'a Reader who may not ask is offered to');

      check(where, errors.length === 0, `script errors: ${errors.join(' | ')}`);
      await context.close();
    }
  } finally {
    await browser.close();
    await new Promise(ok => server.close(ok));
  }
  console.log(failed ? `${failed} check(s) failed` : 'the Share sheet passed every check');
  process.exit(failed ? 1 : 0);
})().catch(e => { console.error(e); process.exit(1); });
