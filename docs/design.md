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

1. **Continue** (everyone): the viewer's own reading and listening progress, matched from their Authentik
   identity, where each API allows it. Otherwise household-wide recently added.
2. **On the way** (admins): journey cards for ebooks (wanted → downloading → syncing → inbox → in Grimmory) and
   audiobooks (wanted → downloading → syncing → audiobook inbox → in Audiobookshelf). Each card opens a page for that
   book with timestamps and deep links into each service.
3. **Needs attention** (admins): stalled or rejected downloads, mover failures, books stuck at one step past a set
   limit, and items that couldn't be matched. No new notifications; ntfy already alerts.
4. **Services**: the existing tiles with health and count badges.

Version 1 only displays information. Every action is a link into the owning service.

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
3. The `ebook-mover` bookdrop change, then the journey row and the per-book page.
4. Needs attention and manual linking.
