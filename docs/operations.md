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

The Keeper never wants again a Format an Admin let go with I'll find it myself; ask for it yourself, from the
bookcase or with Want this. The rules it decides by, including when a library copy counts as held, are in
[architecture](architecture.md#the-keeper).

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

**What a device keeps.** The app keeps the bookcase page, its assets, covers and each Saved Book
([what the service worker holds](architecture.md#listen-and-the-installable-app)). That copy of the bookcase opens
without sign-in on that device. When a different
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

### The family app

Join requests and Approve, Sharing, Notices and Read are built and not released. Each is off until its settings are
given. Every setting named below is described in the [README table](../README.md#hub-configuration).

| Part | On when all of these are set |
|---|---|
| Join requests and Approve | `HUB_SECRET_KEY`, `AUTHENTIK_URL`, `AUTHENTIK_TOKEN`, `HUB_READER_GROUP` (not the admin group) and `HUB_JOIN_PATH` |
| Sharing, and asking for Books | `HUB_SECRET_KEY`, `ABS_URL`, `ABS_TOKEN`, `GRIMMORY_URL`, `GRIMMORY_ADMIN_USERNAME` and `GRIMMORY_ADMIN_PASSWORD`. Asking also needs LazyLibrarian with a full key |
| The list of Notices | `HUB_SECRET_KEY` alone |
| Notices sent to a phone | `HUB_SECRET_KEY` and `HUB_PUSH_SUBJECT` |
| Read | `HUB_SECRET_KEY` and `GRIMMORY_URL`, and for each Reader a Grimmory login the hub made in Approve |

After the startup line the hub writes one line for each part that is off. The line names settings and never a
value. Its list for Join requests leaves out `HUB_READER_GROUP` and `HUB_JOIN_PATH`, which are needed too.

```text
Join requests: off. Needs HUB_SECRET_KEY, AUTHENTIK_URL and AUTHENTIK_TOKEN, and for each Service a Reader is set up in: ABS_TOKEN, the GRIMMORY_ADMIN login, BOOKBRIDGE_ADMIN_TOKEN.
Sharing: off. Needs HUB_SECRET_KEY, ABS_TOKEN and the GRIMMORY_ADMIN login.
Notices: off. Needs HUB_SECRET_KEY, and HUB_PUSH_SUBJECT to reach a phone.
Read: off. Needs HUB_SECRET_KEY and GRIMMORY_URL.
```

**What `HUB_SECRET_KEY` alone switches on.** Setting the secret for Listen also switches on the list of Notices and,
with Grimmory configured, the routes of Read. Neither changes anything for the Readers a household has today. A
Notice is written only by Join requests and Sharing, so the list stays empty. Read opens in the app only for a Reader
whose Grimmory login the hub keeps, and only Approve makes one: for everyone else, Admins included, Read stays the
link to Grimmory.

**Changing or losing `HUB_SECRET_KEY`.** [Listen](#listen-and-the-installable-app) says what it costs there: each
Reader's Audiobookshelf key is made again by itself, and form tokens end. With these parts on it costs more.

- The Grimmory and BookBridge logins the hub keeps for each Reader it set up no longer open. Read then answers
  `no_account` for that Reader and their Read button is the link to Grimmory again. The Readers page offers Try
  again only on a step that failed, so it has no button that makes these logins again. Keep the secret backed up.
- The tags Sharing writes in Audiobookshelf are made from the secret. The next sharing pass writes every tag under a
  new name, on the audiobooks first and then on each Reader's user, and removes the old ones.
- The key Notices are signed with is made from the secret. Every phone's subscription ends, and the app asks for a
  new one the next time its Reader opens it. Until then that phone is sent nothing.

#### What has not been tried

Everything here was tried on the test stack in `e2e/` and by the hub's own tests. These were not:

- **A real sign-on.** Join requests and Approve ran against a stand-in for the sign-on's API. `authentik/join.py`,
  the public page, its mailed link and its bot check have never run.
- **A real phone, and real Safari.** The reader, the Notices and the pages were tried in desktop Chromium and
  Playwright's WebKit only.
- **A real push service.** No Notice has been handed to one, so how each answers a bad or an old subscription is
  taken from its documentation.
- **Asking with LazyLibrarian and Hardcover.** The test stack runs neither. Asking was tried there once, with a
  LazyLibrarian address that did not answer and a hand-made Match.

Until they are tried, leave Join requests, Sharing and Notices to phones off on a household stack: keep
`AUTHENTIK_URL`, `GRIMMORY_ADMIN_USERNAME`, `GRIMMORY_ADMIN_PASSWORD` and `HUB_PUSH_SUBJECT` empty.

### Join requests and Approve

A person asks to join and an Admin Approves or Declines on the Readers page, `/readers`.
[Join requests and Approve](join-requests.md) describes every screen, each step, linking an account and Decline.
This section is what to do before and after turning it on.

Settings: `HUB_SECRET_KEY`, `AUTHENTIK_URL`, `AUTHENTIK_TOKEN`, `HUB_READER_GROUP`, `HUB_JOIN_PATH`, and for the
Services a Reader is set up in `ABS_URL`, `ABS_TOKEN`, `GRIMMORY_ADMIN_USERNAME`, `GRIMMORY_ADMIN_PASSWORD`,
`BOOKBRIDGE_ADMIN_TOKEN`, `HUB_PERSONAL_EBOOK_ROOT` and `HUB_PERSONAL_AUDIO_ROOT`.

**Before turning it on.** With Join requests on, every signed-in person who is not an Admin and has no record at the
hub is checked on each request. Someone the hub does not know sees **Ask to join** in place of the bookcase.

1. The hub knows a household member by username only, never by email address: their sign-on username must be the
   username of an Audiobookshelf user, or be mapped to one. For each member, compare the sign-on username with the
   one under Settings, Users in Audiobookshelf. Where they differ, add a line under `identity_mappings` in the hub's
   settings file (`HUB_CONFIG`), which is read again on each request:

   ```json
   {"identity_mappings": {"abs": {"example-reader": "example-listener"}}}
   ```

   The hub reads no list of users from Grimmory for this. A member who has a Grimmory user and no Audiobookshelf
   user sees Ask to join: Approve them and link their Grimmory account.
2. In the sign-on, switch off letting people change their own username. The hub trusts the username the sign-on
   sends, and a person who could take a Reader's name would be let in as that Reader.
3. `HUB_READER_GROUP` must name another group than `HUB_ADMIN_GROUP`. While they are the same, Join requests stay
   off, the log says so and `/readers` shows an Admin the reason.
4. Run `authentik/join.py` on the sign-on ([what it makes](join-requests.md#the-sign-ons-public-page)).

**What an Admin does.** Before each Approve, make the folder of the Reader's Personal library for ebooks by hand,
because Grimmory does not make it ([the command](join-requests.md#make-the-ebook-folder-yourself)). Then Approve on
`/readers`, read each step, and press Try again on one that failed.

**What the log says.** The log names the step and the outcome and never the person.

```text
join: a Join request arrived
join: step grimmory_library: failed
join: an Admin declined a Join request
join: HUB_READER_GROUP names the admin group. Join requests and Approve stay off until it names another group
```

The hub asks the sign-on for new requests once a minute. A line that starts
`join: read Join requests from the sign-on` with a `code=` and a `status=` means that call failed: check
`AUTHENTIK_URL` and the token's rights. Who ran which step is kept in the `provisioning_log` table of `HUB_DB`.

**Failure states.**

- A person sees **Book Hoard is busy** and cannot ask until Audiobookshelf and Grimmory have each answered the hub
  once since it started.
- A step stays *failed* until Try again. The page says which Service did not answer or what is missing.
- A step that finds an account with the person's name waits for the Admin. The hub never links an admin's account.
- On a test stack, a Reader Approved by an earlier build of this branch keeps Grimmory's default-password mark until
  the step "Grimmory user" runs again for them (`POST /readers/retry` with `step=grimmory_user`; the page has no
  button for a step that is done).

### Sharing

An Admin Shares a Book, a Series, a whole library or everything with a Reader the hub has set up, from a Book's
Share sheet on the bookcase or from the Readers page. Only Readers set up by Approve can be Shared with, so Sharing
does nothing without Join requests. The Readers a household had before keep exactly what their Service users open.

Settings: `HUB_SECRET_KEY`, `ABS_URL`, `ABS_TOKEN`, `GRIMMORY_URL`, `GRIMMORY_ADMIN_USERNAME`,
`GRIMMORY_ADMIN_PASSWORD`, and `HUB_PERSONAL_EBOOK_ROOT` and `HUB_PERSONAL_AUDIO_ROOT` as for Approve.

**Turning it on.** First open the Sharing page, `/share/`, as an Admin and press **Mark as household** on each
library that is the household's. Until a library is marked, nothing in it is Shared: it is not offered under Share a
library, it is no part of Share everything, and a Book in it cannot be Shared alone. A Reader's Personal library and
a Share library cannot be marked. The page lists a library a few minutes after the hub starts, once its Service has
been read.

**What the hub changes in the Services.** A sharing pass runs after every change and on `HUB_LIBRARY_INTERVAL`.

- In Audiobookshelf it writes tags that start `hoard:` on audiobooks, and sets the libraries and the allowed tags
  of each Reader it set up. Leave the tags alone. A tag or a library added by hand to such a user is removed at the
  next pass. A Book's other tags are kept.
- In Grimmory it makes one Share library for each Book or Series Shared and assigns it. Never delete a Share
  library or a Book in one ([ADR 0023](adr/0023-a-shared-ebook-is-a-share-library.md)). A library assigned to a
  Reader by hand in Grimmory is kept: the hub takes away only the libraries it assigned itself.
- Grimmory refuses a user with no library at all. The hub therefore keeps one empty library, named
  **Book Hoard: nothing Shared**, on the folder `.book-hoard-nothing-shared` under `HUB_PERSONAL_EBOOK_ROOT`, and
  assigns it to a Reader who would otherwise have none. Leave it alone and put no Book in it.

**What the log says.**

```text
sharing: wrote the tags of 3 audiobook(s)
sharing: set what a Reader's Audiobookshelf user may open
sharing: made a Share library in Grimmory
sharing: set the libraries of a Reader's Grimmory user
sharing: a library that held Books lists none; what it held is kept until it has listed none for a while
sharing: a library that held Books has gone on listing none, and is taken to hold none
```

**Failure states.**

- **An empty listing is doubted.** When a library that held Books lists none, the hub keeps what it held and
  withdraws nothing. It believes the listing only when the library still lists none on a pass at least two minutes
  later. A Service that is starting or scanning does not take Books away from Readers.
- **Not narrowed.** A Reader whose Audiobookshelf user is of type `admin` or `root`, or any type but `user`, is
  left as it is. The Sharing page and the Readers page say **Not narrowed** and name the Reader: that user opens
  every audiobook it opened before, whatever is Shared, and a Share to them reads "Not Shared".
- **Not Shared**, on the Readers page, with the reason: the Book's folder holds another Book, so it can be Shared
  only with its Series; the library is not marked as the household's; the Reader has no user in that Service; the
  Service did not answer, and the hub tries again; or the audiobook is marked explicit and the Reader is young.
- **Asked for**, on the Sharing page, lists each ask for a Book the household already held. The Admins get one
  Notice for each, and nothing is Shared until an Admin presses Share there.
- A Service that does not answer rules on nothing: what was Shared stays Shared until it answers.

### Notices and push

A Notice is a line on the bookcase's list: a Book a Reader asked for is here, something was Shared with them, their
library is ready, and for the Admins a Join request or an ask that waits. One seen more than 90 days ago is deleted.

Settings: `HUB_SECRET_KEY` for the list, and `HUB_PUSH_SUBJECT` to send to phones.

**Turning push on.** Push is off unless `HUB_PUSH_SUBJECT` is set, to `https://<HUB_HOST>` or a `mailto:` address
that a push service may use to reach whoever runs the hub. Any other value stops the hub at startup with
`HUB_PUSH_SUBJECT must be an https:// or mailto: address`. The hub then needs to reach the push services of the
browsers its Readers use, over https. A Reader turns Notices on for a phone from the list in the installed app, and
can send themselves a test Notice once a minute; a second one inside the minute answers 429 `too_soon`.

**How a Notice is sent.** A Notice counts as sent once the push service of one of the Reader's devices took it, or
when no device is left that could take it. A device whose push service gave no answer, or said to come back, is
tried three more times on later passes. A device its push service no longer knows is forgotten, and so is one
refused five times in a row. A Notice older than 24 hours is not sent. The hub looks for unsent Notices every ten
minutes and as soon as one is written.

**What the log says.** A device is named by its row in `push_subscriptions`, never by its address.

```text
send a Notice to a device: refused device=4 status=403
```

**Failure states.** With `HUB_PUSH_SUBJECT` empty the list works and `POST /notices/subscribe` and `/notices/test`
answer 503 `off`. A device on a push service the hub does not send to is refused with 422 `unknown_service`. After a
change of `HUB_SECRET_KEY` every device subscribes again by itself when its Reader next opens the app.

### Read

Read opens an EPUB in the app's own reader. The hub fetches it from Grimmory as the Reader, rewrites each chapter
and saves the Reader's place to Grimmory ([ADR 0025](adr/0025-read-is-the-hubs-own-reader.md)).

Settings: `HUB_SECRET_KEY` and `GRIMMORY_URL`. There is no setting of its own to turn it on or off.

**Who gets it.** A Reader whose Grimmory login the hub keeps, which Approve makes in its step "Grimmory user".
`GET /api/read` as a signed-in Reader answers `"enabled"` for the hub and `"account"` for that Reader. Without an
account, and for any Book that is not an EPUB, Read is the link to Grimmory it always was. Grimmory must keep
password sign-in available, so its sign-on-only mode stays off.

**What the log says.** Read logs only failures, as `read code=<code> status=<status>`, with no Book and no Reader.

**Failure states**, as the routes under `/api/read/` answer them:

| Answer | Meaning | What the page does |
|---|---|---|
| 404 `gone` | The Book is not on this Reader's bookcase. For a Reader the hub set up, only the hub's own records say so. For an Admin or a Reader with no record, a refusal from Grimmory says so | Says the Book is no longer on their shelves and removes a Saved copy |
| 502 `service` | Grimmory did not answer, or refused a Book the hub's records put on the Reader's bookcase, as can happen for a moment during a sharing pass | Says Grimmory isn't answering and offers to try again. A Saved copy is kept and opens |
| 409 `no_account` | The hub keeps no Grimmory login for the Reader, or Grimmory no longer takes it | Read is the link to Grimmory |
| 409 `changed` | The Book's files changed since the page opened it | Opens the Book again |
| 415 `unsupported` | Not an EPUB, or an EPUB with no chapters | Read is the link to Grimmory |
| 503 `off` | Read is off | Read is the link to Grimmory |

What a device keeps of a Saved ebook is cleared when a different Reader signs in there, as for a Saved audiobook.

### Needs attention

Open **Needs attention** on the Workshop (`/workshop`) as an Admin. Expand the group when it contains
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
- Grimmory's OIDC callback path; see [authentik/README.md](../authentik/README.md).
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
  Grimmory and Audiobookshelf are still starting. Failed library and Match refreshes retry on their own within a few
  minutes ([schedule](../hub/README.md#journeys-and-needs-attention)).
