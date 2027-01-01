# Guide to knoten

knoten keeps your notes in one encrypted file on your computer, and links them to each other. You write and read them in a browser window or in a terminal, and programs such as AI agents can use the notes that you let them see. If you want, a server of your own keeps the notes of all your devices the same.

This guide goes through it in the order in which you need it. [Installing knoten](install.md) comes first.

- [The first start](#the-first-start)
- [Writing, linking and finding notes](#writing-linking-and-finding-notes)
- [Sorting notes](#sorting-notes)
- [Agents](#agents)
- [Backups](#backups)
- [Encryption and the key](#encryption-and-the-key)
- [A server of your own](#a-server-of-your-own)
- [Two or more devices](#two-or-more-devices)

## The first start

```bash
knoten init
knoten open
```

The first command makes the database and its key, and says where they are. **Copy the key file to another device now.** Nobody can read the notes without it, you included: see [Encryption and the key](#encryption-and-the-key).

The second one shows your notes in a browser window, and you are logged in already. The terminal stays busy as long as knoten runs, so use a second one for the commands below. When you close the last window with your notes, knoten syncs a last time, if it is connected to a server, and stops. Ctrl+C in the terminal stops it too. [The server](server.md#on-your-computer) says more about `knoten open`.

To bring notes with you, `knoten import` reads a folder of Markdown files: see [Markdown files](commands.md#markdown-files).

## Writing, linking and finding notes

### In the browser

Some buttons are only a picture. Their name appears when the mouse rests on them.

knoten opens with the start page. It has the search, the notes that were added last and those that you consulted last. "All notes" has the whole list.

- **A new note:** press Alt+C on any page, or the button "New note" on the start page. Type a title, and choose what the note is, or "Put in the inbox" to decide later: see [Sorting notes](#sorting-notes). You can choose other keys in the settings. The search box of "All notes" does it too: type a new title there and press Enter. If notes were found, Enter opens the first one: choose "Create" then.
- **Saving:** Ctrl+S, or Cmd+S on a Mac, or the button "Save". Text that is not saved yet is not in your notes. The browser keeps it, so that a crash does not lose it.
- **A link:** type `[[` and the first letters of a title, and choose one. `[[Water]]` can also name a note that does not exist yet. Click on it, and knoten offers to create it. On the page of a note, "Links to this note" lists the notes that lead there.
- **A link in a property:** write `[[Ann]]` as the value of a property, such as `authors`, or as an entry of a list. The page shows it as a link, and it counts like one in the text. The pencil beside it changes the value.
- **A tag:** write `#garden` anywhere in the text.
- **Finding:** type words in the search box. Every word must be in the note, and the last one may be incomplete. With "Filters" in "All notes" you can also choose a kind, a type, a tag or the value of a property. The address of the page then has all of it, so you can keep it as a bookmark.
- **A quick thought:** "Inbox" keeps it, to sort later. "Today" opens a note with the date of today as its title: see [The note of the day](sorting.md#the-note-of-the-day).
- **An earlier version:** "History" on the page of a note shows all of them and what each one changed, and brings one back.

The settings list the keys, and how to write bold text, tasks and diagrams.

### In the terminal

```bash
knoten create "Oak" --body "A tree that needs [[Water]]. #garden"
knoten create "Water" --body "Falls from the sky."
knoten read "Oak"
knoten search gard
knoten backlinks "Water"
knoten append "Oak" --body "Planted in spring."
knoten rename "Water" "Rain"
knoten inbox add "Call the gardener"
```

A note is named by its title, and capital letters do not count. After `rename`, the old title still works, so `[[Water]]` leads to the note "Rain".

`knoten edit "Oak"` opens the text in the editor that the variable `EDITOR` names. If it is not set, name one: `EDITOR=nano knoten edit "Oak"`.

If you delete a note, it goes to the trash:

```bash
knoten delete "Oak"
knoten restore "Oak"
knoten history "Oak"
```

[Commands](commands.md) has all of them. Both ways work on the same notes, also at the same time.

## Sorting notes

Each note has a kind: a **source**, such as a book, **literature**, which is what one source says, a **note** of your own, or an **entity**, such as a person or a topic. Whatever is not sorted yet is in the **inbox**, where no rule applies. Types such as `book`, `idea` or `person` say more, and each type has the properties that such a note needs:

```bash
knoten create "Ann Example" --kind entity --set-property type=person
knoten create "The Garden Book" --kind source --set-property type=book --set-property authors="[[Ann Example]]"
knoten list --type book --property authors="Ann Example"
```

You can begin without all of this, and sort later. [Kinds, types and properties](sorting.md) has an example from a source to an idea, and shows how to add types of your own.

## Agents

An agent, such as a coding assistant, uses knoten through the same commands as you. Instructions tell it how:

```bash
knoten skill install
```

They also tell the agent to read your types first, so that it sorts new notes as you do. The command puts them in `~/.config/agents/skills/knoten/`, where several agents look for them. `--claude` puts them where Claude Code looks. If the agent does not find them there, [Commands](commands.md#agents) shows how to choose another place.

**What an agent must not see, hide:**

```bash
knoten hide "Rain"
```

In the browser, that is the switch "Hidden from agents", and it works at once. Agents are not told that the note exists. But a note that they can read keeps its text: if "Oak" has the link `[[Water]]`, they read that word.

To make a program an agent, set the variable `KNOTEN_AGENT` where it runs. You can try what it sees:

```bash
KNOTEN_AGENT=helper knoten search rain
KNOTEN_AGENT=helper KNOTEN_AGENT_ACCESS=read knoten list
```

The first command must say "Nothing was found.", and "Rain" must not be in the list of the second one.

`KNOTEN_AGENT_ACCESS` is `read`, `append` or `write`. Without it, the agent may write. It can never hide or show a note, or remove one for good, and "History" shows what it changed.

**On your computer, this is a rule and not a lock.** A program that runs as you can leave the variable out, or read the key. For a real lock, run the agent where it cannot read your files, and give it a [token for the server](server.md#agents).

## Backups

```bash
knoten backup ~/knoten-monday.db
```

This writes a complete copy and checks it, also while knoten runs. It never replaces a file, so give each backup a new name. A backup is encrypted with the same key as the database. Keep backups on another disk, and the key somewhere else than the backups.

**Do not copy the database file yourself**, neither to make a backup nor to bring one back: the newest notes can be in a second file beside it.

To bring one back, stop `knoten open` or `knoten serve` first:

```bash
knoten backup restore ~/knoten-monday.db
knoten check
```

It asks before it replaces anything, and keeps the database that it replaces, so you can go back. It prints the name of that file. Delete it when you no longer need it.

For a single note you need no backup: the trash and "History" have it.

**If the device syncs with a server, a restore does not undo changes.** The next sync brings everything that the server has, also what was deleted since.

## Encryption and the key

The database is encrypted, and so are its backups. The key is a small file of its own. `knoten status` shows the database, and [Where things are](commands.md#where-things-are) says where the key is.

- **If you lose the key, the notes in this database and all its backups are lost.** There is no other way in, and no password that helps.
- Whoever has the key and the file can read everything. On a computer that you could lose, also encrypt the disk, because both are on it.
- Encryption protects the file, not a computer that someone else controls while knoten runs.
- **An export and a text that is not saved yet are not encrypted.**

Each device has its own key. So if you [sync](#two-or-more-devices) and lose the key of one device, the notes are still on the server and on the others. What was not synced yet is lost. To start again on that device:

1. Stop knoten.
2. In the folder of the database, move `knoten.db` to another folder, and with it every file whose name starts with `knoten.db-` or `knoten.db.replaced-`. Leave `knoten.db.connection` where it is: it has the pairing with the server.
3. Make a new database with a new key, and get the notes:

    ```bash
    knoten init
    knoten sync
    ```

## A server of your own

You need one only to use several devices, or to reach your notes from any browser. It is the same program, on a computer that is always on:

```bash
knoten init
knoten password set
knoten serve --public-url https://notes.example.org --trusted-proxy 127.0.0.1
```

It needs a reverse proxy in front of it for HTTPS. [Installing knoten](install.md#on-a-server-of-your-own) has the steps, and [The server](server.md) the details: the proxy, passwords, tokens and what is not protected.

**The server can read your notes.** Use a computer that you trust.

## Two or more devices

Each device has all notes in a database of its own, so you can read and write without a network. The devices do not talk to each other, only to the server.

### Pairing a device

On the server, make a code. It works once and for 10 minutes. The settings of the web pages can make one too, under "Devices".

```bash
knoten device add --public-url https://notes.example.org
```

On the device, make a database if there is none yet, and give the code when `knoten connect` asks for it:

```bash
knoten init
knoten connect
knoten sync
```

If both already have notes, both get all of them. `knoten duplicates` then lists notes that have the same title. **Do not send the code to anyone**: whoever uses it first can read and change every note.

### Every day

While `knoten open` or `knoten serve` runs on a device, it syncs by itself: a few seconds after a change on the device, and at least once a minute. `knoten open` also syncs when you close its last window. While knoten is closed, nothing syncs. Without them, use

```bash
knoten sync
knoten sync status
```

`sync` exchanges everything now. `sync status` only shows how things are: what waits to be sent, and the problems of the last try.

In the browser, an icon in the top bar shows whether everything is synced, and a click on it syncs at once. The start page says the same in a sentence, with the button "Sync now". Both are there only if the database is connected to a server. The settings show more, under "Sync with a server". After an error, or if the server had no room for a note, knoten waits a while before it tries again, and "Sync now" does not always shorten that: [The server](server.md#your-own-devices) says when.

**Hiding a note works on the device at once, and on the server only after the next sync.** Until then, an agent that uses the server can still read it. `knoten sync status` says so. If it is urgent, hide the note on the server itself, or run `knoten sync`.

### Conflicts

If a note was changed on two devices, knoten puts both changes together. Only when both changed the same place, it cannot know what is right. Then the version of the server stays, and that of the device becomes a note of its own, such as "Oak (conflict, 2026-12-30, laptop)". Nothing is lost.

**The web pages then show a link "Conflicts"**. Its pages show what differs between the two versions, and you choose what to keep. `knoten sync` also tells you when this has happened. In the terminal, this finds such notes:

```bash
knoten search conflict
```

There, read both, put what you want to keep into the first note, and delete the other one.

Two devices can also change your types differently. "Conflicts" shows that too: see [If two devices have changed the schema](sorting.md#if-two-devices-have-changed-the-schema).

### Stopping, and a lost device

`knoten disconnect` on a device ends the sync there. Every note stays on both sides. It asks first if agents can perhaps still read notes on the server that are hidden here. Then remove the device on the server:

```bash
knoten device list
knoten device remove laptop
```

**If a device is lost or stolen, do this first.** From then on it gets nothing new and can send nothing. The notes that are on it stay there, and so does its key: only an encrypted disk keeps them from being read. If you were logged in to the server in the browser of that device, also set another password with `knoten password set`, which ends every login. If agents used a token there, revoke it too, with `knoten token revoke`.

[Sync](commands.md#sync) and [Your own devices](server.md#your-own-devices) have the details, also what to do when something waits for you.
