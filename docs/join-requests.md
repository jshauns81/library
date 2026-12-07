# Join requests and Approve

A person asks to join; an Admin Approves or declines on the hub's **Readers** page. Approve sets the person up in the
sign-on and in every Service the hub has an admin for, one step at a time. See
[ADR 0019](adr/0019-readers-ask-to-join.md) and [ADR 0020](adr/0020-the-hub-acts-as-the-reader.md) for why.

## What a person sees

Until an Admin has Approved them, a signed-in person who is not a Reader sees one page on every address of the hub:

| Where they are | The page says |
| --- | --- |
| Signed in, never asked | **Ask to join**, with one button |
| Asked | **An Admin has been told** |
| Approved, steps still running | **Your library is being set up**. The bookcase opens by itself when it is done |
| Declined | **An Admin declined this request** |

Nothing else answers them: Book data, covers and every action are refused. If the hub cannot tell who somebody is
it shows nobody the bookcase and says it is busy.

Two kinds of person can ask:

- **New.** They fill in the sign-on's public page (`authentik/join.py` makes it). The sign-on keeps them as a user
  who cannot sign in to anything, and the hub lists them once they have opened the mailed link.
- **Signed in already.** They have a sign-on user but no account in any Service. They press **Ask to join**.

A person the hub's Services already know, and every Admin, goes straight to the bookcase as before. The hub knows
such a person by their sign-on **username** only: the same name as their Audiobookshelf user, or a name mapped to it
under `identity_mappings` in the hub's settings file. The email address is not used, because a person can change
their own at the sign-on. The hub reads no list of users from Grimmory for this, so a person with a Grimmory user and
no Audiobookshelf user is not known. A Reader whose Audiobookshelf user has another name and no mapping, or who has
none, sees **Ask to join**; add the mapping, or Approve them and link their account.
[Operations](operations.md#join-requests-and-approve) has the check to make before Join requests are turned on.

Until Audiobookshelf and Grimmory have each answered the hub once since it started, the hub cannot tell such a Reader
from a stranger. A person with no record then sees **Book Hoard is busy**, and cannot ask to join. A Service that
answered and then stopped still counts: its Readers get in.

In the sign-on, switch off letting people change their own username. The hub trusts the username the sign-on sends.

## What an Admin does

Open `/readers`. It is for Admins only.

- **Join requests** lists who is waiting. Under a request the page names every account Audiobookshelf, Grimmory or
  BookBridge already holds under the person's username or email address, or says which Service it could not ask.
  Read that before you Approve. Tick **Young Reader** and **Personal library** as wanted, then **Approve** or
  **Decline**. Declining a new person removes their sign-on user, and they can ask again. The hub never removes a
  user who can sign in, unless it switched that sign-in on itself during the Approve you are declining.
- **Being set up** shows every step of Approve in words, each *waiting*, *done* or *failed*. A failed step says which
  Service did not answer or what is missing, and has **Try again**. Try again runs that step and the ones after it.
  Steps that are done are not run twice, and pressing Approve a second time changes nothing. Once a step has failed
  or waits for you, the row also has **Decline**.
- **Readers** lists everyone the hub has set up, with the Young Reader tick and what is Shared with them.

The steps, in order. A step is left out when the hub has no admin for its Service.

| Step | What it does |
| --- | --- |
| Audiobookshelf user | A user with access to nothing yet |
| Personal library, audiobooks | A library at `HUB_PERSONAL_AUDIO_ROOT/<reader>` that only they can open |
| Audiobookshelf key | The key the hub listens with for them |
| Grimmory user | A user with a password nobody types, and without Grimmory's default-password mark |
| Personal library, ebooks | A library at `HUB_PERSONAL_EBOOK_ROOT/<reader>`. **See below** |
| E-reader sync | Their sync login in Grimmory |
| BookBridge reader | Their reader in BookBridge, joined to both Services |
| Sign-in switched on | Makes the sign-on user active and adds it to `HUB_READER_GROUP` |
| Ready | The bookcase opens for them |

The sign-in is switched on last. Audiobookshelf signs a person in to the user with their email address, and Grimmory
to the user with their username. So until every Service is set and every question on the page is answered, the
person cannot sign in to anything. An Approve begun by an older hub, which switched the sign-in on first, goes on
from where it stopped.

### Make the ebook folder yourself

**Grimmory does not make the folder of a Personal library.** Before you Approve, or when the step
*Personal library, ebooks* stops and names the folder, make it where Grimmory keeps its Books:

```sh
mkdir -p /srv/books/readers/<reader>      # the host path behind HUB_PERSONAL_EBOOK_ROOT
```

Give it the owner the other library folders have. Then press **Try again**. The step looks for the folder first and
makes the library only when it is there, so nothing is half made.

### A name that is taken

If Audiobookshelf, Grimmory or BookBridge already has an account with the person's name, or Audiobookshelf one with
their email address, the step stops and waits for you. The page names the account: its username, and its email
address and kind where the Service gives them. Press **Link** only when it is that person's own account. Once they
can sign in, they are signed in as it. A linked account keeps the access it had. In Grimmory and BookBridge the hub
gives it a new password that nobody types, and that cannot be taken back.

The hub never links an admin's account: a Grimmory admin, an Audiobookshelf user of type `admin` or `root`, or a
BookBridge account that is not a reader's. Nor does it link the accounts it signs in with itself. The step fails and
says so, and nothing is changed. If more than one Audiobookshelf user carries the name or the address, the step
fails too. In each case, and whenever the account belongs to somebody else, Decline and ask the person to choose
another name.

### Declining an Approve that has stopped

**Decline** on a row under *Being set up* takes away what the hub made for the person:

- their sign-on user, as for any declined request. If the hub had switched their sign-in on, it is switched off
  first;
- the Audiobookshelf and Grimmory users the hub made, and the Audiobookshelf keys;
- the logins the hub keeps for them.

It leaves what was there before: an account you linked, and a Personal library, which a later Approve finds again by
its folder. A linked Grimmory or BookBridge account keeps the password the hub gave it, which nobody knows; set a new
one there if the account is still wanted. BookBridge has no call to remove a reader, so a reader the hub made stays
there with logins that no longer work, and the hub uses it again if the same name is Approved later.

If a Service does not answer while the hub is undoing, the page says the Decline is not finished. Press **Decline**
again. Two Admins who answer the same request at once cannot both win: the second is told it was answered already.

### The record

Every step that runs leaves a line: when, which Admin, which Reader, which step and how it ended. The hub's log
names the step and the outcome and never the person. No password, key or token is logged or shown anywhere.

## Settings

Join requests are on when all of these are set. Leave `AUTHENTIK_URL` empty to keep them off. Each setting is
described in the [README table](../README.md#hub-configuration).

| Setting | For |
| --- | --- |
| `HUB_SECRET_KEY` | Seals what the hub keeps for each Reader |
| `AUTHENTIK_URL`, `AUTHENTIK_TOKEN` | The sign-on's API. The token may read, switch on, switch off and remove users and add them to the group |
| `HUB_READER_GROUP` | The sign-on group Approve adds a Reader to. It must not be `HUB_ADMIN_GROUP`: the hub then keeps Join requests off and says so in its log, because every Approve would make an Admin |
| `HUB_JOIN_PATH` | The sign-on user path the public page files a Join request under |

Each Service joins in when the hub has an admin for it:

| Setting | Service |
| --- | --- |
| `ABS_URL`, `ABS_TOKEN` (an Audiobookshelf admin's) | Audiobookshelf |
| `GRIMMORY_ADMIN_USERNAME`, `GRIMMORY_ADMIN_PASSWORD` | Grimmory |
| `BOOKBRIDGE_ADMIN_TOKEN` (BookBridge is given it as `ADMIN_API_TOKEN`) | BookBridge |
| `HUB_PERSONAL_AUDIO_ROOT`, `HUB_PERSONAL_EBOOK_ROOT` | Where Personal libraries go. Empty leaves that step out |

## The sign-on's public page

`authentik/join.py` makes one enrollment flow: a prompt, a bot check, a user written as inactive under
`HUB_JOIN_PATH`, a mailed link, the mark `book_hoard_join = confirmed` that the hub looks for, and a passkey for
those who tick it. Its docstring has the `docker exec` line. It needs captcha keys and the sign-on's mail settings.

**The script has not been run outside a real sign-on.** The hub's tests use a stand-in for the sign-on's API and do
not run the flow. Before relying on it, run it on a sign-on you can throw away and walk the page once: ask to join,
open the mailed link, and check that the user is inactive, lies under `HUB_JOIN_PATH`, carries the mark and shows on
the Readers page.

## Not checked on real Services

The hub's tests run against stand-ins that answer in the shapes the real Services gave during the end-to-end work.
These points were not checked on real Services and are worth a look on the first real Approve:

- How Grimmory lists folders (`GET /api/v1/path`). The step accepts both a full path and a bare folder name.
- That Audiobookshelf accepts a new user with no libraries on its list.
- The e-reader sync step switches sync on for the Reader; it changes no other Grimmory sync setting.
- Grimmory's default-password mark. The hub signs in as the user it made and changes that user's own password
  (`PUT /api/v1/users/change-password`), then reads `defaultPassword` from `GET /api/v1/users/me`. Both come from
  Grimmory's API description, not from a run. If Grimmory refuses the change the step still passes, the hub's log says
  the mark was kept, and Grimmory's own sign-in page will ask that Reader to choose a password.
- That Grimmory lists `permissions.admin` for every user (`GET /api/v1/users`). Without it the Grimmory user step
  fails rather than guess who is an admin.
- Removing a user the hub made: `DELETE /api/users/<id>` in Audiobookshelf and `DELETE /api/v1/users/<id>` in
  Grimmory, and switching a sign-on user off (`PATCH` with `is_active` false).
- That BookBridge lists a reader's `role` as `user`. Any other role is treated as an admin's and never set up.
