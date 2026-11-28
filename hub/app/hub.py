"""Library hub: one Authentik-gated entry page for the book stack.

Authentik's proxy outpost sits in front and sends X-authentik-* headers. This
container publishes no host port, so only the outpost (on the private books_sso
network) can reach it and those headers can be trusted.
Tiles come from /config/services.json (see services.example.json).
"""
import html
import json
import os
import ssl
import time
import urllib.error
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

CONFIG_PATH = os.environ.get("HUB_CONFIG", "/config/services.json")
FALLBACK_CONFIG = os.path.join(os.path.dirname(__file__), "services.example.json")
HUB_TITLE = os.environ.get("HUB_TITLE")
ADMIN_GROUP = os.environ.get("HUB_ADMIN_GROUP", "authentik Admins")
CACHE_SECONDS = 20
TIMEOUT_SECONDS = 4
_cache = {"at": 0.0, "data": {}}


def load_config():
    path = CONFIG_PATH if os.path.exists(CONFIG_PATH) else FALLBACK_CONFIG
    with open(path, encoding="utf-8") as fh:
        return json.load(fh)


def probe(url):
    """Up = the service answered with anything below 500 (401/302 mean 'alive, wants login')."""
    started = time.monotonic()
    req = urllib.request.Request(url, method="GET", headers={"User-Agent": "library-hub"})
    try:
        with urllib.request.urlopen(req, timeout=TIMEOUT_SECONDS, context=ssl.create_default_context()) as r:
            code = r.status
    except urllib.error.HTTPError as e:
        code = e.code
    except Exception as e:  # DNS, refused, timeout
        return {"up": False, "code": None, "ms": None, "error": type(e).__name__}
    return {"up": code < 500, "code": code, "ms": round((time.monotonic() - started) * 1000)}


def statuses(services):
    if time.time() - _cache["at"] < CACHE_SECONDS:
        return _cache["data"]
    targets = [s for s in services if s.get("health")]
    with ThreadPoolExecutor(max_workers=8) as pool:
        results = pool.map(lambda s: (s["id"], probe(s["health"])), targets)
    _cache.update(at=time.time(), data=dict(results))
    return _cache["data"]


def visitor(headers):
    groups = [g for g in (headers.get("X-authentik-groups") or "").split("|") if g]
    return {
        "username": headers.get("X-authentik-username") or "",
        "name": headers.get("X-authentik-name") or headers.get("X-authentik-username") or "reader",
        "admin": ADMIN_GROUP in groups,
    }


def visible(services, who):
    return [s for s in services if who["admin"] or not s.get("admin")]


def tile(s):
    e = html.escape
    title = f'<a href="{e(s["url"])}">{e(s["name"])}</a>' if s.get("url") else e(s["name"])
    lan = f' <a class="lan" href="{e(s["lan"])}">LAN</a>' if s.get("lan") else ""
    admin = ' <span class="tag">admin</span>' if s.get("admin") else ""
    return (f'<li class="tile" data-id="{e(s["id"])}"><span class="dot" title="checking"></span>'
            f'<div><h2>{title}{admin}</h2><p>{e(s.get("blurb", ""))}{lan}</p></div></li>')


PAGE = """<!doctype html><html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>{title}</title>
<style>
:root{{--bg:#161a1d;--card:#1f2428;--text:#e6e9ec;--muted:#9aa4ad;--primary:#34a1f4;--up:#3ccf7a;--down:#ef5b5b}}
*{{box-sizing:border-box}}body{{margin:0;font:16px/1.45 system-ui,-apple-system,Segoe UI,sans-serif;background:var(--bg);color:var(--text)}}
main{{max-width:880px;margin:0 auto;padding:32px 20px}}h1{{margin:0 0 4px;font-size:1.6rem}}.sub{{color:var(--muted);margin:0 0 24px}}
ul{{list-style:none;padding:0;margin:0;display:grid;gap:12px;grid-template-columns:repeat(auto-fill,minmax(260px,1fr))}}
.tile{{background:var(--card);border-radius:12px;padding:16px;display:flex;gap:12px;align-items:flex-start}}
.tile h2{{margin:0;font-size:1.05rem}}.tile p{{margin:4px 0 0;color:var(--muted);font-size:.9rem}}
a{{color:var(--primary);text-decoration:none}}a:hover{{text-decoration:underline}}.lan{{font-size:.8rem;margin-left:6px}}
.tag{{font-size:.7rem;color:var(--muted);border:1px solid #3a4148;border-radius:6px;padding:0 5px;margin-left:6px;vertical-align:middle}}
.dot{{flex:none;width:10px;height:10px;border-radius:50%;margin-top:7px;background:#555}}.dot.up{{background:var(--up)}}.dot.down{{background:var(--down)}}
footer{{margin-top:28px;color:var(--muted);font-size:.8rem}}
</style></head><body><main>
<h1>{title}</h1><p class="sub">Hi {name}. One sign-in covers everything below.</p>
<ul>{tiles}</ul><footer>Status refreshes every {cache}s. <a href="/outpost.goauthentik.io/sign_out">Sign out</a></footer>
</main><script>
async function refresh(){{try{{const r=await fetch('api/status');const d=await r.json();
for(const [id,s] of Object.entries(d.status)){{const el=document.querySelector(`[data-id="${{id}}"] .dot`);if(!el)continue;
el.className='dot '+(s.up?'up':'down');el.title=s.up?`up (${{s.code}}, ${{s.ms}} ms)`:`down (${{s.error||s.code}})`;}}}}catch(e){{}}}}
refresh();setInterval(refresh,{cache}000);
</script></body></html>"""


class Handler(BaseHTTPRequestHandler):
    server_version = "library-hub/0.1"

    def _send(self, code, body, ctype):
        data = body.encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(data)))
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        path = self.path.split("?", 1)[0]
        if path == "/healthz":
            return self._send(200, "ok", "text/plain")
        cfg = load_config()
        who = visitor(self.headers)
        services = visible(cfg["services"], who)
        if path == "/api/status":
            allowed = {s["id"] for s in services}
            data = {k: v for k, v in statuses(cfg["services"]).items() if k in allowed}
            return self._send(200, json.dumps({"user": who, "status": data}), "application/json")
        if path == "/":
            page = PAGE.format(title=html.escape(HUB_TITLE or cfg.get("title", "Library")), name=html.escape(who["name"]),
                               tiles="".join(tile(s) for s in services), cache=CACHE_SECONDS)
            return self._send(200, page, "text/html; charset=utf-8")
        return self._send(404, "not found", "text/plain")

    def log_message(self, fmt, *args):
        if "/healthz" not in (args[0] if args else ""):
            super().log_message(fmt, *args)


if __name__ == "__main__":
    port = int(os.environ.get("PORT", "8080"))
    ThreadingHTTPServer(("0.0.0.0", port), Handler).serve_forever()
