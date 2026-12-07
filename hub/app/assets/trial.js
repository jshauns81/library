/* Book Hoard: the sign-in trial page. Hand-written, no build step.
   It records each time this install is opened and whether the Reader was
   still signed in, and turns that into text the person can send back.
   Everything it remembers stays in this install's own storage. */
(() => {
'use strict';
const KEY = 'hoard.trial';
const MOST_EVENTS = 40;
const STEPS = [
  ['password', 'Sign in with your password inside the home-screen app'],
  ['passkey', 'Sign in with a passkey inside the home-screen app'],
  ['reopen', 'Close the app and open it again: still signed in'],
  ['offline', 'Aeroplane mode: the bookcase still opens'],
  ['hour', 'Lock the phone for an hour, then open the app: still signed in'],
  ['day', 'Open the app the next day: still signed in'],
];
const MARKS = [['worked', 'Worked'], ['failed', 'Did not work'], ['', 'Not tried']];
const SAID = {
  'signed-in': 'still signed in',
  lapsed: 'sign-in lapsed',
  offline: 'no connection, not checked',
};
const WHY = { opened: 'opened', returned: 'came back', asked: 'asked' };

const $ = (id) => document.getElementById(id);
const standalone = () => navigator.standalone === true ||
  ['standalone', 'fullscreen', 'minimal-ui'].some((mode) => matchMedia(`(display-mode: ${mode})`).matches);
const said = (result) => SAID[result] || `the hub answered ${result}, not checked`;
const local = (t) => new Date(t).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' });
const utc = (t) => new Date(t).toISOString().slice(0, 16).replace('T', ' ') + 'Z';
const size = (bytes) => bytes >= 1e9 ? (bytes / 1e9).toFixed(1) + ' GB' : Math.round(bytes / 1e6) + ' MB';

let state = { first: 0, last: 0, opens: 0, events: [], steps: {} };
try { state = Object.assign(state, JSON.parse(localStorage.getItem(KEY)) || {}); } catch (e) { /* start again */ }
const save = () => { try { localStorage.setItem(KEY, JSON.stringify(state)); } catch (e) { /* shown, not kept */ } };

const now = Date.now();
const before = state.last;
if (!state.first) state.first = now;
state.last = now;
state.opens += 1;
save();

let kept = null, space = '', latest = null;

function worker() {
  if (!('serviceWorker' in navigator)) return 'not available in this browser';
  return navigator.serviceWorker.controller ? 'in control of this page' : 'not in control yet';
}
function storage() {
  if (kept === null) return 'this browser does not say';
  return kept ? 'kept when space is short' : 'may be cleared when space is short';
}

function result() {
  const lines = [
    'Book Hoard sign-in trial',
    `Written: ${utc(Date.now())}`,
    `Browser: ${navigator.userAgent}`,
    `Opened as: ${standalone() ? 'home-screen app' : 'browser tab'}`,
    `Service worker: ${worker()}`,
    `Storage: ${storage()}`,
    `Space: ${space || 'this browser does not say'}`,
    `First opened: ${utc(state.first)}`,
    `Times opened: ${state.opens}`,
    `Sign-in now: ${latest ? said(latest.result) : 'not checked yet'}`,
    '',
    'Checklist',
    ...STEPS.map(([id, text]) => `- ${MARKS.find(([mark]) => mark === (state.steps[id] || ''))[1]}: ${text}`),
    '',
    `Checks (newest last, at most ${MOST_EVENTS})`,
    ...state.events.map((e) => `- ${utc(e.t)} ${WHY[e.why]}, ${e.standalone ? 'home-screen app' : 'browser tab'}: ${said(e.result)}`),
  ];
  return lines.join('\n');
}

function draw() {
  $('f-mode').textContent = standalone() ? 'Home-screen app' : 'Browser tab';
  $('f-worker').textContent = worker().replace(/^./, (c) => c.toUpperCase());
  $('f-kept').textContent = storage().replace(/^./, (c) => c.toUpperCase());
  $('f-space').textContent = space || 'This browser does not say';
  $('f-first').textContent = local(state.first);
  $('f-last').textContent = before ? local(before) : 'This is the first time';
  $('f-opens').textContent = String(state.opens);
  $('keep').hidden = kept !== false;
  if (latest) {
    $('signin').textContent = said(latest.result).replace(/^./, (c) => c.toUpperCase());
    $('signin-at').textContent = `Checked ${local(latest.t)}`;
    $('signin').dataset.result = latest.result;
    $('again').hidden = latest.result !== 'lapsed';
  }
  $('result').value = result();
}

async function measure() {
  const store = navigator.storage;
  try { if (store && store.persisted) kept = await store.persisted(); } catch (e) { kept = null; }
  try {
    if (store && store.estimate) { const { usage, quota } = await store.estimate(); if (quota) space = `${size(usage || 0)} used of ${size(quota)}`; }
  } catch (e) { space = ''; }
  draw();
}

let checking = false, checked = 0;
async function check(why) {
  if (checking) return;
  checking = true;
  $('check').disabled = true;
  const from = standalone();
  let outcome;
  const stop = new AbortController(), timer = setTimeout(() => stop.abort(), 10000);
  try {
    const r = await fetch('/api/trial?standalone=' + (from ? 1 : 0), { headers: { Accept: 'application/json' }, redirect: 'manual', cache: 'no-store', signal: stop.signal });
    // the sign-on proxy turns a lapsed session into a redirect to the sign-on
    if (r.type === 'opaqueredirect' || r.status === 401) outcome = 'lapsed';
    else if (r.ok && (await r.json()).reader) outcome = 'signed-in';
    else outcome = String(r.status);
  } catch (e) { outcome = 'offline'; }
  clearTimeout(timer);
  checked = Date.now();
  latest = { t: checked, why, standalone: from, result: outcome };
  state.events = state.events.concat(latest).slice(-MOST_EVENTS);
  save();
  checking = false;
  $('check').disabled = false;
  draw();
}

const steps = $('steps');
STEPS.forEach(([id, text]) => {
  const set = document.createElement('fieldset'), legend = document.createElement('legend');
  legend.textContent = text;
  const marks = document.createElement('div');
  set.append(legend, marks);
  MARKS.forEach(([mark, word]) => {
    const label = document.createElement('label'), input = document.createElement('input');
    input.type = 'radio'; input.name = 'step-' + id; input.value = mark; input.checked = (state.steps[id] || '') === mark;
    input.addEventListener('change', () => { if (mark) state.steps[id] = mark; else delete state.steps[id]; save(); draw(); });
    label.append(input, ' ' + word);
    marks.append(label);
  });
  steps.append(set);
});

$('check').addEventListener('click', () => check('asked'));
$('keep').addEventListener('click', async () => {
  try { kept = await navigator.storage.persist(); } catch (e) { kept = false; }
  $('keep').textContent = kept ? 'Storage is kept' : 'The phone did not agree. Ask again';
  draw();
});
$('copy').addEventListener('click', async () => {
  const box = $('result');
  let done = false;
  try { await navigator.clipboard.writeText(box.value); done = true; } catch (e) {
    box.focus(); box.select();
    try { done = document.execCommand('copy'); } catch (e2) { done = false; }
  }
  $('copied').textContent = done ? 'Copied.' : 'Select the text and copy it.';
});
/* A phone brings the app back without loading it again, so a return is a check too. */
document.addEventListener('visibilitychange', () => { if (!document.hidden && Date.now() - checked > 5000) { check('returned'); measure(); } });
if ('serviceWorker' in navigator) navigator.serviceWorker.addEventListener('controllerchange', draw);

draw();
measure();
check('opened');
})();
