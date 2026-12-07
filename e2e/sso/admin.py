#!/usr/bin/env python3
"""TEST ONLY. Stands in for the sign-on's admin API in the e2e stack.

The hub asks the sign-on five things when an Admin answers a Join request.
This answers those five, in the shapes the sign-on uses, from a small JSON
file, so Approve and Decline can be tried with no real sign-on running:

    GET    /api/v3/core/users/?is_active=false&path=<path>&attributes=<json>
    GET    /api/v3/core/groups/?name=<name>
    PATCH  /api/v3/core/users/{pk}/            {"is_active": true} or {"is_active": false}
    POST   /api/v3/core/groups/{uuid}/add_user/ {"pk": n}
    DELETE /api/v3/core/users/{pk}/

Every call needs "Authorization: Bearer <SSO_ADMIN_TOKEN>". Two more routes
exist only here: GET /-/health/live/ (no token) and POST /e2e/reset/, which
puts the seeded people back.

It checks no password and signs nobody in; sso/nginx.conf does that. Every
person below is invented. Standard library only.
"""

from __future__ import annotations

import hashlib
import hmac
import json
import os
import sys
import threading
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

TOKEN = os.environ.get("SSO_ADMIN_TOKEN", "")
STATE = Path(os.environ.get("SSO_ADMIN_STATE", "/state/sso.json"))
PORT = int(os.environ.get("SSO_ADMIN_PORT", "9000"))
JOIN_PATH = os.environ.get("SSO_ADMIN_JOIN_PATH", "book-hoard/join")
NAMESPACE = uuid.UUID("6f1d3c1e-0000-4000-8000-0000000055e0")
MAX_BODY = 64 * 1024
LOCK = threading.Lock()

# (pk, username, name, groups). The first four are the people sso/nginx.conf
# signs in. The last two asked to join on the sign-on's public page and
# confirmed their address: not active, filed under the join path, in no group.
# early-reader already has an Audiobookshelf account of that name (seed.py),
# so their Join request shows an account an Admin may link.
PEOPLE = [
    (4, "admin-reader", "Admin Reader", ["readers", "e2e admins"]),
    (5, "reader-one", "Reader One", ["readers"]),
    (6, "reader-two", "Reader Two", ["readers"]),
    (7, "young-reader", "Young Reader", ["readers"]),
    (8, "new-reader", "New Reader", []),
    (9, "early-reader", "Early Reader", []),
]
PENDING = {"new-reader", "early-reader"}
GROUPS = ["readers", "e2e admins"]


def seeded() -> dict:
    users = {}
    for pk, username, name, _ in PEOPLE:
        pending = username in PENDING
        users[str(pk)] = {
            "pk": pk, "username": username, "name": name, "is_active": not pending,
            "email": f"{username}@example.org",
            "attributes": {"book_hoard_join": "confirmed"} if pending else {},
            "path": JOIN_PATH if pending else "users",
        }
    groups = {}
    for number, name in enumerate(GROUPS, start=1):
        groups[str(uuid.uuid5(NAMESPACE, name))] = {
            "num_pk": number, "name": name,
            "users": [pk for pk, _, _, member_of in PEOPLE if name in member_of],
        }
    return {"users": users, "groups": groups}


def load() -> dict:
    try:
        return json.loads(STATE.read_text())
    except (OSError, ValueError):
        state = seeded()
        save(state)
        return state


def save(state: dict) -> None:
    STATE.parent.mkdir(parents=True, exist_ok=True)
    scratch = STATE.with_suffix(".tmp")
    scratch.write_text(json.dumps(state, indent=1) + "\n")
    scratch.replace(STATE)


def group_brief(key: str, group: dict) -> dict:
    return {"pk": key, "num_pk": group["num_pk"], "name": group["name"], "is_superuser": False,
            "parent": None, "parent_name": None, "attributes": {}}


def user_view(state: dict, user: dict) -> dict:
    mine = {key: group for key, group in state["groups"].items() if user["pk"] in group["users"]}
    return {
        "pk": user["pk"], "username": user["username"], "name": user["name"],
        "is_active": user["is_active"], "last_login": None, "is_superuser": False,
        "groups": list(mine), "groups_obj": [group_brief(key, group) for key, group in mine.items()],
        "email": user["email"], "avatar": "", "attributes": user["attributes"],
        "uid": hashlib.sha256(user["username"].encode()).hexdigest(),
        "path": user["path"], "type": "internal",
        "uuid": str(uuid.uuid5(NAMESPACE, "user:" + user["username"])),
    }


def group_view(state: dict, key: str, group: dict) -> dict:
    members = [state["users"][str(pk)] for pk in group["users"] if str(pk) in state["users"]]
    return {**group_brief(key, group), "users": [user["pk"] for user in members],
            "users_obj": [{"pk": user["pk"], "username": user["username"], "name": user["name"],
                           "is_active": user["is_active"], "last_login": None, "email": user["email"],
                           "attributes": user["attributes"], "uid": hashlib.sha256(user["username"].encode()).hexdigest()}
                          for user in members]}


def page(results: list) -> dict:
    count = len(results)
    return {"pagination": {"next": 0, "previous": 0, "count": count, "current": 1, "total_pages": 1,
                           "start_index": 1 if count else 0, "end_index": count},
            "results": results}


class Refused(Exception):
    def __init__(self, status: int, body: dict):
        super().__init__(status)
        self.status, self.body = status, body


NOT_FOUND = Refused(404, {"detail": "Not found."})


def flag(raw: str, name: str) -> bool:
    if raw.lower() in ("true", "1"):
        return True
    if raw.lower() in ("false", "0"):
        return False
    raise Refused(400, {name: ["Must be a valid boolean."]})


def list_users(state: dict, query: dict) -> dict:
    users = list(state["users"].values())
    if "is_active" in query:
        want = flag(query["is_active"], "is_active")
        users = [u for u in users if u["is_active"] is want]
    for name in ("path", "username", "email", "name"):
        if name in query:
            users = [u for u in users if u[name] == query[name]]
    if "path_startswith" in query:
        users = [u for u in users if u["path"].startswith(query["path_startswith"])]
    if "attributes" in query:
        try:
            wanted = json.loads(query["attributes"])
        except ValueError:
            wanted = None
        if not isinstance(wanted, dict):
            raise Refused(400, {"attributes": ["filter: failed to parse JSON"]})
        users = [u for u in users if all(u["attributes"].get(k) == v for k, v in wanted.items())]
    return page([user_view(state, u) for u in sorted(users, key=lambda u: u["pk"])])


def list_groups(state: dict, query: dict) -> dict:
    groups = sorted(state["groups"].items(), key=lambda item: item[1]["num_pk"])
    if "name" in query:
        groups = [(key, group) for key, group in groups if group["name"] == query["name"]]
    return page([group_view(state, key, group) for key, group in groups])


def user_by_pk(state: dict, raw: str) -> dict:
    if not raw.isdigit() or raw not in state["users"]:
        raise NOT_FOUND
    return state["users"][raw]


def patch_user(state: dict, raw: str, body: dict) -> dict:
    user = user_by_pk(state, raw)
    if "is_active" in body and not isinstance(body["is_active"], bool):
        raise Refused(400, {"is_active": ["Must be a valid boolean."]})
    for name, kind in (("is_active", bool), ("name", str), ("email", str), ("path", str), ("attributes", dict)):
        if name in body:
            if not isinstance(body[name], kind):
                raise Refused(400, {name: ["Not a valid value."]})
            user[name] = body[name]
    save(state)
    return user_view(state, user)


def add_user(state: dict, key: str, body: dict) -> None:
    group = state["groups"].get(key)
    if group is None:
        raise NOT_FOUND
    if "pk" not in body:
        raise Refused(400, {"pk": ["This field is required."]})
    pk = body["pk"]
    if isinstance(pk, bool) or not isinstance(pk, int):
        raise Refused(400, {"pk": ["A valid integer is required."]})
    if str(pk) not in state["users"]:
        raise NOT_FOUND
    if pk not in group["users"]:
        group["users"].append(pk)
        save(state)


def delete_user(state: dict, raw: str) -> None:
    user = user_by_pk(state, raw)
    del state["users"][raw]
    for group in state["groups"].values():
        if user["pk"] in group["users"]:
            group["users"].remove(user["pk"])
    save(state)


class Handler(BaseHTTPRequestHandler):
    server_version = "sso-admin-stand-in"
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt: str, *args) -> None:
        if self.path == "/-/health/live/":
            return  # asked every few seconds by the container's own check
        sys.stderr.write("sso-admin: " + fmt % args + "\n")

    def answer(self, status: int, body: dict | None = None) -> None:
        payload = b"" if body is None else json.dumps(body).encode()
        self.send_response(status)
        if body is not None:
            self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(payload)

    def body(self) -> dict:
        try:
            length = int(self.headers.get("Content-Length") or 0)
        except ValueError:
            length = -1
        if length < 0 or length > MAX_BODY:
            self.close_connection = True
            raise Refused(400, {"detail": "Malformed request."})
        raw = self.rfile.read(length)
        if not raw:
            return {}
        try:
            parsed = json.loads(raw)
        except ValueError:
            raise Refused(400, {"detail": "JSON parse error"}) from None
        if not isinstance(parsed, dict):
            raise Refused(400, {"non_field_errors": ["Invalid data. Expected a dictionary."]})
        return parsed

    def signed(self) -> None:
        header = self.headers.get("Authorization", "")
        if not header:
            raise Refused(403, {"detail": "Authentication credentials were not provided."})
        kind, _, given = header.partition(" ")
        if kind.lower() != "bearer" or not hmac.compare_digest(given.strip().encode(), TOKEN.encode()):
            raise Refused(403, {"detail": "Token invalid/expired"})

    def route(self) -> tuple[int, dict | None]:
        url = urlsplit(self.path)
        method, path = self.command, url.path
        query = {key: values[-1] for key, values in parse_qs(url.query, keep_blank_values=True).items()}
        if path == "/-/health/live/" and method == "GET":
            return 200, None
        body = self.body() if method in ("PATCH", "POST", "PUT") else {}
        self.signed()
        # The sign-on's routes all end in a slash; it does not answer without one.
        parts = path.split("/")[1:]
        with LOCK:
            state = load()
            if parts == ["e2e", "reset", ""] and method == "POST":
                save(seeded())
                return 204, None
            if parts[:3] != ["api", "v3", "core"] or parts[-1] != "":
                raise NOT_FOUND
            rest = parts[3:-1]
            if rest == ["users"] and method == "GET":
                return 200, list_users(state, query)
            if rest == ["groups"] and method == "GET":
                return 200, list_groups(state, query)
            if len(rest) == 2 and rest[0] == "users":
                if method == "GET":
                    return 200, user_view(state, user_by_pk(state, rest[1]))
                if method == "PATCH":
                    return 200, patch_user(state, rest[1], body)
                if method == "DELETE":
                    delete_user(state, rest[1])
                    return 204, None
                raise Refused(405, {"detail": f'Method "{method}" not allowed.'})
            if len(rest) == 3 and rest[0] == "groups" and rest[2] == "add_user":
                if method != "POST":
                    raise Refused(405, {"detail": f'Method "{method}" not allowed.'})
                add_user(state, rest[1], body)
                return 204, None
        raise NOT_FOUND

    def handle_any(self) -> None:
        try:
            status, body = self.route()
        except Refused as refused:
            status, body = refused.status, refused.body
        self.answer(status, body)

    do_GET = do_POST = do_PATCH = do_PUT = do_DELETE = handle_any


def main() -> None:
    if len(TOKEN) < 32:
        raise SystemExit("sso-admin: SSO_ADMIN_TOKEN is not set; start the stack with e2e/up.sh, which makes one")
    with LOCK:
        load()
    server = ThreadingHTTPServer(("0.0.0.0", PORT), Handler)
    sys.stderr.write(f"sso-admin: TEST ONLY stand-in listening on {PORT}\n")
    server.serve_forever()


if __name__ == "__main__":
    main()
