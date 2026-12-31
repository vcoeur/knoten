# AGENTS.md — knoten

**The released program is the Go version, 1.0 and later: see [Go version](#go-version).** Everything else on this page is about the Python version, 0.10 and earlier, which stays in the repo because the test data for the import of its notes comes from it. Its user documentation is at the tag `v0.10.0`.

Standalone zettelkasten CLI. Primary consumer is Claude itself (via a `knoten` skill); humans are a secondary audience.

## Project type

- **Not deployed.** Per-laptop tool, installed globally via `uv tool install .`.
- **No daemon / server.** Every invocation is a short-lived CLI process.
- **Two modes** (see `## Backends` below): `local` operates on an on-disk vault as the source of truth; `remote` mirrors a compatible remote backend with the server as authority. `KNOTEN_MODE=auto` (default) picks local when `KNOTEN_API_URL` is empty and remote otherwise.

## Stack

- Python 3.12+, `uv`-managed
- Typer (CLI) + httpx (sync HTTP) + stdlib `sqlite3` (+ FTS5) + markdown-it-py + rich + environs + pytest + pytest-httpx
- No GUI. No ORM. No async.

## Architecture

Strict layers — imports only go downward.

```
knoten/
  models/        <- pure dataclasses, no I/O
  repositories/  <- backend (protocol), remote_backend, local_backend, store, vault_files, lock, sync_state, errors
  services/      <- sync, reconcile, reindex, notes (read/write), markdown_parser, note_mapper, knoten_filename, schema
  cli/           <- Typer app (main, inbox, config, skill, mcp_server) + rich/JSON output helpers
  settings.py    <- environs config
```

Layer rules:

- **Models** import nothing from this project.
- **Repositories** import from models.
- **Services** import from models + repositories. No I/O of their own beyond calling a repository.
- **CLI** is the wiring layer: Typer command → load Settings → open Store → build a `Backend` via `_build_backend(settings)` → call service → render via `knoten/cli/output.py`. Commands never reach into `RemoteBackend` / `LocalBackend` directly.

## Backends

Every CLI command talks to a single `Backend` protocol defined in `knoten/repositories/backend.py`. Two implementations live side by side:

| Backend | File | Source of truth | Network | Auth |
|---|---|---|---|---|
| `RemoteBackend` | `knoten/repositories/remote_backend.py` | compatible remote HTTP backend | every mutation + sync | `KNOTEN_API_TOKEN` (Bearer) |
| `LocalBackend` | `knoten/repositories/local_backend.py` | the on-disk markdown vault | never | none |

The protocol has 11 business methods: `list_note_summaries`, `list_trashed_notes`, `read_note`, `read_notes` (batch read — `RemoteBackend` drives `POST /api/notes/batch-read`, raising `BatchReadUnsupportedError` when the server predates the route; `LocalBackend` loops `read_note`), `create_note`, `update_note` (returns `NoteUpdateResult` with the rename cascade's `affected_notes` list), `append_to_note`, `delete_note`, `restore_note`, `upload_attachment`, `download_attachment`, plus `close`. Shapes live in `knoten/repositories/backend.py` as frozen dataclasses — `NotesPage`, `BatchReadResult`, `NoteDraft`, `NotePatch`, `NoteUpdateResult`, `AttachmentUploadResult`, `AttachmentDownloadResult`. Services depend on the protocol, not on either implementation, so the same `edit_note_remote` / `create_note_remote` helpers drive both backends.

Selection: `knoten/cli/main.py:_build_backend` reads `settings.effective_mode` — `auto` resolves to `local` when `KNOTEN_API_URL` is empty and `remote` otherwise; explicit `KNOTEN_MODE=local` / `remote` overrides the URL-based inference.

**LocalBackend specifics** (the ones Claude most often needs to know when debugging):

- **Stat-walk reindex.** `LocalBackend._refresh_index_if_stale` runs at most once per CLI invocation at the top of every backend read method; CLI read commands (`search`, `read`, `list`, `backlinks`, `graph`, `tags`, `kinds`, `unresolved`, `citekeys`) open the Store directly and trigger the same walk explicitly via `main._local_stat_walk` before querying. It walks `vault_dir/*.md` (skipping `.trash/` and `.attachments/`), compares each file's `(mtime_ns, size)` against the `notes.path_mtime_ns / path_size` columns, re-parses drifted files via `parse_body`, and hard-deletes store rows whose path is missing on disk. External `rm foo.md` is a permanent delete in local mode — there is no trash copy to restore from, only `knoten delete` moves to `.trash/`.
- **Soft delete.** `knoten delete` moves the file from `<vault>/<path>` to a per-deletion-unique trash path — `.trash/<dir>/<stem>.<note-id>.md` (plus a numeric suffix if even that is occupied; an existing trash file is never unlinked) — recorded in `trashed_notes.trash_path`, and shifts the store row from `notes` into the separate `trashed_notes` table (schema v6). Two soft-deleted notes that ever shared a filename therefore keep distinct trash copies; `restore` reads the stored `trash_path`. `knoten restore` is the inverse, with a collision check — if a new note was created under the same filename while this one was in the trash, restore raises `UserError` asking the user to rename one of them first. Deleting a remote-known note (`synced=1` at delete time) flags the trash row `pending_remote_delete=1` (schema v11); the next remote sync's push pass issues the server-side delete *before* the pull scan, so the note cannot resurrect. Restore clears the flag by discarding the trash row.
- **Attachments.** `knoten upload` writes the blob to `<vault>/.attachments/<uuid><ext>` and records a row in the `attachments` table (schema v7). `knoten download` streams it back. Storage keys are plain UUIDs with the original extension preserved — no content hashing, no dedup (v0.1 simplicity). When `download_attachment` finds a file-family note that references a `storage_key` for which the local `attachments` table has no row, it raises an enriched `NotFoundError` that names the referencing note and points at `KNOTEN_API_URL` — that's the smoking gun for "vault was synced from a remote backend in another shell, this CLI is running in local mode (`KNOTEN_API_URL` empty), so the blob was never streamed down".
- **Rename cascade.** `LocalBackend._rename_with_cascade` queries `wikilinks WHERE target_title = <old_filename>` for every source note referencing the renamed one, regex-rewrites `[[old]]` and `[[old|alias]]` forms in each source body, and re-ingests both the target and the sources. Rollback on partial failure restores both layers before re-raising: every touched file goes back to its original bytes, and every touched store row is re-upserted to its pre-rename state (a file-only rollback would leave the store pointing at the new path, which the next stat walk hard-deletes). Heading-form wikilinks (`[[target#heading]]`) are a documented limitation — the local markdown parser regex does not capture the heading suffix, so they are invisible to the cascade (see `tests/test_local_backend_rename.py::test_rename_heading_wikilink_is_not_cascaded`).
- **No permission model.** `NoteForbiddenError` cannot happen in local mode — the placeholder branches in the sync path and the rename-cascade refresh (`edit_note_remote`) are dead code for local-only users and are kept only for symmetry with `RemoteBackend`.

**Tests**: `tests/test_cli_local_mode.py` is the integration anchor — drives every CLI command end-to-end against a `tmp_path` vault with `KNOTEN_MODE=local` and zero network. Read-path and write-path unit tests live in `tests/test_local_backend_reads.py`, `tests/test_local_backend_reindex.py`, `tests/test_local_backend_writes.py`, and `tests/test_local_backend_rename.py`.

## Read vs write

The single most important rule for anyone (especially Claude) using this CLI:

- **Reads never touch the network** in either mode. Reads resolve against the local mirror + SQLite index. The only commands that might touch the server are the sync family (`sync`, `verify`) and the mutation family (`create`, `reference`, `edit`, `append`, `delete`, `rename`, `restore`, `upload`, `download`, `inbox add`/`inbox append`) — and even those go through the `Backend` protocol so they become filesystem ops in local mode. (`inbox add`/`append` on a URL additionally make a best-effort title fetch in either mode.)
- **In remote mode, writes always touch the network first.** Mutations call the REST API first; only after a 2xx do they re-fetch and mirror locally. The local mirror is never authoritative in remote mode.
- **In local mode, writes go straight to disk.** The vault is authoritative; SQLite is derived. `_refresh_index_if_stale` catches up to external edits at the top of every read method.
- **Sync never runs implicitly.** If the remote-mode mirror is stale, the user (or Claude) must run `knoten sync`. In local mode `knoten sync` is a shortcut for the stat-walk reindex, and `knoten verify` runs only the non-destructive checks (SQLite integrity, FTS cardinality, stat walk) — no orphan sweep, no re-fetch.
- **`synced=0` rows are sacred.** A row with `synced=0` is a local write awaiting push. The sync pull pass never overwrites one (it surfaces a `conflicts` entry and the push pass uploads the local version), `reindex` and reconcile re-ingests preserve the flag, and delete detection skips those rows. Delete detection is additionally gated by a scan-consistency tripwire and a mass-delete circuit breaker (>20% and >5 synced notes ⇒ refuse unless `sync --force-delete`).

## Paths

As of v0.2 the layout is cross-OS via `platformdirs` (see `knoten/paths.py`). Three roles, three directories:

- **config_dir** — holds `.env` only. Linux: `~/.config/knoten/`. macOS: `~/Library/Application Support/knoten/`. Windows: `%LOCALAPPDATA%\knoten\`.
- **data_dir** — holds the markdown vault under `kasten/` (user content). Linux: `~/.local/share/knoten/`. macOS: `~/Library/Application Support/knoten/`. Windows: `%LOCALAPPDATA%\knoten\`.
- **cache_dir** — holds the SQLite index (`index.sqlite`), sync cursor (`state.json`), advisory lock (`sync.lock`), and tmp scratch. Linux: `~/.cache/knoten/`. macOS: `~/Library/Caches/knoten/`. Windows: `%LOCALAPPDATA%\knoten\Cache\`.

Each dir can be overridden via `KNOTEN_CONFIG_DIR` / `KNOTEN_DATA_DIR` / `KNOTEN_CACHE_DIR` — **process env only**: they decide where the `.env` file itself lives (`paths.resolve()` runs before the file is read), so setting them inside `.env` has no effect. Tests / Docker / custom deployments export them directly. `knoten config path` prints the resolved paths.

### Dev mode vs installed mode

`paths._repo_root()` walks up from `__file__` looking for `pyproject.toml`; if it finds one (and `__file__` is not inside a site-packages / uv tools venv), that's dev mode.

- **Dev** (`uv run knoten …` from the repo): `config_dir = data_dir = <repo>`, `cache_dir = <repo>/.dev-state/cache/`. The markdown vault stays at `<repo>/kasten/` — historic location, unchanged from pre-v0.2, so the maintainer's dev notes don't move. Migration is skipped in dev mode for the same reason.
- **Installed** (`pipx install knoten` / `uv tool install knoten`): platformdirs defaults, resolved from `APP_NAME="knoten"` with `appauthor=False`.

### Legacy migration (v0.1.x → v0.2)

`migrate_legacy_layout` runs inside `load_settings` right after `paths.resolve()`, before `ensure_dirs`. Idempotent, survives OS errors, silent on clean state. Source is `$KNOTEN_HOME/` (or `~/.knoten/` if unset), target is the new platformdirs layout. Ephemeral files (sync lock, tmp) are not migrated — they rebuild on demand. See `knoten/migrate.py` for the exact rules and `tests/test_migrate.py` for the full contract.

`KNOTEN_HOME` is still consulted by the migration so legacy users who pointed it at a non-default directory don't lose their vault. If it's still set after migration (legacy dir moved or already gone), the CLI prints a deprecation warning on each invocation telling the user to use `KNOTEN_*_DIR` instead.

### One `.env` per invocation

`load_settings()` reads **exactly one** `.env` file: `settings.paths.env_file`, which lives at `config_dir / .env`. In dev mode that's `<repo>/.env`; in installed mode it's `~/.config/knoten/.env` (or the OS equivalent). Process env vars always win over the file (`environs.read_env(override=False)`).

## Go version

This is the released program. It keeps notes in one SQLite file, encrypted unless the user asks for a plain one, instead of a folder of Markdown files. Its documentation is in `docs/`, for the site https://knoten.vcoeur.com and for readers on GitHub.

- **A merge to `main` that touches `docs/` or `mkdocs.yml` publishes the site at once.** So the texts must be right for the version that is out at that moment.
- **In `docs/`, indent whatever belongs to a list item by 4 spaces**, also code. With fewer, GitHub shows it well, but the site takes it out of the list. Link to files outside of `docs/` by their address on GitHub.
- The version of the image is in `compose.yaml` and `docs/install.md`: raise it with each release.

- **`internal/store/` is the only code that may create, open or copy the database file.** A test fails if another package imports the SQLite library. Use `store.Create`, `store.Open`, `Store.Read`, `Store.Write`, `Store.Backup`, `store.Restore`, `store.CheckKey`, `Store.ReleaseFreeSpace` and `Store.Check`. `store.ReadPythonIndex` reads the index of the Python version, for the import.
- **The key is checked before anything opens the database for writing.** Opening with a wrong key would delete the write-ahead log, which can hold the only copy of confirmed notes.
- **`internal/store/guard.go` stands between `database/sql` and the SQLite library**, which panics when it runs out of memory. Without it, such a call never returns and keeps its locks.
- **No SQL on the search tables may need memory for each place of a word**, as `bm25`, `highlight` and `snippet` do. One connection has 256 MB, and an agent chooses what notes contain.
- **`internal/access/` decides who may use the server**: password, sessions, login links, tokens of agents, devices of the owner and their pairing codes. It is the only package besides `internal/notes/` with SQL, and only on its own tables, `access_*`. A test checks that. Secrets are only stored as hashes.
- **The token of a device opens only the calls for sync**, and nothing else opens them: `level.mayUse` compares `device` for equality. A device has no viewer: only `request.viewerForSync` in `internal/server/sync.go` gives it rights on notes, and only calls for sync may use it. The sender of revisions is the id from the login, never something in the request. Tell devices apart by their id, never by their name, which can be used again. `internal/access/pairing_code.go` makes and reads pairing codes, for both sides.
- **`internal/server/` answers HTTP.** Every call is in the table `routes` with who may use it, and needs a section with an example in `docs/api.md`, which a test sends to a real server. No rule about notes and no SQL. The log never has a title, a search, an id, a token, the name of a device, a cookie or an address of a visitor. A route that reads a body asks for admission again afterwards, as `withBody` does, and `oneAtATime` asks again after waiting.
- **No message and no answer repeats a text of a visitor whose length was not checked.** Every JSON body goes through `receiveObject`, which calls `exchange.CheckShape` before anything is decoded: it limits the number of values, the nesting and the length of each name and value (6000 bytes as written). A field that can be longer is declared in the method `LongFields` of its type of request, and nowhere else. Error messages repeat such a text only through `notes.Shorten`, also one from a path or a parameter.
- **A JSON body of 68 MB needs about 600 MB of memory at worst.** The comment of `receiveObject` has the sum. JSON inside a text, as the properties of a revision, needs a limit of its own before it is parsed.
- **`web/` has the source of the web pages, and `internal/web/` embeds what `make web` builds from it.** The Go tests need no Node. When the JSON of a call changes, change `web/src/api/documents.ts` too: `make web-test` compares it with real answers, and needs `make web` first.
- **The web pages save a note only through `web/src/notes/`**, never with a call of their own to change it. Note text never goes through a `<textarea>` or an `<input>`, which change line ends. Both texts of the pages, `web/src/texts/en.ts` and `fr.ts`, change together.
- **What a note contains is hostile input for the pages too**: no `dangerouslySetInnerHTML`, no script or image from another site, and a limit on what is drawn at once.
- **`internal/exchange/` has the JSON of both the command line and the server**, and the table of error kinds, each with its exit code and HTTP status. Do not write JSON types for notes elsewhere.
- **Never ask for a second connection while a transaction runs**: a database has at most 16 connections, so all of them could wait for each other.
- **No agent may keep the owner waiting for long.** A call that follows links or reads many notes uses `readBriefly` in `internal/notes/`, and its route `inTurn`. The turns come from `internal/turns/`. A test fails if a new call of agents has no turn, unless it is in `callsWithoutTurn`.
- **A call that moves revisions uses `withRevisions`**, which limits how many bodies and answers of devices are in memory. A new error for one note goes in `ofOneNote`, so that it does not stop the others. An error that passes later must not be `over_limit`, which means never. A route with the content of a file has `movesFile`, so that notes do not wait for it. `visitor.turnName` is the name for turns: an empty one is the owner's turn.
- **Never read a whole list into the memory of Go on the server.** Use `queryPage`, or `LIMIT` in SQL. `notes.WholeList` is only for the command line. Do not sort long titles in SQLite either: a connection has 256 MB. Read them in the order of an index.
- **`internal/cli/` reads arguments, calls the other packages and prints.** No rule about notes and no SQL. A command returns a `result` with its JSON document and its text. Text goes through `printable`, so that no note can control the terminal. A new kind of error goes in `ErrorKinds` in `internal/exchange/errors.go`. A new field of an error goes in `errorFields`.
- **Every command needs a case in `commandCases`, a line in `docs/commands.md`, and, if agents use it, a line in `internal/cli/skill/SKILL.md`.** Tests fail if a command or an error is missing, or if these texts name a flag that does not exist. Keep the skill free of conventions about notes.
- **Tests of the command line start real processes** through `newHome`, which points every folder at a temporary one. Never run the program in a test or by hand without setting `KNOTEN_DATABASE`, `KNOTEN_KEY_FILE` and `HOME`: it would find the real notes.
- **Every server is started by `vault.startServer`** in `internal/cli/open.go`, which writes its address to `<name>.address` for `knoten open` and `knoten status --server`. The record of a server that has ended is removed before a server starts, and the new record is written once the server listens. `knoten open` reads the record only while the database is served. For an instant during a start, the reservation is held while the old record is still there, so the record is not a proof of who answers at its address. `knoten open` looks for a browser before it starts a server or makes a login link, so one that finds no browser changes nothing. It gives a login link only to a server of this computer, and never prints or logs it, also not in an error. `internal/browser/` finds and starts the browser: from fixed places on macOS and Windows, from the search path on Linux, never through a shell, and without the `KNOTEN_` variables, one of which can hold the key. The program of the tests replaces `findBrowser`, `showInBrowser` and `embeddedPages`, so no test opens a window.
- **Schema changes** are appended to `migrations` in `internal/store/migrate.go`. Never edit one that was released. Foreign keys are off while they run and are checked before the commit, so a table can be rebuilt.
- **`internal/notes/` holds every rule about notes.** The command line, the API and sync call `notes.Notebook` and add no rules. Every call takes a `Viewer`, and the zero `Viewer` is refused. An agent's `Viewer` has a name, which the history records and only the owner can read.
- **An agent must never learn that a hidden note exists**, not even through an error, a count or the order of search results. Read notes through `session.load` or with `Viewer.sees` in the SQL. A test fails if a new exported method is not added to `steps` in `viewer_test.go`.
- **Notes are saved only by `session.save`**, which writes the note, its revision and what is derived from them together. Sync uses the same `storeNote` and `indexSaved`, but `storeReceived` copies the revisions inside the database. Each change of a note gets a number in `storeNote`, and `Purge` draws one too. Content is in `notes`, `revisions` and the attachment tables. Everything else can be rebuilt by `Repair`, and must be covered by `Check`.
- **An id from outside is checked before it is used**: `requireNewRevisionID` for a revision that a page names, `ownNoteID` for an entry of the inbox. Both accept only the form that knoten makes. A revision id that starts with `HIDDENBY` is refused, because no device would take that revision.
- **Sync** is `sync.go` (what changed, what to send), `receive.go` (the check and the waiting table), `join.go` (accept, merge, conflict notes) and `conflicts.go` (the open conflicts) in `internal/notes/`, without any network. The calls of the server are in `internal/server/sync.go` and their JSON in `internal/exchange/sync.go`. `internal/merge/` merges two versions and knows no database. These rules hold everything together:
  - A revision is stored after its parents, and all revisions of a note lead to its current one. `findReceived` relies on both.
  - What is derived from a note follows the parents of its revisions, never the order in which they arrived, so that it is the same on every device.
  - Whatever comes from another computer goes through `SharedRevision.check` and `findReceived`, on the server and on the devices. A list of changes goes through `ChangeList.check`.
  - `Accept` and `Merge` read and compute before they take the write lock, and start again if the note has changed since. Only copying happens under the lock.
  - Every answer of the server that lets a device confirm or forget something needs the device's proof, checked in the same transaction, and gives it a new one, also when the answer is that a note is gone. A round needs one lock for the database. Otherwise a restored server loses notes for good.
  - The content of files is in `sync_files.go`, in `internal/notes/` and in `internal/server/`. Whatever comes goes through `SharedFile.check` and `ReceiveFile`. It never sets `agent_uploaded_at`: that would show agents a file of a hidden note. A missing file is `ErrContentMissing`, never damage, and `Check` does not report it. A new rule about which files a device sends needs a case in `TestRandomFilesOfDevices`.
  - A limit for what is received must give the same result on every side, whatever the order of arrival. Otherwise one side refuses what another one has. A limit for one step can only be on the server.
- **`Unsynced` in `internal/notes/` counts for the status, and no round uses it.** Its `NotesToHide` counts a hidden note unless this device knows that the server hides it: a needless warning is better than a missing one. A new way in which the server can have a visible version needs a case in `TestNotesThatAgentsCanStillRead`, and `TestReadableNotesAreAlwaysCounted` compares the count with the server while syncs break.
- **`internal/sync/` is the device's side of sync over HTTP**: `Connect` pairs a database with a server, `Round` and `Sync` run a round, `Status` answers without network, `Disconnect` forgets the server. No SQL and no rule about notes: it calls `notes.Notebook`, and its JSON is that of `internal/exchange/sync.go`. A round holds a lock on `<database>.syncing`. The address and the token are in `<database>.connection`, which only the owner may read. The commands are in `internal/cli/sync.go`, which gives its errors their kinds in `adviceOnSync`: no error may end a command with the exit code 0.
- **The owner sees the state of sync through `GET /api/v1/connection`.** `Follow` leaves a copy of what it knows after each look (`Device.Following`), so nobody waits for a round. `syncStateOf` in `internal/cli/sync.go` puts it together with `Status` and gives it to the server as a function: `internal/server/` does not know `internal/sync/`. This answer can hold ids and an address, and is never logged.
- **No error of `internal/sync/` holds a title, an id of a note, a token, the name of a device or an address**, and only `Follow` writes a log. Only `Status` returns the errors of `internal/notes` as they are, and an error about the file with the connection or the lock names that file, so the folder of the database. What the network says of a failure names the server: it stays behind `Unwrap` of an `UnreachableError`, as the cause of a `DatabaseError` does, and a test of a new error calls `requireNothingPrivate`. What the server says of a note goes only into the device's own database, through `forOwner`. Every answer is read up to a limit and goes through `exchange.CheckShape`, and the content of a file is never whole in memory. Its tests use a real server of `internal/server/`, and a new step of a round needs a place in `TestARoundThatIsStoppedAnywhere`: change `roundOfScene` with it.
- **`Device.Follow` is the loop that syncs by itself**, and `vault.runServer` runs it beside every server of `knoten serve` and `knoten open`. It logs a state once, never `Waiting.Reason` nor an error of `Status`. So a round must list everything that waits, also what it did not try: a count that changes from round to round would fill the log. Only a round that had no time for all files (`Result.filesLeft`) lists less, and is logged without a count. A new error that no later round can mend goes in `final`. A failure of sync must never end or slow the server.
- **The files of one round have a limit** (`usualFileTime`), counted apart for sending and fetching: after it, no other file begins, and the next round follows at once. So what hides a note waits for about a minute at most, or until a file that has begun is through. Do not send notes between two files instead. `Sync` does not count such rounds against its limit, and `Follow` goes on at once after such a sync, but only while new files come across (`bringsFilesForward`): not if everything had to be compared, nor if the server lacks a file that it took. **In one `Sync` each file is new at most once in each direction, so a `Sync` ends**, whatever the server says about the same files. Only comparing everything makes all files new again, and such rounds count against the limit. **So every file that was tried must either arrive or get a pause of its own**, also after an answer that is no failure: `distrust` does that for a file that the server takes, which has arrived only when the server no longer names it as missing, and for one that it says it has and does not give. A sent file is new only at its first try, so its entry in `leftAlone` stays for a day after it arrived, and until the end of a `Sync` that takes longer. Otherwise a server that lies would keep the device busy for ever, and the files behind these would never have a turn.
- **Trouble with one file never slows the notes**, and neither does a failed question for the missing files: `postpone` gives that file a pause of its own, and `Result.RetryAfter` stays zero. Only what concerns notes or the whole server sets `round.later`.
- **What a `Device` remembers between two rounds is about one server as it was**: what was refused, which files were tried and which of them have a pause, which files were asked about, and how many rounds failed. `forgetServer` drops it when the connection names another device or server, also when another program paired, and whatever compares everything must empty `leftAlone` too. Not covered: if another program compares everything after a restore of the same server, this one keeps its list of refusals, and what it knows about files, for up to 24 hours. Not covered either: a server that was restored to a moment between a note and its file can lack the file for up to 24 hours, while the status of the device says that nothing waits. Only the server's own JSON error `unauthorized` means that the device was removed: a proxy can answer 401 as well.
- **`TestRandomChangesOnDevices` decides whether sync is right.** A new rule or a new kind of change of a note needs a case there. It hardly notices faults in the rules for restored servers and purges: `TestRandomChangesAndRestores` does, and new rules about those need a case in it. Run both with several seeds and `KNOTEN_NOTES_GATE=full`: the few worlds of the short form often miss a fault. `TestRandomChangesOverHTTP` in `internal/sync/` tests what a round makes of these rules, with three devices, a bad network and restores of the server: a new step of the client needs a case in it, and `KNOTEN_SYNC_GATE=full` runs its long form.
- **Never change the encoding in `revision.fields` and `revision.hash`**: it would make every stored hash wrong. `docs/internals.md` describes it, and a test compares the two.
- **When links, tags, folding or title keys change for the same text, raise `derivedRules`** in `internal/notes/index.go`, and the schema version with it (see `docs/internals.md`). Databases are then updated when they are opened. A test fails if a library update causes such a change.
- **Reading a note must take time in step with its length, whatever the text**, and happens before the write lock is taken. `internal/notes/inline.go` reads the text of paragraphs for this reason. Add new patterns to `hostileTexts` in `markdown_test.go`.
- **`internal/vault/` writes and reads folders of Markdown files.** It never changes a file that knoten did not write, nor a folder that it imports. Whatever an import cannot keep must be a `Finding` in its report, and a new kind of finding needs a line in `findingTitles` in `internal/cli/markdown.go`. `docs/markdown.md` describes the format.
- **A tag `v*` publishes the Go version**, through `.github/workflows/release.yml`: all of `ci.yml` but its job `macos` first, then the packages for Linux and Windows and the source package on PyPI, then the image on `ghcr.io/vcoeur/knoten`. Never push such a tag to try something.
  - PyPI trusts the name of this file, and refuses a job from a reusable workflow. So the jobs `build-and-publish` and `publish-macos` stay in it.
  - What needs a Mac is in `macos.yml`, and must never hold up the rest: a Mac can fail, or be hard to get. A release runs it beside the image, and `publish-macos` uploads the packages for macOS when it has passed. If only the Mac was at fault, use "Re-run failed jobs" within 7 days, after which the packages are gone. If no Mac comes, cancel the run first, once the image is out. If knoten itself is wrong on macOS, publish a new version. Never move the tag: the version would then have packages from two commits. Pull requests and `main` run `macos.yml` as a part of `ci.yml`, and there it must pass.
  - The job `packages` in `ci.yml` makes the very files that are published. It takes nothing from a cache, and a program from elsewhere, other than what builds the pages, runs only after the files are handed on. They are fetched by the number of the artifact, because any job of the run can replace what has its name.
  - A job that can publish, and the job `packages`, name each action by its commit. Every job gets only the rights that it needs. A name from a tag or a pull request reaches a shell only as a variable.
  - `release/try_package.py` and `release/try_image.sh` use a package and an image as a new user would. `ci.yml` and `macos.yml` run them on each system. Both also run on your computer, after `make go-wheels` or `docker build`.
- **`release/` makes the packages, and publishes nothing.** `make go-wheels` builds the web pages and packs the program for PyPI, and the `Dockerfile` makes the image. The source package that comes with the wheels only holds a message: without it, pip and uv install the old Python version on systems that have no wheel. It must never build anything. Both first run `release/notices`, which writes the licenses of everything in the program for `knoten licenses`. It fails if a library has no license text, or a text with an unexpected or unknown license: look at the library, then change `release/notices/tables.go`. CC BY 4.0 is accepted for icons only. `partsByOthers` lists code, icons and fonts that a library copied from others without naming them as packages. `webPieces` names the pieces of a few lines from web sites. `release/looked-at.txt` has the version of each library in which somebody has looked for such copies. For a new library, for another version of any of them and for a new Go such as 1.27, `release/notices` stops and names them all: search their whole source for "license", "copyright" and addresses, change the tables, then accept the versions with `go run ./release/notices -looked`. Nothing asks for a look after an update of Go such as 1.26.13, nor when knoten begins to use another part of a library. The files that are read have "license", "copying", "copyright", "notice", "patents" or "third-party" in their names, and lie in the folder of the package. The same patterns are in `web/libraries.ts`, which finds what is in the pages. The Go version is in the line `toolchain` of `go.mod` and in the `Dockerfile`: change both, and before you accept a new Go with `-looked`, because the list holds only one.
- In a git worktree, `go build` can fail with "error obtaining VCS status". `make go-build` avoids it.
- Checks: `make go-lint`, `make go-test`, for the pages `make web-check` and `make web-test`, and `make go-gate` after any change to `internal/store/`, to `internal/merge/`, to how `internal/notes/` saves or syncs, or to the version of the SQLite library. It also runs the long random tests of `internal/merge/` (`KNOTEN_MERGE_GATE=full`, about 3 minutes).

## Commands

```bash
make dev-install   # install all deps incl. dev
make test          # pytest
make lint          # ruff check + format --check
make format        # ruff check --fix + format
make sync          # incremental sync
make sync-full     # full refetch
make tool-install  # install `knoten` globally via `uv tool install`
```

## Workflow

1. After any code change: `make format` — enforced by ruff.
2. Before committing: `make lint && make test`.
3. When adding a new CLI command: add a test in `tests/test_cli_smoke.py` that at minimum runs it with `--json` on an empty store to catch wiring regressions.
4. When changing the store schema: bump `SCHEMA_VERSION` in `knoten/repositories/store.py` and document the migration in the commit message.

## Key code locations

- CLI entrypoint: `knoten/cli/main.py` — one Typer function per subcommand, all wiring identical (load → lock → Store → `_build_backend` → service → render).
- Schema dump: `knoten/services/schema.py` — `knoten schema --json` introspects the live Typer/Click app for commands+flags and reads the family/permission/error tables from the modules that own them, so the contract never drifts. Pure data; no network.
- Inbox quick-capture: `knoten/cli/inbox.py` — `knoten inbox add|append|list`, a sub-app that captures a file / URL / text into a fleeting `#inbox` note. The filename grammar (`- YYYY-MM-DD HHMM inbox <slug>` fleetings, `YYYY-MM-DD+ inbox <slug> HHMM<ext>` file notes) is owned by `compose_inbox_fleeting_filename` / `compose_inbox_file_filename` and documented in `docs/commands.md` (§ Inbox) of the tag `v0.10.0`. `inbox list` excludes `inbox-promoted` notes in SQL so `total` is the global pending count.
- CiteKey ecosystem: `knoten citekeys` lists the vault's taken CiteKeys (distinct non-empty `source` values via `Store.distinct_citekeys`) so a sibling minting tool (quelle) can avoid collisions. `knoten reference --from-source` turns a quelle Source JSON into a CiteKey-anchored reference note — the pure Source→note mapping lives in `knoten/services/notes.py:source_to_reference_inputs` (with the `QUELLE_KIND_TO_REFERENCE_KIND` constant beside it), so it is unit-testable with no backend.
- Agent skill: bundled at `knoten/skill/SKILL.md` (package data, force-included in the wheel via `pyproject.toml`). `knoten/cli/skill.py` (`knoten skill install|status`) copies it into a skills dir. Keep `SKILL.md` convention-free — it is the public CLI contract, not Alice's vault conventions.
- MCP server: `knoten/cli/mcp_server.py` — `knoten mcp serve` is an opt-in stdio facade. The `_do_*` helpers carry the logic (no `mcp` dependency, unit-testable); `serve` wires them onto FastMCP. `mcp` is an optional extra (`knoten[mcp]`).
- Backend protocol + data types: `knoten/repositories/backend.py`.
- Remote implementation: `knoten/repositories/remote_backend.py` — bearer-token httpx wrapper. All exceptions inherit from `knoten/repositories/errors.py`.
- Local implementation: `knoten/repositories/local_backend.py` — filesystem + Store. See the `## Backends` section for the LocalBackend-specific gotchas (stat walk, trash, rename cascade).
- Filename parser: `knoten/services/knoten_filename.py` — Python port of the upstream backend's TypeScript filename parser. LocalBackend uses it to derive family + source from a `NoteDraft.filename` on create and rename.
- Store: `knoten/repositories/store.py` — schema in `_SCHEMA`, all queries are explicit SQL strings (no ORM).
- FTS5 search: `Store.search()` — weights `(1.0, 10.0, 1.0, 5.0)` map to (note_id, title, body, filename). Keep the UNINDEXED `note_id` weight in the list or bm25 silently mis-weights.
- Fuzzy search: `Store.search_fuzzy()` — combines a second FTS5 virtual table `notes_fts_trigram` (tokenize='trigram', used for substring matching) with a `rapidfuzz.process.extract` pass over titles+filenames. Both FTS tables must stay in sync: `upsert_note`, `upsert_placeholder`, and `delete_note` all write to both, and `fts_cardinality_check` covers both. Combined score = rapidfuzz WRatio (0..100) + 30 if the note is also a trigram substring hit.
- Sync orchestration: `knoten/services/sync.py` — `incremental_sync` is the real work; `full_sync` delegates to it with a cleared cursor. The pull pass fetches note bodies in chunks of 50 via `POST /api/notes/batch-read` (`_pull_note_bodies`); when the route itself 404s (a server predating the endpoint) it falls back to per-note `GET /api/notes/{id}` for the rest of the run — `BatchReadUnsupportedError`, detected once, never retried per chunk. The reconcile catch-up, rename-cascade refresh, and post-push refetch stay per-note. Server-provided values are validated at the ingest boundary and a failure skips that one note with a warning naming it, counted in `skipped_invalid` — never aborting the run. Two cases: hostile filenames (path separators / NUL / empty) and frontmatter values containing control characters (`FrontmatterValidationError` from the writer). The same per-note skip applies to every path that mirrors a server payload: pull pass, reconcile re-fetch, post-push re-fetch, and the edit rename-cascade refresh.
- File writing: `knoten/repositories/vault_files.py` — atomic writes via tmp + rename, path derivation in `path_for_note`. The writer validates that the server-provided relative path stays inside the vault before touching disk, and rejects frontmatter values containing control characters (`FrontmatterValidationError`, enriched with the note's id + filename so interactive writes fail loudly naming the note — the mirror writes frontmatter as single-line YAML scalars, and a value embedding `\n---\n` would shift the frontmatter fence). `strip_frontmatter` lives here too — the single inverse of `render_note_markdown`, shared by services and `LocalBackend` (never re-implement it locally).

## Testing conventions

- pytest-httpx to mock the remote. The fixture `_clear_proxy_env` in `tests/conftest.py` strips system proxy env vars so httpx.Client doesn't try to wire up SOCKS during tests.
- SQLite tests run against a real per-test sqlite file in a `tmp_path` — no mocks.
- Ingest tests verify both the file on disk and the store row in one go (`tests/test_ingest_and_files.py`).
