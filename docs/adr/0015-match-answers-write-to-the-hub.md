# Reader Match answers and Admin Undo write to the hub

**Status:** Accepted. The write actions are widened by [ADR 0016](0016-the-bookcase-is-home.md) and [ADR
0020](0020-the-hub-acts-as-the-reader.md).

This supersedes [ADR 0008](0008-two-write-actions.md). Book Hoard confirms four kinds of action. Readers can mark a
Book as read or unread for themselves and answer a Match question for a copy in their own Continue. Admins can also
answer on a Reader's behalf, Undo a Confirmed Match or Rejected pairing, and use Want this for one Format of one Book.
Read records, Match answers and Undo write to the hub database. Want this is the sole write to a Service. Each action
uses the shared confirmation with a server-rendered fallback, a same-origin POST and a per-Reader token. Series
following remains local to the hub under [ADR 0007](0007-hub-owns-followed-list.md) and [ADR 0014](0014-auto-follow-most-specific-series.md).
