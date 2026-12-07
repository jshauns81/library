/* Book Hoard: the service worker's part in Save for offline. Hand-written, no
   build step. sw.js imports this file.
   A Saved audiobook is kept by saved.js as pieces in Cache Storage, with a
   marker written once every piece is there. A request for that Book's stream
   is answered here from the pieces, whole or as one byte range, so it plays
   and seeks without a connection. The marker names the Reader the Book was
   Saved for, and it is answered only while that is the Reader this device is
   kept for (sw.js knows who). Any other request is left to the hub. */
(() => {
'use strict';
const CACHE = 'saved-audio-v1';
const STREAM = /^\/api\/listen\/([A-Za-z0-9_-]+)\/stream$/;
// most bytes one ranged answer carries: a player that asks for "the rest" gets
// this much and asks again, so a long Book is never read into memory at once
const MOST = 8 * 1024 * 1024;

async function saved(request, item, version) {
  const cache = await caches.open(CACHE), dir = '/_saved/' + item + '/';
  const marker = await cache.match(dir + 'meta');
  if (!marker) return null;
  const meta = await marker.json();
  if (!meta || meta.etag !== version || !(meta.size > 0) || !(meta.piece > 0)) return null;
  if (!meta.reader || meta.reader !== await self.hoardReader()) return null;
  const size = meta.size, headers = {
    'Accept-Ranges': 'bytes', 'Content-Type': meta.type || 'audio/mpeg', 'ETag': '"' + meta.etag + '"', 'Cache-Control': 'private, no-store'
  };
  let a = 0, b = size - 1, part = false;
  // one range is answered as asked; several, or one that cannot be read, get the whole Book, as the hub answers
  const m = /^bytes=(\d*)-(\d*)$/.exec((request.headers.get('Range') || '').trim());
  if (m && (m[1] || m[2])) {
    part = true;
    if (m[1]) { a = +m[1]; if (m[2]) b = Math.min(+m[2], size - 1); } else a = Math.max(0, size - +m[2]);
    if (a >= size || a > b) {
      return new Response(null, { status: 416, headers: Object.assign(headers, { 'Content-Range': 'bytes */' + size }) });
    }
    if (b - a + 1 > MOST) b = a + MOST - 1;
  }
  const parts = [];
  for (let n = Math.floor(a / meta.piece); n <= Math.floor(b / meta.piece); n++) {
    const piece = await cache.match(dir + meta.etag + '/' + n);
    // a piece the browser cleared away: the copy is no longer whole, so the hub answers
    if (!piece) return null;
    const blob = await piece.blob(), from = n * meta.piece;
    parts.push(blob.slice(Math.max(0, a - from), Math.min(blob.size, b - from + 1)));
  }
  const body = new Blob(parts, { type: headers['Content-Type'] });
  headers['Content-Length'] = String(body.size);
  if (part) headers['Content-Range'] = 'bytes ' + a + '-' + b + '/' + size;
  return new Response(body, { status: part ? 206 : 200, headers });
}

self.addEventListener('fetch', event => {
  const request = event.request;
  if (request.method !== 'GET') return;
  const url = new URL(request.url);
  if (url.origin !== self.location.origin) return;
  const m = STREAM.exec(url.pathname);
  if (!m) return;
  // whether the Book is Saved is only known after a look in the cache, so the
  // request is passed on unchanged when it is not
  event.respondWith(saved(request, m[1], url.searchParams.get('v')).catch(() => null).then(answer => answer || fetch(request)));
});
})();
