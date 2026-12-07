# Book Hoard

Book Hoard is the household's front door to a self-hosted book stack. It follows the series the household cares about
and shows where each book in them stands across the services that store, fetch and sync books.

## People

**Reader**:
A household member signed in through the single sign-on, identified by their sign-on username.
_Avoid_: User, account, member

**Admin**:
A Reader in the admin group, who can see acquisition state and act on it.
_Avoid_: Owner, superuser

**Join request**:
A person's request to become a Reader, made on the sign-on's public page and waiting for an Admin.
_Avoid_: Sign-up (as a noun for the record), registration, invite

**Approve**:
An Admin accepting a Join request. It makes the person a Reader and sets them up in every Service.
_Avoid_: Activate, provision (in page text)

**Personal library**:
A Reader's own library: one folder and one library in Grimmory and in Audiobookshelf that hold their own Books. It
starts empty unless the Reader already had one.
_Avoid_: Slice, quota, user library

**Shared**:
A Book, Series or whole library an Admin lets a Reader open. A Book a Reader asked for is Shared with them when it
arrives.
_Avoid_: Granted, visible to

**Share library**:
A Grimmory library whose only folder is one Book's or one Series' folder inside the household library. Assigning it
to a Reader is how that Book or Series is Shared in Grimmory. It holds second records of the same files, never
copies.
_Avoid_: Shared library (that is a whole library that is Shared), link library, mirror

## Services

**Service**:
A separate application Book Hoard connects to, such as Grimmory, Audiobookshelf, BookBridge, LazyLibrarian or Ollama.
_Avoid_: App, backend, upstream (in user-facing text)

**Grimmory**:
The Service that holds and serves the household's ebooks.
_Avoid_: Ebook server, Booklore

**Audiobookshelf**:
The Service that holds and plays audiobooks and records each Reader's listening progress.
_Avoid_: ABS (in user-facing text)

**BookBridge**:
The Service that syncs reading positions between e-readers and Audiobookshelf.
_Avoid_: KOSync bridge, sync server

**LazyLibrarian**:
The Service that finds and downloads wanted books on the seedbox.
_Avoid_: The arr, downloader

**Ollama**:
The optional local Service whose models shortlist Books and propose Matches for Book Hoard.

**Hardcover**:
The external book catalogue that supplies series membership, reading order and book categories.
_Avoid_: Metadata provider

## Books and series

**Book**:
A single work as Hardcover identifies it, independent of how many copies or formats the household holds.
_Avoid_: Title, item, edition

**English Book**:
A Book with an edition whose ISBN belongs to an English-language group, or one with no ISBN yet. Book Hoard shows and
asks for English Books only.
_Avoid_: English title, English edition (when the Book is meant)

**Format**:
The form a Book is held in: ebook or audiobook. Each Book has a separate state per Format.
_Avoid_: Media type, edition

**Series**:
An ordered set of Books that Hardcover groups together.
_Avoid_: Saga, collection, cycle

**Followed series**:
A Series tracked in Book Hoard, either Followed by an Admin or followed automatically when a Reader starts one of its
Books (the most specific Series the Book belongs to). Only Books in Followed series, in progress or On the way are
matched and shown.
_Avoid_: Active series, watched series, subscribed series

**Reading order**:
The order of Books within a Series as Hardcover lists it, normally publication order, with one English Book at each
Position.
_Avoid_: Chronological order, sequence

**Position**:
A Book's place in a Reading order. It may be fractional (3.5) for in-between works.
_Avoid_: Number, index, sequence number

**Novella**:
A shorter work in a Series, including short stories and collections of them, shown smaller and hideable.
_Avoid_: Side story, short

**Omnibus**:
A single Book that bundles several Books of a Series, labelled by the range it covers. It stands in a Reading order
only when none of those Books stands alone or the household holds, wants or reads it. Holding an Omnibus does not
mean holding the Books inside it.
_Avoid_: Compilation, box set, anthology

## Book state

**Owned**:
A Format of a Book that is in the household library. On a Reader's bookcase a Book is here when it is Owned in their
Personal library or Shared with them.
_Avoid_: Have, in library, available

**Saved**:
A Format of a Book kept on a Reader's device by the app, so it opens without a connection.
_Avoid_: Downloaded (the page says Save for offline), cached

**Wanted**:
A Format of a Book that LazyLibrarian has been asked to find.
_Avoid_: Requested, queued

**On the way**:
A Format of a Book that is downloading or moving towards the library.
_Avoid_: In transit, pending, downloading

**Missing**:
A Format of a Book that is neither Owned, Wanted nor On the way.
_Avoid_: Not owned, absent

**Read**:
A Book a Reader has finished, in any Format.
_Avoid_: Finished, completed, done

**Match**:
The link between a Book and a copy held by a Service. Each Match records how it was made.
_Avoid_: Link, mapping, pairing

**Confirmed Match**:
A Match a Reader settled by answering a question. It outranks all other evidence and stays until an Admin undoes it.

**Rejected pairing**:
A Reader's answer that a copy is not a Book. The hub never proposes that pairing again.

**Proposal**:
A candidate Match from the matching rules or the local model. A model Proposal can be accepted automatically when
the model's choice and the hard evidence (author, Series Position, plausible length) agree. Otherwise the hub can ask
the Reader on their Continue card.
_Avoid_: Suggestion, guess

**Proposal log**:
The Admin record of model Proposals, their evidence and their outcomes, including Reader answers and Undo.

## Journey

**Journey**:
A Format of a Book goes from Wanted through Downloading, Syncing and either Bookdrop or Audiobook inbox before it is in the library.
_Avoid_: Pipeline, workflow

**Downloading**:
A Journey stage observed when LazyLibrarian reports a snatched Format.

**Syncing**:
The Journey stage when a Format moves from the seedbox towards Bookdrop or Audiobook inbox.

**In the library**:
The final Journey stage, observed when a Format has a fresh Match in Grimmory or Audiobookshelf.
Use Owned to describe the Format outside the Journey.

**Stuck**:
A Journey whose Format remains Wanted, Downloading or pending in Bookdrop past its wait limit.

**Failed**:
A Journey whose latest download attempt failed or was rejected by LazyLibrarian, or that the Keeper gave up on.

**Keeper**:
The part of Book Hoard that looks after Wanted Formats after each LazyLibrarian poll. It stops LazyLibrarian looking
for an Owned Format, refiles an ebook, gives up on a Journey and wants the next Book of a Followed series.
_Avoid_: Bot, agent, automation

**Refile**:
The Keeper moving a Wanted ebook in LazyLibrarian to the author its download source lists it under, then searching
again.
_Avoid_: Re-author, fix author

**Gave up**:
The Keeper marking a Journey as Failed because the Format stayed Wanted past the Keeper's limit and no route found it.

**Bookdrop**:
The staging folder Grimmory imports ebooks from.
_Avoid_: Inbox (for ebooks), import folder

**Bookdrop queue**:
All files waiting for review in Grimmory's Bookdrop, including files without a Journey.

**Audiobook inbox**:
The staging area new audiobooks pass through before Audiobookshelf.
_Avoid_: Bookdrop (for audiobooks)

## Page

**Bookcase**:
Home. One shelf for each live Series, one for live Books outside a Series, and the pile of finished Books.
_Avoid_: Dashboard, feed

**Find**:
The search on the bookcase's empty shelf. It looks for a Series to visit, or in Book mode for single Books, such as
one outside any Series.
_Avoid_: Lookup, Series search (the older Admin page)

**Live Series**:
A Series with a Book being read, on its way, being looked for or failed, or an unfinished one touched in the last 120 days.

**Continue**:
The home section showing a Reader's own in-progress Books, one card per Book across both Formats, most recently
active first.
_Avoid_: Currently reading, in progress

**Up next**:
The Continue card that replaces a Book once the Reader has Read it, showing the next Book in the same Series.
_Avoid_: Queue, next up

**Arrived**:
A one-time Home notice that a Format of a Book the Reader is reading, or has Up next, is now Owned.
_Avoid_: New, added

**Coming**:
A Home notice, shown near release, that Hardcover lists a new or upcoming Book in a Followed series.
_Avoid_: Upcoming, preorder

**Weave**:
The map on Book and Series pages that draws each Series as a line and each Book as a stop, so Books shared by
several Series show where the lines cross.
_Avoid_: Graph, timeline, universe map

**Next in your series**:
The Admin Home section showing the first Book they have yet to Read in each Followed series.
_Avoid_: Up next, queue

**Needs attention**:
The Admin section listing Journeys, Matches, the Bookdrop queue and Services that need a person to look at them.
_Avoid_: Errors, alerts, problems

**Stale**:
Data from a Service whose last successful refresh is too old or whose last refresh failed; shown with the time it
went stale.
_Avoid_: Outdated, cached

**Unavailable**:
A Service that has never answered since Book Hoard started, so there is no data to show.
_Avoid_: Down, offline (when data exists but is old, it is Stale)

## Actions

**Mark as read**:
A Reader recording in Book Hoard that they have Read a Book. It changes only Book Hoard's own records.
_Avoid_: Finish, complete

**Mark as unread**:
A Reader removing their own Mark as read from Book Hoard. Read state reported by a Service still counts.

**Want this**:
An Admin asking LazyLibrarian to find one Format of one Book.
_Avoid_: Request, download, grab

**Try again**:
An Admin asking LazyLibrarian from the Bookcase to search again for the Wanted Formats of a Book. It clears the
Keeper's gave-up mark. Logs and stored decisions call it `retry`.
_Avoid_: Retry (in page text), refresh

**I'll find it myself**:
An Admin telling LazyLibrarian from the Bookcase to stop looking for the Wanted Formats of a Book. It ends their
Journeys, and the Keeper never wants them again by itself. Logs and stored decisions call it `dismiss`.
_Avoid_: Dismiss (in page text), cancel, delete

**Follow**:
An Admin adding a Series to the Followed series.
_Avoid_: Subscribe, watch, track

**Listen**:
A Reader playing a Book's audiobook in the app's own player, from Audiobookshelf or from a Saved copy.

**Read** (the action):
A Reader opening a Book's ebook in the app's own reader.

**Save for offline**:
A Reader keeping a Format of a Book on their device. **Remove** frees the space.
_Avoid_: Download, sync, cache
