/* Book Hoard: the service worker's part in Notices. Hand-written, no build
   step. sw.js imports this file, and the two share one scope, so everything
   here stays inside its own function.
   The hub sends a Notice to this device as a push: a title, a line, the page
   a tap opens and the Reader it is for. It is shown as a notification, always,
   because a phone ends the subscription of an app that receives a push and
   shows nothing. A tap brings the app forward at the Notice's page.
   A device is kept for one Reader (sw.js knows who). A Notice for another is
   not shown on it: only that there is one.
   Nothing else is handled here: no request is answered and nothing is kept. */
(() => {
'use strict';
const ICON = '/assets/icon-192.png';
const words = (value, most) => (typeof value === 'string' ? value : '').slice(0, most);
// a page of the hub, as its path; anything else is the bookcase
function page(address) {
  try {
    const url = new URL(typeof address === 'string' && address ? address : '/', self.location.origin);
    return url.origin === self.location.origin ? url.pathname + url.search : '/';
  } catch (e) { return '/'; }
}

async function show(said) {
  let title = words(said.title, 120) || 'Book Hoard', body = words(said.body, 300), url = page(said.url), tag = words(said.tag, 64) || 'notice';
  let whose = '';
  try { whose = self.hoardReader ? await self.hoardReader() : ''; } catch (e) { /* not known: the Notice is shown as it came */ }
  if (whose && typeof said.for === 'string' && said.for && said.for !== whose) {
    title = 'Book Hoard'; body = 'There is news for another Reader.'; url = '/'; tag = 'notice-other';
  }
  await self.registration.showNotification(title, { body, tag, icon: ICON, data: { url } });
  // an open bookcase counts it at once
  for (const client of await self.clients.matchAll({ type: 'window' })) client.postMessage({ notice: true });
}

self.addEventListener('push', (event) => {
  let said = null;
  try { said = event.data ? event.data.json() : null; } catch (e) { /* not a message of the hub's: shown all the same */ }
  event.waitUntil(show(said && typeof said === 'object' ? said : {}));
});

self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  const url = page(event.notification.data && event.notification.data.url);
  event.waitUntil((async () => {
    // a window already at that page comes forward; a window elsewhere is left where it is, with what it plays
    for (const client of await self.clients.matchAll({ type: 'window', includeUncontrolled: true })) {
      let at = '';
      try { const where = new URL(client.url); at = where.origin === self.location.origin ? where.pathname + where.search : ''; } catch (e) { /* not a page of the hub */ }
      if (at === url && client.focus) { await client.focus(); client.postMessage({ notice: true }); return; }
    }
    await self.clients.openWindow(url);
  })());
});
})();
