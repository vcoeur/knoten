# Installing knoten, Go version

**This version is not published yet.** There is no package and no image to download: you build the program from its source, as below. The released version is the Python package described in the [main README](../README.md).

knoten is one program file. It needs no other program to run, no database server and no account.

- [On your computer](#on-your-computer)
- [On a server of your own](#on-a-server-of-your-own)
- [Where the program and the notes are](#where-the-program-and-the-notes-are)
- [Updating](#updating)
- [Removing it without losing notes](#removing-it-without-losing-notes)

## On your computer

### From source

You need Git, `make`, [Go](https://go.dev/dl/) 1.26 or later, and [Node](https://nodejs.org/en/download) 22.22 or later for the web pages. The packages of your system can be older: `go version` and `node --version` tell. A Go older than 1.26.12 downloads that version by itself; without network, `GOTOOLCHAIN=local make go-build` uses the one that you have. A C compiler is not needed.

```bash
git clone https://github.com/vcoeur/knoten.git
cd knoten
make web
make go-build
```

This makes the program `bin/knoten`. `make web` builds the web pages, which `make go-build` then puts into the program. Without `make web`, everything but the pages works. Then `knoten open` fails and says so.

Put the program in a folder where your shell looks for programs, for example:

```bash
mkdir -p ~/.local/bin
install -m 755 bin/knoten ~/.local/bin/knoten
knoten version
```

If the last command is not found, `~/.local/bin` is not in your `PATH`. Add it, or call the program by its path.

**If the Python version is installed, its program is called `knoten` too**, and can be at this very place. Copy the new one under another name then, such as `~/.local/bin/knoten-go`, and use that name wherever these pages say `knoten`. The two versions use different files, so both can stay.

These steps are for Linux and macOS. They were only tried on Linux.

### From PyPI

**Not published yet:** today, `knoten` on PyPI is the Python version, and these commands install that one. A later release will be this version. Then one of these is enough, without Go and without Node:

```bash
uv tool install knoten
pipx install knoten
uvx knoten version      # Runs it without installing it
```

- There will be packages for Linux, for macOS 12 or later, and for Windows, each for x86_64 and arm64. They were tried on Debian and Alpine with x86_64. For a new version, those for macOS can come some hours later than the others: until then, `pip` and `uv` stop on a Mac, and an installed knoten stays as it is. The programs for macOS and Windows have no signature of a known developer.
- **On another system, `pip` and `uv` will stop**, and say how to build knoten from its source or stay with the Python version. With `--only-binary :all:` or `--prefer-binary` of pip, or `--no-build` of uv, they install the Python version 0.10.0 without a word: `knoten --version` shows what you have.
- If you have the Python version from PyPI, an update replaces its program by this one. It uses other files and leaves your old notes as they are: [Notes as Markdown files](markdown.md) says how to copy them.

### The first start

```bash
knoten init
knoten open
```

`knoten init` creates an encrypted database and its key, and prints where they are. **Copy the key file to another device now**, for example in a password manager: without it, the notes and their backups are lost.

`knoten open` shows the notes in a browser window. It needs a screen. Ctrl+C in the terminal ends it.

[The guide](guide.md) goes on from here.

## On a server of your own

A server is only needed to use the same notes on several devices, or to reach them from any browser. It needs a computer that is always on, a name such as `notes.example.org`, and a reverse proxy that does HTTPS, such as Caddy or nginx.

### From source

Build the program on a computer with the same system and the same sort of processor as the server, as above, with `make web`. The server needs neither Go nor Node. Copy the one file to your home folder on the server:

```bash
scp bin/knoten you@notes.example.org:
```

Then put it in its place, on the server:

```bash
sudo install -m 755 ~/knoten /usr/local/bin/knoten
```

The steps below are for Linux with systemd.

1. Make a user for knoten, who alone can read the notes. Then make the database, and set the password for the web pages. It needs at least 12 characters.

   ```bash
   sudo useradd --system --create-home --home-dir /var/lib/knoten --shell /usr/sbin/nologin knoten
   sudo chmod 700 /var/lib/knoten
   cd /
   sudo -u knoten -H /usr/local/bin/knoten init
   sudo -u knoten -H /usr/local/bin/knoten password set
   ```

   The database is then in `/var/lib/knoten/.local/share/knoten/`, and the key in `/var/lib/knoten/.config/knoten/`. **Copy the key to another computer.**

2. Write the service in `/etc/systemd/system/knoten.service`, with the name of your site:

   ```ini
   [Unit]
   Description=knoten
   After=network-online.target
   Wants=network-online.target

   [Service]
   User=knoten
   Environment=HOME=/var/lib/knoten
   WorkingDirectory=/var/lib/knoten
   ExecStart=/usr/local/bin/knoten serve --public-url https://notes.example.org --trusted-proxy 127.0.0.1
   Restart=on-failure

   [Install]
   WantedBy=multi-user.target
   ```

3. Start it now, and at each start of the computer:

   ```bash
   sudo systemctl daemon-reload
   sudo systemctl enable --now knoten
   ```

4. Set up the proxy, as [The server](server.md#on-the-internet) describes. Read it before you open the site to the internet: with a wrong `--trusted-proxy` strangers can keep you from logging in, and the logs of a proxy can hold titles and searches.

5. Pair your devices, as [the guide](guide.md#two-or-more-devices) shows. On the server, every command of knoten runs as its user:

   ```bash
   sudo -u knoten -H /usr/local/bin/knoten device add --public-url https://notes.example.org
   ```

Make backups on the server too, and keep them on another computer. [Backups](server.md#backups) says what a restored one brings back.

### As a container

**No image is published yet.** The source has a `Dockerfile` and an example, `compose.yaml`, with which you build one. You need Docker with Compose, and neither Go nor Node.

```bash
git clone https://github.com/vcoeur/knoten.git
cd knoten
```

Write the address of your site into `compose.yaml`, after `--public-url`. Then:

```bash
docker compose build
docker compose run --rm knoten init
docker compose run --rm knoten password set
docker compose up --detach
docker compose cp knoten:/key/knoten.key ~
```

**Move `knoten.key` from your home folder to another device.** Without it, the notes and their backups are lost.

- **HTTPS comes from a proxy**, such as Caddy, in a container in the network `knoten-proxy`. It passes requests on to `knoten:7979`. No port is published, so nothing else reaches knoten. [The server](server.md#on-the-internet) says what the proxy must do.
- **Two volumes hold everything:** `data` has the database and the files beside it, and `key` has the key. The key is never in the image, and a copy of `data` does not have it. Instead of the volume, the variable `KNOTEN_KEY` can hold the key itself. Whoever may use Docker on that computer can read both.
- **Every command works in the running container**, for example `docker compose exec knoten knoten device add --public-url https://notes.example.org`. The first `knoten` is the name of the service.
- **It runs as the user 65532**, without a shell and without the right to write anywhere but in the volumes. If you use folders of your own instead of the volumes, give them to this user: `sudo chown 65532:65532 FOLDER`. Otherwise knoten says "permission denied".
- **The health check asks the server whether it answers.** `docker compose ps` shows the result.
- **To update**, get the new source, then `docker compose build` and `docker compose up --detach`. The volumes stay. `docker compose down --volumes` deletes them, with all notes.

A backup is made in the volume, and then copied out of it. Its name has the date and the time, because a backup never replaces a file:

```bash
copy=knoten-$(date +%Y-%m-%d-%H%M%S).db
docker compose exec knoten knoten backup "/data/$copy"
docker compose cp "knoten:/data/$copy" .
```

The copy in the volume is not needed any more. The image of knoten has no command to delete it, so another small image does that:

```bash
docker run --rm --volumes-from "$(docker compose ps --quiet knoten)" alpine:3 rm "/data/$copy"
```

With `ls /data` instead of `rm …`, it shows what is there. **Do not delete `knoten.db` or a file whose name begins with `knoten.db`**, except `knoten.db.replaced-…`: that is the database from before a restore. When all is well after a restore, delete it, and `back.db` too.

To restore a backup, here `copy.db`, stop the server first. `--archive` gives the file to the user of knoten:

```bash
docker compose stop
docker compose cp --archive copy.db knoten:/data/back.db
docker compose run --rm knoten backup restore /data/back.db --yes
docker compose up --detach
```

## Where the program and the notes are

| What | Where |
|---|---|
| The program | Where you put it. It can be moved or replaced at any time |
| The database, with all notes and files | `knoten.db` in the data folder of the system, on Linux `~/.local/share/knoten/` |
| The key | `knoten.key` in the settings folder of the system, on Linux `~/.config/knoten/` |

[Where things are](commands.md#where-things-are) has the places on macOS and Windows, and how to choose others. `knoten status` shows which database is used.

- **Keep the database on a disk of this computer, not on a network drive.** There, notes could be lost, because SQLite's write-ahead log does not work over a network. To use the notes on several computers, sync them through [a server](#on-a-server-of-your-own).
- **On Windows, knoten does not check who can read its files**, such as the key and `knoten.db.connection`, which holds the token of a device. The usual places are in your own user folder, which other users normally cannot read. Another folder, for example on a second drive, can be open to every user of the computer.

The other files beside the database belong to it. Do not move or delete them while knoten runs. There is no settings file.

## Updating

If you have a server and devices, update all of them: a device stops syncing if the server has another version of sync.

A new version can change the database, and an older program then refuses it with the error `newer_version`. So keep a backup **and** the old program. A backup never replaces a file: if you have one of this name from the last update, take another name or delete it first.

### Updating on your computer

1. In the folder `knoten` with the source, get the new source and build it:

   ```bash
   git pull
   make web
   make go-build
   ```

2. Stop `knoten open` or `knoten serve` with Ctrl+C. Then make the backup, so that it has everything:

   ```bash
   knoten backup ~/knoten-before-update.db
   ```

3. Keep the old program, and put the new one in its place:

   ```bash
   cp ~/.local/bin/knoten ~/.local/bin/knoten-before-update
   install -m 755 bin/knoten ~/.local/bin/knoten
   knoten check
   ```

4. If you use agents, bring their instructions up to date:

   ```bash
   knoten skill install --force
   ```

**To go back**, stop knoten and put the old program in its place:

```bash
install -m 755 ~/.local/bin/knoten-before-update ~/.local/bin/knoten
knoten status
```

If it refuses the database, restore the backup. What you wrote since the update is not in it:

```bash
knoten backup restore ~/knoten-before-update.db
```

### Updating on a server

Build the new program on the other computer, and copy it to your home folder on the server, as for the installation. Then, on the server:

```bash
sudo systemctl stop knoten
sudo -u knoten -H /usr/local/bin/knoten backup /var/lib/knoten/before-update.db
sudo cp /usr/local/bin/knoten /usr/local/bin/knoten-before-update
sudo install -m 755 ~/knoten /usr/local/bin/knoten
sudo systemctl start knoten
```

If a command before the fourth one fails, stop there, and start the service again: the old program and the notes are as they were.

**To go back:**

```bash
sudo systemctl stop knoten
sudo install -m 755 /usr/local/bin/knoten-before-update /usr/local/bin/knoten
sudo -u knoten -H /usr/local/bin/knoten status
```

If it refuses the database, restore the backup. [Backups](server.md#backups) says what else that brings back:

```bash
sudo -u knoten -H /usr/local/bin/knoten backup restore /var/lib/knoten/before-update.db
```

Then start it again with `sudo systemctl start knoten`.

## Removing it without losing notes

The notes are in the database, not in the program. Removing the program removes no note.

1. Decide what to keep. A backup keeps everything, but needs knoten and the key to be read. An export is a folder of Markdown files that every editor can read, **without encryption**, and without the history and the trash:

   ```bash
   knoten backup ~/knoten-last.db
   knoten export ~/knoten-notes --include-hidden
   ```

   Look into the folder before you go on. Keep the key file with the backup.

2. If the device syncs with a server, run `knoten sync` a last time, then `knoten disconnect`, and remove the device on the server with `knoten device remove`.
3. Remove the program, and the instructions for agents in `~/.config/agents/skills/knoten/` if you installed them:

   ```bash
   rm ~/.local/bin/knoten
   ```

   On a server, make the backup of step 1 as in [Updating on a server](#updating-on-a-server), and copy it and the key to another computer. Then remove the service and the program:

   ```bash
   sudo systemctl disable --now knoten
   sudo rm /etc/systemd/system/knoten.service
   sudo systemctl daemon-reload
   sudo rm /usr/local/bin/knoten
   ```

   **Do not use `userdel -r` for the user `knoten`: it deletes `/var/lib/knoten`, with all notes and the key.**

4. The database and the key are still there. Delete them only when you are sure, one by one. **Do not delete the two folders**: on some systems they are one and the same, and the Python version keeps its notes and settings in them too.
