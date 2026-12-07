# The page talks only to the hub, and the hub acts as the Reader

**Status:** Accepted. Listen shipped in 0.18.0; Read, Sharing, asking and the Grimmory and BookBridge logins are built,
not released. Narrowed by [ADR 0024](0024-the-first-build-of-listen-narrows-earlier-decisions.md). A young Reader
cannot ask for a Book, and asking opens only what arrives after the ask: a Book the household already holds waits for
an Admin.

Listening, reading, saving a Book for offline use and saving progress all go through the hub. For each Reader the hub
keeps an Audiobookshelf key bound to their user, a Grimmory password nobody types and their BookBridge sync login,
encrypted in its database with a key from the stack environment. It uses them to call each Service as that Reader, so
the Service applies the Reader's own library access and keeps their own progress. No Service credential or Service
address reaches the browser.

This widens [ADR 0008](0008-two-write-actions.md) and [ADR 0016](0016-the-bookcase-is-home.md): the hub now writes
progress to Audiobookshelf and Grimmory for the Reader, and any Reader can ask for a Book, which only Admins could do.
It keeps [ADR 0004](0004-trust-sso-headers-on-private-network.md): identity still comes from the sign-on proxy.

## Considered options

- **The page calls Audiobookshelf and Grimmory directly.** An audio element cannot send a sign-in header, so the
  token would sit in the address, where history and logs keep it. Both Services would also need cross-origin access
  switched on, and the page would hold credentials a script fault could leak.
- **One service account for everyone.** Every Reader would see every library and share one progress record.

## Consequences

Audio is relayed through the hub, including byte ranges for seeking. A leaked hub database is useless without the
key in the stack environment, and losing that key means provisioning every Reader's credentials again, which Approve
can repeat. Grimmory must keep password sign-in available, so its sign-on-only mode stays off.
