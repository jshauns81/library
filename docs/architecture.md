# Architecture

```
browser ──https──▶ Cloudflare tunnel ──▶ Authentik (proxy outpost) ──SSO network──▶ library-hub      (HUB_HOST)
                                                                     ├──────────────▶ BookBridge      (BRIDGE_HOST)
                                                                     └──────────────▶ seedbox-relay ──https──▶ hosted LazyLibrarian / Prowlarr / Deluge
browser ──https──▶ Cloudflare tunnel ──▶ Grimmory        (READER_HOST, native OIDC with Authentik)
browser ──https──▶ Cloudflare tunnel ──▶ Audiobookshelf  (AUDIO_HOST, native OIDC with Authentik)
Kindle (KOReader) ──LAN──▶ BookBridge KOSync port 5758
```

| Host | Gate | How sign-in works |
|---|---|---|
| `HUB_HOST` | Authentik proxy app `library` (Family) | one Authentik sign-in; hub reads `X-authentik-*` |
| `READER_HOST` | Grimmory's own login + OIDC app `grimmory` (Family) | OIDC sign-in button; links existing local users by email |
| `AUDIO_HOST` | Audiobookshelf's own login + OIDC | unchanged; mobile apps keep this address |
| `BRIDGE_HOST` | Authentik proxy app `bookbridge` (admins) | BookBridge trusts `X-authentik-username` from `SSO_PROXY_IP/32` and, when hub progress is enabled, `SSO_HUB_IP/32` |
| `SEEDBOX_PUBLIC_HOST` | Authentik proxy app `seedbox` (admins) | Authentik injects LazyLibrarian basic auth; Prowlarr/Deluge keep their own logins |

Cloudflare: one tunnel route + proxied CNAME per host. Proxied hosts point at the Authentik server port; Grimmory points
straight at Grimmory. Each host also gets a self-hosted Access app with a **bypass / everyone** policy, so Authentik (or
the app's OIDC) is the only real gate.

Why the private SSO network: BookBridge and the hub trust identity headers. The hub publishes no port at all, and
BookBridge accepts the header from the auth proxy's fixed SSO address and, for Reader progress, the hub's fixed SSO
address. A header sent from the LAN to BookBridge's published port is rejected and logged.

## Repo map

- `stack/compose.yaml`: the `books` Dockhand stack (Grimmory, MariaDB, Audiobookshelf, BookBridge, hub, SSO network).
- `relay/`: the `seedbox-relay` stack (nginx template; `SEEDBOX_HOST` is substituted at container start).
- `hub/`: the hub image source.
- `authentik/`: idempotent provider/app setup.
- `docs/operations.md`: settings that live inside app databases, verification commands and gotchas.
