"""Make python-vault.json: a small vault written by the Python version of knoten itself.

It holds every file of the vault, and what the Python version says about each note. The notes are
invented. Run it from the root of the repo:

    uv run --frozen python internal/vault/testdata/make_python_vault.py

It works in a temporary folder and never reads the vault of the user.
"""

from __future__ import annotations

import base64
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
        result = make_vault(base)
    target = Path(__file__).with_name("python-vault.json")
    target.write_text(json.dumps(result, ensure_ascii=False, indent=1) + "\n", encoding="utf-8")


def make_vault(base: Path) -> dict:
    # Imported late, because these modules look at the environment.
    from typer.testing import CliRunner

    from knoten.cli.main import app
    from knoten.models import NoteSummary
    from knoten.repositories.local_backend import LocalBackend
    from knoten.repositories.store import Store
    from knoten.services.notes import ingest_placeholder
    from knoten.settings import load_settings

    def run(*arguments: str) -> dict:
        result = CliRunner().invoke(app, [*arguments, "--json"])
        if result.exit_code != 0:
            raise SystemExit(f"{arguments}: {result.output}")
        return json.loads(result.stdout)

    def create(filename: str, body: str, kind: str | None = None, **frontmatter: object) -> str:
        arguments = ["create", "--filename", filename, "--body", body]
        if kind:
            arguments += ["--kind", kind]
        if frontmatter:
            path = base / "frontmatter.json"
            path.write_text(json.dumps(frontmatter), encoding="utf-8")
            arguments += ["--frontmatter-file", str(path)]
        return run(*arguments)["id"]

    create("@ Ada Example", "Engineer at [[$ Example Corp]].\n", born=1815, active=False)
    create("$ Example Corp", "Makes [[% Example Engine]].\n")
    create("% Example Engine", "A machine. #machine\n")
    create("& Computation", "See [[Key2026= A Book]] and [[missing note]].\n")
    create(
        "Key2026= A Book",
        "The anchor.\n",
        kind="book",
        year=2026,
        price=12.50,
        version="1.10",
        doi="10.1234/example",
        authors=["[[@ Ada Example]]", "Someone, Else"],
        empty=None,
        nothing=[],
        nested={"a": [1, 2]},
        quote='She said "yes": \\o/ # really',
        url="https://example.org/#top",
        zip="01234",
    )
    create("Key2026. One idea", "From [[Key2026= A Book|the book]] and [[@ Ada Example#Life]].\n")
    create("2026-04-15", "Anchor of the day.\n")
    create("2026-04-15 A journal entry", "Wrote [[! A thought]].\r\nWith two kinds of line ends.\n")
    create("- - a list in the title", "- item\n")
    create("- 1984", "A number as the title.\n")
    create("- C# and | pipes", "A title that links cannot name.\n")
    create(
        "! A thought", "---\nThis body starts with a line.\n---\n\n\n\nIt has empty lines.\n\n\n"
    )
    create("! Empty", "")
    create("Without a prefix", "No prefix.\n")
    create("! été", "Accents: é ü 漢字 😀. See [[! ÉTÉ]].\n")

    picture = base / "map.png"
    picture.write_bytes(b"\x89PNG\r\n\x1a\n invented picture \x00\xff")
    run("upload", str(picture), "--filename", "Key2026+ A map.png", "--content-type", "image/png")
    text = base / "raw.txt"
    text.write_text("invented text\n", encoding="utf-8")
    run(
        "upload",
        str(text),
        "--filename",
        "2026-04-15+ Raw data.txt",
        "--content-type",
        "text/plain",
    )
    create(
        "! Uses files",
        "![[Key2026+ A map.png]] and ![[Key2026+ A map.png|large]], "
        "[[Key2026+ A map.png]], `![[Key2026+ A map.png]]`.\n",
    )

    renamed = create("! Old name", "This note was renamed.\n")
    create("! Points to it", "See [[! Old name]] and [[! Old name|that]].\n")
    run("rename", renamed, "! New name")
    deleted = create("! Deleted", "The first deleted note.\n", reason="test")
    run("delete", deleted, "--yes")
    create("! Deleted", "A live note with the title of a deleted one.\n")
    again = create("- Deleted too", "Another deleted note.\n")
    run("delete", again, "--yes")

    settings = load_settings()
    vault = settings.paths.vault_dir
    with Store(settings.paths.index_path) as store:
        ingest_placeholder(
            NoteSummary(
                id="11111111-2222-4333-8444-555555555555",
                filename="! Not readable",
                title="Not readable",
                family="permanent",
                kind="permanent",
                source=None,
                tags=(),
                created_at="2026-01-02T03:04:05Z",
                updated_at="2026-01-02T03:04:05Z",
                permissions="LIST",
            ),
            store=store,
            vault_dir=vault,
        )
    create("! Links to a placeholder", "See [[! Not readable]].\n")

    with Store(settings.paths.index_path) as store:
        backend = LocalBackend(settings, store=store)
        summaries = backend.list_note_summaries(limit=500, offset=0).data
        notes = []
        for summary in summaries:
            note = backend.read_note(summary.id)
            path = store.find_by_id(note.id)["path"]
            notes.append(
                {
                    "id": note.id,
                    "path": path,
                    "filename": note.filename,
                    "family": note.family,
                    "kind": note.kind,
                    "source": note.source,
                    "body": note.body,
                    "frontmatter": note.frontmatter,
                    "created": note.created_at,
                    "updated": note.updated_at,
                    "links": {link.target_title: link.target_id for link in note.wikilinks},
                }
            )
    connection = sqlite3.connect(settings.paths.index_path)
    connection.row_factory = sqlite3.Row
    trash = [dict(row) for row in connection.execute("SELECT * FROM trashed_notes ORDER BY id")]
    attachments = [dict(row) for row in connection.execute("SELECT * FROM attachments")]
    connection.close()
    files = {
        str(path.relative_to(vault)): base64.b64encode(path.read_bytes()).decode()
        for path in sorted(vault.rglob("*"))
        if path.is_file()
    }
    return {
        "files": files,
        "notes": sorted(notes, key=lambda note: note["path"]),
        "trash": trash,
        "attachments": attachments,
    }


if __name__ == "__main__":
    main()
