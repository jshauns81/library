#!/usr/bin/env python3
"""What an Admin does on a new hub, done through the hub. TEST ONLY.

seed.py fills the Services before the hub exists. This runs once the hub
answers, as admin-reader through the sign-on stand-in, and does what an Admin
would do by hand:

  1. marks Household audiobooks and Household ebooks as the household's.
     Until a library is marked the hub Shares nothing from it;
  2. makes new-reader's Grimmory folder, which the hub cannot make, and
     Approves their Join request;
  3. Shares one ebook and one audiobook with new-reader.

Safe to run again: it changes nothing that is already in place. Standard
library only. up.sh runs it; `e2e/household.py` runs it by hand.
"""

from __future__ import annotations

import os
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

import content
import seed
from seed import Http

ADMIN_PORT = os.environ.get("E2E_ADMIN_PORT", "18101")
HUB = f"http://127.0.0.1:{ADMIN_PORT}"
EBOOK, AUDIOBOOK = "Ember Ledger", "Glass Tide"  # household Books, see content.py
# The steps of an Approve that come before the sign-in is switched on.
BEFORE_SIGN_ON = ["abs_user", "abs_library", "abs_key", "grimmory_user", "grimmory_library", "sync_login", "bridge"]


def say(message: str) -> None:
    print(f"household: {message}", flush=True)


class Hub(Http):
    """The hub as admin-reader. A POST is a form as the page sends it: with the
    token, and from the hub's own origin, which is what validPost asks for."""

    def post(self, path: str, form: dict, accept=()) -> int:
        csrf = self.call("GET", "/api/readers")[1]["csrf"]
        data = urllib.parse.urlencode({"csrf": csrf, **form}).encode()
        request = urllib.request.Request(self.base + path, data=data, method="POST", headers={
            "Origin": self.base, "Content-Type": "application/x-www-form-urlencoded", "Accept": "application/json"})
        try:
            with urllib.request.urlopen(request, timeout=60) as response:
                return response.status
        except urllib.error.HTTPError as error:
            if error.code not in accept:
                raise RuntimeError(f"POST {path} answered {error.code}: {error.read()[:300]!r}") from None
            return error.code


def household_libraries(creds: dict, hub_env: dict) -> dict:
    """The ids of the two household libraries, read from each Service."""
    abs_port = os.environ.get("E2E_ABS_PORT", "18378")
    grimmory_port = os.environ.get("E2E_GRIMMORY_PORT", "18060")
    audio = Http(f"http://127.0.0.1:{abs_port}", hub_env["ABS_TOKEN"])
    name = content.AUDIO_LIBRARIES["household"][0]
    abs_id = next(lib["id"] for lib in audio.call("GET", "/api/libraries")[1]["libraries"] if lib["name"] == name)
    anon = Http(f"http://127.0.0.1:{grimmory_port}")
    token = anon.call("POST", "/api/v1/auth/login", {
        "username": "e2e-admin", "password": creds["E2E_GRIMMORY_ADMIN_PASSWORD"]})[1]["accessToken"]
    ebooks = Http(anon.base, token)
    name = content.EBOOK_LIBRARIES["household"][0]
    grimmory_id = next(lib["id"] for lib in ebooks.call("GET", "/api/v1/libraries")[1] if lib["name"] == name)
    items = audio.call("GET", f"/api/libraries/{abs_id}/items?limit=0")[1]["results"]
    item = next(i["id"] for i in items if i["media"]["metadata"]["title"] == AUDIOBOOK)
    book = next(b["id"] for b in ebooks.call("GET", "/api/v1/books")[1]
                if (b.get("metadata") or {}).get("title") == EBOOK and b.get("libraryId") == grimmory_id)
    return {"abs": abs_id, "grimmory": str(grimmory_id), "item": item, "book": str(book)}


def mark(hub: Hub, source: str, library: str) -> None:
    def marked() -> bool:
        # 409 until the hub's first Sharing pass has read the Services' libraries
        return hub.post("/share/household", {"source": source, "library": library, "household": "1"},
                    accept=(409, 502, 503)) == 204
    seed.wait_for(f"the hub to mark the {source} household library", marked, 180)


def approve(hub: Hub) -> None:
    def record() -> dict | None:
        return next((r for r in hub.call("GET", "/api/readers")[1]["readers"] if r["reader"] == seed.NEW_READER), None)

    mine = record()
    if mine and mine["state"] == "ready":
        return
    box = seed.container("grimmory")
    folder = f"{seed.PERSONAL_EBOOK_ROOT}/{seed.NEW_READER}"
    seed.docker("exec", "-u", "0", box, "mkdir", "-p", folder)
    seed.docker("exec", "-u", "0", box, "chown", "1000:1000", folder)
    if mine is None:
        hub.post("/readers/approve", {"reader": seed.NEW_READER, "young": "0", "personal": "1"})
        say(f"Approved {seed.NEW_READER}")
    deadline = time.monotonic() + 180
    while time.monotonic() < deadline:
        mine = record()
        state = {s["step"]: s["state"] for s in (mine or {}).get("steps", [])}
        # the sign-in is switched on only when everything before it is in place
        if state.get("sign_on") == "done":
            early = [step for step in BEFORE_SIGN_ON if state.get(step, "done") != "done"]
            if early:
                raise SystemExit(f"household: the sign-in was switched on before {early}")
        if mine and mine["state"] == "ready":
            say(f"{seed.NEW_READER} is set up")
            return
        stopped = next((s for s in (mine or {}).get("steps", []) if s["state"] == "failed"), None)
        if stopped:
            hub.post("/readers/retry", {"reader": seed.NEW_READER, "step": stopped["step"]}, accept=(409,))
        time.sleep(2)
    raise SystemExit(f"household: {seed.NEW_READER} was not set up: {mine}")


def share(hub: Hub, ids: dict) -> None:
    have = {(s["title"], s["format"]) for s in hub.call("GET", f"/api/share?reader={seed.NEW_READER}")[1]["shares"]}
    for title, kind, ref in ((EBOOK, "ebook", "cgrimmory:" + ids["book"]), (AUDIOBOOK, "audiobook", "cabs:" + ids["item"])):
        if (title, kind) in have:
            continue
        hub.post("/share/give", {"reader": seed.NEW_READER, "kind": "book", "book": ref, "format": kind})
        say(f"Shared {title} ({kind}) with {seed.NEW_READER}")

    def applied() -> bool:
        shares = hub.call("GET", f"/api/share?reader={seed.NEW_READER}")[1]["shares"]
        return len(shares) >= 2 and all(s["state"] == "applied" for s in shares)
    seed.wait_for("the Shares to reach the Services", applied, 180)


def main() -> None:
    creds = seed.load_env(seed.GEN / "credentials.env")
    hub_env = seed.load_env(seed.GEN / "hub.env")
    if not creds or not hub_env:
        raise SystemExit("household: the stack is not seeded; start it with ./up.sh")
    hub = Hub(HUB)
    seed.wait_for("the hub to answer an Admin", lambda: hub.call("GET", "/api/readers")[0] == 200, 120)
    ids = household_libraries(creds, hub_env)
    mark(hub, "abs", ids["abs"])
    mark(hub, "grimmory", ids["grimmory"])
    say("Household audiobooks and Household ebooks are marked as the household's")
    approve(hub)
    share(hub, ids)
    say("done")


if __name__ == "__main__":
    sys.dont_write_bytecode = True
    main()
