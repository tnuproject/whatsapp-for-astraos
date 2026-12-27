# WhatsAstra

A client for WhatsApp that looks and feels like the rest of astraOS.

- `app/` is the app, written in Lyra.
- `engine/` is a program in Go that talks to WhatsApp, with [whatsmeow](https://github.com/tulir/whatsmeow).
  The app starts it and speaks to it in lines of JSON over a pipe; the two share nothing else.

WhatsAstra is not made or approved by WhatsApp or Meta. It links to a phone as one
more computer, with the code that the phone scans. WhatsApp may refuse or block
accounts that use programs other than its own.

## What it does

Chats with all kinds of messages (pictures, films, voice, files, stickers, contacts,
places, polls, events), answers, reactions, changes and deletions, stars, pins,
forwarding, drafts, search; groups, communities, channels and status; disappearing
messages; contacts, blocking, privacy and profile; notifications and quiet chats.

Calls ring and can be refused, but not taken: whatsmeow has no sound or picture for them.
Pictures that may be seen once are seen on the phone.

## The engine

    whatsastra-engine FOLDER [--demo]

`--acts` lists the orders. With `--demo` nothing goes to WhatsApp: invented people
answer, for trying the app and for tests.

Everything is in FOLDER: `keys.db` (what makes this computer a linked one: whoever has
it can read the chats), `chats.db`, `media`, `faces`. Unlinking deletes it all.

`go test ./...` checks it. GitHub Actions build it for Linux and macOS.

## The app

    bash pack.sh OUT.apkg KEY [SYSTEM...]

packs `app/` with the engines for Linux from `app/bin` (x86_64 and 64-bit ARM) and signs it. The words are
English in the source; `app/lang` has them in Italian, French, German, Spanish and Portuguese.

## Licences

The engine is under the GNU GPL, version 3 or later (`engine/LICENSE`), because it uses
libsignal. Each build comes with `engine-sources.tar.gz`: these sources and those of
everything that is in it, with their licences.

The app is a separate program and part of astraOS.
