# Commands of knoten

One program, `knoten`, works on one local database. `knoten help COMMAND` shows the flags of a command, and `knoten schema commands --json` describes everything on this page for programs. If you are new to knoten, start with [the guide](guide.md).

## Start

```bash
knoten init                                  # Creates an encrypted database and its key
knoten create "Tree" --body "Needs [[Water]]. #garden"
knoten read "Tree"
knoten search "gard"
```

**Copy the key file to another device.** Without the key, the notes and their backups are lost.

| Command | What it does |
|---|---|
| `knoten init` | Creates the database, and a key if there is none. `--plain` creates it without encryption. No other command creates a database, except `backup restore` |
| `knoten status` | Shows which database is used, by whom, and how many notes it has. With `--server`, it only asks the running server of the database whether it answers, for 3 seconds at most, and needs no key. The exit code is 2 if it does not |
| `knoten version` | Shows the version, as `knoten --version` does |
| `knoten licenses` | Shows the licenses of knoten and of everything in it. A program from `make go-build` has them only after `make go-notices` |
| `knoten schema commands` | Lists the commands. With `--json`, also flags, errors, limits and environment variables |

## Where things are

| What | Order in which knoten looks for it |
|---|---|
| Database | `--database PATH`, `KNOTEN_DATABASE`, then `knoten.db` in the data folder of the system: `~/.local/share/knoten/` on Linux, `~/Library/Application Support/knoten/` on macOS, `%LOCALAPPDATA%\knoten\` on Windows |
| Key | `KNOTEN_KEY`, which holds the key itself, then the file named by `--key-file PATH` or `KNOTEN_KEY_FILE`, then `knoten.key` in the settings folder of the system: `~/.config/knoten/` on Linux, `~/Library/Application Support/knoten/` on macOS, `%APPDATA%\knoten\` on Windows |

The key file must be an ordinary file, not a pipe. The key is only looked for if the database is encrypted. It is never printed, and it cannot be given as an argument, because other programs can see arguments. There is no settings file.

## Naming a note

A note is named by its id, its exact title or one of its aliases. Case does not count. knoten never guesses, because a wrong guess would change the wrong note. If it finds nothing, it lists close titles, and says if the note is in the trash.

Put `--` before a title or a text that starts with a dash, and flags before that: `knoten read --json -- "-1 degree"`.

`restore` and `purge` look in the trash. If several notes there have the title, they list the ids.

## Read

| Command | What it shows |
|---|---|
| `knoten schema` | The types and properties that notes can have, and how many notes have each type: see [the schema](#the-schema) |
| `knoten read NOTE` | A note, with its revision |
| `knoten list` | Notes, the last changed first |
| `knoten search QUERY` | Notes with every word. [How knoten works](internals.md#search) describes the rules |
| `knoten links NOTE` | The links in a note, also those in [its properties](internals.md#links-and-tags), and where they lead |
| `knoten backlinks NOTE` | The notes that link to it, in their text or in a property |
| `knoten graph NOTE` | The notes around it, and the links between them. `--depth` is 1, up to 5. `--direction` is `both`, `out` or `in`. It shows the 300 nearest notes and 2,000 links at most, and says when there are more |
| `knoten unresolved` | Links that lead to no note |
| `knoten tags`, `knoten kinds` | What is in use, and how often |
| `knoten duplicates` | Notes that share a title |
| `knoten problems` | Notes that do not fit the schema, and why, the last created first. The exit code is 0 also if there are some |

`list` and `search` take `--kind`, `--type`, `--tag` and `--property NAME=VALUE`. `--property` can be given up to 20 times, and a note must have all of them:

```bash
knoten list --type book --property authors="Kim Scott" --property date=2023
```

Case does not count. A link is found by the title or an alias of the note that it leads to, and a date also by its year or month: `date=2023` finds `2023-05-14`. Only the first `=` ends the name.

`list`, `search`, `problems`, `trash` and `inbox list` take `--limit` (50, up to 500) and `--offset`.

Text for people never contains control characters from notes: they are shown as `�`. Use `--json` to get a text exactly.

### The schema

`knoten schema` shows [the schema](internals.md#the-schema): the kinds with their types, what each type is meant for, requires and suggests, and the form of each property. An agent should read it before it searches or writes, with `--json`:

```json
{"revision": "…", "today": "journal",
 "kinds": [{"kind": "source", "notes": 453, "requires": ["type"], "suggests": [], "types": [
   {"type": "book", "meant_for": "A printed or electronic book", "requires": ["authors"], "suggests": ["date", "files"], "notes": 122}]}],
 "properties": {"authors": {"form": "link", "several": true, "to": {"kind": "entity", "types": ["person", "organization"]}, "fixed": false}}}
```

[The API](api.md#get-apiv2schema) describes each field. An agent gets only the numbers of the notes that it can see. If counting takes too long, `notes` is `null` everywhere, and the schema is still there. No command changes the schema: [the web pages](sorting.md#your-own-types-the-schema) do.

`knoten problems` shows only the first 100 bytes of each text in a problem: read the note for the rest.

## Write

| Command | What it does |
|---|---|
| `knoten create TITLE` | Creates a note: `--body-file`, `--body`, `--kind`, `--alias`, `--set-property`, `--set-property-json`, `--properties-file`, `--hidden` |
| `knoten edit NOTE` | Opens the text in your editor (`VISUAL`, then `EDITOR`) |
| `knoten edit NOTE --from REVISION` | Changes what the flags say: those of `create` without `--hidden`, and `--title`, `--no-aliases`, `--unset-property`. `--alias` replaces all aliases |
| `knoten append NOTE` | Adds a text at the end, on a new line |
| `knoten rename NOTE TITLE` | Changes the title. The old one becomes an alias, so links keep working |
| `knoten delete NOTE` | Moves a note to the trash |
| `knoten trash` | Lists the trash. With `--json`, each note has its `revision`, for `restore --from` |
| `knoten restore NOTE` | Takes a note out of the trash. `--title` gives it another title |
| `knoten purge NOTE` | Removes a note in the trash for good from this database, with its history |
| `knoten hide NOTE`, `knoten unhide NOTE` | Hides a note from agents, or lets them see it again. To read a note yourself, use `knoten read` |

**Texts** come from `--body-file PATH`, from standard input with `--body-file -`, or from `--body TEXT`. They are kept byte for byte. A file is safer, because a shell changes some characters.

**No change is lost.** `edit` needs the revision that you read. If someone has changed the note since, nothing is saved, and the error gives the current revision. The other commands that change a note take `--from` too, but do not need it.

**Texts are kept.** If a command fails after it has read a text from standard input, a pipe or your editor, it keeps the text in a new file and names it. A text from an ordinary file or from `--body` is still where it was. After a conflict, the error names a file with your text in these cases too. These files are in folders called `knoten-text-…` in the temporary folder of the system, which it empties from time to time. **They are not encrypted**, so delete them when you no longer need them. If this file cannot be written either, for example on a full disk, the error says so, and a text from standard input or a pipe is lost. Values of properties are not kept.

**In the editor**, Ctrl+C is for the editor and does not stop knoten. If you close the window, knoten saves what the editor has written, or keeps the file. If the text comes back unchanged, knoten says so and keeps the file, which is not encrypted, because some editors return before you have finished. Tell those to wait, for example with `EDITOR="code --wait"`.

**Many at once.** `knoten create --batch FILE` and `knoten edit --batch FILE` read a JSON list. An item that fails does not stop the others, and each one is reported.

```json
[{"title": "Tree", "kind": "entity", "body": "...", "aliases": ["Trees"], "properties": {"type": "topic", "height": 12}, "hidden": false}]
```

```json
[{"note": "Tree", "from": "REVISION", "title": "...", "kind": "...", "body": "...", "aliases": [], "properties": {},
  "set_properties": {"height": 13}, "unset_properties": ["width"], "hidden": true}]
```

A field that is left out stays as it is. `properties` replaces them all. A field given twice is refused, also with other capital letters. Only the first few items that name a missing note get `close_titles`.

## History

| Command | What it does |
|---|---|
| `knoten history NOTE` | Lists the revisions |
| `knoten history show REVISION` | Shows the note as it was |
| `knoten revert NOTE REVISION` | Brings back an earlier content, as a new revision |

For a note with the title "show", write `knoten history -- show`.

## Files

| Command | What it does |
|---|---|
| `knoten upload FILE` | Stores a file, and shows the link to write in a note |
| `knoten download HASH` | Saves it under its own name, or at `--output PATH`. It never replaces a file, and the file has its name only once it is complete |
| `knoten attachments clean` | Removes the files that no note and no revision uses, if they were uploaded more than a day ago |

## Capture

| Command | What it does |
|---|---|
| `knoten inbox add TEXT` | Makes a note of the kind `inbox` from a text, a file or a web address |
| `knoten inbox list` | Lists them. A note leaves this list when it gets another kind |

A file is recognised because it exists, and a web address by `http://` or `https://`. `--as-text`, `--as-file` and `--as-url` decide it, and `--body-file` gives a longer text. A web address is only written down: nothing is downloaded.

## Safety

| Command | What it does |
|---|---|
| `knoten backup PATH` | Writes a complete, checked copy, also while other programs write |
| `knoten backup restore PATH` | Replaces the database by a backup. [How knoten works](internals.md#restoring-a-backup) describes what stays. It says if the restored database has no key, if only the replaced one had none, or if the replaced one does not open with this key |
| `knoten check` | Reads everything and reports damage. The exit code is 2 if there is any |
| `knoten repair` | Builds search, links and tags again |
| `knoten compact` | Gives free space back to the disk |
| `knoten convert` | Gives the notes of knoten 1 the kinds and types of knoten 2, once and on one device. `--dry-run` only reports what would happen |

`purge`, `backup restore`, `attachments clean` and [`connect`](#sync) ask first, and [`disconnect`](#sync) sometimes does. Without a terminal, or with `--json`, they then need `--yes`.

### Converting the notes of knoten 1

[From knoten 1 to knoten 2](update-to-2.md) says when to run `knoten convert`, and what each old kind becomes. It changes a part of the notes at a time, so that others can save meanwhile. If it is stopped, run it again. If nothing is left to convert, it says so, and the exit code is 0. It is 1 if a note could not be converted, because it would be over a limit. The others are converted.

With `--json`, `notes` counts the notes that changed, or would change with `--dry-run`. `hidden`, `in_trash` and `old_values` count some of these: `old_values` those with a type or a date that did not fit, which is kept as `old-type` or `old-date`. `changes` counts them by `old_kind`, and `type` is `null` in the inbox. `missing_types` has the types that you have removed from the schema, so that their notes go to the inbox. `not_converted` has each note that stays as it was, with the `reason`. `to_repair` has all notes that do not fit the schema afterwards, as `knoten problems` lists them.

## Markdown files

[Notes as Markdown files](markdown.md) describes the files, and what an import keeps and changes.

| Command | What it does |
|---|---|
| `knoten export FOLDER` | Writes the notes as Markdown files, or brings an earlier export up to date. `--include-hidden` adds the hidden notes. `--watch` keeps the folder up to date until Ctrl+C |
| `knoten import FOLDER` | Adds the notes of an export or of any folder of Markdown files. `--dry-run` only reports what would happen. `--skip-trash` leaves out the notes in the folder `.trash` |

**The files are not encrypted.** A file that someone else wrote or changed is never replaced. The exit code of an export is 1 if the folder is not as it should be, for example because of such a file.

`knoten import` never changes the folder, and never replaces a note. Start with `--dry-run`. The report has the summary first, then what to look at, up to 10 of each kind, and then only the number of the expected changes. `--report PATH` writes all of it to a new file, and `--json` prints all of it. The exit code is 1 if anything could not be read or stored, or is there already with another content, or if agents can read the text of a hidden note in a note that you had before: the other notes are imported. A dry run finds the same, except for what changes until the import.

With `--json`, `knoten export --watch` prints **one document on each line**: the report of the first export, and of each one that changed something. An error that may pass is a line with `error`. The last line after Ctrl+C is `{"stopped":true}`, and the exit code is 0.

## Agents

`knoten skill install` copies instructions for agents to `~/.config/agents/skills/knoten/`. `--project`, `--claude` and `--dest FOLDER` choose another place, and `--force` replaces a skill that is there. `knoten skill status` shows what is installed.

| Setting | Effect |
|---|---|
| `KNOTEN_AGENT` or `--agent NAME` | Every command runs as this agent: it does not see hidden notes, and the history tells the owner what it changed |
| `KNOTEN_AGENT_ACCESS` or `--access` | `read`, `append` or `write`, which is the usual one |

A flag can lower what the environment gives, never raise it, and nothing turns an agent back into the owner. Only the owner can use `init`, `hide`, `unhide`, `purge`, `attachments clean`, `backup`, `backup restore`, `check`, `repair`, `compact`, `convert`, `import` and the commands of the [server](#server) and of [sync](#sync), and `--include-hidden` of `export`. An `export` of an agent has only the notes that this agent can see.

**This is a rule of good conduct, not protection.** A program that runs as you can read the key, and then every note.

## Server

[The server](server.md) describes how to use it on one computer and on the internet, and [the HTTP API](api.md) every call.

| Command | What it does |
|---|---|
| `knoten serve` | Offers the notes to a browser and to agents, until Ctrl+C. It listens on `127.0.0.1:7979`, or at `--listen ADDRESS`. `--public-url URL` is needed if other computers can reach it. `--trusted-proxy ADDRESS` is the address from which the reverse proxy connects, and `--max-upload MEGABYTES` is 100 |
| `knoten open` | Shows the notes in a browser window on this computer, already logged in. It uses the server that runs for the database, and ends then. If none runs, it starts one on `127.0.0.1:7979`, or at `--listen ADDRESS`, and goes on like `serve` until you close the last window with your notes, or until Ctrl+C. Before it [stops by itself](server.md#on-your-computer), it syncs a last time. It needs the web pages in the program, and refuses a server that other computers can reach |
| `knoten password set` | Sets or changes the password for the server, and ends every session, login link and pairing code. It asks for it, or reads one line from standard input. It is never an argument |
| `knoten password remove` | Removes the password, and ends every session, login link and pairing code |
| `knoten token create NAME` | Makes a token for an agent, with `--access read`, `append` or `write`, and shows it once. `--expires DATE` is its last day |
| `knoten token list` | Lists the tokens, with their end and the hour of their last use |
| `knoten token revoke NAME` | Makes a token useless for good. Its name cannot be used again |
| `knoten device add` | Makes a code with which one of your own devices can be paired with the server, and shows it once. It works once and for 10 minutes, and a new one, a start of the server, another password or the end of every login ends it earlier. `--public-url URL` is the address of the server, as for `serve`. Without it, the code is for a server on the same computer. [`knoten connect`](#sync) uses it on the device |
| `knoten device list` | Lists the devices, also removed ones, with the hour of their last use |
| `knoten device remove NAME-OR-ID` | Ends the access of a device at once. `device list` shows the ids. If a text is the id of one device and the name of another, it means the id. The notes that are on it stay there. Its name can be used again |

Only the owner can use them.

With `--json`, `knoten serve` prints one document as soon as it listens, with `url`, `login_link` and `password_is_set`. After Ctrl+C it prints `{"stopped":true}`, and the exit code is 0. Its log goes to standard error.

With `--json`, `knoten open` prints one document once the browser was started: `url`, `started`, `own_window` and `process`. It never prints the login link. `started` is `false` if a server ran already, and `own_window` is `false` if the usual browser shows the notes in a tab. `process` is the number of the process of the server, to stop it. If `knoten open` started the server itself, it then goes on like `knoten serve`. After the last window was closed, or after Ctrl+C, it prints `{"stopped":true}`, and the exit code is 0.

## Sync

These commands are for the database of a device, such as a laptop, that syncs with [your own server](server.md#your-own-devices). They are only for the owner.

| Command | What it does |
|---|---|
| `knoten connect CODE` | Connects this database to the server that made the code with `knoten device add`. It shows the address and what will go there, and asks before it sends anything. `--yes` answers that. `--name NAME` is the name of the device on the server, instead of the name of the computer, of which only the first 60 bytes are taken |
| `knoten sync` | Exchanges notes and files with the server now, and shows how many went each way and what waits, with the reason |
| `knoten sync status` | Shows the server, the name of this device there, whether it has synced, how many notes and files wait, and the problems of the last try. It asks nothing of the server, and works while a sync runs |
| `knoten disconnect` | Forgets the server. Every note stays. It asks first if agents can perhaps still read notes on the server that are hidden here, or if that is not known. If it is the right server, `knoten sync` first hides them there. `--yes` answers that. It also removes a damaged connection, without a question. The server still knows the device, so remove it there with `knoten device remove` |

**The code is a secret for 10 minutes.** Without `CODE`, `knoten connect` asks for it and does not show it, or reads it from standard input. That is safer, because other programs can see arguments and shells keep them.

`knoten connect` exchanges nothing yet. Run `knoten sync` after it. If `knoten serve` or `knoten open` runs for the database, it [syncs by itself](server.md#your-own-devices), and notices `connect` and `disconnect` without a new start.

**If `connect` fails after the server has made the device**, the message says that the device exists there or may exist there. Remove it on the server: nothing can use it.

Ctrl+C stops `knoten sync` at any moment. The next one goes on from there. A first sync can take hours, and shows nothing until its end. It goes on for as long as files come across, and takes over changes in between. While another sync of the database runs, `sync`, `connect` and `disconnect` fail with `in_use`. **To disconnect during a sync**, for example from the wrong server, stop `knoten serve`, `knoten open` or `knoten sync` with Ctrl+C, and then run `knoten disconnect` again.

The exit code of `knoten sync` is 1 if something waits that needs you, for example a file that is too large for the server, also if the list is too long to show it. The rest was exchanged. What waits only for a later sync gives 0, however much it is. If the sync itself failed, there is an error, and its message says what was exchanged before.

If a note was changed here and on the server in ways that contradict each other, the sync makes a [conflict note](internals.md#merging-two-versions) with the version of this device, and says how many it made. `knoten search conflict` finds them, and the [web pages](server.md) compare the two versions, under "Conflicts". That alone gives the exit code 0.

With `--json`:

- `sync` has `notes_sent`, `notes_received`, `files_sent`, `files_received`, `conflicts`, `waiting`, `more_waiting` and `again`, which is `true` if another sync at once can do more. Then `waiting` can lack files that had no turn yet. It also lacks a file that the server said it has and then did not give, until the server does so again: `files_to_receive` of `sync status` counts that one. `files_sent` counts the files that the server took. Whether it kept them is asked later: in the same sync if that one goes on for long enough, otherwise in the next one. A file that it lost is then sent and counted once more, so one `files_sent` can count a file twice. A note that was merged counts as sent and as received. `conflicts` counts the conflict notes that it made on this device. Each entry of `waiting` has the `id` of a note or the hash of a `file`, `to_server`, `error`, `message` and `needs_owner`. `error` can be one that only [the API](api.md) lists, or `null`. `compared_all` is `true` if the server did not know what this device had read, as after a restore.
- `sync status` has `connection`, which is `null` without a server, `has_synced`, `notes_to_send`, `notes_to_hide`, `notes_to_receive`, `files_to_receive`, `problems` and `more_problems`. `notes_to_hide` counts the notes that are hidden here and that agents can perhaps still read on the server. A note also counts if this device cannot know: if it was never sent, if everything must be compared again, or if the server has a version that is not here yet. Once every note went across, it is 0. **Problems with sending a file are not there**: only `sync` finds them.
- `connect` answers with `address`, `name` and `device_id`. The token of the device is never shown.

## Output for programs

Every command takes `--json`, and then prints one JSON document on standard output. Only `export --watch`, `serve` and an `open` that started the server print several.

- Names are in `snake_case`. Dates are in RFC 3339, in UTC, with milliseconds.
- A list is `{"data": [...], "total": n}`. `total` counts all pages.
- A change answers with the note, without its text, its `revision`, and `changed`. That is `false` if the note was already like that, so nothing was saved.
- `id` is always a note, and `revision` a revision, also in `history` and `history show`.
- An error is `{"error": "<kind>", "message": "...", "code": n}`, sometimes with more fields. Decide by `error`: messages can change.
- `text_file` in an error is a file that holds the text of the note that you gave, and nothing else. It is only there if there is such a file: see [Write](#write).
- `batch_file` is a file that holds what you gave for `--batch` and that could not be read or used, as JSON: the whole list, or one item. It is only there if the batch did not come from an ordinary file. It is never the text of a note.
- `text_is_cut` means that what you gave was too long, and only its start is in the file.
- `key_changed` of `backup restore` is `true` if the replaced database had no key and the backup has one, and `false` if both have the same key or none, or if nothing was replaced. It is `null` if the replaced database does not open with the key of the backup. That is so for every restore between two different keys, and for one of a backup without a key over a database with one: a database with a damaged start looks the same.
- `knoten schema commands --json` lists these fields of errors in `error_fields`.

| Exit code | Meaning |
|---|---|
| 0 | It worked |
| 1 | The request must be corrected. For a batch: at least one item failed |
| 2 | Something is wrong with the system, the database, or the command was stopped |

A shell shows another code if the program is killed by a signal, for example 141 when `head` closes the pipe.

| Error | Code | Meaning |
|---|---|---|
| `usage` | 1 | The command line or an environment variable is wrong |
| `not_connected`, `already_connected` | 1 | This database is not connected to a server, or is connected already |
| `unauthorized` | 1 | The server does not accept the pairing code, or not this device any more. The message says what to do |
| `wrong_server` | 1 | This database cannot sync with what is at the address: another server than the one that was connected, another version of sync, a copy of the same database, or a redirect |
| `too_many_attempts` | 2 | The server got too many wrong codes or tokens. The message says how long to wait |
| `unreachable` | 2 | The server cannot be reached, or the connection broke. Try again later. For `status --server`: no server answers |
| `disk_full` | 2 | The disk of the server has too little free space. What the server had for this device was still received |
| `server_failed` | 2 | The server refused or failed in another way. The message has its status, its error and what it says |
| `bad_changes` | 2 | The answer cannot come from a knoten server that works. Another site may be at this address |
| `not_found` | 1 | There is no such note, revision, attachment, token or device. `close_titles` can help, and `in_trash` lists notes with this name in the trash |
| `content_missing` | 1 | A note names this attachment, but its content is not here. It can still come from another device. Nothing is damaged |
| `ambiguous` | 1 | Several notes in the trash have this name: see `candidates` |
| `conflict` | 1 | The note has changed since `--from`: see `current_revision` and `text_file` |
| `title_taken` | 1 | Another note has this title: see `taken_by`, its id |
| `in_trash`, `not_in_trash` | 1 | The note must be restored first, or is not in the trash |
| `over_limit` | 1 | A note or a name is larger than allowed |
| `invalid` | 1 | A title, a text, properties, a file name, a password, a token, a pairing code or the name of a device cannot be used, or a note does not fit [the schema](#the-schema): `problems` then has up to 100 of them, each with its `property`, a [`reason`](api.md#the-schema) as a code, the `value`, and a `message` that says it in words |
| `forbidden` | 1 | This agent may not do that |
| `confirmation_needed` | 1 | The command needs `--yes` |
| `no_database` | 1 | There is no database at this place |
| `not_a_database` | 1 | The file is not a knoten database |
| `key` | 1 | The key is missing, wrong or badly protected |
| `exists` | 1 | The file is already there, and knoten does not replace it. For a token: its name is or was in use. For `connect`: another device has the name |
| `file` | 1 | A file or a folder cannot be read or written, also the one with the connection to the server |
| `newer_version` | 2 | A newer version of knoten has changed the database |
| `restore_interrupted` | 2 | A restore was stopped halfway. The message says how to go on |
| `too_slow` | 1 | Finding the answer takes more than a minute, for example because many notes share their aliases. Ask for less, such as a smaller `--depth` |
| `in_use` | 2 | Another program uses the database, another server serves it, another sync of it runs, or another program uses the folder of an export. Try again in a moment |
| `damaged` | 2 | The database or an attachment is damaged |
| `stopped` | 2 | The command was stopped, for example with Ctrl+C |
| `system` | 2 | Anything else |

After `stopped` or `system`, look before you repeat a command that adds something: the change may have been saved.
