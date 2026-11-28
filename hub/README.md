# Library hub

The hub is a signed-in dashboard for the book stack. It serves a single Go binary
with SQLite and an embedded page. Local development requires Go 1.26 or newer.

The hub trusts `X-authentik-username`, `X-authentik-email`, `X-authentik-name` and
pipe-separated `X-authentik-groups` from the Authentik proxy. Keep it on the private
SSO network without a published host port. Tiles marked `"admin": true` are visible to
the configured admin group. On the way, Journey timelines and Needs attention
require a signed-in Admin.
LazyLibrarian counts and BookBridge adapter details always require that group.

Copy [app/services.example.json](app/services.example.json) for your own tiles. The
embedded example is used when the configured file is absent. The `abs`,
`grimmory`, `lazylibrarian` and `bridge` tile IDs connect tiles to their adapters.
Item links use the tile's public URL, with its LAN URL as a fallback.

Continue shows the viewer's own in-progress audiobooks and ebooks when the service
provides them. Audiobookshelf matches Authentik username, then email, without
regard to case. A username alias in the optional `identity_mappings` object is
used first. Ambiguous matches fall back to recently added books, as do accounts
with no progress. Grimmory supplies recently added Books. Home combines personal progress on one shelf
and places recents in a disclosure when that shelf has Books.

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
| `HUB_DOWNLOAD_INTERVAL` | `30s` | LazyLibrarian, BookBridge, Bookdrop and Syncthing refresh interval |
| `HUB_WANTED_LIMIT` | `72h` | Time in Wanted before a Journey needs attention |
| `HUB_DOWNLOADING_LIMIT` | `24h` | Time in Downloading before a Journey needs attention |
| `HUB_BOOKDROP_LIMIT` | `1h` | Time pending in Bookdrop before an ebook Journey needs attention |
| `HUB_ADAPTER_TIMEOUT` | `20s` | Deadline for one full library or download fetch |
| `ABS_URL`, `ABS_TOKEN` | Empty | Direct Audiobookshelf URL and an admin API token with access to the household libraries |
| `GRIMMORY_URL`, `GRIMMORY_USERNAME`, `GRIMMORY_PASSWORD` | Empty | Direct Grimmory URL and a local service account with access to the household libraries |
| `GRIMMORY_BOOKDROP` | `false` | Enable pending-file polling when the Grimmory service account has **Access Bookdrop** (`canAccessBookdrop`) |
| `SYNCTHING_URL`, `SYNCTHING_API_KEY`, `SYNCTHING_FOLDERS` | Empty | Optional receiving Syncthing base URL, REST API key and comma-separated folder IDs. Set all three to enable polling |
| `LAZYLIBRARIAN_URL`, `LAZYLIBRARIAN_API_KEY` | Empty | Direct LazyLibrarian URL and API key. A read-only key supports status and matching. A full API key enables Want this |
| `BOOKBRIDGE_URL` | Empty | Direct BookBridge dashboard URL |
| `HARDCOVER_TOKEN` | Empty | Hardcover access token for series search and refresh |
| `BOOKBRIDGE_PROGRESS_READERS` | Empty | Comma-separated single sign-on usernames to read BookBridge positions for |
| `BOOKBRIDGE_REMOTE_AUTH_HEADER` | `X-authentik-username` | Identity header matching BookBridge's `REMOTE_AUTH_HEADER` |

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
private.

## Followed series

An administrator can find a series by name on Home and follow it from its reading
order page. Followed series are shared. Reading progress and manually marked books
belong to the signed-in Reader, including when a Book appears in several Series. A Reader can confirm
Mark as unread to remove their own manual record. Service progress still counts. Book actions use a shared
dialog with a full confirmation page available without JavaScript.
A new preview loads in the background. Followed Hardcover metadata is refreshed
daily, and unfollowed previews expire after seven days. Matching compares
the followed books with audiobook and ebook catalogue pages and with the
corresponding LazyLibrarian authors. SQLite keeps the matches and their
provenance. Matching runs when the followed list changes and on the library
polling interval, at least hourly.

Book Hoard reads Audiobookshelf's per-user finished state using the configured
admin token. BookBridge positions are enabled when `BOOKBRIDGE_URL` and at least
one username in `BOOKBRIDGE_PROGRESS_READERS` are set. BookBridge usernames must
equal the Readers' single sign-on usernames. The hub lowercases and trims the
list entries and rejects duplicates and empty entries.

Point `BOOKBRIDGE_URL` at the web listener over the private SSO network. Enable
web login and remote auth in BookBridge, match its configured identity header,
and add the hub's SSO address to BookBridge's trusted proxies. See
[BookBridge header auth](../docs/operations.md#settings-that-live-inside-app-databases).
The hub checks that the dashboard feed requires authentication before reading
saved KoSync positions as the Reader. KOReader handles device synchronization.

An Admin can use **Want this** for one Missing Format with an unambiguous
LazyLibrarian Match in a Followed series. Use the full API key for this action. The auth proxy must
preserve the request Host and set `X-Forwarded-Proto: https` for HTTPS requests
that it forwards over HTTP so the hub can verify the form origin.

## Journeys and Needs attention

On the way shows one card per active Format.
LazyLibrarian reports ebook and audiobook states through `getAllBooks`. Book Hoard
uses cached `getBook` lookups for identifiers. A Snatched Format appears as
Downloading. A Format leaves On the way when it reaches the library or the hub
can no longer observe it in the acquisition services. A later library refresh
can still record its arrival in Grimmory or Audiobookshelf.

- **Bookdrop** uses Grimmory v3.5.1's
  [pending files API](https://github.com/grimmory-tools/grimmory/blob/v3.5.1/backend/src/main/java/org/booklore/controller/BookdropFileController.java).
  Grant the local Grimmory account **Access Bookdrop** and set `GRIMMORY_BOOKDROP=true`.
  The permission also lets that account manage Bookdrop in Grimmory. The hub
  only reads pending files and matches by ISBN or normalized title and author
  surname. It uses Grimmory's creation time when available and keeps Journey
  timestamps in order. Needs attention uses the age of a currently pending file
  and links to the review page.
- **Syncing** uses [folder status](https://docs.syncthing.net/rest/db-status-get.html) and
  the [active downloads list](https://docs.syncthing.net/rest/db-need-get.html) on the
  receiving device. The hub requires a unique Book matching the first two
  path components (`Author/Title/`) and a recognizable file extension for its
  Format. Other active transfers appear as a folder-level notice for Admins.
  Transfer paths stay in memory during polling.
- **Audiobook inbox** stays unobserved. Audiobookshelf exposes library items and
  scan operations. The inbox is outside that API.

Failed library and Match refreshes retry after 30 seconds, 60 seconds and 2 minutes,
bounded by their normal interval. A success resets the retry schedule.

Book pages give Readers their read state and links into Services that hold their
Books. Admins can also see acquisition states and the Journey timeline. The
timeline displays relative age with the Reader’s local time, or the hub’s local time without JavaScript.
The exact UTC value is in the time element. On the way and Book pages link
warnings to the Service where an Admin can act. SQLite keeps Journey history
across restarts and expires it 90 days after arrival or after the Format leaves
the observed acquisition stages.

Needs attention lists stages past their wait limits, failures from the latest
LazyLibrarian attempt for a Wanted Format when `getHistory` is accessible, and
ambiguous or failed Matches for Books in Followed series. A failed Match requires
evidence of a possible copy, such as the same Book name and author with conflicting identity
details. Stale or Unavailable Services also appear here. The page links to Books
and the Services where Admins can investigate. On Home, Needs attention appears above Continue when it has items.

## HTTP endpoints

| Endpoint | Response |
|---|---|
| `GET /` | Server-rendered dashboard. The visible sections refresh roughly every 20 seconds |
| `GET /series/search` | Administrator search for a series to follow |
| `GET /series/{id}`, `GET /series/{id}/books/{bookId}` | Reading order and book detail |
| `GET /books/reading/{service}/{itemId}` | Visible Continue Book outside a Followed series |
| `GET /books/acquisition/{key}` | Admin-only Book detail for a tracked Journey outside a Followed series |
| `POST /series/{id}`, `POST /series/{id}/books/{bookId}` | Follow or unfollow, Mark as read or unread, and Want this for one Format |
| `GET /api/continue` | Visible library sections with personal progress or household recents |
| `GET /api/services` | Visible service tiles with counts, health and freshness |
| `GET /api/status` | Legacy viewer and visible tile-probe statuses |
| `GET /healthz` | Hub liveness, also checked by `library-hub healthcheck` |

The dashboard JSON includes `updated_at` where freshness is tracked, with
`stale_since` and a sanitized error code when applicable. Authentik identity
headers are evaluated per request. Responses use `Cache-Control: no-store` and `Referrer-Policy: no-referrer`. Service health
probes treat a redirect as reachable and stop at that response.

The footer and startup log show the build version. Adapter failures log a
sanitised code and HTTP status when available. Admins see recovery hints in
Needs attention for failed Services and Bookdrop, Syncthing, Hardcover and
BookBridge progress checks.

## Code map

- `cmd/library-hub` reads process configuration and starts the HTTP server.
- `app` wires the Services and workers together. It contains HTTP routes, Reader
  identity, the POST guard, and the view models and embedded assets.
- `adapters` translates Service APIs into the hub's shared catalogue, progress
  and observation data.
- `match` classifies file extensions and resolves Book identity for Followed
  series, Journeys, Bookdrop and Syncthing.
- `poll` schedules refreshes, probes Service health, tracks snapshot freshness
  and runs the Bookdrop and Syncthing observers.
- `store` owns SQLite and its transactions for snapshots, Followed series,
  Matches, Read records and Journeys. The legacy `book_journeys.kind` column
  stores Format and the persisted `inbox` stage labels Bookdrop for ebooks.

## Local checks and release

From the repository root, try the image with synthetic identity headers. This
loopback-only smoke run leaves `HUB_TRUSTED_PROXIES` unset. The hub accepts headers
from any peer in that mode and warns at startup and in the Admin’s Needs
attention. Set the address or CIDR of the sign-in proxy for deployed instances.

```sh
docker build --build-arg VERSION=0.10.0 -t library-hub:0.10.0 hub/
docker run -d --rm --name library-hub-smoke --read-only --cap-drop=ALL \
  --security-opt=no-new-privileges:true --tmpfs /tmp:rw,noexec,nosuid,nodev \
  -v /data -p 127.0.0.1:8080:8080 library-hub:0.10.0
curl -fsS -H 'X-authentik-username: test-reader' http://localhost:8080/
curl -fsS -H 'X-authentik-groups: readers|authentik Admins' http://localhost:8080/api/services
docker exec library-hub-smoke /library-hub healthcheck
docker stop library-hub-smoke
```

Run `go test -race ./...` and `go vet ./...` from `hub/`. After merging a release,
an annotated `vX.Y.Z` tag publishes `ghcr.io/<owner>/library-hub:X.Y.Z` (and `X.Y`). Deploy
by setting the pinned tag in `stack/compose.yaml` and redeploying the `books` stack.
Back up the SQLite database before upgrading to 0.6.0. The hub migrates the
reserved Journey table and retains existing snapshots, Followed series, Matches
and Read records. Rolling back requires restoring the earlier image tag and the
pre-upgrade database backup.
