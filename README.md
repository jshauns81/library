# Book Hoard

Book Hoard is a series-first family library hub for a self-hosted book stack. Home is a bookcase: one shelf for each live Series in **Reading order**, the Book a Reader is reading facing out at their place, and finished Books on the pile under the dragon. A Series or Book page shows its Reading order and Owned Formats.

Admins search from the empty shelf, ask LazyLibrarian for missing Books with **Get it**, and answer **Try again** or **I'll find it myself** when a Book fails. Service health is a small dot on the case; Service and Journey detail, including **Needs attention**, is on the unlinked `/workshop` page ([ADR 0016](docs/adr/0016-the-bookcase-is-home.md)).

The installable app shipped in 0.18.0 and is always on: the bookcase can be added to a phone's home screen, and a device keeps the bookcase and its covers to open without a connection. **Listen** and **Save for offline** shipped with it and are off until `HUB_SECRET_KEY` is set, which should wait until the [sign-in trial](docs/trial-on-a-phone.md) passes on a real phone ([ADR 0024](docs/adr/0024-the-first-build-of-listen-narrows-earlier-decisions.md)).

Join requests and Approve, Sharing, Notices and the app's own reader are built and not released. Each stays off until its settings are given; [operations](docs/operations.md#the-family-app) says which, and what has not been tried yet.

| Connection | What it supplies |
|---|---|
| Audiobookshelf | Owned audiobooks, listening progress, and Read state |
| Grimmory | Owned ebooks, recently added Books, and optional Bookdrop observations |
| LazyLibrarian | Wanted and Downloading states, with **Want this** and the bookcase's requests available to Admins, and the optional Keeper |
| BookBridge | Reading positions for configured Readers |
| Hardcover | Series membership, Reading order, Novellas, and Omnibuses |
| Syncthing | Optional Syncing observations from the receiving device |

## Screenshots

These screenshots use a synthetic household and book catalogue.

| The bookcase on a phone | Connected series and Reading order |
|:---:|:---:|
| ![Phone Home: the Book being read faces out on the top shelf, with the dragon on the finished pile above it](docs/images/home.png) | ![Series page with crossing Series in the Weave and the Novels only filter](docs/images/series.png) |

![The whole bookcase on a desktop: every live Series on its own shelf, with the dragon and the empty shelf for search](docs/images/wall.png)

![Book page with the current Novella highlighted where two Series meet, with faint lines for nearby crossings](docs/images/book.png)

## Quick start

1. Copy [.env.example](.env.example) to an untracked `.env` or add the values to a private Dockhand stack environment. Set the storage paths, SSO subnet and addresses, and required database secrets. Supply the URLs and credentials for the connections you want. Set `HARDCOVER_TOKEN` to enable Series search and refresh.
2. Copy [services.example.json](hub/app/services.example.json) to `${APPDATA}/library-hub/app/services.json` on the deployment host and set the Service URLs and optional Reader identity aliases there. Create the file before starting Compose so Docker can mount it as a read-only file.
3. Start the `books` stack from the repository root. In Dockhand, create an internal stack named `books` using [stack/compose.yaml](stack/compose.yaml) and the private stack environment.

   ```sh
   docker compose --env-file .env -f stack/compose.yaml up -d
   ```

4. Join the Authentik proxy outpost to the private SSO network at `SSO_PROXY_IP`. Set up the [Authentik proxy application](authentik/README.md) and route `HUB_HOST` through it to the hub on port `8080`. If LazyLibrarian uses the seedbox relay, start the [relay stack](relay/compose.yaml) after the SSO network exists.
5. Sign in at `HUB_HOST`. As an Admin, type a Series name on the bookcase; the best match from Hardcover arrives as a shelf, and the plus at its end gets every missing Book and follows the Series. Check the [startup log and Service verification steps](docs/operations.md#verify-the-hub) to confirm the connections you configured.

## Hub configuration

Defaults below are for the hub process. The supplied Compose stack defaults `HUB_TRUSTED_PROXIES` to `SSO_PROXY_IP/32` and supplies Service addresses from the deployment environment. Required settings for each optional connection apply only when you enable it. Durations use Go syntax such as `90m` or `72h`, must be above zero and may be at most 365 days. The hub refuses to start when a duration, `HUB_KEEPER_MODE`, `GRIMMORY_BOOKDROP`, `HUB_LISTEN_JOIN_BYTES`, `HUB_PUSH_SUBJECT` or `HUB_SECRET_KEY` has a value it cannot use. This table is the only list of hub settings; other docs link here.

| Environment variable | Required? | Default | Purpose |
|---|---|---|---|
| `PORT` | Optional | `8080` | HTTP listener port. |
| `HUB_CONFIG` | Optional | `/config/services.json` | Service tiles and Reader identity aliases. Falls back to the embedded example if the file is absent. |
| `HUB_TITLE` | Optional | Title from the config file | Browser title suffix. The bundled config yields **Book Hoard**. |
| `HUB_ADMIN_GROUP` | Optional | `authentik Admins` | Authentik group that grants Admin access. |
| `HUB_TRUSTED_PROXIES` | Optional in Compose | `127.0.0.1/32,::1/128` | Comma-separated proxy IP addresses or CIDR prefixes allowed to send requests and sign-in headers. Override in `.env` when needed. |
| `HUB_ALLOW_ANY_PEER` | Optional | `false` | Set to `true` for local testing behind container port forwarding. Overrides the trusted proxy list and shows a warning. |
| `HUB_DB` | Optional | `/data/hub.db` | Persistent SQLite database path inside the container. |
| `HUB_LIBRARY_INTERVAL` | Optional | `5m` | Refresh interval for Audiobookshelf, Grimmory, and library Matches. |
| `HUB_DOWNLOAD_INTERVAL` | Optional | `30s` | Refresh interval for LazyLibrarian, BookBridge health, Bookdrop, and Syncthing. |
| `HUB_WANTED_LIMIT` | Optional | `72h` | Time in Wanted before a Journey needs attention. |
| `HUB_DOWNLOADING_LIMIT` | Optional | `24h` | Time in Downloading before a Journey needs attention. |
| `HUB_BOOKDROP_LIMIT` | Optional | `1h` | Time pending in Bookdrop before the queue or a Journey needs attention. |
| `HUB_ADAPTER_TIMEOUT` | Optional | `20s` | Request budget used by library and acquisition adapters. Health probes have their own timeout. |
| `HUB_KEEPER_MODE` | Optional | `off` | The Keeper's mode: `off`, `observe` (record decisions, write nothing) or `act`. In every mode it pauses an author that an earlier `act` run added and left active. See [the Keeper](docs/operations.md#the-keeper). |
| `HUB_KEEPER_REFILE_AFTER` | Optional | `6h` | Time an ebook stays Wanted with no accepted download before the Keeper considers a Refile. |
| `HUB_KEEPER_GIVE_UP_AFTER` | Optional | `72h` | Time a Format stays Wanted before the Keeper gives up and marks its Journey as Failed. |
| `HUB_SECRET_KEY` | Required for Listen, Join requests, Sharing, Notices and Read | Empty | 32 random bytes in base64 (`openssl rand -base64 32`). Seals the keys and logins the hub keeps for each Reader. Empty leaves Listen as a link to Audiobookshelf and the other parts off. See [Listen](docs/operations.md#listen-and-the-installable-app) and [the family app](docs/operations.md#the-family-app). |
| `HUB_LISTEN_JOIN_BYTES` | Optional | `4294967296` | Most space, in bytes, that joined audiobooks may take beside the database. |
| `HUB_LISTEN_JOIN_KEEP` | Optional | `168h` | A joined audiobook nobody has played for this long is removed. |
| `AUTHENTIK_URL` | Required for Join requests | Empty | Base URL of the sign-on's API, reachable from the hub. |
| `AUTHENTIK_TOKEN` | Required for Join requests | Empty | A sign-on API token that may read, switch on, switch off and remove users and add them to the Reader group. |
| `HUB_READER_GROUP` | Required for Join requests | Empty | The sign-on group Approve adds a Reader to. It must not be `HUB_ADMIN_GROUP`: while it is, Join requests stay off and the Readers page says so. |
| `HUB_JOIN_PATH` | Required for Join requests | Empty | The sign-on user path the public page files a Join request under. |
| `HUB_PERSONAL_EBOOK_ROOT` | Optional | Empty | Folder, as Grimmory sees it, that holds each Reader's Personal library at `<root>/<reader>`. Empty makes no Personal library for ebooks. |
| `HUB_PERSONAL_AUDIO_ROOT` | Optional | Empty | The same folder as Audiobookshelf sees it, for audiobooks. |
| `GRIMMORY_ADMIN_USERNAME` | Required for Sharing and for a Grimmory user in Approve | Empty | A Grimmory admin, apart from the hub's read-only Service account. Approve and Sharing make users and libraries with it. |
| `GRIMMORY_ADMIN_PASSWORD` | Required for Sharing and for a Grimmory user in Approve | Empty | Password for that Grimmory admin. |
| `BOOKBRIDGE_ADMIN_TOKEN` | Optional | Empty | Token for BookBridge's admin API (`openssl rand -hex 32`), given to BookBridge as `ADMIN_API_TOKEN`. With it Approve sets up a BookBridge reader. |
| `HUB_PUSH_SUBJECT` | Optional | Empty | `https://<HUB_HOST>` or a `mailto:` address the hub names itself by to a phone's push service. Empty leaves Notices in the app only. |
| `ABS_URL` | Required for Audiobookshelf | Empty | Audiobookshelf base URL reachable from the hub. |
| `ABS_TOKEN` | Required for Audiobookshelf | Empty | Admin API token with access to the household libraries and Reader progress. Listen also uses it to make each Reader's key. |
| `GRIMMORY_URL` | Required for Grimmory | Empty | Grimmory base URL reachable from the hub. |
| `GRIMMORY_USERNAME` | Required for Grimmory | Empty | Local Service account with access to the household libraries. |
| `GRIMMORY_PASSWORD` | Required for Grimmory | Empty | Password for the local Service account. |
| `GRIMMORY_BOOKDROP` | Optional | `false` | Reads the Bookdrop queue. Requires Grimmory and **Access Bookdrop** for the Grimmory account. Configure LazyLibrarian to match pending files to Journeys. |
| `SYNCTHING_URL` | Required for Syncthing | Empty | Base URL of the receiving Syncthing instance. |
| `SYNCTHING_API_KEY` | Required for Syncthing | Empty | REST API key for the receiving instance. |
| `SYNCTHING_FOLDERS` | Required for Syncthing | Empty | Comma-separated folder IDs to observe. |
| `LAZYLIBRARIAN_URL` | Required for LazyLibrarian | Empty | LazyLibrarian base URL including its deployment path, if any. |
| `LAZYLIBRARIAN_API_KEY` | Required for LazyLibrarian | Empty | Read-only key for status and matching, or a full key to enable **Want this**, the bookcase's requests and the Keeper's `act` mode. |
| `BOOKBRIDGE_URL` | Required for BookBridge | Empty | Direct BookBridge web URL on the private SSO network. |
| `BOOKBRIDGE_PROGRESS_READERS` | Required for BookBridge progress | Empty | Comma-separated single sign-on usernames whose BookBridge positions the hub may read. |
| `BOOKBRIDGE_REMOTE_AUTH_HEADER` | Optional | `X-authentik-username` | Identity header matching BookBridge's `REMOTE_AUTH_HEADER`. |
| `HARDCOVER_TOKEN` | Required for search and Series refresh | Empty | Access token for the Hardcover catalogue. |
| `BL_CATALOG_URL` | Optional | Empty | BL Catalog base URL. It names and orders Warhammer shelves and supplies their covers. |
| `LAZYLIBRARIAN_BOOK_IDS` | Optional | Empty | Set to `hardcover` when LazyLibrarian names Books by Hardcover Book ID, so the bookcase can ask for a Book LazyLibrarian has no record of. |
| `OLLAMA_URL` | Optional | Empty | Native API base of a local Ollama host reachable from the hub. Empty leaves Proposals to rules and questions alone. See [Ollama Proposals](docs/operations.md#ollama-proposals). |
| `OLLAMA_MODEL` | Required for Ollama | Empty | Installed name of a local chat model that supports structured output, including its tag. |
| `OLLAMA_EMBED_MODEL` | Required for Ollama | Empty | Installed name of a local embedding model, including its tag. |
| `TZ` | Optional (container runtime) | `Etc/UTC` in `.env.example` | Hub time zone for timestamps rendered without JavaScript. |

## Security model

- Authentik handles single sign-on and sets the `X-authentik-*` identity headers. The hub publishes no host port, accepts requests from the configured proxy peers, and requires a Reader username for pages and APIs. Only `/healthz` and static assets can be opened without signing in. See [ADR 0004](docs/adr/0004-trust-sso-headers-on-private-network.md).
- State-changing forms require a signed-in Reader, a same-origin request, and a per-Reader CSRF token. The Content Security Policy limits scripts, styles, images, connections, and form targets to the same origin and prevents framing. See [ADR 0008](docs/adr/0008-two-write-actions.md).
- The Keeper is the only part of the hub that writes to a Service without a confirmation. It is off unless `HUB_KEEPER_MODE` enables it. See [ADR 0017](docs/adr/0017-the-keeper-writes-to-lazylibrarian.md).
- Compose uses a read-only root filesystem, drops Linux capabilities, and disables privilege escalation. SQLite writes to a private `/data` volume. Keep secrets in the private deployment environment and the deployment's `services.json` outside Git. See [ADR 0001](docs/adr/0001-public-repo-private-config.md).

## Project docs

- [Agent and contributor guide](AGENTS.md) and [glossary](GLOSSARY.md)
- [Architecture decisions](docs/adr/) and [product design](docs/design.md)
- [Architecture](docs/architecture.md) and [operations](docs/operations.md)
- [Hub development, API connections, and smoke test](hub/README.md)

GitHub-hosted CI runs Go formatting, vet, staticcheck, race tests, both Compose config checks, a hub image build, and the leak scan. Annotated `vX.Y.Z` tags publish hub images to GHCR as `X.Y.Z`, `X.Y` and `latest`. [stack/compose.yaml](stack/compose.yaml) pins the hub version the stack runs.
