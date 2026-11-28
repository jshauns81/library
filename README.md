<img src="assets/icon.svg" width="64" height="64" alt="">

# library

Created in [T3 Code](https://t3.codes).

Self-hosted book stack: Grimmory (ebooks), Audiobookshelf (audiobooks), BookBridge (progress sync), a small hub page,
and a relay for hosted seedbox apps, all behind one Authentik sign-in.

- Start with [AGENTS.md](AGENTS.md), [GLOSSARY.md](GLOSSARY.md), [docs/adr/](docs/adr/), [docs/design.md](docs/design.md) and [docs/architecture.md](docs/architecture.md), then [docs/operations.md](docs/operations.md).
- Every environment-specific value is a variable in [.env.example](.env.example). Real values and secrets stay outside
  the repo (Dockhand stack env or an untracked `.env`).

| Path | What |
|---|---|
| `stack/` | `books` stack compose |
| `hub/` | hub page source (stdlib Go) |
| `relay/` | seedbox relay (nginx template) |
| `authentik/` | idempotent Authentik setup |
| `docs/` | design, decisions (`adr/`), architecture, operations, gotchas |


## CI

Workflows live in `.github/workflows/` and run on GitHub-hosted runners only, with read-only default permissions and
no repository secrets. This repository is public, so never attach a self-hosted runner to it.

- `ci.yml` (pull requests and pushes to `main`): `gofmt`, `go vet`, `staticcheck` and `go test -race` for the hub
  (skipped until `hub/go.mod` exists), `docker compose config` for `stack/` and `relay/` using `.env.example`,
  a hub image build (no push), and `scripts/leak-scan.sh`.
- `release.yml`: pushing a tag `vX.Y.Z` builds `hub/` and publishes `ghcr.io/<owner>/library-hub` with tags `X.Y.Z`
  and `X.Y`, authenticating with the workflow token. After the **first** push, set the GHCR package visibility to
  public once (package settings, "Change visibility") so deployments can pull it without credentials.
- `dependabot.yml`: weekly updates for GitHub Actions and the Go module in `hub/`.

Run the same checks locally:

```sh
scripts/leak-scan.sh
docker compose --env-file .env.example -f stack/compose.yaml config -q   # needs the secret vars set to any value
docker compose --env-file .env.example -f relay/compose.yaml config -q
```

Workflow actions are pinned to full commit SHAs with a version comment; Dependabot proposes the bumps.
