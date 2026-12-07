// Book Hoard: the Readers page, for an Admin. Hand-written, no build step.
//
// Three plain lists drawn from /api/readers: Join requests with Approve and
// Decline, each Reader being set up with every step of Approve in words and
// Try again, and the Readers with what is Shared with each. The page asks
// again every five seconds while a step is waiting, and never otherwise.
(() => {
  'use strict';
  const main = document.getElementById('readers');
  if (!main) return;
  const notice = document.getElementById('notice');
  const lists = { requests: document.getElementById('requests'), approving: document.getElementById('approving'), ready: document.getElementById('ready') };
  const setting = document.getElementById('setting');
  let csrf = main.dataset.csrf || '';
  let view = null;          // the last answer of /api/readers
  let drawn = '';           // what the lists were last drawn from
  let timer = 0;
  const picked = {};        // an Admin's ticks on a Join request, kept across a redraw
  const said = {};          // what went wrong with the last action on a row
  const shared = {};        // what is Shared with each Reader and what could be, from /api/share
  const again = {};         // a second look at a Reader's shares while the hub is at work on one
  let sharing = true;       // false once the hub says Sharing is off

  const esc = s => String(s == null ? '' : s).replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const day = ms => new Date(ms).toLocaleDateString(undefined, { day: 'numeric', month: 'long' });

  // what the hub's refusals mean, in words
  const words = {
    not_asked: 'This Join request was answered already.',
    already_ready: 'This person is a Reader already.',
    already_approved: 'This Join request was Approved already.',
    not_found: 'The hub no longer knows this.',
    service: 'A Service did not answer. Nothing was changed.',
    busy: 'The hub is busy. Nothing was changed.',
    folder_shared: 'Another Book lies in the same folder, so it cannot be Shared alone.',
    has_library: 'This Reader has the whole library already.',
    no_copy: 'There is no copy to share.',
    not_ready: 'This Reader is not set up yet.',
    signed_out: 'Your sign-in has lapsed. Open this page again.',
  };
  const stateWords = { waiting: 'waiting', done: 'done', failed: 'failed', choice: 'waiting for you' };

  async function post(path, fields, again) {
    const body = new URLSearchParams(fields);
    body.set('csrf', csrf);
    let response;
    try {
      response = await fetch(path, { method: 'POST', body, headers: { Accept: 'application/json' }, credentials: 'same-origin', redirect: 'manual' });
    } catch (e) {
      return 'service';
    }
    if (response.ok) return '';
    if (response.type === 'opaqueredirect' || response.status === 401) return 'signed_out';
    if (response.status === 403 && !again) {
      // the token may be an older hub's: ask for today's and send once more
      if (await load()) return post(path, fields, true);
      return 'signed_out';
    }
    try { return (await response.json()).error || 'busy'; } catch (e) { return 'busy'; }
  }

  async function load() {
    let response;
    try {
      response = await fetch('/api/readers', { headers: { Accept: 'application/json' }, credentials: 'same-origin', redirect: 'manual' });
    } catch (e) {
      say('The hub did not answer.');
      return false;
    }
    if (!response.ok) {
      say(response.type === 'opaqueredirect' || response.status === 401 ? words.signed_out : 'The hub did not answer.');
      return false;
    }
    try { view = await response.json(); } catch (e) { say('The hub did not answer.'); return false; }
    csrf = view.csrf || csrf;
    say(view.sign_on === 'failed' ? 'The sign-on did not answer. Join requests may be missing.' : '');
    draw();
    for (const r of view.readers) if (r.state === 'ready' && sharing && !(r.reader in shared)) loadShared(r.reader);
    plan();
    return true;
  }

  async function loadShared(reader) {
    shared[reader] = null;
    let response;
    try {
      response = await fetch('/api/share?reader=' + encodeURIComponent(reader), { headers: { Accept: 'application/json' }, credentials: 'same-origin', redirect: 'manual' });
    } catch (e) { return; }
    if (response.status === 404 || response.status === 503) { sharing = false; draw(true); return; }
    if (!response.ok) return;
    let got;
    try { got = await response.json(); } catch (e) { return; }
    shared[reader] = { shares: got.shares || [], libraries: got.libraries || [] };
    draw(true);
    // the hub is still at work on a share: look again in a while
    clearTimeout(again[reader]);
    if (shared[reader].shares.some(s => s.state === 'pending') && !document.hidden) again[reader] = setTimeout(() => loadShared(reader), 3000);
  }

  function say(text) {
    notice.textContent = text;
    notice.hidden = !text;
  }

  // the first step that is not done says whether anything is still running
  const running = r => { const s = r.steps.find(s => s.state !== 'done'); return r.state === 'approving' && !!s && s.state === 'waiting'; };

  function plan() {
    clearTimeout(timer);
    if (view && view.readers.some(running) && !document.hidden) timer = setTimeout(load, 5000);
  }

  function stepLine(r, s) {
    let how = stateWords[s.state] || s.state;
    if (s.state === 'done' && s.detail === 'skipped') how = 'not wanted';
    let act = '';
    if (s.state === 'failed') act = `<button class="btn line" data-do="retry" data-step="${esc(s.step)}">Try again</button>`;
    if (s.state === 'choice') {
      const link = s.step === 'grimmory_user' ? 'link_grimmory' : 'link_abs';
      act = `<button class="btn line" data-do="link" data-link="${link}">Link this user</button>`;
    }
    return `<li class="${esc(s.state)}"><p><b>${esc(s.say)}:</b> ${esc(how)}${s.why ? '. ' + esc(s.why) : ''}</p>${act}</li>`;
  }

  const who = r => `<div class="who"><h3>${esc(r.name || r.reader)}</h3><p>${esc(r.reader)}${r.email ? ' · ' + esc(r.email) : ''}</p>`;
  const trouble = key => said[key] ? `<p class="said" role="alert">${esc(said[key])}</p>` : '';

  function requestRow(r) {
    const p = picked[r.reader] || (picked[r.reader] = { young: false, personal: true });
    const from = r.kind === 'existing' ? 'Signed in already, asked' : 'Asked';
    return `<article data-reader="${esc(r.reader)}">${who(r)}<p>${from} ${esc(day(r.asked))}</p></div>
      <div class="ticks-row"><label><input type="checkbox" data-pick="young"${p.young ? ' checked' : ''}><span>Young Reader</span></label>
      <label><input type="checkbox" data-pick="personal"${p.personal ? ' checked' : ''}><span>Personal library</span></label></div>
      <div class="acts"><button class="btn" data-do="approve">Approve</button><button class="btn line" data-do="decline">Decline</button></div>${trouble(r.reader)}</article>`;
  }

  function approvingRow(r) {
    return `<article data-reader="${esc(r.reader)}">${who(r)}</div><ol class="steps">${r.steps.map(s => stepLine(r, s)).join('')}</ol>${trouble(r.reader)}</article>`;
  }

  function sharedBlock(r) {
    if (!sharing) return '';
    const mine = shared[r.reader];
    if (!mine) return '';
    const list = mine.shares;
    const formats = { ebook: 'ebook', audiobook: 'audiobook' };
    const kinds = { all: 'Everything', library: 'Library' };
    const lines = list.map(s => {
      // a share that is done says nothing more: it stands under "Shared"
      const what = [kinds[s.kind] && !s.title ? kinds[s.kind] : s.title, formats[s.format], s.say].filter(Boolean).map(esc).join(' · ');
      return `<li><p>${what}</p><button class="btn line" data-do="take" data-share="${esc(s.id)}">Stop sharing</button></li>`;
    }).join('');
    // the libraries the hub's Sharing calls the household's, named as /share/give takes them
    const household = mine.libraries;
    const names = { abs: 'Audiobookshelf', grimmory: 'Grimmory' };
    const everything = list.some(s => s.kind === 'all');
    const choose = household.length && !everything ? `<div class="give"><select aria-label="A library to share with ${esc(r.name || r.reader)}">${household.map(l =>
      `<option value="${esc(l.source)}/${esc(l.id)}">${esc(l.name)} (${names[l.source] || esc(l.source)})</option>`).join('')}</select>
      <button class="btn line" data-do="give-library">Share a library</button>
      <button class="btn line" data-do="give-all">Share everything</button></div>` : '';
    return `<div class="shared"><h4>Shared</h4>${lines ? `<ul>${lines}</ul>` : '<p class="none">Nothing is Shared with them yet.</p>'}${choose}</div>`;
  }

  function readyRow(r) {
    const undone = r.steps.filter(s => s.state !== 'done');
    return `<article data-reader="${esc(r.reader)}">${who(r)}</div>
      <div class="ticks-row"><label><input type="checkbox" data-do="young"${r.young ? ' checked' : ''}><span>Young Reader</span></label></div>
      ${undone.length ? `<ol class="steps">${undone.map(s => stepLine(r, s)).join('')}</ol>` : ''}${sharedBlock(r)}${trouble(r.reader)}</article>`;
  }

  function draw(force) {
    if (!view) return;
    const now = JSON.stringify([view.requests, view.readers, view.libraries, said, sharing]);
    if (!force && now === drawn) return;
    drawn = now;
    // a list is rewritten whole, so the control that was in use is found again afterwards
    const at = document.activeElement && main.contains(document.activeElement) ? document.activeElement : null;
    const mark = at && at.closest('article') ? [at.closest('article').dataset.reader, at.dataset.do || at.dataset.pick || '', at.dataset.step || at.dataset.share || ''] : null;
    const approving = view.readers.filter(r => r.state === 'approving');
    const ready = view.readers.filter(r => r.state === 'ready');
    lists.requests.innerHTML = view.requests.map(requestRow).join('') || '<p class="none">Nobody is waiting to join.</p>';
    lists.approving.innerHTML = approving.map(approvingRow).join('');
    setting.hidden = !approving.length;
    lists.ready.innerHTML = ready.map(readyRow).join('') || '<p class="none">The hub has set up no Reader yet.</p>';
    if (mark) {
      for (const row of main.querySelectorAll('article')) {
        if (row.dataset.reader !== mark[0]) continue;
        for (const el of row.querySelectorAll('button,input,select')) {
          if ((el.dataset.do || el.dataset.pick || '') === mark[1] && (el.dataset.step || el.dataset.share || '') === mark[2]) { el.focus(); break; }
        }
      }
    }
  }

  async function act(button) {
    const row = button.closest('article');
    if (!row || button.disabled) return;
    const reader = row.dataset.reader;
    const what = button.dataset.do;
    const p = picked[reader] || {};
    let failed = '';
    if (what === 'decline') {
      const r = view.requests.find(r => r.reader === reader);
      const gone = r && r.kind === 'new' ? ' Their sign-in is removed; they can ask again.' : '';
      if (!window.confirm(`Decline the Join request of ${r ? r.name : reader}?${gone}`)) return;
    }
    button.disabled = true;
    switch (what) {
      case 'approve': failed = await post('/readers/approve', { reader, young: p.young ? '1' : '0', personal: p.personal ? '1' : '0' }); break;
      case 'decline': failed = await post('/readers/decline', { reader }); break;
      case 'retry': failed = await post('/readers/retry', { reader, step: button.dataset.step }); break;
      case 'link': failed = await post('/readers/approve', { reader, [button.dataset.link]: '1' }); break;
      case 'take': failed = await post('/share/take', { share: button.dataset.share }); delete shared[reader]; break;
      case 'give-all': failed = await post('/share/give', { reader, kind: 'all' }); delete shared[reader]; break;
      case 'give-library': {
        const value = row.querySelector('.give select').value, cut = value.indexOf('/');
        const source = value.slice(0, cut), library = value.slice(cut + 1);
        failed = await post('/share/give', { reader, kind: 'library', source, library });
        delete shared[reader];
        break;
      }
    }
    if (failed) said[reader] = words[failed] || 'That did not work. Nothing was changed.';
    else delete said[reader];
    button.disabled = false;
    await load();
    draw(true);
  }

  main.addEventListener('click', e => {
    const button = e.target.closest('button[data-do]');
    if (button) act(button);
  });
  main.addEventListener('change', async e => {
    const box = e.target;
    const row = box.closest('article');
    if (!row || box.type !== 'checkbox') return;
    const reader = row.dataset.reader;
    if (box.dataset.pick) {
      const p = picked[reader];
      p[box.dataset.pick] = box.checked;
      // a young Reader gets no Personal library unless the Admin ticks it
      if (box.dataset.pick === 'young') {
        p.personal = !box.checked;
        row.querySelector('[data-pick="personal"]').checked = p.personal;
      }
      return;
    }
    if (box.dataset.do === 'young') {
      box.disabled = true;
      const failed = await post('/readers/young', { reader, young: box.checked ? '1' : '0' });
      if (failed) said[reader] = words[failed] || 'That did not work. Nothing was changed.';
      else delete said[reader];
      await load();
      draw(true);
    }
  });
  document.addEventListener('visibilitychange', () => { if (!document.hidden) load(); else clearTimeout(timer); });
  load();
})();
