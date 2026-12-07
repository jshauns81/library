# Only two write actions

**Status:** Superseded by [ADR 0015](0015-match-answers-write-to-the-hub.md), and widened again by [ADR
0020](0020-the-hub-acts-as-the-reader.md).

The hub only displays information, with two exceptions, each behind a confirmation: Mark as read (any Reader, own
records, hub database only) and Want this (Admins, one Format of one Book sent to LazyLibrarian). Every other change is
a link into the Service that owns it. This keeps the hub from becoming a second, conflicting place to manage the
library. POSTs require a same-origin check and a per-Reader token.

A confirmed Mark as unread undoes only the current Reader’s own Mark as read and counts as the same action.

## Considered options

- A general "get the next one" button was rejected: LazyLibrarian already wants every ebook in a series it tracks, so
  only single skipped Books or Formats need a manual Want this.
