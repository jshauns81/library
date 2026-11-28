# Hub design

Agreed 2026-11-28. The hub is the single signed-in entry page for the book stack. "Connected" means one book can be
followed through every service, from wanted to downloaded to synced to shelved to read, with per-service health and
counts underneath.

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
  author name. A surname can be used when one name is incomplete.
- The SQLite database on the hub's `/data` volume holds Journey history for 90 days after arrival or after
  the Format leaves the observed acquisition stages. Manual Read records have no expiry.
- When a service is down, the hub shows its last known data with a "Stale since" marker and a red badge.

## Page

Server-rendered `html/template` with a small amount of hand-written JavaScript, all embedded with `go:embed`. No
frontend build step. Phone-first layout with light and dark palettes, 44 px controls and a reduced-motion loading
indicator.

Series first (decided 2026-11-28): the hub is built around the series the household follows. It never lists or
reconciles the whole library; Grimmory and Audiobookshelf stay the places to browse thousands of books.

1. **Continue** (everyone): the viewer's own reading and listening progress, matched from their Authentik
   identity, where each API allows it. Personal progress shares one shelf. Household-wide recents move into a
   disclosure when personal progress is available.
2. **Next in your series** (everyone): the next unread Book and Owned Formats for each Followed series, with first-run
   guidance for Readers and Admins. Series search lists Followed series when the query is empty.
3. **On the way** (Admins) shows the latest observed stage for each active Format. LazyLibrarian supplies Wanted
   and Downloading. A fresh Match in Grimmory or Audiobookshelf records In the library. In 0.8.0, a receiving
   Syncthing folder can show Syncing for a Book whose active transfer uses a recognizable `Author/Title/` path
   and Format. Other transfer activity appears by folder. Grimmory's pending review list can show Bookdrop for
   a matching ebook. Audiobook inbox is outside the Audiobookshelf API and has no observed stage in the hub.
4. **Needs attention** (Admins) moves above Continue when it has items. A compact disclosure groups multiple items.
   Category badges distinguish Journeys past the wait limit (72 hours Wanted, 24 hours Downloading or 1 hour in
   Bookdrop by default),
   failed or rejected LazyLibrarian attempts for Wanted Formats, possible copies with conflicting or ambiguous
   identity evidence for Books in Followed series, and Stale or Unavailable Services.
   One Bookdrop queue item links to Grimmory when the oldest pending file exceeds the Bookdrop wait limit.
   The count covers the entire queue, including files without a Journey.
   Service and observer refresh failures include recovery hints. Existing notifications continue through ntfy.
5. **Services**: tiles with health and count badges. The Grimmory tile shows the Bookdrop queue count to Admins.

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
  A surname can be used when one name is incomplete.
- Novellas and short stories sit in order as smaller cards, with a "novels only" toggle. A book in several series
  appears in each and shares its state. Omnibuses are their own card at their position, labelled with their range,
  and ownership is tracked independently for the Books inside. An Omnibus without an explicit Position sorts after
  the final Position in its range.
- Reading order is the order the series data gives (normally publication order). Alternative orders come later.
- "Read" combines Audiobookshelf's per-user finished state (admin token), BookBridge positions where available,
  and a per-user **mark as read** stored only in the hub's database. Grimmory exposes read status only to the
  signed-in reader.

**Actions.** Two confirmed actions share one dialog per page with a server-rendered confirmation as the fallback: **mark as read** (any viewer, own records, hub database only) and **want
this** (Admins: one Missing Format sent to LazyLibrarian as Wanted via `queueBook`). A Reader can undo their
own Mark as read without changing Service records.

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

## What's next

- Observe Audiobook inbox via a status file written by the inbox process. Use it to show the stage and add a Needs
  attention hint when the process reports a failure.
- Where the receiving Syncthing instance is configured, verify Syncing observations with the
  [operations recipe](operations.md#syncthing). Support for those observations is already available.
- Consider manual resolution for ambiguous Matches and alternate Reading orders.
