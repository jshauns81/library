# The bookcase is Home

**Status:** Accepted. Write actions widened by [ADR 0020](0020-the-hub-acts-as-the-reader.md); its Content Security
Policy narrowed by [ADR 0024](0024-the-first-build-of-listen-narrows-earlier-decisions.md).

Home is one bookcase. It replaces the sectioned Home of [ADR 0005](0005-series-first.md) and widens the write actions
of [ADR 0015](0015-match-answers-write-to-the-hub.md). Series first still holds: the case never lists the whole
library.

## What stands on the case

- One shelf for each live Series, in Reading order. A Series is live while a Book in it is being read, is on its way,
  is being looked for or has failed, or while an unfinished Series was touched in the last 120 days. It leaves when it
  is finished or has gone quiet.
- One shared shelf for live Books outside a live Series.
- The pile of finished Books under the dragon. The page receives the newest 600 and the exact count.
- How a Book sits is its state. The Book being read faces out with a ribbon at the Reader's place and direct Listen and
  Read links. Books that are here are spines. Finished Books are quiet. A Book being looked for is a dashed outline, a
  download is an outline that fills, an unreleased Book is an empty slot with a date, and a failed Book carries an
  ember. A Book with one Format shows an empty sleeve for the other.
- Long shelves fold around the Reader's place into bundles that open on a tap.

Service health is one small dot for Admins. The page that was Home stays at `/workshop`, unlinked, for Service and
Journey detail. Series and Book pages stay reachable. The Weave is reached from a Book on the case through
**Connected series**.

## How the page is built

The server sends one JSON read model (`GET /api/case`, also embedded in the page). A hand-written script stands the
Books up, because fitting spines to a shelf needs measuring in the browser. This keeps
[ADR 0003](0003-go-stdlib-no-frontend-build.md): no build step, no framework, embedded assets. The content security
policy still forbids inline script and style; the script sets custom properties through the style object. The page
fonts are embedded and served by the hub, so `font-src 'self'` is the only policy change. Without JavaScript the page
lists the Books being read with their Listen and Read links.

## Search is the empty shelf

Typing searches the case first. A Series already on the case lights its own shelf. Otherwise an Admin's query goes to
Hardcover (`GET /api/find`): the best Series arrives as a temporary shelf, with Books already in the library shown as
here and missing Books offered with a plus. When no Series fits, matching Books are offered singly. Ownership on a
visiting shelf comes from a title-and-author index of the library catalogues kept in memory. It is display evidence
only and never becomes a Match.

BL Catalog, when `BL_CATALOG_URL` is set, is the authority for Warhammer: it names a shelf, numbers its Books, and
places loose Books on the shelf of their Series. Lookups run in the background and are cached in memory, so the page
never waits on them.

## Write actions

Admins can ask four things of the case. Each is a same-origin POST with the per-Reader token.

| Action | Effect |
|---|---|
| `POST /case/get` | Asks LazyLibrarian for every missing Format of one Book and starts a search. Asking from a Series shelf also follows that Series. |
| `POST /case/get-series` | Follows a Series, waits for the next library refresh, then asks for each missing novel. |
| `POST /case/retry` | **Try again**: queues and searches the Formats still being looked for. A Format already downloading is left alone. |
| `POST /case/drop` | **I'll find it myself**: tells LazyLibrarian to stop looking for those Formats. |

These reuse the LazyLibrarian commands `addBook`, `queueBook`, `searchBook` and `unqueueBook`. A Book LazyLibrarian
has no record of can be added only when `LAZYLIBRARIAN_BOOK_IDS=hardcover` states that LazyLibrarian names Books by
Hardcover Book ID. Two tied LazyLibrarian records for one Book are refused, as Want this refuses them.

The hub stores nothing new for these actions. LazyLibrarian remains the record of what is being looked for. The hub
only remembers in memory, for minutes, that a request was just made so the page can show it before the next refresh.
Match answers on the case use the existing Match routes.

## Covers

`GET /covers/{book}` serves a cover to any signed-in Reader for a Book the hub already knows. The hub fetches it once,
from Grimmory, then BL Catalog, then Hardcover's image host, then Audiobookshelf, scales a large image down and keeps
it beside the database. A missing cover is remembered for six hours. Until a cover loads, and when none exists, the
page draws one in the style of the Book's shelf.

## Considered options

- Server-rendered shelves were rejected: spine widths, title fitting and folding depend on the width of the screen.
- A table for requests made from the case was rejected. It would duplicate LazyLibrarian's list and add a migration
  while another change set is reshaping Journeys.
- Sending the whole finished history was rejected in favour of a capped pile with an exact count.
