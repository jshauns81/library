# Hub design

Agreed 2026-11-28. The hub is the single signed-in entry page for the book stack. "Connected" means one book can be
followed through every service, from wanted to downloaded to synced to shelved to read, with per-service health and
counts underneath.

## Just works (agreed 2026-11-29)

The hub is for reading, not for managing Services. For every Book a Reader is reading or listening to, it is never
silently wrong: it knows the answer, or it asks once and remembers the reply.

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
  library Matches refresh every 5 min by default. Failed library refreshes and Match refreshes retry after
  30 s, 60 s and 2 min, bounded by their normal schedule.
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

Home is the bookcase (decided 2026-12-05, [ADR 0016](adr/0016-the-bookcase-is-home.md)): one shelf per live Series,
the Book being read facing out, the finished pile under the dragon, and search as the empty shelf. The sections
below describe the earlier Home, which stays at `/workshop`.

Series first (decided 2026-11-28): the hub is built around the series the household follows. It never lists or
reconciles the whole library; Grimmory and Audiobookshelf stay the places to browse thousands of books.

1. **Continue** shows the Reader's own progress, Up next, Arrived and Coming. Household-wide recents are in the
   Recently added disclosure. Arrived is shown once per Reader on a Home visit. Coming uses Hardcover release dates
   from 14 days before today through 60 days after today.
2. **Next in your series** (Admins) links to each Followed series and its first unread Book. Series search lists
   Followed series when the query is empty.
3. **On the way** (Admins) shows the latest observed stage for each active Format. LazyLibrarian supplies Wanted
   and Downloading. A fresh Match in Grimmory or Audiobookshelf records In the library. In 0.8.0, a receiving
   Syncthing folder can show Syncing for a Book whose active transfer uses a recognizable `Author/Title/` path
   and Format. Other transfer activity appears by folder. Grimmory's pending review list can show Bookdrop for
   a matching ebook. Audiobook inbox is outside the Audiobookshelf API and has no observed stage in the hub.
4. **Needs attention** (Admins) moves above Continue when it has items. A compact disclosure groups multiple items.
   Category badges distinguish Journeys past the wait limit (72 hours Wanted, 24 hours Downloading or 1 hour in
   Bookdrop by default),
   failed or rejected LazyLibrarian attempts for Wanted Formats, conflicting identity evidence, ambiguous acquisition
   Matches, and Stale or Unavailable Services.
   One Bookdrop queue item links to Grimmory when the oldest pending file exceeds the Bookdrop wait limit.
   The count covers the entire queue, including files without a Journey.
   Service and observer refresh failures include recovery hints. Existing notifications continue through ntfy.
5. **Services** (Admins) shows health and counts, including Grimmory’s Bookdrop queue.

**Series and Book pages.** Readers see Reading order, Owned Formats, links to Services that hold the Book and their
own read state. Admins also see acquisition states and Journey history. The same Hardcover Book ID is used from
a Followed series, Continue and On the way when a Match exists. Books outside a Followed series use a link from
their visible Home card. Book pages are reached through those cards or a Series.

- Series membership, reading order (fractional positions), and novella/short-story/omnibus flags come from the
  Hardcover API (token in the stack env), cached in SQLite and refreshed daily. LazyLibrarian's API cannot list
  series, their status or stored positions.
- The hub keeps its own **followed** list (admins follow or unfollow on a series page). LazyLibrarian keeps its
  own Active setting for downloading.
- Only books in followed series (plus anything in progress or on the way) are matched across services: Hardcover
  ID first (LazyLibrarian `hc_id`, Grimmory `hardcover_book_id`), then ISBN/ASIN, then title and full author name.
  A surname can be used when one name is incomplete. Normalised titles require full author agreement and rank below exact titles. Confirmed Matches outrank metadata evidence.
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
- A version tag (`vX.Y.Z`) publishes the image to GitHub Container Registry using the workflow token. Deployments
  pull a pinned tag.

## What shipped

- **0.2.0** ported the hub to Go. Subsequent releases added Service adapters, background polling, SQLite,
  health badges and Continue.
- **0.5.x** shipped Hardcover Series data, matching for Followed series, Series pages, Next in your series,
  Follow, Mark as read and Want this.
- **0.6.0** shipped On the way, Book pages, Needs attention and 90 days of finished Journey history.
- **0.7.0** added shared Book confirmations, Mark as unread, Journey stage rails and warnings, local timestamps,
  first-run guidance, and a filterable Reading order with direct links to Owned Formats.
- **0.8.0** added optional Syncing and Bookdrop observations and Bookdrop wait warnings.
- **0.9.x** added the trusted-proxy allowlist, startup and refresh diagnostics, container hardening, and consistent
  UTC storage and polling clocks.
- **0.10.0** consolidated Match rules and separated polling and SQLite storage into their own packages.
- **0.11.0** added the Bookdrop queue count and review link for Admins and improved contrast on generated covers.
- **0.12.0** adds title normalisation, on-card Match questions with durable answers and Admin Undo, and automatic
  following of the most specific Series. Continue merges Formats and adds Up next, Arrived and Coming. Admins can
  use Want this on Up next. Series and Book pages retain their acquisition details.
- **0.12.1** asks when Series or trailing numbers leave a Match uncertain, restores Admin Undo for stored answers,
  preserves Hardcover refresh failures, and loads saved BookBridge progress at startup.
- **0.13.0** adds optional Ollama Proposals for unresolved Matches. The hub ranks candidates by embedding similarity,
  automatically accepts a pick backed by hard evidence, and puts other picks first in the Continue question. Model
  work waits during an outage and falls back to rule questions after 24 hours. Admins can see Ollama health, Undo
  an automatic Match and export the Proposal log.
- **0.13.1** stops a misconfigured Ollama setting from holding questions, keeps model picks out of rule conflicts and
  waits for a healthy probe before retrying more Proposals.
- **0.14.0** adds the Weave to Book and Series pages. Shared Hardcover Books join Series in Reading order.
  Crossing Series show nearby stops, and each stop opens its Book. The map and its list show the Reader’s own
  Read state and Owned Formats. The hub loads Series outside the Followed list on demand and caches them.
- **0.14.1** hides the Weave on Series pages without crossings, refreshes Series cached before 0.14.0 so the Weave
  has their memberships, and widens tap targets on Weave lines.
- **0.14.2** links the stylesheet, script and icons with a content-hash version, so browsers and a CDN can keep them
  for a year while a release that changes a file changes its URL.
- **0.15.0** makes Home the bookcase. Each live Series is a shelf, a Book's state is how it sits, and Admins can ask
  for a Book or a whole Series, try a failed Book again or stop looking, all from the case. Search reaches every
  Book Hardcover knows. BL Catalog names and orders Warhammer shelves. Covers come from the library Services.
- **0.15.1** finds a Series through Hardcover's search index. Hardcover began refusing the pattern query the hub
  used before, so the empty shelf could not bring a Series to visit.
- **0.15.2** picks the widely read Series when several share a name, and always names a Warhammer shelf by its
  English Series when BL Catalog also lists a translated one.
- **0.16.0** adds the Keeper ([ADR 0017](adr/0017-the-keeper-writes-to-lazylibrarian.md)), which is off by default
  and has an observe mode. After each LazyLibrarian poll it stops the search for a Format the library already holds,
  refiles a Wanted ebook under the author the download source lists, gives up on a Format nothing finds and wants
  the next Book for a Reader who is in a Followed series. The bookcase shows a Book the Keeper gave up on as failed,
  and Try again and I'll find it myself there are the Admin's answers to the Keeper.
- **0.16.1** makes the Keeper want the next numbered novel of a Series, so a companion Book listed between two
  novels is no longer wanted in place of the next one.
- **0.17.0** shows one English Book per Position ([ADR 0018](adr/0018-one-english-book-per-position.md)). Omnibuses
  give way to the Books they bundle, translations are hidden and never asked for, and starting a Book no longer
  follows a translation's renumbered Series. Find opens the Series of a Book named in full when that Book is read
  more widely than the Series whose name matched, and a Series | Book switch finds single Books, such as one outside
  any Series. A gold bar under the search shows each stage of a search. Series cached before 0.17.0 are fetched
  again.
- **0.17.1** fetches again every Series an earlier release cached, not only Followed ones. A Series reached from a
  search, a Series page or the Weave shows its old copy once while the current rule fetches it in the background.
  Find reads sixteen Books in both modes.
- **0.17.2** lets Find ignore a leading "The" when it matches a Book's title or a Followed Series' name, as it
  already did for other Series names. A search for "eye of the world" opens the Series of The Eye of the World
  rather than a graphic novel's Series whose name matched.
- **0.17.3** asks Hardcover for a title starting with "The" both with and without it, and joins the answers.
  Hardcover's search can leave the novel out of "the eye of the world" and put it first for "eye of the world",
  so a full title typed with its article now opens the novel's Series too.
- **0.17.4** shows one portrait Book cover for each Book
  ([ADR 0022](adr/0022-every-cover-is-a-portrait-book-cover.md)) and never an audiobook's square one. A cover that
  could not be fetched is asked for again and is no longer remembered as missing. The hub fetches every matched
  Book's cover in the background and reports the totals on the Workshop page for Admins, at `/api/health` and in a
  `health` log line, which `scripts/live-check.sh` reads after a release. A Reader's recent Books come only from
  libraries their own account opens.
- **0.17.5** lights the bookcase from one side: spines have a rounded back, shelf boards catch the light and
  shade the panel below, and a cover has a hinge and a deeper shadow. A ring replaces the bookmark bar. It shows
  the percentage while a Reader is in a Book, a tick once it is finished and NEW on the card of a held Book they
  have not opened.
- **0.18.0** gives a Book outside a Series the jacket of its own cover. When a cover is kept the hub reads
  two colours from it and keeps them with the Book: the cover's ground, made dark or pale but never between so
  white or black lettering holds at 6.5 to 1, and its strongest other colour as the lettering, moved until it
  holds at 5.5 to 1. The page draws the spine in them once they are read and in its own colours until then. A Book
  in a Series keeps the Series design whatever its cover, so a shelf still reads as one Series. Cover art itself is
  not put on a spine: at spine width it is noise behind the title.
- **0.18.0** also makes Book Hoard an app a Reader can add to a phone's home screen, with its own player
  ([ADR 0021](adr/0021-an-installable-web-app-with-its-own-player-and-reader.md), narrowed by
  [ADR 0024](adr/0024-the-first-build-of-listen-narrows-earlier-decisions.md)). It needs `HUB_SECRET_KEY`; without it
  the hub runs as before and Listen stays a link to Audiobookshelf.
  - **The app.** The bookcase carries an app manifest and a service worker. Added to the home screen it opens on the
    bookcase, and with no connection it opens the bookcase as it last was, with its covers. When a different Reader
    signs in on the device, everything kept there for the last one is cleared.
  - **Listen** on the bookcase opens the app's own player instead of Audiobookshelf. A bar at the foot of the page
    opens to a sheet with chapters, speed from 0.75 to 2 times, a sleep timer of 15, 30 or 60 minutes or to the end of
    the chapter, and steps of 15 seconds back and 30 forward. Lock-screen and headphone buttons are given the same
    steps. The hub plays the Book as the Reader, with an Audiobookshelf key it makes the first time they Listen, so
    a Reader hears only Books their own Audiobookshelf user can open. The Reader's place is saved to Audiobookshelf
    when listening pauses, when the app is hidden and when it comes back. A place Audiobookshelf took later from
    another player is kept.
  - **Save for offline** is in the player's sheet. It shows how much is saved and the space used, stops while the
    app is hidden or has no connection and goes on afterwards, and refuses with a plain sentence when the device has
    no room. A Saved Book plays and seeks with no connection, and listening done that way is sent on the next visit.
    **Remove** frees the space.
  - **The sign-in trial** is a page at `/trial` that nothing links to. A Reader follows
    [the trial on a phone](trial-on-a-phone.md) to find out whether sign-in and passkeys work inside the home-screen
    app and how long the sign-in lasts.
  - **Not there yet.** A Book held as several files plays in the app only when they are MP3 files of one sample
    rate; any other keeps its link to Audiobookshelf. The player lives on the bookcase alone, so audio stops when a
    Reader opens a Series or Book page. Read still opens Grimmory. Join requests, Approve, Sharing, asking for
    Books and Notices are not built.
  - **Unverified.** Nothing above has been tried on a real phone: sign-in inside the home-screen app, audio with the
    screen locked, the lock-screen buttons and how much a phone lets the app keep. Playing a Saved Book with no
    connection is unproven in WebKit at the time of writing. Leave `HUB_SECRET_KEY` unset until the trial passes.
- **0.18.1** changes nothing in the hub. Each release now also publishes the image as `latest`, so a deployment
  that follows `latest` takes every release without a hand edit.

## Family app (agreed 2026-12-06)

The hub becomes the one app the household uses for books. A person signs up, an Admin approves, and from the first
sign-in everything works: no keys, no Service names to learn, no second login.
See [ADR 0019](adr/0019-readers-ask-to-join.md), [ADR 0020](adr/0020-the-hub-acts-as-the-reader.md) and
[ADR 0021](adr/0021-an-installable-web-app-with-its-own-player-and-reader.md).
[ADR 0024](adr/0024-the-first-build-of-listen-narrows-earlier-decisions.md) records where the first build of Listen
departs from them.

- **Joining.** The sign-on's public page takes a name, any email address and a password, checks the person is not a
  bot, and mails a link to confirm the address. A passkey is offered and can be skipped. The Admin gets a notice and
  opens **Join requests** in the hub to Approve or decline. A person who already has a sign-on user is set up the same
  way without signing up again, keeping their progress.
- **Approve** runs steps that can each be repeated: activate the sign-on user and add the Reader group; create or link
  the Grimmory user, its e-reader sync login and a password nobody types; create or link the Audiobookshelf user and
  a key bound to it; create the BookBridge reader with those logins; create the Personal library in both Services.
  The page shows each step's state in plain words and offers Try again for a step that failed. A Reader is never
  shown a half-finished state: until every step is done they see one "Your library is being set up" page.
- **A Reader's bookcase** stands only Books that are here for them: their Personal library and what is Shared. A new
  Reader starts with an empty case and Find. A Reader who already had a library in Audiobookshelf sees its Books on
  their shelves in Reading order from the first visit.
- **Sharing.** An Admin shares one Book, a Series or a whole library with a Reader, and can switch on everything for
  a Reader. Sharing never copies a file. How each Service enforces it is settled by a trial against real Services
  before it is built, and recorded as an ADR. In Grimmory a Shared Book or Series is a Share library
  ([ADR 0023](adr/0023-a-shared-ebook-is-a-share-library.md)); the [sharing trial](../e2e/sharing-trial.md) holds
  the evidence for both Services.
- **Asking for Books.** Any Reader can ask for a Book or a Series from the case. The request goes straight to
  LazyLibrarian, the hub records who asked, and the Book is Shared with them when it arrives. It lands in the
  household library, so the route from the seedbox does not change.
- **Following** is per Reader. Series an Admin followed before stay theirs.
- **Listen** plays in the app's own player: chapters, speed, a sleep timer, lock-screen and headphone controls, and
  progress saved to Audiobookshelf as the Reader. **Save for offline** keeps the Book on the device and shows the
  space used with Remove.
- **Read** opens the app's own reader and saves the position to Grimmory as the Reader. BookBridge carries it to
  e-readers and to the audiobook, so a Reader can stop listening and read on from the same place.
- **Notices** reach an installed app: a Book the Reader asked for is here, and for Admins a new Join request.
- **Limits for a young Reader.** Audiobookshelf hides Books marked explicit, and they see only what is Shared.

Build order, each step released only when it works end to end with pictures of every screen:

1. A sign-in trial on a real phone's home-screen app. *Built, not run:* the trial page and
   [its instructions](trial-on-a-phone.md) exist, and nobody has run the trial on a phone yet.
2. A test stack with every Service and synthetic Books, where each screen is photographed on a phone and a desktop
   size in both themes. *Built* in `e2e/`. The player, a Saved Book and the trial page are not photographed yet.
3. Listen and Save for offline for existing Readers. *Built and in 0.18.0, switched off:* it is turned on with
   `HUB_SECRET_KEY` once the trial in step 1 passes
   ([ADR 0024](adr/0024-the-first-build-of-listen-narrows-earlier-decisions.md)).
4. Join requests, Approve, Personal libraries, Sharing and asking for Books.
5. Notices.
6. Read.

## What's next

- Run [the sign-in trial](trial-on-a-phone.md) on the household's phones. Its result decides whether Listen and Save
  for offline are released as built or wait for a one-time sign-in code, which would need a new ADR.
- With the player on a real phone, try what a desk cannot show: audio with the screen locked, the lock-screen and
  headphone buttons, a Saved Book with no connection, and whether the phone keeps a large Saved Book.
- Photograph the player, a Saved Book and the trial page on the test stack, then release.
- Then step 4 of the Family app build order.
- Later: observe Audiobook inbox through a status file, verify Syncing observations with the
   [operations recipe](operations.md#syncthing), show e-reader Books BookBridge has not paired once it exposes them,
   and alternate Reading orders.
