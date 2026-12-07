# Operations

Set the shell variables used by these commands from your private deployment
environment. See [.env.example](../.env.example) for their names.

## Settings that live inside app databases

### BookBridge remote auth

When the hub reads BookBridge progress, `REMOTE_AUTH_TRUSTED_PROXIES` must include
the hub's SSO-network address alongside the auth proxy's. This BookBridge database
setting overrides environment variables. Change it in BookBridge's Settings UI
or use the recipe below after backing up `data/database.db`. For deployments
without hub progress, use just the auth proxy's address. Enable BookBridge web login
and remote auth before verifying the feed.

```sh
docker exec -i abs-kosync-bridge python3 - <<PY
import sqlite3; c = sqlite3.connect('/data/database.db', timeout=20)
for k, v in [('REMOTE_AUTH_ENABLED', 'true'), ('REMOTE_AUTH_HEADER', 'X-authentik-username'),
             ('REMOTE_AUTH_TRUSTED_PROXIES', '$SSO_PROXY_IP/32,$SSO_HUB_IP/32')]:
    c.execute('update settings set value=? where key=?', (v, k))
c.commit()
PY
docker restart abs-kosync-bridge
```
Trusting the hub's address lets it act as any BookBridge user. The hub uses
that access only to read the progress feed for Readers listed in
`BOOKBRIDGE_PROGRESS_READERS`. Each Reader's BookBridge username must equal
their Authentik username. Set `BOOKBRIDGE_URL=http://bookbridge-sso:5757` in the
hub environment so the request leaves from the hub's SSO address, and match
`BOOKBRIDGE_REMOTE_AUTH_HEADER` to BookBridge's `REMOTE_AUTH_HEADER`.

To verify, request the progress feed over the private network without a session
or identity header. An unauthenticated request with `Accept: application/json`
must return HTTP 401. Run this from a client that can reach the BookBridge web
listener and has `BOOKBRIDGE_URL` set to that direct address.

```sh
curl -sS -o /dev/null -w '%{http_code}\n' -H 'Accept: application/json' \
  "${BOOKBRIDGE_URL%/}/api/status/progress"
```

Sign in to Book Hoard as a listed Reader with a saved KoSync position for a
Matched Book in a Followed series. After a refresh, check for that reading
position on Home or the Book page. The startup log should include
`BookBridge progress`. A healthy BookBridge tile checks only its health
endpoint. If **Needs attention** reports a refused sign-in or the hub logs
`bridge_remote_auth_refused`, verify that the request reaches BookBridge from
`SSO_HUB_IP`, the two header settings agree, and the Reader has an active
BookBridge login. A hint that web login is required means the anonymous feed
responded successfully.

### Grimmory OIDC

Grimmory caches the `app_settings` table. Restart it after changing these values.

| name | value |
|---|---|
| `oidc_enabled` | `true` |
| `oidc_force_only_mode` | `false` (keeps local login and OPDS working) |
| `oidc_provider_details` | `{"providerName":"…","clientId":"$GRIMMORY_OIDC_CLIENT_ID","issuerUri":"https://$AUTH_HOST/application/o/grimmory/","scopes":"openid profile email","claimMapping":{"username":"preferred_username","name":"name","email":"email","groups":"groups"}}` |
| `oidc_auto_provision_details` | `{"enableAutoProvisioning":false,"allowLocalAccountLinking":true,"defaultPermissions":[],"defaultLibraryIds":[]}` |
| `oidc_provider_client_secret` | the secret, piped (never echoed): `... convert(unhex('<hex>') using utf8mb4)` |

With auto-provisioning off, each reader needs a Grimmory user whose email matches their Authentik email.

### LazyLibrarian import languages

The hub asks LazyLibrarian for English Books only ([ADR 0018](adr/0018-one-english-book-per-position.md)), but
a Series or author added inside LazyLibrarian imports whatever its own setting allows. Keep **Config → Languages →
Import languages** (`IMP_PREFLANG`) to English codes only. The default is `en, eng, en-US, en-GB, English`; `All`
lets translations in. A Book with no language gets one guessed from its text, then its ISBN, and an `Unknown` result
is rejected. Leave the LibraryScan options that make language ignorable (`NO_LANG`, and `IMP_IGNORE` with it) off.
A Book added by hand in LazyLibrarian is only warned about, not blocked.

## Verify single sign-on

```sh
for host in "$HUB_HOST" "$BRIDGE_HOST" "$SEEDBOX_PUBLIC_HOST"; do
  curl -sS -o /dev/null -w "$host %{http_code} %{redirect_url}\n" "https://$host/"
done
# expect 302 -> https://<host>/outpost.goauthentik.io/start...
curl -fsS "https://$READER_HOST/api/v1/public-settings" # look for "oidcEnabled":true
```

`authentik/setup.py` sets the library proxy's Unauthenticated Paths to `^/assets/`, so the static files load
without a session and a CDN in front of the hub can cache them. Every other hub path still needs sign-in.
The installable app depends on this: its manifest, its icons and its service worker script are all under `/assets/`,
and a phone fetches them with no session. See [Listen and the installable app](#listen-and-the-installable-app).

```sh
curl -sS -o /dev/null -D - "https://$HUB_HOST/assets/hoard.css" | grep -iE '^(HTTP|cache-control|cf-cache-status)'
# expect 200, no Set-Cookie, and on a Cloudflare-proxied hostname cf-cache-status: HIT after the first request
```

Pages link each asset with `?v=<hash>`, and only that URL is cached for a year. A CDN's own browser-cache setting
can override the 5-minute lifetime of unversioned URLs. Cloudflare raises it to its 4-hour default unless Browser
Cache TTL is set to Respect Existing Headers. Pages no longer use unversioned URLs.

## Verify the hub

### Startup log

Run `docker logs library-hub 2>&1 | grep 'library-hub started'` and compare the
version with the footer. With all sources configured, the line looks like this.

```text
library-hub started version="0.18.1" port=8080 db_path="/data/hub.db" sources="abs, grimmory, lazylibrarian, bridge, Bookdrop, Syncthing, Hardcover, BookBridge progress, Ollama" trusted_proxies=restricted keeper=off
```

The source list shows which jobs were enabled. Check **Needs attention** to see
whether their refreshes succeeded. The hub's root filesystem is read-only.
Keep `HUB_DB` on the writable `/data` volume for SQLite and its WAL files.
The container provides a temporary filesystem at `/tmp`.

### Trusted proxies

1. Set `HUB_TRUSTED_PROXIES` to the sign-in proxy's peer address or CIDR. The
   supplied Compose stack defaults it to `SSO_PROXY_IP/32`. Look for
   `trusted_proxies=restricted` in the startup line.
2. Sign in through Authentik and confirm Home reflects the signed-in Reader.
   Requests from the trusted proxy without a username receive HTTP 401 on pages and APIs.
   Verify that a Reader outside `HUB_ADMIN_GROUP` cannot see the Admin sections.
3. From a different peer that can reach the hub on a private stack network,
   run the request below and expect HTTP 403. The hub checks the socket peer,
   so forwarding headers cannot grant trust.

   ```sh
   curl -sS -o /dev/null -w '%{http_code}\n' \
     -H 'X-authentik-username: test-reader' http://library-hub:8080/
   ```

4. Run `docker exec library-hub /library-hub healthcheck` and expect exit status 0.
   Loopback `/healthz` is available to this check.

When the proxy list is empty, the hub trusts only `127.0.0.1` and `::1`.
Explicitly setting `HUB_ALLOW_ANY_PEER=true` overrides the list, logs
`trusted_proxies=trust-all`, and adds a **Trusted proxies** hint to **Needs attention**.

### Grimmory Bookdrop

1. Set `GRIMMORY_BOOKDROP=true`, configure Grimmory in the hub environment,
   and grant **Access Bookdrop** to the local Grimmory
   account the hub uses. Confirm that account can open Grimmory's Bookdrop review
   page and that the startup source list includes `Bookdrop`.
2. After a download polling interval, open Home as an Admin and compare the
   Grimmory tile's pending count with Grimmory's Bookdrop queue. If the oldest
   pending file is older than `HUB_BOOKDROP_LIMIT`, check for one queue item
   in **Needs attention** with a link to Grimmory's review page.
3. With LazyLibrarian configured and a pending ebook that matches an active
   Journey, refresh Book Hoard after a download polling interval. As an Admin, check
   **On the way** or the Book's Journey timeline for **Bookdrop**. A pending
   Journey past `HUB_BOOKDROP_LIMIT` appears in **Needs attention** with a link
   to Grimmory's review page.
4. If a **Bookdrop** refresh hint appears, check the Grimmory account and its
   permission for HTTP 401 or 403, and make sure the hub can reach Grimmory's
   `GET /api/v1/bookdrop/files` endpoint. The count comes from
   `GET /api/v1/bookdrop/notification` when available and falls back to the
   pending files returned by the list.

### Syncthing

1. Set `SYNCTHING_URL` to the receiving instance's REST base URL, set its
   `SYNCTHING_API_KEY` privately, and set `SYNCTHING_FOLDERS` to the
   comma-separated folder IDs from that instance. Confirm the startup source
   list includes `Syncthing`.
2. Confirm the folder is syncing on the receiving device. During an active
   transfer lasting at least a poll, a recognizable `Author/Title/file.ext`
   path for a unique active Book and Format should show **Syncing** under
   **On the way**. Other active transfers appear as folder-level activity.
3. For a **Syncthing** refresh hint, check that the hub can reach the receiving
   GUI or REST listener and that the key and folder IDs belong to that
   instance. The hub checks `GET /rest/db/status` and, while a folder is
   syncing, `GET /rest/db/need`. An idle folder can be healthy with no Syncing card.

### Ollama Proposals

1. On the existing Ollama host, install a local chat model that supports structured output and a local
   embedding model. Use their installed names, including tags where applicable.
2. Set `OLLAMA_URL` to the native API base reachable from the hub container, for example
   `http://ollama.lan:11434`. Set `OLLAMA_MODEL` and `OLLAMA_EMBED_MODEL` to the two installed names.
   Leave `OLLAMA_URL` empty to use rules and Continue questions alone.
3. Redeploy the hub with those settings. On Home, the Admin-only **Ollama** Service tile reports whether
   the models are reachable. The hub keeps retrying during an outage. A 24-hour outage releases waiting
   copies to the usual rule questions.
4. Use **Export Proposals (JSON)** on that tile to review evidence, model reasons and outcomes. Reader
   identifiers appear on answer events. Treat the export as household data.

### The Keeper

The Keeper looks after Wanted Formats after each LazyLibrarian poll. Three settings control it.

| Setting | Default | Meaning |
|---|---|---|
| `HUB_KEEPER_MODE` | `off` | `off` decides nothing. `observe` records what the Keeper would do and writes nothing. `act` carries the decisions out. In every mode the Keeper still pauses an author that an earlier `act` run added and left active. |
| `HUB_KEEPER_REFILE_AFTER` | `6h` | Time an ebook stays Wanted with no accepted download before a Refile is considered. |
| `HUB_KEEPER_GIVE_UP_AFTER` | `72h` | Time a Format stays Wanted before the Keeper gives up on it. |

Start with `observe`. Each decision logs one line and is stored once in the `keeper_decisions` table of `HUB_DB`.

```text
keeper action=refile_author format=ebook mode=observe outcome=observed reason=various book="<LazyLibrarian BookID>"
```

Run `docker logs library-hub 2>&1 | grep 'keeper action='` to review them. The table also holds the Book title and a
detail field. For a Refile the detail gives the number of source results, the author ID the Book came from (`from=`)
and the author it went to (`to=`). To reverse a Refile, move the Book back to the `from` author in LazyLibrarian.

Change to `act` when the observed decisions look right. `act` needs a full LazyLibrarian API key. Decisions made in
`observe` are then carried out, and each action runs once for a Book and Format. Outcomes are `observed`, `done`,
`no_route`, `waiting` (nothing to act on yet, or a source that failed), `error`, `retried` and `dismissed`. An
`error` on a Refile is not repeated, and its Book stays under the `from` author.

An Admin answers the Keeper from the bookcase. A Book the Keeper gave up on shows there as failed. **Try again**
searches again, clears the mark and gives the Format a full `HUB_KEEPER_GIVE_UP_AFTER` before the Keeper may give up
again (`retried`). **I'll find it myself** tells LazyLibrarian to stop and the Keeper never wants that Format again
by itself (`dismissed`). Each logs one line with `mode=admin`:

```text
keeper action=retry format=ebook mode=admin outcome=done book="<LazyLibrarian BookID>"
keeper action=dismiss format=ebook mode=admin outcome=done book="<LazyLibrarian BookID>"
```

The Keeper looks after an author it adds. The detail of the Refile shows `adding=<name>`, then `added=<id>`, then
`paused=<id>`. While `paused=` is missing the reason is `author_not_paused` or `interrupted`, and every pass tries
the pause again, in every mode, until LazyLibrarian's index shows the author Paused. When that works the log has one
line and the table one `pause_author` row:

```text
keeper action=pause_author format=ebook mode=observe outcome=done reason=recovered book="<LazyLibrarian BookID>"
```

`paused=gone` means someone removed the author, and `paused=absent` that LazyLibrarian never added it. A Refile that
stays `author_not_paused` for more than a few polls needs a look: pause or remove the author named in `added=`.

Reasons for a Refile with `no_route`:

| Reason | Meaning |
|---|---|
| `title_too_generic` | The title has fewer than two words or ten letters. The source was not searched. |
| `found_before` | LazyLibrarian accepted a result for the ebook before, so the author is not the problem. |
| `no_results` | No ebook result lists exactly this title. |
| `current_author_listed` | A result lists the Book under the author it already has. |
| `no_agreement` | No two distinct results agree on Various or on one personal name. |
| `author_unconfirmed` | The agreed name is not in LazyLibrarian's index and `findAuthorID` did not return an author with that name. |
| `author_exists` | `addAuthor` resolved the name to an author LazyLibrarian already had under another spelling. That author was not paused and the Book did not move. |
| `ambiguous_author` | Two authors in the index carry the agreed name. |
| `unknown_author`, `same_author` | The index does not show where the Book is now, or it is already under the agreed author. |
| `source_unavailable` | The source search, the author lookup or one of LazyLibrarian's lists failed six times. The waits were 30 minutes, then double each time up to 12 hours. |

To have the Keeper consider a Refile again, delete its row from `keeper_decisions` while the hub is stopped.

One pass searches the source for two Books, sends at most five writes to LazyLibrarian and starts nothing new after
60 seconds. It also stops starting work as soon as Want this or a request from the bookcase waits for
LazyLibrarian, so an Admin never waits long for it. When work is left over the log says
`keeper pass deferred work` with `reason=write_limit`, `reason=time_limit` or `reason=admin_waiting`, and the next
pass continues. A whole Series asked for from the bookcase is sent one Book at a time, and polls and Keeper passes
run between those Books.

The Keeper decides nothing about a Wanted Format until Grimmory and Audiobookshelf have each loaded their catalogue
in the last three hours. A Match the hub already has does not replace a fresh catalogue. It counts as a held copy
only when both the wanted record and the library copy were matched on an identifier or a confirmation. The Keeper
does not unqueue a Format against a Rejected pairing, or one an Admin asked for with Want this or from the
bookcase, and it does not want again a Format an Admin let go with I'll find it myself. Ask for such a Format
yourself, from the bookcase or with Want this. A Format the Keeper unqueued as held shows on the bookcase as here
while the library still lists the copy.

### Listen and the installable app

Listen plays an audiobook in the app's own player, and the hub fetches it from Audiobookshelf as the Reader
([ADR 0020](adr/0020-the-hub-acts-as-the-reader.md),
[ADR 0024](adr/0024-the-first-build-of-listen-narrows-earlier-decisions.md)). It needs Audiobookshelf configured
(`ABS_URL` and an admin `ABS_TOKEN`) and one new secret.

| Setting | Default | Meaning |
|---|---|---|
| `HUB_SECRET_KEY` | Empty | 32 random bytes in base64. Seals the Audiobookshelf key the hub keeps for each Reader. Empty leaves Listen off. |
| `HUB_LISTEN_JOIN_BYTES` | `4294967296` (4 GiB) | Most space joined audiobooks may take beside the database, in bytes. A Book whose files add up to more is not joined. |
| `HUB_LISTEN_JOIN_KEEP` | `168h` | A joined audiobook nobody has played for this long is removed. |

**The secret.** Make one and set it as a secret variable of the stack, never in a tracked file.

```sh
openssl rand -base64 32
```

A value that does not decode to exactly 32 bytes stops the hub at startup with
`HUB_SECRET_KEY must be 32 bytes in base64 (openssl rand -base64 32)`. Without the secret the hub starts, Listen stays
a link to Audiobookshelf, and the log says so once after the startup line:

```text
Listen is off: HUB_SECRET_KEY is not set, so audiobooks open in Audiobookshelf.
```

Listen is also off, with no line of its own, when Audiobookshelf is not configured. To check from the SSO network,
`GET /api/listen` as a signed-in Reader answers `"enabled":true` or `"enabled":false`.

Back the secret up apart from the database. The database holds each Reader's key only in sealed form, and a copy of
the database together with the secret opens every one of them. Losing or changing the secret loses nothing a Reader
notices: a sealed key that no longer opens counts as none, and on that Reader's next Listen the hub removes the old
key in Audiobookshelf and makes a new one. The secret also signs the Reader token on forms, so tokens outlive a
restart. A change of secret ends them: the player asks for a new token by itself, and any other open page needs a
reload.

**Per-Reader keys.** The first time a Reader Listens, the hub makes an Audiobookshelf API key bound to their user and
logs `listen: made an Audiobookshelf key for a Reader`. Audiobookshelf lists it under Settings, API Keys as
`book-hoard:<sign-on username in lower case>`, with no expiry. The hub matches a Reader to an Audiobookshelf user by
the alias in `identity_mappings`, then the username, then the email, and only among active, unlocked users. The
sign-on must not let a person change their own email without verifying it: a Reader matched by email is given a key
that never expires for whichever Audiobookshelf user holds that address, so an unverified change would hand them
another Reader's Books and progress. The
sealed key is a row in the `reader_credentials` table of `HUB_DB`, with the Reader, the Audiobookshelf user ID and
the key's ID.

- To replace a Reader's key, delete it in Audiobookshelf. Audiobookshelf refuses the old key on the hub's next call
  as that Reader, and the hub drops its row and makes a new key.
- A kept key is used only while it belongs to the user the Reader matches now. The hub looks the match up again
  every five minutes. After a change to `identity_mappings`, or when a user is removed and made again, the Reader's
  next Listen after that removes the old key and makes one for the right user, and logs
  `listen: dropped a key for an account the Reader no longer matches`.
- To stop the hub acting as a Reader, deactivate or remove their Audiobookshelf user first, then delete the key.
  The hub makes no key for a user that is not active. It answers `no_account`, and the page offers
  **Open in Audiobookshelf**.
- A Reader with no Audiobookshelf user, or with two that both fit, gets no player. `GET /api/listen/<item>` answers
  409 `no_account` for them.

**Joined audiobooks.** A Book held as one audio file is relayed from Audiobookshelf as it is and takes no space. A
Book held as several MP3 files of one sample rate is joined once into one file, kept in a `joined` folder beside
`HUB_DB`: `/data/joined/` in the `library-hub-data` volume of the supplied stack. Files are named
`<item>-<version>.mp3`, and a join in progress ends in `.part`. Size the volume for `HUB_LISTEN_JOIN_BYTES` on top
of the database and covers. Before each join, and once an hour, the hub removes files nobody has played for
`HUB_LISTEN_JOIN_KEEP`, then the least recently played until the next one fits. A file played in the last five
minutes is never removed to make room, so with the folder full of Books being played a new join waits. Deleting a
file by hand is safe: the next Listen joins it again. The folder needs no backup.

```text
listen: joined a Book files=3 bytes=<size> seconds=<time taken>
listen: a Book was not joined state=unsupported reason=sample_rate
```

Reasons are `sample_rate` (the files differ), `format` (a file holds no MP3 audio), `too_large` and `join` (a file
could not be fetched, or Audiobookshelf sent nothing for 60 seconds; the hub tries again after two minutes) and `busy` (four joins were already running or waiting, or the folder
was full of Books being played; the hub tries again when the Reader next opens the Book). A Book held as several files of another format is
never joined. In each case the page offers **Open in Audiobookshelf**.

**Stream limits.** One Reader may have 6 streams open at once and the hub 32 in all. A player holds one or two and
Save for offline one more, so a household does not reach either. One more answers 429 `busy` with `Retry-After: 5`.
The numbers are `listenStreamsPerReader`, `listenStreamsOverall` and `listenStall` in `hub/app/listen_stream.go`.

**The sign-on proxy and the tunnel.** Three things must hold between the phone and the hub.

1. `/assets/` stays open without a session, as `authentik/setup.py` already sets it. `/assets/sw.js` is served with
   `Service-Worker-Allowed: /` and `Cache-Control: no-cache`; a CDN must pass both through and must not keep the
   script longer.

   ```sh
   curl -sS -o /dev/null -D - "https://$HUB_HOST/assets/sw.js" | grep -iE '^(HTTP|cache-control|service-worker-allowed)'
   curl -sS -o /dev/null -w '%{http_code} %{content_type}\n' "https://$HUB_HOST/assets/app.webmanifest"
   # expect 200 for both, with no redirect to the sign-on, and application/manifest+json for the manifest
   ```

2. Long responses are not buffered or cut short. `GET /api/listen/<item>/stream` sends a whole audiobook or one byte
   range of it and can stay open for as long as a Reader listens. The hub's write limit for that route starts again
   with every write, and a stream that moves no byte for 60 seconds is ended. A browser that has buffered enough
   stops taking bytes, so a paused player loses its connection after a minute and asks for the rest by range when
   it plays on. That is expected, and a hop that keeps reading from the hub while the phone does not only delays it.
   Every hop in front of it must pass `Range` and `If-Range` to the hub, pass `206`, `Content-Range` and
   `Accept-Ranges` back, send bytes on as they arrive and not cache the answer, which is sent `private, no-store`.
   At the time of writing this has been checked only on the test stack in `e2e/`, not through a real sign-on proxy
   or tunnel, and a tunnel provider's terms for large media are unchecked.
3. The sign-on session for the hub is long-lived. When it lapses mid-Book the player says
   **Sign in again to keep listening** and a save in progress waits.

**What a device keeps.** The app keeps the bookcase page, its assets and up to 900 covers so it opens with no
connection, and each Saved Book. That copy of the bookcase opens without sign-in on that device. When a different
Reader signs in there, the app clears all of it. The hub keeps no record of what is Saved, and a phone that runs
short of space may clear it.

**The phone trial.** Nothing here has been tried on a real phone. Leave `HUB_SECRET_KEY` unset, which keeps Listen
off, until the sign-in trial passes. Follow [the sign-in trial on a phone](trial-on-a-phone.md): it takes one Reader ten minutes, one look an hour
later and one the next day. The trial page is `/trial` and nothing links to it. Each check logs one line that names
no Reader:

```sh
docker logs library-hub 2>&1 | grep 'trial sign-in check'
```

To try Listen without a phone, [the test stack](../e2e/README.md#trying-listen) plays a Book in one file, joins
one held as three MP3 files and refuses one held as three M4A files.

### Needs attention

Open **Needs attention** on Home as an Admin. Expand the group when it contains
several items. The label, timestamp, and link, when present, indicate where to
investigate.

| Hint | What to check |
|---|---|
| Wait limit or Failed | Open the Journey or the linked Service. Check how long the Format has been in its current stage or inspect the latest failed LazyLibrarian attempt. A Failed Journey that says the Keeper stopped trying was Wanted past `HUB_KEEPER_GIVE_UP_AFTER`. On the bookcase, use **Try again** or **I'll find it myself**. |
| Match | Compare the possible copy with the Book in its Followed series. Check Hardcover IDs, ISBNs or ASINs, and title and author evidence. |
| Stale, Unavailable, or Unreachable | Stale shows the most recent saved data and when it became stale. Unavailable means the hub has no successful snapshot to show. Unreachable comes from a Service tile's health probe. |
| Refresh or Configuration | Read the named setting or failure. Check credentials and permissions on a refused sign-in, reachability for connection errors or timeouts, and the Service's status for a response it could not use. The hub retries after a rate limit. |

Use the matching startup or refresh log entry for a sanitized error code and
HTTP status when one is available. Those entries omit Service addresses and
credentials.

## Storage

The stack mounts a named volume at `/data`; Docker seeds it from the image, where `/data` is owned by 99:100 with
mode 0700, so no host directory is needed. If you use a bind mount instead, create it with that owner and mode before
deploying. Switching an existing deployment from a bind mount to the named volume starts with an empty database:
stop the hub, copy `hub.db` (and any `hub.db-wal`/`hub.db-shm`) into the volume keeping owner 99:100, then start
it; or keep the bind mount. The database contains household book metadata, Service identities and reading progress,
so keep the volume private.

## Gotchas (all hit for real)

- Dockhand `PUT /api/stacks/<name>/compose` with `restart: true` restarts **every** service in the stack.
- Grimmory OIDC callback is `/oauth2-callback`.
- Authentik's proxy forwards the browser Host; hosted seedbox nginx 404s unknown hosts ("Webserver Error"). The relay
  rewrites Host and SNI.
- nginx needs `proxy_ssl_verify_depth 4` for the Let's Encrypt YE2 → Root YE → ISRG Root X2 chain.
- `proxy_redirect` did not rewrite the hosted apps' absolute `http://host:8080/...` redirects; the relay hides
  `Location` and re-adds a path-only one through a `map`. Also `absolute_redirect off` for nginx's own redirects.
- A browser user/pass popup on the seedbox host = `/favicon.ico` hitting the provider's basic-auth root. The relay
  answers it and strips `WWW-Authenticate`.
- Single-file bind mounts: an editor that replaces the file (new inode) needs `docker restart`, not `nginx -s reload`.
- LazyLibrarian (Docker) updates come from the image (`app-<name> upgrade` on the provider), never the in-app updater.
- The hub joins the stack's default network (to reach Grimmory and Audiobookshelf by service name) and the private SSO
  network (to be reached by the auth proxy and to reach BookBridge and the seedbox relay). It still publishes no port.
- Dockhand pulls `ghcr.io` images with the single registry login configured for that host. A login whose token cannot
  read the hub package makes GitHub answer "denied" even though the package is public; give that login a token with
  `read:packages`.
- Each release publishes `X.Y.Z`, `X.Y` and `latest`. Dockhand finds an update only when the tag a container runs
  points at a new image, so a stack pinned to `X.Y.Z` never updates on its own. Follow `latest` to take every
  release, or pin `X.Y.Z` and change it by hand.
- Saving the `books` stack compose in Dockhand restarts every service in it. The hub's first fetch can land while
  Grimmory and Audiobookshelf are still starting. Failed library and Match refreshes retry after 30 seconds,
  60 seconds and 2 minutes, bounded by the normal refresh schedule.
