package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
)

// migrations holds every schema change, oldest first. The schema version of a database is the number
// of changes it has received. Released changes are never edited or removed: add a new one instead.
var migrations = []string{
	`CREATE TABLE metadata (
		name  TEXT PRIMARY KEY,
		value TEXT NOT NULL
	) STRICT, WITHOUT ROWID`,

	// Notes. The rules for this content are in the notes package. Times are in milliseconds since 1970, UTC.
	`-- The current state of each note, trashed ones included. It repeats the content of the latest revision.
	-- title_key is the title without its case, and is derived from it.
	CREATE TABLE notes (
		number      INTEGER PRIMARY KEY, -- Local to this database. The search tables use it as their row number.
		id          TEXT    NOT NULL UNIQUE,
		revision_id TEXT    NOT NULL REFERENCES revisions(id) DEFERRABLE INITIALLY DEFERRED,
		hidden      INTEGER NOT NULL CHECK (hidden IN (0, 1)),
		created_at  INTEGER NOT NULL,
		updated_at  INTEGER NOT NULL,
		deleted_at  INTEGER,
		title       TEXT    NOT NULL,
		title_key   TEXT    NOT NULL,
		kind        TEXT    NOT NULL,
		aliases     TEXT    NOT NULL, -- A JSON list.
		properties  TEXT    NOT NULL, -- A JSON object.
		body        TEXT    NOT NULL
	) STRICT;
	-- Not unique: an agent may use the title of a note that is hidden from it, and two devices may choose one title.
	-- With "hidden" in it, a search by an agent finds the visible notes in this index alone.
	CREATE INDEX notes_live_title ON notes(title_key, hidden) WHERE deleted_at IS NULL;
	CREATE INDEX notes_revision ON notes(revision_id); -- Each new revision makes SQLite look for the notes that name it.

	-- Every state that a note has had. Rows are added and never changed, apart from "unsent".
	CREATE TABLE revisions (
		sequence         INTEGER PRIMARY KEY, -- The order in which this database received them.
		id               TEXT    NOT NULL UNIQUE,
		note_id          TEXT    NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
		parent_id        TEXT    REFERENCES revisions(id),
		second_parent_id TEXT    REFERENCES revisions(id), -- Only for a merge.
		parent_withheld  INTEGER NOT NULL CHECK (parent_withheld IN (0, 1)), -- 1 if it has a parent that this database must not have.
		created_at       INTEGER NOT NULL,
		note_created_at  INTEGER NOT NULL, -- Repeats the date of the note, so that the hash covers it.
		author           TEXT    NOT NULL,
		unsent           INTEGER NOT NULL CHECK (unsent IN (0, 1)), -- 1 until a server has the revision.
		hash             BLOB    NOT NULL,
		hidden           INTEGER NOT NULL CHECK (hidden IN (0, 1)),
		deleted          INTEGER NOT NULL CHECK (deleted IN (0, 1)),
		title            TEXT    NOT NULL,
		kind             TEXT    NOT NULL,
		aliases          TEXT    NOT NULL,
		properties       TEXT    NOT NULL,
		body             TEXT    NOT NULL
	) STRICT;
	CREATE INDEX revisions_note ON revisions(note_id);
	CREATE INDEX revisions_parent ON revisions(parent_id);
	CREATE INDEX revisions_second_parent ON revisions(second_parent_id);

	-- The tables from here to the search tables are derived from the ones above and can be rebuilt.
	-- Which version of the rules computed the rows of a note. Notes without a row, or with another version, are computed again.
	CREATE TABLE derived_versions (
		note    INTEGER PRIMARY KEY REFERENCES notes(number) ON DELETE CASCADE,
		version TEXT    NOT NULL
	) STRICT;

	CREATE TABLE note_aliases (
		note      INTEGER NOT NULL REFERENCES notes(number) ON DELETE CASCADE,
		alias_key TEXT    NOT NULL,
		since     INTEGER NOT NULL, -- When the note got the alias. The latest note to get it wins.
		PRIMARY KEY (note, alias_key)
	) STRICT, WITHOUT ROWID;
	CREATE INDEX note_aliases_key ON note_aliases(alias_key);

	CREATE TABLE note_links (
		note       INTEGER NOT NULL REFERENCES notes(number) ON DELETE CASCADE,
		position   INTEGER NOT NULL,
		target     TEXT    NOT NULL,
		target_key TEXT    NOT NULL,
		heading    TEXT    NOT NULL,
		label      TEXT    NOT NULL,
		PRIMARY KEY (note, position)
	) STRICT, WITHOUT ROWID;
	CREATE INDEX note_links_target ON note_links(target_key);

	CREATE TABLE note_tags (
		note INTEGER NOT NULL REFERENCES notes(number) ON DELETE CASCADE,
		tag  TEXT    NOT NULL,
		PRIMARY KEY (note, tag)
	) STRICT, WITHOUT ROWID;
	CREATE INDEX note_tags_tag ON note_tags(tag);

	CREATE TABLE revision_attachments (
		revision INTEGER NOT NULL REFERENCES revisions(sequence) ON DELETE CASCADE,
		hash     TEXT    NOT NULL, -- The attachment may be missing.
		PRIMARY KEY (revision, hash)
	) STRICT, WITHOUT ROWID;
	CREATE INDEX revision_attachments_hash ON revision_attachments(hash);

	-- Agents have their own search table without the hidden notes. In a shared one, hidden notes would take time and
	-- memory in the searches of an agent.
	CREATE VIRTUAL TABLE search_owner USING fts5(
		title, aliases, body, prefix='2 3', tokenize='unicode61 remove_diacritics 0');
	CREATE VIRTUAL TABLE search_agents USING fts5(
		title, aliases, body, prefix='2 3', tokenize='unicode61 remove_diacritics 0');

	-- Attachments. The bytes are in pieces of a fixed size, so that none is ever held whole in memory.
	CREATE TABLE attachments (
		number           INTEGER PRIMARY KEY AUTOINCREMENT, -- Never reused, or a removed upload could write into another one.
		hash             TEXT    UNIQUE, -- Of the whole content. NULL until the last piece is saved.
		size             INTEGER NOT NULL,
		uploaded_at      INTEGER NOT NULL,
		name             TEXT    NOT NULL,
		media_type       TEXT    NOT NULL,
		agent_name       TEXT, -- What an agent called it, if one ever uploaded it. Agents see this name.
		agent_media_type TEXT,
		-- When an agent last uploaded it. Agents see the attachment while this is set, even if no note refers to it.
		agent_uploaded_at INTEGER
	) STRICT;
	CREATE TABLE attachment_pieces (
		attachment INTEGER NOT NULL REFERENCES attachments(number) ON DELETE CASCADE,
		position   INTEGER NOT NULL,
		bytes      BLOB    NOT NULL,
		PRIMARY KEY (attachment, position)
	) STRICT`,

	// Who may use the server. The rules are in the access package. Secrets are only stored as hashes. Times are as above.
	`CREATE TABLE access_password (
		only_row INTEGER PRIMARY KEY CHECK (only_row = 1),
		hash     TEXT    NOT NULL, -- Argon2id, with its salt and its cost.
		set_at   INTEGER NOT NULL
	) STRICT;

	CREATE TABLE access_sessions (
		id          TEXT    PRIMARY KEY, -- A name for lists. It opens nothing.
		secret_hash BLOB    NOT NULL UNIQUE,
		login       TEXT    NOT NULL, -- How it started: "password" or "link".
		created_at  INTEGER NOT NULL,
		expires_at  INTEGER NOT NULL
	) STRICT;

	CREATE TABLE access_login_links (
		secret_hash BLOB    PRIMARY KEY,
		expires_at  INTEGER NOT NULL
	) STRICT;

	-- Revoked tokens stay, because the history of the notes names them: another agent must not get the same name.
	CREATE TABLE access_tokens (
		name         TEXT    PRIMARY KEY,
		secret_hash  BLOB    NOT NULL UNIQUE,
		kind         TEXT    NOT NULL, -- "agent". An unknown kind opens nothing. The devices of the owner have a table of their own.
		access       TEXT    NOT NULL, -- For an agent: "read", "append" or "write".
		created_at   INTEGER NOT NULL,
		expires_at   INTEGER, -- NULL if it has no end.
		revoked_at   INTEGER,
		last_used_at INTEGER  -- Only to the hour.
	) STRICT`,

	// Sync between a server and the devices of the owner. The rules are in the notes package. The same tables are on both sides.
	`-- Every change of a note draws the next number and a random mark. A database that was put back to an older copy gives
	-- the same numbers again, but with other marks.
	CREATE TABLE changes (
		number INTEGER PRIMARY KEY AUTOINCREMENT, -- Never given twice, not even after a purge.
		mark   TEXT    NOT NULL
	) STRICT;

	-- Apart from the notes, because writing a column there writes the whole text again.
	CREATE TABLE note_sync (
		note          INTEGER PRIMARY KEY REFERENCES notes(number) ON DELETE CASCADE,
		change_number INTEGER NOT NULL UNIQUE REFERENCES changes(number), -- Of the latest change.
		confirmed_id  TEXT    REFERENCES revisions(id) ON DELETE SET NULL, -- What the server has, as far as this device knows.
		problem       TEXT    NOT NULL DEFAULT '' -- Why the server refused the note last, or ''.
	) STRICT;
	CREATE INDEX note_sync_confirmed ON note_sync(confirmed_id);

	INSERT INTO changes SELECT row_number() OVER (ORDER BY r.sequence, n.number), lower(hex(randomblob(8)))
		FROM notes n LEFT JOIN revisions r ON r.id = n.revision_id;
	INSERT INTO note_sync SELECT n.number, row_number() OVER (ORDER BY r.sequence, n.number), NULL, ''
		FROM notes n LEFT JOIN revisions r ON r.id = n.revision_id;
	-- "confirmed_id" replaces the column "unsent" of revisions. The column stays and is always 0 in new rows, because dropping
	-- it writes every revision again in one step, for which a large history needs more memory than a connection has.
	CREATE INDEX revisions_conflict ON revisions(author) WHERE substr(author, 1, 9) = 'conflict:'; -- Finds the conflict notes of a note.

	-- Revisions that came from elsewhere and do not count yet, because the others of their note are missing.
	CREATE TABLE waiting_revisions (
		number           INTEGER PRIMARY KEY AUTOINCREMENT, -- The order in which they came. Never given twice, so it names the content too.
		sender           TEXT    NOT NULL, -- The id of the device, or '' for the server.
		received_at      INTEGER NOT NULL,
		size             INTEGER NOT NULL, -- About the bytes that it takes here.
		id               TEXT    NOT NULL,
		note_id          TEXT    NOT NULL,
		parent_id        TEXT,
		second_parent_id TEXT,
		parent_withheld  INTEGER NOT NULL CHECK (parent_withheld IN (0, 1)),
		created_at       INTEGER NOT NULL,
		note_created_at  INTEGER NOT NULL,
		author           TEXT    NOT NULL,
		hash             BLOB    NOT NULL,
		hidden           INTEGER NOT NULL CHECK (hidden IN (0, 1)),
		deleted          INTEGER NOT NULL CHECK (deleted IN (0, 1)),
		attachments      TEXT    NOT NULL, -- A JSON list of the hashes in it, so that nobody waits while they are looked for.
		title            TEXT    NOT NULL,
		kind             TEXT    NOT NULL,
		aliases          TEXT    NOT NULL,
		properties       TEXT    NOT NULL,
		body             TEXT    NOT NULL,
		UNIQUE (sender, id)
	) STRICT;
	CREATE INDEX waiting_revisions_note ON waiting_revisions(sender, note_id, received_at, size);

	-- Only used on a device: where it is in the changes of the server.
	CREATE TABLE sync_state (
		only_row     INTEGER PRIMARY KEY CHECK (only_row = 1),
		read_number  INTEGER NOT NULL, -- The last change that was read.
		read_mark    TEXT    NOT NULL,
		proof_number INTEGER NOT NULL, -- The newest change of the server at its last answer.
		proof_mark   TEXT    NOT NULL
	) STRICT;
	INSERT INTO sync_state VALUES (1, 0, '', 0, '');

	-- Only used on a device: notes that the server has in a version that is not here yet.
	CREATE TABLE sync_wanted (
		note_id       TEXT    PRIMARY KEY,
		change_number INTEGER NOT NULL, -- Of the server.
		problem       TEXT    NOT NULL -- Why it could not be taken over, or ''.
	) STRICT;
	CREATE INDEX sync_wanted_order ON sync_wanted(change_number)`,

	// The devices of the owner that may sync with this server. The rules are in the access package.
	`CREATE TABLE access_devices (
		id           TEXT    PRIMARY KEY, -- Random, and never given to another device.
		name         TEXT    NOT NULL,
		secret_hash  BLOB    NOT NULL UNIQUE,
		created_at   INTEGER NOT NULL,
		removed_at   INTEGER, -- The row of a removed device stays.
		last_used_at INTEGER  -- Only to the hour.
	) STRICT;
	CREATE UNIQUE INDEX access_devices_name ON access_devices(name) WHERE removed_at IS NULL;

	CREATE TABLE access_pairing_codes (
		secret_hash BLOB    PRIMARY KEY,
		expires_at  INTEGER NOT NULL
	) STRICT;

	-- Tells this database from every other one. A backup has the same identity, so a device knows a restored server again.
	CREATE TABLE access_identity (
		only_row INTEGER PRIMARY KEY CHECK (only_row = 1),
		identity TEXT    NOT NULL
	) STRICT;
	INSERT INTO access_identity VALUES (1, lower(hex(randomblob(16))))`,

	// This version also marks that links are read from properties, see derivedRules in the notes package.
	`-- The notes that the owner opened last. This cannot be rebuilt, concerns only this database, and no device or agent learns of it.
	CREATE TABLE consulted_notes (
		note     INTEGER PRIMARY KEY REFERENCES notes(number) ON DELETE CASCADE,
		position INTEGER NOT NULL UNIQUE -- The highest is the last. No date, because a clock can be set back.
	) STRICT;

	CREATE INDEX notes_live_created ON notes(created_at, id) WHERE deleted_at IS NULL`,

	// The schema with which everybody starts: see schema.go in the notes package. Its first revision is the same in every database, so
	// that changes made on two devices before their first sync have a common start. The hash is over all of it.
	`INSERT INTO notes (id, revision_id, hidden, created_at, updated_at, deleted_at, title, title_key, kind, aliases, properties, body)
		VALUES ('00000000-0000-4000-8000-736368656d61', 'KNOTENSCHEMAFIRSTREVISION2', 0, 1798761600000, 1798761600000, NULL,
			'Schema', 'schema', 'schema', '[]', '{'
			|| '"property authors":{"form":"link","several":true,"to":{"kind":"entity","types":["person","organization"]}},'
			|| '"property doi":{"form":"text"},'
			|| '"property location":{"form":"text"},'
			|| '"property organizations":{"form":"link","several":true,"to":{"kind":"entity","types":["organization"]}},'
			|| '"property rating":{"form":"number"},'
			|| '"property url":{"form":"url"},'
			|| '"today":"journal",'
			|| '"type article":{"kind":"source","meant_for":"An article in a journal, a newspaper or a magazine","requires":["authors"],"suggests":["date","doi","url","files"]},'
			|| '"type book":{"kind":"source","meant_for":"A printed or electronic book","requires":["authors"],"suggests":["date","files"]},'
			|| '"type document":{"kind":"source","meant_for":"A file that is not published, such as a report, a letter or a manual","requires":["files"],"suggests":["date","authors"]},'
			|| '"type draft":{"kind":"note","meant_for":"A text that is not finished"},'
			|| '"type idea":{"kind":"note","meant_for":"One thought that makes sense by itself"},'
			|| '"type journal":{"kind":"note","meant_for":"What belongs to one day","requires":["date"]},'
			|| '"type media":{"kind":"source","meant_for":"A video, a podcast, a talk or a film","requires":["url"],"suggests":["date","authors"]},'
			|| '"type organization":{"kind":"entity","meant_for":"A company, an association, a school or an institution","suggests":["url"]},'
			|| '"type person":{"kind":"entity","meant_for":"A person","suggests":["url"]},'
			|| '"type thing":{"kind":"entity","meant_for":"Anything else that has a name, such as a product, a place or a tool","suggests":["url"]},'
			|| '"type topic":{"kind":"entity","meant_for":"A subject that several notes are about","suggests":["url"]},'
			|| '"type web":{"kind":"source","meant_for":"A page on a website","requires":["url"],"suggests":["date","authors"]}'
			|| '}', '');
	INSERT INTO revisions (id, note_id, parent_withheld, created_at, note_created_at, author, unsent, hash, hidden, deleted,
			title, kind, aliases, properties, body)
		SELECT revision_id, id, 0, updated_at, created_at, 'import', 0,
			x'e74c202f18d0ad73df0de1cded031f511a3d2cfdbf6a997f891ab167904af32c',
			hidden, 0, title, kind, aliases, properties, body
		FROM notes WHERE id = '00000000-0000-4000-8000-736368656d61';
	INSERT INTO changes (mark) VALUES (lower(hex(randomblob(8))));
	INSERT INTO note_sync SELECT n.number, (SELECT max(number) FROM changes), NULL, ''
		FROM notes n WHERE n.id = '00000000-0000-4000-8000-736368656d61'`,

	// The notes package fills it when it opens the database, because derivedRules has changed with it.
	`-- The values of the properties, to find notes by them. Derived from the notes, like the tables of links and tags.
	CREATE TABLE note_properties (
		note      INTEGER NOT NULL REFERENCES notes(number) ON DELETE CASCADE,
		name      TEXT    NOT NULL,
		position  INTEGER NOT NULL, -- In a list of values.
		value_key TEXT    NOT NULL, -- The text without case and accents, or the key of the title that it links to.
		is_link   INTEGER NOT NULL CHECK (is_link IN (0, 1)),
		PRIMARY KEY (note, name, position)
	) STRICT, WITHOUT ROWID;
	CREATE INDEX note_properties_value ON note_properties(name, value_key, note)`,
}

// migrate applies the missing changes in one transaction: the database gets all of them or none.
// Foreign keys are off meanwhile. Otherwise a change that rebuilds a table, and so drops the old one,
// would also delete every row that refers to it with ON DELETE CASCADE.
func migrate(ctx context.Context, database *sql.DB, changes []string) error {
	version, err := schemaVersion(ctx, database)
	if err != nil {
		return err
	}
	if version == len(changes) {
		return nil
	}
	if err := checkVersion(version, len(changes)); err != nil {
		return err
	}
	connection, err := database.Conn(ctx)
	if err != nil {
		return err
	}
	defer connection.Close()
	// SQLite ignores this setting inside a transaction.
	if _, err := connection.ExecContext(ctx, `PRAGMA foreign_keys=off`); err != nil {
		return fmt.Errorf("prepare the migration: %w", err)
	}
	// The connection is thrown away with its setting. Turning foreign keys on again could be ignored too:
	// after a cancellation, the transaction ends in the background.
	defer connection.Raw(func(any) error { return driver.ErrBadConn })
	return inTransaction(ctx, connection, nil, func(transaction *sql.Tx) error {
		// Another process may have migrated while this one waited for the write lock.
		version, err := schemaVersion(ctx, transaction)
		if err != nil {
			return err
		}
		if err := checkVersion(version, len(changes)); err != nil {
			return err
		}
		brokenBefore, err := countBrokenReferences(ctx, transaction)
		if err != nil {
			return err
		}
		for ; version < len(changes); version++ {
			if _, err := transaction.ExecContext(ctx, changes[version]); err != nil {
				return fmt.Errorf("migrate the schema to version %d: %w", version+1, err)
			}
		}
		broken, err := countBrokenReferences(ctx, transaction)
		if err != nil {
			return err
		}
		// A database that was damaged before must still open: only then can Check name the damage and Repair undo it.
		if broken > brokenBefore {
			return fmt.Errorf("migrate the schema to version %d: %d more rows refer to a row that does not exist",
				version, broken-brokenBefore)
		}
		_, err = transaction.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version=%d`, version))
		return err
	})
}

func schemaVersion(ctx context.Context, source interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (version int, err error) {
	if err := source.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return 0, fmt.Errorf("read the schema version: %w", err)
	}
	return version, nil
}

func checkVersion(found, supported int) error {
	if found > supported {
		return fmt.Errorf("%w (schema %d, this program supports %d)", ErrNewerVersion, found, supported)
	}
	return nil
}
