# Book Hoard hub

The hub serves Book Hoard as a single Go binary with SQLite and embedded pages.
The Compose stack uses hub **0.18.0**. Local development requires Go 1.26 or newer.

The hub trusts `X-authentik-username`, `X-authentik-email`, `X-authentik-name` and
pipe-separated `X-authentik-groups` from the Authentik proxy. Pages and APIs require
a username. The healthcheck and static assets are exempt. Pages link each asset as
`/assets/<name>?v=<hash>`, a hash of the embedded bytes. That URL is sent with
`Cache-Control: public, max-age=31536000, immutable`; unversioned or stale-version
requests get `max-age=300`. Keep the hub on the private
SSO network without a published host port. Tiles marked `"admin": true` are visible to
the configured admin group. On the way, Journey timelines and Needs attention
require a signed-in Admin.
LazyLibrarian counts, the Bookdrop queue count and BookBridge adapter details
require that group.

Copy [app/services.example.json](app/services.example.json) for your own tiles. The
embedded example is used when the configured file is absent. The `abs`,
`grimmory`, `lazylibrarian` and `bridge` tile IDs connect tiles to their adapters.
Item links use the tile's public URL, with its LAN URL as a fallback.

Continue shows the viewer's own in-progress audiobooks and ebooks when the service
provides them. Audiobookshelf matches Authentik username, then email, without
regard to case. A username alias in the optional `identity_mappings` object is
used first. Ambiguous matches fall back to recently added books, as do accounts
with no progress. Grimmory supplies recently added Books. Home combines personal progress on one shelf
and places recents in a disclosure when that shelf has Books.

```json
{
  "identity_mappings": {
    "abs": {"example-reader": "example-listener"}
  }
}
```

## Upstreams and storage

See [Hub configuration](../README.md#hub-configuration) for environment variables
and defaults.

Use upstream base URLs that the hub can reach from the SSO network. Include the
deployment path if the service has one, such as `/lazylibrarian`. An empty base URL
disables its adapter. Store credentials in the deployment environment. The hub
never follows API redirects.

- Audiobookshelf 2.38 uses `GET /api/libraries` and
  `GET /api/libraries/{id}/items` for library totals and recent books. It lists
  accounts via `GET /api/users` and reads their book progress via
  `GET /api/users/{id}`. Podcast counts are separate from book counts.
  For Listen it lists, makes and deletes API keys with the admin token
  (`GET`, `POST` and `DELETE /api/api-keys`). With a Reader's own key it calls
  `GET /api/me`, `GET /api/items/{id}?expanded=1`,
  `GET /api/items/{id}/file/{ino}` and `GET` and `PATCH /api/me/progress/{id}`.
- Grimmory 3.5 uses `POST /api/v1/auth/login` and
  `GET /api/v1/books/page?sort=-addedOn&size=6`. The book API returns progress for
  the credential's own account. The hub uses book totals, recently added Books,
  and catalogue metadata for Matches. The optional `GET /api/v1/bookdrop/notification`
  and `GET /api/v1/bookdrop/files` feeds supply the Bookdrop queue count and pending files.
  Give the Service account access to the libraries whose Books
  should appear in the household view. A server in OIDC-only mode allows local
  password login for admin accounts only.
- LazyLibrarian uses `GET /api?cmd=getAllBooks` filtered by `status` and
  `audiostatus` for each of Wanted and Snatched. A Book is counted once per badge
  even if both Formats have the same status. The hub also uses `getIndex` and
  `getAuthor` for Matches, `getBook` for identifiers, `getHistory` for download
  failures, and `queueBook` for **Want this**.
- BookBridge 7.14 uses `GET /healthcheck` with a 4-second deadline. The badge
  shows health. When Reader progress is configured, the hub reads KoSync positions
  from the authenticated `GET /api/status/progress` dashboard feed.
- Hardcover uses its GraphQL `POST /v1/graphql` endpoint with a bearer token for
  Series search and paged Reading order, including Book identifiers, Positions,
  reader counts, edition ISBNs, and Novella and Omnibus information.
- Syncthing uses `GET /rest/db/status` on the receiving device, then pages through
  `GET /rest/db/need` while a configured folder is syncing. Both use the REST API key.

Each adapter refreshes independently in the background and adds a small amount of
jitter between runs. Health probes run in the background roughly every 20 seconds,
with eight concurrent probes and a 4-second timeout per probe. HTTP status
below 500 counts as reachable for the legacy probes. Dashboard requests use the
in-memory snapshot. A failed refresh or data older than three polling intervals
turns the badge red and displays the last data with a stale timestamp. A restart
loads the saved snapshot as stale until the next successful refresh.

The stack mounts a named volume at `/data`; Docker seeds it from the image, where
`/data` is owned by 99:100 with mode 0700, so no host directory is needed. If you
use a bind mount instead, create it with that owner and mode before deploying.
Switching an existing deployment from a bind mount to the named volume starts with an
empty database: stop the hub, copy `hub.db` (and any `hub.db-wal`/`hub.db-shm`) into
the volume keeping owner 99:100, then start it; or keep the bind mount. SQLite uses WAL and one writer. The database contains household
book metadata, service identities and reading progress, so keep the directory
private.

## Followed series

An administrator can find a series by name on Home and follow it from its reading
order page. Followed series are shared. Starting a Book can also follow its most
specific Hardcover Series. Hardcover lookups are cached and Followed metadata
refreshes daily. Reading progress and manual Read records belong to the signed-in
Reader, including when a Book appears in several Series.

Continue merges a Book's Formats and shows the most recently active Format first.
Audiobookshelf supplies its activity time. For BookBridge, the hub keeps when it
first observed each position change. After a Book is Read, Up next shows the
following Book and its Owned Formats. The Reader sees Arrived once for a newly
Owned Format of a Book in Continue or Up next. Coming uses Hardcover release dates.

A Reading order holds one English Book per Position, the one most read on
Hardcover ([ADR 0018](../docs/adr/0018-one-english-book-per-position.md)). A Book
is English when an edition's ISBN starts 978-0, 978-1 or 979-8 (an ISBN-10
starts 0 or 1), or when it has no ISBN. An Omnibus is hidden when any Position
it names has its own Book or when it names no range, unless the household holds,
wants or is reading it. Translations are hidden everywhere. Series cached by an
earlier release are fetched again.

Matching considers Books in Followed series, in progress or On the way. It uses
Hardcover IDs, ISBNs and ASINs, exact title and author, then normalised title and
full author. Continue asks about an ambiguous copy. The Reader or an Admin can
answer, and Admins can see the evidence and undo an answer on the Book page.
All Book actions use the shared dialog and a server-rendered confirmation.

Book Hoard reads Audiobookshelf's per-user finished state using the configured
admin token. BookBridge positions are enabled when `BOOKBRIDGE_URL` and at least
one username in `BOOKBRIDGE_PROGRESS_READERS` are set. BookBridge usernames must
equal the Readers' single sign-on usernames. The hub lowercases and trims the
list entries and rejects duplicates and empty entries.

Point `BOOKBRIDGE_URL` at the web listener over the private SSO network. Enable
web login and remote auth in BookBridge, match its configured identity header,
and add the hub's SSO address to BookBridge's trusted proxies. See
[BookBridge remote auth](../docs/operations.md#bookbridge-remote-auth).
The hub checks that the dashboard feed requires authentication before reading
saved KoSync positions as the Reader. KOReader handles device synchronization.

An Admin can use **Want this** for one Missing Format of an English Book with an
unambiguous LazyLibrarian Match in a Followed series. Want this, the bookcase's
Get and Get series, and the Keeper never ask for a Book that is not English: Want
this and Get answer with 422, and Get series and the Keeper pass it by. Use the full API key for this action. The auth proxy must
preserve the request Host and set `X-Forwarded-Proto: https` for HTTPS requests
that it forwards over HTTP so the hub can verify the form origin.

## Journeys and Needs attention

On the way shows one card per active Format.
LazyLibrarian reports ebook and audiobook states through `getAllBooks`. Book Hoard
uses cached `getBook` lookups for identifiers. A Snatched Format appears as
Downloading. A Format leaves On the way when it reaches the library or the hub
can no longer observe it in the acquisition services. A later library refresh
can still record its arrival in Grimmory or Audiobookshelf.

- **Bookdrop** uses Grimmory v3.5.1's
  [notification and pending files APIs](https://github.com/grimmory-tools/grimmory/blob/v3.5.1/backend/src/main/java/org/booklore/controller/BookdropFileController.java).
  Grant the local Grimmory account **Access Bookdrop** and set `GRIMMORY_BOOKDROP=true`.
  The permission also lets that account manage Bookdrop in Grimmory. The hub
  reads the pending count and file list. Admins see the count on the Grimmory
  tile. Once the oldest pending file passes `HUB_BOOKDROP_LIMIT` (1 hour by
  default), one Bookdrop queue item in Needs attention links to Grimmory's
  review page. The count includes files without a Journey. If the notification
  endpoint is unavailable, the hub counts the files in the pending list.
  With LazyLibrarian configured, the hub also matches pending files to Journeys
  using Hardcover IDs, ISBNs, or normalized title and author names.
- **Syncing** uses [folder status](https://docs.syncthing.net/rest/db-status-get.html) and
  the [active downloads list](https://docs.syncthing.net/rest/db-need-get.html) on the
  receiving device. The hub requires a unique Book matching the first two
  path components (`Author/Title/`) and a recognizable file extension for its
  Format. Other active transfers appear as a folder-level notice for Admins.
  Transfer paths stay in memory during polling.
- **Audiobook inbox** stays unobserved. Audiobookshelf exposes library items and
  scan operations. The inbox is outside that API.

Failed library and Match refreshes retry after 30 seconds, 60 seconds and 2 minutes,
bounded by their normal interval. A success resets the retry schedule.

Book pages give Readers their read state and links into Services that hold their
Books. Admins can also see acquisition states and the Journey timeline. The
timeline displays relative age with the Reader’s local time, or the hub’s local time without JavaScript.
The exact UTC value is in the time element. On the way and Book pages link
warnings to the Service where an Admin can act. SQLite keeps Journey history
across restarts and expires it 90 days after arrival or after the Format leaves
the observed acquisition stages.

Needs attention lists stages past their wait limits, failures from the latest
LazyLibrarian attempt for a Wanted Format when `getHistory` is accessible, and
ambiguous or failed Matches for Books in Followed series. A failed Match requires
evidence of a possible copy, such as the same Book name and author with conflicting identity
details. Stale or Unavailable Services also appear here. The page links to Books
and the Services where Admins can investigate. On Home, Needs attention appears above Continue when it has items.

### The Keeper

The Keeper runs after each LazyLibrarian poll when `HUB_KEEPER_MODE` is `observe` or `act`. It records each decision
once in the `keeper_decisions` table and logs one line for it. For each Wanted Format it takes these steps in order.

1. `already_held`: the library holds the Format, so LazyLibrarian is told to stop looking (`unqueueBook`). A copy
   counts when it shares an ISBN or ASIN, or has an equal title and a personal author in common. It also counts when
   the title is equal, has three or more words and is not made only of collection words such as "Collected Stories",
   the copy lists three or more contributors or Various, and the wanted record is filed under Various or one of those
   contributors. A library title with a generic subtitle, as in "Title: An Anthology", equals the title alone. A
   Match the hub already has counts only when the wanted record and the copy were both matched on a Hardcover ID, an
   ISBN or ASIN, or a confirmation. The Keeper skips a copy with a Rejected pairing to the Book or a Confirmed match
   to another Book, and it never unqueues a Format an Admin asked for with Want this or from the bookcase.
2. `refile_author`, ebooks only: the ebook has been Wanted longer than `HUB_KEEPER_REFILE_AFTER` and LazyLibrarian's
   history shows no Snatched or Processed attempt. The title needs two words and ten letters, otherwise the result is
   `no_route` with `title_too_generic`. The Keeper searches the source for the title (`searchItem`) and reads the
   author text in front of the title in each ebook result. A result with more words after the title is another Book.
   Results count once for each name and size. One result under the record's author alone ends the Refile
   (`current_author_listed`). Two results under exactly Various or Various authors choose Various. Otherwise two
   results under the same personal name choose it when no other name has two. A lead that is the Book's Series, or
   holds a title word or an uploader's tag, is no name. A personal name must be an author in LazyLibrarian's index,
   compared without case, punctuation or word order, or one whose `findAuthorID` record has an author link ending in
   the name (`author_unconfirmed` otherwise). An author LazyLibrarian has is used as it is. A new one is added without
   Books and paused, and the Book moves (`moveBook`) and is searched for (`searchBook`) only after the index shows the
   author Paused. If `addAuthor` reports an author it already had, the Refile stops with `author_exists` and that
   author is left alone.
3. `gave_up`: the Format has been Wanted longer than `HUB_KEEPER_GIVE_UP_AFTER`, the library does not hold it, and
   for an ebook a Refile was tried or had no route. The Journey becomes Failed with the reason `not_found_anywhere`.
   LazyLibrarian is not changed. A Format that is found, fails and becomes Wanted again starts a new wait.

`fetch_next` is separate. When a Reader is more than 5% into a Book of a Followed series and has not finished it, the
Keeper wants each Missing Format of the next numbered Book, through the same path as Want this. The next numbered
Book is the novel at the lowest whole Position after the Reader's Book, so a Reader in Book 1 or in a Book at 1.5
gets Book 2. An Omnibus, a Novella, a short story and a Book at a fractional Position are never the next Book. When
several Books share that Position the Keeper takes one that already has a Match, or else the first in the Reading
order. It wants nothing when the Reader's Book has no Position, when no later numbered novel exists or when that
novel is not released yet. It asks once for a Book and Format. It does not want a Format the library catalogues hold,
one it unqueued as `already_held`, or one an Admin let go with **I'll find it myself**.

A Refile's detail tracks an author it adds: `adding=<name>` before `addAuthor`, `added=<id>` after it and
`paused=<id>` once the index shows the author Paused. At the start of every pass, in every mode including `off`, the
Keeper pauses each added author that is not confirmed as Paused. It finds an author whose ID never arrived by name,
for up to a day. Each such pause logs one line and stores a `pause_author` row.

A read a Refile needs can fail: the source search, the author lookup or one of LazyLibrarian's lists. The Refile is
then `waiting` with `source_unavailable` and tries again after 30 minutes, doubling up to 12 hours. After six
failures it is `no_route`. One pass searches the source for two Books, sends at most five writes to LazyLibrarian
and starts nothing new after 60 seconds, or as soon as an Admin's request waits for LazyLibrarian. The rest waits
for the next pass.

An Admin answers the Keeper from the bookcase, in every Keeper mode. A Book the Keeper gave up on shows there as
failed. **Try again** (`POST /case/retry`) queues and searches each Format still Wanted, clears the gave-up mark and
restarts the wait before the Keeper may give up again. **I'll find it myself** (`POST /case/drop`) tells
LazyLibrarian to stop, ends the Journey and settles the Keeper's `fetch_next` decision for the Format as
`dismissed`. A Book asked for with `POST /case/get` or `/case/get-series` is an Admin's request, as Want this is.
A Format the Keeper unqueued as `already_held` shows on the case as here while the library lists that copy.

## HTTP endpoints

| Endpoint | Response |
|---|---|
| `GET /` | The bookcase. The page redraws from `/api/case` every minute |
| `GET /api/case` | The bookcase read model: live shelves, their Books and the finished pile |
| `GET /api/find?q=` | Admin search of Hardcover for a Series or Book to bring to the case. With `&book=1` it skips Series and returns up to eight English Books, most read first |
| `GET /covers/{book}` | A cover for a Book the hub knows, fetched once and kept beside the database |
| `GET /api/listen` | Whether Listen is on, the signed-in Reader and a Reader token. The page asks again after a 403. This and every other GET under `/api/listen` answers 403 `cross_site` when `Sec-Fetch-Site` is `cross-site` |
| `GET /api/listen/{item}` | What the player needs for one audiobook: chapters, length, the Reader's place, the stream's state (`ready`, `joining`, `unsupported` or `failed`, with a `reason` for the last two) and `now`, the hub's clock in milliseconds since the epoch |
| `GET /api/listen/{item}/stream?v=` | The audio as one file, whole or one byte range. 409 `changed` when the files behind `v` have changed, 503 `joining` with `Retry-After: 2` while a join runs, 429 `busy` with `Retry-After: 5` when the Reader has 6 streams open or the hub 32. A stream that moves no byte for 60 seconds is ended, and the page asks again from where it stopped |
| `POST /api/listen/{item}/progress` | Saves the Reader's place to Audiobookshelf as the Reader. Form fields `position`, `duration`, `finished` and either `age` (whole milliseconds between recording the place and sending it, measured on the device) or `at` (the device's time in milliseconds, held to the hub's). With `age` the hub ignores `at`. The place is kept from Audiobookshelf instead, and answered `applied: false`, only when Audiobookshelf took its own more than 5 seconds after this one was recorded and the two are more than 1 second apart. A place within 1 second of the start, not marked finished, is never written to a finished Book |
| `GET /trial`, `GET /api/trial?standalone=0\|1` | The sign-in trial page and its check ([the trial on a phone](../docs/trial-on-a-phone.md)). Nothing links to it |
| `POST /case/get`, `/case/get-series`, `/case/retry`, `/case/drop` | Admin requests to LazyLibrarian from the case ([ADR 0016](../docs/adr/0016-the-bookcase-is-home.md)). Retry and drop also settle the Keeper's records ([ADR 0017](../docs/adr/0017-the-keeper-writes-to-lazylibrarian.md)) |
| `GET /workshop` | The earlier Home with Service tiles, Journeys and Needs attention. Nothing links to it |
| `GET /series/search` | Administrator search for a series to follow |
| `GET /series/{id}`, `GET /series/{id}/books/{bookId}` | Reading order and book detail |
| `GET /books/reading/{service}/{itemId}` | Visible library copy |
| `GET /books/catalog/{bookId}` | Hardcover Book with reading activity outside a Followed series |
| `GET/POST /matches/{service}/{itemId}/{bookId}` | Match answer or Admin Undo confirmation and submission |
| `GET /books/acquisition/{key}` | Admin-only Book detail for a tracked Journey outside a Followed series |
| `POST /series/{id}`, `POST /series/{id}/books/{bookId}` | Follow or unfollow, Mark as read or unread, and Want this for one Format |
| `GET /api/continue` | Visible library sections with personal progress or household recents |
| `GET /api/services` | Visible service tiles with counts, health and freshness |
| `GET /api/status` | Legacy viewer and visible tile-probe statuses |
| `GET /healthz` | Hub liveness, also checked by `library-hub healthcheck` |

The dashboard JSON includes `updated_at` where freshness is tracked, with
`stale_since` and a sanitized error code when applicable. Authentik identity
headers are evaluated per request. Responses use `Cache-Control: no-store` and `Referrer-Policy: no-referrer`. Service health
probes treat a redirect as reachable and stop at that response.

The footer and startup log show the build version. Adapter failures log a
sanitised code and HTTP status when available. Admins see recovery hints in
Needs attention for failed Services and Bookdrop, Syncthing, Hardcover and
BookBridge progress checks.

## Code map

- `cmd/library-hub` reads process configuration and starts the HTTP server.
- `app` wires the Services and workers together. It contains HTTP routes, Reader
  identity, the POST guard, and the view models and embedded assets.
- `adapters` translates Service APIs into the hub's shared catalogue, progress
  and observation data.
- `app/bookcase*.go`, `app/case.html` and `app/assets/case.*` are the bookcase: the read model, its routes and
  cover cache, the BL Catalog step, and the page. `scripts/bookcase-click-test.js` drives it in a headless browser.
- `app/listen.go`, `app/listen_routes.go` and `app/listen_stream.go` are Listen on the hub's side: a Reader's
  Audiobookshelf key, the routes under `/api/listen`, and the stream with its `joined` folder beside the database.
  `app/vault.go` seals what the hub keeps to act as a Reader, and `store/credentials.go` holds the sealed rows.
- `adapters/abs_reader.go` calls Audiobookshelf as one Reader and makes and deletes their key.
  `adapters/mp3join.go` joins several MP3 files into one without decoding them.
- `app/assets/listen.js` and `listen.css` are the player. `app/assets/saved.js` is Save for offline, and
  `app/assets/sw-saved.js` is the part of the service worker that answers for a Saved Book.
  `scripts/listen-click-test.js` drives them against `scripts/listen-stand-in.js`.
- `app/assets/app.webmanifest`, `app/assets/shell.js` and `app/assets/sw.js` are the installable app: the manifest,
  the script that registers the service worker and tells it who is signed in, and the service worker that keeps the
  bookcase and clears a device for a different Reader. `scripts/shell-check.js` checks them. `app/trial_routes.go`, `app/trial.html` and
  `app/assets/trial.*` are the sign-in trial page.
- `match` classifies file extensions and resolves Book identity for Followed
  series, Journeys, Bookdrop and Syncthing. It also holds the Keeper's rules for a
  copy the library holds and for the author a source lists.
- `poll` schedules refreshes, probes Service health, tracks snapshot freshness
  and runs the Bookdrop and Syncthing observers.
- `store` owns SQLite and its transactions for snapshots, Followed series,
  Matches, Read records, Journeys and Keeper decisions. The legacy `book_journeys.kind` column
  stores Format and the persisted `inbox` stage labels Bookdrop for ebooks.

## Local checks and release

From the repository root, try the image with synthetic identity headers. The
hub process defaults to trusting only `127.0.0.1` and `::1`. This smoke run
publishes the port on host loopback and uses `HUB_ALLOW_ANY_PEER=true` because
Docker may forward requests from a non-loopback peer inside the container.
Expect a warning at startup and in the Admin’s Needs attention. In a deployment,
leave `HUB_ALLOW_ANY_PEER` disabled and set the sign-in proxy’s address or CIDR.

```sh
docker build --build-arg VERSION=0.18.0 -t library-hub:0.18.0 hub/
docker run -d --rm --name library-hub-smoke --read-only --cap-drop=ALL \
  --security-opt=no-new-privileges:true --tmpfs /tmp:rw,noexec,nosuid,nodev \
  -e HUB_ALLOW_ANY_PEER=true -v /data -p 127.0.0.1:8080:8080 library-hub:0.18.0
curl -sS -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8080/ # expect 401
curl -fsS -H 'X-authentik-username: test-reader' http://127.0.0.1:8080/
curl -fsS -H 'X-authentik-username: test-admin' \
  -H 'X-authentik-groups: readers|authentik Admins' http://127.0.0.1:8080/api/services
docker exec library-hub-smoke /library-hub healthcheck
docker logs library-hub-smoke
docker stop library-hub-smoke
```

Run `go test -race ./...` and `go vet ./...` from `hub/`. After merging a release,
an annotated `vX.Y.Z` tag publishes `ghcr.io/<owner>/library-hub:X.Y.Z` (and `X.Y`). Deploy
by pinning the published tag and digest in `stack/compose.yaml` and redeploying the `books` stack.
