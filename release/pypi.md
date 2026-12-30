# knoten

knoten keeps linked notes in one local database, encrypted by default. You write in Markdown, and link notes with `[[Title]]`.

- **On your computer:** a command line, and pages for the browser with search, history, graph, diagrams and drawings.
- **On your own server, if you want:** the same notes on several devices, also without a network, and a password for the browser.
- **For agents:** every command prints JSON, and an agent never sees the notes that you hide.

```bash
uv tool install knoten    # or: pipx install knoten
knoten init               # Creates the database and its key: copy the key to another device
knoten open               # Shows your notes in a browser window
```

This package is one program for Linux, macOS and Windows. It needs no Python library and no database server.

**This is another program than knoten 0.10 and earlier**, which was written in Python and kept notes as Markdown files. It uses other files, and changes none of the old ones. `knoten import FOLDER` copies the old notes. [Notes as Markdown files](https://github.com/vcoeur/knoten/blob/main/next/markdown.md) says what it keeps.

- [The guide](https://github.com/vcoeur/knoten/blob/main/next/guide.md)
- [Installing, updating and removing](https://github.com/vcoeur/knoten/blob/main/next/install.md)
- [All commands](https://github.com/vcoeur/knoten/blob/main/next/commands.md)
- [The server](https://github.com/vcoeur/knoten/blob/main/next/server.md)

knoten is under the MIT license. `knoten licenses` shows it, with those of the libraries in the program.
