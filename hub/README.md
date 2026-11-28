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
| `HUB_TITLE` | Config title | Optional browser title suffix for Book Hoard |
| `HUB_ADMIN_GROUP` | `authentik Admins` | Authentik group with admin visibility |
| `HUB_TRUSTED_PROXIES` | Empty (trust every peer) | Comma-separated IPs or CIDR prefixes allowed to send requests. Set it to the auth proxy's address; other peers get 403, except loopback `/healthz` |
| `HUB_DB` | `/data/hub.db` | Persistent SQLite file inside the container |
| `HUB_LIBRARY_INTERVAL` | `5m` | Audiobookshelf and Grimmory refresh interval |
| `HUB_DOWNLOAD_INTERVAL` | `30s` | LazyLibrarian and BookBridge refresh interval |
| `HUB_ADAPTER_TIMEOUT` | `20s` | Deadline for one full library or download fetch |
| `ABS_URL`, `ABS_TOKEN` | Empty | Direct Audiobookshelf URL and an admin API token with access to the household libraries |
| `GRIMMORY_URL`, `GRIMMORY_USERNAME`, `GRIMMORY_PASSWORD` | Empty | Direct Grimmory URL and a local service account with access to the household libraries |
| `LAZYLIBRARIAN_URL`, `LAZYLIBRARIAN_API_KEY` | Empty | Direct LazyLibrarian URL and API key. A read-only key supports status and matching. A full API key enables requests |
| `BOOKBRIDGE_URL` | Empty | Direct BookBridge dashboard URL |
| `HARDCOVER_TOKEN` | Empty | Hardcover access token for series search and refresh |
| `BOOKBRIDGE_PROGRESS_ACCOUNTS`, `BOOKBRIDGE_PROGRESS_ACCOUNTS_FILE` | Empty | Optional per-reader web sessions for BookBridge positions |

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

The stack mounts a named volume at `/data`; Docker seeds it from the image, where
`/data` is owned by 99:100 with mode 0700, so no host directory is needed. If you
use a bind mount instead, create it with that owner and mode before deploying.
Switching an existing deployment from a bind mount to the named volume starts with an
empty database: stop the hub, copy `hub.db` (and any `hub.db-wal`/`hub.db-shm`) into
the volume keeping owner 99:100, then start it; or keep the bind mount. SQLite uses WAL and one writer. The database contains household
book metadata, service identities and reading progress, so keep the directory
private. The journey table is reserved for the next shipping step.

## Followed series

An administrator can find a series by name on Home and follow it from its reading
order page. Followed series are shared. Reading progress and manually marked books
belong to the signed-in reader, including when a book appears in several series.
A new preview loads in the background. Followed Hardcover metadata is refreshed
daily, and unfollowed previews expire after seven days. Matching compares
the followed books with audiobook and ebook catalogue pages and with the
corresponding LazyLibrarian authors. SQLite keeps the matches and their
provenance. Matching runs when the followed list changes and on the library
polling interval, at least hourly.

Book Hoard reads Audiobookshelf's per-user finished state using the configured
admin token. To include BookBridge positions, point `BOOKBRIDGE_URL` at its web
listener with web login enabled. Provide a JSON object keyed by Authentik username
with a `session` value for each reader's BookBridge web session. Match each session
to its own reader. Usernames are case-insensitive and must have no surrounding
whitespace. Treat the session cookie value as a secret and replace it when it
expires or is revoked.

Set `BOOKBRIDGE_PROGRESS_ACCOUNTS_FILE` to a regular mode `0600` file, or provide
the object through `BOOKBRIDGE_PROGRESS_ACCOUNTS`. The hub reads the file at
startup. In Compose, bind-mount it read-only in a private override and use the
path inside the container, readable by the hub user.

The hub reads saved KoSync state through BookBridge's authenticated dashboard
feed. BookBridge accepts the MD5 of a password as the key on its device listener.
The dashboard feed uses a web session and the hub leaves device synchronization to
KOReader.

“Want this” requests the chosen format for an existing, unambiguous
LazyLibrarian match. Use the full API key for this action. The auth proxy must
preserve the request Host and set `X-Forwarded-Proto: https` for HTTPS requests
that it forwards over HTTP so the hub can verify the form origin.

## HTTP endpoints

| Endpoint | Response |
|---|---|
| `GET /` | Server-rendered dashboard. The visible sections refresh roughly every 20 seconds |
| `GET /series/search` | Administrator search for a series to follow |
| `GET /series/{id}`, `GET /series/{id}/books/{bookId}` | Reading order and book detail |
| `POST /series/{id}`, `POST /series/{id}/books/{bookId}` | Follow or unfollow, mark as read, and request a format |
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
docker build -t library-hub:0.5.0 hub/
docker run -d --rm --name library-hub-smoke -p 127.0.0.1:8080:8080 library-hub:0.5.0
curl -fsS -H 'X-authentik-username: test-reader' http://localhost:8080/
curl -fsS -H 'X-authentik-groups: readers|authentik Admins' http://localhost:8080/api/services
docker exec library-hub-smoke /library-hub healthcheck
docker stop library-hub-smoke
```

Run `go test -race ./...` and `go vet ./...` from `hub/`. After merging a release,
an annotated `vX.Y.Z` tag publishes `ghcr.io/<owner>/library-hub:X.Y.Z` (and `X.Y`). Deploy
by setting the pinned tag in `stack/compose.yaml` and redeploying the `books` stack.
Back up the SQLite database before upgrading to 0.5.0. Rolling back to 0.4.0
requires restoring the previous image tag and the pre-upgrade database backup.
