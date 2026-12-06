#!/usr/bin/env python3
"""Sharing trial for Grimmory 3.5.1. TEST ONLY; run against the e2e stack.

    python3 e2e/trial/grimmory_trial.py > e2e/out/trial-grimmory.txt

It makes a throwaway non-admin user, `trial-reader`, with an OPDS login, and
asks the Service's own API what that user can open under each candidate:

  1. library assignment only                 (their Personal library)
  2. a second library assigned               (a whole library Shared)
  3. content restriction, ALLOW_ONLY by tag  (chosen Books Shared)
  4. content restriction, EXCLUDE by tag
  5. public shelves and public magic shelves
  6. hard links and symbolic links of a Book folder into the Personal library

For the trial, "Reader One's ebooks" plays the Personal library (P) and
"Household ebooks" the other library (H). Everything the trial changes is put
back at the end.
"""

from __future__ import annotations

import json
import re
import sys
import time
from pathlib import Path

from common import Client, Transcript, container, credentials, docker, inside, throwaway_password, titles

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))
import content  # noqa: E402

BASE = "http://127.0.0.1:18060"
USER = "trial-reader"
OWN_TAG = "library:trial-reader"
SHARE_TAG = "shared:trial-reader"
HIDE_TAG = "hidden:trial-reader"
P_ROOT, H_ROOT = "/books/reader-one", "/books/Household"
LINK_ROOT = f"{P_ROOT}/Shared with me"
ARRIVAL = content.Book("reader-one", "Wren Calloway", "A Late Arrival", kind="epub", genres=["Fantasy"])

t = Transcript()
anon = Client(BASE, "nobody")
LIBS: dict[str, int] = {}


def login(username: str, password: str, who: str) -> Client:
    status, body, _, _ = anon.call("POST", "/api/v1/auth/login", {"username": username, "password": password})
    if status != 200:
        raise SystemExit(f"trial: {username} could not sign in ({status})")
    return Client(BASE, who, body["accessToken"])


admin = login("e2e-admin", credentials()["E2E_GRIMMORY_ADMIN_PASSWORD"], "admin")


def name(book: dict) -> str:
    return (book.get("metadata") or {}).get("title") or book.get("title") or "?"


def library_books(client: Client, library: int) -> list[dict]:
    status, body, _, _ = client.call("GET", f"/api/v1/libraries/{library}/book")
    return body if status == 200 and isinstance(body, list) else []


def rescan(library: int, want: int | None = None) -> None:
    admin.call("PUT", f"/api/v1/libraries/{library}/refresh")
    for _ in range(40):
        time.sleep(2)
        if want is None or len(library_books(admin, library)) == want:
            if want is not None:
                return
            break
    time.sleep(4)


def set_tags(books: list[dict], tags: list[str]) -> int:
    body = {"bookIds": [b["id"] for b in books], "tags": tags, "mergeTags": False, "clearTags": not tags}
    return admin.call("PUT", "/api/v1/books/bulk-edit-metadata", body)[0]


def set_libraries(user: dict, libraries: list[int]) -> None:
    status = admin.call("PUT", f"/api/v1/users/{user['id']}", {
        "name": user["name"], "email": user["email"], "permissions": user["permissions"],
        "assignedLibraries": libraries})[0]
    if status != 200:
        raise SystemExit(f"trial: could not change {USER}'s libraries ({status})")


def clear_restrictions(user_id: int) -> None:
    for rule in admin.call("GET", f"/api/v1/users/{user_id}/content-restrictions")[1] or []:
        admin.call("DELETE", f"/api/v1/users/{user_id}/content-restrictions/{rule['id']}")


def see_books(body) -> str:
    rows = body.get("content", body) if isinstance(body, dict) else body
    return titles(rows, name)


def see_feed(raw) -> str:
    entries = re.findall(r"<entry>.*?<title>(.*?)</title>", raw.decode(errors="replace"), re.S)
    return titles(entries)


def lists(reader: Client, opds: Client, word: str) -> None:
    """Every route that lists Books, Series, authors or filters."""
    t.ask(reader, "GET", "/api/v1/libraries", see=lambda b: str([lib["name"] for lib in b]))
    t.ask(reader, "GET", "/api/v1/books", see=see_books)
    t.ask(reader, "GET", "/api/v1/books/page?size=100", see=see_books)
    for key in ("P", "H"):
        t.ask(reader, "GET", f"/api/v1/libraries/{LIBS[key]}/book", show=f"/api/v1/libraries/{key}/book", see=see_books)
    t.ask(reader, "GET", "/api/v1/app/books?size=100", see=see_books)
    t.ask(reader, "GET", f"/api/v1/app/books/search?q={word}", see=see_books)
    t.ask(reader, "GET", "/api/v1/app/books/recently-added", see=see_books)
    t.ask(reader, "GET", "/api/v1/app/series", see=lambda b: str(sorted(
        f"{s.get('seriesName') or s.get('name')}:{s.get('bookCount')}" for s in b.get("content", b))))
    t.ask(reader, "GET", "/api/v1/app/authors", see=lambda b: str(sorted(a["name"] for a in b.get("content", b))))
    t.ask(reader, "GET", "/api/v1/app/filter-options", see=lambda b: "tags {} categories {} series {} authors {}".format(
        *[sorted(x.get("name") or x.get("value") or str(x) if isinstance(x, dict) else x for x in b.get(k, []))
          for k in ("tags", "categories", "series", "authors")]))
    t.ask(opds, "GET", "/api/v1/opds/catalog", see=see_feed)
    t.ask(opds, "GET", "/api/v1/opds/recent", see=see_feed)
    t.ask(opds, "GET", f"/api/v1/opds/search.opds?q={word}", see=see_feed)
    t.ask(opds, "GET", "/api/v1/opds/series", see=see_feed)
    t.ask(opds, "GET", "/api/v1/opds/authors", see=see_feed)
    t.ask(opds, "GET", "/api/v1/opds/libraries", see=see_feed)


def book_routes(reader: Client, opds: Client, label: str, book: dict) -> None:
    """Every route that opens one Book: details, text, files, cover, progress."""
    ident, show = book["id"], f"<{label}>"
    t.ask(reader, "GET", f"/api/v1/books/{ident}", show=f"/api/v1/books/{show}",
          see=lambda b: f"title {name(b)!r} tags {b['metadata'].get('tags')}")
    t.ask(reader, "GET", f"/api/v1/app/books/{ident}", show=f"/api/v1/app/books/{show}", see=lambda b: f"title {name(b)!r}")
    t.ask(reader, "GET", f"/api/v1/books/batch?ids={ident}", show=f"/api/v1/books/batch?ids={show}", see=see_books)
    t.ask(reader, "GET", f"/api/v1/books/{ident}/content", show=f"/api/v1/books/{show}/content")
    t.ask(reader, "GET", f"/api/v1/books/{ident}/download", show=f"/api/v1/books/{show}/download")
    t.ask(reader, "GET", f"/api/v1/books/{ident}/download-all", show=f"/api/v1/books/{show}/download-all")
    t.ask(reader, "GET", f"/api/v1/epub/{ident}/info", show=f"/api/v1/epub/{show}/info",
          see=lambda b: f"{len(json.dumps(b))} bytes of book structure")
    t.ask(reader, "GET", f"/api/v1/epub/{ident}/file/OEBPS/chapter-1.xhtml", show=f"/api/v1/epub/{show}/file/OEBPS/chapter-1.xhtml")
    t.ask(reader, "GET", f"/api/v1/media/book/{ident}/cover", show=f"/api/v1/media/book/{show}/cover")
    t.ask(anon, "GET", f"/api/v1/media/book/{ident}/cover", show=f"/api/v1/media/book/{show}/cover")
    t.ask(reader, "GET", f"/api/v1/books/{ident}/recommendations", show=f"/api/v1/books/{show}/recommendations",
          see=lambda b: titles([r.get("book", r) for r in b], name))
    t.ask(reader, "GET", f"/api/v1/annotations/book/{ident}", show=f"/api/v1/annotations/book/{show}",
          see=lambda b: f"{len(b)} annotations")
    t.ask(reader, "POST", "/api/v1/books/progress", {"bookId": ident, "epubProgress": {
        "cfi": "epubcfi(/6/4!/4/2/1:0)", "percentage": 5.0}}, show=f"/api/v1/books/progress bookId={show}")
    t.ask(reader, "GET", f"/api/v1/app/books/{ident}/progress", show=f"/api/v1/app/books/{show}/progress",
          see=lambda b: json.dumps(b)[:90])
    t.ask(opds, "GET", f"/api/v1/opds/{ident}/download", show=f"/api/v1/opds/{show}/download")
    t.ask(opds, "GET", f"/api/v1/opds/{ident}/cover", show=f"/api/v1/opds/{show}/cover")
    reader.call("POST", "/api/v1/books/reset-progress?type=BOOKLORE", [ident])


def mid_book(reader: Client, opds: Client, book: dict) -> None:
    """What a Reader who was part-way through a Book meets once it is closed to them."""
    ident = book["id"]
    t.ask(reader, "GET", f"/api/v1/books/{ident}", show="/api/v1/books/<Book>",
          see=lambda b: f"title {name(b)!r} progress {b.get('epubProgress')}")
    t.ask(reader, "GET", f"/api/v1/books/{ident}/content", show="/api/v1/books/<Book>/content")
    t.ask(reader, "GET", f"/api/v1/epub/{ident}/file/OEBPS/chapter-1.xhtml", show="/api/v1/epub/<Book>/file/OEBPS/chapter-1.xhtml")
    t.ask(reader, "GET", f"/api/v1/app/books/{ident}/progress", show="/api/v1/app/books/<Book>/progress",
          see=lambda b: json.dumps(b)[:90])
    t.ask(reader, "POST", "/api/v1/books/progress", {"bookId": ident, "epubProgress": {
        "cfi": "epubcfi(/6/6!/4/2/1:0)", "percentage": 60.0}}, show="/api/v1/books/progress bookId=<Book>")
    t.ask(reader, "GET", "/api/v1/app/books/continue-reading", see=see_books)
    t.ask(opds, "GET", f"/api/v1/opds/{ident}/download", show="/api/v1/opds/<Book>/download")


def cleanup(libs: dict) -> None:
    """Put the stack back as the seed left it. Safe when nothing is there."""
    for user in admin.call("GET", "/api/v1/users")[1]:
        if user["username"] == USER:
            clear_restrictions(user["id"])
            admin.call("DELETE", f"/api/v1/users/{user['id']}")
    for shelf in admin.call("GET", "/api/v1/shelves")[1] or []:
        if shelf["name"].startswith("trial "):
            admin.call("DELETE", f"/api/v1/shelves/{shelf['id']}")
    for shelf in admin.call("GET", "/api/magic-shelves")[1] or []:
        if shelf["name"].startswith("trial "):
            admin.call("DELETE", f"/api/magic-shelves/{shelf['id']}")
    admin.call("PUT", "/api/v1/settings", [{"name": "OPDS_SERVER_ENABLED", "value": False}])
    inside("grimmory", f"rm -rf '{LINK_ROOT}' '{P_ROOT}/{ARRIVAL.author}'")
    for key, want in (("P", 6), ("H", 6)):
        rescan(libs[key], want)
        extra = [b for b in library_books(admin, libs[key]) if name(b) == ARRIVAL.title or "Shared with me" in
                 (b.get("primaryFile") or {}).get("filePath", "")]
        if extra:
            admin.call("DELETE", "/api/v1/books?ids=" + ",".join(str(b["id"]) for b in extra))
        tagged = [b for b in library_books(admin, libs[key]) if b["metadata"].get("tags")]
        if tagged:
            set_tags(tagged, [])


def main() -> None:
    libraries = {lib["name"]: lib["id"] for lib in admin.call("GET", "/api/v1/libraries")[1]}
    libs = {"P": libraries["Reader One's ebooks"], "H": libraries["Household ebooks"]}
    LIBS.update(libs)
    cleanup(libs)
    # OPDS is off in a fresh Grimmory; the deployment keeps it on.
    admin.call("PUT", "/api/v1/settings", [{"name": "OPDS_SERVER_ENABLED", "value": True}])
    by_title = {name(b): b for key in libs for b in library_books(admin, libs[key])}
    own = by_title["Murmuration"]
    shared_a, shared_b, unshared = by_title["Ember Ledger"], by_title["Glass Tide"], by_title["The Brass Sparrow"]

    password, opds_password = throwaway_password(), throwaway_password()
    status = admin.call("POST", "/api/v1/auth/register", {
        "username": USER, "password": password, "name": "Trial Reader", "email": f"{USER}@example.org",
        "permissionDownload": True, "permissionAccessOpds": True, "selectedLibraries": [libs["P"]]})[0]
    user = next(u for u in admin.call("GET", "/api/v1/users")[1] if u["username"] == USER)
    reader = login(USER, password, USER)
    status = reader.call("POST", "/api/v2/opds-users", {"username": "trial-opds", "password": opds_password})[0]
    opds = Client(BASE, "trial-opds", basic=("trial-opds", opds_password))
    version = anon.call("GET", "/api/v1/healthcheck")[1]["data"]["version"]
    print("# Grimmory sharing trial")
    print(f"Server {version}. P = Reader One's ebooks ({len(library_books(admin, libs['P']))} Books), "
          f"H = Household ebooks ({len(library_books(admin, libs['H']))} Books). `{USER}` is a non-admin user with "
          f"download and OPDS permission; `trial-opds` is that user's OPDS login (OPDS user created: {status}).")

    # ---------------------------------------------------------------- 1
    t.heading("1. Library assignment only: assignedLibraries=[P]  (requirement a)")
    lists(reader, opds, "tide")
    t.say("-- a Book in P")
    book_routes(reader, opds, "P Book", own)
    t.say("-- library H and a Book in it")
    t.ask(reader, "GET", f"/api/v1/libraries/{libs['H']}", show="/api/v1/libraries/H")
    t.ask(reader, "GET", f"/api/v1/libraries/{libs['H']}/book", show="/api/v1/libraries/H/book", see=see_books)
    book_routes(reader, opds, "H Book", unshared)

    # ---------------------------------------------------------------- 2
    t.heading("2. A whole library Shared: assignedLibraries=[P, H]  (requirement c)")
    set_libraries(user, [libs["P"], libs["H"]])
    t.ask(reader, "GET", "/api/v1/libraries", see=lambda b: str([lib["name"] for lib in b]))
    t.ask(reader, "GET", "/api/v1/books", see=see_books)
    t.ask(opds, "GET", "/api/v1/opds/catalog", see=see_feed)
    book_routes(reader, opds, "H Book", unshared)
    t.say("-- the Reader gets half-way through an H Book, then the Admin takes library H away again")
    t.ask(reader, "POST", "/api/v1/books/progress", {"bookId": unshared["id"], "epubProgress": {
        "cfi": "epubcfi(/6/4!/4/2/1:0)", "percentage": 50.0}}, show="/api/v1/books/progress bookId=<Book>")
    set_libraries(user, [libs["P"]])
    mid_book(reader, opds, unshared)
    t.say("-- library H is Shared again")
    set_libraries(user, [libs["P"], libs["H"]])
    t.ask(reader, "GET", f"/api/v1/books/{unshared['id']}", show="/api/v1/books/<Book>",
          see=lambda b: f"progress {b.get('epubProgress')}")
    reader.call("POST", "/api/v1/books/reset-progress?type=BOOKLORE", [unshared["id"]])

    # ---------------------------------------------------------------- 3
    t.heading("3. Content restriction ALLOW_ONLY by TAG  (requirement b)")
    t.say(f"-- 3.1 the Reader has [P, H]; one rule ALLOW_ONLY TAG {SHARE_TAG!r}; two H Books carry the tag; no P Book has a tag")
    t.ask(admin, "PUT", "/api/v1/books/bulk-edit-metadata", {"bookIds": [shared_a["id"], shared_b["id"]],
          "tags": [SHARE_TAG], "mergeTags": True}, show=f"/api/v1/books/bulk-edit-metadata tags=[{SHARE_TAG}] (2 H Books)")
    t.ask(admin, "POST", f"/api/v1/users/{user['id']}/content-restrictions",
          {"restrictionType": "TAG", "mode": "ALLOW_ONLY", "value": SHARE_TAG},
          show="/api/v1/users/<id>/content-restrictions", see=lambda b: json.dumps(b)[:120])
    lists(reader, opds, "tide")
    t.say("-- an untagged Book in the Reader's own library P")
    book_routes(reader, opds, "untagged P Book", own)
    t.say("-- an H Book that is not Shared")
    book_routes(reader, opds, "unshared H Book", unshared)

    t.say(f"-- 3.2 every P Book now carries {OWN_TAG!r}; a second rule ALLOW_ONLY TAG {OWN_TAG!r}")
    t.ask(admin, "PUT", "/api/v1/books/bulk-edit-metadata", {"bookIds": [b["id"] for b in library_books(admin, libs["P"])],
          "tags": [OWN_TAG], "mergeTags": True}, show=f"/api/v1/books/bulk-edit-metadata tags=[{OWN_TAG}] (6 P Books)")
    t.ask(admin, "POST", f"/api/v1/users/{user['id']}/content-restrictions",
          {"restrictionType": "TAG", "mode": "ALLOW_ONLY", "value": OWN_TAG}, show="/api/v1/users/<id>/content-restrictions")
    t.ask(admin, "GET", f"/api/v1/users/{user['id']}/content-restrictions", show="/api/v1/users/<id>/content-restrictions",
          see=lambda b: str([(r["restrictionType"], r["mode"], r["value"]) for r in b]))
    lists(reader, opds, "tide")
    t.say("-- a Shared H Book")
    book_routes(reader, opds, "Shared H Book", shared_a)
    t.say("-- an H Book that is not Shared")
    book_routes(reader, opds, "unshared H Book", unshared)

    t.say("-- 3.3 where the tag lives, and whether a rescan keeps it")
    path = shared_a["primaryFile"]["filePath"]
    t.say("files in the Book folder: " + inside("grimmory", f"ls -A \"$(dirname '{path}')\"").replace("\n", ", ").rstrip(", "))
    t.say("the tag inside the EPUB's metadata: " + inside(
        "grimmory", f"unzip -p '{path}' OEBPS/content.opf | grep -c 'shared:trial-reader' || true").strip() + " match(es)")
    rescan(libs["H"], 6)
    t.ask(admin, "GET", f"/api/v1/books/{shared_a['id']}", show="/api/v1/books/<Shared H Book> after a library rescan",
          see=lambda b: f"tags {b['metadata'].get('tags')}")

    t.say("-- 3.4 a new Book arrives in P with no tag")
    source = content.build_one(ARRIVAL, Path(__file__).resolve().parent.parent / ".generated" / "trial-media" / "ebook")
    box = container("grimmory")
    docker("exec", "-u", "0", box, "mkdir", "-p", f"{P_ROOT}/{ARRIVAL.folder}")
    docker("cp", f"{source}/.", f"{box}:{P_ROOT}/{ARRIVAL.folder}")
    docker("exec", "-u", "0", box, "chown", "-R", "1000:1000", f"{P_ROOT}/{ARRIVAL.author}")
    rescan(libs["P"], 7)
    arrival = next((b for b in library_books(admin, libs["P"]) if name(b) == ARRIVAL.title), None)
    if arrival:
        t.ask(admin, "GET", f"/api/v1/books/{arrival['id']}", show="/api/v1/books/<new P Book>",
              see=lambda b: f"tags {b['metadata'].get('tags')}")
        t.ask(reader, "GET", f"/api/v1/books/{arrival['id']}", show="/api/v1/books/<new P Book>")
        t.ask(reader, "GET", f"/api/v1/books/{arrival['id']}/download", show="/api/v1/books/<new P Book>/download")
        t.ask(reader, "GET", f"/api/v1/libraries/{libs['P']}/book", show="/api/v1/libraries/P/book", see=see_books)
        set_tags([arrival], [OWN_TAG])
        t.ask(reader, "GET", f"/api/v1/books/{arrival['id']}", show="/api/v1/books/<new P Book> once tagged",
              see=lambda b: f"tags {b['metadata'].get('tags')}")
    else:
        t.say("the new Book was not scanned in; skipped")

    t.say("-- 3.5 un-share one Book while the Reader is half-way through it")
    t.ask(reader, "POST", "/api/v1/books/progress", {"bookId": shared_a["id"], "epubProgress": {
        "cfi": "epubcfi(/6/4!/4/2/1:0)", "percentage": 50.0}}, show="/api/v1/books/progress bookId=<Book>")
    t.ask(admin, "PUT", "/api/v1/books/bulk-edit-metadata", {"bookIds": [shared_a["id"]], "clearTags": True},
          show="/api/v1/books/bulk-edit-metadata clearTags (the Shared H Book)")
    mid_book(reader, opds, shared_a)
    t.say("-- the Book is Shared again")
    set_tags([shared_a], [SHARE_TAG])
    t.ask(reader, "GET", f"/api/v1/books/{shared_a['id']}", show="/api/v1/books/<Book>",
          see=lambda b: f"progress {b.get('epubProgress')}")
    reader.call("POST", "/api/v1/books/reset-progress?type=BOOKLORE", [shared_a["id"]])

    # ---------------------------------------------------------------- 4
    t.heading("4. Content restriction EXCLUDE by TAG")
    clear_restrictions(user["id"])
    hidden = [b for b in library_books(admin, libs["H"]) if b["id"] not in (shared_a["id"], shared_b["id"])]
    set_tags(hidden, [HIDE_TAG])
    t.say(f"-- the Reader has [P, H]; one rule EXCLUDE TAG {HIDE_TAG!r}; every H Book except the two Shared ones carries it")
    t.ask(admin, "POST", f"/api/v1/users/{user['id']}/content-restrictions",
          {"restrictionType": "TAG", "mode": "EXCLUDE", "value": HIDE_TAG}, show="/api/v1/users/<id>/content-restrictions")
    lists(reader, opds, "sparrow")
    t.say("-- an H Book carrying the excluded tag")
    book_routes(reader, opds, "excluded H Book", unshared)
    clear_restrictions(user["id"])
    set_tags(hidden, [])

    # ---------------------------------------------------------------- 5
    t.heading("5. Public shelves and public magic shelves: assignedLibraries=[P], no restrictions")
    set_libraries(user, [libs["P"]])
    status, shelf, _, _ = admin.call("POST", "/api/v1/shelves", {"name": "trial shared shelf", "icon": "book",
                                                                 "iconType": "LUCIDE", "publicShelf": True})
    t.say(f"admin makes a public shelf ({status}) and puts two H Books on it")
    t.ask(admin, "POST", "/api/v1/books/shelves", {"bookIds": [shared_a["id"], shared_b["id"]],
          "shelvesToAssign": [shelf["id"]], "shelvesToUnassign": []}, show="/api/v1/books/shelves (2 H Books)",
          see=lambda b: f"{len(b)} Books updated")
    t.ask(reader, "GET", "/api/v1/shelves", see=lambda b: str([(s["name"], s.get("publicShelf"), s.get("bookCount")) for s in b]))
    t.ask(reader, "GET", f"/api/v1/shelves/{shelf['id']}/books", show="/api/v1/shelves/<public shelf>/books", see=see_books)
    t.ask(reader, "GET", "/api/v1/app/shelves", see=lambda b: str([(s["name"], s.get("bookCount")) for s in b]))
    t.ask(opds, "GET", "/api/v1/opds/shelves", see=see_feed)
    t.ask(opds, "GET", f"/api/v1/opds/catalog?shelfId={shelf['id']}", show="/api/v1/opds/catalog?shelfId=<public shelf>", see=see_feed)
    t.say("-- an H Book on the public shelf")
    book_routes(reader, opds, "H Book on the shelf", shared_a)
    for rules in ('{"type":"group","join":"and","rules":[{"type":"rule","field":"title","operator":"contains","value":"Ember"}]}',):
        status, magic, _ = t.ask(admin, "POST", "/api/magic-shelves", {"name": "trial magic shelf", "icon": "book",
                                 "iconType": "LUCIDE", "filterJson": rules, "isPublic": True},
                                 show="/api/magic-shelves (public, title contains Ember)", see=lambda b: f"id {b.get('id')}")
        if status < 300 and magic:
            t.ask(admin, "GET", f"/api/v1/app/shelves/magic/{magic['id']}/books", show="/api/v1/app/shelves/magic/<id>/books",
                  see=see_books)
            t.ask(reader, "GET", "/api/v1/app/shelves/magic", see=lambda b: str([s["name"] for s in b]))
            t.ask(reader, "GET", f"/api/v1/app/shelves/magic/{magic['id']}/books", show="/api/v1/app/shelves/magic/<id>/books",
                  see=see_books)

    # ---------------------------------------------------------------- 6
    t.heading("6. File links into the Personal library: assignedLibraries=[P], no restrictions")
    second = by_title["Winding the Sun"]
    source_dir = str(Path(unshared["primaryFile"]["filePath"]).parent)
    rel = unshared["primaryFile"]["fileSubPath"]
    t.say(f"-- 6.1 hard links: cp -al 'H/{rel}' 'P/Shared with me/{rel}'")
    inside("grimmory", f"mkdir -p '{LINK_ROOT}/{Path(rel).parent}' && cp -al '{source_dir}' '{LINK_ROOT}/{rel}'")
    rel2 = second["primaryFile"]["fileSubPath"]
    t.say(f"-- 6.2 symbolic link to the folder: ln -s 'H/{rel2}' 'P/Shared with me/{rel2}'")
    inside("grimmory", f"mkdir -p '{LINK_ROOT}/{Path(rel2).parent}' && "
           f"ln -s '{Path(second['primaryFile']['filePath']).parent}' '{LINK_ROOT}/{rel2}'")
    inside("grimmory", f"chown -R 1000:1000 '{LINK_ROOT}'")
    rescan(libs["P"])
    rescan(libs["H"])
    rescan(libs["P"])
    in_p = {name(b): b for b in library_books(admin, libs["P"])}
    for title_, source in (("The Brass Sparrow", unshared), ("Winding the Sun", second)):
        copy = in_p.get(title_)
        now = admin.call("GET", f"/api/v1/books/{source['id']}")
        t.say(f"{title_}: in P after rescans: {bool(copy)}; "
              + (f"new book id: {copy['id'] != source['id']}; P path: "
                 f"{copy['primaryFile']['filePath'].replace(P_ROOT, 'P')}; " if copy else "")
              + f"original in H: status {now[0]}, library {'H' if now[1].get('libraryId') == libs['H'] else now[1].get('libraryId')}, "
                f"path unchanged {now[1]['primaryFile']['filePath'] == source['primaryFile']['filePath']}")
    t.ask(admin, "GET", f"/api/v1/libraries/{libs['H']}/book", show="/api/v1/libraries/H/book", see=see_books)
    t.ask(reader, "GET", f"/api/v1/libraries/{libs['P']}/book", show="/api/v1/libraries/P/book", see=see_books)
    for title_ in ("The Brass Sparrow", "Winding the Sun"):
        if title_ in in_p:
            t.say(f"-- the linked copy of {title_}")
            book_routes(reader, opds, f"linked {title_}", in_p[title_])
    t.ask(reader, "GET", f"/api/v1/books/{unshared['id']}", show="/api/v1/books/<original H Book>")
    linked = in_p.get("The Brass Sparrow")
    if linked:
        t.say("-- 6.3 the Reader's progress sits on the linked Book; then the link is removed and P rescanned")
        reader.call("POST", "/api/v1/books/progress", {"bookId": linked["id"], "epubProgress": {
            "cfi": "epubcfi(/6/4!/4/2/1:0)", "percentage": 50.0}})
        inside("grimmory", f"rm -rf '{LINK_ROOT}'")
        rescan(libs["P"])
        t.ask(reader, "GET", f"/api/v1/books/{linked['id']}", show="/api/v1/books/<linked Book>",
              see=lambda b: f"title {name(b)!r} progress {b.get('epubProgress')} deleted {b.get('deleted')}")
        t.ask(reader, "GET", f"/api/v1/books/{linked['id']}/content", show="/api/v1/books/<linked Book>/content")
        t.ask(admin, "GET", f"/api/v1/books/{unshared['id']}/content", show="/api/v1/books/<original H Book>/content (as admin)")
        t.say("-- share again with a fresh hard link and rescan: is it the same Book, with the Reader's progress?")
        inside("grimmory", f"mkdir -p '{LINK_ROOT}/{Path(rel).parent}' && cp -al '{source_dir}' '{LINK_ROOT}/{rel}' && "
               f"chown -R 1000:1000 '{LINK_ROOT}'")
        rescan(libs["P"])
        again = {name(b): b for b in library_books(admin, libs["P"])}.get("The Brass Sparrow")
        t.say(f"in P again: {bool(again)}; same book id as before: {bool(again) and again['id'] == linked['id']}")
        if again:
            t.ask(reader, "GET", f"/api/v1/books/{again['id']}", show="/api/v1/books/<relinked Book>",
                  see=lambda b: f"progress {b.get('epubProgress')}")

    t.heading("Clean up")
    cleanup(libs)
    t.say(f"removed {USER}, the rules, tags, shelves, links and the extra Book; "
          f"P has {len(library_books(admin, libs['P']))} Books and H has {len(library_books(admin, libs['H']))}")


if __name__ == "__main__":
    main()
