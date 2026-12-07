# Fonts

The `assets/font-*.woff2` files are Latin subsets of open fonts, embedded so the page needs no outside request. Each is
licensed under the SIL Open Font License 1.1 (https://openfontlicense.org):

| File | Family |
|---|---|
| `font-barlow-condensed-600.woff2` | Barlow Condensed |
| `font-cinzel-700.woff2` | Cinzel |
| `font-cormorant-garamond-700.woff2` | Cormorant Garamond |
| `font-instrument-sans.woff2` | Instrument Sans |
| `font-libre-caslon-text-italic.woff2` | Libre Caslon Text |
| `font-marcellus.woff2` | Marcellus |
| `font-oswald.woff2` | Oswald |
| `font-vollkorn-sc-600.woff2` | Vollkorn SC |
| `font-young-serif.woff2` | Young Serif |

Copyright stays with each family's authors, as recorded in the family's own `OFL.txt` in the Google Fonts
repository (https://github.com/google/fonts, under `ofl/`).

# The dragon

`assets/dragon.webp` is the drawing on the finished pile. To replace it with a larger original, save the new image over
`dragon.webp` with a transparent background and rebuild. The page sizes it by height, so any proportions work, and
the versioned asset URL changes with the file.

`assets/dragon-32.webp` is the browser tab icon on every page, and `assets/dragon-192.webp` is the mark at the top of
the Workshop. Draw both again from `dragon.webp` when it changes.

# The app icons

`assets/icon-180.png`, `icon-192.png`, `icon-512.png` and `icon-maskable-512.png` are drawn from `assets/dragon.webp`
and nothing else, so they share its provenance. They are the icons of the installable app: the manifest
(`assets/app.webmanifest`) lists the 192 and 512 pixel ones, and pages name `icon-180.png` for a phone's home screen.

| File | Ground | The dragon fills |
|---|---|---|
| `icon-180.png` | the wall colour of `case.css`, `#5d3a5a`, opaque | 80% |
| `icon-192.png`, `icon-512.png` | transparent | 96% |
| `icon-maskable-512.png` | the wall colour, opaque | 62%, inside the central circle a phone may crop to |

To draw them again after replacing the dragon: crop `dragon.webp` to its drawing, scale it to the share above of the
icon's side, centre it on the ground, reduce it to a palette of 256 colours (the ground keeping its exact colour) and
save as PNG with no metadata. `go test ./app/` checks the sizes, the solid
ground and that the files carry no text, time or profile chunks.

# The family app

Hand-written, with no build step, like every other script and stylesheet here. The bookcase page (`case.html`) links
the ones marked "case"; the service worker (`assets/sw.js`) imports the two named `sw-…`.

| File | Used by | What it is |
|---|---|---|
| `readers.html`, `assets/readers.js`, `assets/readers.css` | the Readers page | Join requests, Approve and what is Shared with each Reader, for an Admin |
| `setup.html`, `assets/setup.css` | the setup page | What a person sees until their library is ready |
| `assets/sharing.js`, `assets/sharing.css` | case | The Share sheet, and asking for a Book |
| `sharing.html`, `assets/sharing.css` | the Sharing page | The household libraries an Admin marks, what the hub does not narrow, and the asks that wait. A plain page with forms and no script |
| `assets/notices.js`, `assets/notices.css` | case | The list of Notices |
| `assets/sw-notices.js` | the service worker | Shows a Notice sent to the device |
| `assets/read.js`, `assets/read.css` | case | The app's own reader, and Save for offline for an ebook |
| `assets/read-page.css` | a chapter | The one stylesheet the hub adds to each chapter it serves |
| `assets/sw-read.js` | the service worker | Answers for a Saved ebook |
