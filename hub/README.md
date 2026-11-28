# Library hub

The hub is a signed-in dashboard for the book stack. It serves a single Go binary
with SQLite and an embedded page. Local development requires Go 1.26 or newer.

The hub trusts `X-authentik-username`, `X-authentik-email`, `X-authentik-name` and
pipe-separated `X-authentik-groups` from the Authentik proxy. Keep it on the private
SSO network without a published host port. Tiles marked `"admin": true` and the
planned journey sections are visible only to the configured admin group.
LazyLibrarian counts and BookBridge adapter details always require that group.

Copy [app/services.example.json](app/services.example.json) for your own tiles. The
embedded example is used when the configured file is absent. The `abs`,
`grimmory`, `lazylibrarian` and `bridge` tile IDs connect tiles to their adapters.
Item links use the tile's public URL, with its LAN URL as a fallback.

Continue shows the viewer's own in-progress audiobooks and ebooks when the service
provides them. Audiobookshelf matches Authentik username, then email, without
regard to case. A username alias in the optional `identity_mappings` object is
used first. Ambiguous matches fall back to recently added books, as do accounts
with no progress. Grimmory always shows recently added books.

```json
{
  "identity_mappings": {
    "abs": {"example-reader": "example-listener"}
  }
}
```

## Upstreams and storage

| Environment variable | Default | Purpose |
|---|---|---|
| `PORT` | `8080` | HTTP listener |
| `HUB_CONFIG` | `/config/services.json` | Tiles and identity aliases |
| `HUB_TITLE` | Config title or `Library` | Page title override |
| `HUB_ADMIN_GROUP` | `authentik Admins` | Authentik group with admin visibility |
| `HUB_DB` | `/data/hub.db` | Persistent SQLite file inside the container |
| `HUB_LIBRARY_INTERVAL` | `5m` | Audiobookshelf and Grimmory refresh interval |
| `HUB_DOWNLOAD_INTERVAL` | `30s` | LazyLibrarian and BookBridge refresh interval |
| `HUB_ADAPTER_TIMEOUT` | `20s` | Deadline for one full library or download fetch |
| `ABS_URL`, `ABS_TOKEN` | Empty | Direct Audiobookshelf URL and an admin API token with access to the household libraries |
| `GRIMMORY_URL`, `GRIMMORY_USERNAME`, `GRIMMORY_PASSWORD` | Empty | Direct Grimmory URL and a local service account with access to the household libraries |
| `LAZYLIBRARIAN_URL`, `LAZYLIBRARIAN_API_KEY` | Empty | Direct LazyLibrarian URL and API key. The read-only key is sufficient |
| `BOOKBRIDGE_URL` | Empty | Direct BookBridge dashboard URL |

Use upstream base URLs that the hub can reach from the SSO network. Include the
deployment path if the service has one, such as `/lazylibrarian`. An empty base URL
disables its adapter. Store credentials in the deployment environment. The hub
never follows API redirects.

- Audiobookshelf 2.38 uses `GET /api/libraries` and
  `GET /api/libraries/{id}/items` for library totals and recent books. It lists
  accounts via `GET /api/users` and reads their book progress via
  `GET /api/users/{id}`. Podcast counts are separate from book counts.
- Grimmory 3.5 uses `POST /api/v1/auth/login` and
  `GET /api/v1/books/page?sort=-addedOn&size=6`. The book API returns progress for
  the credential's own account, so the hub only uses book totals and recently
  added metadata. Give the service account access to the libraries whose books
  should appear in the household view. A server in OIDC-only mode allows local
  password login for admin accounts only.
- LazyLibrarian uses `GET /api?cmd=getAllBooks` filtered by `status` and
  `audiostatus` for each of Wanted and Snatched. A book is counted once per badge
  even if both formats have the same status.
- BookBridge 7.14 uses `GET /healthcheck` with a 4-second deadline. The badge
  shows health. Existing tile probes still run when its adapter is disabled.

Each adapter refreshes independently in the background and adds a small amount of
jitter between runs. Health probes run in the background roughly every 20 seconds,
with eight concurrent probes and a 4-second timeout per probe. HTTP status
below 500 counts as reachable for the legacy probes. Dashboard requests use the
in-memory snapshot. A failed refresh or data older than three polling intervals
turns the badge red and displays the last data with a stale timestamp. A restart
loads the saved snapshot as stale until the next successful refresh.

Create the host directory mounted at `/data` with owner 99:100 and mode 0700
before deploying. SQLite uses WAL and one writer. The database contains household
book metadata, service identities and reading progress, so keep the directory
private. The journey table is reserved for the next shipping step.

## HTTP endpoints

| Endpoint | Response |
|---|---|
| `GET /` | Server-rendered dashboard. The visible sections refresh roughly every 20 seconds |
| `GET /api/continue` | Visible library sections with personal progress or household recents |
| `GET /api/services` | Visible service tiles with counts, health and freshness |
| `GET /api/status` | Legacy viewer and visible tile-probe statuses |
| `GET /healthz` | Hub liveness, also checked by `library-hub healthcheck` |

The dashboard JSON includes `updated_at` where freshness is tracked, with
`stale_since` and a sanitized error code when applicable. Authentik identity
headers are evaluated per request. Responses use `Cache-Control: no-store`.

## Local checks and release

From the repository root, try the image with synthetic identity headers.

```sh
docker build -t library-hub:0.3.0 hub/
docker run -d --rm --name library-hub-smoke -p 127.0.0.1:8080:8080 library-hub:0.3.0
curl -fsS -H 'X-authentik-username: test-reader' http://localhost:8080/
curl -fsS -H 'X-authentik-groups: readers|authentik Admins' http://localhost:8080/api/services
docker exec library-hub-smoke /library-hub healthcheck
docker stop library-hub-smoke
```

Run `go test -race ./...` and `go vet ./...` from `hub/`. After merging a release,
an annotated `vX.Y.Z` tag publishes `ghcr.io/<owner>/library-hub:X.Y.Z` (and `X.Y`). Deploy
by setting the pinned tag in `stack/compose.yaml` and redeploying the `books` stack. Roll back
by restoring the previous image tag.
