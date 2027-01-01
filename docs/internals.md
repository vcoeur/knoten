# How knoten works

This page is for developers, and for users who want to know exactly what happens to their notes: how they are stored, what an agent can learn, how sync works, and what is not protected. You do not need it to use knoten: [the guide](guide.md) is for that.

knoten is written in Go. The code is in [the repo on GitHub](https://github.com/vcoeur/knoten), and the names of files and folders on this page are those of the repo.

## Storage

All notes are in one SQLite file, which can be encrypted. The code is in `internal/store/`, and no other package may create, open or copy that file.

While the database is open, SQLite keeps two more files beside it. `<name>-wal` holds recent changes, and after a crash it can be the only copy of recent notes. `<name>-shm` is its index, which the running programs share. **Never delete or move either of them by itself.** Deleting the index while a program has the database open can lose confirmed changes. The next normal opening after a crash puts everything back into the database. A copy of the database file alone can lack the newest notes: use `knoten backup`, which always writes a complete copy.

What the storage layer guarantees:

- A change is confirmed only after it is written to the disk, and it is saved completely or not at all.
- A missing, wrong or malformed key is refused without changing any file.
- Every page of the main file has a checksum, so damage by the disk to that file is reported instead of returned as text. This does not cover `<name>-wal`: see below.
- A backup can be made while other programs write. It is compared with its source and checked in full before it gets its name, and it never replaces a file.
- A program that is older than the database's schema stops writing to it, even if it was already running when the schema changed.
- If the SQLite library fails, for example because it needs more than the 256 MB that one connection can use, the call returns an error. Its locks are released, and the program can go on with a new connection. The change is not confirmed, but it may have been saved, if the failure came after the commit. So look before you repeat it: adding the same text again would add it twice.
- If the disk is full, saving goes on as long as `<name>-wal` can grow. After that, each change that could not be saved is reported as an error.

What it does not protect against:

- Damage to `<name>-wal`. If the disk changes that file while the database is open, wrong text can be returned and then stored as if it were right. If it happens after a crash, SQLite drops the damaged change and every later one, without an error. Changes leave this file regularly, so it holds only recent ones.
- Deliberate changes. Someone who can write to the file can put back an older copy of it, or of a part of it.
- A lost key. Without the key, an encrypted database and its backups cannot be read.
- Reading the key from the memory of a running program.

### Restoring a backup

**Do not copy a backup over the database.** If an old `<name>-wal` is still there, as after a crash, SQLite applies it to the restored file and destroys it.

`knoten backup restore` does it safely.

- It copies the backup, checks the copy in full with the backup's key, and only then touches the current database.
- It keeps the replaced database, with its `-wal` file, as `<name>.replaced-<date>-<time>`. Restoring that one undoes the restore. Nothing deletes it for you.
- If the disk has too little room, it fails and leaves the current database as it was.
- It refuses while a program has the database open. This relies on file locks, which some network drives do not support. Keep the database itself on a disk of the computer, never on a network drive: SQLite's write-ahead log does not work over a network, so notes could be lost.
- It refuses a backup that another program changes during the copy. On Windows, it also refuses one that a program has open for writing, and until the copy is made, nobody can write to the backup, rename it or delete it. A network drive may not stop programs that run on its own server. So copy a backup from there to this computer first, and restore the copy.
- If it is killed during the swap, there may be no database at the usual place. Nothing is lost: run it again, or restore the `.replaced-` file. Until then, opening or creating a database there fails with an error that names that file.
- If it is killed just before the swap, a `<name>.replaced-…-wal` file can stay without its database. It is a copy, and you can delete it if `<name>` is there.

Creating, backing up and restoring first build a hidden `.knoten-unfinished-*` folder. If the program is killed, that folder stays, and the next of these operations in the same place removes it.

### Free space

Deleting content does not make the file smaller by itself: the space is kept for later content. `knoten compact` gives it back to the disk, while other programs keep working.

### Encryption key

A key is 32 random bytes, written as 64 hexadecimal digits. It comes from an ordinary file that only its owner can read (`chmod 600`), or from the environment variable `KNOTEN_KEY`. A backup uses the key of its database. On Windows, knoten does not check who can read the key file or `<name>.connection`: they have the rights of their folder, so keep them in your own user folder.

## Notes

The code is in `internal/notes/`. It holds every rule about notes. The command line in `internal/cli/` and the server in `internal/server/` call it and add no rules of their own. [Sync](#sync) does the same.

### What a note is

- A **title**. Creating or renaming a note is refused if another note that is not in the trash has the title. Case does not count, accents do. A title cannot contain a line break, `[[`, `]]`, `|` or `#`, or end with `\` or with a `]` that nothing opens, because a link could not name it.
- A **body** in Markdown, kept byte for byte. It must be valid UTF-8, and it can have up to 10 MB (10,485,760 bytes).
- A **kind**: `source`, `literature`, `note`, `entity` or `inbox`. A new note without one goes to the inbox. Notes from before version 2 can have any other word of lowercase letters, digits and hyphens, and keep it until somebody changes it.
- A **type**, in the property `type`. [The schema](#the-schema) says which types each kind has.
- **Properties**, a JSON object. Keys are sorted, and numbers keep the digits they were written with. A key given twice is refused. [The JSON text of properties](#the-json-text-of-properties) describes how it is stored.
- **Aliases**, other titles that links can use.
- A **hidden** switch: agents never see a hidden note.

These limits keep one note from making later saves slow, or from needing too much memory:

| What | Limit |
|---|---|
| Body | 10 MB, 500,000 lines, 1,000,000 words in total and 100,000 different words |
| Title, each alias, the kind, and the name and media type of an attachment | 1,000 bytes each. For a title or an alias, this also counts for the form used to compare it, without its case, which can be a little longer |
| Title, aliases and properties together | 1 MB |
| Links in the body, tags, aliases and attachments together | 20,000 |

A note or an attachment over a limit is refused with an error that names the limit. What leaves the content as it is, is never refused for this reason: moving a note to the trash, restoring it under its own title, purging it, and hiding or showing it.

A link target or a tag of more than 1,000 bytes stays in the text, but it is not recorded as a link or a tag. No note can have such a title.

Links in properties have a limit that refuses nothing: the first 5,000 are recorded, in the order below, and further ones only stay in the text. knoten 1.0 does not know these links. If they counted for the 20,000, a device and a server of different versions would not accept the same notes.

### The schema

The schema says which types and properties there are, and what a note of each type needs. The owner can change it, and agents can read it. The code is in `schema.go`, and the rules for notes are in `fit.go`.

**The schema is stored as a note**, so that its history, sync, merging, `Check`, `Repair` and backups work as for any other note. It has the fixed id `00000000-0000-4000-8000-736368656d61` and the kind `schema`. Each definition is one property of this note:

| Property of the note | Value |
|---|---|
| `type <name>` | `kind`, `meant_for`, and the lists `requires` and `suggests` with names of properties |
| `property <name>` | `form`, which is `text`, `number`, `date`, `url`, `link` or `file`, then `several`, and for links `to` with a `kind` and `types` |
| `today` | The type of the note that `Today` makes |

So changes of different definitions on two devices are merged, and two changes of the same one give a conflict note, as for any property. Such a merge can leave a definition that names a type or a property which is gone. Nothing fails because of that. A definition that this version cannot read stays as it is when something else is saved. So does a field that it does not know, also when the definition itself is changed.

**Its first revision is the same in every database, byte for byte.** A migration inserts it, with a fixed id, date and hash. So two databases that changed their schema before their first sync have a common start, which a merge needs. It can never change after a release: a later version changes the schema with a revision, or not at all.

**No list, search, link, count or export shows this note**, and no call can read, change, hide or delete it by its id: `Viewer.sees` leaves it out, for the owner too. Only `Schema`, `CheckSchema`, `SaveSchema`, `RenameType`, `RenameProperty`, and `SchemaRevisions` and `SchemaRevision` for its history reach it, and what works on whole databases: sync, `Check` and `Repair`. The state of sync counts it among the notes to send once the owner has changed it, so that nobody disconnects while a change of the schema waits. A conflict note of it is an ordinary note, which the owner sees among the conflicts. A device or a server refuses a revision of this note that is hidden, deleted or of another kind.

`type`, `source`, `date` and `files` are not in the schema, because knoten uses them itself. `source` leads to a note of the kind `source`, `date` is a date, and `files` holds files.

`SaveSchema` refuses a schema with an unknown form, kind, type or property in it, and one that takes a type away from its kind while a note of this kind has it. It also refuses two types, or two properties, whose names differ only in case, accents or Unicode form, such as `book` and `Book`. Sync can still bring such a pair. What was wrong before stops no other change. It changes no note.

#### A new name for a type or a property

`RenameType` and `RenameProperty` in `rename.go` change the name in the schema and in every note, in one transaction: everything is renamed or nothing. Only the owner can do it.

- **Each note gets a revision**, with the old one as its parent. So the history and the links stay, and sync takes the new name to the other devices as any other change.
- In the schema, the definition moves with all its fields, also those that this version does not know. The lists `requires` and `suggests`, the `types` of a link and `today` follow.
- **Hidden notes, notes in the inbox and notes in the trash are renamed too**, or they would come back with a name that nothing knows. So a rename also brings a note back to a server where it was purged, into the trash, if a device still had it there.
- **Every note keeps the date of its last change**, because nobody has worked on it. In the trash, this date is that of the deletion. `knoten export --watch` finds changes by their date, so it writes the new names when it next compares everything, within a minute.
- A new name is refused if another definition has it, or one that differs only in case, accents or Unicode form. `type`, `source`, `date` and `files` keep their names. Every literature note suggests the property `location`, whose name is fixed in the code: after a rename of it, they no longer suggest it.
- **A property is not renamed if a note has both names**, because one value would be lost. The error names these notes. In the trash, such a note stays as it is.
- If a note would go over a limit with the new name, nothing is renamed.
- If another device makes a note with the old name before it knows of the new one, sync does not change this note. It is then among the notes that do not fit the schema. If two devices give the same thing two different new names, each note becomes a conflict.
- **If another device changes the same definition meanwhile, one of the two schemas wins as a whole**, as in any conflict. If that is the one with the old name, all renamed notes are among those that do not fit. The same rename once more, on this schema, mends that and changes no note.
- **Nobody else can save during a rename**, and it takes 1 to 2 ms for each note: 4 to 9 seconds for 5,000 notes. Another program waits 10 seconds for its turn, and then its save fails with an error.

#### The notes of version 1

`Convert` in `convert.go` gives them a kind and a type of this version, and `PlanConversion` says what it would do. Only the owner can use them. [From knoten 1 to knoten 2](update-to-2.md#converting-the-notes) has the table of the kinds.

- **Each note gets a revision**, and keeps the date of its last change, as in a rename. So sync takes the result to the other devices. Hidden notes and notes in the trash are converted too, or a restore would bring back a kind that does not exist.
- **The result follows only from the note and the schema.** If two devices convert before they sync, both versions have the same content, and there is no conflict.
- Entities come first, because a source can only name an entity as its author.
- **It holds the lock for writing for about a quarter of a second at a time.** In a test with 5,000 notes, it took 6.4 seconds, and another save waited 0.4 seconds at most. Each step looks at its notes again, so a change in between is not lost, and a stopped conversion goes on with what is left.
- A type that was renamed is found in the history of the schema: in one revision, its name goes and another one has the same definition. If the type was removed, its notes go to the inbox with `old-kind`.
- It checks no rule, as sync does: a note that lacks something gets its kind all the same, and `Misfits` lists it. A note that would be over a limit stays as it was, and is reported.
- **It counts as a change of the note.** If another device has deleted the note and has not synced yet, the note comes out of the trash.

#### The rules for a note

- **A note in the inbox has no rules.**
- A source, a note and an entity need a `type` of their kind. A literature note needs a `source`, and can have a type.
- Every property that the type requires must have a value. `null`, an empty text and an empty list are none.
- A value has the form of its property. A list is only allowed with `several`. A property that is not in the schema can hold anything.
- A date is a text such as `2023`, `2023-05` or `2023-05-14`. A URL starts with `http://` or `https://`. A link is one `[[link]]` and nothing else, and a file is `attachment:` with a hash.
- A link leads to a note of the kind and the types in `to`. If there is no such note yet, that is fine, except for the `source` of a literature note.
- A source with literature notes cannot be deleted or get another kind.

**A save is refused only if it adds a problem.** So a new rule locks no old note, and a note with a kind from before version 2 can still be edited. The error lists the problems, each with the property, [a reason as a code](api.md#the-schema), the value, and a sentence. For a link to a wrong note, its text also names the kind or the type of that note, and what the schema allows.

**The rules are checked when a person or an agent saves a note, never by sync.** Two devices can each make a change that is right by itself, such as removing a type and using it. If one side refused the result, they would stay different for good. A restore from the trash is not checked either.

**An agent gets the same answer for a link to a hidden note as for one that leads nowhere.** It can delete a source whose literature notes are all hidden: a refusal would tell that they exist.

All checks of one save have 5 seconds together, because they hold the lock for writing. Then the save is given up with `ErrTooSlow`.

#### Notes that do not fit

`Misfits` in `misfits.go` lists the notes that break a rule, page by page, the last created first. Sync, an import and a change of the schema can leave such notes, and so can a change of another note: a literature note is in the list as soon as its source is gone, also if only an alias was removed. Nothing is stored about it: each call judges all notes again. A page has at most 20 problems of each note, and the number of the others. Each text in them is cut after 100 bytes, or an agent could make a page of 100 MB. Notes in the inbox and in the trash are not in it.

`NewMisfits` does the same for a schema that is not saved yet, and lists only what the change would make wrong.

An agent sees only the notes that it can read, and a link to a hidden note counts as one that leads nowhere.

### Links and tags

- `[[Title]]`, `[[Title#heading]]`, `[[Title|text]]` and `[[Title#heading|text]]` lead to the note with that title, or else with that alias. If several notes have the alias, the last one to get it wins. Since when a note has an alias follows from the parents of its revisions, so it is the same on every device.
- A link by title wins over one by alias. So a new note takes over the links that led to another one by an alias, whoever makes it.
- Links are looked up when they are read. A link to a note that does not exist yet works as soon as it does.
- Renaming a note keeps its old title as an alias and changes no other note.
- `#tag` starts with a letter and can contain letters of any alphabet, digits, `-`, `_` and `/`. Tags are stored in lowercase. A `-`, `_` or `/` at the end is not part of the tag.
- Links and tags inside code or HTML do not count. Neither do tags in headings, in links and in web addresses.
- **Links in properties count like those in the body**: in the lists of links and of backlinks, in the graph, and among the links that lead nowhere. They are read from every text among the values, also in lists and in objects within objects, but not from the names. Such a text is not Markdown, so code or HTML around a link does not hide it. They come after the links of the body, in the order of the sorted names, so they are the same on every device. A `#tag` in a property is no tag.
- The web pages show links only in properties of the types text and list, and not in a value that is a web address as a whole. So a note can be among the backlinks because of a property in which the pages show no link, such as an object that is edited as JSON.
- Lists more than 20 levels deep, and quotes more than 40 levels deep, are read as plain text. In a mix, a list counts as two quotes. This keeps the time to read a note in step with its length.

Two notes can still share a title: an agent is not told about a hidden note with the title it chooses, and sync brings together notes made on two devices. `EqualTitles` lists them. Links with such a title lead to a hidden note first, which only the owner can see, then to the oldest note, then to the one with the lowest id.

### Changes and history

Every change adds a revision that holds the note in full: title, body, kind, properties, aliases, hidden switch, and whether it is deleted. It also records its own date, the date when the note was created, and who made it: the owner, an agent by its name, or an import. Saving without a change adds none, unless an edit names the new revision (`Change.RevisionID`). It then has the same content as its parent. The web pages name each revision and each entry of the inbox (`CaptureAs`), so that they know after a lost answer whether it was saved. An earlier request that still arrives started from the revision before, so it is refused. Only the owner may give an id, because whether it is free can tell of hidden notes. It must have the form that knoten makes, and that of a revision cannot start with `HIDDENBY` (see [Sync](#merging-two-versions)). The time in it means nothing: where an order uses ids, it is only between equal dates.

- An edit names the revision it started from. If the note has another one by now, the edit is refused and the current note is returned with the error. Adding text at the end of a note is the exception, because it replaces nothing. The text starts on a new line, and that line end is always a plain LF.
- Deleting moves a note to the trash and frees its title. Restoring is refused if another note has taken the title, unless a new title is given.
- Purging removes a note from the trash with its whole history. The bytes can stay in unused parts of the file until something else is written there.
- An imported note keeps its id, its creation date and the date of its last change. Dates before year 1, after year 9999, or more than 5 minutes in the future are refused.
- A note that was already deleted is imported into the trash directly, with its deletion date. It needs no free title. As for every note in the trash, the date of its last change is then that of the deletion.

### The hash of a revision

Each revision has a SHA-256 of these fields, in this order. Each field is written as its length in bytes, as an 8-byte number with the highest byte first, and then the bytes themselves, in UTF-8.

1. `knoten revision 1`. The number is that of this format.
2. The id of the revision.
3. The id of the note.
4. The id of the parent, the revision that this one replaced. Empty if there is none.
5. The id of the second parent. Empty except for a merge.
6. `true` if a parent was withheld, otherwise `false`. See below.
7. The date of the revision, in milliseconds since 1970 UTC, as a decimal number.
8. The date when the note was created, in the same form.
9. The author: `owner`, `agent:` followed by the name of the agent, `import`, `sync`, `conflict:` followed by the id of a note, or `withheld`. [Sync](#sync) describes the two that it uses.
10. The title.
11. The kind.
12. The body.
13. The properties, as the JSON text described below. `{}` if there are none.
14. `true` if the note is hidden, otherwise `false`.
15. `true` if the note is in the trash, otherwise `false`.
16. The number of aliases, as a decimal number, and then each alias as a field.

An example, with the length and the text of each field, and the result:

<!-- hash example -->
```
17 "knoten revision 1"
26 "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
36 "01a2af23-c32c-7cf9-ba30-a47149ff8998"
26 "ZYXWVUTSRQPONMLKJIHGFEDCBA"
0 ""
5 "false"
13 "1800000000000"
13 "1700000000000"
12 "agent:scribe"
5 "Été"
4 "note"
6 "Hello\n"
13 "{\"year\":2026}"
4 "true"
5 "false"
1 "2"
6 "Summer"
8 "Holidays"
SHA-256 ed3b2084956ec98c9fd3cf2c8609924882f9c03367c3225f79cebc752ef379f6
```

A device that uses an agent's token must not learn of the revisions made while a note was hidden, nor who made a revision. So it will receive some revisions in another form: the id of a parent that it cannot have is left out, field 6 is `true`, the author is `withheld`, and the hash is computed again for this form. `Check` accepts such gaps in a history. The id of the revision stays the same, so its hash can differ between two devices, and only the id tells which revision it is.

### The JSON text of properties

The hash covers this text, so every program must write the same one:

- There are no spaces or line breaks between the parts.
- The keys of every object are sorted by their bytes in UTF-8. JavaScript sorts in another order: it puts U+1F600 before U+FFFF, and UTF-8 puts it after.
- Lists keep their order, and numbers are written exactly as they were given: `1.50` stays `1.50`.
- In keys and texts, only these characters are escaped:
    - `"` as `\"` and `\` as `\\`
    - U+0008, U+0009, U+000A, U+000C and U+000D as `\b`, `\t`, `\n`, `\f` and `\r`
    - the other characters below U+0020 as `\u` and four lowercase hexadecimal digits, such as `\u001f`
    - U+2028 and U+2029 as `\u2028` and `\u2029`
- Every other character is written as itself in UTF-8. That includes `/`, `<`, `>`, `&`, `é` and U+007F.

A device that receives a revision must keep this text as it is. Reading it and writing it again with another library can change it, and then the hash is wrong.

### Search

Search ignores case and accents, and finds `œ` as `oe`, `æ` as `ae` and `ß` as `ss`. Every word must be present, the last one may be incomplete, and `"double quotes"` keep words together. A query of one letter only finds that letter as a whole word. A query uses its first 1,000 bytes, and in them its first 16 words, those between quotes included. Repeated words count once.

Results come in this order:

1. The note whose title is the query. Case does not count here, accents do.
2. Notes with all the words in their title.
3. Notes with all the words in their title and aliases together.
4. The other notes.

In each group, the note that was changed last comes first. How often a word occurs does not count: to rank by that, SQLite needs memory for every place of every word, so one note with a repeated word could make searches fail.

One need for memory has no limit yet. If the last word of a query has one letter, or four and more, SQLite holds every place of the words that start with it, in all notes together, at up to 4 bytes for each. A search that would need more than 256 MB fails with an error. The complete word between quotes is still found.

The part of a text that a result shows is its start if looking for the words in all these texts takes more than a second.

Words are separated by spaces and punctuation, so in Chinese, Japanese or Thai only the start of a run of characters is found.

### Filters by properties

A list and a search can keep the notes of a type, and those with certain properties, up to 20 together. All must match. The table `note_properties` has one row for each value, so a filter looks up an index.

- A value is a text, a number or `true` and `false`, alone or directly in a list. Objects and lists in lists are not found. A number is compared as it is written: `4.5` does not find `4.50`.
- **Case and accents do not count in a value**, but they do in the name of the property.
- **A link is found by the title and by every alias of the note that it leads to**, or by what is written in it if it leads nowhere. Accents count there, as in every title. Only a value that is one link and nothing else is a link here.
- **A year or a month also finds the dates in it**: `2023` finds `2023-05-14`.
- The first 5,000 values of a note are recorded, up to 1 MB together with the name of each: `type` first, then `source`, and then in the order of the sorted names. So the type of a note and the source of a literature note are always there. A name of more than 1,000 bytes is left out, and so is such a value, except a link: its title is recorded, however long its text or heading is. No note is refused because of this.
- A link to a hidden note is for an agent the same as one that leads nowhere, so it finds such a link only by what is written in it.

### Attachments

A note refers to an attachment by writing `attachment:<hash>` anywhere in its body or properties, usually as `![A map](attachment:<hash>)`. The hash is the SHA-256 of the content. This was preferred to `![[file name]]` because it is standard Markdown, two files can have the same name, and a hash still means the same file on another device.

The same content is stored once, under the name of its first upload. Uploading it again repairs it if it was damaged. `RemoveUnusedAttachments` removes what no note and no revision mentions, even in code or HTML.

A note can mention an attachment whose content is not there, for example because a device has not sent it yet. Then the error is `ErrContentMissing`, which is also an `ErrNotFound`. An agent gets it only if a revision that it can see mentions the attachment. `WantedFiles` lists what is missing.

### What agents can see

An agent has a name, and read, append or write access. Append access allows new notes, new attachments and text added at the end of a note. Only the owner can hide or show a note, purge, remove attachments, check and repair.

An agent is never told that a hidden note exists. This has these effects:

- **An agent can create a note with the title of a hidden note.** A refusal would reveal the hidden one. The owner then has two notes with that title, and the owner's links lead to the hidden one.
- An agent cannot refer to an attachment that it cannot see. The error is the same as for one that does not exist.
- What happened to a note while it was hidden stays out of the history that an agent sees, even after the note is shown again.
- An agent is never told who made a revision, not even for its own. Otherwise it could learn the names of other agents.
- An agent that uploaded a file loses sight of it when unused attachments are removed, if only hidden notes have it. It also gets back the name that it gave, not the owner's.

Some traces remain. How long it takes to follow links depends on all notes, also on hidden ones, and the server gives it up after 5 seconds. If you create a note hidden and show it later, its creation date and its id tell when it was made. If you put a file of a hidden note in a visible one too, agents can see the name of its first upload. A name only travels with the content, so the same happens if a server and a device each had the file before. **Then this is so even if an agent uploaded the file on one side**: once a visible note names it, agents on the other side see the name that the owner gave there, and so learn that the owner has the file. An agent needs the same content for that. Uploading a file that is already stored takes a few milliseconds longer.

This is a rule that knoten applies, not encryption: a program that can open the database file with its key can read everything.

### The notes consulted last

The web pages tell the server which notes you open. The table `consulted_notes` keeps the last 200 of them in their order, without a date. Opening a note is no change of it: it makes no revision and draws no number for sync.

- **The list belongs to one database.** No sync takes it to another one, and only the owner can read it or add to it.
- A note in the trash keeps its place but is not shown. A purge removes it from the list.
- It cannot be computed from the notes, so `Repair` keeps it, and only removes entries without a note. `Check` finds these as rows that refer to nothing.
- A backup has the list, and restoring it brings back the list of that time.

### Checking and repairing

`Check` tests the database file, then compares every note with its latest revision, every revision and attachment with its hash, and search, links, tags, the values of properties and the numbers for sync with the notes. It names the note that each problem belongs to. `Repair` rebuilds search, links, tags and the values of properties in short steps, so other programs can work, but a search can miss notes until it is done. It never changes a note, a revision or an attachment, so it cannot bring back damaged content: that needs a backup. An attachment that a note mentions and that is not there is no problem for either: it can still come from another device, and a text can give any hash as an example.

- If `Check` reports damage in `search_owner` or `search_agents`, run `Repair` and then `Check` again.
- Search, links, tags and the values of properties are marked with the version of the rules that made them. When a new version of knoten has other rules, it rebuilds them as it opens the database.
- If a program saves a note before its turn in a rebuild, the rebuild still does that note.
- If the whole file is replaced by an older copy, `Check` finds nothing wrong.

## Sync

One server keeps the notes that all devices of the owner share. A device takes over what is new there, merges it with its own changes, and sends the result. **The server never merges: it accepts a change only if it continues from the revision that it has.** So its history only moves forward, also when its own pages and agents change notes.

The rules for both sides are in `internal/notes/`: the comment at the start of `sync.go` shows one round. The server offers them to paired devices with [a few calls](api.md#sync). The side of the device is the library `internal/sync/`: it pairs a database with a server, and runs one round over HTTP. [The commands for sync](commands.md#sync) use it, and `knoten serve` runs a round by itself after a change and every minute, or when the web pages ask for one.

### What each side knows

- Every change of a note, and every purge, gets a number that is never given again, and a random mark. A device remembers the last pair that it read, and the newest one that the server had at its last answer. **A server that was restored from a backup does not know these pairs any more.** Then the device compares everything, and sends again what is missing. This is why that newest pair comes with each change that is sent, also with a part of a note, each request for more changes, and each request for the revisions of a note. Nothing that such a server says makes a device confirm or forget something.
- A device remembers for each note which revision the server has. What differs from it waits to be sent. Changes that hide a note go first, also before the device takes over what is new, because agents can read the note on the server until then.
- **The web pages can ask for a sync at once** (`Device.SyncNow` in `internal/sync/`). This only wakes the loop that syncs by itself (`Device.Follow`), so no second round runs beside the first, and many requests give one more round at most. The pause after an error, or after a sync in which the server had no room for a note, stays: the server may have asked for it, or needs the time. Only the pause after the server could not be reached is cut short: nobody asked for that one, and the network can be back.
- **A device needs one lock for its database during a whole round**, also against other programs. Two rounds at once can lose a note: one of them compares everything after a restore, while the other still confirms what it received before. Reading and writing notes needs no such lock. The lock is on `<name>.syncing`, an empty file beside the database that stays there. A second round does not wait: it is refused.
- **A device keeps its server in `<name>.connection`, a file beside the database**: the address, the id of the server, its own id and name there, and its token. Only the owner may read it, as the key file (on Windows, [nothing checks this](#encryption-key)), and it is replaced as a whole. It is not in the database, so a backup of the database holds no token. Removing the file disconnects the device, and its notes stay.
- Received revisions wait in a table of their own until all of a note are there. Then the note changes in one transaction. What waits for more than a week is removed when revisions arrive the next time, also what a removed device has left. Everything that waits of a note is removed if one of its revisions is refused. Each sender can have at most 1 GB there. Each text is compared with its hash again before it is used.
- **Nobody else can save while a history is copied.** So a server takes at most 100,000 new revisions and 200 MB for one note in one step. A device has no such limit, because a new one needs whole histories.
- **The dates of aliases follow the history, which can need much memory.** A history is refused if its number of merges, times its aliases, is too high. The count depends only on the revisions, so it is the same on every side.
- **Both sides check each received revision with the same function**: its hash, the limits, the rules for titles, its author and its dates, and that its parents belong to the same note. A note that fails does not stop the others. The device records why, both for notes that it wants and for those that it sends, and tries them again.
- **A date in the future is accepted**, up to the year 9999. It comes from a clock that was wrong. Refusing it would keep the note away, or leave it visible although it is hidden. Such a note stays at the top of lists by date until that day, and its later changes have the same date.

### Files

- **The content of a file goes apart from the notes, and only if the other side lacks it.** Files go to the server before the notes that mention them, and to a device after them. So a note never waits for a file on a device, and a visible note on the server usually has its files. Changes that hide a note wait for no file.
- **Nobody remembers that the other side has a file.** The device asks before it sends, because a restored server can have lost files. The server keeps each file that it says it has for at least 23 hours, so that a clean-up does not remove it before its note comes. If the note takes longer, the device finds out when it asks about all files, once a day.
- **What hides a note is on the server before its files.** So a device asks for the files of all notes that changed since it began to list the files of the last round in which every file arrived, not only of those that still wait. It keeps the number of the newest change at that moment only in memory: a device that was stopped starts with the files of all notes.
- The content is compared with its hash and its size as it arrives, in pieces of 256 KB, each in a transaction of its own. The attachment exists only after the last one. An upload that ends early is removed, and one that was killed goes with the next `RemoveUnusedAttachments`.
- **A received file is only for the owner until a visible note mentions it**, even if an agent uploaded it on the other side. Both names go along, the one of the owner and the one of an agent, so that agents of the other side do not see the wrong one.

### Merging two versions

The merge starts from the newest revision that both versions share. There can be several, none of them before another: two devices that each merged the same two versions share both. Then the merge is computed from each, and different results contradict each other, as do more than four such revisions. The result is a revision with two parents, first that of the server, and its author is `sync`. Both versions stay in the history. `internal/merge/` compares the texts line by line.

If one side moved the note to the trash and the other one changed its content, it stays out of the trash. Another value of the property `type`, and another name for a property with the same value, do not count as such a change: a rename makes them in every note, and would bring back what was deleted elsewhere. The note in the trash then has the new name. A change that only moves equal values between properties looks the same as a new name, so a deleted note stays in the trash after it, too.

If the two contradict each other, or if the result would be over a limit, the server's version stays whole. The one of the device becomes a **conflict note**, "Title (conflict, date, device)":

- Its first revision has the author `conflict:` with the id of the first note. No agent can change that or learn of it.
- It has the aliases that the first note does not have, so links that led to the first note still do.
- It is in the trash if the version of the device was there.
- **It is hidden if one of the two versions is, and also when the first note is hidden later**, on any side. The owner can show it again.

**A conflict is open until its note gets another title or goes to the trash** (`OpenConflicts` in `internal/notes/`). Nothing else is stored about it, so the server and all devices agree.

The server and the devices each hide conflict notes by themselves. The revision for that depends only on the one before it, so all make the same one, with the same id, and there is nothing to merge. The id starts with `HIDDENBY` and follows from the content. No other revision can have such an id, so nobody can take it first and keep the note visible.

A purge removes a note only from the database where it is done. To remove it everywhere, purge it on each device and on the server. As long as the server or a device still has the note, it can come back: when it is changed there, and also unchanged when a device compares everything, for example after the server was restored. No list of changes names the purge, but its number is the newest one, so a device that has synced since notices when the server is put back to a backup from before the purge.

## Server

`knoten serve` is in two packages. `internal/access/` keeps the password, the sessions, the login links and the tokens, in tables of their own. `internal/server/` finds out who is asking, calls `internal/notes/` and writes JSON.

- **One table, `routes`, has every call and who may use it.** The server does not start if a call does not say it.
- The JSON comes from `internal/exchange/`, which the command line uses too. The kinds of errors are in one table there, each with its exit code and its HTTP status.
- Passwords are stored with Argon2id, and everything else that lets someone in as the SHA-256 of a random value of 260 bits.
- Only one server at a time can use a database. It keeps a lock on `<name>.serving`, an empty file that stays there. Commands do not need this lock and go on working beside the server. While it holds the lock, the server writes its address to `<name>.address`, where `knoten open` finds it. That file stays too, and only counts while the lock is held.
- **The server of `knoten open` ends after its last page has said goodbye** (`internal/server/open_pages.go`). At its last moment it refuses every new request, and looks in the database for a login link that nobody has used yet. If there is one, it stays. A second `knoten open` makes its link first, and then asks whether the server still answers. So either the server sees the link and stays, or the second one gets no answer, waits for the end and starts a server of its own. No window gets a server that is about to end.
- A database has at most 16 connections in one program, and its changes wait for each other before they take one.
- **What follows links or reads many notes is limited by time, not by a count** (`readBriefly` in `internal/notes/`), because no count of notes, links or aliases tells how long it takes. The limit is a minute, and 5 seconds for an agent on the server.
- **A list keeps only the page that is asked for in the memory of Go** (`queryPage` in `internal/notes/`). Agents choose how many links, tags and titles there are and how long, and only the memory of SQLite has a limit of its own.
- **Each token has at most four requests at work** (`takePlace` in `internal/server/`), and four uploads or downloads apart from these. The others wait before their body is read, so many at once need little memory.
- **Agents cannot keep the owner waiting for long.** Three things take turns, all with `internal/turns/`: reading more than one note or looking up a title (`inTurn`), notes over 1 MB (`oneAtATime`), and the changes of agents (`writeReading` in `internal/notes/`). All agents have one turn together, before they take a connection, and each of them waits for it with one request at a time. The owner has turns apart from theirs. A change of the owner can still come after one change of an agent. Calls that read one note, one revision or one file by its id or hash take no turn, because each one is short. They share the 16 connections with the owner, and the limit for each token keeps them few.
- **A device has one request at work, and no part of it takes the owner's turn.** All devices together have two requests that move revisions. They wait for that before their body is read, because it can have 68 MB. Then only one works at a time, with the turn for the large notes of agents. A change of the owner can still come after one change of a device.
- **A file of a device has a place of its own** (`movesFile` in the table of routes), one for each device, and takes no turn. Only a piece of it is in memory, and the database is free between two pieces. It needs more free space than notes do, which is checked again as it arrives.
- **The rights of a device are in one function**, `viewerForSync` in `internal/server/`. It gives those of the owner, because sync moves hidden notes and whole histories, and only the calls for sync use it.
- Who asks is looked up again after a body has arrived, because a login, a token or a device can have ended since.
- A save writes only the links and aliases that changed. The words for the search are written again when any text changed, and for the largest notes that takes most of the time.

## Web pages

The source is in `web/`: React and TypeScript, with CodeMirror as the editor. `make web` builds it into `internal/web/dist`, which is not in Git, and `internal/web/` puts these files into the program. `internal/server/pages.go` sends them, with a policy that allows scripts only from the server itself.

- **A note is saved only through `web/src/notes/`.** It keeps the open notes outside of the pages, so leaving a page or an answer that comes late loses nothing. Every change names the revision that was loaded, and a conflict is never decided without the user.
- The pages settle a conflict of sync in `web/src/notes/conflicts.ts`, always about the two versions that they have shown. The version that is not kept is in the trash or in the history afterwards. If a change had no answer, the next choice in this tab first makes a new revision without changes, so that the server refuses the earlier request if it arrives late.
- Text that is not saved is kept in the IndexedDB of the browser, less than a second after it was typed. Each browser tab has its own. If a tab is closed, the others offer its text.
- A property is sent as the JSON that the server gave, unless the user has changed it. So a number keeps its digits. What the form cannot show is edited as JSON.
- What the start page shows as consulted comes from the database, so it is the same in every browser.
- The types of the answers are written by hand in `web/src/api/documents.ts`. `make web-test` compares them with the answers of the real program.

## Development

You need Go 1.26 or later, and no C compiler. The web pages also need Node 22.22 or later. The Go tests do not.

| Command | What it does |
|---|---|
| `make go-build` | Builds `bin/knoten` |
| `make go-test` | All tests, with a short version of the data-safety gate |
| `make go-gate` | The full data-safety gate, and longer random tests of the notes, of sync and of merging. `KNOTEN_NOTES_SEED` repeats those of sync, and `KNOTEN_SYNC_SEED` the one with three devices over HTTP |
| `make go-lint` | Format check and `go vet` |
| `make go-cross` | Compiles for Windows and macOS |
| `make web` | Builds the web pages. Run `make go-build` after it |
| `make web-check` | Format, types and logic of the web pages |
| `make web-test` | Compares the web pages with the real program, and uses them in a headless Chrome. `KNOTEN_BROWSER` can name another Chromium. Run `make web` before it |

The data-safety gate stops and overlaps real processes that work on one database:

1. After a crash that leaves notes only in the WAL, bad keys are refused and no byte of any file changes. The right key then finds every confirmed change.
2. Backups made during constant writes are complete and undamaged, 20 times out of 20.
3. A process is killed at random moments while another reads and writes. Nothing confirmed is lost, no change is half applied, and no reader receives a wrong value.
4. A process is killed during a create, a backup or a migration, also while the WAL is moved into the file. Every finished file is good, no migration is half applied, and the unfinished files are removed later.
5. A process is killed during a restore. The previous database is always complete, and the restore can be repeated.
6. A process is killed while it releases free space, encrypted and not, beside one that reads and writes. Nothing is lost or damaged.

Run the full gate after any change to `internal/store/`, to how `internal/notes/` saves, or to the version of the SQLite library. It covers killed programs, not power cuts, and it has only been run on Linux.

### Changing the rules for search, links and tags

When a change makes knoten find other links, tags, words or values of properties in the same text, or compare titles differently, two versions must be raised together:

1. `derivedRules` in `internal/notes/index.go`, so that existing databases are updated when they are opened.
2. The schema version, by adding a migration in `internal/store/migrate.go`. If the tables do not change, the migration can be `SELECT 1`.

The second one makes older programs stop writing. Without it, an old and a new program that use the same database would each undo the other's work, and rebuild everything each time they open it.

### Libraries

| Library | Why |
|---|---|
| `github.com/ncruces/go-sqlite3` | SQLite with full-text search and encryption, without a C compiler |
| `github.com/spf13/cobra` | Reads commands and flags, and writes the help. Nested commands, flags anywhere and correct quoting are easy to get wrong. It is the usual library for this. `pflag`, which reads the flags for it, is also used directly to describe them. On Windows it adds `mousetrap`, which explains to someone who double-clicks the program that it needs a terminal |
| `github.com/yuin/goldmark` | A complete CommonMark parser. Only a real one can tell which lines are code, lists or paragraphs. The text inside a paragraph is read by our own code, because the library takes far too long on some hostile texts. It has no dependencies of its own |
| `go.yaml.in/yaml/v4` | Reads and writes the YAML properties at the start of Markdown files, for export and import |
| `golang.org/x/crypto` | Argon2id for the password. The standard library has no slow hash that needs much memory |
| `golang.org/x/term` | Reads a password from the terminal without showing it |
| `golang.org/x/text` | Unicode composition and case, for titles and search. The standard library has neither |
