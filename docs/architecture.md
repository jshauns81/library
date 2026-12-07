# Architecture

```
browser ──https──▶ Cloudflare tunnel ──▶ Authentik (proxy outpost) ──SSO network──▶ library-hub      (HUB_HOST)
                                                                     ├──────────────▶ BookBridge      (BRIDGE_HOST)
                                                                     └──────────────▶ seedbox-relay ──https──▶ hosted LazyLibrarian / Prowlarr / Deluge
browser ──https──▶ Cloudflare tunnel ──▶ Grimmory        (READER_HOST, native OIDC with Authentik)
browser ──https──▶ Cloudflare tunnel ──▶ Audiobookshelf  (AUDIO_HOST, native OIDC with Authentik)
Kindle (KOReader) ──LAN──▶ BookBridge KOSync port 5758
```

| Host | Gate | How sign-in works |
|---|---|---|
| `HUB_HOST` | Authentik proxy app `library` (Family) | one Authentik sign-in; hub reads `X-authentik-*` |
| `READER_HOST` | Grimmory's own login + OIDC app `grimmory` (Family) | OIDC sign-in button; links existing local users by email |
| `AUDIO_HOST` | Audiobookshelf's own login + OIDC | unchanged; mobile apps keep this address |
| `BRIDGE_HOST` | Authentik proxy app `bookbridge` (admins) | BookBridge trusts `X-authentik-username` from `SSO_PROXY_IP/32` and, when hub progress is enabled, `SSO_HUB_IP/32` |
| `SEEDBOX_PUBLIC_HOST` | Authentik proxy app `seedbox` (admins) | Authentik injects LazyLibrarian basic auth; Prowlarr/Deluge keep their own logins |

Cloudflare: one tunnel route + proxied CNAME per host. Proxied hosts point at the Authentik server port; Grimmory points
straight at Grimmory. Each host also gets a self-hosted Access app with a **bypass / everyone** policy, so Authentik (or
the app's OIDC) is the only real gate.

Why the private SSO network: BookBridge and the hub trust identity headers. The hub publishes no port at all, and
BookBridge accepts the header from the auth proxy's fixed SSO address and, for Reader progress, the hub's fixed SSO
address. A header sent from the LAN to BookBridge's published port is rejected and logged.

## Repo map

- `stack/compose.yaml`: the `books` Dockhand stack (Grimmory, MariaDB, Audiobookshelf, BookBridge, hub, SSO network).
- `relay/`: the `seedbox-relay` stack (nginx template; `SEEDBOX_HOST` is substituted at container start).
- `hub/`: the hub image source.
- `authentik/`: idempotent provider/app setup.
- `e2e/`: a test stack with every Service and synthetic Books, used to photograph each screen.
- `scripts/`: the leak scan, headless-browser checks of the bookcase, player, reader, Readers page, Sharing, Notices
  and app shell, and the post-release live check.
- `.github/workflows/`: CI on GitHub-hosted runners and the release that publishes the image.
- `docs/operations.md`: settings that live inside app databases, verification commands and gotchas.


## Hub packages

`hub/app` owns the HTTP boundary and wires the background jobs. The request
handler checks proxy identity and verifies the origin and Reader token before
dispatching any POST. Page rendering derives the Continue links from Matches
using a separate copy of the view data.

`hub/poll` owns scheduling, probes, cached snapshot freshness and Journey
observers. Adapter refreshes call a persistence function supplied at startup.
For LazyLibrarian that function asks `hub/store` to record the snapshot and its
Journey changes in one SQLite transaction. The store also owns migrations,
the series cache, Matches and Read records.

The Services normalize their wire data in `hub/adapters`. `hub/match` shares the
extension table and Book identity rules across catalogue and Journey matching.
The resolver prefers Hardcover ID, then ISBN or ASIN, then title with full
author name. It can use a surname with the title when one of the names is
incomplete. Ties at the strongest tier stay unresolved. A conflicting
Hardcover ID rules out the candidate across metadata records, and an ISBN or
ASIN conflict prevents a fallback to title and author. Syncthing uses the title
and unordered author words from the transfer path. A surname-only folder needs
a unique match with the same title and Format. Bookdrop can also supply
identifiers.

When Ollama is configured, the series refresh queues unresolved library copies in SQLite. Candidates come from
Followed series and Hardcover lookups near the copy. A separate worker caches normalised Book embeddings by model
and text hash, ranks candidates by cosine similarity, and asks Ollama about up to four Books. The chat request
carries Book metadata and uses list positions for choices. SQLite also holds cached answers and the Proposal log.
Reader identities are recorded only on answer events. If the host is unavailable for 24 hours, the worker releases
waiting copies to the rule questions.

An automatic Match requires full author agreement, a shared Series with the same Position, and a comparable length.
Audiobook durations must be within 15% of a known duration and ebook page counts within 25% of a known count.
When both comparisons are available, both must pass. Conflicting identifiers block automatic acceptance. Undo
blocks automatic acceptance of that pairing on later refreshes, and a Reader can still settle it from Continue.

### The Keeper

The Keeper runs inside the LazyLibrarian poll, after the snapshot is saved and while the poll still holds the
LazyLibrarian slot that Want this takes ([ADR 0017](adr/0017-the-keeper-writes-to-lazylibrarian.md)). For each Wanted
Format it first asks whether the library holds a copy, using the Grimmory and Audiobookshelf catalogues from the last
Match refresh and the Matches that rest on an identifier or a confirmation. It then considers a Refile for an ebook,
and last whether to give up. A second step wants the next Book for a Reader who is part-way through a Book of a
Followed series. Every decision is a row in the `keeper_decisions` table, keyed by Book, Format and action. In act
mode the row is saved before the first write, so no action repeats after a restart. A pass begins by pausing any
author an earlier Refile added and did not confirm as Paused, which it does in every mode. How much one pass may do is in
[operations](operations.md#the-keeper).
`book_journeys.origin` records whether an Admin or the Keeper queued a Journey.

The Keeper decides nothing about a Wanted Format until Grimmory and Audiobookshelf have each loaded their
catalogue in the last three hours. For each Wanted Format it takes these steps in order.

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

The bookcase's requests take the same slot and write the same records. A Book asked for from the case carries the
Admin origin, as Want this does, so the Keeper never unqueues it. Try again clears the Keeper's gave-up mark and
restarts its wait. I'll find it myself hides the Journey and settles the `fetch_next` decision, so the Keeper does
not want the Format again. A whole Series asked for from the case takes the slot for one Book at a time, and the
poll and the Keeper take their turn between Books. The case reads a Journey the Keeper gave up on as failed and a
Format it unqueued as held as here.

## Listen and the installable app

```
player on the bookcase ──https──▶ tunnel ──▶ sign-on proxy ──SSO network──▶ library-hub ──as the Reader──▶ Audiobookshelf
   │                                                                          ├─ reader_credentials: sealed keys, in HUB_DB
   └─ service worker: bookcase, assets, covers, Saved Books                   └─ joined/: joined MP3 files, beside HUB_DB
```

Audio takes a new path. The page asks only the hub, and the hub asks Audiobookshelf with the Reader's own key, so
Audiobookshelf applies that Reader's library access and keeps their progress
([ADR 0020](adr/0020-the-hub-acts-as-the-reader.md)). The older path, a link that opens Audiobookshelf at
`AUDIO_HOST`, stays as the fallback ([ADR 0024](adr/0024-the-first-build-of-listen-narrows-earlier-decisions.md)).
Read takes the same shape through Grimmory for a Reader the hub has set up ([the family app](#the-family-app)); for
everyone else it still opens Grimmory at `READER_HOST`.

The routes are `GET /api/listen`, `GET /api/listen/{item}`, its `/stream` and `POST .../progress`; their answers and
error codes are in the [hub's endpoint table](../hub/README.md#http-endpoints).

A Book that Audiobookshelf refuses the Reader answers 404, the same as one that does not exist. A GET under
`/api/listen` can make a key or start a join, so one whose `Sec-Fetch-Site` header says `cross-site` answers 403
`cross_site`; a request with no such header is let in. The stream carries a
version made from each file's ID, size and modification time. A request for an older version answers 409, and the
page starts again from the current files. The server's 10-second write limit does not apply to the stream. Its limit starts again with every write, so a
stream lasts as long as the Book but ends when the page takes no byte for 60 seconds. A fetch from Audiobookshelf
ends the same way when Audiobookshelf sends nothing for 60 seconds, in a relayed stream and in a join, where a quiet
connection would otherwise hold every later join. Streams per Reader and per hub are capped; the numbers are
under [Stream limits](operations.md#listen-and-the-installable-app).

**Which place wins.** The page sends each place with its age: the milliseconds between recording it and sending it,
counted on the device. The hub takes the age from its own clock, so a device whose clock is wrong changes nothing.
A page that sends no age sends its own time, which the hub holds to its clock. Audiobookshelf's place is kept only
when Audiobookshelf took it more than 5 seconds after the device recorded its own and the two are more than 1 second
apart. The 5 seconds cover the clocks of the hub and Audiobookshelf and two saves made a moment apart. A place within
1 second of the start is never written to a finished Book unless it is sent as finished: opening a finished Book
must not start it again. The manifest carries the hub's clock as `now`, so the page can put its own times beside
Audiobookshelf's.

**Sealed credentials.** The `reader_credentials` table has one row for each Reader and Service: the Reader's sign-on
username in lower case, the Service (`abs` today), the Service's user ID, the key's ID there, the sealed key and two
times. The key is sealed with AES-256-GCM under a key derived from `HUB_SECRET_KEY`, which is never stored or logged.
The Reader, Service and user ID are bound into the seal, so a row copied to another Reader does not open. The hub
makes a key on a Reader's first Listen with its admin token, one request at a time for each Reader, and keeps it only
after Audiobookshelf confirms whose it is. When Audiobookshelf refuses a stored key, the hub drops it, makes another
and repeats the call once. A stored key is used only while its user ID is the one the Reader matches now, which the
hub looks up again every five minutes; otherwise it is dropped, removed in Audiobookshelf and made for the right
user. Without `HUB_SECRET_KEY` none of this runs and the routes under `/api/listen/` answer 503.

**Joining.** A Book held as several MP3 files of one sample rate is joined in the background: each file's tags and
length header are dropped, the frames are written in order, and one new length header with a seek table goes in
front. The files are read one at a time as the Reader and never held in memory. Until the join is done the page asks
again every two seconds. The result lives in `joined/` beside the database, as covers do, and is cleared by age and
total size. A file sent in the last five minutes is being played and is never cleared to make room; while a file is
sent it is marked as used once a minute. Joins run one at a time, and at most four run or wait: one more, or one
that finds no room it may take, answers `failed` with the reason `busy` and is tried when the page next asks.
Nothing about a join is stored in SQLite. A joined file is built with the key of the Reader who first asked and
sent to any Reader Audiobookshelf lets open the Book; on Audiobookshelf 2.38.0 a user with the download permission
off is still served `GET /api/items/{id}/file/{ino}` (only the `/download` routes refuse them), so the hub has no
per-Reader refusal on that route to repeat before it sends a joined file.

**The service worker.** `/assets/sw.js` is served without a session and is allowed to control the whole site. It
keeps, in the browser's Cache Storage on that device:

- versioned assets, for good, and the page fonts;
- up to 900 covers, each answered from the kept copy and fetched again behind it;
- the bookcase page, used only when the network fails. A redirect to the sign-on is passed to the browser untouched;
- each Saved Book, as 4 MiB pieces with a marker written once every piece is there. A request for that Book's stream
  is answered from the pieces, whole or as one range of at most 8 MiB.

Apart from a Saved Book's stream it never handles `/api/*`, a POST, or any page but the bookcase. The page keeps the
record of each save in IndexedDB, and each Book's place and the chosen speed in local storage under the Reader's
name, so a place one Reader has not sent yet is never sent as another. A different Reader signing in on the device
clears the caches and every Saved Book. The hub keeps nothing about a device.

What is still untried on a real phone is listed under [the phone trial](operations.md#listen-and-the-installable-app).

## The family app

```
Readers page, Sharing page, bookcase ──▶ library-hub ──admin token──────▶ sign-on API        (Join requests, Approve)
                                          ├──admin logins─────────────▶ Audiobookshelf, Grimmory, BookBridge
                                          │                              (users, Personal libraries, tags, Share libraries)
reader on the bookcase ──────────────────▶├──as the Reader────────────▶ Grimmory            (an EPUB's files, the place)
installed app on a phone ◀── push service ◀┘  Notices, encrypted for the device
```

Four parts are built and not released. Each is nil in the server while its settings are missing. Its routes then
answer 404, and for Read 503 `off` ([what switches each on](operations.md#the-family-app)). Their routes are in the
[hub's endpoint table](../hub/README.md#http-endpoints).

**Join requests and Approve** ([ADR 0019](adr/0019-readers-ask-to-join.md)). Once a minute the hub asks the sign-on
for people who are not active, lie under `HUB_JOIN_PATH` and carry the mark `book_hoard_join = confirmed`, and
keeps each as a row in `readers` with the state `asked`. A gate in front of every route shows a person who is not
`ready` the setup page and refuses everything else. An Admin, and a person with no row whom Audiobookshelf lists
under their username or a mapped name, pass it. Approve is a list of steps kept in `reader_steps`, run in order by
one worker, each safe to repeat; a step ends `done`, `failed` or `choice`, where the Admin must say whether an
account that was found is the person's own. The sign-in is switched on as the last step before `ready`. Every step
that runs leaves a row in `provisioning_log`. The logins made for a Reader are sealed in `reader_credentials`, as
Listen's keys are: the Service is `abs`, `grimmory` or `bridge`.

**Sharing** ([ADR 0020](adr/0020-the-hub-acts-as-the-reader.md),
[ADR 0023](adr/0023-a-shared-ebook-is-a-share-library.md)). `shares` holds what an Admin gave, or an ask earned, and
`share_items` the state of each household copy it opens. A sharing pass makes the Services agree with those tables.
It runs after every change and on the library interval, one at a time, and a pass with nothing to change only reads.
It lists every library into `library_copies`, and shares only from the libraries in `household_libraries`. In
Audiobookshelf every Book carries an opaque tag for its library and one for each Reader it is Shared with alone,
made from `HUB_SECRET_KEY`, and a Reader's user is allowed exactly their tags; tags are written before a user is
changed. In Grimmory a Shared Book or Series is a Share library (`share_libraries`) assigned to the Reader, and
`assigned_libraries` records what the hub assigned, which is all it ever takes away. A library that held Books and
lists none is not believed for two minutes. The bookcase is built with the hub's own accounts, so for a Reader with
a row in `readers` the hub draws only the copies in their Personal library and those Shared with them; an Admin and
a Reader with no row see what they always did.

**Asking.** `POST /case/ask` and `/case/ask-series` send a Reader's request to LazyLibrarian through the path Get it
uses and keep a row in `book_asks`. A pass shares a Format that arrived after the ask with the Reader who asked. A
Format the household held before the ask stays an ask, listed on the Sharing page. `reader_follows` holds the Series
on a Reader's own case.

**Notices.** `notices` holds one row for each piece of news, for a Reader or for the Admins together, unique by
kind and subject: `book_here`, `shared`, `ready`, `join_request` and `ask_waiting`. With `HUB_PUSH_SUBJECT` set, a
device that asked is a row in `push_subscriptions`, and each Notice is encrypted for the device and handed to its
browser's push service, signed with a key made from `HUB_SECRET_KEY`. The hub sends only to the push services it
names, over https, and follows no redirect. The service worker shows what arrives.

**Read** ([ADR 0025](adr/0025-read-is-the-hubs-own-reader.md)). The page asks the hub for a Book by the household's
Grimmory record. The hub first checks its own tables: a Reader with a row opens only a copy on their bookcase, and a
Shared Book as their own second record of it. It then signs in to Grimmory with the Reader's sealed login, asks for
the EPUB's list of files, and serves one file at a time under `/api/read/{record}/file/`: a chapter rebuilt from an
allow-list, a stylesheet with everything that fetches taken out, or an image as it is. A font, a script and an SVG
file are never served. A chapter is sent with a policy of its own that sandboxes it without scripts, and shown in a
frame. The Reader's place is saved to Grimmory by the rule Listen uses for which place wins. A Saved ebook is every
file of the Book in the browser's Cache Storage, answered by the service worker. Nothing about Read is stored in
SQLite.
