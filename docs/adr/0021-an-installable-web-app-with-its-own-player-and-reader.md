# One installable web app with its own player and reader

**Status:** Partly built: the installable app shipped in 0.18.0 and is always on; the player and Save for offline
shipped with it and are off until `HUB_SECRET_KEY` is set. The reader is built, not released. Narrowed by
[ADR 0024](0024-the-first-build-of-listen-narrows-earlier-decisions.md) and by
[ADR 0025](0025-read-is-the-hubs-own-reader.md): the reader is the hub's own, not foliate-js, and opens EPUB only.

Book Hoard becomes an installable web app that a Reader never has to leave: it plays audiobooks, opens ebooks and
saves either for offline use. A native Swift app and a Rust shell were considered and dropped; the household wanted
one thing to build, and sign-up has to be a web page anyway. [ADR 0003](0003-go-stdlib-no-frontend-build.md) holds:
no build step, hand-written scripts, embedded assets. The ebook renderer is foliate-js, vendored at a pinned commit
as plain modules.

Phone behaviour decides the shape of the player. It is a plain audio element, because a phone silences Web Audio when
the app leaves the screen. A Book plays as one continuous stream, because a home-screen app does not start the next
file while the phone is locked. A saved Book is one file held by the service worker, which answers byte-range
requests from it so seeking works without a connection; the hub joins a Book stored as several files once and keeps
the result for a while. Saving runs only while the app is open, and resumes. Progress is sent on pause, when the app
is hidden and when it returns, because nothing runs in the background, and listening done offline is sent on the next
visit. A file is never handed to the phone's own save dialog, which can strand a home-screen app.

The reader saves each position to Grimmory as the Reader. BookBridge already carries positions between Grimmory,
e-readers and Audiobookshelf, so the hub converts nothing itself.

## Consequences

There is no car library screen; steering-wheel and headphone buttons skip 30 seconds forward and 15 back by default.
A home-screen app keeps its own cookies, apart from the browser's, so the sign-on session for the hub is long-lived.
Whether sign-in and passkeys survive inside a home-screen app is tested on a real phone before anything else is
built on it; the fallback is signing in once in the browser and passing a one-time code to the app.
