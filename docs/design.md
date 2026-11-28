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
- Adapters: Grimmory, Audiobookshelf, BookBridge, LazyLibrarian (direct URL with an API key), Syncthing (REST API)
  and `ebook-mover` (it writes small event files to a folder the hub mounts read-only). Deluge and Prowlarr stay
  links only.
- The server polls on a schedule and caches the results: downloads and the pipeline every 30 s, libraries every 5 min.
  The page refreshes from that cache. API keys stay in the stack env and never reach the browser. Responses are
  filtered by the viewer's groups.
- Matching the same book across services: ISBN or Hardcover ID first, then normalised title plus author surname,
  plus a manual link/unlink correction stored in SQLite.
- SQLite in the hub's appdata folder holds journey history (kept 90 days after a book reaches the library) and
  manual links (kept forever).
- When a service is down, the hub shows its last known data with a "stale since" marker and a red badge.

## Page

Server-rendered `html/template` with a small amount of hand-written JavaScript, all embedded with `go:embed`. No
frontend build step. Phone-first layout, keeping the current dark palette.

Series first (decided 2026-11-28): the hub is built around the series the household follows. It never lists or
reconciles the whole library; Grimmory and Audiobookshelf stay the places to browse thousands of books.

1. **Continue** (everyone): the viewer's own reading and listening progress, matched from their Authentik
   identity, where each API allows it. Otherwise household-wide recently added.
2. **Next in your series** (everyone): for each followed series, the next unread book and whether it is owned.
3. **On the way** (admins): journey cards for ebooks (wanted → downloading → syncing → inbox → in Grimmory) and
   audiobooks (wanted → downloading → syncing → audiobook inbox → in Audiobookshelf).
4. **Needs attention** (admins): stalled or rejected downloads, mover failures, books stuck at one step past a set
   limit, and items that couldn't be matched. No new notifications; ntfy already alerts.
5. **Services**: the existing tiles with health and count badges.

**Series pages** (everyone): every book in the series' reading order, each with an ebook and an audiobook marker
(owned, wanted, on the way, missing) and the viewer's progress. Book pages are a step down from a series or a
Continue card, never a catalogue.

- Series membership, reading order (fractional positions), and novella/short-story/omnibus flags come from the
  Hardcover API (token in the stack env), cached in SQLite and refreshed daily. LazyLibrarian's API cannot list
  series, their status or stored positions.
- The hub keeps its own **followed** list (admins follow or unfollow on a series page). LazyLibrarian keeps its
  own Active setting for downloading.
- Only books in followed series (plus anything in progress or on the way) are matched across services: Hardcover
  ID first (LazyLibrarian `hc_id`, Grimmory `hardcover_book_id`), then ISBN/ASIN, then title plus author surname.
- Novellas and short stories sit in order as smaller cards, with a "novels only" toggle. A book in several series
  appears in each and shares its state. Omnibuses are their own card at their position, labelled with their range,
  and don't count as owning the books inside unless linked by hand (no source lists their contents).
- Reading order is the order the series data gives (normally publication order). Alternative orders come later.
- "Read" combines Audiobookshelf's per-user finished state (admin token), BookBridge positions where available,
  and a per-user **mark as read** stored only in the hub's database. Grimmory exposes read status only to the
  signed-in reader.

**Actions.** Two only, each confirmed: **mark as read** (any viewer, own records, hub database only) and **want
this** (admins: one book or one format sent to LazyLibrarian as Wanted via `queueBook`). Everything else is a
link into the owning service.

**Look.** A deliberate design pass (cover art, shelf-like reading order, typography with character) chosen from
two or three clickable prototypes before the series interface is built.

Outside the hub: `ebook-mover` delivers into Grimmory's bookdrop folder, so the ebook journey ends in Grimmory.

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
3. Design prototypes, then the series slice: Hardcover series data, matching for followed series, series and book
   pages, Next in your series, follow and mark as read.
4. The `ebook-mover` bookdrop change, the On the way journey row and want this.
5. Needs attention and manual linking.
