const themeKey = 'book-hoard-theme';
const root = document.documentElement;
const systemDark = matchMedia('(prefers-color-scheme: dark)');

try {
  const storedTheme = localStorage.getItem(themeKey);
  if (storedTheme === 'dark' || storedTheme === 'light') root.dataset.theme = storedTheme;
} catch {
  // Storage may be disabled.
}

function prepareTheme() {
  const toggle = document.getElementById('theme-toggle');
  const isDark = () => (root.dataset.theme ?? (systemDark.matches ? 'dark' : 'light')) === 'dark';
  const update = () => {
    const dark = isDark();
    toggle.setAttribute('aria-pressed', String(dark));
    toggle.querySelector("#theme-state").textContent = dark ? '☾ Dark' : '☀ Light';
  };
  toggle.addEventListener('click', () => {
    root.dataset.theme = isDark() ? 'light' : 'dark';
    try { localStorage.setItem(themeKey, root.dataset.theme); } catch {}
    update();
  });
  if (systemDark.addEventListener) systemDark.addEventListener('change', update);
  else systemDark.addListener(update);
  update();
  toggle.hidden = false;
}

function prepareDialog() {
  const dialog = document.getElementById('book-dialog');
  if (!dialog || typeof dialog.showModal !== 'function') return;

  const form = dialog.querySelector('form');
  const formats = form.querySelector('fieldset');
  const radios = [...formats.querySelectorAll('input')];
  const submit = form.querySelector('button[type="submit"]');
  const cancel = form.querySelector('[data-close]');
  const actions = {
    read: (book) => ['Mark as read?', `Save “${book}” as Read for you in Book Hoard.`],
    unread: (book) => ['Mark as unread?', `Remove your Book Hoard Read record for “${book}”. Progress from your Services still counts.`],
    want: (book) => ['Want this Book?', `Add “${book}” to LazyLibrarian as Wanted.`],
    'match-yes': (book, copy) => ['Confirm this Match?', `Match “${copy}” to “${book}” in Book Hoard.`, 'Yes'],
    'match-no': (book, copy) => ['Reject this pairing?', `Stop proposing “${copy}” for “${book}”.`],
    'undo-model': (book) => ['Undo this automatic Match?', `Re-evaluate the Match for “${book}”.`],
    'undo-confirmation': (book) => ['Undo this Confirmed Match?', `Re-evaluate the Match for “${book}”.`],
    'undo-rejection': (book) => ['Undo this Rejected pairing?', `Re-evaluate the Match for “${book}”.`]
  };

  cancel.addEventListener('click', () => dialog.close());
  for (const link of document.querySelectorAll('[data-dialog]')) link.setAttribute('aria-haspopup', 'dialog');
  document.addEventListener('click', (event) => {
    const link = event.target.closest('a[data-dialog]');
    if (!link || event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    const target = new URL(link.href);
    const action = link.dataset.dialog;
    const want = action === 'want';
    form.elements.namedItem('return').disabled = target.searchParams.get('return') !== 'timeline';
    target.searchParams.delete('confirm');
    target.searchParams.delete('return');
    form.action = target.href;
    formats.hidden = formats.disabled = !want;
    const choices = radios.filter((radio) => want && link.hasAttribute("data-" + radio.value));
    for (const radio of radios) {
      const available = choices.includes(radio);
      radio.disabled = radio.closest('label').hidden = !available;
      radio.checked = available && choices.length === 1;
    }
    const {bookTitle, copyTitle} = link.closest('.book-actions').dataset;
    const [heading, description, label = link.textContent.trim()] = actions[action](bookTitle, copyTitle);
    dialog.querySelector('h2').textContent = heading;
    dialog.querySelector('p').textContent = description;
    submit.value = action;
    submit.textContent = label;
    dialog.showModal();
    cancel.focus();
    event.preventDefault();
  });
}

function rememberNovelsFilter() {
  const filter = document.querySelector('[data-novels]');
  if (!filter) return;
  const key = 'book-hoard-novels-only';
  try {
    const url = new URL(location.href);
    const choice = url.searchParams.get('novels');
    if (choice === '0' || choice === '1') {
      sessionStorage.setItem(key, choice);
    } else if (sessionStorage.getItem(key) === '1') {
      url.searchParams.set('novels', '1');
      location.replace(url.href);
    }
  } catch {
    // The URL still preserves the filter between Series and Book pages.
  }
}

const localTime = new Intl.DateTimeFormat('en-GB', {
  day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit'
});

function localizeTimes(scope) {
  for (const time of scope.querySelectorAll('time[data-time-title]')) {
    const date = new Date(time.dateTime);
    if (Number.isFinite(date.getTime())) time.title = localTime.format(date);
  }
  for (const label of scope.querySelectorAll('time [data-local-time]')) {
    const date = new Date(label.closest('time').dateTime);
    if (Number.isFinite(date.getTime())) label.textContent = localTime.format(date);
  }
}

function prepareWeave() {
  const centerCurrent = (weave) => {
    const map = weave.querySelector('.weave-scroll');
    const current = map?.querySelector('.weave-stop[aria-current="page"] .weave-dot');
    if (!current) return;
    const stop = current.getBoundingClientRect();
    const frame = map.getBoundingClientRect();
    map.scrollLeft += stop.left + stop.width / 2 - frame.left - map.clientWidth / 2;
  };
  const weave = document.getElementById('weave');
  if (!weave || weave.hidden) return;
  centerCurrent(weave);
  const delays = [2000, 4000, 8000, 10000, 15000];
  const refresh = (current) => {
    if (!current.querySelector('[data-weave-refresh]') || !delays.length) return;
    setTimeout(async () => {
      if (document.hidden || current.contains(document.activeElement) || current.querySelector('details[open]')) {
        refresh(current);
        return;
      }
      const url = new URL(location.href);
      url.searchParams.set('weave-fragment', '1');
      try {
        const response = await fetch(url, {redirect: 'error'});
        if (response.ok) {
          const page = new DOMParser().parseFromString(await response.text(), 'text/html');
          const next = page.getElementById('weave');
          if (next && !current.contains(document.activeElement) && !current.querySelector('details[open]')) {
            const oldMap = current.querySelector('.weave-scroll');
            current.replaceWith(next);
            const map = next.querySelector('.weave-scroll');
            if (oldMap?.scrollLeft && map) map.scrollLeft = oldMap.scrollLeft;
            else centerCurrent(next);
            current = next;
          }
        }
      } catch {
        // The Check again link remains available.
      }
      refresh(current);
    }, delays.shift());
  };
  refresh(weave);
}

document.addEventListener('DOMContentLoaded', () => {
  prepareTheme();
  prepareDialog();
  rememberNovelsFilter();
  localizeTimes(document);
  prepareWeave();

  if (document.getElementById('series-loading')) {
    setTimeout(() => location.reload(), 2000);
  }

  const refreshMillis = Number(document.getElementById('continue')?.dataset.refresh);
  if (!refreshMillis) return;
  let refreshing = false;
  setInterval(async () => {
    if (refreshing || document.hidden) return;
    refreshing = true;
    try {
      const response = await fetch(location.pathname + '?refresh=1', {redirect: 'error'});
      if (!response.ok) return;
      const updated = new DOMParser().parseFromString(await response.text(), 'text/html');
      localizeTimes(updated);
      for (const id of ['continue', 'coming', 'next-series', 'on-the-way', 'needs-attention', 'services']) {
        const current = document.getElementById(id);
        const next = updated.getElementById(id);
        if (!current || !next || current.contains(document.activeElement)) continue;
        const disclosure = id === 'continue' ? '[data-recent]' : 'details';
        const details = next.querySelector(disclosure);
        if (details) details.open = current.querySelector(disclosure)?.open ?? details.open;
        if (id === 'continue' && current.querySelector('[data-match-picks][open]')) continue;
        if (!current.isEqualNode(next)) current.replaceWith(next);

      }
    } catch {
      // Keep the current dashboard until the hub is reachable again.
    } finally {
      refreshing = false;
    }
  }, refreshMillis);
});
