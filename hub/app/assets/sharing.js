/* Book Hoard: Sharing. Hand-written, no build step.
   The Share sheet lets an Admin open a Book or a Series to a Reader: one row
   for each Reader, a tick for the ebook and one for the audiobook, and what
   the hub has made of each in words. The hub decides everything; the sheet
   asks it and shows what it answers.
   For a Reader who may ask for Books, the same file words the case's Get
   controls as asking. */
(() => {
'use strict';
const S = document.getElementById('share'), C = document.getElementById('case');
if (!S || !C) return;
const PULL = document.getElementById('pull');
const $ = (s, r = S) => r.querySelector(s), $$ = (s, r = S) => [...r.querySelectorAll(s)];
const esc = s => String(s == null ? '' : s).replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));
const FORMATS = [['ebook', 'Ebook'], ['audiobook', 'Audiobook']];
const WIDER = { series: 'with its Series', library: 'with a whole library', all: 'with everything' };
const REFUSED = {
  folder_shared: 'The ebook shares its folder with another Book, so it can be Shared only with its Series.',
  has_library: 'This Reader already has the library it is in.',
  no_copy: 'That Format is not in the household library yet.',
  not_ready: 'This Reader is not set up yet.'
};
const AGAIN = 2500, TRIES = 16;

/* ───────── the sheet ───────── */
// at: { kind: 'book' | 'series', id, opener }, view: what /api/share answered
let at = null, view = null, busy = false, timer = 0, tries = 0, closing = 0;

function build() {
  S.innerHTML = `<div class="s-veil" data-share-close></div>
<div class="s-sheet" role="dialog" aria-modal="true" aria-labelledby="s-title">
  <div class="s-head"><div><p class="s-kind"></p><h2 id="s-title" tabindex="-1"></h2></div><button class="s-x" data-share-close>Close</button></div>
  <div class="s-body"></div>
  <p class="s-word" role="status"></p>
  <p class="s-more"><a href="/share/">Household libraries and Books asked for</a></p>
</div>`;
}
const word = text => { const w = $('.s-word'); if (w) w.textContent = text || ''; };

function draw() {
  const body = $('.s-body'); if (!body || !at) return;
  const held = document.activeElement && S.contains(document.activeElement) ? document.activeElement.dataset : null;
  $('.s-kind').textContent = at.kind === 'series' ? 'Share the Series' : 'Share the Book';
  $('#s-title').textContent = (view && view.title) || at.title || '';
  if (!view) { body.innerHTML = `<p class="s-note">${at.failed ? 'Couldn’t read what is Shared.' : 'Reading what is Shared.'}</p>${at.failed ? '<button class="s-btn" data-share-again>Try again</button>' : ''}`; return; }
  const can = view.can || {};
  let html = can.why ? `<p class="s-note">${esc(can.why)}</p>` : '';
  if (!view.readers.length) html += '<p class="s-note">No Reader is set up yet. A Reader appears here once their Join request is Approved.</p>';
  else html += '<ul class="s-list">' + view.readers.map(r => {
    const says = [];
    const ticks = FORMATS.map(([format, label]) => {
      const mine = view.shares.filter(s => s.reader === r.reader && (s.format === format || !s.format));
      const own = mine.find(s => s.kind === at.kind), wider = mine.find(s => s.kind !== at.kind);
      const able = can[format] === at.kind;
      const how = wider ? WIDER[wider.kind] || 'with more' : '';
      if (own) says.push(`${label}: ${own.say || 'Shared'}`);
      else if (wider) says.push(wider.state === 'applied' ? `${label}: Shared ${how}` : `${label}, ${how}: ${wider.say}`);
      // they asked for a Book the household already had: it is theirs when an Admin ticks it
      else if ((view.asks || []).some(a => a.reader === r.reader && a.format === format)) says.push(`${label}: asked for`);
      const off = !!busy || (!own && (!!wider || !able));
      // the tick just pressed keeps its new state until the hub has answered
      const pressed = busy && busy.reader === r.reader && busy.format === format;
      const on = pressed ? busy.on : !!(own || wider);
      return `<label class="s-tick"><input type="checkbox" data-reader="${esc(r.reader)}" data-format="${format}"${own ? ` data-share="${esc(own.id)}"` : ''}${on ? ' checked' : ''}${off ? ' disabled' : ''}><span>${label}</span></label>`;
    }).join('');
    return `<li><b>${esc(r.name)}</b>${ticks}${says.length ? `<p class="s-say">${esc(says.join('. '))}.</p>` : ''}</li>`;
  }).join('') + '</ul>';
  body.innerHTML = html;
  if (held && held.reader) { const again = $$('input', body).find(i => i.dataset.reader === held.reader && i.dataset.format === held.format); if (again && !again.disabled) again.focus({ preventScroll: true }); else $('#s-title').focus({ preventScroll: true }); }
  else if (at.back) { const again = $$('input', body).find(i => i.dataset.reader === at.back.reader && i.dataset.format === at.back.format); if (again && !again.disabled) { at.back = null; again.focus({ preventScroll: true }); } }
}

async function load() {
  clearTimeout(timer);
  const here = at; if (!here) return;
  let got = null;
  try {
    const r = await fetch(`/api/share?${here.kind}=${encodeURIComponent(here.id)}`, { headers: { Accept: 'application/json' }, redirect: 'manual' });
    if (r.ok) got = await r.json();
  } catch (e) { got = null; }
  if (at !== here) return;
  if (!got || !Array.isArray(got.readers) || !Array.isArray(got.shares)) { if (!view) { at.failed = true; draw(); } return; }
  at.failed = false; view = got; draw();
  // the hub is still at work on a share: look again in a while
  if (view.shares.some(s => s.state === 'pending') && tries++ < TRIES) timer = setTimeout(load, AGAIN);
}

function show(kind, id, opener) {
  if (!id) return;
  clearTimeout(closing); clearTimeout(timer);
  const b = kind === 'book' && window.hoardCase && window.hoardCase.books ? window.hoardCase.books[id] : null;
  at = { kind, id, opener, title: b ? b.title : '', failed: false }; view = null; busy = false; tries = 0;
  build(); draw();
  S.hidden = false; S.getBoundingClientRect(); S.classList.add('open');
  C.inert = true; if (PULL) PULL.inert = true;
  $('#s-title').focus({ preventScroll: true });
  load();
}
function hide() {
  if (!at) return;
  const opener = at.opener;
  clearTimeout(timer); at = view = null;
  S.classList.remove('open');
  C.inert = false; if (PULL) PULL.inert = false;
  closing = setTimeout(() => { S.hidden = true; S.innerHTML = ''; }, matchMedia('(prefers-reduced-motion:reduce)').matches ? 0 : 320);
  if (opener && opener.isConnected) opener.focus({ preventScroll: true });
}

async function change(input) {
  if (busy || !at || !view) return;
  const here = at, taking = !!input.dataset.share;
  const fields = { csrf: view.csrf || C.dataset.csrf || '' };
  if (taking) fields.share = input.dataset.share;
  else Object.assign(fields, { reader: input.dataset.reader, kind: here.kind, format: input.dataset.format }, here.kind === 'series' ? { series: here.id } : { book: here.id });
  busy = { reader: input.dataset.reader, format: input.dataset.format, on: !taking };
  // a tick that cannot be pressed cannot hold the focus: it comes back when the hub has answered
  at.back = { reader: busy.reader, format: busy.format };
  word(''); draw();
  let ok = false, why = '';
  try {
    const r = await fetch(taking ? '/share/take' : '/share/give', { method: 'POST', body: new URLSearchParams(fields), headers: { Accept: 'application/json' }, redirect: 'manual' });
    ok = r.ok;
    if (!ok) why = ((await r.json().catch(() => null)) || {}).error || '';
  } catch (e) { ok = false; }
  if (at !== here) return;
  busy = false; tries = 0;
  if (!ok) word(REFUSED[why] || 'Couldn’t change that. Nothing was changed.');
  await load();
  if (at === here && !view) draw();
}

document.addEventListener('click', e => {
  const t = e.target;
  const one = t.closest('[data-share]:not(input)'); if (one && !S.contains(one)) return show('book', one.dataset.share, one);
  const all = t.closest('[data-share-series]'); if (all) return show('series', all.dataset.shareSeries, all);
  if (!at) return;
  if (t.closest('[data-share-close]')) return hide();
  if (t.closest('[data-share-again]')) { at.failed = false; draw(); load(); }
});
S.addEventListener('change', e => { if (e.target.matches('input[data-reader]')) change(e.target); });
// before the case hears it, so Escape closes the sheet and leaves the Book pulled
window.addEventListener('keydown', e => { if (at && e.key === 'Escape') { e.stopImmediatePropagation(); e.preventDefault(); hide(); } }, true);

/* ───────── the words on the case ───────── */
const asks = () => { const d = window.hoardCase; return !!d && !!d.ask && !d.admin; };
function reword() {
  if (PULL) {
    const one = $('button[data-share]', PULL), all = $('button[data-share-series]', PULL);
    if (one && all) { one.textContent = 'Share this Book'; all.textContent = 'Share the Series'; }
  }
  if (!asks()) return;
  if (PULL) {
    const get = $('.btn[data-act="get"]', PULL); if (get && get.textContent === 'Get it') get.textContent = 'Ask for it';
    $$('.mk.get', PULL).forEach(m => { const l = m.getAttribute('aria-label') || ''; if (l.startsWith('Get ')) m.setAttribute('aria-label', 'Ask for ' + l.slice(4)); });
  }
  $$('[data-get],[data-getall]', document).forEach(m => {
    const l = m.getAttribute('aria-label') || '';
    if (l.startsWith('Get every missing book of ')) m.setAttribute('aria-label', 'Ask for every missing Book of ' + l.slice(26));
    else if (l.startsWith('Get ')) m.setAttribute('aria-label', 'Ask for ' + l.slice(4));
  });
}
document.addEventListener('hoard:case', reword);
document.addEventListener('hoard:pull', reword);
reword();
})();
