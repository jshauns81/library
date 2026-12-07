#!/usr/bin/env python3
"""Second sharing trial for Grimmory 3.5.1. TEST ONLY; run against the e2e stack.

    python3 e2e/trial/grimmory_share_trial.py > e2e/out/trial-grimmory-share.txt

The first trial (grimmory_trial.py) found no way to share one Book. This one
tries three workarounds and asks the Service's own API what a throwaway
non-admin user, `trial-reader`, can open under each:

  1. the hub as the gate: the Reader keeps their Personal library only and
     the household account fetches the file
  2. a Share library: a second library whose folder is one Book's folder, or
     one Series' folder, inside the household library, opened by library
     assignment
  3. hard links of a Book folder into the Personal library, once more, for
     what the first trial left open

It then looks at routes the first trial did not call: KOReader sync, a
Reader's own shelf and public magic shelves. Kobo sync and the Komga API are
left out: see sharing-trial.md.

"Reader One's ebooks" plays the Personal library (P) and "Household ebooks"
the household library (H). Everything the trial changes is put back at the end.
"""

from __future__ import annotations

import hashlib
import json
import sys
import time
from pathlib import Path

from common import Client, container, credentials, docker, inside, throwaway_password
from grimmory_trial import (BASE, H_ROOT, LIBS, LINK_ROOT, admin, anon, book_routes, library_books, lists, login, name,
                            rescan, see_books, set_libraries, t)

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))
import content  # noqa: E402

READERS = ("trial-reader", "trial-reader-b")
SHARE = "trial share: "
ARRIVAL = content.Book("household", "Bram Ostrander", "A Late Escapement", "Clockwork Almanac", 3, "epub")
ARRIVAL_DIR = f"{H_ROOT}/{ARRIVAL.folder}"
POINTER = "/body/DocFragment[2]/body/p[3]/text().0"
WRITE_FILES = {"saveToOriginalFile": {"epub": {"enabled": True, "maxFileSizeInMb": 250}}}
KEEP_FILES = {"saveToOriginalFile": {"epub": {"enabled": False, "maxFileSizeInMb": 250}}}


def partial_md5(data: bytes) -> str:
    """The hash KOReader names a document by: 1024 bytes at each of twelve offsets."""
    digest = hashlib.md5()
    for step in range(-1, 11):
        offset = 0 if step < 0 else 1024 << (2 * step)
        if offset >= len(data):
            break
        digest.update(data[offset:offset + 1024])
    return digest.hexdigest()


def register(username: str, libraries: list[int], **permissions) -> tuple[dict, Client]:
    password = throwaway_password()
    admin.call("POST", "/api/v1/auth/register", {
        "username": username, "password": password, "name": username, "email": f"{username}@example.org",
        "permissionDownload": True, "permissionAccessOpds": True, "selectedLibraries": libraries, **permissions})
    user = next(u for u in admin.call("GET", "/api/v1/users")[1] if u["username"] == username)
    return user, login(username, password, username)


def koreader(client: Client, username: str) -> tuple[Client, dict]:
    """Give a Grimmory user a KOReader sync login, as an e-reader would use it."""
    password = throwaway_password()
    client.call("PUT", "/api/v1/koreader-users/me", {"username": username, "password": password})
    client.call("PATCH", "/api/v1/koreader-users/me/sync?enabled=true")
    client.call("PATCH", "/api/v1/koreader-users/me/sync-progress-with-grimmory?enabled=true")
    return Client(BASE, username), {"x-auth-user": username, "x-auth-key": hashlib.md5(password.encode()).hexdigest()}


def share_library(label: str, folder: str, want: int) -> dict:
    """A library whose one folder sits inside the household library."""
    status, library, _ = t.ask(admin, "POST", "/api/v1/libraries", {
        "name": SHARE + label, "icon": "book", "iconType": "LUCIDE", "paths": [{"path": folder}], "watch": False},
        show=f"/api/v1/libraries {{name: {SHARE + label!r}, paths: ['H/{folder[len(H_ROOT) + 1:]}']}}",
        see=lambda b: f"library <{label}> made")
    if status != 200:
        raise SystemExit(f"trial: Grimmory refused the Share library ({status})")
    for _ in range(40):
        if len(library_books(admin, library["id"])) >= want:
            break
        time.sleep(2)
    return library


def files_on_disk(service: str = "grimmory") -> str:
    out = inside(service, "find /books -type f -name '*.epub' | wc -l; du -sk /books | cut -f1").split()
    return f"{out[0]} EPUB files, {out[1]} KiB"


def sha(path: str) -> str:
    return inside("grimmory", f"sha256sum '{path}' | cut -c1-12").strip()


def position(answer: dict) -> str:
    """The web reader's position is a percentage; KOReader's is a fraction."""
    return "web reader {}%, KOReader {}".format((answer.get("epubProgress") or {}).get("percentage"),
                                               (answer.get("koreaderProgress") or {}).get("percentage"))


def save(reader: Client, book: dict, percent: float, show: str) -> None:
    t.ask(reader, "POST", "/api/v1/books/progress", {"bookId": book["id"], "epubProgress": {
        "cfi": "epubcfi(/6/4!/4/2/1:0)", "percentage": percent}}, show=f"/api/v1/books/progress {percent:g}% bookId=<{show}>")


def read_back(reader: Client, book: dict, show: str) -> None:
    t.ask(reader, "GET", f"/api/v1/app/books/{book['id']}/progress", show=f"/api/v1/app/books/<{show}>/progress", see=position)


def setting(key: str, value) -> int:
    return admin.call("PUT", "/api/v1/settings", [{"name": key, "value": value}])[0]


def cleanup(libs: dict) -> None:
    """Put the stack back as the seed left it. Safe when nothing is there."""
    for user in admin.call("GET", "/api/v1/users")[1]:
        if user["username"] in READERS:
            admin.call("DELETE", f"/api/v1/users/{user['id']}")
    for library in admin.call("GET", "/api/v1/libraries")[1]:
        if library["name"].startswith(SHARE):
            admin.call("DELETE", f"/api/v1/libraries/{library['id']}")
    for shelf in admin.call("GET", "/api/magic-shelves")[1] or []:
        if shelf["name"].startswith("trial "):
            admin.call("DELETE", f"/api/magic-shelves/{shelf['id']}")
    setting("OPDS_SERVER_ENABLED", False)
    setting("METADATA_PERSISTENCE_SETTINGS", KEEP_FILES)
    inside("grimmory", f"rm -rf '{LINK_ROOT}' '{ARRIVAL_DIR}'")
    for key in ("P", "H"):
        rescan(libs[key], 6)
        extra = [b for b in library_books(admin, libs[key]) if name(b).startswith(ARRIVAL.title) or "Shared with me" in
                 (b.get("primaryFile") or {}).get("filePath", "")]
        if extra:
            admin.call("DELETE", "/api/v1/books?ids=" + ",".join(str(b["id"]) for b in extra))
        admin.call("POST", "/api/v1/books/reset-progress?type=BOOKLORE", [b["id"] for b in library_books(admin, libs[key])])
        admin.call("PUT", "/api/v1/books/bulk-edit-metadata", {
            "bookIds": [b["id"] for b in library_books(admin, libs[key]) if b["metadata"].get("tags")], "clearTags": True})


def main() -> None:
    libraries = {lib["name"]: lib["id"] for lib in admin.call("GET", "/api/v1/libraries")[1]}
    libs = {"P": libraries["Reader One's ebooks"], "H": libraries["Household ebooks"]}
    LIBS.update(libs)
    cleanup(libs)
    setting("OPDS_SERVER_ENABLED", True)
    by_title = {name(b): b for key in libs for b in library_books(admin, libs[key])}
    own, target, other = by_title["Murmuration"], by_title["Ember Ledger"], by_title["The Brass Sparrow"]
    target_file = target["primaryFile"]["filePath"]
    target_hash = partial_md5(admin.call("GET", f"/api/v1/books/{target['id']}/download")[2])
    hub = login("hub-reader", credentials()["E2E_GRIMMORY_HUB_PASSWORD"], "hub-reader")

    user, reader = register("trial-reader", [libs["P"]], permissionSyncKoreader=True)
    opds_password = throwaway_password()
    reader.call("POST", "/api/v2/opds-users", {"username": "trial-opds", "password": opds_password})
    opds = Client(BASE, "trial-opds", basic=("trial-opds", opds_password))
    ereader, ereader_auth = koreader(reader, "trial-koreader")
    version = anon.call("GET", "/api/v1/healthcheck")[1]["data"]["version"]
    print("# Grimmory sharing trial, part two")
    print(f"Server {version}. P = Reader One's ebooks ({len(library_books(admin, libs['P']))} Books), "
          f"H = Household ebooks ({len(library_books(admin, libs['H']))} Books). `trial-reader` is a non-admin user with "
          "download, OPDS and KOReader sync permission and no Kobo sync permission. `trial-opds` and `trial-koreader` are "
          "that user's OPDS and KOReader sync logins. `hub-reader` is the hub's Service account, assigned P and H.")
    t.say("who mounts the library folder: " + "; ".join(
        f"{service} " + (docker("inspect", "--format", "{{range .Mounts}}{{if eq .Destination \"/books\"}}"
                                "/books {{if .RW}}read-write{{else}}read-only{{end}}{{end}}{{end}}",
                                container(service)).strip() or "no mount")
        for service in ("grimmory", "bookbridge", "hub")))
    start = files_on_disk()
    t.say(f"the library folder before the trial: {start}")

    # ---------------------------------------------------------------- 1
    t.heading("1. The hub as the gate: assignedLibraries=[P]; the household account fetches the file")
    t.say("-- the household account opens an H Book")
    for path in ("content", "download"):
        t.ask(hub, "GET", f"/api/v1/books/{target['id']}/{path}", show=f"/api/v1/books/<H Book>/{path}")
    t.ask(hub, "GET", f"/api/v1/epub/{target['id']}/file/OEBPS/chapter-1.xhtml", show="/api/v1/epub/<H Book>/file/OEBPS/chapter-1.xhtml")
    t.ask(hub, "GET", f"/api/v1/media/book/{target['id']}/cover", show="/api/v1/media/book/<H Book>/cover")
    t.say("-- the Reader asks Grimmory for the same Book")
    book_routes(reader, opds, "H Book", target)
    t.say("-- where the Reader's position can live")
    save(reader, target, 40.0, "H Book")
    read_back(reader, target, "H Book")
    t.ask(reader, "GET", "/api/v1/app/books/continue-reading", see=see_books)
    read_back(hub, target, "H Book")
    t.ask(ereader, "PUT", "/api/koreader/syncs/progress", {"document": target_hash, "percentage": 0.42, "progress": POINTER,
          "device": "trial", "device_id": "trial"}, headers=ereader_auth, show="/api/koreader/syncs/progress 42% document=<H Book hash>")
    t.ask(ereader, "GET", f"/api/koreader/syncs/progress/{target_hash}", headers=ereader_auth,
          show="/api/koreader/syncs/progress/<H Book hash>", see=lambda b: f"percentage {b.get('percentage')}")
    t.ask(reader, "GET", "/api/v1/app/books/continue-reading", see=see_books)
    t.say("-- what BookBridge is given when it signs in to Grimmory as the Reader")
    t.ask(reader, "GET", "/api/v1/books/page?size=100", see=see_books)
    t.ask(reader, "GET", f"/api/v1/books/{target['id']}/download", show="/api/v1/books/<H Book>/download")

    # ---------------------------------------------------------------- 2
    t.heading("2. A Share library: a library whose folder is a Book's or a Series' folder inside H")
    t.say("-- 2.1 the Admin makes two Share libraries; nobody is assigned yet")
    book_dir = str(Path(target_file).parent)
    series_dir = str(Path(other["primaryFile"]["filePath"]).parent.parent)
    one = share_library("Ember Ledger", book_dir, 1)
    series = share_library("Clockwork Almanac", series_dir, 2)
    copy = library_books(admin, one["id"])[0]
    series_copies = {name(b): b for b in library_books(admin, series["id"])}
    t.ask(admin, "GET", f"/api/v1/libraries/{one['id']}/book", show="/api/v1/libraries/<share: Ember Ledger>/book", see=see_books)
    t.ask(admin, "GET", f"/api/v1/libraries/{series['id']}/book", show="/api/v1/libraries/<share: Clockwork Almanac>/book", see=see_books)
    t.ask(admin, "GET", f"/api/v1/libraries/{libs['H']}/book", show="/api/v1/libraries/H/book", see=see_books)
    t.say(f"the Shared Book is a new Book record: {copy['id'] != target['id']}; "
          f"same file path as the H Book: {copy['primaryFile']['filePath'] == target_file}")
    t.say(f"the library folder after both libraries were scanned: {files_on_disk()} (before: {start})")
    t.ask(reader, "GET", f"/api/v1/books/{copy['id']}", show="/api/v1/books/<Shared Book> before it is Shared")

    t.say("-- 2.2 Share one Book: assignedLibraries=[P, share: Ember Ledger]")
    set_libraries(user, [libs["P"], one["id"]])
    lists(reader, opds, "ember")
    t.say("-- the Shared Book")
    book_routes(reader, opds, "Shared Book", copy)
    t.say("-- the same file through its record in H")
    book_routes(reader, opds, "H record of the same Book", target)
    t.say("-- an H Book that is not Shared, and a Book in the Share library the Reader is not assigned")
    book_routes(reader, opds, "unshared H Book", other)
    for path in ("", "/content", "/download"):
        t.ask(reader, "GET", f"/api/v1/books/{series_copies['The Brass Sparrow']['id']}{path}",
              show=f"/api/v1/books/<Book in the other Share library>{path}")

    t.say("-- 2.3 Share a Series: assignedLibraries=[P, share: Ember Ledger, share: Clockwork Almanac]")
    set_libraries(user, [libs["P"], one["id"], series["id"]])
    t.ask(reader, "GET", "/api/v1/books", see=see_books)
    t.ask(reader, "GET", f"/api/v1/books/{series_copies['Winding the Sun']['id']}/content", show="/api/v1/books/<Shared Series Book>/content")
    t.say("-- a new Book of that Series arrives in H; both libraries are rescanned")
    source = content.build_one(ARRIVAL, Path(__file__).resolve().parent.parent / ".generated" / "trial-media" / "ebook")
    box = container("grimmory")
    docker("exec", "-u", "0", box, "mkdir", "-p", ARRIVAL_DIR)
    docker("cp", f"{source}/.", f"{box}:{ARRIVAL_DIR}")
    docker("exec", "-u", "0", box, "chown", "-R", "1000:1000", ARRIVAL_DIR)
    t.ask(reader, "GET", "/api/v1/books", see=lambda b: f"{len(b)} Books before any rescan; the new Book listed: "
          f"{ARRIVAL.title in [name(x) for x in b]}")
    rescan(libs["H"], 7)
    rescan(series["id"], 3)
    arrival = next(b for b in library_books(admin, libs["H"]) if name(b) == ARRIVAL.title)
    arrival_copy = next(b for b in library_books(admin, series["id"]) if name(b) == ARRIVAL.title)
    arrival_file = arrival["primaryFile"]["filePath"]
    t.ask(reader, "GET", "/api/v1/books", see=see_books)
    t.ask(reader, "GET", f"/api/v1/books/{arrival_copy['id']}/content", show="/api/v1/books/<new Shared Series Book>/content")
    t.ask(reader, "GET", f"/api/v1/books/{arrival['id']}/content", show="/api/v1/books/<H record of the new Book>/content")

    t.say("-- 2.4 each Reader keeps their own position; a second Reader is assigned [P, H, share: Ember Ledger]")
    user_b, reader_b = register("trial-reader-b", [libs["P"], libs["H"], one["id"]], permissionSyncKoreader=True)
    save(reader, copy, 50.0, "Shared Book")
    save(reader_b, copy, 20.0, "Shared Book")
    save(reader_b, target, 80.0, "H record of the same Book")
    read_back(reader, copy, "Shared Book")
    read_back(reader_b, copy, "Shared Book")
    read_back(reader_b, target, "H record of the same Book")
    read_back(hub, target, "H record of the same Book")
    t.ask(reader, "GET", "/api/v1/app/books/continue-reading", see=see_books)

    t.say("-- 2.5 rescans: H, the Share library, H again")
    for library in (libs["H"], one["id"], libs["H"]):
        rescan(library)
    again = library_books(admin, one["id"])
    now = admin.call("GET", f"/api/v1/books/{target['id']}")
    t.say(f"Share library holds {len(again)} Book; same Book record: {again[0]['id'] == copy['id']}; H record: status {now[0]}, "
          f"library {'H' if now[1].get('libraryId') == libs['H'] else now[1].get('libraryId')}, "
          f"path unchanged {now[1]['primaryFile']['filePath'] == target_file}")
    t.ask(admin, "GET", f"/api/v1/libraries/{libs['H']}/book", show="/api/v1/libraries/H/book", see=see_books)
    read_back(reader, copy, "Shared Book")

    t.say("-- 2.6 a details edit on one record, with Grimmory keeping details in its database (the default)")
    before = sha(target_file)
    t.ask(admin, "PUT", "/api/v1/books/bulk-edit-metadata", {"bookIds": [target["id"]], "tags": ["trial-edit"], "mergeTags": True},
          show="/api/v1/books/bulk-edit-metadata tags=[trial-edit] (the H record)")
    t.ask(admin, "PUT", f"/api/v1/books/{copy['id']}/metadata", {"metadata": {**copy["metadata"], "subtitle": "trial subtitle"}},
          show="/api/v1/books/<Shared Book>/metadata subtitle='trial subtitle'", see=lambda b: f"subtitle {b.get('subtitle')!r}")
    for label, book in (("H record of the same Book", target), ("Shared Book", copy)):
        t.ask(admin, "GET", f"/api/v1/books/{book['id']}", show=f"/api/v1/books/<{label}>",
              see=lambda b: f"tags {b['metadata'].get('tags')} subtitle {b['metadata'].get('subtitle')!r}")
    t.say(f"the file is unchanged: {sha(target_file) == before}")
    admin.call("PUT", "/api/v1/books/bulk-edit-metadata", {"bookIds": [target["id"]], "clearTags": True})
    admin.call("PUT", f"/api/v1/books/{copy['id']}/metadata", {"metadata": {**copy["metadata"], "subtitle": ""},
                                                             "clearFlags": {"subtitle": True}})

    t.say("-- the same edit with Grimmory set to write details into EPUB files, on the Book that arrived in 2.3")
    before = sha(arrival_file)
    t.ask(admin, "PUT", "/api/v1/settings", [{"name": "METADATA_PERSISTENCE_SETTINGS", "value": WRITE_FILES}],
          show="/api/v1/settings METADATA_PERSISTENCE_SETTINGS saveToOriginalFile.epub=true")
    t.ask(admin, "PUT", f"/api/v1/books/{arrival_copy['id']}/metadata",
          {"metadata": {**arrival_copy["metadata"], "title": ARRIVAL.title + " (edited)"}},
          show="/api/v1/books/<new Shared Series Book>/metadata title=… (edited)", see=lambda b: f"title {b.get('title')!r}")
    for _ in range(15):
        if sha(arrival_file) != before:
            break
        time.sleep(2)
    t.say(f"the one file both records point to was rewritten: {sha(arrival_file) != before}")
    t.ask(admin, "GET", f"/api/v1/books/{arrival['id']}", show="/api/v1/books/<H record of the new Book>",
          see=lambda b: f"title {name(b)!r}")
    rescan(libs["H"])
    t.ask(admin, "GET", f"/api/v1/books/{arrival['id']}", show="/api/v1/books/<H record of the new Book> after a rescan of H",
          see=lambda b: f"title {name(b)!r}")
    setting("METADATA_PERSISTENCE_SETTINGS", KEEP_FILES)

    t.say("-- 2.7 un-share by taking the Share library away from the Reader, who is at 50%")
    set_libraries(user, [libs["P"], series["id"]])
    t.ask(reader, "GET", "/api/v1/books", see=see_books)
    for path in ("", "/content", "/download"):
        t.ask(reader, "GET", f"/api/v1/books/{copy['id']}{path}", show=f"/api/v1/books/<Book>{path}")
    t.ask(reader, "GET", f"/api/v1/epub/{copy['id']}/file/OEBPS/chapter-1.xhtml", show="/api/v1/epub/<Book>/file/OEBPS/chapter-1.xhtml")
    t.ask(reader, "GET", f"/api/v1/media/book/{copy['id']}/cover", show="/api/v1/media/book/<Book>/cover")
    read_back(reader, copy, "Book")
    t.ask(reader, "GET", "/api/v1/app/books/continue-reading", see=see_books)
    t.ask(opds, "GET", f"/api/v1/opds/{copy['id']}/download", show="/api/v1/opds/<Book>/download")
    read_back(reader_b, copy, "Shared Book, as the other Reader")
    t.say("-- the Book is Shared again")
    set_libraries(user, [libs["P"], one["id"], series["id"]])
    read_back(reader, copy, "Shared Book")

    t.say("-- 2.8 KOReader sync inside Grimmory, with two records of one file. The second Reader now has [P, H] only")
    set_libraries(user_b, [libs["P"], libs["H"]])
    ereader_b, ereader_b_auth = koreader(reader_b, "trial-koreader-b")
    for who, auth, percent in ((ereader, ereader_auth, 0.6), (ereader_b, ereader_b_auth, 0.3)):
        t.ask(who, "PUT", "/api/koreader/syncs/progress", {"document": target_hash, "percentage": percent, "progress": POINTER,
              "device": "trial", "device_id": "trial"}, headers=auth,
              show=f"/api/koreader/syncs/progress {percent:.0%} document=<hash of the file>")
        t.ask(who, "GET", f"/api/koreader/syncs/progress/{target_hash}", headers=auth,
              show="/api/koreader/syncs/progress/<hash of the file>", see=lambda b: f"percentage {b.get('percentage')}")
    read_back(reader, copy, "Shared Book")
    read_back(reader_b, target, "H record of the same Book")
    set_libraries(user_b, [libs["P"], libs["H"], one["id"]])

    t.say("-- 2.9 what the hub and BookBridge are given")
    t.ask(hub, "GET", "/api/v1/books/page?size=100", see=see_books)
    t.ask(reader, "GET", "/api/v1/books/page?size=100", see=see_books)
    t.ask(reader_b, "GET", "/api/v1/books/page?size=100", see=lambda b: "{} Books, {} named 'Ember Ledger', file names {}".format(
        len(b["content"]), sum(name(x) == "Ember Ledger" for x in b["content"]),
        sorted({x["primaryFile"]["fileName"] for x in b["content"] if name(x) == "Ember Ledger"})))
    t.say(f"BookBridge's read-only view of the library folder: {files_on_disk('bookbridge')} "
          f"(before the trial: {start}; the Book that arrived in 2.3 is one file)")

    t.say("-- 2.10 delete: the Admin deletes the Shared record of the new Book, then un-shares by deleting a Share library")
    t.ask(admin, "DELETE", f"/api/v1/books?ids={arrival_copy['id']}", show="/api/v1/books?ids=<new Shared Series Book>",
          see=lambda b: json.dumps(b)[:80])
    t.say("the file in H after that delete: " + inside("grimmory", f"ls '{ARRIVAL_DIR}' 2>/dev/null | wc -l").strip() + " file(s)")
    t.ask(admin, "GET", f"/api/v1/books/{arrival['id']}/content", show="/api/v1/books/<H record of the new Book>/content")
    t.ask(admin, "DELETE", f"/api/v1/libraries/{one['id']}", show="/api/v1/libraries/<share: Ember Ledger>")
    time.sleep(3)
    t.say("the file in H after the Share library is deleted: " + inside("grimmory", f"ls '{book_dir}' | wc -l").strip() + " file(s)")
    t.ask(admin, "GET", f"/api/v1/books/{target['id']}/content", show="/api/v1/books/<H record of the same Book>/content")
    t.ask(reader, "GET", f"/api/v1/books/{copy['id']}", show="/api/v1/books/<Shared Book>")
    one = share_library("Ember Ledger", book_dir, 1)
    fresh = library_books(admin, one["id"])[0]
    set_libraries(user, [libs["P"], one["id"], series["id"]])
    t.say(f"made again: same Book record as before: {fresh['id'] == copy['id']}")
    read_back(reader, fresh, "Shared Book, made again")

    # ---------------------------------------------------------------- 3
    t.heading("3. Hard links into the Personal library, for what the first trial left open: assignedLibraries=[P]")
    set_libraries(user, [libs["P"]])
    rel = other["primaryFile"]["fileSubPath"]
    source_dir = str(Path(other["primaryFile"]["filePath"]).parent)
    t.say(f"-- cp -al 'H/{rel}' 'P/Shared with me/{rel}', as root inside the Grimmory container")
    inside("grimmory", f"mkdir -p '{LINK_ROOT}/{Path(rel).parent}' && cp -al '{source_dir}' '{LINK_ROOT}/{rel}' && "
           f"chown -R 1000:1000 '{LINK_ROOT}'")
    t.say("a copy that shares blocks instead (cp --reflink=always): " + inside(
        "grimmory", f"cp --reflink=always '{other['primaryFile']['filePath']}' /books/reflink-probe.epub 2>&1 | tail -1; "
        "rm -f /books/reflink-probe.epub").strip().replace(str(Path(other["primaryFile"]["filePath"]).parent), "H/…")
        or "made")
    rescan(libs["P"], 7)
    linked = next(b for b in library_books(admin, libs["P"]) if name(b) == "The Brass Sparrow")
    t.ask(reader, "GET", f"/api/v1/books/{linked['id']}/content", show="/api/v1/books/<linked Book>/content")
    t.ask(hub, "GET", "/api/v1/books/page?size=100", see=lambda b: "{} Books, {} named 'The Brass Sparrow'".format(
        len(b["content"]), sum(name(x) == "The Brass Sparrow" for x in b["content"])))
    t.say(f"BookBridge's read-only view of the library folder: {files_on_disk('bookbridge')} (before the trial: {start})")
    t.ask(admin, "PUT", "/api/v1/books/bulk-edit-metadata", {"bookIds": [other["id"]], "tags": ["trial-edit"], "mergeTags": True},
          show="/api/v1/books/bulk-edit-metadata tags=[trial-edit] (the original)")
    t.ask(admin, "GET", f"/api/v1/books/{linked['id']}", show="/api/v1/books/<linked Book>", see=lambda b: f"tags {b['metadata'].get('tags')}")
    t.say("-- the Admin deletes the linked Book in Grimmory")
    t.ask(admin, "DELETE", f"/api/v1/books?ids={linked['id']}", show="/api/v1/books?ids=<linked Book>", see=lambda b: json.dumps(b)[:80])
    t.say("files in the original folder: " + inside("grimmory", f"ls '{source_dir}' | wc -l").strip()
          + "; names the file has: " + inside("grimmory", f"stat -c %h '{other['primaryFile']['filePath']}'").strip())
    t.ask(admin, "GET", f"/api/v1/books/{other['id']}/content", show="/api/v1/books/<original H Book>/content")

    # ---------------------------------------------------------------- 4
    t.heading("4. Routes the first trial did not call")
    set_libraries(user, [libs["P"], one["id"]])
    t.say("-- 4.1 a Reader's own shelf takes a Book by identifier")
    shelf = reader.call("GET", "/api/v1/shelves")[1][0]
    t.ask(reader, "POST", "/api/v1/books/shelves", {"bookIds": [other["id"]], "shelvesToAssign": [shelf["id"]], "shelvesToUnassign": []},
          show="/api/v1/books/shelves (adding the unshared H Book)", see=see_books)
    t.ask(reader, "GET", f"/api/v1/shelves/{shelf['id']}/books", show="/api/v1/shelves/<own shelf>/books", see=see_books)
    t.ask(reader, "GET", f"/api/v1/books/{other['id']}/content", show="/api/v1/books/<unshared H Book>/content")

    t.say("-- 4.2 a public magic shelf made by the Admin: Series is The Lantern Circuit")
    rules = '{"type":"group","join":"and","rules":[{"field":"seriesName","operator":"equals","value":"The Lantern Circuit"}]}'
    magic = admin.call("POST", "/api/magic-shelves", {"name": "trial magic shelf", "icon": "book", "iconType": "LUCIDE",
                                                     "filterJson": rules, "isPublic": True})[1]
    for who in (admin, reader):
        t.ask(who, "GET", f"/api/v1/app/shelves/magic/{magic['id']}/books", show="/api/v1/app/shelves/magic/<id>/books", see=see_books)

    t.heading("Clean up")
    cleanup(libs)
    t.say(f"removed the trial users, Share libraries, links, the extra Book, tags and the shelf; P has "
          f"{len(library_books(admin, libs['P']))} Books and H has {len(library_books(admin, libs['H']))}; "
          f"the library folder: {files_on_disk()}")


if __name__ == "__main__":
    main()
