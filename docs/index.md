---
title: knoten — linked notes in one encrypted database
description: knoten keeps your notes in one encrypted file on your computer and links them to each other. Browser pages, a command line, and sync through a server of your own.
---

# knoten

<p class="tagline">Notes, knotted together.</p>

knoten keeps your notes in one encrypted file on your computer, and links them to each other. You write them in Markdown, in a browser window or in a terminal. It is free and open source, under the MIT license.

## Who it is for

- **You write many notes that belong together**, and want to find them again by their words and by their links.
- **You want to keep them yourself**, on your own computer, without an account.
- **You are not afraid of a terminal.** You need one to install knoten and to start it. After that, the browser window is enough.
- **You use AI agents**, and want them to read or write some notes, but not all of them.

## What it looks like

```bash
knoten init     # Once: makes the database and its key
knoten open     # Shows the notes in a browser window
```

In the window you write a note, link it to another one with `[[Water]]`, and give it a tag with `#garden`. Each note shows which notes lead to it. There is a search, a history of every note, a map of the notes that are linked to a note, and a trash. Notes can hold files, diagrams and drawings.

The same in a terminal:

```console
$ knoten create "Oak" --body "A tree that needs [[Water]]. #garden"
Created "Oak"
  id        01a2ca02-0447-7f14-97dd-ee282cd4c5d2
  revision  QOIHH7XODB4BADN23GCI63AHZU
$ knoten search gard
01a2ca02-0447-7f14-97dd-ee282cd4c5d2  2026-12-31 03:50  inbox       Oak
    A tree that needs [[Water]]. #garden
```

- **Each note can say what it is**: a source, what a source says, your own thought, or a person or a topic. You can add types of your own, and what each type needs. Until you sort a note, it waits in the inbox: see [Kinds, types and properties](sorting.md).
- **Several devices:** each one has all notes, also without a network. They exchange them through [a server of your own](guide.md#a-server-of-your-own), which is the same program.
- **Agents** use the same commands, with JSON as the answer. A note that you hide does not exist for them. On your own computer, an agent could still get around this: [the guide](guide.md#agents) says how to prevent it.
- **Markdown files** can be imported, and all notes can be written as Markdown files at any time.

## What it does not do

- **There is no hosted service.** Without a server of your own, the notes are on one computer.
- **One database has one owner.** You cannot share notes with other people or write together.
- **It is not end-to-end encrypted.** Your own server can read your notes, so it must be a computer that you trust.
- **A lost key cannot be replaced.** Nobody can read the notes without it, and there is no password that helps.
- **The notes are not files.** You cannot edit them with a program that opens a folder of Markdown files.
- **There is no app for phones, and no installer with a menu entry.** On Linux, you can [add the entry yourself](install.md#starting-it-from-the-menu-on-linux). A phone can use the pages of a server, but they were only tested in Chrome on a computer.
- **The programs for macOS and Windows are not signed**, so these systems can warn about them. knoten was used and tested mostly on Linux.

## Where to begin

1. **[Installing knoten](install.md)**: on your computer, and on a server if you want one.
2. **[The guide](guide.md)**: from the first note to a second device, in the order in which you need it.
3. **[Kinds, types and properties](sorting.md)**: how to keep apart what you read and what you think.

You have used version 1? [From knoten 1 to knoten 2](update-to-2.md) says what to do, and in which order.

To look something up:

- [Commands](commands.md): every command, its flags, its JSON and its errors
- [Notes as Markdown files](markdown.md): the export and the import
- [The server](server.md): passwords, agents, HTTPS, backups, and what is not protected
- [The HTTP API](api.md): every call of the server
- [How knoten works](internals.md): for developers and careful users

The source is [on GitHub](https://github.com/vcoeur/knoten), and problems can be reported [there](https://github.com/vcoeur/knoten/issues). It is a personal project of [Alice Voland](https://vcoeur.com), without formal support.
