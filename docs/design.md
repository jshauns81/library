# Hub design

Agreed 2026-11-28. The hub is the single signed-in entry page for the book stack. "Connected" means one book can be
followed through every service, from wanted to downloaded to synced to shelved to read, with per-service health and
counts underneath.

## Just works (agreed 2026-11-29)

The hub is for reading, not for managing Services. For every Book a Reader is reading or listening to, it is never
silently wrong: it knows the answer, or it asks once and remembers the reply.

Continue, Up next, Arrived, Coming and Needs attention were Home's sections when this was agreed. Since 0.15 they
live on the Workshop at `/workshop`, and Home is the bookcase ([ADR 0016](adr/0016-the-bookcase-is-home.md)). The
rules below still hold there.

- **Continue** shows one card per Book across both Formats. The headline is the Format updated most recently ("Kindle ·
  43% · about 10 min ago"), with the other Format beneath. The main button opens the Audiobookshelf player when an
  audiobook is Owned, otherwise Grimmory. The newest card is large; other Books in progress are compact. Activity time
  comes from Audiobookshelf's `lastUpdate`, or from when the hub first observed a BookBridge position change.
- **Up next** replaces a card when its Book becomes Read in any Format ([ADR 0009](adr/0009-read-state-sources.md)),
  showing the next Book in the same Series. Readers never see a prompt to find a Missing Format; Admins get one Want
  this for the Up next Book only.
- **Arrived** tells a Reader once when a Format of a Book they are reading or have Up next becomes Owned. **Coming**
  shows a new or upcoming Book in a Followed series near its release. Nothing else appears for Readers. Needs
  attention stays Admin-only and lists only broken things.
- **Matching** strips series prefixes and numbering ("The Horus Heresy 01 –", "Book One", "#3"), "(Unabridged)" and
  similar tags, subtitles after a colon and narrator credits before comparing titles, and uses the Hardcover Series as
  the candidate set. What the rules cannot settle becomes a Proposal for the local model
  ([ADR 0013](adr/0013-local-model-proposes.md)). What neither settles becomes one question on the Continue card;
  the card keeps showing the Format the hub is sure of. Answers become Confirmed Matches or Rejected pairings
  ([ADR 0012](adr/0012-confirmed-match-outranks-evidence.md)). Book pages show Admins how each Match was made, with
  Undo.
- **Following** happens when a Reader starts a Book, for its most specific Series
  ([ADR 0014](adr/0014-auto-follow-most-specific-series.md)). A Series that numbers the Book at the same Position as
  a larger one is a renumbered copy and is skipped ([ADR 0018](adr/0018-one-english-book-per-position.md)).
- **Kindle** progress comes from KOReader through BookBridge. The supported route onto the e-reader is BookBridge's
  sync plugin from Grimmory, because BookBridge pairs KOReader documents automatically only by exact file hash.
  Showing e-reader Books BookBridge has not paired waits until BookBridge exposes them.
- **Weave**: Book and Series pages draw each Series through the Book as a line and each Book as a stop, with crossing
  Series one step out drawn faintly. Tapping a stop opens that Book's page. It is server-rendered SVG built from
  Hardcover membership and Positions ([ADR 0003](adr/0003-go-stdlib-no-frontend-build.md)).
- The model host may be switched off. The hub queues model work and retries; Readers see no error, and the Services
  tile shows its health. The model receives only Book data. Proposals, evidence, model reasons and answers are logged
  and exportable by Admins for rule reviews in development sessions.

## Backend

- Go, standard-library `net/http`, pure-Go SQLite (`modernc.org/sqlite`, no cgo). Distroless static image running
  as uid 99 / gid 100, with the healthcheck built into the binary (`library-hub healthcheck`). It publishes no host
  port; only the auth proxy reaches it over the private SSO network.
- **0.2.0 ported the Python hub to Go.** It kept the `X-authentik-*` header handling, the `services.json`
  format, `/`, `/api/status`, `/healthz` and the health probes.
- Adapters cover Grimmory, Audiobookshelf, BookBridge, LazyLibrarian and Hardcover. Version 0.8.0 added
  optional Bookdrop and Syncthing observation. Deluge and Prowlarr stay links only.
- The server polls on a schedule and caches the results. LazyLibrarian, Bookdrop and Syncthing poll every 30 s and
  library Matches refresh every 5 min by default. Failed library refreshes and Match refreshes retry with a short
  backoff, bounded by their normal schedule.
  The page refreshes from that cache. API keys stay in the stack env and never reach the browser. Responses are
  filtered by the viewer's groups.
- Matching the same Book across Services uses Hardcover ID first, then ISBN or ASIN, then normalized title and full
  author name. A surname can be used when one name is incomplete. Normalised titles require full author agreement and rank below exact titles. Confirmed Matches outrank metadata evidence.
- The SQLite database on the hub's `/data` volume holds Journey history for 90 days after arrival or after
  the Format leaves the observed acquisition stages. Manual Read records have no expiry.
- When a service is down, the hub shows its last known data with a "Stale since" marker and a red badge.

## Page

Server-rendered `html/template` with a small amount of hand-written JavaScript, all embedded with `go:embed`. No
frontend build step. Phone-first layout with light and dark palettes, 44 px controls and a reduced-motion loading
indicator.

Series first (decided 2026-11-28): the hub is built around the series the household follows. It never lists or
reconciles the whole library; Grimmory and Audiobookshelf stay the places to browse thousands of books.

**Home is the bookcase** (decided 2026-12-05, [ADR 0016](adr/0016-the-bookcase-is-home.md)): one shelf per live
Series, the Book being read facing out, the finished pile under the dragon, and search as the empty shelf. The ADR
describes what stands on the case and the Admin's requests from it.

**The Workshop** at `/workshop` is the earlier Home, kept for Service and Journey detail. Nothing links to it.
Readers see Continue there; Admins also see Next in your series, On the way, Needs attention and the Service tiles.
Needs attention lists Stuck and Failed Journeys, conflicting identity evidence, ambiguous acquisition Matches, an
overdue Bookdrop queue and Stale or Unavailable Services, with a recovery hint for each.

**Series and Book pages.** Readers see Reading order, Owned Formats, links to Services that hold the Book and their
own read state. Admins also see acquisition states and Journey history. Book pages are reached from the bookcase, a
Series or the Weave.

- Series membership, reading order (fractional positions), and novella/short-story/omnibus flags come from the
  Hardcover API (token in the stack env), cached in SQLite and refreshed daily. LazyLibrarian's API cannot list
  series, their status or stored positions.
- The hub keeps its own **followed** list (admins follow or unfollow on a series page). LazyLibrarian keeps its
  own Active setting for downloading.
- Only books in followed series (plus anything in progress or on the way) are matched across services, by the
  rules under [Backend](#backend).
- Novellas and short stories sit in order as smaller cards, with a "novels only" toggle. A book in several series
  appears in each and shares its state.
- English only ([ADR 0018](adr/0018-one-english-book-per-position.md)): each Position shows one English Book, the
  one most read on Hardcover, and a second unnumbered record of a numbered Book is dropped. A Book with no ISBN
  stays. Translations are hidden everywhere, and no request to LazyLibrarian asks for one.
- An Omnibus is hidden when any Position it names has its own Book or when it names no range. One the household
  holds, wants or is reading stays, labelled with its range, and ownership is tracked independently for the Books
  inside. An Omnibus without an explicit Position sorts after the final Position in its range.
- Reading order is the order the series data gives (normally publication order). Alternative orders come later.
- "Read" combines Audiobookshelf's per-user finished state (admin token), BookBridge positions where available,
  and a per-user **mark as read** stored only in the hub's database. Grimmory exposes read status only to the
  signed-in reader.

**Actions.** Read and unread, Match answers, Undo and Want this share a confirmation dialog with a server-rendered
fallback. Match answers and Undo change the hub's own records. Only Want this sends a write to a Service.
See [ADR 0015](adr/0015-match-answers-write-to-the-hub.md).

**Look.** The design pass shipped with generated typographic covers, a shelf-like Reading order, and light
and dark palettes. The public [screenshots](../README.md#screenshots) show the phone Home, Series and Book pages.

The external `ebook-mover` ships ebooks to Grimmory's Bookdrop after Syncthing lands them. It stages each
`Author/Title/` folder and renames it into Bookdrop for Grimmory to import. Audiobooks pass through Audiobook inbox
before they reach Audiobookshelf.

## Repository and CI

- Public repository under the MIT licence. Hostnames, URLs, the real `services.json` and secrets live only in the
  deployment env. The repo carries examples with reserved placeholder names. Test data is synthetic.
- CI runs on GitHub-hosted runners only, with read-only default permissions and no repository secrets: `go test`,
  `go vet` + `staticcheck`, `docker compose config` for both stacks with `.env.example`, the image build and a
  generic leak scan. Never attach a self-hosted runner to this public repository.
- A version tag (`vX.Y.Z`) publishes the image to GitHub Container Registry using the workflow token, as `X.Y.Z`,
  `X.Y` and `latest`. Deployments pull a pinned tag or follow `latest`. What each release shipped is in
  [CHANGELOG.md](../CHANGELOG.md).

## Family app (agreed 2026-12-06)

The hub becomes the one app the household uses for books. A person signs up, an Admin approves, and from the first
sign-in everything works: no keys, no Service names to learn, no second login.
See [ADR 0019](adr/0019-readers-ask-to-join.md), [ADR 0020](adr/0020-the-hub-acts-as-the-reader.md) and
[ADR 0021](adr/0021-an-installable-web-app-with-its-own-player-and-reader.md).
[ADR 0024](adr/0024-the-first-build-of-listen-narrows-earlier-decisions.md) records where the first build of Listen
departs from them, and [ADR 0025](adr/0025-read-is-the-hubs-own-reader.md) what Read became.

- **Joining.** The sign-on's public page takes a name, any email address and a password, checks the person is not a
  bot, and mails a link to confirm the address. A passkey is offered and can be skipped. The Admins get a Notice and
  open the **Readers** page (`/readers`) to Approve or Decline. A person who already has a sign-on user and no account
  in a Service presses Ask to join in the hub and is set up the same way. A Reader the Services already know goes
  straight to the bookcase, as before. [Join requests and Approve](join-requests.md) has every screen and step.
- **Before Approve** the page names every account Audiobookshelf, Grimmory or BookBridge already holds under the
  person's username or email address, so the Admin sees a taken name first.
- **Approve** runs steps that can each be repeated, in this order: the Audiobookshelf user, the Personal library for
  audiobooks and the key the hub listens with; the Grimmory user with a password nobody types, the Personal library
  for ebooks and the e-reader sync login; the BookBridge reader with those logins; and last, the sign-in is switched
  on and the Reader group added. Audiobookshelf signs a person in by email and Grimmory by username, so nobody can
  sign in to anything until every Service is set. A step that finds an account of the same name stops and asks; the
  Admin links it only if it is that person's own, and the hub never links an admin's account. The page shows each
  step's state in plain words and offers Try again for a step that failed. A Reader is never shown a half-finished
  state: until every step is done they see one "Your library is being set up" page.
- **Decline** removes the sign-on user of a person who asked. After an Approve that stopped it also takes away the
  sign-in, the users and the keys the hub made. An account the Admin linked and a Personal library stay.
- **A Reader's bookcase** stands only Books that are here for them: their Personal library and what is Shared. A new
  Reader starts with an empty case and Find. A Reader who already had a library in Audiobookshelf sees its Books on
  their shelves in Reading order from the first visit.
- **Sharing.** An Admin shares one Book, a Series or a whole library with a Reader, and can switch on everything for
  a Reader. Books are Shared only from household libraries, which an Admin marks on the Sharing page (`/share/`);
  until a library is marked, nothing in it is Shared. Sharing never copies a file. In Audiobookshelf a Shared Book
  carries a tag the Reader's user is allowed. In Grimmory a Shared Book or Series is a Share library
  ([ADR 0023](adr/0023-a-shared-ebook-is-a-share-library.md)); the [sharing trial](../e2e/sharing-trial.md) holds
  the evidence for both Services.
- **Asking for Books.** A Reader the hub has set up, and who is not young, can ask for a Book or a Series from the
  case. The request goes straight to LazyLibrarian, the hub records who asked, and the Book is Shared with them when
  it arrives. It lands in the household library, so the route from the seedbox does not change. Asking opens only
  what arrives after the ask: an ask for a Book the household already holds waits on the Sharing page for an Admin,
  who is told by a Notice. One Reader may have 30 Books asked for that are not here yet, and may ask for 20 in a day.
- **Following** is per Reader. Series an Admin followed before stay theirs.
- **Listen** plays in the app's own player: chapters, speed, a sleep timer, lock-screen and headphone controls, and
  progress saved to Audiobookshelf as the Reader. **Save for offline** keeps the Book on the device and shows the
  space used with Remove.
- **Read** opens an EPUB in the app's own reader and saves the position to Grimmory as the Reader
  ([ADR 0025](adr/0025-read-is-the-hubs-own-reader.md)). Save for offline keeps the Book on the device. Any other
  kind of ebook keeps its link to Grimmory. BookBridge carries the position to e-readers and to the audiobook, so a
  Reader can stop listening and read on from the same place.
- **Notices** are listed on the bookcase and reach a phone that asked to be told: a Book the Reader asked for is
  here, something was Shared with them, their library is ready, and for Admins a new Join request or an ask that
  waits for them.
- **Limits for a young Reader.** Audiobookshelf hides Books marked explicit, and they see only what is Shared. An
  explicit audiobook Shared with them is not put on their bookcase and they get no Notice of it; the Readers page
  says why it is not Shared.

Build order, each step released only when it works end to end with pictures of every screen:

1. A sign-in trial on a real phone's home-screen app. *Built, not run:* the trial page and
   [its instructions](trial-on-a-phone.md) exist, and nobody has run the trial on a phone yet.
2. A test stack with every Service and synthetic Books, where each screen is photographed on a phone and a desktop
   size in both themes. *Built* in `e2e/`.
3. Listen and Save for offline for existing Readers. *Built and in 0.18.0, switched off:* it is turned on with
   `HUB_SECRET_KEY` once the trial in step 1 passes
   ([ADR 0024](adr/0024-the-first-build-of-listen-narrows-earlier-decisions.md)).
4. Join requests, Approve, Personal libraries, Sharing and asking for Books. *Built, not released.* Join requests
   are tried against a stand-in for the sign-on only, and asking was not tried with a real LazyLibrarian or Hardcover
   on the test stack.
5. Notices. *Built, not released.* No real push service or phone has been tried.
6. Read. *Built, not released.* Not tried on a real phone or in Safari.

What switches each of these on, and what is untried, is in [operations](operations.md#the-family-app).

## What's next

- Run [the sign-in trial](trial-on-a-phone.md) on the household's phones. Its result decides whether Listen and Save
  for offline are released as built or wait for a one-time sign-in code, which would need a new ADR.
- With the player on a real phone, try what a desk cannot show: audio with the screen locked, the lock-screen and
  headphone buttons, a Saved Book with no connection, and whether the phone keeps a large Saved Book.
- Try steps 4 to 6 where the test stack cannot: a real sign-on with `authentik/join.py`, a real phone and Safari, a
  real push service, and asking with LazyLibrarian and Hardcover. [Operations](operations.md#what-has-not-been-tried)
  lists them. Until then a household stack leaves Join requests, Sharing and sending Notices to phones off.
- Later: observe Audiobook inbox through a status file, verify Syncing observations with the
   [operations recipe](operations.md#syncthing), show e-reader Books BookBridge has not paired once it exposes them,
   and alternate Reading orders.
