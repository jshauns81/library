# One English Book per Position

Hardcover often lists one Book several times in a Series: a translation at the same Position, a second unnumbered
record, and Omnibuses that bundle Books the Series already lists singly. Book Hoard now shows one English Book at each
Position, the one most read on Hardcover, and hides an Omnibus when any Position it names has a Book of its own or when
it names no range. A Book counts as English when one of its editions has an ISBN in the English groups (978-0, 978-1,
979-8, or an ISBN-10 starting 0 or 1). A Book with no ISBN at all stays, because a new or upcoming Book often has none
yet. Non-English Books are hidden everywhere, even a copy the household holds, and every way of asking LazyLibrarian
for a Book refuses one. An Omnibus the household holds, wants or is reading stays visible.

This supersedes the card rule of [ADR 0010](0010-omnibus-does-not-imply-contents.md). Holding an Omnibus still does
not mean holding the Books inside it. It refines [ADR 0014](0014-auto-follow-most-specific-series.md): starting a
Book skips a Series that numbers it at the same Position as a larger Series it belongs to, so a translation's own
run does not win just because it has fewer Books. A smaller Series with its own numbering, such as Stormlight Archive
in The Cosmere, still wins.

## Considered options

- **Let Hardcover pick one Book per Position.** Its `distinct_on` keeps whichever record sorts first, which was often
  a translation. The hub now fetches every record and chooses.
- **Judge language from something other than the ISBN.** The ISBN group is a published, stable fact about an edition,
  and every Service the hub matches against carries ISBNs, so the same rule works on the case, in Find and before a
  request reaches LazyLibrarian.
- **Show Omnibuses as their own cards.** That was ADR 0010's rule. It made short Series several cards longer than the
  Books in them, and individual ebooks and audiobooks are what the household wants.

## Consequences

Series cached before 0.17.0 count as stale and are fetched again soon after an upgrade, at one Hardcover request
every two seconds. LazyLibrarian's own Import languages setting should list English only, so a Series asked for
there does not bring translations the hub would refuse.
