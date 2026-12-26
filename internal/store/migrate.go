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
		kind         TEXT    NOT NULL, -- "agent". Sync will add one for the devices of the owner. An unknown kind opens nothing.
		access       TEXT    NOT NULL, -- For an agent: "read", "append" or "write".
		created_at   INTEGER NOT NULL,
		expires_at   INTEGER, -- NULL if it has no end.
		revoked_at   INTEGER,
		last_used_at INTEGER  -- Only to the hour.
	) STRICT`,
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
		for ; version < len(changes); version++ {
			if _, err := transaction.ExecContext(ctx, changes[version]); err != nil {
				return fmt.Errorf("migrate the schema to version %d: %w", version+1, err)
			}
		}
		if err := checkForeignKeys(ctx, transaction); err != nil {
			return fmt.Errorf("migrate the schema to version %d: %w", version, err)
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
