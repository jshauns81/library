# Operations

All commands take values from the private env (see `../.env.example`); nothing here is environment-specific.

## Settings that live inside app databases

**BookBridge header auth**

When the hub reads BookBridge progress, `REMOTE_AUTH_TRUSTED_PROXIES` must include
the hub's SSO-network address alongside the auth proxy's. This BookBridge database
setting overrides environment variables. Change it in BookBridge's Settings UI
or use the recipe below after backing up `data/database.db`. For deployments
without hub progress, use just the auth proxy's address.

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
If the hub logs `bridge_remote_auth_refused`, check the trusted addresses,
header name, and whether the Reader has an active BookBridge login.

**Grimmory OIDC** (`app_settings` table; Grimmory caches settings, so restart it afterwards):

| name | value |
|---|---|
| `oidc_enabled` | `true` |
| `oidc_force_only_mode` | `false` (keeps local login and OPDS working) |
| `oidc_provider_details` | `{"providerName":"…","clientId":"$GRIMMORY_OIDC_CLIENT_ID","issuerUri":"https://$AUTH_HOST/application/o/grimmory/","scopes":"openid profile email","claimMapping":{"username":"preferred_username","name":"name","email":"email","groups":"groups"}}` |
| `oidc_auto_provision_details` | `{"enableAutoProvisioning":false,"allowLocalAccountLinking":true,"defaultPermissions":[],"defaultLibraryIds":[]}` |
| `oidc_provider_client_secret` | the secret, piped (never echoed): `... convert(unhex('<hex>') using utf8mb4)` |

With auto-provisioning off, each reader needs a Grimmory user whose email matches their Authentik email.

## Verify

```sh
for h in $HUB_HOST $BRIDGE_HOST $SEEDBOX_PUBLIC_HOST; do curl -s -o /dev/null -w "$h %{http_code} %{redirect_url}\n" https://$h/; done
# expect 302 -> https://<host>/outpost.goauthentik.io/start...
curl -s https://$READER_HOST/api/v1/public-settings | head -c 200    # "oidcEnabled":true
curl -s -o /dev/null -w '%{http_code}\n' -H 'X-authentik-username: someone' http://<nas>:8081/   # 302 to /login (spoof rejected)
```

## Hub startup and Needs attention

- Check the version in the footer and the `library-hub started` log entry. The
  log also lists the port, SQLite path, enabled Services and observers, and
  trusted-proxy mode.
- Keep `HUB_TRUSTED_PROXIES` set to the sign-in proxy’s address or CIDR. The
  stack sets it from `SSO_PROXY_IP`. An unset value accepts sign-in headers
  from every peer and raises a startup warning and an Admin-only Needs
  attention item.
- Use Needs attention for recovery hints from Services, Bookdrop, Syncthing,
  Hardcover and BookBridge progress. Startup and refresh logs omit Service
  addresses and credentials.
- The hub container has a read-only root filesystem, drops all capabilities
  and disables privilege escalation. Keep `HUB_DB` under the writable `/data`
  volume for SQLite and its WAL files. A temporary filesystem at `/tmp` is
  available for SQLite work files.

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
