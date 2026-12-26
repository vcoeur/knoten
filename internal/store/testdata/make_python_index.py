"""Make python-index.json: a small index written by the Python version of knoten itself.

It holds the database and its write-ahead log as they are while a program has them open, so the
last changes are only in the log, and the rows that a reader must find. The notes are invented. Run
it from the root of the repo:

    uv run --frozen python internal/store/testdata/make_python_index.py

It works in a temporary folder and never reads the vault of the user.
"""

from __future__ import annotations

import base64
import gzip
import json
import os
import sqlite3
import tempfile
from pathlib import Path


def main() -> None:
    with tempfile.TemporaryDirectory() as folder:
        base = Path(folder)
        for name in ("CONFIG", "DATA", "CACHE"):
            os.environ[f"KNOTEN_{name}_DIR"] = str(base / name.lower())
        os.environ.update(
            HOME=folder,
            KNOTEN_HOME=folder,
            KNOTEN_MODE="local",
            KNOTEN_API_URL="",
            KNOTEN_API_TOKEN="",
        )
        result = make_index(base)
    target = Path(__file__).with_name("python-index.json")
    target.write_text(json.dumps(result, ensure_ascii=False, indent=1) + "\n", encoding="utf-8")


def make_index(base: Path) -> dict:
    # Imported late, because these modules look at the environment.
    from typer.testing import CliRunner

    from knoten.cli.main import app
    from knoten.models import NoteSummary
    from knoten.repositories.store import Store
    from knoten.settings import load_settings

    def run(*arguments: str) -> dict:
        result = CliRunner().invoke(app, [*arguments, "--json"])
        if result.exit_code != 0:
            raise SystemExit(f"{arguments}: {result.output}")
        return json.loads(result.stdout)

    properties = base / "properties.json"
    properties.write_text('{"year": "2026", "empty": "", "height": 1.50, "alive": "true"}')
    given = ("--frontmatter-file", str(properties))
    run("create", "--filename", "! Tree", "--body", "See [[@ Ada Example]].\n", *given)
    run("create", "--filename", "! Either/or", "--body", "A slash.\n")
    run("create", "--filename", "@ Ada Example", "--body", "An engineer.\n")
    deleted = run("create", "--filename", "- Été", "--body", "Deleted early.\n", *given)["id"]
    run("delete", deleted, "--yes")
    picture = base / "map.png"
    picture.write_bytes(b"\x89PNG\r\n\x1a\n invented")
    run("upload", str(picture), "--filename", "2026-04-15+ Map.png", "--content-type", "image/png")

    index = load_settings().paths.index_path
    # What only happens with a server.
    with Store(index) as store:
        sent = run("create", "--filename", "! Sent", "--body", "Sent.\n")["id"]
        store.mark_synced(sent)
        gone = run("create", "--filename", "! Deletion not sent", "--body", "Sent.\n")["id"]
        store.mark_synced(gone)
        refused = run("create", "--filename", "! Refused", "--body", "Refused.\n")["id"]
        store.record_push_rejection(refused, reason="invented", at="2026-04-15T10:00:00Z")
        summary = NoteSummary(
            id="00000000-0000-4000-8000-000000000001",
            filename="! Secret",
            title="Secret",
            family="permanent",
            kind="permanent",
            source=None,
            tags=(),
            permissions="LIST",
            created_at="2026-04-14T10:00:00Z",
            updated_at="2026-04-15T10:00:00Z",
        )
        store.upsert_placeholder(summary, path="note/! Secret.md")
    run("delete", gone, "--yes")

    holder = sqlite3.connect(index)  # While it reads, nothing moves from the log to the database.
    holder.execute("PRAGMA journal_mode=WAL")
    holder.execute("BEGIN")
    holder.execute("SELECT count(*) FROM notes").fetchone()
    run("create", "--filename", "! Only in the log", "--body", "Late.\n")
    late = run("create", "--filename", "! Deleted in the log", "--body", "Late too.\n")["id"]
    run("delete", late, "--yes")

    reader = sqlite3.connect(index)
    reader.row_factory = sqlite3.Row

    def rows(query: str) -> list[dict]:
        return [dict(row) for row in reader.execute(query)]

    result = {
        "database": packed(index),
        "log": packed(Path(f"{index}-wal")),
        "notes": rows("SELECT * FROM notes ORDER BY path"),
        "trash": rows("SELECT *, trash_path AS path FROM trashed_notes ORDER BY trash_path"),
        "attachments": rows(
            "SELECT storage_key, original_name, content_type FROM attachments ORDER BY storage_key"
        ),
    }
    reader.close()
    holder.close()
    return result


def packed(path: Path) -> str:
    return base64.b64encode(gzip.compress(path.read_bytes(), mtime=0)).decode()


if __name__ == "__main__":
    main()
