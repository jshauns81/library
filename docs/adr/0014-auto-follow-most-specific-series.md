# Starting a Book follows its most specific Series

When a Reader starts a Book, the hub follows the Series with the fewest Books among those Hardcover lists for it, such
as Stormlight Archive rather than The Cosmere. The Followed list stays in the hub ([ADR 0007](0007-hub-owns-followed-list.md)).
Requiring an Admin to Follow first meant Books being read went unmatched until someone remembered. Following every
Series a Book belongs to filled Next in your series with umbrella series. Admins can still Follow an umbrella by hand,
and the Weave shows how the Series connect.

[ADR 0018](0018-one-english-book-per-position.md) refines this: a Series that numbers the Book at the same Position as
a larger Series it belongs to is a renumbered copy, such as a translation's own run, and is skipped.
