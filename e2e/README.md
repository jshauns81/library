# End-to-end test stack

A self-contained copy of the book stack for testing Book Hoard on one machine. It runs the Service images pinned in
[`stack/compose.yaml`](../stack/compose.yaml) (Audiobookshelf, Grimmory with MariaDB, BookBridge) beside a hub built
from [`hub/`](../hub), fills them with synthetic Books and lets you open Home as each seeded Reader.

**Test only.** The sign-on stand-in signs anyone in as any Reader with no password. Every port binds to loopback.
Never deploy this directory, and never point it at a real library.

## What it starts

Compose project `bookhoard-e2e`, with its own networks and named volumes, so it cannot collide with another stack.

| Port (loopback) | What |
|---|---|
| 18101 | Book Hoard as `admin-reader`, an Admin |
| 18102 | Book Hoard as `reader-one`, the existing Reader with accounts and progress in both Services |
| 18103 | Book Hoard as `reader-two`, signed in but with no Service accounts until the pictures are taken |
| 18104 | Book Hoard as `young-reader`, signed in but not a Reader yet: the page offers Ask to join |
| 18105 | Book Hoard as `new-reader`, whom `up.sh` has Approved, with an ebook and an audiobook Shared |
| 18110 | The stand-in for the sign-on's admin API |
| 18378 | Audiobookshelf 2.38.0 |
| 18060 | Grimmory 3.5.1 |
| 18081 | BookBridge 7.15.0 |

Set `E2E_ADMIN_PORT`, `E2E_READER_ONE_PORT`, `E2E_READER_TWO_PORT`, `E2E_YOUNG_READER_PORT`, `E2E_NEW_READER_PORT`,
`E2E_SSO_ADMIN_PORT`, `E2E_ABS_PORT`, `E2E_GRIMMORY_PORT` or `E2E_BRIDGE_PORT` to move a port.

Not started: LazyLibrarian, Hardcover, Ollama, Syncthing. The hub runs without them. Without Hardcover it has no
Series data, so Home shows the Books a Reader is part-way through and no Series shelves. The hub's Hardcover address
is fixed in the code, so a stand-in cannot be configured from the environment.

BookBridge starts healthy after its first-run setup, which the seed completes. The seed gives it the addresses of
Audiobookshelf and Grimmory and no login of its own for either, so it reaches them only as a Reader the hub has set
up, with that Reader's logins. Without the addresses BookBridge keeps a Reader's logins and does nothing with them.
Transcription never runs: there are no models. The seed also switches on two things the hub uses: remote auth by the `X-authentik-username` header, and the admin API
(`ADMIN_API_TOKEN`). Remote auth trusts every address on the stack's own network, because the hub's address changes
each time its container is made. That includes the loopback port, so on this machine a request to port 18081 with
that header is that BookBridge reader. Test only.

Grimmory runs with `API_DOCS_ENABLED=true` here (the deployment has it off) so the sharing trial can read the API
description at `/api/openapi.json`.

## Run it

Needs Docker with Compose v2, `ffmpeg` with the `flite` and `drawtext` filters, Python 3.10 or newer, `curl`, and
the DejaVu fonts.

```sh
e2e/up.sh                # start the Services, seed them, build and start the hub, then run household.py
e2e/seed.py              # seed again; changes nothing that is already there
e2e/household.py         # mark the household libraries, Approve new-reader, Share two Books; safe to run again
e2e/shots.sh             # screenshots in Chromium and WebKit, into e2e/out/
e2e/down.sh              # stop; keeps volumes and credentials
e2e/down.sh --volumes    # stop and delete volumes, credentials and synthetic Books
```

`up.sh` prints the hub's startup line. Expect `sources="abs, grimmory, bridge"` and `trusted_proxies=restricted`.

## The sign-on stand-in

[`sso/nginx.conf`](sso/nginx.conf) replaces the single sign-on proxy. It listens on one port per Reader and adds
`X-authentik-username`, `-name`, `-email` and `-groups` for that Reader to every request. It is the only address
the hub trusts (`HUB_TRUSTED_PROXIES`); the hub publishes no port, and a request from any other container gets 403.
`admin-reader` is in the group `e2e admins`, which the generated hub environment names as `HUB_ADMIN_GROUP`.

It is unsafe by design. It has no login, so reaching a port is being that Reader.

[`sso/admin.py`](sso/admin.py) stands in for the sign-on's admin API, which the hub asks about Join requests. It is
a standard-library server that keeps six invented people and two groups (`readers`, `e2e admins`) in a file on the
`sso-admin` volume. Four are the Readers above. The other two, `new-reader` and `early-reader`, are as the sign-on's
public page leaves a person who asked to join and confirmed their address: not active, filed under `book-hoard/join`,
in no group, with the attribute `book_hoard_join` set to `confirmed`. `early-reader` has no port: they are never
signed in, and their Join request is left standing. It answers the calls the hub makes, in the sign-on's shapes:

| Call | Answer |
|---|---|
| `GET /api/v3/core/users/?is_active=false&path=book-hoard/join&attributes={"book_hoard_join":"confirmed"}` | 200 `{"pagination":{…},"results":[{"pk":8,"username":"new-reader","name","email","is_active":false,"path","attributes","groups":[…],…},…]}` |
| `GET /api/v3/core/groups/?name=readers` | 200 `{"pagination":{…},"results":[{"pk":"<uuid>","num_pk":1,"name":"readers","users":[4,5,6,7],…}]}` |
| `PATCH /api/v3/core/users/{pk}/` with `{"is_active":true}` or `{"is_active":false}` | 200, the person. Approve switches the sign-in on as its last step; Decline after a stopped Approve switches it off before it removes the person |
| `POST /api/v3/core/groups/{uuid}/add_user/` with `{"pk":8}` | 204, no body |
| `DELETE /api/v3/core/users/{pk}/` | 204, no body |

Every call needs `Authorization: Bearer <E2E_SSO_ADMIN_TOKEN>`; without it the answer is 403 with a `detail`. A
person or group that is not there answers 404, and so does a path with no closing slash. The stand-in signs nobody
in: Approving `new-reader` changes its file, and port 18105 is `new-reader` before and after. Two routes exist only
here. `GET /-/health/live/` needs no token. `POST /e2e/reset/` puts the six people back as seeded, so a Join
request can be Approved or Declined again:

```sh
token=$(grep '^E2E_SSO_ADMIN_TOKEN=' e2e/.generated/credentials.env | cut -d= -f2)
curl -s -H "Authorization: Bearer $token" 'http://127.0.0.1:18110/api/v3/core/users/?is_active=false'
curl -s -X POST -H "Authorization: Bearer $token" http://127.0.0.1:18110/e2e/reset/
```

The sign-on's public Join page, its mailed link and its bot check cannot run here. Only the hub's calls are tried.

## What the seed makes

[`content.py`](content.py) invents every title, author and Series and makes the files at seed time; no binary is
committed. Audiobooks are three one-minute chapters of a synthetic voice naming the chapter over a quiet tone, with
title, author, Series and sequence tags and a cover. Some are a single `.m4b` with chapter markers, some are one
`.mp3` per chapter and one is one `.m4a` per chapter. Ebooks are EPUB 3 files of filler prose with Series metadata.

Two household Books are there to try the app's reader:

| Book | Held as | What it tries |
|---|---|---|
| The Understairs Atlas, by Juno Pellham | one EPUB, four chapters | A contents list nested three deep, ending at a place inside chapter 2. Chapter 1 has a picture (`images/plate.png`), a link to `chapter-2.xhtml#lamp`, a link to `https://example.org/…`, a `<script>`, an `onclick` and an inline `style`. Each line says what it tries |
| Notes on a Paper Engine, by Aldous Renn | one two-page PDF, no EPUB | A Book the app's reader does not open. Grimmory lists it with `bookType` `PDF` |

Grimmory 3.5.1 takes a nested contents list from an EPUB's `toc.ncx`, which only The Understairs Atlas carries. For
the other ebooks, which hold the EPUB 3 list alone, it answers one flat entry for each chapter.

[`seed.py`](seed.py) then uses each Service's own API:

- **Audiobookshelf**: the `root` account, three libraries (Household audiobooks with 12 Books, Admin Reader's
  audiobooks with 4, Reader One's audiobooks with 13, 12 of them across three Series), the users `admin-reader` (admin) and
  `reader-one` (who opens only their own library), listening progress for both, and an API key for the hub. Also the
  user `early-reader`, an account from before the hub with a password nobody keeps. Their Join request waits in the
  sign-on stand-in, so the Readers page shows a request whose name a Service already carries, and Approve stops at
  "Audiobookshelf user" with a button that names the account: Link early-reader.
- **Grimmory**: the admin `e2e-admin`, two libraries (Household ebooks with 8 Books, Reader One's ebooks with 6),
  the hub's Service account `hub-reader` and the local user `reader-one` with one ebook part-read.
- **BookBridge**: first-run setup, remote auth and the admin API. Its only account is the admin `e2e-admin`.
- **Personal library roots**: the empty folders `/books/readers` (Grimmory) and `/audiobooks/readers`
  (Audiobookshelf). The hub makes a Personal library at `<root>/<reader>` when an Admin Approves a Join request.
  Audiobookshelf makes a library's missing folder itself. Grimmory 3.5.1 accepts a library on a folder that is not
  there and does not make it, so that folder has to be made by hand:
  `docker exec bookhoard-e2e-grimmory-1 mkdir /books/readers/<reader>`.

`reader-two` and `young-reader` get no Service accounts. They stand for people who join later: each sees the Ask
to join page. `new-reader` gets nothing at all from the seed; they exist only in the sign-on stand-in.

The seed stops there, before the hub exists. Once the hub answers, `up.sh` runs [`household.py`](household.py), which
does through the hub what an Admin does on a new hub, as `admin-reader`:

1. It marks Household audiobooks and Household ebooks as the household's (`POST /share/household` with `source`,
   `library` and `household=1`). The hub Shares nothing from a library that is not marked, so this comes before any
   Share. An Admin does the same on the Sharing page (port 18101, `/share/`).
2. It makes `new-reader`'s Grimmory folder with the command above and Approves their Join request. The steps run in
   this order: Audiobookshelf user; Personal library, audiobooks; Audiobookshelf key; Grimmory user; Personal library,
   ebooks; E-reader sync; BookBridge reader; and last, Sign-in switched on. The script fails if the sign-in is
   switched on before an earlier step is done.
3. It Shares one ebook (Ember Ledger) and one audiobook (Glass Tide) with `new-reader`, with `kind=book`,
   `book=cgrimmory:<id>` or `book=cabs:<id>` and `format` posted to `/share/give`.

Only a Reader the hub has set up can use the app's own reader: the hub opens Grimmory as that Reader, with the login
it made for them. To try an Approve by hand, open the Readers page as `admin-reader` (port 18101, `/readers`) and
Approve `early-reader`, or have `reader-two` ask to join on port 18103 first. Without the Grimmory folder the set-up
stops at "Personal library, ebooks" until the folder is made; then press Try again.

The seed also starts the sign-on's admin stand-in and makes BookBridge again once its token exists, so `e2e/seed.py`
run by hand leaves the stack as `up.sh` does.

Generated files live in `e2e/.generated/`, which Git ignores:

| File | Holds |
|---|---|
| `credentials.env` | random passwords for this stack, each starting `e2e-test-only-`. The seed adds `E2E_BRIDGE_ADMIN_TOKEN` and `E2E_SSO_ADMIN_TOKEN` |
| `hub.env` | the hub's environment: Service URLs, the Audiobookshelf key, the Grimmory Service account, the secret that seals each Reader's key (`HUB_SECRET_KEY`), the trusted proxy address and the admin group, and the settings below |
| `services.json` | the hub's Service tiles, pointing at the loopback ports |
| `media/` | the synthetic Books |

To sign in to a Service by hand, read the password from `credentials.env`. For example, Audiobookshelf's `root`
uses `E2E_ABS_ROOT_PASSWORD` and Grimmory's `e2e-admin` uses `E2E_GRIMMORY_ADMIN_PASSWORD`.

For Join requests, Approve, Sharing and Notices, `hub.env` also holds:

| Setting | Value here |
|---|---|
| `AUTHENTIK_URL`, `AUTHENTIK_TOKEN` | `http://sso-admin:9000` and `E2E_SSO_ADMIN_TOKEN` |
| `HUB_READER_GROUP` | `readers`, the group the sign-on stand-in gives every Reader |
| `HUB_JOIN_PATH` | `book-hoard/join` |
| `HUB_PERSONAL_EBOOK_ROOT`, `HUB_PERSONAL_AUDIO_ROOT` | `/books/readers` and `/audiobooks/readers` |
| `GRIMMORY_ADMIN_USERNAME`, `GRIMMORY_ADMIN_PASSWORD` | `e2e-admin` and `E2E_GRIMMORY_ADMIN_PASSWORD` |
| `BOOKBRIDGE_ADMIN_TOKEN` | `E2E_BRIDGE_ADMIN_TOKEN`, which BookBridge gets as `ADMIN_API_TOKEN` |
| `HUB_PUSH_SUBJECT` | `mailto:book-hoard-e2e@example.org`; no push service is reached from a test browser |

A hub that does not know a setting ignores it.

## Trying Listen

The seed writes `HUB_SECRET_KEY`, so the hub plays audiobooks in its own player as the Reader. Open Home as
`reader-one` (port 18102) and choose Listen on a Book. The first time, the hub makes an Audiobookshelf key named
`book-hoard:reader-one` and keeps it sealed in its database; Audiobookshelf lists it under Settings, API Keys.

| Book in Reader One's library | Held as | What the hub answers |
|---|---|---|
| The Spice Road Door, Ink Before Dawn, The Folded Coast | one `.m4b` | the file itself, relayed from Audiobookshelf |
| Cinnamon Ash, Last Light at the Gate, Murmuration | three `.mp3` files | `joining`, then one joined file kept in the `hub-data` volume under `joined/` |
| The Quiet Ferry | three `.m4a` files | `unsupported`; Listen stays a link to Audiobookshelf |

Home lists only the Books a Reader is part-way through, so the others are reached by their Audiobookshelf item id.
Without a browser:

```sh
hub=http://127.0.0.1:18102                      # reader-one
curl -s $hub/api/listen                         # {"enabled":true,"reader":"reader-one","csrf":"…"}
curl -s $hub/api/case | grep -o '"play":"[^"]*"'            # item ids of the Books on Home
curl -s $hub/api/listen/<item>                  # the Listen manifest: chapters, position, stream
curl -s -H 'Range: bytes=0-999' -o /dev/null -D - "$hub/api/listen/<item>/stream"
curl -s -H "Origin: $hub" -d csrf=<csrf> -d position=30 -d duration=180 -d at=$(date +%s000) -d finished=0 \
  $hub/api/listen/<item>/progress               # moves reader-one's place in Audiobookshelf
```

`reader-two` (port 18103) gets `403 not_ready` once the pictures have left them part-way through set-up. A Household
Book asked for as `reader-one` answers 404, as Audiobookshelf does not let that Reader open it.

## Screenshots

`shots.sh` runs [`shots.js`](shots.js) inside the pinned Playwright image, which carries the system libraries WebKit
needs. For each Reader it loads Home at phone size (390x844, touch) and desktop size (1440x900), in light and dark,
in Chromium and in WebKit. It fails on a console error, a script error, or a request that fails or answers 400 or
above. Pictures land in `e2e/out/<browser>/<reader>-<step>-<size>-<scheme>.png`.

As `reader-one` it also plays a Book in the page and takes the player bar (`bar`), the open sheet (`sheet`), the Book
Saved for offline (`saved`), the kept bookcase with the hub out of reach (`offline`) and the sign-in trial page
(`trial`). With the hub out of reach it plays the Saved Book from its copy, then puts the Reader's place back where
the seed left it. `reader-one` is reached through a relay on loopback port 18192 (`E2E_RELAY_PORT`), and closing the
relay is what puts the hub out of reach. Playwright's own offline switch is not used: in its WebKit, a page that is
"offline" has every request failed before the service worker is asked, so a Saved Book could never answer. Two more
limits of the browsers in the image: Chromium has no AAC decoder, so it plays a Book held as `.mp3` files and WebKit
plays the `.m4b` Book; and WebKit on Linux asks for an audio file whole, with no `Range`, so only Chromium shows the
byte ranges a phone will ask for.

As `admin-reader` it takes the Readers page (`readers`) with `early-reader`'s Join request and the account
Audiobookshelf already holds for that name, the Sharing page (`sharing`), a Book's Share sheet (`share`) and the
Notices (`notices`). For a Reader being set up (`approving`) it has `reader-two` ask to join and Approves them.
Nobody makes their Grimmory folder, so the set-up waits there, with the sign-in not yet switched on, and
`reader-two` stays that way on this stack; their own page is the one a person sees while they wait (`setup`). As
`young-reader` it takes the Ask to join page (`setup`). As `new-reader` (port 18105, `E2E_NEW_READER_PORT`) it takes
Home and the Notices, opens the app's own reader (`reader`), its Contents (`contents`) and Text (`text`) and the Book
Saved for offline (`read-saved`), then removes the Saved copy. That needs `new-reader` Approved with an EPUB Shared,
which `household.py` does; without it a `SKIP` line says they were left out.

```sh
BROWSERS=webkit READERS=reader-one e2e/shots.sh    # one browser, one Reader
PLAYWRIGHT=/path/to/node_modules/playwright-core BROWSERS=chromium node e2e/shots.js   # on the host
```

Admins and `reader-one` are also pictured on the Workshop (`workshop`).

To picture another page, add a function to `steps` in `shots.js` and name it in a Reader's `steps` list. Each step
gets one picture per size, scheme and browser.

One message is ignored: while WebKit takes a picture, Playwright adds a stylesheet of its own and the hub's
`style-src 'self'` policy refuses it. The page does not log that message when it loads.

## Checks that need no stack

CI runs neither this stack nor the browser checks in [`scripts/`](../scripts). Each of these starts a stand-in hub
of its own on a loopback port, serves the real page assets and needs only the pinned Playwright image:

| Script | Drives | Against |
|---|---|---|
| `listen-click-test.js` | the player and Save for offline | `listen-stand-in.js` |
| `read-click-test.js` | the reader and a Saved ebook | `read-stand-in.js` |
| `readers-click-test.js` | the Readers page: Join requests, Approve, Link, Decline | `readers-stand-in.js` |
| `sharing-click-test.js` | the Share sheet and asking for a Book | `sharing-stand-in.js` |
| `notices-click-test.js` | the list of Notices and turning them on for a device | a stand-in inside the script |

```sh
PLAYWRIGHT=/tmp/node_modules/playwright-core BROWSERS=webkit node scripts/read-click-test.js
```

`BROWSERS` is `chromium` (the default) or `webkit`, one browser a run. `bookcase-click-test.js` and `shell-check.js`
take the address of a running hub instead, such as port 18101 here. Run the ones that cover what you changed.

## Checking a running hub

The test stack holds a handful of invented Books, so it cannot show a fault that needs a real library. Two checks
look at a hub that is running for real.

**The hub's own report.** The hub fetches the cover of every Book the household holds, and after each pass writes one
`health` line to its log: how many covers it keeps, how many no source has, how many it could not fetch and why, and
which sources did not answer. An Admin sees the same on the Workshop page and at `/api/health`. After a release:

```sh
docker logs library-hub 2>&1 | scripts/live-check.sh 1.2.3
```

It exits 0 when healthy, 1 with the fault named, and 2 when the hub has started and not reported yet.

**The page as a Reader sees it.** `shots.js` takes the same pictures and makes the same measurements against a
running hub, signed in as one Reader:

```sh
LIVE_URL=https://hub.example.org LIVE_STATE=/private/state.json e2e/shots.sh
```

`LIVE_STATE` is a Playwright storage state holding that Reader's signed-in session. It is a credential: keep it
outside the repository, and use a Reader account made for this check, never a person's own. Pictures go to
`e2e/out/live/`, which Git ignores, and each run prints how many Books facing out show a real cover.

## The sharing trial

[`sharing-trial.md`](sharing-trial.md) records how Audiobookshelf and Grimmory can let a Reader open their Personal
library plus Books Shared from another library. The scripts under [`trial/`](trial) repeat it against this stack.
`grimmory_share_trial.py` is the second pass at Grimmory, which found the Share library
([ADR 0023](../docs/adr/0023-a-shared-ebook-is-a-share-library.md)).
