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
  const descriptions = {
    read: (book) => `Save “${book}” as Read for you in Book Hoard.`,
    unread: (book) => `Remove your Book Hoard Read record for “${book}”. Progress from your Services still counts.`,
    want: (book) => `Add “${book}” to LazyLibrarian as Wanted.`
  };

  cancel.addEventListener('click', () => dialog.close());
  for (const link of document.querySelectorAll('[data-dialog]')) {
    link.setAttribute('aria-haspopup', 'dialog');
    link.addEventListener('click', (event) => {
      if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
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
      const label = link.textContent.trim();
      dialog.querySelector('h2').textContent = want ? 'Want this Book?' : label + '?';
      dialog.querySelector('p').textContent = descriptions[action](link.closest('.book-actions').dataset.bookTitle);
      submit.value = action;
      submit.textContent = label;
      dialog.showModal();
      cancel.focus();
      event.preventDefault();
    });
  }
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
  for (const label of scope.querySelectorAll('time [data-local-time]')) {
    const date = new Date(label.closest('time').dateTime);
    if (Number.isFinite(date.getTime())) label.textContent = localTime.format(date);
  }
}

document.addEventListener('DOMContentLoaded', () => {
  prepareTheme();
  prepareDialog();
  rememberNovelsFilter();
  localizeTimes(document);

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
      const response = await fetch(location.pathname, {redirect: 'error'});
      if (!response.ok) return;
      const updated = new DOMParser().parseFromString(await response.text(), 'text/html');
      localizeTimes(updated);
      for (const id of ['continue', 'next-series', 'on-the-way', 'needs-attention', 'services']) {
        const current = document.getElementById(id);
        const next = updated.getElementById(id);
        if (!current || !next || current.contains(document.activeElement)) continue;
        const details = next.querySelector('details');
        if (details) details.open = current.querySelector('details')?.open ?? details.open;
        if (!current.isEqualNode(next)) current.replaceWith(next);
        if (id === 'needs-attention' && current.hasAttribute('data-has-items') !== next.hasAttribute('data-has-items')) {
          const anchor = document.getElementById(next.hasAttribute('data-has-items') ? 'continue' : 'services');
          anchor.before(next);
        }
      }
    } catch {
      // Keep the current dashboard until the hub is reachable again.
    } finally {
      refreshing = false;
    }
  }, refreshMillis);
});
