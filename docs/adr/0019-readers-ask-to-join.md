# Readers ask to join and an Admin approves

**Status:** Accepted. Built, not released. [ADR 0024](0024-the-first-build-of-listen-narrows-earlier-decisions.md)
still makes a Reader's key on their first Listen when no Approve made one. The sign-in is switched on as the last
step of Approve, not the first. A name held only by a Service, and not by the sign-on, is not refused by the
sign-on: the hub shows the Admin that account before Approve and links it only on the Admin's word, never an admin's.

Anyone can ask to join from a public page of the single sign-on, with any email address, a password and an optional
passkey. The request creates an inactive sign-on user in no group, and only after the address is confirmed by a
mailed link. An Admin approves or declines on a signed-in page of the hub; a link in the notice email never approves
by itself, because mail scanners open links. Approval activates the user, adds the Reader group and gives the Reader
what they need in every Service: a Grimmory user, an Audiobookshelf user, a BookBridge reader and a personal library.
The hub therefore holds admin credentials for the sign-on, Grimmory, Audiobookshelf and BookBridge, read from the
stack environment and used only by Approve and the provisioning it starts.

The sign-on fixes the username and email before a request is saved, and refuses names a Service already uses.
Audiobookshelf links a sign-in to a user by email and Grimmory by username, so a Reader who could pick either freely
could be signed in as someone else.

## Considered options

- **Invitations only.** Safer by default, but the household wanted people to sign up by themselves.
- **A login built into the hub.** It would replace a sign-on that already has passwords, passkeys, throttling and
  recovery mail, and Grimmory and Audiobookshelf would still need it.
- **A separate provisioning service holding the admin credentials.** A smaller target than the hub, and one more
  thing to run for a handful of Readers.
- **Letting each Service create its user at first sign-in.** Neither can create a personal library, and a Reader
  would see errors until an Admin finished the work by hand.

## Consequences

A fault in the hub's Admin routes now reaches admin powers in three Services, so those routes stay behind the admin
group, the same-origin check and the Reader token, and every provisioning step is recorded. Provisioning is a list of
steps that can each be repeated safely, because any Service can be down when an Admin approves.
