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
library-hub started version="0.15.2" port=8080 db_path="/data/hub.db" sources="abs, grimmory, lazylibrarian, bridge, Bookdrop, Syncthing, Hardcover, BookBridge progress, Ollama" trusted_proxies=restricted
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

### Needs attention

Open **Needs attention** on Home as an Admin. Expand the group when it contains
several items. The label, timestamp, and link, when present, indicate where to
investigate.

| Hint | What to check |
|---|---|
| Wait limit or Failed | Open the Journey or the linked Service. Check how long the Format has been in its current stage or inspect the latest failed LazyLibrarian attempt. |
| Match | Compare the possible copy with the Book in its Followed series. Check Hardcover IDs, ISBNs or ASINs, and title and author evidence. |
| Stale, Unavailable, or Unreachable | Stale shows the most recent saved data and when it became stale. Unavailable means the hub has no successful snapshot to show. Unreachable comes from a Service tile's health probe. |
| Refresh or Configuration | Read the named setting or failure. Check credentials and permissions on a refused sign-in, reachability for connection errors or timeouts, and the Service's status for a response it could not use. The hub retries after a rate limit. |

Use the matching startup or refresh log entry for a sanitized error code and
HTTP status when one is available. Those entries omit Service addresses and
credentials.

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
- Saving the `books` stack compose in Dockhand restarts every service in it. The hub's first fetch can land while
  Grimmory and Audiobookshelf are still starting. Failed library and Match refreshes retry after 30 seconds,
  60 seconds and 2 minutes, bounded by the normal refresh schedule.
