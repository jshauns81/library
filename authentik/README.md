# Authentik pieces

`setup.py` creates everything idempotently (see its docstring for the exact `docker exec` line). After it runs:

1. **Auth proxy on the SSO network.** The Authentik server must join the stack's SSO network at `SSO_PROXY_IP`
   so it can reach `library-hub`, `abs-kosync-bridge` and `seedbox-relay` by name, and so BookBridge can trust it:
   `docker network connect --ip "$SSO_PROXY_IP" "$SSO_NETWORK" authentik-server`.
   That is a runtime join; make it permanent in the Authentik compose (an external network with a fixed
   `ipv4_address`), or it is lost when the Authentik container is recreated.
2. **LazyLibrarian login injection.** On the admin user, set attributes `lazylibrarian_user` and
   `lazylibrarian_password` (from the private env). The seedbox proxy sends them as HTTP basic auth.
3. **Grimmory client secret.** Read it from provider `grimmory-oidc` and pipe it into Grimmory (see
   `../docs/operations.md`); never paste it into a file in this repo.

4. **The hub's proxy.** `setup.py` sets `^/assets/` as the hub's only unauthenticated path, so a CDN can cache the
   versioned static files and the installable app can load its manifest and icons. Keep that regex if you edit the
   provider by hand. The proxy must preserve the request Host and send `X-Forwarded-Proto: https` for HTTPS
   requests it forwards over HTTP, or the hub refuses every form as cross-origin.

Gotchas
- Grimmory's callback is **`/oauth2-callback`** (not `/auth/oidc/callback`; both are registered).
- Authentik's default `email` scope mapping returns `email_verified: false`; apps that check it (Audiobookshelf) need the
  mapping edited to `True`.
- A proxy provider does nothing until it is attached to an outpost; the script attaches it to the embedded one.
- The proxy passes the browser's Host header upstream. Fine for local apps; a hosted provider that routes on Host
  needs the relay (`../relay`).
