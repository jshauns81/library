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

## Services

**Service**:
One of the separate applications Book Hoard reads from: Grimmory, Audiobookshelf, BookBridge or LazyLibrarian.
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

**Hardcover**:
The external book catalogue that supplies series membership, reading order and book categories.
_Avoid_: Metadata provider

## Books and series

**Book**:
A single work as Hardcover identifies it, independent of how many copies or formats the household holds.
_Avoid_: Title, item, edition

**Format**:
The form a Book is held in: ebook or audiobook. Each Book has a separate state per Format.
_Avoid_: Media type, edition

**Series**:
An ordered set of Books that Hardcover groups together.
_Avoid_: Saga, collection, cycle

**Followed series**:
A Series an Admin has chosen to track in Book Hoard. Only Books in Followed series are matched and shown.
_Avoid_: Active series, watched series, subscribed series

**Reading order**:
The order of Books within a Series as Hardcover lists it, normally publication order.
_Avoid_: Chronological order, sequence

**Position**:
A Book's place in a Reading order. It may be fractional (3.5) for in-between works.
_Avoid_: Number, index, sequence number

**Novella**:
A shorter work in a Series, including short stories and collections of them, shown smaller and hideable.
_Avoid_: Side story, short

**Omnibus**:
A single Book that bundles several Books of a Series, labelled by the range it covers. Holding an Omnibus does not
mean holding the Books inside it.
_Avoid_: Compilation, box set, anthology

## Book state

**Owned**:
A Format of a Book that is in the household library.
_Avoid_: Have, in library, available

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
A Journey whose latest download attempt failed or was rejected by LazyLibrarian.

**Bookdrop**:
The staging folder Grimmory imports ebooks from.
_Avoid_: Inbox (for ebooks), import folder

**Bookdrop queue**:
All files waiting for review in Grimmory's Bookdrop, including files without a Journey.

**Audiobook inbox**:
The staging area new audiobooks pass through before Audiobookshelf.
_Avoid_: Bookdrop (for audiobooks)

## Page

**Continue**:
The home section showing a Reader's own in-progress Books.
_Avoid_: Currently reading, in progress

**Next in your series**:
The home section showing, for each Followed series, the first Book the Reader hasn't Read.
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

**Follow**:
An Admin adding a Series to the Followed series.
_Avoid_: Subscribe, watch, track
