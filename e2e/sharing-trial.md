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
```

In the evidence below, **P** is the library that plays the Reader's Personal library (Reader One's audiobooks or
ebooks) and **H** is the other library (Household). Two H Books of one Series, *Ember Ledger* and *Glass Tide*, are
the Books to share. *The Brass Sparrow* is an H Book that is never Shared by tag. Lines are copied from the
transcripts and trimmed; identifiers are replaced by `<…>`.

## Recommendation

| Service | (a) Personal library | (c) whole library | (b) chosen Books or Series |
|---|---|---|---|
| Audiobookshelf | `librariesAccessible` | `librariesAccessible` | **Tag allow-list**, with every Book the Reader may open carrying an allowed tag |
| Grimmory | library assignment | library assignment | **No candidate satisfies (b).** Least bad: a hard link of the Book folder into the Reader's Personal library |

**Audiobookshelf.** Library access does (a) and (c) and held on every route tried. For (b), the per-user tag
allow-list held on details, playback, file, download, search, Series, authors and personalized shelves. It needs no
file access and keeps the Reader's progress through un-sharing and sharing again. It has three costs the product must
carry: every Book in the Reader's own library must carry an allowed tag or it disappears; a newly arrived Book is
invisible until tagged; and some metadata of Books that are not Shared still shows (Series and author names in the
library's filter data, a collection's contents, and any Book added to a playlist by identifier).

**Grimmory.** Library assignment does (a) and (c) and held on every route tried, OPDS included. For (b), content
restrictions block the file, text, cover and download routes but not the listings of the `/api/v1/app/` API, of
`/api/v1/libraries/{id}/book`, of `/api/v1/books/batch` or of the OPDS Series and author feeds. A Reader with one
Shared Book from H can list and search the title of every Book in H. That fails the requirement. A hard link of the
Book folder into the Personal library is enforced by library assignment alone and leaked nothing, but it needs
something with write access to the library folders, and un-sharing deletes the Reader's progress on that Book. If the
household accepts that every title in the other library can be listed, `ALLOW_ONLY` by tag is the option that works
through the API alone.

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
| Public magic shelf | | Not verified | | | | |
| Hard link of the Book folder into P | Yes | Yes, enforced by library assignment | Yes (assignment) | Remove the link and rescan: the Book and the Reader's progress on it are deleted. A new link is a new Book with no progress | The link is a separate Book. The original is untouched | None found |
| Symbolic link to the Book folder | | Reads in the browser, but download fails with 500 | | | Original untouched | None found |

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

With hard links, the least bad option for (b):

- Something must create and remove links with write access to the library folders, on one file system, and ask
  Grimmory to rescan. The hub has no such access today.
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

## Not verified

- Grimmory's Kobo and KOReader sync routes, the Komga-compatible API and email-to-device. None was called.
- Grimmory public magic shelves. The trial's rule matched nothing even for the admin, so the result says nothing.
- Grimmory OPDS search. `search.opds?q=tide` returned no entries in every state, including for a Book the user
  could open, so it shows nothing about enforcement.
- Audiobookshelf's socket events, RSS feeds, public share links (`/api/share/mediaitem`, made by an admin) and what
  the mobile apps keep after a Book they downloaded is un-shared.
- Whether Audiobookshelf's folder watcher picks up a new link without a scan being asked for. Every step asked for
  one.
- Hard links across file systems, and how the deployment's storage lays its folders out.
- Sign-in through OIDC. Every user in the trial used a local password.
- Audiobookshelf's "embed metadata" tool run on a hard-linked file, which would rewrite the file both names share.
