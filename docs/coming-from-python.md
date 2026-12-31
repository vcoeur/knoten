# Coming from knoten 0.10

knoten 1.0 is a new program with the old name. Version 0.10 and earlier are written in Python and keep each note in a Markdown file. Version 1.0 is written in Go and keeps all notes in one encrypted database.

**Your old notes do not move by themselves, and nothing deletes them.** You copy them once with `knoten import`. If you prefer the old program, you can [stay with it](#staying-with-010).

The steps below were tried on Linux, with invented notes and with knoten 0.10.0 from PyPI.

- [What changes](#what-changes)
- [Bringing your notes over](#bringing-your-notes-over)
- [If your notes were on a server](#if-your-notes-were-on-a-server)
- [What stays on the disk](#what-stays-on-the-disk)
- [Staying with 0.10](#staying-with-010)

## What changes

- **The notes are in a database, not in files.** You write them in the browser, with `knoten open`, or with the commands. `knoten edit NOTE` opens a text in your editor. If you want files for other programs, `knoten export` writes a folder of Markdown files, and `--watch` keeps it up to date. This goes one way: a change in such a file does not come back into the note.
- **There is a key.** `knoten init` makes it. Without the key, nobody can read the notes, you included, so copy it to another device.
- **There is no `.env` and no other settings file.** knoten 1.0 does not read the old one.
- **There is no MCP server**, and no `mcp` extra to install. Agents use the commands, or the [HTTP API](api.md) of a server of your own.
- **The server is part of the program.** Version 1.0 cannot use a server of version 0.10, and version 0.10 cannot use a server of version 1.0.
- **Every note keeps its history**, from the import on.

Many commands have the same name, but other flags and other JSON:

| In 0.10 | In 1.0 |
|---|---|
| `knoten create --filename "! Oak"` | `knoten create "! Oak"`. The `!` stays in the title, but no longer decides what kind of note it is |
| `knoten read "! Oa"`, with the beginning of a title | The whole title, or the id |
| `knoten append NOTE --content TEXT` | `knoten append NOTE --body TEXT` |
| `knoten edit NOTE --body TEXT` | The same with `--from REVISION`, so that no change is lost. `knoten read NOTE` shows the revision |
| `knoten edit NOTE --add-tag garden` | Write `#garden` in the text |
| `knoten list --family permanent` | `knoten list --kind note`. [What each kind of folder gives](markdown.md#what-each-kind-of-folder-gives) says which family becomes which kind |
| `knoten search oka --fuzzy` | Not there. Only the last word may be incomplete: `oa` finds "Oak", `oka` does not |
| `knoten rename` changes the links in other notes | The old title stays as another name of the note, so the links work as they are |
| `knoten upload FILE --filename NAME` makes a note for the file | `knoten upload FILE` shows a link, which you write in a note |
| `knoten inbox append` | `knoten append` |
| `knoten verify`, `knoten reindex` | `knoten check`, `knoten repair` |
| `knoten sync` with a server of 0.10 | `knoten sync` with [a server of your own](guide.md#a-server-of-your-own), after `knoten connect` |
| `similar`, `citekeys`, `reference`, `path`, `config`, `reset`, `mcp` | Not there |

Put `--` before a title that starts with a dash, as those of fleeting notes do: `knoten read -- "- An idea"`.

If you wrote scripts or instructions for agents, change them before you use them with version 1.0. [Commands](commands.md) has everything.

## Bringing your notes over

If your notes were on a server, read [the part about that](#if-your-notes-were-on-a-server) first.

If you have updated already, run the old program without installing it: write `uvx --from "knoten<1" knoten` wherever a step needs the old program, for example `uvx --from "knoten<1" knoten config path`. With pipx, write `pipx run --spec "knoten<1" knoten`.

1. Look where your notes are, with the old program:

    ```bash
    knoten config path
    ```

    The notes are in `vault_dir`, and the index is `index_path`. On Linux, these are usually `~/.local/share/knoten/kasten` and `~/.cache/knoten/index.sqlite`.

2. Replace the old program by the new one, with the tool that you installed it with. `knoten --version` then shows 1.0.0 or later.

    ```bash
    uv tool upgrade knoten
    pipx upgrade knoten
    ```

3. Make the database and its key. **Copy the key file to another device.**

    ```bash
    knoten init
    ```

4. Look what an import would do. This changes nothing:

    ```bash
    knoten import ~/.local/share/knoten/kasten --dry-run
    ```

    The report counts the notes, the deleted ones and the files, and lists what to look at. **The line `index` must name the index of step 1.** If the report says that the index was not used, add `--python-index PATH`. Without the index, notes get new ids for good, so whatever names a note by its old id no longer finds it, and notes that agents could not read are no longer hidden from them.

5. Import:

    ```bash
    knoten import ~/.local/share/knoten/kasten
    ```

    If it could not take over everything, it says "NOT EVERYTHING was imported", and why. The other notes are there. You can run it again: what is there already is not added twice.

6. Look at your notes:

    ```bash
    knoten open
    ```

7. If agents use knoten, replace their old instructions, which name commands that are gone:

    ```bash
    knoten skill install --force
    ```

    If you installed them with `--claude` or `--project`, give the same flag here.

**What comes along:** the text, the links and the tags, the dates, the properties at the start of a file, attached files, and the notes in the trash. Titles keep their prefix.

**Notes that agents could not read stay hidden** from every agent that runs with the variable `KNOTEN_AGENT`. The instructions of step 7 tell agents to set it. Set it yourself in your own scripts: [the guide](guide.md#agents) shows how.

**What changes:** a link to an attached file, such as `![[2026-04-15+ Map.png]]`, becomes a link to the file itself. [Notes as Markdown files](markdown.md#import) describes all of it.

## If your notes were on a server

Then the folder on your computer is a copy, and it can lack something. Do this before step 2 above, while the old program is still installed. If you have updated already, do it before the import, and write `uvx --from "knoten<1" knoten` instead of `knoten` for each `knoten sync` below: `knoten sync` of version 1.0 is another command.

1. Copy the folder. **`knoten sync` of 0.10 can delete a file that you made by hand, and undo a change that you made by hand:**

    ```bash
    cp -a ~/.local/share/knoten/kasten ~/knoten-before-sync
    ```

2. Get the last state from the server, and read what it says:

    ```bash
    knoten sync
    ```

    It ends without an error even if the server refused a note. "permanently rejected" means that a new note, or your last change of a note, is only on this computer. It is still imported. If it was a change, also look at the note on the server: its text there can be newer.

    **Notes that the token of the old program may not read are only on the server.** The import skips them and still says "Imported". The dry run only counts them, as "Placeholders". A note that the token may not even list is in no report. To bring them over, first write down which ones they are, because nothing marks them afterwards:

    ```bash
    grep -rl "_Body not fetchable" ~/.local/share/knoten/kasten
    ```

    Then allow the token to read them on the server, and get them. A plain `knoten sync` does not do that:

    ```bash
    knoten sync --full
    ```

    This fetches every note again. It undoes every change that you made by hand in these files, and replaces a note that the token may no longer read by a placeholder. The copy of step 1 still has both: the next step shows them.

    After the import, hide each note of your list again with `knoten hide TITLE`, because agents can read it now. **Keep the old server until you have seen all your notes in the new program.**

3. Compare the two folders:

    ```bash
    diff -r ~/knoten-before-sync ~/.local/share/knoten/kasten
    ```

    A file that is only in the copy was made by hand, unless the note was deleted on the server. If a text differs, either you changed the file by hand, or the server had a newer text: look at both. Keep the copy, and after the import write what is missing into the new notes.

4. Go through steps 2 to 4 above. **The dry run lists the attached files that are only on the server**, for example like this:

    ```
    Attachments that are not there: 1
      files/2026-04-15+ Map.png.md: the attachment aaaa.png is not in the folder
    ```

    It shows ten at most: `--report PATH` writes the whole list to a new file. Fetch each one with the old program, which `uvx` runs without installing it. Give it the title of the note, and the name of the attachment:

    ```bash
    uvx --from "knoten<1" knoten download "2026-04-15+ Map.png" -o ~/.local/share/knoten/kasten/.attachments/aaaa.png
    ```

    **Do this before the import.** A note that was imported without its file is not changed by a later import.

5. Go on with step 5 above when the dry run lists no missing file, or only files that the server does not have either, such as a picture that was already missing in the old program.

The trash of the server does not come along: restore what you want to keep before the last sync.

If you use several devices, import on one of them only. Then [set up a server of your own](install.md#on-a-server-of-your-own) and pair the devices: the others get the notes from there.

## What stays on the disk

An import only reads. The folder with your old notes, the index and the `.env` stay as they are, and the old program can still use them. The new files lie beside them:

| | Version 0.10 | Version 1.0 |
|---|---|---|
| Notes, on Linux in `~/.local/share/knoten/` | the folder `kasten` | `knoten.db` |
| Settings, on Linux in `~/.config/knoten/` | `.env` | `knoten.key` |
| Index, on Linux in `~/.cache/knoten/` | `index.sqlite` | Nothing |

**So never delete these folders as a whole.** After the import, the two versions know nothing of each other: what you write in one is not in the other. The old files are not encrypted. When you no longer need them, delete `kasten`, `index.sqlite` and `.env` one by one. `.env` can hold the token of the old server.

**Before you delete `kasten`, run the import again with `--dry-run --report PATH`, and read the report.** With `--dry-run` it changes nothing. Without it, notes that you have removed for good since then come back.

- Files that no note links to, files that could not be read, and symbolic links are only in the old folder.
- Folders with a dot at the start of their name, such as `.obsidian`, are not imported either.
- The report also lists the notes that you have changed since the import. That is as it should be.

If you made the copy `~/knoten-before-sync`, it is not encrypted either: delete it too when you no longer need it.

## Staying with 0.10

Version 0.10.0 stays on PyPI. Ask for it by its number, because an update brings version 1.0 otherwise:

```bash
uv tool install --force "knoten<1"
```

uv remembers this, so `uv tool upgrade` keeps the old version. pipx does not, so pin it:

```bash
pipx install --force "knoten<1"
pipx pin knoten
```

In an environment of your own, it is `pip install "knoten<1"`.

This also brings you back if an update has already given you version 1.0. Your old notes are where they were.

Its documentation is on GitHub, at the tag `v0.10.0`: [the README](https://github.com/vcoeur/knoten/blob/v0.10.0/README.md) and [the pages of this site as they were](https://github.com/vcoeur/knoten/tree/v0.10.0/docs).
