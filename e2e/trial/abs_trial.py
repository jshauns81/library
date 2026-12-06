#!/usr/bin/env python3
"""Sharing trial for Audiobookshelf 2.38.0. TEST ONLY; run against the e2e stack.

    python3 e2e/trial/abs_trial.py > e2e/out/trial-abs.txt

It makes a throwaway non-admin user, `trial-reader`, and asks the Service's
own API what that user can open under each sharing candidate:

  1. library access only                     (their Personal library)
  2. library access to a second library      (a whole library Shared)
  3. the tag allow-list                      (chosen Books Shared)
  4. the tag deny-list
  5. hard links and symbolic links of a Book folder into the Personal library

For the trial, "Reader One's audiobooks" plays the Personal library (P) and
"Household audiobooks" the other library (H). Everything the trial changes is
put back at the end: the user, tags, links, the extra Book and the setting.
"""

from __future__ import annotations

import sys
import time
from pathlib import Path

from common import Client, Transcript, container, credentials, docker, inside, throwaway_password, titles

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))
import content  # noqa: E402

BASE = "http://127.0.0.1:18378"
USER = "trial-reader"
OWN_TAG = "library:trial-reader"   # carried by every Book in the Personal library
SHARE_TAG = "shared:trial-reader"  # carried by each Book Shared with the Reader
HIDE_TAG = "hidden:trial-reader"   # deny-list variant
P_ROOT = "/audiobooks/AudioBooks/reader-one"
H_ROOT = "/audiobooks/AudioBooks/Household"
LINK_ROOT = f"{P_ROOT}/Shared with me"
ARRIVAL = content.Book("reader-one", "Wren Calloway", "A Late Arrival", genres=["Fantasy"])

t = Transcript()
anon = Client(BASE, "nobody")


def login(username: str, password: str, who: str) -> Client:
    status, body, _, _ = anon.call("POST", "/login", {"username": username, "password": password})
    if status != 200:
        raise SystemExit(f"trial: {username} could not sign in ({status})")
    return Client(BASE, who, body["user"].get("accessToken") or body["user"]["token"])


root = login("root", credentials()["E2E_ABS_ROOT_PASSWORD"], "admin")


def title(item: dict) -> str:
    return item["media"]["metadata"]["title"]


def library_items(client: Client, library: str) -> list[dict]:
    status, body, _, _ = client.call("GET", f"/api/libraries/{library}/items?limit=200")
    return body["results"] if status == 200 else []


def wait_for_scan(library: str) -> None:
    """Ask for a scan and wait until the Service reports no scan task running."""
    root.call("POST", f"/api/libraries/{library}/scan")
    time.sleep(2)
    for _ in range(90):
        tasks = root.call("GET", "/api/tasks")[1].get("tasks", [])
        if not any(task.get("action") == "library-scan" and not task.get("isFinished") for task in tasks):
            break
        time.sleep(1)
    time.sleep(1)


def set_tags(item: dict, tags: list[str]) -> int:
    return root.call("PATCH", f"/api/items/{item['id']}/media", {"tags": tags})[0]


def set_access(user_id: str, libraries: list[str], *, all_tags=True, tags=(), deny=False) -> None:
    status = root.call("PATCH", f"/api/users/{user_id}", {
        "librariesAccessible": libraries, "itemTagsSelected": list(tags),
        "permissions": {"download": True, "update": False, "delete": False, "upload": False,
                        "accessAllLibraries": False, "accessAllTags": all_tags,
                        "accessExplicitContent": True, "selectedTagsNotAccessible": deny}})[0]
    if status != 200:
        raise SystemExit(f"trial: could not change {USER} ({status})")


def see_items(body) -> str:
    return titles(body["results"], title)


def see_series(body) -> str:
    return "; ".join(f"{s['name']} ({len(s.get('books', []))} Books)" for s in body["results"]) or "none"


def see_search(body) -> str:
    books = [title(b["libraryItem"]) for b in body.get("book", [])]
    series = [s["series"]["name"] for s in body.get("series", [])]
    return f"Books {sorted(books)} Series {sorted(series)} tags {[x['name'] for x in body.get('tags', [])]}"


def see_shelves(body) -> str:
    parts = []
    for shelf in body:
        names = [e.get("name") or title(e) for e in shelf.get("entities", [])]
        parts.append(f"{shelf['id']}={sorted(names)}")
    return " ".join(parts) or "no shelves"


def see_filterdata(body) -> str:
    return (f"tags {sorted(body.get('tags', []))} series {sorted(s['name'] for s in body.get('series', []))} "
            f"authors {sorted(a['name'] for a in body.get('authors', []))}")


def library_view(who: Client, name: str, library: str, word: str) -> None:
    """Everything a client lists from one library."""
    t.ask(who, "GET", f"/api/libraries/{library}/items?limit=200", see=see_items, show=f"/api/libraries/{name}/items")
    t.ask(who, "GET", f"/api/libraries/{library}/series?limit=200", see=see_series, show=f"/api/libraries/{name}/series")
    t.ask(who, "GET", f"/api/libraries/{library}/search?q={word}", see=see_search,
          show=f"/api/libraries/{name}/search?q={word}")
    t.ask(who, "GET", f"/api/libraries/{library}/personalized", see=see_shelves,
          show=f"/api/libraries/{name}/personalized")
    t.ask(who, "GET", f"/api/libraries/{library}/filterdata", see=see_filterdata, show=f"/api/libraries/{name}/filterdata")
    t.ask(who, "GET", f"/api/libraries/{library}/authors", show=f"/api/libraries/{name}/authors",
          see=lambda b: str(sorted(f"{a['name']}:{a.get('numBooks')}" for a in b["authors"])))
    t.ask(who, "GET", f"/api/libraries/{library}/stats", show=f"/api/libraries/{name}/stats",
          see=lambda b: f"totalItems {b.get('totalItems')} totalAuthors {b.get('totalAuthors')}")


def item_routes(who: Client, label: str, item: dict) -> None:
    """Every route that opens one Book: details, playback, files, cover, download, progress."""
    ident = item["id"]
    detail = root.call("GET", f"/api/items/{ident}?expanded=1")[1]
    ino = detail["media"]["audioFiles"][0]["ino"]
    show = f"/api/items/<{label}>"
    t.ask(who, "GET", f"/api/items/{ident}", show=show, see=lambda b: f"title {title(b)!r} tags {b['media'].get('tags')}")
    status, body, _ = t.ask(who, "POST", f"/api/items/{ident}/play", {
        "deviceInfo": {"clientName": "sharing-trial"}, "supportedMimeTypes": ["audio/mpeg", "audio/mp4"],
        "mediaPlayer": "trial", "forceDirectPlay": True}, show=f"{show}/play",
        see=lambda b: f"session opened, {len(b.get('audioTracks', []))} track(s)")
    if status == 200:
        track = body["audioTracks"][0]["contentUrl"]
        t.ask(who, "GET", track, headers={"Range": "bytes=0-1023"}, show=f"{show}/file/<ino> (the session's track)")
        t.ask(anon, "GET", f"/public/session/{body['id']}/track/1", headers={"Range": "bytes=0-1023"},
              show="/public/session/<id>/track/1")
        who.call("POST", f"/api/session/{body['id']}/close", {})
    t.ask(who, "GET", f"/api/items/{ident}/file/{ino}", headers={"Range": "bytes=0-1023"}, show=f"{show}/file/<ino>")
    t.ask(who, "GET", f"/api/items/{ident}/file/{ino}/download", headers={"Range": "bytes=0-1023"},
          show=f"{show}/file/<ino>/download")
    t.ask(who, "GET", f"/api/items/{ident}/download", show=f"{show}/download")
    t.ask(who, "GET", f"/api/libraries/{item['libraryId']}/download?ids={ident}", show="/api/libraries/<lib>/download?ids=")
    t.ask(who, "GET", f"/api/items/{ident}/cover", show=f"{show}/cover")
    t.ask(anon, "GET", f"/api/items/{ident}/cover", show=f"{show}/cover")
    t.ask(who, "POST", "/api/items/batch/get", {"libraryItemIds": [ident]}, show="/api/items/batch/get",
          see=lambda b: titles(b.get("libraryItems", []), title))
    t.ask(who, "PATCH", f"/api/me/progress/{ident}", {"duration": 180, "currentTime": 9, "progress": 0.05},
          show="/api/me/progress/<item>")
    who.call("DELETE", f"/api/me/progress/{ident}")


def cleanup(libs: dict) -> None:
    """Put the stack back as the seed left it. Safe when nothing is there."""
    for user in root.call("GET", "/api/users")[1]["users"]:
        if user["username"] == USER:
            root.call("DELETE", f"/api/users/{user['id']}")
    inside("audiobookshelf", f"rm -rf '{LINK_ROOT}' '{P_ROOT}/{ARRIVAL.folder}' '{P_ROOT}/{ARRIVAL.author}'")
    for key in ("P", "H"):
        wait_for_scan(libs[key])
        root.call("DELETE", f"/api/libraries/{libs[key]}/issues")
        for item in library_items(root, libs[key]):
            if item["media"].get("tags"):
                set_tags(item, [])
    for found in root.call("GET", f"/api/libraries/{libs['H']}/collections")[1].get("results", []):
        if found["name"] == "trial collection":
            root.call("DELETE", f"/api/collections/{found['id']}")
    root.call("PATCH", "/api/settings", {"storeMetadataWithItem": False})


def main() -> None:
    libraries = {lib["name"]: lib["id"] for lib in root.call("GET", "/api/libraries")[1]["libraries"]}
    libs = {"P": libraries["Reader One's audiobooks"], "H": libraries["Household audiobooks"]}
    cleanup(libs)

    by_title = {title(i): i for key in libs for i in library_items(root, libs[key])}
    own = by_title["Murmuration"]                      # in P
    shared_a, shared_b = by_title["Ember Ledger"], by_title["Glass Tide"]   # H, The Lantern Circuit 1 and 2
    unshared = by_title["The Brass Sparrow"]           # H, Clockwork Almanac 1: never Shared by tag
    password = throwaway_password()
    status, made, _, _ = root.call("POST", "/api/users", {
        "username": USER, "password": password, "type": "user", "email": f"{USER}@example.org", "isActive": True})
    user_id = made["user"]["id"]
    print("# Audiobookshelf sharing trial")
    print(f"Server {anon.call('GET', '/status')[1]['serverVersion']}. P = Reader One's audiobooks "
          f"({len(library_items(root, libs['P']))} Books), H = Household audiobooks "
          f"({len(library_items(root, libs['H']))} Books). `{USER}` is a non-admin user (type user).")

    # ---------------------------------------------------------------- 1
    t.heading("1. Library access only: librariesAccessible=[P]  (requirement a)")
    set_access(user_id, [libs["P"]])
    reader = login(USER, password, USER)
    t.ask(reader, "GET", "/api/libraries", see=lambda b: str([lib["name"] for lib in b["libraries"]]))
    t.ask(reader, "GET", f"/api/libraries/{libs['P']}/items?limit=200", see=see_items, show="/api/libraries/P/items")
    t.say("-- a Book in P")
    item_routes(reader, "P Book", own)
    t.say("-- library H and a Book in it")
    for path in ("items?limit=200", "series", "search?q=tide", "personalized", "filterdata", "authors", "stats", "collections"):
        t.ask(reader, "GET", f"/api/libraries/{libs['H']}/{path}", show=f"/api/libraries/H/{path}")
    item_routes(reader, "H Book", unshared)
    series_id = root.call("GET", f"/api/items/{unshared['id']}?expanded=1")[1]["media"]["metadata"]["series"][0]["id"]
    author_id = root.call("GET", f"/api/items/{unshared['id']}?expanded=1")[1]["media"]["metadata"]["authors"][0]["id"]
    t.ask(reader, "GET", f"/api/series/{series_id}", show="/api/series/<H series>",
          see=lambda b: f"name {b.get('name')!r}, fields {sorted(b)}")
    t.ask(reader, "GET", f"/api/authors/{author_id}?include=items", show="/api/authors/<H author>?include=items",
          see=lambda b: f"name {b.get('name')!r} Books {[title(i) for i in b.get('libraryItems', [])]}")
    t.ask(reader, "GET", f"/api/authors/{author_id}/image", show="/api/authors/<H author>/image")

    # ---------------------------------------------------------------- 2
    t.heading("2. A whole library Shared: librariesAccessible=[P, H]  (requirement c)")
    set_access(user_id, [libs["P"], libs["H"]])
    t.ask(reader, "GET", "/api/libraries", see=lambda b: str([lib["name"] for lib in b["libraries"]]))
    t.ask(reader, "GET", f"/api/libraries/{libs['H']}/items?limit=200", see=see_items, show="/api/libraries/H/items")
    item_routes(reader, "H Book", unshared)
    t.say("-- the Reader listens to half of an H Book, then the Admin takes library H away again")
    session = reader.call("POST", f"/api/items/{unshared['id']}/play", {
        "deviceInfo": {"clientName": "sharing-trial"}, "supportedMimeTypes": ["audio/mpeg", "audio/mp4"],
        "mediaPlayer": "trial", "forceDirectPlay": True})[1]
    t.ask(reader, "POST", f"/api/session/{session['id']}/sync", {"currentTime": 90, "timeListened": 30, "duration": 180},
          show="/api/session/<id>/sync")
    set_access(user_id, [libs["P"]])
    after_unshare(reader, unshared, session, libs["H"], "H")
    t.say("-- library H is Shared again")
    set_access(user_id, [libs["P"], libs["H"]])
    t.ask(reader, "GET", f"/api/me/progress/{unshared['id']}", show="/api/me/progress/<H Book>",
          see=lambda b: f"progress {b.get('progress')} currentTime {b.get('currentTime')}")
    reader.call("DELETE", f"/api/me/progress/{unshared['id']}")

    # ---------------------------------------------------------------- 3
    t.heading("3. Tag allow-list: accessAllTags=false, selectedTagsNotAccessible=false  (requirement b)")
    t.say(f"-- 3.1 the Reader may open [P, H]; allow-list = [{SHARE_TAG!r}]; two H Books carry the tag; no P Book has a tag")
    for item in (shared_a, shared_b):
        t.ask(root, "PATCH", f"/api/items/{item['id']}/media", {"tags": [SHARE_TAG]},
              show=f"/api/items/<{title(item)}>/media tags=[{SHARE_TAG}]", see=lambda b: f"updated {b.get('updated')}")
    set_access(user_id, [libs["P"], libs["H"]], all_tags=False, tags=[SHARE_TAG])
    library_view(reader, "P", libs["P"], "murmuration")
    t.say("-- an untagged Book in the Reader's own library P")
    item_routes(reader, "untagged P Book", own)

    t.say(f"-- 3.2 every P Book now carries {OWN_TAG!r}; allow-list = [{OWN_TAG!r}, {SHARE_TAG!r}]")
    t.ask(root, "POST", "/api/items/batch/update",
          [{"id": i["id"], "mediaPayload": {"tags": [OWN_TAG]}} for i in library_items(root, libs["P"])],
          show=f"/api/items/batch/update (12 P Books, tags=[{OWN_TAG}])", see=lambda b: f"updates {b.get('updates')}")
    set_access(user_id, [libs["P"], libs["H"]], all_tags=False, tags=[OWN_TAG, SHARE_TAG])
    library_view(reader, "P", libs["P"], "murmuration")
    library_view(reader, "H", libs["H"], "tide")
    t.say("-- a Shared H Book")
    item_routes(reader, "Shared H Book", shared_a)
    t.say("-- an H Book that is not Shared")
    item_routes(reader, "unshared H Book", unshared)
    t.ask(reader, "GET", f"/api/series/{series_id}", show="/api/series/<unshared H series>",
          see=lambda b: f"name {b.get('name')!r}")
    t.ask(reader, "GET", f"/api/authors/{author_id}?include=items", show="/api/authors/<unshared H author>?include=items",
          see=lambda b: f"name {b.get('name')!r} Books {[title(i) for i in b.get('libraryItems', [])]}")
    t.ask(reader, "GET", "/api/tags", show="/api/tags")
    status, collection, _, _ = root.call("POST", "/api/collections", {
        "libraryId": libs["H"], "name": "trial collection", "books": [shared_a["id"], unshared["id"]]})
    t.ask(reader, "GET", f"/api/libraries/{libs['H']}/collections", show="/api/libraries/H/collections",
          see=lambda b: str([(c["name"], [title(i) for i in c["books"]]) for c in b["results"]]))
    t.ask(reader, "GET", f"/api/collections/{collection['id']}", show="/api/collections/<mixed collection>",
          see=lambda b: str([title(i) for i in b["books"]]))
    status, playlist, _ = t.ask(reader, "POST", "/api/playlists", {
        "libraryId": libs["H"], "name": "trial playlist", "items": [{"libraryItemId": unshared["id"]}]},
        show="/api/playlists (adding the unshared H Book)",
        see=lambda b: str([title(i["libraryItem"]) for i in b.get("items", [])]) if isinstance(b, dict) else str(b[:80]))
    if status == 200:
        reader.call("DELETE", f"/api/playlists/{playlist['id']}")

    t.say("-- 3.3 where the tag lives, and whether a rescan keeps it")
    folder = root.call("GET", f"/api/items/{shared_a['id']}")[1]["path"]
    t.say("files in the Book folder: " + inside("audiobookshelf", f"ls -A '{folder}'").replace("\n", ", ").rstrip(", "))
    t.say("ffprobe tags that mention the share tag: " + (inside(
        "audiobookshelf", f"ffprobe -v error -show_entries format_tags -of json '{folder}'/*.m4b | grep -c 'shared:' || true").strip()))
    t.say("server copy /metadata/items/<item id>/metadata.json: " + inside(
        "audiobookshelf", f"tr -d '\\n ' < /metadata/items/{shared_a['id']}/metadata.json | grep -o '\"tags\":\\[[^]]*\\]'").strip())
    root.call("POST", f"/api/libraries/{libs['H']}/scan?force=1")
    wait_for_scan(libs["H"])
    t.ask(root, "GET", f"/api/items/{shared_a['id']}", show="/api/items/<Shared H Book> after a forced rescan",
          see=lambda b: f"tags {b['media'].get('tags')}")

    t.say("-- 3.4 a new Book arrives in P with no tag")
    source = content.build_one(ARRIVAL, Path(__file__).resolve().parent.parent / ".generated" / "trial-media")
    box = container("audiobookshelf")
    docker("exec", box, "mkdir", "-p", f"{P_ROOT}/{ARRIVAL.folder}")
    docker("cp", f"{source}/.", f"{box}:{P_ROOT}/{ARRIVAL.folder}")
    wait_for_scan(libs["P"])
    arrival = next(i for i in library_items(root, libs["P"]) if title(i) == ARRIVAL.title)
    t.ask(root, "GET", f"/api/items/{arrival['id']}", show="/api/items/<new P Book>", see=lambda b: f"tags {b['media'].get('tags')}")
    t.ask(reader, "GET", f"/api/items/{arrival['id']}", show="/api/items/<new P Book>")
    t.ask(reader, "GET", f"/api/libraries/{libs['P']}/items?limit=200", show="/api/libraries/P/items",
          see=lambda b: f"{len(b['results'])} Books; new Book listed: {ARRIVAL.title in [title(i) for i in b['results']]}")
    set_tags(arrival, [OWN_TAG])
    t.ask(reader, "GET", f"/api/items/{arrival['id']}", show="/api/items/<new P Book> once tagged",
          see=lambda b: f"tags {b['media'].get('tags')}")

    t.say("-- 3.5 the item is removed from the database and found again by a scan (tags kept on the server only)")
    root.call("DELETE", f"/api/items/{arrival['id']}")
    wait_for_scan(libs["P"])
    again = next(i for i in library_items(root, libs["P"]) if title(i) == ARRIVAL.title)
    t.ask(root, "GET", f"/api/items/{again['id']}", show="/api/items/<new P Book, found again>",
          see=lambda b: f"same id {again['id'] == arrival['id']} tags {b['media'].get('tags')}")
    t.say("-- the same with the server setting storeMetadataWithItem=true, which writes metadata.json into the Book folder")
    root.call("PATCH", "/api/settings", {"storeMetadataWithItem": True})
    set_tags(again, [OWN_TAG])
    time.sleep(2)
    t.say("files in the Book folder: " + inside(
        "audiobookshelf", f"ls -A '{P_ROOT}/{ARRIVAL.folder}'").replace("\n", ", ").rstrip(", "))
    root.call("DELETE", f"/api/items/{again['id']}")
    wait_for_scan(libs["P"])
    third = next(i for i in library_items(root, libs["P"]) if title(i) == ARRIVAL.title)
    t.ask(root, "GET", f"/api/items/{third['id']}", show="/api/items/<new P Book, found again>",
          see=lambda b: f"same id {third['id'] == again['id']} tags {b['media'].get('tags')}")
    root.call("PATCH", "/api/settings", {"storeMetadataWithItem": False})

    t.say("-- 3.6 un-share one Book while the Reader is half-way through it")
    session = reader.call("POST", f"/api/items/{shared_a['id']}/play", {
        "deviceInfo": {"clientName": "sharing-trial"}, "supportedMimeTypes": ["audio/mpeg", "audio/mp4"],
        "mediaPlayer": "trial", "forceDirectPlay": True})[1]
    t.ask(reader, "POST", f"/api/session/{session['id']}/sync", {"currentTime": 90, "timeListened": 30, "duration": 180},
          show="/api/session/<id>/sync")
    t.ask(root, "PATCH", f"/api/items/{shared_a['id']}/media", {"tags": []}, show="/api/items/<Shared H Book>/media tags=[]",
          see=lambda b: f"updated {b.get('updated')}")
    after_unshare(reader, shared_a, session, libs["H"], "H")
    t.say("-- the Book is Shared again")
    set_tags(shared_a, [SHARE_TAG])
    t.ask(reader, "GET", f"/api/me/progress/{shared_a['id']}", show="/api/me/progress/<Shared H Book>",
          see=lambda b: f"progress {b.get('progress')} currentTime {b.get('currentTime')}")
    reader.call("DELETE", f"/api/me/progress/{shared_a['id']}")

    # ---------------------------------------------------------------- 4
    t.heading("4. Tag deny-list: accessAllTags=false, selectedTagsNotAccessible=true")
    t.say(f"-- the Reader may open [P, H]; deny-list = [{HIDE_TAG!r}]; every H Book except the two Shared ones carries it")
    hidden = [i for i in library_items(root, libs["H"]) if i["id"] not in (shared_a["id"], shared_b["id"])]
    root.call("POST", "/api/items/batch/update", [{"id": i["id"], "mediaPayload": {"tags": [HIDE_TAG]}} for i in hidden])
    set_access(user_id, [libs["P"], libs["H"]], all_tags=False, tags=[HIDE_TAG], deny=True)
    t.ask(reader, "GET", f"/api/libraries/{libs['P']}/items?limit=200", show="/api/libraries/P/items",
          see=lambda b: f"{len(b['results'])} Books (none of them tagged for this)")
    library_view(reader, "H", libs["H"], "tide")
    t.say("-- an H Book on the deny-list")
    item_routes(reader, "denied H Book", unshared)
    for item in hidden:
        set_tags(item, [])
    t.ask(reader, "GET", f"/api/items/{unshared['id']}", show="/api/items/<H Book with the tag removed>",
          see=lambda b: f"title {title(b)!r}: a Book with no tag is open")

    # ---------------------------------------------------------------- 5
    t.heading("5. File links into the Personal library: librariesAccessible=[P], no tag rules")
    set_access(user_id, [libs["P"]])
    for item in library_items(root, libs["P"]):
        set_tags(item, [])
    original = root.call("GET", f"/api/items/{unshared['id']}?expanded=1")[1]
    second = root.call("GET", f"/api/items/{by_title['Winding the Sun']['id']}?expanded=1")[1]
    rel = original["relPath"]
    t.say(f"-- 5.1 hard links: cp -al 'H/{rel}' 'P/Shared with me/{rel}'")
    inside("audiobookshelf", f"mkdir -p '{LINK_ROOT}/{Path(rel).parent}' && cp -al '{original['path']}' '{LINK_ROOT}/{rel}'")
    t.say("inode of the audio file, original and link: " + inside(
        "audiobookshelf", f"stat -c %i '{original['path']}'/*.m4b '{LINK_ROOT}/{rel}'/*.m4b").replace("\n", " "))
    t.say(f"-- 5.2 symbolic link: ln -s 'H/{second['relPath']}' 'P/Shared with me/{second['relPath']}'")
    inside("audiobookshelf", f"mkdir -p '{LINK_ROOT}/{Path(second['relPath']).parent}' && "
           f"ln -s '{second['path']}' '{LINK_ROOT}/{second['relPath']}'")
    third = root.call("GET", f"/api/items/{by_title['Escapement']['id']}?expanded=1")[1]
    t.say(f"-- 5.2b a real folder of symbolic links to the files: cp -as 'H/{third['relPath']}' 'P/Shared with me/...'")
    inside("audiobookshelf", f"cp -as '{third['path']}' '{LINK_ROOT}/{third['relPath']}'")
    wait_for_scan(libs["P"])
    wait_for_scan(libs["H"])
    wait_for_scan(libs["P"])
    in_p = {title(i): i for i in library_items(root, libs["P"])}
    for name, source in (("The Brass Sparrow", original), ("Winding the Sun", second), ("Escapement", third)):
        copy = in_p.get(name)
        now = root.call("GET", f"/api/items/{source['id']}?expanded=1")
        t.say(f"{name}: in P after scans: {bool(copy)}; "
              + (f"new item id: {copy['id'] != source['id']}; P path: {copy['path'].replace(P_ROOT, 'P')}; " if copy else "")
              + f"original in H: status {now[0]}, path unchanged {now[1]['path'] == source['path']}, "
                f"isMissing {now[1].get('isMissing')}")
    t.ask(root, "GET", f"/api/libraries/{libs['H']}/items?limit=200", show="/api/libraries/H/items",
          see=lambda b: f"{len(b['results'])} Books, missing: {[title(i) for i in b['results'] if i.get('isMissing')]}")
    linked_names = ("The Brass Sparrow", "Winding the Sun", "Escapement")
    t.ask(reader, "GET", f"/api/libraries/{libs['P']}/items?limit=200", show="/api/libraries/P/items",
          see=lambda b: f"{len(b['results'])} Books; linked Books listed: "
                        f"{sorted(set(title(i) for i in b['results']) & set(linked_names))}")
    for name in linked_names:
        if name in in_p:
            t.say(f"-- the linked copy of {name}")
            item_routes(reader, f"linked {name}", in_p[name])
    t.say("-- the original H Book is still closed to the Reader")
    t.ask(reader, "GET", f"/api/items/{unshared['id']}", show="/api/items/<original H Book>")

    if "The Brass Sparrow" in in_p:
        linked = in_p["The Brass Sparrow"]
        t.say("-- 5.3 progress is kept per item: the Reader's on the link, the Admin's on the original")
        reader.call("PATCH", f"/api/me/progress/{linked['id']}", {"duration": 180, "currentTime": 90, "progress": 0.5})
        t.ask(root, "GET", f"/api/me/progress/{unshared['id']}", show="/api/me/progress/<original H Book> (as admin)",
              see=lambda b: "the original has no progress from the link")
        t.ask(reader, "GET", f"/api/me/progress/{linked['id']}", show="/api/me/progress/<linked Book>",
              see=lambda b: f"progress {b.get('progress')}")
        t.say("-- 5.4 editing the linked item's details: does the original change? (metadata is per item)")
        root.call("PATCH", f"/api/items/{linked['id']}/media", {"metadata": {"subtitle": "edited on the link"}})
        t.ask(root, "GET", f"/api/items/{unshared['id']}", show="/api/items/<original H Book>",
              see=lambda b: f"subtitle {b['media']['metadata'].get('subtitle')!r}")
        t.say("-- 5.5 un-share: remove the links, rescan P")
        inside("audiobookshelf", f"rm -rf '{LINK_ROOT}'")
        wait_for_scan(libs["P"])
        t.ask(root, "GET", f"/api/items/{linked['id']}", show="/api/items/<linked Book> (as admin)",
              see=lambda b: f"isMissing {b.get('isMissing')}")
        t.ask(reader, "GET", f"/api/items/{linked['id']}", show="/api/items/<linked Book>",
              see=lambda b: f"isMissing {b.get('isMissing')}")
        t.ask(reader, "POST", f"/api/items/{linked['id']}/play", {
            "deviceInfo": {"clientName": "sharing-trial"}, "supportedMimeTypes": ["audio/mpeg"], "mediaPlayer": "trial",
            "forceDirectPlay": True}, show="/api/items/<linked Book>/play",
            see=lambda b: f"session opened, {len(b.get('audioTracks', []))} track(s)" if isinstance(b, dict) else "")
        t.ask(reader, "GET", "/api/me/items-in-progress", show="/api/me/items-in-progress",
              see=lambda b: str([title(i) for i in b["libraryItems"]]))
        t.ask(root, "GET", f"/api/items/{unshared['id']}", show="/api/items/<original H Book> (as admin)",
              see=lambda b: f"isMissing {b.get('isMissing')}, files on disk: "
              + inside("audiobookshelf", f"ls '{original['path']}' | wc -l").strip())
        t.say("-- share again with a fresh hard link and rescan: is it the same item, with the Reader's progress?")
        inside("audiobookshelf", f"mkdir -p '{LINK_ROOT}/{Path(rel).parent}' && cp -al '{original['path']}' '{LINK_ROOT}/{rel}'")
        wait_for_scan(libs["P"])
        relinked = {title(i): i for i in library_items(root, libs["P"])}.get("The Brass Sparrow")
        t.say(f"same item id as before: {bool(relinked) and relinked['id'] == linked['id']}")
        if relinked:
            t.ask(reader, "GET", f"/api/me/progress/{relinked['id']}", show="/api/me/progress/<relinked Book>",
                  see=lambda b: f"progress {b.get('progress')}")

        if relinked:
            t.say("-- 5.6 an Admin deletes the linked item and its files (DELETE ?hard=1)")
            t.ask(root, "DELETE", f"/api/items/{relinked['id']}?hard=1", show="/api/items/<relinked Book>?hard=1")
            wait_for_scan(libs["H"])
            t.ask(root, "GET", f"/api/items/{unshared['id']}", show="/api/items/<original H Book> (as admin)",
                  see=lambda b: f"isMissing {b.get('isMissing')}, files on disk: "
                  + inside("audiobookshelf", f"ls '{original['path']}' | wc -l").strip())

    t.heading("Clean up")
    cleanup(libs)
    t.say(f"removed {USER}, the tags, the links and the extra Book; "
          f"P has {len(library_items(root, libs['P']))} Books and H has {len(library_items(root, libs['H']))}")


def after_unshare(reader: Client, item: dict, session: dict, library: str, name: str) -> None:
    """What a Reader who was mid-Book meets once the Book is closed to them."""
    ident = item["id"]
    t.ask(reader, "GET", f"/api/items/{ident}", show="/api/items/<Book>")
    t.ask(reader, "POST", f"/api/items/{ident}/play", {"deviceInfo": {"clientName": "sharing-trial"},
          "supportedMimeTypes": ["audio/mpeg", "audio/mp4"], "mediaPlayer": "trial", "forceDirectPlay": True},
          show="/api/items/<Book>/play")
    t.ask(reader, "POST", f"/api/session/{session['id']}/sync", {"currentTime": 120, "timeListened": 30, "duration": 180},
          show="/api/session/<open session>/sync")
    t.ask(reader, "GET", session["audioTracks"][0]["contentUrl"], headers={"Range": "bytes=0-1023"},
          show="/api/items/<Book>/file/<ino> (the open session's track)")
    t.ask(Client(BASE, "nobody"), "GET", f"/public/session/{session['id']}/track/1", headers={"Range": "bytes=0-1023"},
          show="/public/session/<open session>/track/1")
    t.ask(reader, "GET", f"/api/me/progress/{ident}", show="/api/me/progress/<Book>",
          see=lambda b: f"progress {b.get('progress')} currentTime {b.get('currentTime')}")
    t.ask(reader, "GET", "/api/me", show="/api/me",
          see=lambda b: f"mediaProgress lists the Book: {any(p['libraryItemId'] == ident for p in b['mediaProgress'])}")
    t.ask(reader, "GET", "/api/me/items-in-progress", show="/api/me/items-in-progress",
          see=lambda b: str([title(i) for i in b["libraryItems"]]))
    t.ask(reader, "GET", f"/api/libraries/{library}/personalized", show=f"/api/libraries/{name}/personalized", see=see_shelves)
    t.ask(reader, "GET", "/api/me/listening-sessions", show="/api/me/listening-sessions",
          see=lambda b: str([s.get("displayTitle") for s in b.get("sessions", [])]))
    reader.call("POST", f"/api/session/{session['id']}/close", {})


if __name__ == "__main__":
    main()
