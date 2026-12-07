/* Book Hoard: the service worker's part in a Saved ebook. Hand-written, no
   build step. sw.js imports this file.
   A Saved ebook is kept by read.js in Cache Storage: every file of the Book
   under the hub's own address for it, each as the hub answered it, with the
   policy it came with, and a marker written once they are all there. A
   request for a file of that Book is answered here from the kept copy, so a
   chapter and its pictures open without a connection. The marker names the
   Reader the Book was Saved for and the version of its files; it is answered
   only while that is the Reader this device is kept for (sw.js knows who) and
   the address asks for that version. Any other request is left to the hub. */
(() => {
'use strict';
const CACHE = 'saved-read-v1';
const FILE = /^\/api\/read\/([0-9]{1,12})\/file\/./;

async function saved(url, book) {
  const cache = await caches.open(CACHE);
  const marker = await cache.match('/_read/' + book);
  if (!marker) return null;
  const meta = await marker.json();
  if (!meta || !meta.version || meta.version !== url.searchParams.get('v')) return null;
  if (!meta.reader || meta.reader !== await self.hoardReader()) return null;
  // the address without its fragment is the one the file was kept under
  return (await cache.match(url.pathname + url.search, { ignoreVary: true })) || null;
}

self.addEventListener('fetch', event => {
  const request = event.request;
  if (request.method !== 'GET') return;
  const url = new URL(request.url);
  if (url.origin !== self.location.origin) return;
  const m = FILE.exec(url.pathname);
  if (!m) return;
  // whether the Book is Saved is only known after a look in the cache, so the
  // request is passed on unchanged when it is not
  event.respondWith(saved(url, m[1]).catch(() => null).then(answer => answer || fetch(request)));
});
})();
