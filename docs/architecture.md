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


## Hub packages

`hub/app` owns the HTTP boundary and wires the background jobs. The request
handler checks proxy identity and verifies the origin and Reader token before
dispatching any POST. Page rendering derives the Continue links from Matches
using a separate copy of the view data.

`hub/poll` owns scheduling, probes, cached snapshot freshness and Journey
observers. Adapter refreshes call a persistence function supplied at startup.
For LazyLibrarian that function asks `hub/store` to record the snapshot and its
Journey changes in one SQLite transaction. The store also owns migrations,
the series cache, Matches and Read records.

The Services normalize their wire data in `hub/adapters`. `hub/match` shares the
extension table and Book identity rules across catalogue and Journey matching.
The resolver prefers Hardcover ID, then ISBN or ASIN, then title with full
author name. It can use a surname with the title when one of the names is
incomplete. Ties at the strongest tier stay unresolved. A conflicting
Hardcover ID rules out the candidate across metadata records, and an ISBN or
ASIN conflict prevents a fallback to title and author. Syncthing uses the title
and unordered author words from the transfer path. A surname-only folder needs
a unique match with the same title and Format. Bookdrop can also supply
identifiers.

When Ollama is configured, the series refresh queues unresolved library copies in SQLite. Candidates come from
Followed series and Hardcover lookups near the copy. A separate worker caches normalised Book embeddings by model
and text hash, ranks candidates by cosine similarity, and asks Ollama about up to four Books. The chat request
carries Book metadata and uses list positions for choices. SQLite also holds cached answers and the Proposal log.
Reader identities are recorded only on answer events. If the host is unavailable for 24 hours, the worker releases
waiting copies to the rule questions.

An automatic Match requires full author agreement, a shared Series with the same Position, and a comparable length.
Audiobook durations must be within 15% of a known duration and ebook page counts within 25% of a known count.
When both comparisons are available, both must pass. Conflicting identifiers block automatic acceptance. Undo
blocks automatic acceptance of that pairing on later refreshes, and a Reader can still settle it from Continue.
