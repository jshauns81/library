<img src="assets/icon.svg" width="64" height="64" alt="">

# library

Created in [T3 Code](https://t3.codes).

Self-hosted book stack: Grimmory (ebooks), Audiobookshelf (audiobooks), BookBridge (progress sync), a small hub page,
and a relay for hosted seedbox apps, all behind one Authentik sign-in.

- Start with [docs/design.md](docs/design.md) and [docs/architecture.md](docs/architecture.md), then [docs/operations.md](docs/operations.md).
- Every environment-specific value is a variable in [.env.example](.env.example). Real values and secrets stay outside
  the repo (Dockhand stack env or an untracked `.env`).

| Path | What |
|---|---|
| `stack/` | `books` stack compose |
| `hub/` | hub page source (stdlib Python) |
| `relay/` | seedbox relay (nginx template) |
| `authentik/` | idempotent Authentik setup |
| `docs/` | design, architecture, operations, gotchas |

