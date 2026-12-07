// Book Hoard: the Readers page, for an Admin. Hand-written, no build step.
//
// Three plain lists drawn from /api/readers: Join requests with Approve and
// Decline, each Reader being set up with every step of Approve in words and
// Try again, and the Readers with what is Shared with each. A Join request
// names every account a Service already holds under the person's name or
// email address, and a step that waits to link an account names that account. The page asks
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
    running: 'The hub is still setting this Reader up. Wait until a step stops.',
    unfinished: 'A Service did not answer, so the Decline is not finished. Press Decline again.',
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
    // household is how many libraries are marked as the household's; an older hub does not say
    shared[reader] = { shares: got.shares || [], libraries: got.libraries || [], problems: got.problems || [],
      household: typeof got.household === 'number' ? got.household : (got.libraries || []).length };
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
  // or whether Approve has stopped and waits for the Admin
  const stopped = r => { const s = r.steps.find(s => s.state !== 'done'); return !!s && (s.state === 'failed' || s.state === 'choice'); };
  // an account as a Service holds it: its name, then its email address and its kind where the Service gives them
  const account = a => [`<b>${esc(a.username)}</b>`, esc(a.email), esc(a.kind)].filter(Boolean).join(' · ');
  const links = { abs_user: 'link_abs', grimmory_user: 'link_grimmory', bridge: 'link_bridge' };

  function plan() {
    clearTimeout(timer);
    if (view && view.readers.some(running) && !document.hidden) timer = setTimeout(load, 5000);
  }

  function stepLine(r, s) {
    let how = stateWords[s.state] || s.state;
    if (s.state === 'done' && s.detail === 'skipped') how = 'not wanted';
    let act = '';
    if (s.state === 'failed') act = `<button class="btn line" data-do="retry" data-step="${esc(s.step)}">Try again</button>`;
    let found = '';
    if (s.state === 'choice') {
      // the account is named before it can be linked; one the hub cannot name is not offered
      const t = s.target;
      if (t && t.linkable && t.id && links[s.step]) {
        found = ` ${esc(t.service)} holds it as ${account(t)}.`;
        act = `<button class="btn line" data-do="link" data-link="${links[s.step]}" data-service="${esc(t.service)}" data-account="${esc(t.username)}" data-id="${esc(t.id)}">Link ${esc(t.username)}</button>`;
      } else {
        found = ' The hub cannot read which account this is just now. Open this page again in a moment.';
      }
    }
    return `<li class="${esc(s.state)}"><p><b>${esc(s.say)}:</b> ${esc(how)}${s.why ? '. ' + esc(s.why) : ''}${found}</p>${act}</li>`;
  }

  // what the Services already hold under the name or the email address of a person who asks to join
  function foundLines(r) {
    const lines = (r.found || []).map(f => f.linkable
      ? `<li><p>${esc(f.service)} already has ${account(f)}. Approve stops there and asks you before it links that account. Link it only if it is this person's own.</p></li>`
      : `<li class="stop"><p>${esc(f.service)} already has ${account(f)}. The hub never links that account, so Approve cannot finish under this name. Decline, and ask the person to choose another name.</p></li>`);
    for (const name of r.unchecked || []) lines.push(`<li><p>The hub could not ask ${esc(name)} whether it holds an account with this name. Look there before you Approve.</p></li>`);
    return lines.length ? `<ul class="held">${lines.join('')}</ul>` : '';
  }

  const who = r => `<div class="who"><h3>${esc(r.name || r.reader)}</h3><p>${esc(r.reader)}${r.email ? ' · ' + esc(r.email) : ''}</p>`;
  const trouble = key => said[key] ? `<p class="said" role="alert">${esc(said[key])}</p>` : '';

  function requestRow(r) {
    const p = picked[r.reader] || (picked[r.reader] = { young: false, personal: true });
    const from = r.kind === 'existing' ? 'Signed in already, asked' : 'Asked';
    return `<article data-reader="${esc(r.reader)}">${who(r)}<p>${from} ${esc(day(r.asked))}</p></div>${foundLines(r)}
      <div class="ticks-row"><label><input type="checkbox" data-pick="young"${p.young ? ' checked' : ''}><span>Young Reader</span></label>
      <label><input type="checkbox" data-pick="personal"${p.personal ? ' checked' : ''}><span>Personal library</span></label></div>
      <div class="acts"><button class="btn" data-do="approve">Approve</button><button class="btn line" data-do="decline">Decline</button></div>${trouble(r.reader)}</article>`;
  }

  function approvingRow(r) {
    // an Approve that has stopped can be declined: the hub takes away what it made
    const decline = stopped(r) ? '<div class="acts"><button class="btn line" data-do="decline">Decline</button></div>' : '';
    return `<article data-reader="${esc(r.reader)}">${who(r)}</div><ol class="steps">${r.steps.map(s => stepLine(r, s)).join('')}</ol>${decline}${trouble(r.reader)}</article>`;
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
    // with no library marked there is nothing to share a library from: the Sharing page is where one is marked
    let choose = '';
    if (!mine.household) choose = '<p class="none">No library is marked as the household\u2019s yet. <a href="/share/">Mark one on the Sharing page</a></p>';
    else if (!everything) choose = `<div class="give">${household.length ? `<select aria-label="A library to share with ${esc(r.name || r.reader)}">${household.map(l =>
      `<option value="${esc(l.source)}/${esc(l.id)}">${esc(l.name)} (${names[l.source] || esc(l.source)})</option>`).join('')}</select>
      <button class="btn line" data-do="give-library">Share a library</button>` : ''}
      <button class="btn line" data-do="give-all">Share everything</button></div>`;
    // what the hub cannot narrow for this Reader, in its own words
    const problems = mine.problems.length ? `<ul class="held">${mine.problems.map(p => `<li class="stop"><p><b>Not narrowed.</b> ${esc(p)}</p></li>`).join('')}</ul>` : '';
    return `<div class="shared"><h4>Shared</h4>${problems}${lines ? `<ul>${lines}</ul>` : '<p class="none">Nothing is Shared with them yet.</p>'}${choose}</div>`;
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
      const set = view.readers.find(r => r.reader === reader && r.state === 'approving');
      let gone = r && r.kind === 'new' ? ' Their sign-in is removed; they can ask again.' : '';
      if (set) gone = ' The hub removes the sign-in, the users and the keys it made for them. An account you linked stays.';
      if (!window.confirm(`Decline the Join request of ${(r || set || {}).name || reader}?${gone}`)) return;
    }
    if (what === 'link') {
      const r = view.readers.find(r => r.reader === reader);
      if (!window.confirm(`Link the ${button.dataset.service} account ${button.dataset.account} to ${(r && r.name) || reader}? They will be signed in as it.`)) return;
    }
    button.disabled = true;
    switch (what) {
      case 'approve': failed = await post('/readers/approve', { reader, young: p.young ? '1' : '0', personal: p.personal ? '1' : '0' }); break;
      case 'decline': failed = await post('/readers/decline', { reader }); break;
      case 'retry': failed = await post('/readers/retry', { reader, step: button.dataset.step }); break;
      // the choice is for the account this page named, by its id in the Service
      case 'link': failed = await post('/readers/approve', { reader, [button.dataset.link]: '1', [button.dataset.link + '_account']: button.dataset.id }); break;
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
