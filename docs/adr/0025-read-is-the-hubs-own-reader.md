# Read is the hub's own reader

**Status:** Accepted. Built, not released. Narrows
[ADR 0021](0021-an-installable-web-app-with-its-own-player-and-reader.md), which named foliate-js.

Read opens an ebook in a reader the hub serves itself. Grimmory unpacks the EPUB and the hub, acting as the Reader
([ADR 0020](0020-the-hub-acts-as-the-reader.md)), relays it one file at a time. A chapter is never passed on as it
is: the hub reads it and writes a new page from an allow-list of elements and attributes, with every address turned
into the hub's own or dropped. The page shows each chapter in a frame that never runs scripts, under a policy sent
with the chapter, and scrolls the chapters itself, so the Reader's place is read outside the frame. A third-party
reader library in the page was the other choice. It was dropped because the page's Content Security Policy forbids
inline script and style and anything loaded from outside the hub, and
[ADR 0003](0003-go-stdlib-no-frontend-build.md) forbids a build step, which together leave little room for one, and
because the hub can promise that Book content never executes only for markup it wrote itself. The page's policy
gains `frame-src 'self'` for the chapter's frame. The cost: only EPUB opens in the
app, so a PDF or a comic keeps its link to Grimmory; a Book's own fonts and any drawing kept as a separate SVG file
are not shown; and the reader scrolls, with no pages to turn.
