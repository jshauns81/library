# Identity comes from single sign-on headers on a private network

The hub has no login of its own. It trusts the `X-authentik-*` headers set by the single sign-on proxy, which is safe
only because the hub publishes no host port and sits on a private network that only the proxy (and peers it calls)
joins. Admin status is membership of a configured group. Hiding admin content in the page is cosmetic; the server
enforces admin-only data and actions, and the proxy's application bindings are the outer gate.
