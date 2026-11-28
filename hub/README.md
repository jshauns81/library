# library hub

Entry page for the book stack, built with the Go standard library. Go 1.26 or newer is required for local development.

- Sits behind an Authentik **proxy** provider. It publishes no host port; only the auth proxy reaches it over the private SSO network, so the `X-authentik-*` headers it reads can be trusted.
- Reads `X-authentik-username`, `X-authentik-name`, `X-authentik-groups` (pipe-separated). Tiles marked `"admin": true` show only to `HUB_ADMIN_GROUP` (default `authentik Admins`). Hiding is cosmetic; Authentik app bindings are the real access control.
- Tiles come from `/config/services.json`. Copy `app/services.example.json` to make your own config. The binary uses the embedded example if the file is missing.
- `GET /api/status` returns the visitor and statuses for their visible tiles. Probes run server-side, eight at a time, with a 4 s timeout and a 20 s cache. An HTTP response below 500 counts as up.
- `GET /healthz` is used by the image's built-in `library-hub healthcheck` command.

| Env | Default | |
|---|---|---|
| `PORT` | `8080` | listen port |
| `HUB_CONFIG` | `/config/services.json` | tiles file |
| `HUB_TITLE` | from services.json, or `Library` | page title |
| `HUB_ADMIN_GROUP` | `authentik Admins` | group that sees admin tiles |

From the repository root, build the image and try it locally with synthetic Authentik headers.

```sh
docker build -t library-hub:0.2.0 hub/
docker run -d --rm --name library-hub-smoke -p 127.0.0.1:8080:8080 library-hub:0.2.0
curl -fsS -H 'X-authentik-username: test-reader' -H 'X-authentik-name: Test Reader' http://localhost:8080/
curl -fsS -H 'X-authentik-username: test-admin' -H 'X-authentik-name: Test Admin' \
  -H 'X-authentik-groups: readers|authentik Admins' http://localhost:8080/api/status
curl -fsS http://localhost:8080/healthz
docker exec library-hub-smoke /library-hub healthcheck
docker stop library-hub-smoke
```

Run `go test ./...` and `go vet ./...` from `hub/`.
