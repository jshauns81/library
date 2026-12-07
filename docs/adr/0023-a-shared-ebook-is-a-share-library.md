# A Shared ebook is a Share library in Grimmory

**Status:** Accepted. Built, not released. The household library is every library an Admin marked as the household's on
the Sharing page; nothing is Shared from a library that is not marked. Grimmory refuses a user with no library, so a
Reader with nothing Shared is assigned one empty library the hub keeps for that.

Grimmory opens Books by library and by nothing smaller: its tag restrictions leave every title in the library
listed. To share one Book or one Series the hub makes a Share library, a Grimmory library whose only folder is that
Book's or that Series' folder inside the household library, and assigns it to the Reader. Grimmory scans it into
second records of the same files, so nothing is copied or linked and the hub needs no access to the library folders.
The Reader opens those Books and nothing else on every route the [sharing trial](../../e2e/sharing-trial.md) tried,
OPDS included, keeps their own position, and so stays inside [ADR 0020](0020-the-hub-acts-as-the-reader.md) and
[ADR 0021](0021-an-installable-web-app-with-its-own-player-and-reader.md): the hub still acts as the Reader, and
BookBridge is given the Book when it signs in as them.

Un-sharing takes the library away from the Reader and keeps it, because deleting a Share library deletes every
Reader's position on its Books. The hub's own Service account is never assigned one, so the catalogue holds each Book
once. No Reader gets Grimmory's Kobo sync permission, and the Komga API stays off: library assignment
was not shown to hold on either, and what the trial found is with Grimmory's maintainers.

## Considered options

- **The hub as the gate.** The Reader keeps only their Personal library and the hub fetches the file with a
  household account. Grimmory then holds no record of the Book for the Reader, so the position has nowhere to live,
  BookBridge and e-readers never see the Book, and one fault in the hub's check opens the whole household library.
- **Hard links into the Personal library.** They hold, but something must write to the library folders, the hub's
  catalogue and BookBridge see the Book twice, and un-sharing deletes the Reader's position.
- **The hub as the gate for the app, and a link only for an e-reader.** Two mechanisms and two places a position can
  be, for no gain over one Share library.
- **Tag restrictions, shelves and magic shelves.** Restrictions leak every title in the library; shelves and magic
  shelves open nothing.

## Consequences

- Deleting a Shared Book with Grimmory's own delete removes the household's file. The hub never deletes a Book in a
  Share library, and an Admin tidying Grimmory by hand must not either.
- A Book can be Shared alone only if its folder holds nothing else. A new Book in a Shared Series is Shared once the
  hub has asked Grimmory to rescan both libraries.
- Grimmory holds one library for each Book or Series ever Shared, and Admins see those Books twice in Grimmory's own
  pages. Details are edited separately on each record; if Grimmory is ever set to write details into files, either
  edit rewrites the one file.
- A Reader who has the whole household library is never also given a Share library of one of its Books.
- Sharing uses Grimmory's admin account, which the hub already holds for Approve
  ([ADR 0019](0019-readers-ask-to-join.md)).
- BookBridge has not been run against a Share library. That is checked on the test stack before Sharing ships.
