"""Idempotent Authentik setup for the book stack. Run inside the server container:

  docker exec -i \
    -e HUB_HOST -e BRIDGE_HOST -e SEEDBOX_PUBLIC_HOST -e READER_HOST [-e READER_LAN_URL] \
    authentik-server ak shell < authentik/setup.py

Creates (or updates):
  proxy providers + apps  library (Family), bookbridge (authentik Admins), seedbox (authentik Admins, HTTP basic
                          auth injected from user attributes lazylibrarian_user / lazylibrarian_password)
  OAuth2 provider + app   grimmory (Family), redirect <reader>/oauth2-callback
and attaches the proxy providers to the embedded outpost. Settings are copied from template objects that already
work on this instance (TEMPLATE_PROXY / TEMPLATE_OIDC_APP). Prints the Grimmory client id; never prints secrets.
"""
import os

from authentik.core.models import Application, Group
from authentik.outposts.models import Outpost
from authentik.policies.models import PolicyBinding
from authentik.providers.oauth2.models import OAuth2Provider, RedirectURI, RedirectURIMatchingMode
from authentik.providers.proxy.models import ProxyMode, ProxyProvider

TEMPLATE_PROXY = os.environ.get("TEMPLATE_PROXY", "logs-proxy")      # any working proxy provider
TEMPLATE_OIDC_APP = os.environ.get("TEMPLATE_OIDC_APP", "books")     # any working OIDC app (e.g. Audiobookshelf)
FAMILY = os.environ.get("FAMILY_GROUP", "Family")
ADMINS = os.environ.get("ADMIN_GROUP", "authentik Admins")


def env(name):
    value = os.environ.get(name, "").strip()
    if not value:
        raise SystemExit(f"missing env {name}")
    return value


tpl = ProxyProvider.objects.get(name=TEMPLATE_PROXY)
outpost = Outpost.objects.get(name__icontains="embedded")
groups = {g: Group.objects.get(name=g) for g in (FAMILY, ADMINS)}


def proxy(name, host, internal, basic=False, skip=None):
    p, _ = ProxyProvider.objects.get_or_create(
        name=name, defaults=dict(authorization_flow=tpl.authorization_flow, invalidation_flow=tpl.invalidation_flow))
    p.external_host, p.internal_host, p.mode = f"https://{host}", internal, ProxyMode.PROXY
    if skip is not None:
        p.skip_path_regex = skip  # Unauthenticated Paths: one regex per line, matched against the request path
    p.authorization_flow, p.invalidation_flow = tpl.authorization_flow, tpl.invalidation_flow
    p.internal_host_ssl_validation = True
    p.intercept_header_auth = True
    p.access_token_validity, p.refresh_token_validity = tpl.access_token_validity, tpl.refresh_token_validity
    p.basic_auth_enabled = basic
    if basic:
        p.basic_auth_user_attribute = "lazylibrarian_user"
        p.basic_auth_password_attribute = "lazylibrarian_password"
    p.set_oauth_defaults()
    p.save()
    p.property_mappings.set(tpl.property_mappings.all())
    outpost.providers.add(p)
    return p


def app(slug, name, provider, group, url):
    a, _ = Application.objects.get_or_create(slug=slug, defaults=dict(name=name, provider=provider))
    a.name, a.provider, a.meta_launch_url = name, provider, url
    a.save()
    if not PolicyBinding.objects.filter(target=a, group=groups[group]).exists():
        PolicyBinding.objects.create(target=a, group=groups[group], order=0)
    print(f"app {slug} -> {provider.name} ({group})")


hub, bridge, seedbox, reader = env("HUB_HOST"), env("BRIDGE_HOST"), env("SEEDBOX_PUBLIC_HOST"), env("READER_HOST")
# The hub serves /assets/ without sign-in; exempting it lets a CDN cache the static files.
app("library", "Library", proxy("library-proxy", hub, "http://library-hub:8080", skip="^/assets/"), FAMILY,
    f"https://{hub}")
app("bookbridge", "BookBridge", proxy("bookbridge-proxy", bridge, "http://abs-kosync-bridge:5757"), ADMINS,
    f"https://{bridge}")
app("seedbox", "Seedbox", proxy("seedbox-proxy", seedbox, "http://seedbox-relay:8080", basic=True), ADMINS,
    f"https://{seedbox}/lazylibrarian/")
outpost.save()

src = Application.objects.get(slug=TEMPLATE_OIDC_APP).provider.oauth2provider
g, _ = OAuth2Provider.objects.get_or_create(
    name="grimmory-oidc", defaults=dict(authorization_flow=src.authorization_flow, invalidation_flow=src.invalidation_flow))
for field in ("authorization_flow", "invalidation_flow", "grant_types", "include_claims_in_id_token", "issuer_mode",
              "sub_mode", "access_code_validity", "access_token_validity", "refresh_token_validity", "signing_key"):
    setattr(g, field, getattr(src, field))
g.client_type = "confidential"
bases = [f"https://{reader}"] + ([os.environ["READER_LAN_URL"].rstrip("/")] if os.environ.get("READER_LAN_URL") else [])
g.redirect_uris = [RedirectURI(RedirectURIMatchingMode.STRICT, f"{b}{path}")
                   for b in bases for path in ("/oauth2-callback", "/auth/oidc/callback")]
g.save()
g.property_mappings.set(src.property_mappings.all())
app("grimmory", "Grimmory", g, FAMILY, f"https://{reader}")
print("grimmory client_id", g.client_id)
