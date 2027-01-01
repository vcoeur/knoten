# From knoten 1 to knoten 2

knoten 2 knows what a note is: a source, what a source says, something that you wrote, or a person or a topic. [Kinds, types and properties](sorting.md) explains it. Your notes from knoten 1 do not have this yet, so the update has two parts: the new program, and then one command that converts the notes, `knoten convert`.

**Do all of it on one day.** knoten 1 and knoten 2 do not sync with each other. And until the notes are converted:

- **Nearly all of them are listed under "To repair"**, although nothing is wrong with them.
- The inbox looks almost empty, because what you captured with knoten 1 has an old kind.
- A book cannot get a person as its author if the note of this person is an old one.

No note is lost by the update. If you have no server, leave out everything about the server and sync.

## Before the update

1. **Sync every device a last time with knoten 1**, and look whether something waits:

    ```bash
    knoten sync
    knoten sync status
    ```

    This also keeps deleted notes deleted. If you delete a note on one device and convert it on another one before they have synced, it comes back.

2. Save what you have open in the browser, and close all pages with your notes.
3. Stop knoten on every device. **Version 1.1.0 does not stop when you close its windows**: if you started it from the menu, right-click the entry "Knoten" and choose "Stop Knoten". [Updating on your computer](install.md#updating-on-your-computer) has the command for that too.
4. **Make a backup on the server and on each device**, and keep the old program. An old program cannot open a database that knoten 2 has opened.

## The update

1. Update the server first: [with systemd](install.md#updating-on-a-server), or [as a container](install.md#as-a-container). Its first start can take longer than usual, because it reads all notes again: with thousands of notes, about 5 to 15 seconds.
2. Update each device, as [Installing knoten](install.md#updating-on-your-computer) shows. There too, the first command takes longer. Then sync:

    ```bash
    knoten check
    knoten sync
    ```

3. Load every page again that is still open. An old page says "Not saved. Something went wrong in the server." Its text is not lost: load the page again and choose "Bring it back".

## Converting the notes

Do this once, on one device. Without any device, do it on the server.

1. Look at what would happen. This changes nothing:

    ```bash
    knoten convert --dry-run
    ```

2. Convert, and sync:

    ```bash
    knoten convert
    knoten sync
    ```

3. Sync the other devices. They get the result, so `knoten convert` has nothing to do there. If two devices have converted the same notes before they synced, they still end up the same.

For 5,000 notes, this takes about 7 seconds. You can stop it with Ctrl+C and run it again: it goes on with what is left. You can also go on working meanwhile.

| Kind in knoten 1 | What it becomes |
|---|---|
| `person`, `topic` | An entity of the type `person` or `topic` |
| `journal` | A note of the type `journal`. Its `date` comes from its title, if that begins with a date such as `2026-12-31` |
| `note` | A note of the type `draft`. With the tag `#inbox`, it goes to the inbox |
| `fleeting` | An entry of the inbox |
| `source`, `literature` | The same as before. It is listed if something is missing |
| Any other kind | An entry of the inbox, with the property `old-kind` |

- **No text and no title changes.** Each converted note gets a new version, so "History" still shows the old one. The date of its last change stays.
- **A value that does not fit is kept** under another name: an own `type` as `old-type`, and an own `date` as `old-date`. A type that fits stays, such as `organization` for a note of the kind `person`.
- A note that has a `type` already keeps it. If the schema does not know this type, the note is listed: add the type to the schema, and all its notes fit.
- **Hidden notes are converted too, and stay hidden.** So are those in the trash, which stay there.
- If you have renamed a type such as `topic` before the conversion, the notes get its new name. If you have removed it, they go to the inbox, and the dry run says so.
- Only you can run it, never an agent.

## What is left to repair

At its end, the command lists the notes that do not fit the schema, for example a source without a type or a book without authors. They stay as they are. `knoten problems` lists them again, and so does "To repair" in the browser. There is no hurry, and nothing breaks if you leave them.

Then tell your agents and programs:

- Run `knoten skill install --force` on each device, so that agents know the kinds and types.
- A program that uses the HTTP API must ask at `/api/v2`. At `/api/v1` it gets the error `old_address`. Its token stays the same.
- `knoten schema --json` shows the schema of the notes now. The list of the commands is at `knoten schema commands --json`.

## What you can see while only one side is updated

Nothing is lost, and no note moves. What you write on a device waits there, and one `knoten sync` after the update sends all of it.

| Where | What it says |
|---|---|
| `knoten sync` of knoten 1, with an updated server | "the server has another version of sync than this program: it has 2, and this program 1. Update the older one". Update the device |
| `knoten sync` of knoten 2, with an old server | "it has 1, and this program 2. Update the server" |
| `knoten connect` of knoten 1, with an updated server | "the calls of this server are at /api/v2 now. A device with knoten 1 must be updated before it can connect" |
| `knoten serve` or `knoten open` that was running on the device | Its log says that sync has stopped. Start it again after the update |

**A note that you hide on a device stays readable for agents on the server** until both are updated and have synced. If it is urgent, hide it on the server too.

## Going back to knoten 1

Put the old program in its place again, and restore the backup from before the update: [Installing knoten](install.md#updating-on-your-computer) has the commands for a device, and [for a server](install.md#updating-on-a-server). knoten 1 refuses the database of knoten 2 with the error `newer_version`, so you need the backup.

- **Everything that was written since the backup is lost**, and so is the conversion. Export it first if you want to keep it: `knoten export FOLDER --include-hidden`. The files are not encrypted.
- Go back on the server and on all devices. Otherwise they do not sync.

A single note cannot go back to its old kind, because knoten 2 does not know it. "History" still shows the note as it was, and you can give it another kind or type at any time.
