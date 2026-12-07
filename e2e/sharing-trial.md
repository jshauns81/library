# Sharing trial

How can each Service let a Reader open

- **(a)** everything in their own Personal library,
- **(b)** only chosen Books or Series from another library, and
- **(c)** optionally a whole other library,

without copying files, with the Reader keeping their own progress, and with the Service itself refusing everything
else on every route?

A **Personal library** is a Reader's own library: one folder and one library in Grimmory and in Audiobookshelf.
**Shared** means a Book, Series or whole library an Admin lets a Reader open.

This is a record of what Audiobookshelf 2.38.0 and Grimmory 3.5.1 did when asked, on the [e2e stack](README.md), at
the image digests pinned in [`stack/compose.yaml`](../stack/compose.yaml). No product code was written.

## How it was tested

The scripts in [`trial/`](trial) make a throwaway non-admin user, `trial-reader`, and send real requests as that
user, as an unauthenticated client (`nobody`) and as the Service's admin. Each prints one line per request: who
asked, the request, the status and what came back. They put everything back when they finish.

```sh
e2e/up.sh
python3 e2e/trial/abs_trial.py      > e2e/out/trial-abs.txt
python3 e2e/trial/grimmory_trial.py > e2e/out/trial-grimmory.txt
python3 e2e/trial/grimmory_share_trial.py > e2e/out/trial-grimmory-share.txt
```

The third script is a second pass at Grimmory, made after the first found no way to share one Book. Its findings are
under [Grimmory 3.5.1, part two](#grimmory-351-part-two-workarounds-for-one-book).

In the evidence below, **P** is the library that plays the Reader's Personal library (Reader One's audiobooks or
ebooks) and **H** is the other library (Household). Two H Books of one Series, *Ember Ledger* and *Glass Tide*, are
the Books to share. *The Brass Sparrow* is an H Book that is never Shared by tag. Lines are copied from the
transcripts and trimmed; identifiers are replaced by `<…>`.

## Recommendation

| Service | (a) Personal library | (c) whole library | (b) chosen Books or Series |
|---|---|---|---|
| Audiobookshelf | `librariesAccessible` | `librariesAccessible` | **Tag allow-list**, with every Book the Reader may open carrying an allowed tag |
| Grimmory | library assignment | library assignment | **A Share library**: a second library whose folder is the Book's or the Series' folder inside the household library, opened by library assignment ([ADR 0023](../docs/adr/0023-a-shared-ebook-is-a-share-library.md)) |

**Audiobookshelf.** Library access does (a) and (c) and held on every route tried. For (b), the per-user tag
allow-list held on details, playback, file, download, search, Series, authors and personalized shelves. It needs no
file access and keeps the Reader's progress through un-sharing and sharing again. It has three costs the product must
carry: every Book in the Reader's own library must carry an allowed tag or it disappears; a newly arrived Book is
invisible until tagged; and some metadata of Books that are not Shared still shows (Series and author names in the
library's filter data, a collection's contents, and any Book added to a playlist by identifier).

**Grimmory.** Library assignment does (a) and (c) and held on every route tried, OPDS included. For (b), content
restrictions block the file, text, cover and download routes but not the listings of the `/api/v1/app/` API, of
`/api/v1/libraries/{id}/book`, of `/api/v1/books/batch` or of the OPDS Series and author feeds. A Reader with one
Shared Book from H can list and search the title of every Book in H. That fails the requirement. The second pass
found a way that does not: Grimmory accepts a library whose folder lies inside another library's folder. A **share
library** is a library made of one Book's folder, or one Series' folder, inside H. Its Books are second records of
the same files, nothing is copied or linked, and assigning it to a Reader opens exactly those Books on every route
tried, OPDS included, while the records in H stay closed. Each Reader keeps their own position, un-sharing is taking
the library away again and keeps the position, and it is done through Grimmory's API alone, so the hub needs no
access to the library folders. Its costs are listed under
[what a Share library costs](#what-a-share-library-costs). The worst is that deleting a Shared Book inside Grimmory
deletes the household's only file. A hard link into the Personal library holds as well, but it needs write access to
the library folders, shows the hub and BookBridge a second file, and un-sharing deletes the Reader's position.

Two things must stay off for every Reader whichever way is used: Grimmory's Kobo sync permission and the Komga API.
Library assignment was not shown to hold on either. Both are off by default. What was found has been reported to
Grimmory's maintainers in private and is left out here until they have answered.

Whichever mechanism is used, the hub reads both Services with accounts that open everything, so Book Hoard must apply
the same rules to its own pages. Today `/api/continue` gives a signed-in name with no Service account the most
recently added Books of every library, another Reader's Personal library included.

## Audiobookshelf 2.38.0

### Candidates against requirements

| Candidate | (a) | (b) | (c) | Un-share | Rescan safety | Leaks found |
|---|---|---|---|---|---|---|
| `librariesAccessible` | Yes | No: a library is all or nothing | Yes | Immediate 403. Progress is kept and returns when Shared again. An open session keeps streaming until closed | Not affected by scans | Cover by item identifier, no sign-in needed. `/api/series/{id}` answers the name of a Series in a closed library |
| Tag allow-list (`accessAllTags: false`, `selectedTagsNotAccessible: false`) with `librariesAccessible` | Only if every own Book carries an allowed tag | Yes for every route that opens a Book | Only if every Book in that library carries an allowed tag | Remove the tag: immediate 403, progress kept, returns when tagged again | Tags survive a forced rescan. They are lost when an item is removed and found again, unless `storeMetadataWithItem` is on | As above, plus Series and author names in `filterdata`, totals in `stats`, the contents of a collection, and any Book added to a playlist by identifier |
| Tag deny-list (`selectedTagsNotAccessible: true`) | Yes, untagged Books stay open | Yes, by tagging every Book that is not Shared | Yes | Add the tag | As allow-list | As allow-list. It fails open: a new Book in H is open to the Reader until someone tags it |
| Hard links of the Book folder into P | Yes | Yes, enforced by library access | Yes (`librariesAccessible`) | Remove the link and rescan: the item is marked missing, progress kept, same item when linked again | The link is a separate item. The original is untouched by scans of either library and by a hard delete of the link | Cover by identifier only |
| Symbolic link to the Book folder | | No: the scanner ignores it | | | | |
| Folder of symbolic links to the files | | Plays, but item download returns an empty archive | | | Original untouched | Cover by identifier only |

### (a) and (c): `librariesAccessible`

```text
PATCH /api/users/<id> {"librariesAccessible":[P],"permissions":{"accessAllLibraries":false,"accessAllTags":true,…}}

trial-reader   GET    /api/libraries                                  -> 200  ["Reader One's audiobooks"]
trial-reader   POST   /api/items/<P Book>/play                        -> 200  session opened, 3 track(s)
trial-reader   GET    /api/libraries/H/items?limit=200                -> 403
trial-reader   GET    /api/libraries/H/series                         -> 403
trial-reader   GET    /api/libraries/H/search?q=tide                  -> 403
trial-reader   GET    /api/libraries/H/personalized                   -> 403
trial-reader   GET    /api/libraries/H/filterdata                     -> 403
trial-reader   GET    /api/items/<H Book>                             -> 403
trial-reader   POST   /api/items/<H Book>/play                        -> 403
trial-reader   GET    /api/items/<H Book>/file/<ino>                  -> 403
trial-reader   GET    /api/items/<H Book>/file/<ino>/download         -> 403
trial-reader   GET    /api/items/<H Book>/download                    -> 403
trial-reader   GET    /api/libraries/<lib>/download?ids=              -> 403
trial-reader   POST   /api/items/batch/get                            -> 403
trial-reader   PATCH  /api/me/progress/<item>                         -> 403
trial-reader   GET    /api/authors/<H author>?include=items           -> 404
```

Two routes answered for a closed library:

```text
trial-reader   GET    /api/items/<H Book>/cover                       -> 200  8975 bytes image/jpeg
nobody         GET    /api/items/<H Book>/cover                       -> 200  8975 bytes image/jpeg
trial-reader   GET    /api/series/<H series>                          -> 200  name 'Clockwork Almanac', fields
                                                                              ['addedAt', 'description', 'id', 'libraryId', 'name', …]
```

The cover route takes no sign-in at all. Both need an identifier the Reader has no way to list.

With `librariesAccessible: [P, H]` every H route above answered 200.

Un-sharing library H while the Reader is half-way through an H Book, with a playback session still open:

```text
trial-reader   POST   /api/session/<id>/sync                          -> 200
(admin: librariesAccessible back to [P])
trial-reader   GET    /api/items/<Book>                               -> 403
trial-reader   POST   /api/items/<Book>/play                          -> 403
trial-reader   POST   /api/session/<open session>/sync                -> 200
trial-reader   GET    /api/items/<Book>/file/<ino>                    -> 403
nobody         GET    /public/session/<open session>/track/1          -> 206  1024 bytes audio/mp4
trial-reader   GET    /api/me/progress/<Book>                         -> 200  progress 0.5 currentTime 90
trial-reader   GET    /api/me                                         -> 200  mediaProgress lists the Book: True
trial-reader   GET    /api/me/items-in-progress                       -> 200  ['Murmuration']
trial-reader   GET    /api/me/listening-sessions                      -> 200  ['The Brass Sparrow']
(admin: librariesAccessible [P, H] again)
trial-reader   GET    /api/me/progress/<H Book>                       -> 200  progress 0.5 currentTime 90
```

The Book leaves the Reader's shelves at once and a new play is refused. The session that was already open still
accepts progress, and its `/public/session/…/track/…` address still serves audio to anyone who holds it until the
session is closed. The Reader's listening history keeps the title. Progress is kept and is there again when the
library is Shared again.

### (b): the tag allow-list

Tags are written by an admin, one Book or many:

```text
admin  PATCH  /api/items/<Ember Ledger>/media  {"tags":["shared:trial-reader"]}            -> 200  updated True
admin  POST   /api/items/batch/update  [{"id":…,"mediaPayload":{"tags":["library:trial-reader"]}}, …]  -> 200  updates 12
admin  PATCH  /api/users/<id>  {"librariesAccessible":[P,H],"itemTagsSelected":["shared:trial-reader"],
                                "permissions":{"accessAllTags":false,"selectedTagsNotAccessible":false,…}}  -> 200
```

**An untagged Book in the Reader's own library becomes invisible.** With the allow-list holding only the share tag and
no P Book tagged:

```text
trial-reader   GET    /api/libraries/P/items                          -> 200  0
trial-reader   GET    /api/libraries/P/series                         -> 200  none
trial-reader   GET    /api/libraries/P/search?q=murmuration           -> 200  Books [] Series [] tags []
trial-reader   GET    /api/libraries/P/personalized                   -> 200  no shelves
trial-reader   GET    /api/items/<untagged P Book>                    -> 403
trial-reader   POST   /api/items/<untagged P Book>/play               -> 403
trial-reader   GET    /api/items/<untagged P Book>/file/<ino>         -> 403
```

So everything the Reader owns must carry a tag. With every P Book tagged `library:trial-reader` and the allow-list
holding both tags, P is whole again and H shows only the two Shared Books:

```text
trial-reader   GET    /api/libraries/P/items                          -> 200  12: A Map of Warm Rooms, Cinnamon Ash, …
trial-reader   GET    /api/libraries/H/items                          -> 200  2: Ember Ledger, Glass Tide
trial-reader   GET    /api/libraries/H/series                         -> 200  The Lantern Circuit (2 Books)
trial-reader   GET    /api/libraries/H/search?q=tide                  -> 200  Books ['Glass Tide'] Series [] tags []
trial-reader   GET    /api/libraries/H/personalized                   -> 200  recently-added=['Ember Ledger', 'Glass Tide']
                                                                              recent-series=['The Lantern Circuit'] …
trial-reader   GET    /api/libraries/H/authors                        -> 200  ['Marrow Quill:2']
trial-reader   POST   /api/items/<Shared H Book>/play                 -> 200  session opened, 1 track(s)
trial-reader   GET    /api/items/<Shared H Book>/download             -> 200  754372 bytes application/zip

trial-reader   GET    /api/items/<unshared H Book>                    -> 403
trial-reader   POST   /api/items/<unshared H Book>/play               -> 403
trial-reader   GET    /api/items/<unshared H Book>/file/<ino>         -> 403
trial-reader   GET    /api/items/<unshared H Book>/file/<ino>/download -> 403
trial-reader   GET    /api/items/<unshared H Book>/download           -> 403
trial-reader   GET    /api/libraries/<lib>/download?ids=              -> 403
trial-reader   POST   /api/items/batch/get                            -> 403
trial-reader   PATCH  /api/me/progress/<item>                         -> 403
trial-reader   GET    /api/series/<unshared H series>                 -> 404
```

The Series holds four Books in H; the Reader sees it with the two that are Shared. There is no tag on a Series:
sharing a Series means tagging each of its Books, and each Book added to it later.

Leaks under the allow-list:

```text
trial-reader   GET    /api/items/<unshared H Book>/cover              -> 200  8975 bytes image/jpeg
trial-reader   GET    /api/libraries/H/filterdata                     -> 200  tags [] series ['Clockwork Almanac',
                          'The Lantern Circuit', 'Tidewatch Chronicles'] authors ['Bram Ostrander', 'Ines Varga', …]
trial-reader   GET    /api/libraries/H/stats                          -> 200  totalItems 12 totalAuthors 5
trial-reader   GET    /api/authors/<unshared H author>?include=items  -> 200  name 'Bram Ostrander' Books []
trial-reader   GET    /api/libraries/H/collections                    -> 200  [('trial collection', ['Ember Ledger', 'The Brass Sparrow'])]
trial-reader   GET    /api/collections/<mixed collection>             -> 200  ['Ember Ledger', 'The Brass Sparrow']
trial-reader   POST   /api/playlists (adding the unshared H Book)     -> 200  ['The Brass Sparrow']
```

The filter data names every Series and author in H. A collection made by an Admin shows all its Books, Shared or
not, with their details. A Reader who knows a Book's identifier can add it to a playlist and read its details back.
None of these opened audio.

**The Reader sees the tag names** on any Book they can open (`GET /api/items/<Shared H Book>` answered
`tags ['shared:trial-reader']`), and so does everyone else who can open that Book. `GET /api/tags` is refused (403)
and `filterdata` returned no tags to the Reader.

**Where tags live.** In the database and in a server-side copy, not in the audio files:

```text
files in the Book folder: Ember Ledger.m4b, cover.jpg
ffprobe tags that mention the share tag: 0
server copy /metadata/items/<item id>/metadata.json: "tags":["shared:trial-reader"]
admin  GET  /api/items/<Shared H Book> after a forced rescan (POST /api/libraries/H/scan?force=1)  -> 200  tags ['shared:trial-reader']
```

The server copy is filed under the item's identifier. When the item was removed from the database and found again by
a scan it got a new identifier and came back with no tags. With the server setting `storeMetadataWithItem: true`,
Audiobookshelf writes `metadata.json` into the Book folder and the tags came back:

```text
admin  GET  /api/items/<new P Book, found again>                      -> 200  same id False tags []
(PATCH /api/settings {"storeMetadataWithItem":true}; tag again)
files in the Book folder: A Late Arrival.m4b, cover.jpg, metadata.json
admin  GET  /api/items/<new P Book, found again>                      -> 200  same id False tags ['library:trial-reader']
```

**A newly arrived Book is invisible until tagged**, in the Reader's own library too:

```text
admin          GET    /api/items/<new P Book>                         -> 200  tags []
trial-reader   GET    /api/items/<new P Book>                         -> 403
trial-reader   GET    /api/libraries/P/items                          -> 200  12 Books; new Book listed: False
trial-reader   GET    /api/items/<new P Book> once tagged             -> 200  tags ['library:trial-reader']
```

**Un-sharing one Book** while the Reader is half-way through it, with a session open, went as it did for a library:
403 on details, play and file; the open session still synced and its public track address still served audio;
progress stayed at 0.5 and was there when the tag was put back.

```text
trial-reader   GET    /api/items/<Book>                               -> 403
trial-reader   POST   /api/items/<Book>/play                          -> 403
trial-reader   POST   /api/session/<open session>/sync                -> 200
nobody         GET    /public/session/<open session>/track/1          -> 206  1024 bytes audio/mp4
trial-reader   GET    /api/me/items-in-progress                       -> 200  ['Murmuration']
trial-reader   GET    /api/libraries/H/personalized                   -> 200  recently-added=['Glass Tide'] …
(admin puts the tag back)
trial-reader   GET    /api/me/progress/<Shared H Book>                -> 200  progress 0.5 currentTime 90
```

### The tag deny-list

With `selectedTagsNotAccessible: true` and every H Book except the two Shared ones tagged `hidden:trial-reader`, the
Reader saw all of P untagged and the same two Books in H, with the same refusals and the same leaks. Removing the tag
from an H Book opened it at once:

```text
trial-reader   GET    /api/items/<H Book with the tag removed>        -> 200  a Book with no tag is open
```

So a new Book in H is open to the Reader until someone tags it. That is the wrong way round for sharing by choice.

### File links

```text
cp -al 'H/Bram Ostrander/Clockwork Almanac/Book 1 - The Brass Sparrow' 'P/Shared with me/…/Book 1 - The Brass Sparrow'
inode of the audio file, original and link: 16692751 16692751
ln -s  'H/…/Book 2 - Winding the Sun' 'P/Shared with me/…/Book 2 - Winding the Sun'
cp -as 'H/…/Book 3 - Escapement'      'P/Shared with me/…/Book 3 - Escapement'
(scan P, scan H, scan P)

The Brass Sparrow: in P after scans: True; new item id: True; original in H: status 200, path unchanged True, isMissing False
Winding the Sun:   in P after scans: False;                   original in H: status 200, path unchanged True, isMissing False
Escapement:        in P after scans: True; new item id: True; original in H: status 200, path unchanged True, isMissing False
admin  GET  /api/libraries/H/items                                    -> 200  12 Books, missing: []
```

A hard-linked folder is a new item in P, not a move. The scanner looks for a matching inode only inside the library
it is scanning, so the original stayed in H through scans of both libraries. With plain library access to P only,
every route opened the linked Book and the original stayed closed:

```text
trial-reader   POST   /api/items/<linked The Brass Sparrow>/play      -> 200  session opened, 1 track(s)
trial-reader   GET    /api/items/<linked The Brass Sparrow>/download  -> 200  755040 bytes application/zip
trial-reader   GET    /api/items/<original H Book>                    -> 403
```

Progress and details belong to the linked item alone. Removing the link and rescanning marks the item missing; the
Reader still sees it, flagged, and progress is kept. Linking it again at the same path gave the same item back:

```text
(rm the link, scan P)
trial-reader   GET    /api/items/<linked Book>                        -> 200  isMissing True
trial-reader   GET    /api/me/items-in-progress                       -> 200  ['The Brass Sparrow', 'Murmuration']
admin          GET    /api/items/<original H Book>                    -> 200  isMissing False, files on disk: 2
(cp -al again, scan P)
same item id as before: True
trial-reader   GET    /api/me/progress/<relinked Book>                -> 200  progress 0.5
admin          DELETE /api/items/<relinked Book>?hard=1               -> 200
admin          GET    /api/items/<original H Book>                    -> 200  isMissing False, files on disk: 2
```

A symbolic link to the folder was not scanned at all. A real folder of symbolic links to the files was scanned and
played, but downloading the item returned a 399-byte archive of links.

What hard links cost: something must hold write access to both library folders, and both must sit on one file
system. Each Shared Book is a second item, so its details and cover are edited separately, and the hub's catalogue
sees two copies of the Book. A file replaced in H gets a new inode and the link keeps the old file. A file added to
the original folder later is not in the link.

### Failure modes the product must handle with the tag allow-list

- A Reader moved onto the allow-list loses every Book that has no allowed tag. Tag the whole Personal library first,
  then change the user.
- A newly arrived Book is invisible to every Reader on the allow-list until it is tagged, in a Personal library and
  in a library Shared whole. The product needs to tag new Books as they arrive, and show an Admin the ones it has
  not tagged yet.
- A whole library Shared with such a Reader needs a tag on every Book in it, as well as `librariesAccessible`.
- A Series is Shared one Book at a time. A new Book in a Shared Series is not Shared until tagged.
- Tags vanish when an item is removed and scanned back in under a new identifier. Keep the list of what is Shared in
  the hub and write the tags again, or turn on `storeMetadataWithItem`.
- Anyone who can open a Book reads its tags, so a tag that names a Reader tells others who it is Shared with.
- Un-sharing does not end a playback session that is already open, and nothing recalls a file a Reader has
  downloaded to a device.
- The Reader's progress and listening history keep the Book's title after it is un-shared.

## Grimmory 3.5.1

OPDS is off in a fresh Grimmory. The trial turns it on for its run (`PUT /api/v1/settings`
`[{"name":"OPDS_SERVER_ENABLED","value":true}]`) and gives `trial-reader` an OPDS login, `trial-opds`.

### Candidates against requirements

| Candidate | (a) | (b) | (c) | Un-share | Rescan safety | Leaks found |
|---|---|---|---|---|---|---|
| Library assignment (`user_library_mapping`) | Yes | No: a library is all or nothing | Yes | Immediate 403. Progress is kept and returns when assigned again | Not affected by rescans | `POST /api/v1/books/progress` accepts a write for a Book the user cannot open |
| Content restriction `ALLOW_ONLY` by `TAG`, with both libraries assigned | Only if every own Book carries an allowed tag | **No.** Files, text and covers are refused, but several listings are not filtered | Only if every Book in that library carries an allowed tag | Clear the tag: immediate 403, progress kept | Tags survive a rescan; they are not written into the EPUB | Titles, authors and Series of every Book in the assigned libraries through `/api/v1/app/books`, `/api/v1/app/books/{id}`, `/api/v1/app/books/search`, `/api/v1/app/series`, `/api/v1/app/authors`, `/api/v1/books/batch`, `/api/v1/libraries/{id}/book`, and the OPDS Series and author feeds |
| Content restriction `EXCLUDE` by `TAG` | Yes, untagged Books stay open | No, same listings | Yes | Add the tag | As above | Same listings. It fails open for a new Book |
| Public shelf | | No: it lists the Books and opens none | | | | Titles of Books in a library the user is not assigned |
| Public magic shelf | | No: it shows a Reader only the Books they can already open | | | | None found |
| Hard link of the Book folder into P | Yes | Yes, enforced by library assignment | Yes (assignment) | Remove the link and rescan: the Book and the Reader's progress on it are deleted. A new link is a new Book with no progress | The link is a separate Book. The original is untouched | None found |
| Symbolic link to the Book folder | | Reads in the browser, but download fails with 500 | | | Original untouched | None found |
| **Share library**: a library whose folder is the Book's or Series' folder inside H, with library assignment | Yes | **Yes**, enforced by library assignment | Yes (assignment) | Take the library away: immediate 403, progress kept, returns when assigned again. Deleting the library deletes the progress | The Shared Book is a separate record of the same file. Both records kept their identifiers through rescans of both libraries | None beyond library assignment's own |
| The hub as the gate: the Reader has P only and the hub fetches the file with the household account | Yes | Only inside the hub. Grimmory holds no record of the Book for the Reader | Yes (assignment) | The hub stops serving | Not affected | None in Grimmory. The position has nowhere to live that the Reader can read back |

Library assignment was not shown to hold on two sets of routes the first pass did not reach, both off by default:
Kobo sync and the Komga API. See [routes the first pass did not call](#routes-the-first-pass-did-not-call).

### (a) and (c): library assignment

```text
POST /api/v1/auth/register {…,"selectedLibraries":[P]}          (admin)
PUT  /api/v1/users/<id>    {…,"assignedLibraries":[P,H]}        (admin, to share H whole)

trial-reader   GET    /api/v1/libraries                               -> 200  ["Reader One's ebooks"]
trial-reader   GET    /api/v1/books                                   -> 200  6: A Map of Warm Rooms, Cinnamon Ash, …
trial-reader   GET    /api/v1/libraries/H/book                        -> 403
trial-reader   GET    /api/v1/app/books/search?q=tide                 -> 200  0
trial-opds     GET    /api/v1/opds/catalog                            -> 200  6: A Map of Warm Rooms, Cinnamon Ash, …
trial-opds     GET    /api/v1/opds/libraries                          -> 200  1: Reader One's ebooks
trial-reader   GET    /api/v1/books/<H Book>                          -> 403
trial-reader   GET    /api/v1/app/books/<H Book>                      -> 403
trial-reader   GET    /api/v1/books/batch?ids=<H Book>                -> 200  0
trial-reader   GET    /api/v1/books/<H Book>/content                  -> 403
trial-reader   GET    /api/v1/books/<H Book>/download                 -> 403
trial-reader   GET    /api/v1/books/<H Book>/download-all             -> 403
trial-reader   GET    /api/v1/epub/<H Book>/info                      -> 403
trial-reader   GET    /api/v1/epub/<H Book>/file/OEBPS/chapter-1.xhtml -> 403
trial-reader   GET    /api/v1/media/book/<H Book>/cover               -> 403
nobody         GET    /api/v1/media/book/<H Book>/cover               -> 401
trial-opds     GET    /api/v1/opds/<H Book>/download                  -> 403
trial-opds     GET    /api/v1/opds/<H Book>/cover                     -> 403
```

One route took a write for a Book the user could not open. It returned no content:

```text
trial-reader   POST   /api/v1/books/progress bookId=<H Book>          -> 204
```

With both libraries assigned every H route above answered 200, OPDS download and cover included.

Taking library H away again while the Reader is half-way through an H Book:

```text
trial-reader   GET    /api/v1/books/<Book>                            -> 403
trial-reader   GET    /api/v1/books/<Book>/content                    -> 403
trial-reader   GET    /api/v1/epub/<Book>/file/OEBPS/chapter-1.xhtml  -> 403
trial-reader   GET    /api/v1/app/books/<Book>/progress               -> 403
trial-reader   GET    /api/v1/app/books/continue-reading              -> 200  0
trial-opds     GET    /api/v1/opds/<Book>/download                    -> 403
(admin assigns H again)
trial-reader   GET    /api/v1/books/<Book>                            -> 200  progress {…, 'percentage': 50.0, …}
```

### (b): content restrictions

```text
admin  PUT   /api/v1/books/bulk-edit-metadata {"bookIds":[…],"tags":["shared:trial-reader"],"mergeTags":true}  -> 204
admin  POST  /api/v1/users/<id>/content-restrictions {"restrictionType":"TAG","mode":"ALLOW_ONLY","value":"shared:trial-reader"}
             -> 201  {"id": 1, "userId": 4, "restrictionType": "TAG", "mode": "ALLOW_ONLY", "value": "shared:trial-reader", …}
```

**A Reader's own untagged Books vanish.** With one `ALLOW_ONLY` rule and no P Book tagged:

```text
trial-reader   GET    /api/v1/books                                   -> 200  2: Ember Ledger, Glass Tide
trial-opds     GET    /api/v1/opds/catalog                            -> 200  2: Ember Ledger, Glass Tide
trial-reader   GET    /api/v1/books/<untagged P Book>                 -> 403
trial-reader   GET    /api/v1/books/<untagged P Book>/content         -> 403
trial-reader   GET    /api/v1/books/<untagged P Book>/download        -> 403
trial-opds     GET    /api/v1/opds/<untagged P Book>/download         -> 403
```

Two `ALLOW_ONLY` rules of the same type are joined with "or". With every P Book tagged `library:trial-reader` and a
second rule for that tag:

```text
admin          GET    /api/v1/users/<id>/content-restrictions         -> 200  [('TAG', 'ALLOW_ONLY', 'library:trial-reader'),
                                                                              ('TAG', 'ALLOW_ONLY', 'shared:trial-reader')]
trial-reader   GET    /api/v1/books                                   -> 200  8: A Map of Warm Rooms, …, Ember Ledger, Glass Tide, …
trial-reader   GET    /api/v1/books/page?size=100                     -> 200  8: (the same)
trial-opds     GET    /api/v1/opds/catalog                            -> 200  8: (the same)
trial-reader   GET    /api/v1/books/<Shared H Book>/content           -> 200  14111 bytes application/epub+zip
trial-opds     GET    /api/v1/opds/<Shared H Book>/download           -> 200  14111 bytes application/octet-stream

trial-reader   GET    /api/v1/books/<unshared H Book>                 -> 403
trial-reader   GET    /api/v1/books/<unshared H Book>/content         -> 403
trial-reader   GET    /api/v1/books/<unshared H Book>/download        -> 403
trial-reader   GET    /api/v1/books/<unshared H Book>/download-all    -> 403
trial-reader   GET    /api/v1/epub/<unshared H Book>/info             -> 403
trial-reader   GET    /api/v1/epub/<unshared H Book>/file/OEBPS/chapter-1.xhtml -> 403
trial-reader   GET    /api/v1/media/book/<unshared H Book>/cover      -> 403
trial-opds     GET    /api/v1/opds/<unshared H Book>/download         -> 403
trial-opds     GET    /api/v1/opds/<unshared H Book>/cover            -> 403
```

**The restriction does not hold on these listings.** The same user, same moment:

```text
trial-reader   GET    /api/v1/app/books?size=100                      -> 200  12: A Field Guide to Quiet Machines, …, The Brass Sparrow, …
trial-reader   GET    /api/v1/app/books/<unshared H Book>             -> 200  title 'The Brass Sparrow'
trial-reader   GET    /api/v1/books/batch?ids=<unshared H Book>       -> 200  1: The Brass Sparrow
trial-reader   GET    /api/v1/libraries/H/book                        -> 200  6: A Field Guide to Quiet Machines, Ember Ledger,
                                                                              Glass Tide, The Brass Sparrow, The Salt Orchard, Winding the Sun
trial-reader   GET    /api/v1/app/books/recently-added                -> 200  10: A Field Guide to Quiet Machines, …
trial-reader   GET    /api/v1/app/series                              -> 200  ['Clockwork Almanac:2', …, 'The Lantern Circuit:3']
trial-reader   GET    /api/v1/app/authors                             -> 200  ['Bram Ostrander', 'Ines Varga', …]
trial-opds     GET    /api/v1/opds/series                             -> 200  5: Clockwork Almanac, …
trial-opds     GET    /api/v1/opds/authors                            -> 200  6: Bram Ostrander, …
trial-reader   POST   /api/v1/books/progress bookId=<unshared H Book> -> 204
trial-reader   GET    /api/v1/app/books/<unshared H Book>/progress    -> 200  {"readProgress": 5.0, "readStatus": "READING", …}
```

Under the `EXCLUDE` rule the app search found a Book that carried the excluded tag:

```text
trial-reader   GET    /api/v1/app/books/search?q=sparrow              -> 200  1: The Brass Sparrow
```

So a client built on `/api/v1/app/` shows a restricted Reader every Book in the assigned libraries and then fails to
open most of them. None of these routes returned a file, text or a cover.

**Tag names** show to the Reader on Books they can open (`tags ['shared:trial-reader']`).

**Where tags live.** In the database only, with the default settings:

```text
files in the Book folder: Ember Ledger - Marrow Quill.epub
the tag inside the EPUB's metadata: 0 match(es)
admin  GET  /api/v1/books/<Shared H Book> after a library rescan (PUT /api/v1/libraries/H/refresh)  -> 200  tags ['shared:trial-reader']
```

**A newly arrived Book** in P with no tag is refused, though the library listing names it:

```text
trial-reader   GET    /api/v1/books/<new P Book>                      -> 403
trial-reader   GET    /api/v1/books/<new P Book>/download             -> 403
trial-reader   GET    /api/v1/libraries/P/book                        -> 200  7: A Late Arrival, A Map of Warm Rooms, …
trial-reader   GET    /api/v1/books/<new P Book> once tagged          -> 200  tags ['library:trial-reader']
```

**Un-sharing one Book** while the Reader is half-way through it:

```text
admin          PUT    /api/v1/books/bulk-edit-metadata clearTags      -> 204
trial-reader   GET    /api/v1/books/<Book>                            -> 403
trial-reader   GET    /api/v1/books/<Book>/content                    -> 403
trial-reader   GET    /api/v1/epub/<Book>/file/OEBPS/chapter-1.xhtml  -> 403
trial-reader   GET    /api/v1/app/books/<Book>/progress               -> 200  {"readProgress": 50.0, "readStatus": "READING", …}
trial-reader   POST   /api/v1/books/progress bookId=<Book>            -> 204
trial-reader   GET    /api/v1/app/books/continue-reading              -> 200  1: Ember Ledger
trial-opds     GET    /api/v1/opds/<Book>/download                    -> 403
(admin puts the tag back)
trial-reader   GET    /api/v1/books/<Book>                            -> 200  progress {…, 'percentage': 50.0, …}
```

The Book stays on the Reader's continue-reading list in the app API and can no longer be opened. Progress is kept.

### Public shelves

An admin's public shelf holding two H Books, seen by a user assigned P only:

```text
trial-reader   GET    /api/v1/shelves                                 -> 200  [('Favorites', False, 0), ('trial shared shelf', True, 2)]
trial-reader   GET    /api/v1/shelves/<public shelf>/books            -> 200  2: Ember Ledger, Glass Tide
trial-reader   GET    /api/v1/books/<H Book on the shelf>             -> 403
trial-reader   GET    /api/v1/books/<H Book on the shelf>/content     -> 403
trial-reader   GET    /api/v1/books/<H Book on the shelf>/download    -> 403
trial-reader   GET    /api/v1/media/book/<H Book on the shelf>/cover  -> 403
trial-opds     GET    /api/v1/opds/shelves                            -> 200  1: Favorites
trial-opds     GET    /api/v1/opds/catalog?shelfId=<public shelf>     -> 403
```

A public shelf names its Books to everyone and opens none of them. It is not a way to share.

### File links

```text
cp -al 'H/Bram Ostrander/Clockwork Almanac/Book 1 - The Brass Sparrow' 'P/Shared with me/…/Book 1 - The Brass Sparrow'
ln -s  'H/…/Book 2 - Winding the Sun' 'P/Shared with me/…/Book 2 - Winding the Sun'
(rescan P, rescan H, rescan P)

The Brass Sparrow: in P after rescans: True; new book id: True; original in H: status 200, library H, path unchanged True
Winding the Sun:   in P after rescans: True; new book id: True; original in H: status 200, library H, path unchanged True
admin  GET  /api/v1/libraries/H/book                                  -> 200  6: … The Brass Sparrow, … Winding the Sun
```

Both links became new Books in P and the originals stayed in H. With P assigned and no restriction, every route
opened the hard-linked Book, OPDS included, and the original stayed closed:

```text
trial-reader   GET    /api/v1/books/<linked The Brass Sparrow>/content  -> 200  15629 bytes application/epub+zip
trial-reader   GET    /api/v1/books/<linked The Brass Sparrow>/download -> 200  15629 bytes application/octet-stream
trial-opds     GET    /api/v1/opds/<linked The Brass Sparrow>/download  -> 200  15629 bytes application/octet-stream
trial-reader   GET    /api/v1/books/<original H Book>                   -> 403
```

The Book behind a symbolic link opened in the reader routes but could not be downloaded:

```text
trial-reader   GET    /api/v1/books/<linked Winding the Sun>/content    -> 200  14892 bytes application/epub+zip
trial-reader   GET    /api/v1/books/<linked Winding the Sun>/download   -> 500
trial-opds     GET    /api/v1/opds/<linked Winding the Sun>/download    -> 500
```

Un-sharing by removing the hard link and rescanning deletes the Book and the Reader's progress with it. A new link is
a new Book:

```text
(the Reader is at 50%; rm the link; rescan P)
trial-reader   GET    /api/v1/books/<linked Book>                     -> 404
admin          GET    /api/v1/books/<original H Book>/content         -> 200  15629 bytes application/epub+zip
(cp -al again; rescan P)
in P again: True; same book id as before: False
trial-reader   GET    /api/v1/books/<relinked Book>                   -> 200  progress None
```

### Failure modes the product must handle

With hard links:

- Something must create and remove links with write access to the library folders, on one file system, and ask
  Grimmory to rescan. The hub has no such access today.
- BookBridge's view of the library folder holds a second file with the same name.
- Un-sharing deletes the Reader's progress on the Book. A Reader who was part-way through finds the Book gone, and
  starts from the beginning if it is Shared again.
- A Shared Book is a second Book in Grimmory, so the hub's catalogue sees two copies, and its details are edited
  separately.
- A file replaced in H gets a new inode and the link keeps the old file.
- If Grimmory is set to write metadata into files, an edit to either copy changes the one file both names point to.
  Not tested.
- A Shared Series is one link per Book, and each new Book in it needs its own.

With `ALLOW_ONLY` by tag, if the household accepts the listings:

- Every Book in the Reader's Personal library needs an allowed tag first, or it vanishes.
- A newly arrived Book is refused until tagged.
- A Reader with one Shared Book from H can list and search every title in H through the app API, the library
  listing and the OPDS Series and author feeds.
- A client on the app API shows Books that then refuse to open.

## Grimmory 3.5.1, part two: workarounds for one Book

The first pass ended with no way to share one Book. The second, `trial/grimmory_share_trial.py`, tried three
workarounds and then the routes the first pass had not called. `trial-reader` has download, OPDS and KOReader sync
permission and no Kobo sync permission. `trial-koreader` is that user's KOReader sync login, used as an e-reader
would use it. `hub-reader` is the hub's Service account, assigned P and H. *Ember Ledger* is the H Book to share,
*Clockwork Almanac* the H Series, and *The Brass Sparrow* an H Book that is not Shared.

Who can write to the library folder decides what is possible without new access:

```text
who mounts the library folder: grimmory /books read-write; bookbridge /books read-only; hub no mount
```

### A Share library

Grimmory accepts a library whose folder lies inside another library's folder. The Admin makes one library for the
Book's folder and one for the Series' folder, through the API, and Grimmory scans them:

```text
admin  POST  /api/v1/libraries {name: 'trial share: Ember Ledger',
             paths: ['H/Marrow Quill/The Lantern Circuit/Book 1 - Ember Ledger']}        -> 200
admin  POST  /api/v1/libraries {name: 'trial share: Clockwork Almanac',
             paths: ['H/Bram Ostrander/Clockwork Almanac']}                              -> 200
admin  GET   /api/v1/libraries/<share: Ember Ledger>/book                                -> 200  1: Ember Ledger
admin  GET   /api/v1/libraries/<share: Clockwork Almanac>/book                           -> 200  2: The Brass Sparrow, Winding the Sun
admin  GET   /api/v1/libraries/H/book                                                    -> 200  6: A Field Guide to Quiet Machines, Ember Ledger, …

the Shared Book is a new Book record: True; same file path as the H Book: True
the library folder after both libraries were scanned: 12 EPUB files, 312 KiB (before: 12 EPUB files, 312 KiB)
trial-reader   GET    /api/v1/books/<Shared Book> before it is Shared -> 403
```

No file is copied and no link is made. The Shared Book is a second record of the file that H already holds.

**Sharing one Book** is assigning its Share library: `assignedLibraries: [P, share: Ember Ledger]`. Every listing
shows the Reader's own Books and the one Shared Book:

```text
trial-reader   GET    /api/v1/libraries                               -> 200  ["Reader One's ebooks", 'trial share: Ember Ledger']
trial-reader   GET    /api/v1/books                                   -> 200  7: A Map of Warm Rooms, Cinnamon Ash, Ember Ledger, …
trial-reader   GET    /api/v1/libraries/H/book                        -> 403
trial-reader   GET    /api/v1/app/books?size=100                      -> 200  7: (the same)
trial-reader   GET    /api/v1/app/books/search?q=ember                -> 200  1: Ember Ledger
trial-reader   GET    /api/v1/app/series                              -> 200  ['Saffron Gate:3', 'Starling Road:2',
                                                                              "The Cartographer's Apprentice:1", 'The Lantern Circuit:1']
trial-reader   GET    /api/v1/app/authors                             -> 200  ['Lysa Thorne', 'Marrow Quill', 'Mira Dunmore', 'Pell Arden']
trial-opds     GET    /api/v1/opds/catalog                            -> 200  7: (the same)
trial-opds     GET    /api/v1/opds/series                             -> 200  4: Saffron Gate, Starling Road, …, The Lantern Circuit
trial-opds     GET    /api/v1/opds/libraries                          -> 200  2: Reader One's ebooks, trial share: Ember Ledger
```

The Series holds three Books in H; the Reader sees it with the one that is Shared. The Shared Book opens on every
route, and the same file asked for through its record in H is refused, as is every other H Book and a Book in a
Share library the Reader is not assigned:

```text
trial-reader   GET    /api/v1/books/<Shared Book>/content             -> 200  14654 bytes application/epub+zip
trial-reader   GET    /api/v1/books/<Shared Book>/download            -> 200  14654 bytes application/octet-stream
trial-reader   GET    /api/v1/epub/<Shared Book>/file/OEBPS/chapter-1.xhtml -> 200  4788 bytes application/xhtml+xml
trial-reader   GET    /api/v1/media/book/<Shared Book>/cover          -> 200  15418 bytes image/jpeg
trial-opds     GET    /api/v1/opds/<Shared Book>/download             -> 200  14654 bytes application/octet-stream

trial-reader   GET    /api/v1/books/<H record of the same Book>       -> 403
trial-reader   GET    /api/v1/app/books/<H record of the same Book>   -> 403
trial-reader   GET    /api/v1/books/batch?ids=<H record of the same Book> -> 200  0
trial-reader   GET    /api/v1/books/<H record of the same Book>/content -> 403
trial-reader   GET    /api/v1/books/<H record of the same Book>/download -> 403
trial-reader   GET    /api/v1/epub/<H record of the same Book>/info   -> 403
trial-reader   GET    /api/v1/media/book/<H record of the same Book>/cover -> 403
trial-opds     GET    /api/v1/opds/<H record of the same Book>/download -> 403
trial-reader   GET    /api/v1/books/<unshared H Book>/content         -> 403
trial-opds     GET    /api/v1/opds/<unshared H Book>/download         -> 403
trial-reader   GET    /api/v1/books/<Book in the other Share library>/content -> 403
```

The one write the first pass found still goes through for a Book the Reader cannot open, and still returns nothing
(`POST /api/v1/books/progress` answered 204).

**Sharing a Series** is assigning the library made of the Series' folder. A Book that arrives in that folder later
is Shared once both libraries have been rescanned, and not before:

```text
trial-reader   GET    /api/v1/books                                   -> 200  9: …, The Brass Sparrow, …, Winding the Sun
(a new Book of the Series is put in H's folder)
trial-reader   GET    /api/v1/books                                   -> 200  9 Books before any rescan; the new Book listed: False
(PUT /api/v1/libraries/H/refresh, PUT /api/v1/libraries/<share: Clockwork Almanac>/refresh)
trial-reader   GET    /api/v1/books                                   -> 200  10: A Late Escapement, …
trial-reader   GET    /api/v1/books/<new Shared Series Book>/content  -> 200  16437 bytes application/epub+zip
trial-reader   GET    /api/v1/books/<H record of the new Book>/content -> 403
```

**Each Reader keeps their own position.** A second Reader, assigned P, H and the same Share library, reads the
Shared Book and the H record of the same Book:

```text
trial-reader   POST   /api/v1/books/progress 50% bookId=<Shared Book>               -> 204
trial-reader-b POST   /api/v1/books/progress 20% bookId=<Shared Book>               -> 204
trial-reader-b POST   /api/v1/books/progress 80% bookId=<H record of the same Book> -> 204
trial-reader   GET    /api/v1/app/books/<Shared Book>/progress                      -> 200  web reader 50.0%, KOReader 0.5
trial-reader-b GET    /api/v1/app/books/<Shared Book>/progress                      -> 200  web reader 20.0%, KOReader None
trial-reader-b GET    /api/v1/app/books/<H record of the same Book>/progress        -> 200  web reader 80.0%, KOReader None
hub-reader     GET    /api/v1/app/books/<H record of the same Book>/progress        -> 200  web reader None%, KOReader None
```

`trial-reader` has Grimmory's "sync with the web reader" switched on for their KOReader login, so a position saved
in the web reader is offered to their e-reader as well.

**Rescans** of H, the Share library and H again left both records where they were, with the Reader's position:

```text
Share library holds 1 Book; same Book record: True; H record: status 200, library H, path unchanged True
trial-reader   GET    /api/v1/app/books/<Shared Book>/progress        -> 200  web reader 50.0%, KOReader 0.5
```

**A details edit** on one record does not reach the other while Grimmory keeps details in its database, which is the
default:

```text
admin  PUT  /api/v1/books/bulk-edit-metadata tags=[trial-edit] (the H record)            -> 204
admin  PUT  /api/v1/books/<Shared Book>/metadata subtitle='trial subtitle'               -> 200
admin  GET  /api/v1/books/<H record of the same Book>                 -> 200  tags ['trial-edit'] subtitle None
admin  GET  /api/v1/books/<Shared Book>                               -> 200  tags [] subtitle 'trial subtitle'
the file is unchanged: True
```

With Grimmory set to write details into EPUB files, an edit to the Shared record rewrote the household's file. The H
record kept its old details, through a rescan too:

```text
admin  PUT  /api/v1/settings METADATA_PERSISTENCE_SETTINGS saveToOriginalFile.epub=true  -> 200
admin  PUT  /api/v1/books/<new Shared Series Book>/metadata title=… (edited)             -> 200
the one file both records point to was rewritten: True
admin  GET  /api/v1/books/<H record of the new Book> after a rescan of H -> 200  title 'A Late Escapement'
```

**Un-sharing** is taking the Share library away from the Reader. The Book closes at once on every route, the other
Reader is not touched, and the position is there when the Book is Shared again:

```text
(the Reader is at 50%; admin: assignedLibraries without the Share library)
trial-reader   GET    /api/v1/books                                   -> 200  9: (no Ember Ledger)
trial-reader   GET    /api/v1/books/<Book>                            -> 403
trial-reader   GET    /api/v1/books/<Book>/content                    -> 403
trial-reader   GET    /api/v1/books/<Book>/download                   -> 403
trial-reader   GET    /api/v1/epub/<Book>/file/OEBPS/chapter-1.xhtml  -> 403
trial-reader   GET    /api/v1/media/book/<Book>/cover                 -> 403
trial-reader   GET    /api/v1/app/books/<Book>/progress               -> 403
trial-reader   GET    /api/v1/app/books/continue-reading              -> 200  0
trial-opds     GET    /api/v1/opds/<Book>/download                    -> 403
trial-reader-b GET    /api/v1/app/books/<Shared Book, as the other Reader>/progress -> 200  web reader 20.0%, KOReader None
(admin assigns the Share library again)
trial-reader   GET    /api/v1/app/books/<Shared Book>/progress        -> 200  web reader 50.0%, KOReader 0.5
```

**Deleting.** Deleting a Share library removes its records and every Reader's position on them, and leaves the file.
Deleting a Shared Book's record with Grimmory's own delete removes the file from disk, and the record in H is left
pointing at nothing:

```text
admin  DELETE /api/v1/books?ids=<new Shared Series Book>              -> 200  {"deleted": [<id>], "failedFileDeletions": []}
the file in H after that delete: 0 file(s)
admin  GET    /api/v1/books/<H record of the new Book>/content        -> 404

admin  DELETE /api/v1/libraries/<share: Ember Ledger>                 -> 204
the file in H after the Share library is deleted: 1 file(s)
admin  GET    /api/v1/books/<H record of the same Book>/content       -> 200  14654 bytes application/epub+zip
trial-reader   GET    /api/v1/books/<Shared Book>                     -> 404
(the Share library is made again)
made again: same Book record as before: False
trial-reader   GET    /api/v1/app/books/<Shared Book, made again>/progress -> 200  web reader None%, KOReader None
```

**KOReader sync inside Grimmory** names a Book by a hash of its file, and two records of one file share that hash.
Grimmory attached every e-reader position for the hash to the Shared record, the one made last, for a Reader who
could not open that record too. Here the second Reader has P and H only:

```text
trial-koreader   PUT  /api/koreader/syncs/progress 60% document=<hash of the file> -> 200
trial-koreader   GET  /api/koreader/syncs/progress/<hash of the file>              -> 200  percentage 0.6
trial-koreader-b PUT  /api/koreader/syncs/progress 30% document=<hash of the file> -> 200
trial-koreader-b GET  /api/koreader/syncs/progress/<hash of the file>              -> 200  percentage 0.3
trial-reader     GET  /api/v1/app/books/<Shared Book>/progress                     -> 200  web reader 60.0%, KOReader 0.6
trial-reader-b   GET  /api/v1/app/books/<H record of the same Book>/progress       -> 200  web reader 80.0%, KOReader None
```

The Reader the Book is Shared with gets the e-reader position in the web reader. A Reader who reads the same Book
through H gets it back on their e-reader and never in the web reader. The deployment's e-readers sync with
BookBridge, not with Grimmory, so this route is not in their path.

**What the hub and BookBridge are given.** The hub's Service account is not assigned the Share libraries, so its
catalogue holds each Book once. BookBridge signs in to Grimmory as each Reader and is given what that Reader can
open. Its view of the library folder has no new file:

```text
hub-reader     GET    /api/v1/books/page?size=100                     -> 200  13: (H and P, and the Book that arrived; each title once)
trial-reader   GET    /api/v1/books/page?size=100                     -> 200  10: (P, Ember Ledger and the Shared Series)
trial-reader-b GET    /api/v1/books/page?size=100                     -> 200  14 Books, 2 named 'Ember Ledger',
                                                                              file names ['Ember Ledger - Marrow Quill.epub']
BookBridge's read-only view of the library folder: 13 EPUB files (before the trial: 12; the Book that arrived is one file)
```

A Reader who is assigned both H and a Share library of an H Book is given that Book twice under one file name.
BookBridge 7.14.0 files Grimmory's Books by file name (read in its code, not run here), so it would keep one of the
two.

#### What a Share library costs

- One more library in Grimmory for each Book or Series that is Shared. Admins see them all, and see each Shared Book
  twice, in Grimmory's own pages.
- The unit is a folder. A Book can be Shared alone only if its folder holds that Book and nothing else.
- Grimmory's own delete on a Shared Book deletes the household's file. Nothing may delete a Book in a Share library;
  un-sharing is taking the library away.
- Deleting a Share library deletes every Reader's position on its Books. Keep the library while any Reader may
  come back to it.
- A new Book in a Shared Series is Shared only after both libraries are rescanned.
- Details are held twice and edited separately. If Grimmory is set to write details into files, an edit to either
  record rewrites the one file.
- A Reader must not be assigned both H and a Share library of an H Book: they would see the Book twice, and
  Grimmory's KOReader sync and BookBridge would each settle on one record.
- The hub's Service account must not be assigned Share libraries, or its catalogue holds each Shared Book twice.
- Grimmory's "move files to the library's naming pattern" must stay off. Not tested: it would rename files inside H
  from a Share library.
- Making a library and assigning it need Grimmory's admin account, which the hub already holds for Approve.

### The hub as the gate

The Reader keeps their Personal library only, the hub fetches a Shared ebook with the household account and applies
Sharing from its own table. Grimmory serves the household account and refuses the Reader everything, as in the
first pass:

```text
hub-reader     GET    /api/v1/books/<H Book>/content                  -> 200  14654 bytes application/epub+zip
hub-reader     GET    /api/v1/epub/<H Book>/file/OEBPS/chapter-1.xhtml -> 200  4788 bytes application/xhtml+xml
hub-reader     GET    /api/v1/media/book/<H Book>/cover               -> 200  15418 bytes image/jpeg
trial-reader   GET    /api/v1/books/<H Book>                          -> 403
trial-reader   GET    /api/v1/books/<H Book>/content                  -> 403
trial-reader   GET    /api/v1/books/<H Book>/download                 -> 403
trial-reader   GET    /api/v1/epub/<H Book>/file/OEBPS/chapter-1.xhtml -> 403
trial-opds     GET    /api/v1/opds/<H Book>/download                  -> 403
```

The Reader's position has nowhere to live in Grimmory. A write as the Reader is taken and cannot be read back, the
household account holds one position for everybody, and BookBridge, signed in as the Reader, is not given the Book:

```text
trial-reader   POST   /api/v1/books/progress 40% bookId=<H Book>      -> 204
trial-reader   GET    /api/v1/app/books/<H Book>/progress             -> 403
trial-reader   GET    /api/v1/app/books/continue-reading              -> 200  0
hub-reader     GET    /api/v1/app/books/<H Book>/progress             -> 200  web reader None%, KOReader None
trial-koreader PUT    /api/koreader/syncs/progress 42% document=<H Book hash> -> 200
trial-koreader GET    /api/koreader/syncs/progress/<H Book hash>      -> 200  percentage 0.42
trial-reader   GET    /api/v1/books/page?size=100                     -> 200  6: (P only)
trial-reader   GET    /api/v1/books/<H Book>/download                 -> 403
```

Grimmory's KOReader sync takes and returns a position by file hash without asking whether the Reader can open the
Book, so two e-readers of one Reader would agree with each other. Nothing else would: the hub would have to keep the
position itself, carry it to BookBridge itself and serve the file to an e-reader itself, and the only thing standing
between a Reader and the household library would be the hub's own check.

### Hard links, once more

The first pass left open who can make a link and what the hub and BookBridge see. Only the Grimmory container has
the library folder read-write. The hub has no mount, a read-only file system and no capabilities. A copy that shares
blocks instead of a hard link was refused by the test stack's file system:

```text
cp --reflink=always: failed to clone … Not supported
hub-reader     GET    /api/v1/books/page?size=100                     -> 200  14 Books, 2 named 'The Brass Sparrow'
BookBridge's read-only view of the library folder: 13 EPUB files (before the trial: 12)
admin  PUT    /api/v1/books/bulk-edit-metadata tags=[trial-edit] (the original)  -> 204
admin  GET    /api/v1/books/<linked Book>                             -> 200  tags []
admin  DELETE /api/v1/books?ids=<linked Book>                         -> 200  {"deleted": [<id>], "failedFileDeletions": []}
files in the original folder: 1; names the file has: 1
admin  GET    /api/v1/books/<original H Book>/content                 -> 200  16268 bytes application/epub+zip
```

Deleting the linked Book in Grimmory removes the link and leaves the original, which is the one thing hard links do
better than a Share library. Against that, the link sits in the Personal library, which the hub's Service account
reads, so the hub's catalogue holds the Book twice; BookBridge sees a second file; and un-sharing deletes the
Reader's position.

### Routes the first pass did not call

**Kobo sync and the Komga API** were tried on Grimmory 3.5.1 and library assignment was not shown to hold on
either. Both are off unless switched on: the Kobo sync permission for each user, the Komga API for the server. They
must stay off for every Reader. The requests and answers were sent to Grimmory's maintainers as private reports and
are not printed here, and the trial script no longer makes them.

**A Reader's own shelf** takes a Book by identifier and then lists its details. It opened nothing:

```text
trial-reader   POST   /api/v1/books/shelves (adding the unshared H Book) -> 200  1: The Brass Sparrow
trial-reader   GET    /api/v1/shelves/<own shelf>/books               -> 200  1: The Brass Sparrow
trial-reader   GET    /api/v1/books/<unshared H Book>/content         -> 403
```

**A public magic shelf** shows each user the Books they can already open. It shares nothing:

```text
admin          GET    /api/v1/app/shelves/magic/<id>/books            -> 200  3: Ember Ledger, Glass Tide, The Salt Orchard
trial-reader   GET    /api/v1/app/shelves/magic/<id>/books            -> 200  1: Ember Ledger
```

## Not verified

- BookBridge linked to Grimmory. The test stack leaves it unlinked, so what it does with a Shared Book was read from
  the routes it calls and from its code, not seen.
- A Share library with Grimmory's folder watching on, and whether it then picks up a new Book without a rescan.
- A Share library while Grimmory moves files to a library's naming pattern, and with Bookdrop importing into H.
- How many libraries Grimmory handles well. The trial made two.
- A Share library on the deployment's storage. The test stack keeps every library on one volume.
- Grimmory's Kobo sync with a real device, and email-to-device.
- Grimmory OPDS search. `search.opds?q=tide` returned no entries in every state, including for a Book the user
  could open, so it shows nothing about enforcement.
- Audiobookshelf's socket events, RSS feeds, public share links (`/api/share/mediaitem`, made by an admin) and what
  the mobile apps keep after a Book they downloaded is un-shared.
- Whether Audiobookshelf's folder watcher picks up a new link without a scan being asked for. Every step asked for
  one.
- Hard links across file systems, and how the deployment's storage lays its folders out.
- Sign-in through OIDC. Every user in the trial used a local password.
- Audiobookshelf's "embed metadata" tool run on a hard-linked file, which would rewrite the file both names share.
