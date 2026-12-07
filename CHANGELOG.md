# Changelog

What each release of the hub shipped, oldest first. Annotated `vX.Y.Z` tags mark each release; [docs/design.md](docs/design.md) holds the current design and build order.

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
- **0.16.0** adds the Keeper ([ADR 0017](docs/adr/0017-the-keeper-writes-to-lazylibrarian.md)), which is off by default
  and has an observe mode. After each LazyLibrarian poll it stops the search for a Format the library already holds,
  refiles a Wanted ebook under the author the download source lists, gives up on a Format nothing finds and wants
  the next Book for a Reader who is in a Followed series. The bookcase shows a Book the Keeper gave up on as failed,
  and Try again and I'll find it myself there are the Admin's answers to the Keeper.
- **0.16.1** makes the Keeper want the next numbered novel of a Series, so a companion Book listed between two
  novels is no longer wanted in place of the next one.
- **0.17.0** shows one English Book per Position ([ADR 0018](docs/adr/0018-one-english-book-per-position.md)). Omnibuses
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
  ([ADR 0022](docs/adr/0022-every-cover-is-a-portrait-book-cover.md)) and never an audiobook's square one. A cover that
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
  ([ADR 0021](docs/adr/0021-an-installable-web-app-with-its-own-player-and-reader.md), narrowed by
  [ADR 0024](docs/adr/0024-the-first-build-of-listen-narrows-earlier-decisions.md)). It needs `HUB_SECRET_KEY`; without it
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
    [the trial on a phone](docs/trial-on-a-phone.md) to find out whether sign-in and passkeys work inside the home-screen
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
- **Unreleased** builds the rest of the family app: Join requests and Approve, Sharing and asking for Books, Notices,
  and Read in the app's own reader ([ADR 0019](docs/adr/0019-readers-ask-to-join.md),
  [ADR 0023](docs/adr/0023-a-shared-ebook-is-a-share-library.md),
  [ADR 0025](docs/adr/0025-read-is-the-hubs-own-reader.md)). Every part is off until its settings are given.
  [Operations](docs/operations.md#the-family-app) says what switches each part on.
  - **Join requests and Approve.** A person asks to join on the sign-on's public page, or with Ask to join when they
    are signed in already. An Admin Approves or Declines on the Readers page at `/readers`. Approve sets the person
    up in Audiobookshelf, Grimmory and BookBridge one step at a time, with a Personal library in each, and switches
    their sign-in on last. An account a Service already holds under the person's name is shown before Approve and
    linked only on the Admin's word, never an admin's account. Grimmory does not make the folder of a Personal
    library, so the Admin makes it by hand. `HUB_READER_GROUP` must differ from the admin group or Join requests
    stay off. With Join requests on, a household member is known by their Audiobookshelf username only, never by
    email address, so a member whose sign-on username differs needs a line under `identity_mappings` first.
  - **Sharing.** An Admin Shares a Book, a Series, a whole library or everything with a Reader the hub has set up,
    and Stop sharing ends it. Books are Shared only from libraries an Admin has marked as the household's on the
    Sharing page at `/share/`; until one is marked, nothing is Shared. A Reader the hub has set up sees only their
    Personal library and what is Shared with them. In Audiobookshelf the hub writes tags that start `hoard:` and
    sets each such Reader's libraries and allowed tags, so a tag added to that user by hand is removed. In Grimmory
    it makes Share libraries and keeps a library assigned by hand. It also keeps one empty library there, "Book
    Hoard: nothing Shared", because Grimmory refuses a user with none. A library that lists no Books is doubted for
    two minutes before anything is withdrawn. A Reader whose Audiobookshelf user is an administrator is left as it
    is and shown as Not narrowed.
  - **Asking for Books.** A Reader the hub has set up, and who is not young, can ask for a Book or a Series from the
    bookcase. It is Shared with them when it arrives. An ask for a Book the household already holds waits on the
    Sharing page for an Admin, who is told by a Notice. A Reader may have 30 asks open and make 20 in a day.
  - **Notices** are listed on the bookcase. With `HUB_PUSH_SUBJECT` set they are also sent to a phone that asked to
    be told; without it push is off. A Notice counts as sent once one device's push service took it. A Reader can
    send themselves a test Notice once a minute.
  - **Read** opens an EPUB in the app's own reader for a Reader the hub has set up, saves their place to Grimmory
    and can keep the Book on the device with Save for offline. Chapters are rebuilt by the hub and shown in a frame
    that runs no script. A Book's own fonts are not used, and a PDF or any other kind of ebook keeps its link to
    Grimmory, as does every Reader the hub has not set up.
  - **`HUB_SECRET_KEY` does more.** Set for Listen, it also switches on the list of Notices and Read's routes, which
    change nothing for the Readers a household has today. Changing or losing it now also loses the Grimmory and
    BookBridge logins the hub keeps for each Reader it set up, renames the tags Sharing writes in Audiobookshelf at
    the next pass and ends every phone's subscription to Notices until its Reader next opens the app.
  - **Unverified.** Join requests ran against a stand-in for the sign-on only, and `authentik/join.py` has never
    run. Nothing has been tried on a real phone or in Safari, no Notice has been handed to a real push service, and
    asking was not tried with a real LazyLibrarian or Hardcover. Leave Join requests, Sharing and Notices to phones
    off on a household stack until they are.
