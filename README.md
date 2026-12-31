# knoten

knoten keeps your notes in one encrypted file on your computer, and links them to each other. You write them in Markdown, in a browser window or in a terminal. AI agents can use the notes that you let them see. If you want, a server of your own brings what you write on one device to all the others.

There is no hosted service, and one database has one owner. [The overview](docs/index.md) says more about what it does and what it does not do.

## Install

With [uv](https://docs.astral.sh/uv/getting-started/installation/) or [pipx](https://pipx.pypa.io/stable/installation/), on Linux, macOS or Windows:

```bash
uv tool install knoten    # Or: pipx install knoten
```

The programs for macOS and Windows are not signed. For a server there is also an image, `ghcr.io/vcoeur/knoten`. [Installing knoten](docs/install.md) has all ways, and how to update and remove it.

**Version 1.0 is another program than 0.10 and earlier.** It does not change your old notes, and does not show them until you import them: see [Coming from knoten 0.10](docs/coming-from-python.md).

## First steps

```bash
knoten init     # Makes the database and its key. Copy the key to another device
knoten open     # Shows the notes in a browser window. Ctrl+C ends it
```

**Without the key, nobody can read the notes, you included.** In a second terminal:

```bash
knoten create "Oak" --body "A tree that needs [[Water]]. #garden"
knoten search gard
```

## Documentation

It is also at [knoten.vcoeur.com](https://knoten.vcoeur.com).

- [The guide](docs/guide.md): from the first note to a second device
- [Commands](docs/commands.md)
- [Notes as Markdown files](docs/markdown.md): export and import
- [The server](docs/server.md) and [the HTTP API](docs/api.md)
- [How knoten works](docs/internals.md): storage, search, sync, and the libraries

## Building and testing it

You need Go 1.26 or later, and Node 22.22 or later for the web pages.

```bash
make web          # Builds the web pages
make go-build     # Builds bin/knoten, with these pages
make go-lint
make go-test
```

[How knoten works](docs/internals.md#development) lists the other checks, and [AGENTS.md](AGENTS.md) the rules for changes. Never try a new build on your own notes: set `HOME`, `KNOTEN_DATABASE` and `KNOTEN_KEY_FILE` to places in a temporary folder.

The program of version 0.10, in Python, is still here, in `knoten/` and `tests/`. Version 1.0 replaces it, but the test data for the import of old notes comes from it.

## License

MIT, see [LICENSE](LICENSE). `knoten licenses` shows it, with those of everything in the program.

This is a personal project, without formal support. Problems can be reported [on GitHub](https://github.com/vcoeur/knoten/issues), and [vcoeur.com](https://vcoeur.com) has a contact form.
