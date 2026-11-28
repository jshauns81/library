# Hub design

Agreed 2026-11-28. The hub is the single signed-in entry page for the book stack. "Connected" means one book can be
followed through every service, from wanted to downloaded to synced to shelved to read, with per-service health and
counts underneath.

## Backend

- Go, standard-library `net/http`, pure-Go SQLite (`modernc.org/sqlite`, no cgo). Distroless static image running
  as uid 99 / gid 100, with the healthcheck built into the binary (`library-hub healthcheck`). It publishes no host
  port; only the auth proxy reaches it over the private SSO network.
- **0.2.0 is a straight port** of the Python hub. It keeps the `X-authentik-*` header handling, the `services.json`
  format, `/`, `/api/status`, `/healthz` and the health-probe behaviour, so the two can be compared like for like.
- Adapters in 0.6.0 cover Grimmory, Audiobookshelf, BookBridge and LazyLibrarian. Syncthing REST polling and
  read-only `ebook-mover` event files are planned. Deluge and Prowlarr stay links only.
- The server polls on a schedule and caches the results. LazyLibrarian polls every 30 s and library Matches refresh every 5 min by default.
  The page refreshes from that cache. API keys stay in the stack env and never reach the browser. Responses are
  filtered by the viewer's groups.
- Matching the same book across services: ISBN or Hardcover ID first, then normalised title plus author surname,
  plus a manual link/unlink correction stored in SQLite.
- SQLite in the hub's appdata folder holds Journey history for 90 days after arrival or after a Format leaves
  LazyLibrarian's active lists. Manual links are kept indefinitely.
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
3. **On the way** (Admins) shows each Format while it is Wanted or Downloading. In 0.6.0 the hub records Wanted,
   Downloading and In the library from LazyLibrarian's per-Format state and fresh Matches in Grimmory or
   Audiobookshelf. The Journey timeline shows when the hub observed each stage. Syncing, Bookdrop and Audiobook
   inbox are unobserved.
4. **Needs attention** (Admins) moves above Continue when it has items. A compact disclosure groups multiple items.
   Category badges distinguish Journeys past the wait limit (72 hours Wanted or 24 hours Downloading by default),
   failed or rejected LazyLibrarian attempts for Wanted Formats, possible copies with conflicting or ambiguous
   identity evidence for Books in Followed series, and Stale or Unavailable Services.
   Mover failures can appear here once mover events are available. Existing notifications continue through ntfy.
5. **Services**: the existing tiles with health and count badges.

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
  ID first (LazyLibrarian `hc_id`, Grimmory `hardcover_book_id`), then ISBN/ASIN, then title plus author surname.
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

**Look.** A deliberate design pass (cover art, shelf-like reading order, typography with character) chosen from
two or three clickable prototypes before the series interface is built.

The remaining `ebook-mover` change lives outside the hub. Grimmory imports ebooks through Bookdrop. Audiobooks pass
through Audiobook inbox before they reach Audiobookshelf.

## Repository and CI

- Public repository under the MIT licence. Hostnames, URLs, the real `services.json` and secrets live only in the
  deployment env. The repo carries examples with reserved placeholder names. Test data is synthetic.
- CI runs on GitHub-hosted runners only, with read-only default permissions and no repository secrets: `go test`,
  `go vet` + `staticcheck`, `docker compose config` for both stacks with `.env.example`, the image build and a
  generic leak scan. Never attach a self-hosted runner to this public repository.
- A version tag (`vX.Y.Z`) publishes the image to GitHub Container Registry using the workflow token. Deployments
  pull a pinned tag.

## Shipping order

1. Repository cleanup and the 0.2.0 Go port.
2. Adapters, poller, SQLite, tile badges and Continue.
3. Shipped in 0.5.x. Hardcover series data, matching for Followed series, Series pages, Next in your series,
   Follow, Mark as read and Want this.
4. Shipped in 0.6.0. On the way, Book pages and 90 days of finished Journey history. The external `ebook-mover`
   Bookdrop change and direct observation of Syncing, Bookdrop and Audiobook inbox remain.
5. Needs attention shipped in 0.6.0. Manual Match linking and mover failures remain.
6. Shipped in 0.7.0. Shared Book confirmations, undo for a Reader’s own Read record, On the way stage rails and
   warnings, local timestamps, first-run guidance, and a filterable Reading order with direct Owned Format links.
