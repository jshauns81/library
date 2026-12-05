# The Keeper writes to LazyLibrarian without a confirmation

This extends [ADR 0015](0015-match-answers-write-to-the-hub.md), under which Want this was the sole write to a Service
and every write followed a confirmation. LazyLibrarian fails quietly in three ways: it keeps looking for a Format the
library already holds, it never accepts an ebook filed under an author its download source does not use, and a Wanted
Format that finds nothing stays Wanted without telling anyone. The Keeper runs after each LazyLibrarian poll and
decides four things on its own. It tells LazyLibrarian to stop looking for an Owned Format, refiles a Wanted ebook
under the author the source lists and searches again, marks a Journey as Failed once every route is spent, and wants
the next Book of a Followed series a Reader is in. The Keeper is off by default. Observe mode records each decision
and writes nothing. In act mode a decision is saved before its first write and runs once for a Book, Format and
action, so a restart cannot repeat it. Giving up is the exception: it happens once for each time a Format stays
Wanted. The Keeper uses only commands an Admin could run by hand, records the author a Book came from and deletes
nothing. A pass sends at most five writes and starts nothing new after 60 seconds, or once an Admin's request is
waiting, because it holds the slot an Admin's actions wait for.

Each write is held to evidence the Keeper can check, and it defers to an Admin. A Refile needs a distinctive title,
two distinct results that agree, no result under the current author, and for a personal name an author LazyLibrarian
already has or one its information source returns under exactly that name. An existing author is used as it is and
never paused. An author the Keeper adds would make LazyLibrarian want all of that author's Books, so the Keeper saves
the name before it asks, moves the Book only once the index shows the author Paused, and after a lost reply, a failed
pause or a restart keeps pausing that author in every pass until the index confirms it. That one write also happens
in observe mode and when the Keeper is off. A stored Match shows a Format is held only when both sides rest on an
identifier or a confirmation and the library catalogues are fresh. The Keeper never unqueues against a Rejected
pairing or a Format an Admin asked for, and never wants again a Format an Admin let go.

The Admin's side of this is the bookcase of [ADR 0016](0016-the-bookcase-is-home.md). Its four requests stay the
only routes, and this decision changes one statement there: the hub now stores something for them. A Book asked for
from the case is recorded as an Admin's request, as Want this is, so the Keeper never unqueues it. Try again clears
the gave-up mark and gives the Format a full wait before the Keeper may give up again. I'll find it myself hides the
Journey and settles the Keeper's decision for that Format, so the Keeper never wants it again by itself. The case
shows a Journey the Keeper gave up on as failed, and a Format it unqueued as here while the library lists the copy.
LazyLibrarian remains the record of what is being looked for.

## Considered options

- A second pair of Admin actions on the Book page was rejected: two ways to retry would keep two records of what an
  Admin decided, and the case already has the buttons.

- Changing how LazyLibrarian accepts results was rejected: the author and title rule is upstream behaviour.
- Asking an Admin to confirm each decision was rejected: the failures are silent, and the fixes are the same each
  time. Observe mode gives the review without a queue of confirmations.
- A second scheduler was rejected: the Keeper needs the poll's fresh view and the LazyLibrarian slot that Want this
  already takes, so it runs inside the poll.
- Unqueueing on any title match was rejected: a wrong answer stops an acquisition, so the Keeper needs an ISBN or
  ASIN, or an equal title with a shared author, or an equal distinctive title on a copy with several contributors
  when the wanted record is filed under Various or one of them.
- Requiring results from two providers before a Refile was rejected: nearly all results come from one provider, so
  the rule would never fire. Counting each name and size once removes the repeated listing it was meant to catch.
- Pausing whatever author addAuthor returns was rejected: LazyLibrarian may resolve the name to an author it already
  has, and pausing that author would stop its new Books.
- Leaving a failed pause for an Admin to find was rejected: an active author quietly wants every Book that author
  writes. The Keeper keeps trying, in every mode.
