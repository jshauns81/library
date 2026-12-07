# The sign-in trial on a phone

Book Hoard is becoming an app on the phone's home screen. A home-screen app keeps its own sign-in, apart from the
phone's browser, and nobody can tell from a desk whether the sign-on and passkeys work in there or how long the
sign-in lasts. [ADR 0021](adr/0021-an-installable-web-app-with-its-own-player-and-reader.md) says to find out on a
real phone before anything else is built on it. This is how.

The trial takes ten minutes on the first day, one look an hour later and one look the next day.

## What you need

- The phone the household reads on, and its usual browser: Safari on an iPhone, Chrome on Android.
- Your sign-on password, and a passkey already set up for the sign-on.
- The hub's address with `/trial` on the end, for example `https://hub.example.org/trial`. Nothing links to this page.

The trial page has four parts: whether you are signed in now, facts about this install, a checklist, and a result to
send back. Mark each step of the checklist **Worked** or **Did not work** as you go.

## Day one

### 1. Add the trial to the home screen

1. Open `https://hub.example.org/trial` in the browser and sign in. The page says **Opened as: Browser tab**.
2. iPhone: Share, then **Add to Home Screen**. Android: the browser menu, then **Add to Home screen** or **Install**.
3. A dragon icon named **Hoard trial** appears. It opens the trial page, not the bookcase.

### 2. Sign in with your password

1. Open **Hoard trial** from the home screen. Expect the sign-on page: the app has not seen you before.
2. Sign in with your password.
3. You should land on the trial page, still inside the app, saying **Opened as: Home-screen app** and
   **Still signed in**. Mark *Sign in with your password*.

It did not work if the sign-on opens in the browser and leaves you there, if you come back to the sign-on page again
and again, or if the page still says **Browser tab**.

### 3. Sign in with a passkey

The app has to forget you first.

1. iPhone: remove **Hoard trial** from the home screen, which removes its sign-in, then add it again as in step 1.
   Android: the app shares its sign-in with Chrome, so sign out of the sign-on in Chrome instead.
2. Open **Hoard trial** and sign in with your passkey this time.
3. Mark *Sign in with a passkey*. If you removed the icon the checklist is empty again, so mark the password step
   once more.

### 4. Close the app and open it again

1. Close the app completely: swipe it away in the app switcher.
2. Open it. It should open on the trial page with **Still signed in**, without asking you to sign in. Mark the step.

### 5. Open the bookcase with no connection

1. Tap **Open the bookcase** at the bottom of the trial page and wait until your Books are there.
2. Close the app and open it again, so you are back on the trial page.
3. Turn on aeroplane mode, with Wi-Fi off.
4. Go back to the app without closing it and tap **Check sign-in**. It should say **No connection, not checked**.
5. Tap **Open the bookcase**. The bookcase should open with your Books as they were. Mark the step.
6. Turn aeroplane mode off.

### 6. Lock the phone for an hour

Leave the app open, lock the phone and leave it alone for an hour. Unlock it and go back to the app. The page checks
by itself when it comes back. Mark the step by what it says.

## Day two

Open **Hoard trial** the next day and mark the last step by what it says. Then tap **Copy result**.

If a step fails with **Sign-in lapsed**, tap **Sign in again**, and carry on: the later steps are still worth knowing.

## What each outcome means

| What happened | What it means for the design |
|---|---|
| Every sign-in step worked | The design stands. The app keeps using the sign-on inside the home-screen app, and Listen and Save for offline can be released. |
| The password works and the passkey does not | The sign-on inside the app must keep offering a password, or passkey Readers need the one-time code below. |
| Sign-in cannot finish inside the app | The fallback in ADR 0021: sign in once in the browser and pass a one-time code to the app. The hub would then keep a session of its own, which [ADR 0004](adr/0004-trust-sso-headers-on-private-network.md) rules out today, so that is a new decision to record before more is built. |
| Sign-in works but lapsed after an hour or a day | The sign-on session for the hub is too short. Lengthen it in the sign-on and repeat steps 6 and day two. The one-time code is needed only if it cannot be made to last. |
| The bookcase did not open with no connection | A fault in the app shell, not in sign-in. It does not change the sign-in decision. |
| **Storage** says it may be cleared, even after asking | The phone may drop a Saved Book when it runs short of space. Save for offline must say so. |

## What to send back

- The text from **Copy result**. It holds the checklist, each sign-in check with its time, and the browser's own
  description of itself. It does not hold your name, the hub's address or anything about your Books.
- For any step that did not work: which screen you ended on and any message it showed.
- The phone model and system version, if the **Browser** line does not show them.

A screenshot helps when a step fails. Look at it first: crop out the address, your name and any Book you would rather
not share.

An Admin can also see each check arrive in the hub's log, with `standalone=1` when it came from the home-screen app:

```sh
docker logs library-hub 2>&1 | grep 'trial sign-in check'
```

The line holds no address and names no Reader.

## Afterwards

Remove **Hoard trial** from the home screen. The app itself is added from the bookcase, and that icon opens the
bookcase.

The trial says nothing about listening: audio with the screen locked, the lock-screen and headphone buttons, and how
much a phone lets the app keep are tried with the player.
