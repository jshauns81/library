# library hub

Bare-bones entry page for the book stack. One file of stdlib Python (`app/hub.py`), no dependencies.

- Sits behind an Authentik **proxy** provider. It publishes no host port; only the auth proxy reaches it over the private SSO network, so the `X-authentik-*` headers it reads can be trusted.
- Reads `X-authentik-username`, `X-authentik-name`, `X-authentik-groups` (pipe-separated). Tiles marked `"admin": true` show only to `HUB_ADMIN_GROUP` (default `authentik Admins`). Hiding is cosmetic; Authentik app bindings are the real access control.
- Tiles: `/config/services.json` (mount it; copy `app/services.example.json`). Falls back to the example when nothing is mounted.
- `GET /api/status` probes each tile's `health` URL server-side, 8 at a time, 4 s timeout, cached 20 s. Anything below HTTP 500 counts as up (401/302 mean "alive, wants a login").
- `GET /healthz` for the container healthcheck.

| Env | Default | |
|---|---|---|
| `PORT` | `8080` | listen port |
| `HUB_CONFIG` | `/config/services.json` | tiles file |
| `HUB_TITLE` | from services.json | page title |
| `HUB_ADMIN_GROUP` | `authentik Admins` | group that sees admin tiles |

Build: `docker build -t library-hub:0.1.x hub/`, bump the tag in `stack/compose.yaml`, redeploy.

Local try-out without Authentik:
```sh
docker run --rm -p 8080:8080 library-hub:0.1.0
curl -H 'X-authentik-name: Test' -H 'X-authentik-groups: authentik Admins' localhost:8080/
```
