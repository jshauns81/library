#!/usr/bin/env python3
"""Seed the Book Hoard e2e stack. TEST ONLY; safe to run again.

It makes the synthetic Books (content.py), copies them into the Services'
volumes, and then sets every Service up through its own API: accounts,
libraries, listening and reading progress. It starts the stand-in for the
sign-on's admin API and switches on what the hub needs to set a Reader up.
Last, it writes the hub's environment and tiles under .generated/, which Git
ignores.

Reader names are invented. Passwords come from .generated/credentials.env,
which up.sh fills with random values and this file adds two tokens to.
"""

from __future__ import annotations

import base64
import json
import os
import secrets
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

import content

HERE = Path(__file__).resolve().parent
GEN = HERE / ".generated"
PROJECT = "bookhoard-e2e"

# Invented names. The sign-on stand-ins (sso/nginx.conf, sso/admin.py) use the same people.
ADMIN, READER_ONE = "admin-reader", "reader-one"
JOIN_LATER = ["reader-two", "young-reader"]  # no Service accounts yet, on purpose
NEW_READER = "new-reader"  # waits in sso/admin.py to be Approved; nothing is made for them here
# Waits in sso/admin.py too, and has an Audiobookshelf account from before the
# hub: their Join request shows an account that an Admin may link.
EARLY_READER = "early-reader"
ADMIN_GROUP = "e2e admins"
READER_GROUP = "readers"  # the group sso/nginx.conf gives every Reader
JOIN_PATH = "book-hoard/join"  # where sso/admin.py files a Join request
SSO_PROXY = "203.0.113.2"  # the stand-in's fixed address in compose.yaml (TEST-NET-3)
SSO_ADMIN = "http://sso-admin:9000"  # sso/admin.py, as the hub reaches it
# A Personal library is made at <root>/<reader>, as each Service sees the path.
PERSONAL_EBOOK_ROOT, PERSONAL_AUDIO_ROOT = "/books/readers", "/audiobooks/readers"
# Made here, not in up.sh, so a stack seeded before they existed gains them.
TOKENS = ["E2E_BRIDGE_ADMIN_TOKEN", "E2E_SSO_ADMIN_TOKEN"]


def log(message: str) -> None:
    print(f"seed: {message}", flush=True)


def load_env(path: Path) -> dict[str, str]:
    values = {}
    if path.exists():
        for line in path.read_text().splitlines():
            if line and not line.startswith("#") and "=" in line:
                key, value = line.split("=", 1)
                values[key] = value
    return values


class Http:
    """A small JSON client. A non-2xx answer raises unless it is in `accept`."""

    def __init__(self, base: str, token: str = ""):
        self.base, self.token = base.rstrip("/"), token

    def call(self, method: str, path: str, body=None, *, form=None, accept=(), raw=False):
        headers = {"Accept": "application/json"}
        data = None
        if body is not None:
            data = json.dumps(body).encode()
            headers["Content-Type"] = "application/json"
        if form is not None:
            data = urllib.parse.urlencode(form).encode()
            headers["Content-Type"] = "application/x-www-form-urlencoded"
        if self.token:
            headers["Authorization"] = f"Bearer {self.token}"
        request = urllib.request.Request(self.base + path, data=data, method=method, headers=headers)
        try:
            with _OPENER.open(request, timeout=60) as response:
                status, payload = response.status, response.read()
        except urllib.error.HTTPError as error:
            status, payload = error.code, error.read()
            if status not in accept and not 300 <= status < 400:
                raise RuntimeError(f"{method} {path} answered {status}: {payload[:300]!r}") from None
        if raw:
            return status, payload
        try:
            return status, json.loads(payload) if payload else None
        except ValueError:
            return status, payload.decode(errors="replace")


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


_OPENER = urllib.request.build_opener(_NoRedirect)


def wait_for(what: str, check, seconds: int = 240):
    deadline = time.monotonic() + seconds
    last = None
    while time.monotonic() < deadline:
        try:
            result = check()
            if result:
                return result
        except Exception as error:  # the Service may still be starting
            last = error
        time.sleep(2)
    raise SystemExit(f"seed: gave up waiting for {what} ({last})")


def docker(*args: str, check: bool = True) -> str:
    done = subprocess.run(["docker", *args], capture_output=True, text=True)
    if check and done.returncode:
        raise SystemExit(f"seed: docker {' '.join(args[:3])} failed: {done.stderr.strip()}")
    return done.stdout


def container(service: str) -> str:
    found = docker("ps", "-q", "--filter", f"label=com.docker.compose.project={PROJECT}",
                   "--filter", f"label=com.docker.compose.service={service}").split()
    if not found:
        raise SystemExit(f"seed: the {service} container is not running; start the stack with ./up.sh")
    return found[0]


def compose(*args: str) -> None:
    done = subprocess.run(["docker", "compose", "--env-file", str(GEN / "credentials.env"),
                           "-f", str(HERE / "compose.yaml"), *args], capture_output=True, text=True)
    if done.returncode:
        raise SystemExit(f"seed: docker compose {' '.join(args)} failed: {done.stderr.strip()[-600:]}")


def make_tokens(creds: dict) -> None:
    """Add the tokens this file owns to credentials.env, once."""
    missing = [name for name in TOKENS if not creds.get(name)]
    if not missing:
        return
    with (GEN / "credentials.env").open("a") as out:
        for name in missing:
            creds[name] = "e2e-test-only-" + secrets.token_hex(24)
            out.write(f"{name}={creds[name]}\n")
    log(f"made {len(missing)} test tokens")


def make_personal_roots() -> None:
    """The empty folders Personal libraries are made under. The hub has no
    file access, so each Service must find its root in place."""
    for service, root, owner in (("grimmory", PERSONAL_EBOOK_ROOT, "1000:1000"),
                                 ("audiobookshelf", PERSONAL_AUDIO_ROOT, None)):
        box = container(service)
        docker("exec", "-u", "0", box, "mkdir", "-p", root)
        if owner:
            docker("exec", "-u", "0", box, "chown", owner, root)


def copy_books(service: str, kind: str, libraries: dict, books: list, built: dict, owner: str | None = None) -> int:
    """Copy each Book folder the volume does not hold yet. Existing files are
    never rewritten, so a Service sees no change on a second run."""
    box = container(service)
    copied = 0
    for key, (_, root) in libraries.items():
        docker("exec", "-u", "0", box, "mkdir", "-p", root)
        have = set(docker("exec", box, "sh", "-c", f"cd '{root}' && find . -mindepth 1 -type d").splitlines())
        for book in (b for b in books if b.library == key):
            if f"./{book.folder}" in have:
                continue
            target = f"{root}/{book.folder}"
            docker("exec", "-u", "0", box, "mkdir", "-p", target)
            docker("cp", f"{built[book.key]}/.", f"{box}:{target}")
            copied += 1
        if owner:
            docker("exec", "-u", "0", box, "chown", "-R", owner, root)
    log(f"{service}: copied {copied} new {kind} folders")
    return copied


# --- Audiobookshelf ---------------------------------------------------------

def seed_audiobookshelf(base: str, creds: dict, built: dict, old_token: str) -> str:
    anon = Http(base)
    status = wait_for("Audiobookshelf", lambda: anon.call("GET", "/status")[1])
    if not status.get("isInit"):
        anon.call("POST", "/init", {"newRoot": {"username": "root", "password": creds["E2E_ABS_ROOT_PASSWORD"]}})
        log("audiobookshelf: created the root account")

    def login(username: str, password: str) -> Http:
        _, session = anon.call("POST", "/login", {"username": username, "password": password})
        return Http(base, session["user"].get("accessToken") or session["user"]["token"])

    root = login("root", creds["E2E_ABS_ROOT_PASSWORD"])
    copy_books("audiobookshelf", "audiobook", content.AUDIO_LIBRARIES, content.AUDIOBOOKS, built)

    libraries = {lib["name"]: lib for lib in root.call("GET", "/api/libraries")[1]["libraries"]}
    ids = {}
    for key, (name, folder) in content.AUDIO_LIBRARIES.items():
        if name not in libraries:
            _, libraries[name] = root.call("POST", "/api/libraries", {
                "name": name, "folders": [{"fullPath": folder}], "mediaType": "book",
                "icon": "audiobookshelf", "provider": "audible"})
            log(f"audiobookshelf: created library {name!r}")
        ids[key] = libraries[name]["id"]

    def items(key: str) -> list:
        return root.call("GET", f"/api/libraries/{ids[key]}/items?limit=0")[1]["results"]

    for key in ids:
        want = sum(1 for b in content.AUDIOBOOKS if b.library == key)
        if len(items(key)) < want:
            root.call("POST", f"/api/libraries/{ids[key]}/scan")
        wait_for(f"Audiobookshelf to scan {want} Books into {key}", lambda: len(items(key)) >= want)
    by_title = {item["media"]["metadata"]["title"]: item for key in ids for item in items(key)}

    users = {user["username"]: user for user in root.call("GET", "/api/users")[1]["users"]}
    wanted = {
        ADMIN: {"type": "admin", "password": creds["E2E_ABS_ADMIN_PASSWORD"]},
        # The existing Reader opens their Personal library and nothing else.
        READER_ONE: {"type": "user", "password": creds["E2E_ABS_READER_ONE_PASSWORD"],
                     "librariesAccessible": [ids["reader-one"]],
                     "permissions": {"download": True, "update": False, "delete": False, "upload": False,
                                     "accessAllLibraries": False, "accessAllTags": True,
                                     "accessExplicitContent": True, "selectedTagsNotAccessible": False}},
    }
    for username, spec in wanted.items():
        if username not in users:
            root.call("POST", "/api/users", {"username": username, "email": f"{username}@example.org",
                                              "isActive": True, **spec})
            log(f"audiobookshelf: created {spec['type']} {username}")
    # An account from before the hub, with a password nobody keeps: the hub
    # gives it a key of its own if an Admin links it.
    if EARLY_READER not in users:
        root.call("POST", "/api/users", {"username": EARLY_READER, "email": f"{EARLY_READER}@example.org",
                                          "isActive": True, "type": "user", "password": secrets.token_urlsafe(24),
                                          "librariesAccessible": [ids["household"]],
                                          "permissions": {"download": True, "update": False, "delete": False,
                                                          "upload": False, "accessAllLibraries": False,
                                                          "accessAllTags": True, "accessExplicitContent": False,
                                                          "selectedTagsNotAccessible": False}})
        log(f"audiobookshelf: created user {EARLY_READER}, who has not joined Book Hoard yet")

    # Listening progress, written by each Reader as themselves and only once.
    progress = {
        # Glass Tide is held as an ebook too; Rivet and Rope is an audiobook only.
        ADMIN: [("Ember Ledger", 1.0), ("Glass Tide", 0.55), ("Rivet and Rope", 0.2)],
        # Cinnamon Ash and Ink Before Dawn are held as ebooks too, so they have
        # a Book cover. The Folded Coast is an audiobook only: its one cover is
        # square, and Book Hoard draws its own instead.
        READER_ONE: [("The Spice Road Door", 1.0), ("Cinnamon Ash", 0.4), ("Ink Before Dawn", 0.15),
                     ("The Folded Coast", 0.3)],
    }
    for username, entries in progress.items():
        reader = login(username, wanted[username]["password"])
        have = {p["libraryItemId"] for p in reader.call("GET", "/api/me")[1].get("mediaProgress", [])}
        for title, fraction in entries:
            item = by_title[title]
            if item["id"] in have:
                continue
            duration = item["media"].get("duration") or content.CHAPTER_SECONDS * 3
            reader.call("PATCH", f"/api/me/progress/{item['id']}", {
                "duration": duration, "currentTime": duration * fraction, "progress": fraction,
                "isFinished": fraction >= 1})
        log(f"audiobookshelf: {username} has progress on {len(entries)} Books")

    # The hub reads with an API key that belongs to root. The key is shown only
    # when it is made, so keep the one in hub.env while it still works.
    if old_token and Http(base, old_token).call("GET", "/api/libraries", accept=(401, 403))[0] == 200:
        return old_token
    root_id = root.call("GET", "/api/me")[1]["id"]
    for key in root.call("GET", "/api/api-keys")[1].get("apiKeys", []):
        if key["name"] == "book-hoard-e2e":
            root.call("DELETE", f"/api/api-keys/{key['id']}")
    _, made = root.call("POST", "/api/api-keys", {"name": "book-hoard-e2e", "userId": root_id, "isActive": True})
    log("audiobookshelf: made an API key for the hub")
    return made["apiKey"]["apiKey"]


# --- Grimmory ---------------------------------------------------------------

def seed_grimmory(base: str, creds: dict, built: dict) -> None:
    anon = Http(base)
    wait_for("Grimmory", lambda: anon.call("GET", "/api/v1/healthcheck")[0] == 200)
    admin_login = {"username": "e2e-admin", "password": creds["E2E_GRIMMORY_ADMIN_PASSWORD"]}
    if not anon.call("GET", "/api/v1/setup/status")[1].get("data"):
        anon.call("POST", "/api/v1/setup", {**admin_login, "name": "E2E Admin", "email": "e2e-admin@example.org"})
        log("grimmory: created the admin account")

    def login(body: dict) -> Http:
        return Http(base, anon.call("POST", "/api/v1/auth/login", body)[1]["accessToken"])

    admin = login(admin_login)
    copy_books("grimmory", "ebook", content.EBOOK_LIBRARIES, content.EBOOKS, built, owner="1000:1000")

    libraries = {lib["name"]: lib for lib in admin.call("GET", "/api/v1/libraries")[1]}
    ids = {}
    for key, (name, folder) in content.EBOOK_LIBRARIES.items():
        if name not in libraries:
            _, libraries[name] = admin.call("POST", "/api/v1/libraries", {
                "name": name, "icon": "book", "iconType": "LUCIDE", "paths": [{"path": folder}], "watch": False})
            log(f"grimmory: created library {name!r}")
        ids[key] = libraries[name]["id"]

    def books(key: str) -> list:
        return admin.call("GET", f"/api/v1/libraries/{ids[key]}/book")[1]

    for key in ids:
        want = sum(1 for b in content.EBOOKS if b.library == key)
        if len(books(key)) < want:
            admin.call("PUT", f"/api/v1/libraries/{ids[key]}/refresh")
        wait_for(f"Grimmory to scan {want} Books into {key}", lambda: len(books(key)) >= want)

    users = {user["username"] for user in admin.call("GET", "/api/v1/users")[1]}
    accounts = {
        # The hub's Service account reads every library and changes nothing.
        "hub-reader": ("Book Hoard hub", creds["E2E_GRIMMORY_HUB_PASSWORD"], list(ids.values())),
        READER_ONE: ("Reader One", creds["E2E_GRIMMORY_READER_ONE_PASSWORD"], [ids["reader-one"]]),
    }
    for username, (name, password, selected) in accounts.items():
        if username not in users:
            admin.call("POST", "/api/v1/auth/register", {
                "username": username, "password": password, "name": name, "email": f"{username}@example.org",
                "permissionDownload": True, "permissionAccessOpds": True, "selectedLibraries": selected})
            log(f"grimmory: created {username}")

    reader = login({"username": READER_ONE, "password": creds["E2E_GRIMMORY_READER_ONE_PASSWORD"]})
    mine = {b["metadata"]["title"]: b for b in reader.call("GET", f"/api/v1/libraries/{ids['reader-one']}/book")[1]}
    book = mine["A Map of Warm Rooms"]
    # The list of a library's Books carries no place, so ask for this Book's.
    # Writing it again would move its time forward on every run.
    _, place = reader.call("GET", f"/api/v1/app/books/{book['id']}/progress")
    if not ((place or {}).get("epubProgress") or {}).get("percentage"):
        reader.call("POST", "/api/v1/books/progress", {
            "bookId": book["id"], "epubProgress": {"cfi": "epubcfi(/6/4!/4/2/1:0)", "percentage": 30.0}}, accept=(204,))
        log("grimmory: reader-one is part-way through one ebook")


# --- BookBridge -------------------------------------------------------------

# Runs inside the BookBridge container. BookBridge keeps these settings in its
# database, where they win over the environment, and reads them when it starts.
BRIDGE_SETTINGS = """
import json, sqlite3, sys
want = json.loads(sys.argv[1])
db = sqlite3.connect('/data/database.db', timeout=20)
have = dict(db.execute('select key, value from settings'))
changed = sorted(key for key, value in want.items() if have.get(key) != value)
for key in changed:
    db.execute('insert into settings (key, value) values (?, ?) '
               'on conflict(key) do update set value = excluded.value', (key, want[key]))
db.commit()
print(json.dumps(changed))
"""


def seed_bookbridge(base: str, creds: dict) -> None:
    """BookBridge answers its health check only after first-run setup. It gets
    the addresses of Audiobookshelf and Grimmory and no login of its own for
    either: it reaches them only as a Reader the hub has set up, with that
    Reader's logins. No models, so it never transcribes.

    Two more things are switched on for the hub. Remote auth lets a request carry
    the Reader's name in X-authentik-username, as the sign-on proxy sends it.
    The admin API (ADMIN_API_TOKEN in compose.yaml) lets the hub make a
    BookBridge reader when an Admin Approves a Join request.
    """
    bridge = Http(base)

    def health():
        return bridge.call("GET", "/healthcheck", accept=(503,), raw=True)

    # Before setup the check answers 302 to a browser and 503 to a JSON client.
    status, body = wait_for("BookBridge", health)
    if status != 200:
        password = creds["E2E_BRIDGE_PASSWORD"]
        bridge.call("POST", "/setup", form={"username": "e2e-admin", "password": password,
                                            "confirm_password": password})
        log("bookbridge: finished first-run setup")
        status, body = health()
    if status != 200 or body.strip() != b"OK":
        raise SystemExit(f"seed: BookBridge health check answered {status}")

    # The hub's address changes each time its container is made, so the whole
    # of this stack's own network is trusted. TEST ONLY: that includes the
    # loopback port, so anyone on this machine can be any BookBridge reader.
    box = container("bookbridge")
    networks = docker("inspect", box, "--format", "{{range .NetworkSettings.Networks}}{{.NetworkID}} {{end}}").split()
    subnets = docker("network", "inspect", *networks, "--format", "{{range .IPAM.Config}}{{.Subnet}} {{end}}").split()
    changed = json.loads(docker("exec", box, "python3", "-c", BRIDGE_SETTINGS, json.dumps({
        "REMOTE_AUTH_ENABLED": "true", "REMOTE_AUTH_HEADER": "X-authentik-username",
        "REMOTE_AUTH_TRUSTED_PROXIES": ",".join(sorted(subnets)),
        "ABS_SERVER": "http://audiobookshelf:80",
        "BOOKLORE_ENABLED": "true", "BOOKLORE_SERVER": "http://grimmory:6060"})))

    # Makes BookBridge again when its token is new, and starts the stand-in for
    # the sign-on's admin API. Neither is touched when nothing has changed.
    compose("up", "-d", "--wait", "bookbridge", "sso-admin")
    if changed and container("bookbridge") == box:
        docker("restart", box)
    if changed:
        log(f"bookbridge: set {', '.join(changed)}")

    admin = Http(base, creds["E2E_BRIDGE_ADMIN_TOKEN"])

    def readers():
        status, answer = admin.call("GET", "/api/v1/admin/users", accept=(401, 404, 429, 502, 503))
        return answer["users"] if status == 200 else None

    listed = wait_for("BookBridge's admin API", readers)
    log(f"bookbridge: the admin API lists {len(listed)} accounts")


def check_sso_admin(port: str, creds: dict) -> None:
    """The stand-in must answer the hub's first question about Join requests."""
    sso = Http(f"http://127.0.0.1:{port}", creds["E2E_SSO_ADMIN_TOKEN"])
    query = urllib.parse.urlencode({"is_active": "false", "path": JOIN_PATH,
                                    "attributes": json.dumps({"book_hoard_join": "confirmed"})})
    waiting = wait_for("the sign-on stand-in", lambda: sso.call("GET", f"/api/v3/core/users/?{query}")[1], 60)
    names = ", ".join(person["username"] for person in waiting["results"]) or "nobody"
    log(f"sign-on stand-in: waiting to be Approved: {names}")


# --- the hub's settings -----------------------------------------------------

def write_hub_settings(ports: dict, creds: dict, abs_token: str, secret_key: str) -> None:
    env = {
        "TZ": "Etc/UTC",
        "HUB_TITLE": "Book Hoard e2e",
        "HUB_ADMIN_GROUP": ADMIN_GROUP,
        "HUB_TRUSTED_PROXIES": f"{SSO_PROXY}/32",
        "HUB_ALLOW_ANY_PEER": "false",
        "HUB_LIBRARY_INTERVAL": "1m",
        "HUB_DOWNLOAD_INTERVAL": "30s",
        "ABS_URL": "http://audiobookshelf:80",
        "ABS_TOKEN": abs_token,
        # Seals the key the hub keeps for each Reader, so Listen plays in the app.
        "HUB_SECRET_KEY": secret_key,
        "GRIMMORY_URL": "http://grimmory:6060",
        "GRIMMORY_USERNAME": "hub-reader",
        "GRIMMORY_PASSWORD": creds["E2E_GRIMMORY_HUB_PASSWORD"],
        "BOOKBRIDGE_URL": "http://bookbridge:5757",
        # Join requests and Approve. The sign-on's admin API is sso/admin.py;
        # the hub sets a Reader up with Grimmory's admin and BookBridge's token.
        "AUTHENTIK_URL": SSO_ADMIN,
        "AUTHENTIK_TOKEN": creds["E2E_SSO_ADMIN_TOKEN"],
        "HUB_READER_GROUP": READER_GROUP,
        "HUB_JOIN_PATH": JOIN_PATH,
        "HUB_PERSONAL_EBOOK_ROOT": PERSONAL_EBOOK_ROOT,
        "HUB_PERSONAL_AUDIO_ROOT": PERSONAL_AUDIO_ROOT,
        "GRIMMORY_ADMIN_USERNAME": "e2e-admin",
        "GRIMMORY_ADMIN_PASSWORD": creds["E2E_GRIMMORY_ADMIN_PASSWORD"],
        "BOOKBRIDGE_ADMIN_TOKEN": creds["E2E_BRIDGE_ADMIN_TOKEN"],
        # Notices by Web Push. No push service is reached from a test browser;
        # the subject only has to be set for the hub to switch the part on.
        "HUB_PUSH_SUBJECT": "mailto:book-hoard-e2e@example.org",
        # Observe makes the hub read the whole of both catalogues, as a hub that
        # follows a Series does, and changes nothing. An audiobook can then be
        # shown with the cover of the ebook that shares its title and author.
        "HUB_KEEPER_MODE": "observe",
        # LazyLibrarian, Hardcover and Ollama stay unset: the hub runs without them.
    }
    text = "# Generated by e2e/seed.py. TEST ONLY: these values open nothing but the e2e stack.\n"
    text += "".join(f"{key}={value}\n" for key, value in env.items())
    target = GEN / "hub.env"
    if not target.exists() or target.read_text() != text:
        target.touch(mode=0o600)
        target.write_text(text)

    def tile(ident, name, blurb, port, health, admin=False):
        url = f"http://127.0.0.1:{port}/"
        return {"id": ident, "name": name, "blurb": blurb, "url": url, "lan": url, "health": health, "admin": admin}

    services = {"title": "Book Hoard e2e", "services": [
        tile("abs", "Audiobookshelf", "Audiobooks", ports["abs"], "http://audiobookshelf:80/healthcheck"),
        tile("grimmory", "Grimmory", "Ebook library and reader", ports["grimmory"],
             "http://grimmory:6060/api/v1/healthcheck"),
        tile("bridge", "BookBridge", "Sync audiobook and ebook progress", ports["bridge"],
             "http://bookbridge:5757/healthcheck", admin=True),
    ]}
    text = json.dumps(services, indent=2) + "\n"
    target = GEN / "services.json"
    if not target.exists() or target.read_text() != text:
        target.write_text(text)
    target.chmod(0o644)  # the hub runs as another user and must read its tiles


def main() -> None:
    creds = load_env(GEN / "credentials.env")
    if not creds:
        raise SystemExit("seed: no .generated/credentials.env; start the stack with ./up.sh")
    ports = {"abs": os.environ.get("E2E_ABS_PORT", "18378"),
             "grimmory": os.environ.get("E2E_GRIMMORY_PORT", "18060"),
             "bridge": os.environ.get("E2E_BRIDGE_PORT", "18081")}
    make_tokens(creds)
    log("making synthetic Books (ffmpeg); the first run takes about half a minute")
    built = content.build(GEN / "media")
    old = load_env(GEN / "hub.env")
    old_token = old.get("ABS_TOKEN", "")
    # The Readers' keys in the hub's database open only under the secret that
    # sealed them, so keep the one in hub.env.
    secret_key = old.get("HUB_SECRET_KEY") or base64.b64encode(secrets.token_bytes(32)).decode()
    abs_token = seed_audiobookshelf(f"http://127.0.0.1:{ports['abs']}", creds, built, old_token)
    seed_grimmory(f"http://127.0.0.1:{ports['grimmory']}", creds, built)
    make_personal_roots()
    seed_bookbridge(f"http://127.0.0.1:{ports['bridge']}", creds)
    check_sso_admin(os.environ.get("E2E_SSO_ADMIN_PORT", "18110"), creds)
    write_hub_settings(ports, creds, abs_token, secret_key)
    log(f"done. Readers: {ADMIN} (Admin), {READER_ONE} (existing), {', '.join(JOIN_LATER)} (no Service accounts), "
        f"{NEW_READER} and {EARLY_READER} (asked to join)")


if __name__ == "__main__":
    sys.dont_write_bytecode = True
    main()
