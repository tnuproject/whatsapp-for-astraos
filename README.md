<img src="app/icon.png" width="96" alt="">

# WhatsApp (for astraOS)

A client for WhatsApp that looks and feels like the rest of [astraOS](https://github.com/tnuproject/astraos),
with **Bubble Motion**, its springs. Until version 1.2.1 it was called WhatsAstra; its identifier in the
Market is still `whatsastra`, so that those who have it get the new versions.

> **Not affiliated with WhatsApp.** This is not an official app. WhatsApp LLC and Meta Platforms, Inc.
> neither made, approve nor support it. "WhatsApp" and its logo are trademarks of WhatsApp LLC; they are
> used here only to say which service the app connects to.

- `app/` is the app, written in Lyra. `app/phone/` is what is different on a phone: laid out like WhatsApp for Android,
  in the dress of astraOS Mobile.
- `engine/` is a program in Go that talks to WhatsApp, with [whatsmeow](https://github.com/tulir/whatsmeow).
  The app starts it and speaks to it in lines of JSON over a pipe; the two share nothing else.

It links to a phone as one
more computer, with the code that the phone scans. WhatsApp may refuse or block
accounts that use programs other than its own.

## What it does

Chats with all kinds of messages (pictures, films, voice, files, stickers, contacts,
places, polls, events), answers, reactions, changes and deletions, stars, pins,
forwarding, drafts, search; groups, communities, channels and status; disappearing
messages; contacts, blocking, privacy and profile; notifications and quiet chats.

Calls ring and can be refused, but not taken: whatsmeow has no sound or picture for them.
Pictures to see once and round films of oneself can be sent; those that come and may be
seen once are seen on the phone that has WhatsApp.

On a phone with astraOS Mobile it is the same app: a linked one, not the first. Another phone with WhatsApp
stays the one that the number belongs to.

## The engine

    whatsastra-engine FOLDER [--demo]

`--acts` lists the orders. With `--demo` nothing goes to WhatsApp: invented people
answer, for trying the app and for tests.

Everything is in FOLDER: `keys.db` (what makes this computer a linked one: whoever has
it can read the chats), `chats.db`, `media`, `faces`. Unlinking deletes it all.

`go test ./...` checks it. GitHub Actions build it for Linux and macOS.

## The app

    bash pack.sh OUT.apkg KEY [SYSTEM...]

packs `app/` with the engines for Linux from `app/bin` (x86_64 and 64-bit ARM) and signs it. For phones `mobile/apps.py` of astraOS does it, with the engine and ffmpeg for
Android in `app/phone/bin/android-aarch64` (the same workflow builds them). The words are
English in the source; `app/lang` has them in Italian, French, German, Spanish and Portuguese.

## Links

Addresses of `wa.me`, `chat.whatsapp.com` and channels of `whatsapp.com` that are tapped in another app open here, at the right place; links to other services open in
their app, when one is installed.

## Licences

The engine is under the GNU GPL, version 3 or later (`engine/LICENSE`), because it uses
libsignal. Each build comes with `engine-sources.tar.gz`: these sources and those of
everything that is in it, with their licences.

The app is a separate program and part of astraOS. The icon belongs to WhatsApp LLC.

## Thanks

- [whatsmeow](https://github.com/tulir/whatsmeow) by Tulir Asokan and its contributors (MPL 2.0) does all the
  speaking with WhatsApp.
- [libsignal-protocol-go](https://github.com/tulir/libsignal-protocol-go), after libsignal by Signal (GPL 3.0).
- The licences of everything else in the engine come with each package, in `bin/LICENCES.txt`.
