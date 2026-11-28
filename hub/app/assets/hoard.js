const themeKey = 'book-hoard-theme';
const root = document.documentElement;
const systemDark = matchMedia('(prefers-color-scheme: dark)');

try {
  const storedTheme = localStorage.getItem(themeKey);
  if (storedTheme === 'dark' || storedTheme === 'light') root.dataset.theme = storedTheme;
} catch {
  // Storage may be disabled.
}

document.addEventListener('DOMContentLoaded', () => {
  const toggle = document.getElementById('theme-toggle');
  const isDark = () => (root.dataset.theme ?? (systemDark.matches ? 'dark' : 'light')) === 'dark';
  const updateToggle = () => toggle.setAttribute('aria-pressed', String(isDark()));
  toggle.addEventListener('click', () => {
    root.dataset.theme = isDark() ? 'light' : 'dark';
    try { localStorage.setItem(themeKey, root.dataset.theme); } catch {}
    updateToggle();
  });
  systemDark.addEventListener('change', updateToggle);
  updateToggle();
  toggle.hidden = false;

  for (const actions of document.querySelectorAll('.book-actions')) {
    for (const button of actions.querySelectorAll('[data-dialog]')) {
      const dialog = document.getElementById(button.dataset.dialog);
      button.addEventListener('click', () => dialog.showModal());
      dialog.querySelector('[data-close]').addEventListener('click', () => dialog.close());
    }
    actions.hidden = false;
  }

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
      for (const id of ['continue', 'next-series', 'on-the-way', 'needs-attention', 'services']) {
        const current = document.getElementById(id);
        const next = updated.getElementById(id);
        if (current && next && !current.contains(document.activeElement) && !current.isEqualNode(next)) {
          current.replaceWith(next);
        }
      }
    } catch {
      // Keep the current dashboard until the hub is reachable again.
    } finally {
      refreshing = false;
    }
  }, refreshMillis);
});
