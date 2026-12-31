# Notes as Markdown files

knoten keeps notes in one database file. It can also write them as a folder of Markdown files, keep that folder up to date, and import a folder of Markdown files. The commands are `knoten export` and `knoten import`, see [commands.md](commands.md). The code is in `internal/vault/`.

## Export

An export has one `.md` file for each note that is not in the trash, and an `attachments` folder with the attachments that these notes use. The history of the notes is not in it: a backup keeps that.

**The files are not encrypted.** Every program that can read the folder can read the notes. This is why hidden notes are left out unless you ask for them. When a note becomes hidden, its file disappears with the next export, and so do attachments that only it uses. If you changed that file, it stays, and the report says that its note is hidden now. An attachment that a hidden note gave its first name has the name here that agents see.

### The files

```
---
knoten: 1
id: "01a2af23-c32c-7cf9-ba30-a47149ff8998"
title: Été 2026
kind: note
aliases: [Summer]
created: "2026-01-31T10:11:12.345Z"
updated: "2026-01-31T11:11:12.345Z"
hidden: true
price: 1.50
year: 2026
properties: {title: Another}
---

The text of the note.
```

- Between the two lines `---` is YAML. `knoten: 1` is the version of this format. `aliases` and `hidden` are only there if needed.
- Your own properties follow, with their types and their digits. One that has a name from the list above, such as `title`, is under `properties`.
- After the second `---` comes one blank line, and then the text of the note, byte for byte.
- Before it writes a file, knoten reads the text again and compares it with the note.

### File names

- A file is named after the title. Characters that Linux, macOS or Windows refuse become `-`, long titles are cut, and names such as `CON` get a `_`.
- If two titles want the same name, the second one gets a few characters in brackets. Names that differ only in case, or in how accents are stored, count as the same.
- A name stays the same from one export to the next until the title changes. A change of case alone does not change it.
- An attachment is `attachments/<hash> <name>`. The text of a note says `attachment:<hash>`, so you can search for it.

### Exporting again

An export of the same folder changes only what changed in the notes. The folder must be missing, empty or an earlier export.

- **A file that you changed or added is never overwritten or deleted.** It is reported each time. A note whose file you changed is not updated until you move or delete that file.
- A file that you deleted is written again.
- Each file is written completely or not at all, even if the program is killed. The next export goes on from there.
- `.knoten/files.json` lists what knoten wrote, with a hash of each file. Without it, knoten does not touch the folder any more.
- Folders with a dot at the start of their name, such as `.obsidian` and `.git`, are ignored. The first export still needs a folder without them.
- Links in the folder that lead outside it are never followed.
- Two programs cannot export to one folder at the same time.

### Live folder

With `--watch`, the folder follows the notes until you stop it. It looks for changes every second, also for those made by other programs, and compares everything once a minute. An error that may pass, such as a full disk, is reported once, even if it lasts, and the next look tries again. Nothing is read back from the folder: import it if you changed files.

## Import

An import reads one of these, and **never changes the folder**:

- an export, also after changes by hand
- a vault of the Python version of knoten, which is 0.10 and earlier, from its `kasten` folder: [Coming from knoten 0.10](coming-from-python.md) has the steps
- any other folder of Markdown files, with its subfolders

It first reads everything and makes a report. A dry run stops there. Then it writes the notes, reads each one again and compares it with its file: it puts the original links back in the stored text, which must then be the text of the file, byte for byte.

**An import is complete** if everything could be read and every note is in the database as the folder has it. A file or a folder that cannot be read, a symbolic link, a note that cannot be stored, one that is there already with another content or another id than in the Python index, or one that only the Python index knows makes it incomplete. So does a private note that was not found, see [below](#what-agents-can-read). The command then ends with an error code, and the other notes are imported.

- **Importing twice adds nothing the second time.** A note that is there already with another content is reported and stays as it is.
- A file without an id is the same note as the one that has its title and its text. Everything else that differs is reported.
- An import that was interrupted can be run again. A deleted note goes to the trash at once and is never among the live ones.
- A note that was imported live and is deleted in the folder now is reported as different, and stays live.
- What is not imported, what differs and what was changed is in the report, with the file and the reason.

### The index of the Python version

The Python version keeps a file `index.sqlite` beside its vault. **Import with it**: without it, the ids of the notes are made from their paths, and they stay like that for good. knoten looks for it where the Python version puts it, and uses it only if at least half of the different texts that it knows are in the folder: the names of notes prove little, because two vaults can have the same days. `--python-index` names another place, and an index that does not fit is an error then. The index is not changed: knoten reads a private copy in the folder for temporary files. If the import is killed at that moment, this copy stays there as `knoten-index-…`, and you can delete it.

- The ids and titles come from the index. The text, the properties and the dates come from the file.
- **If you changed a property or a date in the file, or removed a property, the file is right**, and the report has the value of the index too. The Python version does not notice such changes, so its index can be old. A date that the file does not have comes from the index.
- For a property that is the same in both, the index gives the type: in a file, the text `"2026"` and the number 2026 look the same.
- One sort of property is only in the index: your own `title`, `kind`, `family`, `created` or `updated`, because the file has a line of the note itself with this name. It comes from the index, and is reported.
- **A file that you moved or renamed** is found by its id, if it gives one, or by its text, if only one file and one note have that text. It keeps its id, and is reported. A new name is its title, and the old one becomes an alias, so that links still work, unless another note has that name. If you also changed its text, it counts as a new note, and the old one as missing.
- A file that `knoten export` wrote is known by its first properties, wherever it is. Its id, title, properties and dates never come from the index. Only the rule for private notes below also looks at such files.
- After an import without the index, an import with it does not correct the ids. It reports each note with another id. To get the ids of the index, import into a new, empty database.
- Notes and attachments that only the index has are reported, and so are changes that the server never got, unless the vault never had a server.
- **If you changed more than half of the texts by hand**, the index is refused, although it is the right one. Put files that you moved, renamed or exchanged back in their place, copy the index, and run `knoten reindex` of the Python version. It reads the texts again and keeps every entry. Other commands of that version, such as `knoten list`, remove the entries of moved files with their permissions, and then nobody knows which of these notes were private.

### What agents can read

A note is private in the Python version if its permission is `NONE` or `LIST`. The import looks at every note in the same way, wherever its file is, and hides it from agents if one of these is true:

- Its file has the property `hidden: true`. `Hidden`, `yes`, `on` and `1` count too. If the properties cannot be read, such as because a line `---` is damaged, any line `hidden: true` in the file counts.
- The index has it as a private note.
- It has the text of any private note in the index, or its file gives the id of one. This covers copies, exchanged names and files that you moved. An empty text does not count. Line ends make no difference, nor does a missing line end at the end. A copy can also have more empty lines around the text than the private note, if that one has none there. If the private text itself starts with empty lines, a copy is found with the same number or one less, but not with one more.

**A public note with the text of a private one is hidden too.** The report has each note that is hidden for the third reason, or because of a line in its file that `knoten export` did not write like that. Use `knoten unhide` if agents may read it.

**A line `hidden: true` in the text of a note does not hide it, but gives a warning**, also with quotes, a `>` or spaces around its parts. In properties that can be read, a line that only looks like it gives the same warning: with a non-breaking space or curly quotes, or indented under another property. The header of such a note may be damaged, for example by a line `---` in the wrong place, or the note may only explain such headers. Agents can read it: use `knoten hide` if it was meant to be hidden. The import can still be complete. Once the note is hidden, the warning is gone.

**If no note has the id or the text of a private note, the report names it, and the import is not complete.** Its file is missing, or it was moved and its text changed. Then agents can read that text in its new place: look for it, and hide that note. If only the text is not found, because you changed the note in its place, the report says that too.

What an import cannot find:

- a changed copy of a private note, while the note itself is still there. Every change counts, also a space at the end of a line, except those in line ends and empty lines that are described above. If the file of the note begins with a byte order mark, its properties are a part of its text for the Python version, so a copy with other properties is a changed one
- private notes without an index: nothing in a file of the Python version tells that it is private, and the report starts with a warning
- a private text in a file that is not a note, such as a `.txt` file that a public note links to

An import never hides a note that is there already. If agents can read such a note and it is hidden or private in the folder, the report says so, and the import is not complete. This includes a note that only has the text of a private one, such as an old copy whose file was renamed since, also in the trash. Here too, line ends and a missing line end at the end make no difference. If you changed anything else in the text of the old copy or of the file since then, it is not found.

An attachment follows the usual rule: agents can read it if a note that they can read has it. `![[file note]]` in such a note does not show the file of a hidden note. The link stays as it is, and is reported.

`READ` and `APPEND` cannot be kept and are reported: agents can then change the note.

### What each kind of folder gives

| | Export | Python version | Other |
|---|---|---|---|
| Title | the property `title` | the index, else the file name, with its prefix, such as `! Title` | file name |
| Kind | the property `kind` | from the family, see below | `kind` if it is one word, else `note` |
| Id | the property `id` | the index, else made from the path | `id` if it is a UUID, else made from the path |
| Dates | `created` and `updated` | `created` and `updated`, else the index | the same, else the date of the file |
| Aliases | the property `aliases` | none | the property `aliases` |

The families of the Python version become these kinds: person, organization, entity, topic, literature, file and fleeting keep their name. Reference becomes `source`, permanent becomes `note`, and day and journal become `journal`.

### What can change

- **Titles.** One that has `#`, `|` or `[[`, or that another note has, gets a new one. The old one becomes an alias if links can name it.
- **Links to attachments.** `![[file]]`, and links with the path of a file in the folder, become links to `attachment:<hash>`. This is the only change to a text. Links in `code spans` and in blocks between code fences stay. Those in indented code, in code inside a quote and in HTML comments are changed too. Each change is in the report. An export is not changed at all.
- **Links between notes** stay as they are written. A link means the note with exactly this title, then one that differs in case, then the one in the same folder. If several are left, or if the link leads to another note after the import, it is reported. A link with a path or with `.md` at its end leads nowhere afterwards, and is reported too, also `[[../Note]]`. `[text](Note.md)` to a file that is not there is not reported.
- **Links of the notes that you had.** If one led to a note by its alias, and an imported note has this name as its title, the link leads to the imported note now. This is reported.
- **Names of attachments** with a slash or a control character get a `-`. The same content is stored once, under its first name. Both are reported.
- **Properties.** A value counts as a number, `true`, `false` or `null` only if it is written as in JSON. Everything else, such as `007`, `yes` or a date, stays the text that it is. Comments in YAML are lost and reported. If the YAML cannot be read, or is not between two lines that are exactly `---`, all of it stays at the start of the text. The id, the title and the dates in it are not used then, and the report says so.
- **Properties of the Python version.** `family`, `title`, `created` and `updated` go into the note itself. The others stay, among them `source`, a `title` that is not in the file name, and a `kind` such as `book`.
- **Dates** in the future become now. A deleted note has one date in knoten, that of its deletion, which replaces the one of its last change.

### What is not imported

- Placeholders of notes that the Python version was not allowed to read
- Files to which no link leads that knoten can read. It does not look at HTML such as `<img src>`, or at links in properties
- Folders with a dot at the start of their name, except `.trash` and `.attachments`
- Symbolic links
- Files that are not UTF-8, and notes over the [limits](internals.md#what-a-note-is)

Notes in `.trash` go to the trash, or are left out if you ask for it. Their date of deletion comes from the index, else it is that of the import.

## Library

YAML is read with `go.yaml.in/yaml/v4`, which the YAML organization maintains. It gives each value as it was written, so `1.50` does not become `1.5`. It has no dependencies of its own.
