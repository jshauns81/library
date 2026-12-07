/* Book Hoard: the bookcase. Hand-written, no build step.
   The server sends one JSON read model; this file stands the books up. */
(() => {
'use strict';
const C = document.getElementById('case');
if (!C) return;
let D = JSON.parse(C.dataset.case), B = D.books, SH = {};
const CSRF = C.dataset.csrf || '';
const $ = (s, r = document) => r.querySelector(s), $$ = (s, r = document) => [...r.querySelectorAll(s)];
const esc = s => String(s == null ? '' : s).replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));
const wide = () => matchMedia('(min-width:900px)').matches;
const hover = () => matchMedia('(hover:hover)').matches;
const th = new URLSearchParams(location.search).get('theme'); if (th === 'light' || th === 'dark') document.documentElement.dataset.theme = th;

/* The content security policy allows no inline styles, so markup carries its
   custom properties in data-s and they are applied through the style object. */
const paint = root => {
  $$('[data-s]', root).forEach(e => { e.style.cssText = e.dataset.s; e.removeAttribute('data-s'); });
  // a cover the browser already holds is shown at once, without the fade
  $$('img[data-cover]', root).forEach(im => { if (im.complete && im.naturalWidth) im.classList.add('ok', 'had'); });
};
const put = (el, h) => { el.innerHTML = h; paint(el); };

const ICON = {
  ear: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M4 15v-3a8 8 0 0 1 16 0v3"/><rect x="2.5" y="14" width="5" height="7" rx="2" fill="currentColor"/><rect x="16.5" y="14" width="5" height="7" rx="2" fill="currentColor"/></svg>',
  page: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 6.5C10 5 7 4.5 3 5v13.5c4-.5 7 0 9 1.5 2-1.5 5-2 9-1.500V5c-4-.5-7 0-9 1.5z"/><path d="M12 6.5V20"/></svg>',
  ember: '<svg viewBox="0 0 24 24" fill="currentColor"><path d="M12.6 1.5c.6 4.2 5.9 6 5.9 12A6.5 6.5 0 0 1 12 20a6.500 6.500 0 0 1-6.500-6.500c0-2.600 1.400-4 2.300-5.800.9 1 1.500 1.900 1.700 3.100 1.800-2.300 3-5.500 3.100-9.300z"/></svg>',
  find: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round"><circle cx="10.5" cy="10.5" r="6.5"/><path d="M15.5 15.5L21 21"/></svg>',
  x: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round"><path d="M6 6l12 12M18 6L6 18"/></svg>',
  up: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round"><path d="M5 15l7-7 7 7"/></svg>',
  pinch: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round"><path d="M4 6l5 6-5 6M20 6l-5 6 5 6"/></svg>',
  plus: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round"><path d="M12 5v14M5 12h14"/></svg>',
  web: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><circle cx="5" cy="6" r="2.2"/><circle cx="19" cy="6" r="2.2"/><circle cx="12" cy="18" r="2.2"/><path d="M7 7.200l4 8.600M17 7.200l-4 8.600M7.200 6h9.600"/></svg>'
};

/* each series style has its own family of spine colours */
const FAM = [
  { c: ['#1e4b43', '#27584a', '#1b4350', '#2f5e3f', '#214e5c', '#355f52', '#183f47'], f: '#ecd590', k: ['#c9a44c'], u: [90, 3] },
  { c: ['#5b2a6e', '#1f5673', '#2c6b4f', '#74284f', '#3a3f8f', '#806318', '#255f66', '#4a3470'], f: '#f6e7b8', k: ['#e5c25a'], u: [84, 2] },
  { c: ['#3c4032', '#4b4a36', '#2e3329', '#575238', '#38402f', '#454a3c'], f: '#ebe4c6', k: ['#b79b4b'], u: [80, 5] },
  { c: ['#17191e', '#1d1f25', '#131519'], f: '#dcb85e', k: ['#3e5c8a', '#6b4a8c', '#2f7268', '#8a7436', '#51607a', '#7a4a6a', '#3f6f4a', '#445a9c'], u: [86, 2] },
  { c: ['#a9b8bf', '#8fa2ac', '#c2cccf', '#7c929e', '#b5c2c4'], f: '#1b2730', k: ['#4b6170'], u: [88, 4] },
  { c: ['#1f3a5f', '#27476e', '#1a3352', '#2d4f78', '#223f66'], f: '#eef1f6', k: ['#d9c58a'], u: [90, 2] },
  { c: ['#5a5f4c', '#4c5443', '#666a55', '#434a3d', '#56604f'], f: '#f0ead2', k: ['#cdbb78'], u: [78, 3] },
  { c: ['#16202e', '#1b2838', '#101a26', '#1f2d3d'], f: '#e8edf2', k: ['#49b8b2'], u: [84, 2] }
];
const LOOSE = { c: ['#274b6b', '#6a4c7d', '#2d6a5d', '#8c7a3a', '#3f4a5a', '#7b3f5e', '#4f6d7a', '#c5b78e', '#1f3b3a', '#5c5470', '#a3b199', '#34506e', '#d6d2c4', '#2b2d42'], u: [72, 21] };
const lum = h => { const n = parseInt(h.slice(1), 16); return (.299 * (n >> 16) + .587 * (n >> 8 & 255) + .114 * (n & 255)) / 255; };
const styleOf = b => { if (b.style !== undefined) return b.style; const s = SH[b.series]; return s && s.style >= 0 ? s.style : -1; };
const fam = b => { const s = styleOf(b); return s >= 0 ? 'f' + s % FAM.length : 'fx'; };
const HEX = /^#[0-9a-f]{6}$/;
const jacket = b => b.jacket && HEX.test(b.jacket.c) && HEX.test(b.jacket.f) && b.jacket;
function look(b) {
  if (b._l) return b._l;
  const s = styleOf(b), F = s >= 0 ? FAM[s % FAM.length] : LOOSE, n = parseFloat(b.num);
  const idx = s >= 0 && n > 0 ? Math.round(n) : b.v, j = s < 0 && jacket(b);
  let c = F.c[idx % F.c.length], f = F.f, k = F.k && F.k[idx % F.k.length];
  // a Book outside a Series wears its own cover's colours once the hub has read them
  if (j) { c = j.c; f = k = j.f; }
  else if (!f) { const light = lum(c) > .6; f = light ? '#1f2227' : '#f1ead8'; k = light ? '#3f4a5a' : ['#e0c57a', '#d8dfe0', '#e9b8c4'][b.v % 3]; }
  const pg = b.pages, w = pg ? Math.max(22, Math.min(47, 15 + pg / 33)) : 26 + b.v % 5 * 3.2;
  const h = F.u[0] - F.u[1] / 2 + (b.v * 7 % 10) / 10 * F.u[1] - (b.small || (pg && pg < 120) ? 12 : 0);
  return b._l = { c, f, k, w: Math.round(w), h: Math.round(h), d: b.v % 3 };
}
const coming = v => v === 'look' || v === 'dl';
function state(b) {
  if (b.reading) return 'read';
  if (b.fail) return 'fail';
  if (b.ask) return 'ask';
  if (b.finished) return 'fin';
  if (b.soon) return 'soon';
  if (b.e === 'have' || b.a === 'have') return 'here';
  if (b.e === 'dl' || b.a === 'dl') return 'dl';
  if (b.e === 'look' || b.a === 'look') return 'look';
  return (D.admin || D.ask) ? 'offer' : 'gap';
}
/* which half is not here, when exactly one is */
const half = b => b.finished || b.ask || b.fail || b.soon ? null : b.e === 'have' && b.a !== 'have' ? 'a' : b.a === 'have' && b.e !== 'have' ? 'e' : null;
const pinned = b => !!(b.reading || b.fail || b.ask || b.e === 'dl' || b.a === 'dl' || b.e === 'look' || b.a === 'look');
const vars = (b, extra = '') => { const l = look(b); return `--c:${l.c};--f:${l.f};--k:${l.k};--w:${l.w}px;--h:${l.h}%;${extra}`; };

/* covers: the drawn cover stands until the real one has loaded. Every cover is
   the one shape the stylesheet names in --cover; an image is fitted to it and
   never measured, so the shelves do not move when it loads. */
const COVER = (([w, h]) => w / (h || 1))(getComputedStyle(document.documentElement).getPropertyValue('--cover').split('/').map(Number)) || 2 / 3;
try { localStorage.removeItem('hoard-ar'); } catch (e) { /* the sizes an earlier release kept */ }
function coverHTML(b) {
  const l = look(b), long = Math.max(...b.title.split(/[\s-]/).map(w => w.length));
  const z = Math.min(b.title.length > 34 ? .74 : b.title.length > 22 ? .84 : 1, 7 / Math.max(1, long)).toFixed(2);
  const drawn = `<span class="fcw"><span class="fc ${fam(b)} d${l.d}" data-s="--z:${z}"><b>${esc(b.num || '')}</b><span class="ft">${esc(b.title)}</span><span class="fa">${esc(b.author || '')}</span></span></span>`;
  return drawn + (b.cover ? `<img class="art" src="${esc(b.cover)}" alt="" loading="lazy" decoding="async" data-cover="${esc(b.id)}">` : '');
}
document.addEventListener('load', e => {
  const im = e.target; if (!(im instanceof HTMLImageElement) || !im.dataset.cover) return;
  im.classList.add('ok');
}, true);
// a cover the hub could not fetch this time is asked for again, three times,
// while the drawn cover stands in
document.addEventListener('error', e => {
  const im = e.target; if (!(im instanceof HTMLImageElement) || !im.dataset.cover) return;
  const n = +(im.dataset.again || 0); if (n > 2) { im.remove(); return; }
  im.dataset.again = n + 1;
  setTimeout(() => { if (im.isConnected) im.src = im.src.split('?')[0] + '?again=' + (n + 1); }, [4, 15, 45][n] * 1000);
}, true);

function tabsHTML(b, big) {
  const order = b.lead === 'e' ? [['e', 'page', 'Read', b.read], ['a', 'ear', 'Listen', b.listen]] : [['a', 'ear', 'Listen', b.listen], ['e', 'page', 'Read', b.read]];
  let lead = true;
  return order.map(([k, ic, word, url]) => {
    if (b[k] === 'have' && url) { const on = lead; lead = false; return `<a class="tab${on ? ' on' : ''}" href="${esc(url)}" rel="noreferrer"${k === 'a' && b.play ? ` data-listen="${esc(b.play)}"` : ''}${k === 'e' && b.open ? ` data-read="${esc(b.open)}"` : ''} aria-label="${word} ${esc(b.title)}">${ICON[ic]}${big ? `<span class="w">${word}</span>` : ''}</a>`; }
    return `<span class="tab not ${b[k]}" data-s="--p:${b.dl || 0}%">${ICON[ic]}</span>`;
  }).join('');
}
const absent = b => ['look', 'fail', 'offer', 'gap', 'soon', 'dl'].includes(state(b));
/* The Reader's place: three quarters of a circle around the number. It starts lower left, arcs over the top and is
   full at lower right, so the gap at the bottom reads as the open end. pathLength makes the dash a percentage. */
const RING = 'cx="50" cy="50" r="40" pathLength="100" transform="rotate(135 50 50)"';
/* What the ring says depends on where the Reader is: a number while they are in the Book, a tick once it is
   finished and, where there is room to say so, NEW for a Book they hold and have not opened. */
const gauge = (b, fresh) => {
  const p = Math.max(0, Math.min(100, Math.round(b.reading || 0))), done = b.finished || p > 99;
  if (!done && !p && !(fresh && !absent(b))) return '';
  const ring = (cls, dash) => `<circle class="${cls}" ${RING} stroke-dasharray="${dash} 100"/>`;
  const inner = done ? ring('g-ar', 75) + '<path class="g-ok" d="M35 51l10 10 20-21"/>'
    : p ? ring('g-tr', 75) + ring('g-ar', (.75 * p).toFixed(2)) + `<text x="50" y="54">${p}<tspan dx="1">%</tspan></text>`
      : ring('g-tr', 75) + '<text class="g-new" x="50" y="53">NEW</text>';
  return `<span class="gauge${done ? ' done' : ''}" role="img" aria-label="${done ? 'Finished' : p ? p + '% through' : 'Not started'}"><svg viewBox="0 0 100 100" aria-hidden="true">${inner}</svg></span>`;
};
function face(b, big) {
  return `<div class="face bk${big ? ' big' : ''}" data-id="${esc(b.id)}" data-s="${vars(b)}--p:${b.reading || 0}%">
    <button class="cv${absent(b) ? ' ghosted' : ''}" data-open aria-label="${esc(b.title)}">${coverHTML(b)}</button>${gauge(b)}${big ? '' : `<span class="tabs">${tabsHTML(b)}</span>`}</div>`;
}
function spine(b, o = {}) {
  const s = state(b), l = look(b), f = o.fit, hf = half(b), st = o.full ? b.title : b.st || b.title;
  if (s === 'read' && !o.flat) return face(b);
  const w = f ? f.w : o.full ? Math.max(l.w, st.length > 16 ? 40 : 30) : l.w;
  const wd = f ? f.wide : (w >= 30 && st.length > (w >= 37 ? 15 : 20) && s !== 'soon');
  let x = '', extra = `--w:${w}px;`;
  if (s === 'dl') extra += `--p:${b.dl || 30}%;`;
  if (s === 'fail') x = '<i class="em">' + ICON.ember + '</i>';
  if (s === 'read') x = gauge(b);
  if (s === 'ask') { x = '<i class="slip"></i>'; extra += `--lean:${Math.round(l.h * 1.25 * .16)}px;`; }
  const text = s === 'soon' ? esc(b.soon) : esc(st), nw = o.nw ? ' nw' : '';
  const cls = `${fam(b)} d${l.d} ${s === 'read' ? 'here at' : s}${wd ? ' wide' : ''}`, fs = f ? ` data-s="font-size:${f.fs}px"` : '';
  const num = b.num ? `<i class="n">${esc(b.num)}</i>` : '';
  if (s === 'offer')
    return `<span class="sp bk${nw} ${cls}" data-id="${esc(b.id)}" data-s="${vars(b, extra)}"><button class="plus" data-get aria-label="Get ${esc(b.title)}">${ICON.plus}</button><button class="tb" data-open aria-label="${esc(b.title)}"><span class="t"${fs}>${text}</span></button></span>`;
  const main = `<button class="sp ${hf ? '' : 'bk' + nw} ${cls}"${hf ? '' : ` data-id="${esc(b.id)}"`} data-open data-s="${vars(b, extra)}" aria-label="${esc(b.title)}" title="${esc(b.title)}">${num}<span class="t"${fs}>${text}</span>${x}</button>`;
  if (!hf) return main;
  return `<span class="hw bk${nw}" data-id="${esc(b.id)}" data-s="${vars(b, `--p:${b.dl || 30}%;`)}">${main}<button class="hs ${b[hf]}" data-open tabindex="-1" aria-label="${hf === 'a' ? 'No audiobook yet' : 'No ebook yet'}">${ICON[hf === 'a' ? 'ear' : 'page']}</button></span>`;
}
/* no title is ever set smaller than 10px: a spine that cannot hold its title grows a line, then grows wider */
function fitOne(sp) {
  const t = $('.t', sp); if (!t || sp.classList.contains('soon')) return null;
  const over = () => t.scrollHeight > t.clientHeight + 1 || t.scrollWidth > t.clientWidth + 1;
  let w = sp.offsetWidth, wd = sp.classList.contains('wide'), fs = 10;
  for (let n = 0; n < 14; n++) {
    fs = Math.min(wd ? 15 : 17, Math.max(10, w * (wd ? .4 : .52)));
    t.style.fontSize = fs + 'px';
    while (fs >= 10.5 && over()) { fs -= .5; t.style.fontSize = fs + 'px'; }
    if (!over() || w >= 56) break;
    if (!wd) { wd = true; sp.classList.add('wide'); w = Math.max(w, 30); } else w += 4;
    sp.style.setProperty('--w', w + 'px');
  }
  return { fs, w, wide: wd };
}

/* ───────── which books of a shelf stand out, which are bundled ───────── */
const OPEN = new Set(); let JUST = null, pileOpen = false;
const idsOf = sh => sh.books.filter(i => B[i] && !B[i].gone);
function placeOf(ids) {
  let i = ids.indexOf(D.current); if (i >= 0) return i;
  i = ids.findIndex(id => B[id].reading); if (i >= 0) return i;
  let last = -1; ids.forEach((id, n) => { if (B[id].finished) last = n; });
  if (last >= 0 && last < ids.length - 1) return last + 1;
  i = ids.findIndex(id => pinned(B[id])); return i >= 0 ? i : 0;
}
function arrange(ids, place, tw, budget, foldW, minSide, preFold) {
  const n = ids.length, vis = new Set([place]);
  ids.forEach((id, i) => { if (pinned(B[id])) vis.add(i); });
  const total = v => { let pre = 0, post = 0, hid = false; for (let i = 0; i < n; i++) { let w = 0; if (v.has(i)) { if (i !== place || !minSide) w = tw[ids[i]]; hid = false; } else if (!hid) { hid = true; w = i < place && preFold ? preFold : foldW; } if (i < place) pre += w; else post += w; } return pre + (minSide ? Math.max(minSide, post) : post); };
  let sa = false, sb = false, k = 0;
  while (!(sa && sb)) {
    const after = k++ % 3 < 2; if (after ? sa : sb) continue;
    let i = place; if (after) { while (i < n && vis.has(i)) i++; if (i >= n) { sa = true; continue; } } else { while (i >= 0 && vis.has(i)) i--; if (i < 0) { sb = true; continue; } }
    const t0 = total(vis); vis.add(i); const t1 = total(vis); if (t1 > budget && t1 > t0) { vis.delete(i); if (after) sa = true; else sb = true; }
  }
  for (let i = 0; i < n; i++) if (!vis.has(i) && (i === 0 || vis.has(i - 1)) && (i === n - 1 || vis.has(i + 1))) { const t0 = total(vis); vis.add(i); const t1 = total(vis); if (t1 > budget && t1 > t0) vis.delete(i); }
  return vis;
}
function foldHTML(run, key, thin) {
  const nums = run.map(i => B[i].num), seq = run.length > 1 && nums.every((x, i) => /^\d+$/.test(x) && (!i || +x === +nums[i - 1] + 1));
  const k = Math.min(run.length, thin ? 3 : 8), pick = [...Array(k)].map((_, i) => B[run[Math.round(i * (run.length - 1) / Math.max(1, k - 1))]]);
  // a bare number on a bundle is always a Book's number; a count carries a plus
  const label = seq ? nums[0] + '–' + nums[nums.length - 1] : run.length === 1 && nums[0] ? nums[0] : '+' + run.length;
  return `<button class="fold${thin ? ' thin' : ''}" data-fold="${esc(key)}" aria-label="${run.length} more"><b>${esc(label)}</b><span>${pick.map(b => { const l = look(b), s = state(b); return `<i class="${s === 'fin' ? 'fin' : ['look', 'fail', 'soon', 'offer', 'gap', 'dl'].includes(s) ? 'gap' : ''}" data-s="--c:${l.c};--h:${Math.round(l.h + (b.v % 5) * 2)}%"></i>`; }).join('')}</span></button>`;
}
function seq(sh, ids, vis, place, fits, a, b, thin) {
  let h = '';
  for (let i = a; i < b; i++) {
    if (vis.has(i)) { h += spine(B[ids[i]], { fit: fits[ids[i]] }); continue; }
    let j = i; while (j + 1 < b && !vis.has(j + 1)) j++;
    const run = ids.slice(i, j + 1), key = sh.id + ':' + ids[i], before = j < place;
    if (OPEN.has(key)) {
      const inner = run.map(id => spine(B[id], { fit: fits[id], nw: key === JUST })).join('');
      const c = `<button class="fold shut" data-fold="${esc(key)}" aria-label="Fold">${ICON.pinch}</button>`;
      h += before ? inner + c : c + inner;
    } else h += foldHTML(run, key, thin);
    i = j;
  }
  return h;
}
const outer = el => { const cs = getComputedStyle(el); return el.offsetWidth + parseFloat(cs.marginLeft) + parseFloat(cs.marginRight) + 1; };
const byId = (host, id) => $$('[data-id]', host).find(e => e.dataset.id === id);
/* stand every book up once to learn its width, then keep what the shelf has room for */
function measure(host, ids, squeeze) {
  const was = C.classList.contains('squeeze'), fits = {}, tw = {};
  C.classList.add('nt'); if (squeeze) C.classList.add('squeeze');
  const els = ids.map(id => byId(host, id));
  els.forEach((el, i) => { if (!el) return; const sp = el.matches('.sp') ? el : $('.sp', el); if (sp) fits[ids[i]] = fitOne(sp); });
  if (squeeze) C.classList.toggle('squeeze', false);
  els.forEach((el, i) => { if (el) tw[ids[i]] = outer(el); });
  C.classList.toggle('squeeze', was); void C.offsetWidth; C.classList.remove('nt');
  return { fits, tw };
}
const endHTML = sh => `<div class="end">${sh.name ? `<span>${esc(sh.name)}</span>` : ''}</div>`;
function fillBay(sh) {
  const bay = document.getElementById('b-' + sh.id); if (!bay) return;
  drew();
  const run = $('.run', bay), tall = bay.classList.contains('tall'), ids = idsOf(sh), place = placeOf(ids), fw = wide() ? 43 : 39;
  const end = endHTML(sh), padR = parseFloat(getComputedStyle(run).paddingRight);
  if (!tall) {
    put(run, end + ids.map(i => spine(B[i])).join(''));
    const m = measure(run, ids, wide());
    const vis = arrange(ids, place, m.tw, run.clientWidth - padR - outer($('.end', run)) - 2, fw, 0);
    put(run, end + seq(sh, ids, vis, place, m.fits, 0, ids.length));
    return;
  }
  const cur = B[ids[place]];
  const now = `<div class="now"><h1${cur.title.length > 22 ? ' class="long"' : ''}>${esc(cur.title)}</h1><p>${esc(cur.author || '')}</p><div class="tabs">${tabsHTML(cur, true)}</div></div>`;
  const others = ids.filter((_, i) => i !== place);
  put(run, end + `<div class="rest pre"></div>` + face(cur, true) + `<div class="side">${now}<div class="rest post">${others.map(i => spine(B[i])).join('')}</div></div>`);
  const m = measure($('.post', run), others, wide());
  const side = $('.side', run), minSide = parseFloat(getComputedStyle(side).minWidth) || 0;
  // on a phone the cover takes all the width the tabs and one fold can spare
  const thin = wide() ? 0 : 16, room = run.clientWidth - padR - outer($('.end', run)) - parseFloat(getComputedStyle($('.post', run)).marginLeft);
  if (thin) $('.face', run).style.width = Math.floor(Math.min(innerWidth * .64, 356 * COVER, room - minSide - (place > 0 ? thin : 0) - 6)) + 'px';
  const budget = room - outer($('.face', run));
  // Listen and Read keep to the part of the shelf that is on screen, however
  // far the Books beside them run on
  $('.now', run).style.maxWidth = Math.max(minSide, Math.floor(budget - (place > 0 ? thin : 0))) + 'px';
  const vis = arrange(ids, place, m.tw, budget, fw, minSide, thin);
  put($('.pre', run), seq(sh, ids, vis, place, m.fits, 0, place, !!thin));
  put($('.post', run), seq(sh, ids, vis, place, m.fits, place + 1, ids.length));
}

/* ───────── the pile: what he has finished, newest on top ───────── */
const PILE_STEP = 60; let pileShown = PILE_STEP;
function pileHTML() {
  const first = wide() ? 5 : 2, all = D.pile, n = pileOpen ? Math.min(pileShown, all.length) : Math.min(first, all.length), rest = all.length - n;
  const flat = (p, k) => { const l = look(p); return `<button class="flat bk ${fam(p)}${pileOpen && k >= first && JUST === 'pile' ? ' nw' : ''}" data-id="${esc(p.id)}" data-pilebook data-s="--c:${l.c};--f:${l.f};--k:${l.k};--w:${196 + p.v % 4 * 12}px;--x:${(k % 2 ? -1 : 1) * (6 + p.v % 9)}px"><span class="t">${esc(p.title)}</span></button>`; };
  let h = all.slice(0, n).map(flat).join('');
  const more = D.pileTotal - n;
  if (!pileOpen && more > 0) h += `<button id="older" data-pile aria-label="${more} more finished">${all.slice(n, n + 3).map((p, k) => { const l = look(p); return `<i data-s="--c:${l.c};--w:${200 - k * 14 + p.v % 3 * 8}px;--x:${(k % 2 ? 1 : -1) * (3 + p.v % 6)}px"></i>`; }).join('')}<b>${more}</b></button>`;
  else if (pileOpen && rest > 0) h += `<i id="deeper"></i>`;
  if (all.length) h += '<span class="cap">Read</span>';
  if (pileOpen && all.length > first) h = `<button id="older" class="shut" data-pile aria-label="Fold">${ICON.up}</button>` + h;
  return h;
}
function drawPile() { const p = $('#pile'); if (p) put(p, pileHTML()); }

/* ───────── build the case ───────── */
let query = '', found = null, finding = 0;
// Series looks for a whole Series; Book for single Books, as some belong to
// none. Each visit starts on Series, so a later search never looks broken.
let mode = 'series';
const modeHTML = () => `<span class="mode" role="group" aria-label="Look for">${['series', 'book'].map(m => `<button type="button" data-mode="${m}" aria-pressed="${m === mode}">${m === 'book' ? 'Book' : 'Series'}</button>`).join('')}</span>`;
const onCase = () => D.shelves.filter(s => idsOf(s).length);
/* The sheets beside the case (Notices, Share, the reader) draw from the same read model. It is
   window.hoardCase, and hoard:case says once, after a burst of drawing, that the case, a bay or
   the found row was drawn again. */
let drewSoon = false;
function drew() {
  window.hoardCase = D;
  if (drewSoon) return;
  drewSoon = true;
  queueMicrotask(() => { drewSoon = false; document.dispatchEvent(new CustomEvent('hoard:case', { detail: D })); });
}
function render() {
  SH = Object.fromEntries(D.shelves.map(s => [s.id, s])); if (found && found.shelf) SH[found.shelf.id] = SH[found.shelf.id] || found.shelf;
  const keep = {}; $$('.bay>.run').forEach(r => keep[r.parentNode.id] = r.scrollLeft);
  const had = document.activeElement && document.activeElement.id === 'q', at = had ? [document.activeElement.selectionStart, document.activeElement.selectionEnd] : null;
  const fails = Object.values(B).some(b => b.fail && !b.gone && !b.visiting);
  const live = onCase(), cur = live.find(s => s.books.includes(D.current)), top = cur || live[0], others = live.filter(s => s !== top);
  const dragon = C.dataset.dragon;
  const lair = `<section id="lair" class="${pileOpen ? 'open' : ''}"><div id="perch"><img id="dragon" src="${esc(dragon)}" alt="The dragon on his hoard" draggable="false"><button id="ember" aria-label="Something needs you"${fails ? '' : ' hidden'}>${ICON.ember}</button></div><div id="pile"></div></section>`;
  const find = `<section class="bay" id="find"><div class="run"><label>${ICON.find}<i></i><input id="q" type="search" autocomplete="off" autocapitalize="off" autocorrect="off" spellcheck="false" enterkeyhint="search" aria-label="${mode === 'book' ? 'Find a single book' : 'Find a book or a series'}">${D.find ? modeHTML() : ''}<button id="x" type="button" aria-label="Clear" hidden>${ICON.x}</button><b class="seekbar" aria-hidden="true"></b></label><div class="vrow"></div></div></section>`;
  const bay = (s, cls) => `<section class="bay ${cls}" id="b-${esc(s.id)}"><div class="run"></div></section>`;
  const down = D.down && D.down.length ? `<button id="pulse" aria-label="${esc(D.down.join(', '))}"></button>` : '';
  C.classList.add('nt');
  C.innerHTML = lair + (top ? bay(top, 'tall g-tall') : '<section class="bay g-tall"></section>') + find + others.map((s, i) => bay(s, 'g' + (i + 1))).join('') + down;
  paint(C);
  grid(others.length);
  drawPile();
  const q = $('#q'); q.value = query; if (had) { q.focus({ preventScroll: true }); try { q.setSelectionRange(at[0], at[1]); } catch (e) { /* not selectable */ } }
  live.forEach(fillBay);
  results();
  $$('.bay>.run').forEach(r => { if (r.parentNode.id in keep) r.scrollLeft = keep[r.parentNode.id]; });
  void C.offsetWidth; C.classList.remove('nt'); JUST = null;
  drew();
}
/* desktop: two bays beside the lair, then rows of three, then the empty shelf */
function grid(n) {
  const bays = $$('.bay', C).filter(b => /^g\d/.test([...b.classList].find(c => /^g\d+$/.test(c)) || ''));
  bays.forEach(b => b.style.gridArea = ''); C.style.gridTemplateRows = ''; C.style.height = '';
  document.body.classList.toggle('grow', false);
  if (!wide()) return;
  const extra = Math.max(0, n - 2), rows = 2 + Math.ceil(extra / 3);
  bays.forEach(b => {
    const i = +[...b.classList].find(c => /^g\d+$/.test(c)).slice(1) - 1;
    if (i < 2) { b.style.gridArea = `${i + 1}/34/${i + 2}/49`; b.classList.add('cl'); return; }
    const r = Math.floor((i - 2) / 3), k = (i - 2) % 3, inRow = Math.min(3, extra - r * 3);
    const cuts = inRow === 3 ? [1, 17, 32, 49] : inRow === 2 ? [1, 25, 49] : [1, 49];
    b.style.gridArea = `${r + 3}/${cuts[k]}/${r + 4}/${cuts[k + 1]}`; b.classList.toggle('cl', k > 0);
  });
  // a tall wall scrolls; the empty shelf then stays under the first two rows
  const grow = rows > 3, findRow = grow ? 4 : rows + 1;
  if (grow) bays.forEach(b => { const a = b.style.gridRowStart; if (+a >= 4) { b.style.gridRowStart = +a + 1; b.style.gridRowEnd = +a + 2; } });
  $('#find').style.gridArea = `${findRow}/1/${findRow + 1}/49`;
  const row = 'calc((min(100vh - 44px,900px) - 94px)/3)';
  C.style.gridTemplateRows = [...Array(rows + 1)].map((_, i) => i + 1 === findRow ? 'var(--find)' : grow ? row : 'minmax(0,1fr)').join(' ');
  document.body.classList.toggle('grow', grow);
}

/* ───────── the empty shelf: type, and a shelf comes to visit ───────── */
const norm = s => String(s || '').toLowerCase().replace(/[’']/g, '').replace(/[^a-z0-9]+/g, ' ').trim();
let lit = null;
function results() {
  const box = $('#find'); if (!box) return;
  drew();
  const row = $('.vrow', box), q = norm(query);
  box.classList.toggle('typed', !!query); $('#x').hidden = !query; box.classList.toggle('busy', finding > 0);
  box.setAttribute('aria-busy', finding > 0 ? 'true' : 'false');
  // the bar moves only on real stages: asked, a Series loading, answered
  const bar = $('.seekbar', box);
  if (bar) bar.style.setProperty('--p', finding > 1 ? '.72' : finding ? '.34' : found && found.q === q ? '1' : '0');
  let sh = null, hits = [], here = null;
  if (q.length > 2 && mode === 'series') here = D.shelves.find(s => s.name && norm(s.name).includes(q) && idsOf(s).length);
  if (found && found.q === q) {
    if (found.shelf && D.shelves.some(s => s.id === found.shelf.id && idsOf(s).length)) here = here || SH[found.shelf.id];
    else sh = found.shelf;
  }
  if (!sh && q.length > 1) {
    const name = b => (SH[b.series] || {}).name || '';
    hits = Object.values(B).filter(b => !b.gone && !b.visiting && !b.soon && norm(b.title + ' ' + (b.author || '') + ' ' + name(b)).includes(q));
    if (found && found.q === q) found.books.forEach(b => { if (!hits.some(x => x.id === b.id)) hits.push(b); });
    hits.sort((a, b) => (norm(b.title).startsWith(q) ? 1 : 0) - (norm(a.title).startsWith(q) ? 1 : 0)).splice(14);
  }
  // a series already on the case answers by lighting its own shelf
  const bay = here && !sh ? document.getElementById('b-' + here.id) : null;
  if (lit && lit !== bay) lit.classList.remove('lit');
  if (bay && lit !== bay) { bay.classList.add('lit'); if (!wide() || document.body.classList.contains('grow')) bay.scrollIntoView({ block: wide() ? 'nearest' : 'center', behavior: 'smooth' }); }
  lit = bay;
  if (bay && hits.every(b => (SH[b.series] || {}).id === here.id)) hits = [];
  const none = !sh && !hits.length && !bay && q.length > 2 && found && found.q === q && !finding;
  const has = !!sh || hits.length > 0 || none, was = box.classList.contains('has');
  box.classList.toggle('has', has); box.classList.toggle('none', none);
  if (wide() && has !== was) C.classList.toggle('squeeze', has);
  if (sh) {
    const ids = sh.books.filter(i => B[i]), canAll = (D.admin || D.ask) && ids.some(i => state(B[i]) === 'offer');
    const all = canAll ? `<button class="getall" data-getall="${esc(sh.id)}" aria-label="Get every missing book of ${esc(sh.name)}">${ICON.plus}</button>` : '';
    C.classList.add('nt');
    put(row, endHTML(sh) + ids.map(i => spine(B[i], { flat: true })).join('') + all);
    const m = measure(row, ids, false);
    const budget = row.clientWidth - parseFloat(getComputedStyle(row).paddingRight) - outer($('.end', row)) - (canAll ? outer($('.getall', row)) : 0) - 2;
    const vis = arrange(ids, placeOf(ids), m.tw, budget, wide() ? 43 : 40, 0);
    put(row, endHTML(sh) + seqFlat(sh, ids, vis, m.fits) + all);
    void C.offsetWidth; C.classList.remove('nt');
  } else if (none) {
    put(row, '<i class="slot"></i><i class="slot"></i><i class="slot"></i>');
  } else {
    C.classList.add('nt'); void row.offsetHeight;
    put(row, hits.map(b => { const l = look(b); return spine(Object.assign({}, b, { _l: Object.assign({}, l, { h: Math.min(l.h + 6, 92) }) }), { full: true, flat: true }); }).join(''));
    $$('.sp', row).forEach(fitOne);
    void C.offsetWidth; C.classList.remove('nt');
  }
}
/* a visiting shelf shows every book as a spine: nobody is in the middle of it here */
function seqFlat(sh, ids, vis, fits) {
  let h = '';
  for (let i = 0; i < ids.length; i++) {
    if (vis.has(i)) { h += spine(B[ids[i]], { fit: fits[ids[i]], flat: true }); continue; }
    let j = i; while (j + 1 < ids.length && !vis.has(j + 1)) j++;
    const run = ids.slice(i, j + 1), key = sh.id + ':' + ids[i];
    if (OPEN.has(key)) h += `<button class="fold shut" data-fold="${esc(key)}" aria-label="Fold">${ICON.pinch}</button>` + run.map(id => spine(B[id], { fit: fits[id], nw: key === JUST, flat: true })).join('');
    else h += foldHTML(run, key);
    i = j;
  }
  return h;
}
let seekTimer = 0, seekN = 0;
function seek(tries = 0, stage = 1) {
  const q = norm(query), n = ++seekN;
  clearTimeout(seekTimer);
  if (q.length < 3) { found = null; finding = 0; return results(); }
  if (!D.find) { found = { q, shelf: null, books: [] }; finding = 0; return results(); }
  if (found && found.q === q && !found.loading) return results();
  finding = stage; results();
  seekTimer = setTimeout(async () => {
    let r = null;
    try { const res = await fetch('/api/find?q=' + encodeURIComponent(query.trim()) + (mode === 'book' ? '&book=1' : ''), { headers: { Accept: 'application/json' } }); if (res.ok) r = await res.json(); else if (res.status === 404) r = {}; } catch (e) { /* offline */ }
    if (n !== seekN) return;
    if (r && r.loading && tries < 10) { finding = 2; results(); return seek.again = setTimeout(() => { if (n === seekN) { found = null; seek(tries + 1, 2); } }, 1500); }
    // no answer is not "nothing found": keep looking while the site is away
    if (!r && tries < 40) return seek.again = setTimeout(() => { if (n === seekN) { found = null; seek(tries + 1, stage); } }, 3000);
    finding = 0;
    if (!r) { found = null; return results(); }
    found = { q, shelf: null, books: [] };
    if (r) {
      Object.entries(r.books || {}).forEach(([id, b]) => { if (!B[id]) { b.visiting = true; B[id] = b; } });
      if (r.shelf) { found.shelf = r.shelf; SH[r.shelf.id] = SH[r.shelf.id] || r.shelf; }
      found.books = (r.hits || []).map(id => B[id]).filter(Boolean);
    }
    results();
  }, tries ? 0 : 380);
}
document.addEventListener('click', e => {
  const pick = e.target.closest && e.target.closest('[data-mode]');
  if (!pick || pick.dataset.mode === mode) return;
  e.preventDefault();
  mode = pick.dataset.mode;
  $$('[data-mode]').forEach(b => b.setAttribute('aria-pressed', String(b.dataset.mode === mode)));
  $('#q').setAttribute('aria-label', mode === 'book' ? 'Find a single book' : 'Find a book or a series');
  found = null; seek(); $('#q').focus();
});
document.addEventListener('input', e => { if (e.target.id === 'q') { query = e.target.value; if (found && found.q !== norm(query)) found = null; seek(); } });
document.addEventListener('focusin', e => { if (e.target.id === 'q' && !wide()) setTimeout(() => $('#find').scrollIntoView({ block: 'start', behavior: 'smooth' }), 60); });
document.addEventListener('keydown', e => {
  if (e.key === 'Escape') { if (openId !== null) putBack(); else if (query) { query = ''; found = null; $('#q').value = ''; seek(); } return; }
  // on a keyboard, typing anywhere writes on the empty shelf
  if (openId === null && wide() && e.key.length === 1 && /\S/.test(e.key) && !e.ctrlKey && !e.metaKey && !e.altKey && !/^(INPUT|TEXTAREA|SELECT)$/.test((document.activeElement || {}).tagName || '')) $('#q').focus();
});

/* ───────── pulling a book off the shelf ───────── */
let openId = null, openEl = null;
function mark(b, kind) {
  const st = b[kind], ic = ICON[kind === 'a' ? 'ear' : 'page'], word = kind === 'a' ? 'Listen' : 'Read', url = kind === 'a' ? b.listen : b.read;
  if (st === 'have' && url) { const lead = b.lead ? b.lead === kind : (kind === 'a' || b.a !== 'have'); return `<a class="btn ${lead ? (b.reading ? 'gold' : '') : 'line'}" href="${esc(url)}" rel="noreferrer"${kind === 'a' && b.play ? ` data-listen="${esc(b.play)}"` : ''}${kind === 'e' && b.open ? ` data-read="${esc(b.open)}"` : ''}>${ic}${word}</a>`; }
  if (st === 'have') return `<span class="mk here" aria-label="${word}: here">${ic}</span>`;
  if (st === 'dl') return `<span class="mk dl" data-s="--p:${b.dl || 30}%" aria-label="${word}: on its way">${ic}</span>`;
  if (st === 'look') return `<span class="mk" aria-label="${word}: being looked for">${ic}</span>`;
  if ((D.admin || D.ask) && !b.soon && b.id[0] !== 'c') return `<button class="mk no get" data-act="get" aria-label="Get ${kind === 'a' ? 'the audiobook' : 'the ebook'}">${ic}<i>${ICON.plus}</i></button>`;
  return `<span class="mk no" aria-label="${word}: not here">${ic}</span>`;
}
function panel(b) {
  const s = state(b), l = look(b), sh = D.shelves.concat(found && found.shelf ? [found.shelf] : []).find(x => x.name && x.books.includes(b.id));
  let where = '';
  if (sh) where = `<p>${esc(sh.name)}${b.num && b.of ? `, ${esc(b.num)} of ${b.of}` : ''}${D.share && /^\d+$/.test(sh.id) ? ` <button class="quiet" data-share-series="${esc(sh.id)}">Share</button>` : ''}</p>`;
  if (b.soon) where += `<p>${esc(b.soon)}</p>`;
  const row = sh ? sh.books.filter(i => B[i] && !B[i].gone) : [];
  const ticks = row.length > 1 && row.length <= 60 ? `<div class="ticks${row.length > 20 ? ' many' : ''}" data-s="--tc:${l.c}">${row.map(i => { const xs = state(B[i]); return `<i class="${i === b.id ? 'me ' : ''}${xs === 'fin' ? 'fin' : ['look', 'fail', 'soon', 'dl', 'offer', 'gap'].includes(xs) ? 'gap' : ''}"></i>`; }).join('')}</div>` : '';
  let say = '', acts = mark(b, 'a') + mark(b, 'e');
  if (s === 'fail') { say = `<p class="say">${ICON.ember}${esc(b.fail)}</p>`; acts = `<button class="btn" data-act="retry">Try again</button><button class="btn line" data-act="drop">I’ll find it myself</button>`; }
  if (s === 'ask') { say = `<p class="say">${esc(b.ask.say)}</p>`; acts = `<button class="btn" data-act="yes">Yes</button><button class="btn line" data-act="no">No</button>`; }
  if (s === 'offer') acts = `<button class="btn gold" data-act="get">Get it</button>`;
  const ghost = ['look', 'fail', 'offer', 'gap', 'soon', 'dl'].includes(s);
  const link = sh && sh.connected ? `<a class="quiet" href="${esc(sh.connected)}">${ICON.web}Connected series</a>` : '';
  return `<div class="p-top"><div class="p-cv${ghost ? ' ghosted' : ''}${s === 'fail' ? ' failed' : ''}">${coverHTML(b)}${gauge(b, true)}</div>
    <div class="p-id"><h2>${esc(b.title)}</h2><p>${esc(b.author || '')}</p>${where}</div></div>${ticks}${say}<div class="acts">${acts}</div>${D.share ? `<button class="quiet" data-share="${esc(b.id)}">Share</button>` : ''}${link}`;
}
function pull(id, el) {
  const b = B[id] || D.pile.find(p => p.id === id); if (!b) return;
  if (!b.e) Object.assign(b, { e: 'no', a: 'no', finished: true, st: b.title });
  const p = $('#pull'), l = look(b);
  if (openEl) openEl.classList.remove('out');
  openId = id; openEl = el;
  p.style.cssText = `--c:${l.c};--f:${l.f};--k:${l.k}`;
  put(p, panel(b));
  // before the panel is measured, so a sheet may still change its words
  document.dispatchEvent(new CustomEvent('hoard:pull', { detail: { id, book: b } }));
  const r = el.getBoundingClientRect(), W = p.offsetWidth, H = p.offsetHeight, vw = innerWidth, vh = innerHeight;
  const cx = r.left + r.width / 2, cy = r.top + r.height / 2;
  const x = wide() ? Math.max(12, Math.min(vw - W - 12, cx - W / 2)) : (vw - W) / 2, y = Math.max(56, Math.min(vh - H - 14, cy - H / 2 + 10));
  p.style.left = x + 'px'; p.style.top = y + 'px'; p.style.transformOrigin = `${cx - x}px ${cy - y}px`;
  p.getBoundingClientRect();
  p.classList.add('on'); p.setAttribute('aria-hidden', 'false'); $('#veil').classList.add('on');
  el.classList.add('out');
  const f = $('a,button', p); if (f && hover()) f.focus({ preventScroll: true });
}
function putBack() {
  if (openId === null) return;
  $('#pull').classList.remove('on'); $('#pull').setAttribute('aria-hidden', 'true'); $('#veil').classList.remove('on');
  if (openEl) { openEl.classList.remove('out'); if (openEl.isConnected && hover()) { const f = openEl.matches('button') ? openEl : $('button', openEl); if (f) f.focus({ preventScroll: true }); } }
  openId = openEl = null;
}

/* ───────── the few things he can ask of it ───────── */
async function post(path, fields) {
  const body = new URLSearchParams(Object.assign({ csrf: CSRF }, fields));
  post.said = '';
  try {
    const r = await fetch(path, { method: 'POST', body, headers: { Accept: 'application/json' }, redirect: 'manual' });
    // a Reader at a limit on asking is told so in the hub's own words
    if (r.status === 429) { try { const m = (await r.json()).message; if (typeof m === 'string') post.said = m; } catch (e) { /* no words came with it */ } }
    return r.ok || r.type === 'opaqueredirect';
  } catch (e) { return false; }
}
function say(text) {
  let t = $('#word'); if (!t) { t = document.createElement('p'); t.id = 'word'; t.setAttribute('role', 'status'); document.body.appendChild(t); }
  t.textContent = text; t.classList.add('on'); clearTimeout(say.t); say.t = setTimeout(() => t.classList.remove('on'), 4200);
}
async function act(kind, id) {
  const b = B[id]; if (!b) return;
  const before = { e: b.e, a: b.a, fail: b.fail, ask: b.ask, gone: b.gone }, undo = () => { Object.assign(b, before); render(); };
  let ok = false;
  if (kind === 'get') {
    if (b.e === 'no') b.e = 'look'; if (b.a === 'no') b.a = 'look';
    putBack(); render();
    ok = await post(D.admin ? '/case/get' : '/case/ask', { book: id, series: b.series || '' });
    if (!ok) { undo(); say(post.said || 'Couldn’t ask for ' + b.title + '.'); }
  } else if (kind === 'retry') {
    delete b.fail; putBack(); render();
    ok = await post('/case/retry', { book: id });
    if (!ok) { undo(); say('Couldn’t try ' + b.title + ' again.'); }
  } else if (kind === 'drop') {
    delete b.fail; b.gone = !(b.e === 'have' || b.a === 'have' || (SH[b.series] && SH[b.series].name)); if (!b.gone) { if (b.e !== 'have') b.e = 'no'; if (b.a !== 'have') b.a = 'no'; }
    putBack(); render();
    ok = await post('/case/drop', { book: id });
    if (!ok) { undo(); say('Couldn’t let go of ' + b.title + '.'); }
  } else if (kind === 'yes' || kind === 'no') {
    const url = b.ask.url; delete b.ask; putBack(); render();
    ok = await post(url, { action: kind === 'yes' ? 'match-yes' : 'match-no' });
    if (!ok) undo();
  }
  if (ok) setTimeout(refresh, 1200);
}
async function getAll(seriesId) {
  const sh = SH[seriesId]; if (!sh) return;
  const ids = sh.books.filter(i => B[i] && state(B[i]) === 'offer');
  ids.forEach(i => { B[i].e = B[i].a = 'look'; });
  results();
  if (!await post(D.admin ? '/case/get-series' : '/case/ask-series', { series: seriesId })) { ids.forEach(i => { B[i].e = B[i].a = 'no'; }); results(); say(post.said || 'Couldn’t ask for ' + sh.name + '.'); return; }
  setTimeout(refresh, 2500);
}
function toggleFold(key) {
  const shId = key.split(':')[0], sh = SH[shId], opening = !OPEN.has(key);
  if (!sh) return;
  if (opening) { OPEN.add(key); JUST = key; } else OPEN.delete(key);
  if (found && found.shelf === sh && !document.getElementById('b-' + shId)) { results(); JUST = null; const row = $('.vrow'), el = $('.nw', row); if (el) row.scrollTo({ left: Math.max(0, el.offsetLeft - row.clientWidth * .3), behavior: 'smooth' }); return; }
  const run = $('.run', document.getElementById('b-' + shId)), pid = idsOf(sh)[placeOf(idsOf(sh))];
  const at = () => { const e = byId(run, pid); return e ? e.getBoundingClientRect().left : 0; };
  const x0 = at(); fillBay(sh); JUST = null;
  run.scrollLeft += at() - x0;
  if (!opening) { if (!$('.fold.shut', run)) run.scrollTo({ left: 0, behavior: 'smooth' }); return; }
  const nw = $$('.nw', run); if (!nw.length || run.scrollWidth <= run.clientWidth + 1) return;
  const before = nw[nw.length - 1].getBoundingClientRect().left < at();
  const r0 = run.getBoundingClientRect().left;
  const target = before ? run.scrollLeft + (nw[nw.length - 1].getBoundingClientRect().right - r0) - run.clientWidth * .62
    : run.scrollLeft + (nw[0].getBoundingClientRect().left - r0) - run.clientWidth * .3;
  run.scrollTo({ left: Math.max(0, target), behavior: 'smooth' });
}
document.addEventListener('click', e => {
  const t = e.target;
  const go = t.closest('a.tab'); if (go) { go.classList.add('go'); return; }
  const a = t.closest('[data-act]'); if (a) return act(a.dataset.act, openId);
  const g = t.closest('[data-get]'); if (g) return act('get', g.closest('.bk').dataset.id);
  const ga = t.closest('[data-getall]'); if (ga) return getAll(ga.dataset.getall);
  const fo = t.closest('[data-fold]'); if (fo) return toggleFold(fo.dataset.fold);
  if (t.closest('[data-pile]')) { pileOpen = !pileOpen; pileShown = PILE_STEP; JUST = 'pile'; $('#lair').classList.toggle('open', pileOpen); drawPile(); JUST = null; if (!pileOpen && !wide()) scrollTo({ top: 0, behavior: 'smooth' }); return; }
  if (t.closest('#x')) { query = ''; found = null; $('#q').value = ''; seek(); if (wide()) $('#q').focus(); return; }
  if (t.closest('#pulse')) return say(D.down.length === 1 ? D.down[0] + ' isn’t answering.' : D.down.slice(0, -1).join(', ') + ' and ' + D.down[D.down.length - 1] + ' aren’t answering.');
  if (t.closest('#ember')) {
    const el = $('.bay>.run .sp.fail'); if (!el) return;
    const run = el.closest('.run'); run.scrollLeft = Math.max(0, el.offsetLeft - run.clientWidth / 2);
    el.closest('.bay').scrollIntoView({ block: 'center' });
    const host = el.closest('.bk');
    return setTimeout(() => pull(host.dataset.id, host), 30);
  }
  const o = t.closest('[data-open],[data-pilebook]');
  if (o) { const el = o.closest('.bk'); return pull(el.dataset.id, el); }
  if (t.id === 'veil') putBack();
});
/* the open pile grows as he digs */
document.addEventListener('scroll', e => {
  const p = e.target; if (!p || p.id !== 'pile' || !pileOpen) return;
  if (pileShown < D.pile.length && p.scrollTop + p.clientHeight > p.scrollHeight - 160) { pileShown += PILE_STEP; const y = p.scrollTop; drawPile(); p.scrollTop = y; }
}, true);
document.addEventListener('wheel', e => { const r = e.target.closest && e.target.closest('.run,.vrow'); if (r && wide() && r.scrollWidth > r.clientWidth + 2 && Math.abs(e.deltaY) > Math.abs(e.deltaX)) { r.scrollLeft += e.deltaY; e.preventDefault(); } }, { passive: false });

/* keep the case true without asking him to reload */
let raw = C.dataset.case;
async function refresh() {
  if (document.hidden || openId !== null) return;
  try {
    const r = await fetch('/api/case', { headers: { Accept: 'application/json' } }); if (!r.ok) return;
    const text = await r.text(); if (text === raw) return;
    const next = JSON.parse(text); raw = text;
    Object.values(B).forEach(b => { if (b.visiting && !next.books[b.id]) next.books[b.id] = b; });
    D = next; B = D.books; render();
  } catch (e) { /* try again next time */ }
}
setInterval(refresh, 60000);
document.addEventListener('visibilitychange', () => { if (!document.hidden) refresh(); });

let rw = innerWidth, rh = innerHeight;
addEventListener('resize', () => { if (innerWidth === rw && Math.abs(innerHeight - rh) < 140 && !wide()) return; rw = innerWidth; rh = innerHeight; putBack(); render(); });
render();
if (document.fonts && document.fonts.ready) document.fonts.ready.then(render);
})();
