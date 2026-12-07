# The first build of Listen narrows earlier decisions

Listen and Save for offline were built first for Readers who already have an Audiobookshelf user. The build could
not keep everything [ADR 0016](0016-the-bookcase-is-home.md), [ADR 0019](0019-readers-ask-to-join.md),
[ADR 0020](0020-the-hub-acts-as-the-reader.md) and
[ADR 0021](0021-an-installable-web-app-with-its-own-player-and-reader.md) say. Each departure is recorded here with
its reason. Those ADRs stand in everything else.

- **The hub makes a Reader's Audiobookshelf key on their first Listen, ahead of Approve.** ADR 0019 says the admin
  credentials are used only by Approve and the provisioning it starts. Approve is not built, and the Readers the
  household has today were never approved. So the first Listen finds the Reader's Audiobookshelf user as the rest of
  the hub does, makes a key named `book-hoard:<reader>` with the admin token the hub already holds (`ABS_TOKEN`),
  asks Audiobookshelf whose key it is, and keeps it sealed. The step can be repeated safely, so Approve can call it
  later.
- **A Saved Book is held as 4 MiB pieces and answered as one file.** ADR 0021 says one file held by the service
  worker. Cache Storage keeps only whole responses, and a save must stop when the app is hidden and go on later. The
  page fetches the stream one byte range at a time and keeps each as a response of its own. Once every piece is
  there the service worker answers the Book's stream from them, whole or as one range.
- **Only some Books play in the app.** ADR 0021 says a Book plays as one continuous stream. A Book held as one audio
  file is relayed as it is. A Book held as several MP3 files of one sample rate is joined without decoding. Any
  other Book keeps its link to Audiobookshelf. Joining other formats needs ffmpeg or a remuxer, and
  [ADR 0003](0003-go-stdlib-no-frontend-build.md) keeps the image static and free of both.
- **The Content Security Policy gains three directives.** ADR 0016 names `font-src 'self'` as the only change.
  `media-src 'self'`, `manifest-src 'self'` and `worker-src 'self'` are added, because `default-src 'none'`
  otherwise blocks the audio element, the app manifest and the service worker. Inline script and style stay
  forbidden.
- **Service addresses still reach the browser.** ADR 0020 says none does. The Listen link keeps its Audiobookshelf
  address as the fallback for a Book that cannot play in the app, a Reader with no Audiobookshelf user and a hub with
  Listen off. Every Read link points at Grimmory until Read is built. No Service credential reaches the browser.
- **The sign-in trial ships with Listen, not before it.** ADR 0021 says sign-in is tested on a real phone before
  anything else is built on it. The trial page, the installable shell and Listen were built together. The trial page
  reaches a phone only in a release, so 0.18.0 carries all three, and Listen stays off, with `HUB_SECRET_KEY` unset,
  until the trial passes on a real phone.

## Considered options

- **Wait for Approve before making keys.** Listen for existing Readers comes before Approve in the build order, and
  those Readers would still need a key made outside Approve.
- **A second admin token used only for making keys.** The token the hub holds is already an admin key. A second one
  adds a secret and narrows nothing.
- **ffmpeg in the image, or a hand-written MP4 remuxer.** Either would let more Books play. ffmpeg ends the static
  image, and a remuxer is a large piece of code to own. Not yet.
- **Release the trial page first and build Listen after its result.** It keeps ADR 0021 to the letter and leaves the
  player waiting on a phone. Building both and holding the release keeps what the rule protects.

## Consequences

- The hub's Audiobookshelf admin token now acts on a Reader's request, not only an Admin's. What keeps one Reader
  from another's key is the identity match the hub already used to show progress: an alias, then the username, then
  the email, and never an ambiguous match.
- A Reader whose Book is held as several M4B or M4A files leaves the app to listen to it.
- A phone may clear pieces of a Saved Book. The service worker then answers nothing and the request goes to the
  hub, so that Book does not play without a connection until it is saved again.
- Nothing here has been tried on a real phone. At the time of writing, playing a Saved Book without a connection is
  unproven in WebKit, the engine every iPhone browser uses.
- ADR 0020's rule about Service addresses becomes true only when Read is built and the fallback link is removed.
