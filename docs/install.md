# Installing knoten

knoten is one program file. It needs no other program to run, no database server and no account.

- [On your computer](#on-your-computer)
- [On a server of your own](#on-a-server-of-your-own)
- [Where the program and the notes are](#where-the-program-and-the-notes-are)
- [Updating](#updating)
- [Removing it without losing notes](#removing-it-without-losing-notes)

## On your computer

### From PyPI

You need [uv](https://docs.astral.sh/uv/getting-started/installation/) or [pipx](https://pipx.pypa.io/stable/installation/). They only fetch the program: knoten itself needs no Python. One of these is enough:

```bash
uv tool install knoten
pipx install knoten
uvx knoten version      # Runs it without installing it
```

`knoten version` then shows 2.0.0 or later. If the command is not found, `uv tool update-shell` or `pipx ensurepath` puts its folder in your `PATH`, for new terminals.

- There are packages for Linux, for macOS 12 or later, and for Windows, each for x86_64 and arm64. On Windows, knoten needs Windows 10 version 1703, Windows Server 2019, or a later one. Each package is installed and tried on its system before it is published. For a new version, those for macOS can come some hours later than the others: until then, `pip` and `uv` stop on a Mac, and an installed knoten stays as it is.
- **The programs for macOS and Windows are not signed** by a known developer, so these systems can warn about them or refuse them.
- **On another system, `pip` and `uv` stop**, and say how to build knoten from its source. With `--only-binary :all:` or `--prefer-binary` of pip, or `--no-build` of uv, they install version 0.10.0 instead, which is another program than these pages describe.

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

These steps are for Linux and macOS. They were only tried on Linux.

### The first start

```bash
knoten init
knoten open
```

`knoten init` creates an encrypted database and its key, and prints where they are. **Copy the key file to another device now**, for example in a password manager: without it, the notes and their backups are lost.

`knoten open` shows the notes in a browser window. It needs a screen. It ends when you close the last window with your notes, or with Ctrl+C in the terminal.

[The guide](guide.md) goes on from here.

### Starting it from the menu on Linux

knoten adds nothing to the menu of your desktop. These commands add an entry "Knoten", with its icon, for your user only. Paste them in one go, after [the first start](#the-first-start):

```bash
mkdir -p ~/.local/share/applications ~/.local/share/icons
curl -fsSL -o ~/.local/share/icons/knoten.svg https://knoten.vcoeur.com/assets/favicon.svg
cat > ~/.local/share/applications/knoten.desktop <<END
[Desktop Entry]
Type=Application
Name=Knoten
Comment=Open your notes in a browser window
Exec="$(command -v knoten)" open
Icon=$HOME/.local/share/icons/knoten.svg
Terminal=false
StartupNotify=false
Categories=Office;
END
```

- **Closing the last window with your notes stops knoten**, after a last sync. That takes about 5 seconds as a rule, and up to about 40 seconds. Now and then it goes on, for example after a crash of the browser: [The server](server.md#on-your-computer) says when, and how to stop it.
- An entry that you made for version 1.1.0 also has "Stop Knoten". Use it a last time [before you update](#updating-on-your-computer): closing the window does not stop version 1.1.0. After the update you do not need it any more. To remove it, paste the commands again.
- If nothing opens, run `knoten open` in a terminal: it says why.
- This was tried on Ubuntu with GNOME.

## On a server of your own

A server is only needed to use the same notes on several devices, or to reach them from any browser. It needs a computer that is always on, a name such as `notes.example.org`, and a reverse proxy that does HTTPS, such as Caddy or nginx.

There are two ways: the program with systemd, or a container.

### With systemd

These steps are for Linux. First bring the program to the server. With `uv` or `pipx` on the server, install it there [from PyPI](#from-pypi), and copy it to a place for all users:

```bash
sudo install -m 755 ~/.local/bin/knoten /usr/local/bin/knoten
```

Without them, install or build it on a computer with the same system and the same sort of processor as the server. Copy the one file to your home folder on the server:

```bash
scp ~/.local/bin/knoten you@notes.example.org:
```

Then put it in its place, on the server:

```bash
sudo install -m 755 ~/knoten /usr/local/bin/knoten
```

Now make it a service:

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

The image is `ghcr.io/vcoeur/knoten`, for x86_64 and arm64, with the version as its tag: `ghcr.io/vcoeur/knoten:2.0.0`. The repo has an example for it, `compose.yaml`. You need Docker with Compose. Make a folder for the example, and fetch it:

```bash
mkdir knoten
cd knoten
curl --fail --remote-name https://raw.githubusercontent.com/vcoeur/knoten/main/compose.yaml
```

Write the address of your site into `compose.yaml`, after `--public-url`. Then:

```bash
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
- **To update**, run `docker compose exec knoten knoten check`, and [do not go on if it reports damage](#updating). Make a backup as below, write the new version into `compose.yaml`, after `image:`, and run `docker compose up --detach`. It fetches the new image. To go back, write the old version there again. If that one refuses the database, restore the backup.
- **The volumes stay when you update.** `docker compose down --volumes` deletes them, with all notes.
- **To build the image yourself**, get the source with `git clone --branch v2.0.0 https://github.com/vcoeur/knoten.git`, and run `docker build --build-arg VERSION=2.0.0 --tag ghcr.io/vcoeur/knoten:2.0.0 .` in it. All three numbers are the version that `compose.yaml` names. This needs neither Go nor Node.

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

**From version 1 to version 2, follow [From knoten 1 to knoten 2](update-to-2.md)**: it has the order, and one more step that converts your notes. The commands are those below.

**The same first number means that a server and its devices understand each other.** So 2.0 syncs with 2.1, but not with 1.1. With different first numbers, no note moves, and the device says which side must be updated. Its changes wait and are not lost.

If the first number changes, update the server and all devices on the same day: until then, a note that you hide on a device can stay readable for agents on the server. Then start `knoten serve` or `knoten open` again on each device. A program that uses [the HTTP API](api.md#the-version) must be changed too.

A new version can change the database, and an older program then refuses it with the error `newer_version`. So keep a backup **and** the old program. A backup never replaces a file: if you have one of this name from the last update, take another name or delete it first.

**Run `knoten check` before the update too.** An older version can open a database with a damaged page that the new one refuses. If it reports damage, do not update yet:

1. Run `knoten repair`, and then `knoten check` again. This can mend a database even if the first report says that only a backup helps.
2. If there is still damage, save what can be read: `knoten export FOLDER --include-hidden`. The files are not encrypted.
3. Then restore [a backup](guide.md#backups) from before the damage. What you wrote since is not in it, but a server that you sync with can still have it.

### Updating on your computer

1. Look which version you have, in case you want to go back:

    ```bash
    knoten version
    ```

    If you built knoten from source, get the new source in the folder `knoten`, and build it:

    ```bash
    git pull
    make web
    make go-build
    ```

2. Stop `knoten open` or `knoten serve` with Ctrl+C. From version 1.1.1 on, you can also close all windows of `knoten open`, and wait up to about 40 seconds. `knoten status --server` tells whether it has stopped: then no server answers.

    **If you started version 1.1.0 from the menu, stop it now, and close its windows.** Otherwise it goes on with the old program after the update, and closing a window does not stop it. Right-click the entry "Knoten" and choose "Stop Knoten", or run:

    ```bash
    pkill -INT -x -f "$(command -v knoten) open"
    ```

    Then look for damage, and make the backup, so that it has everything:

    ```bash
    knoten check
    knoten backup ~/knoten-before-update.db
    ```

3. Update the program, with the one of these that you installed it with:

    ```bash
    uv tool upgrade knoten
    pipx upgrade knoten
    ```

    From source, keep the old program, and put the new one in its place:

    ```bash
    cp ~/.local/bin/knoten ~/.local/bin/knoten-before-update
    install -m 755 bin/knoten ~/.local/bin/knoten
    ```

    Then look whether all is well:

    ```bash
    knoten check
    ```

4. If you use agents, bring their instructions up to date:

    ```bash
    knoten skill install --force
    ```

**To go back**, stop knoten and install the version that you had, here 1.1.1:

```bash
uv tool install --force knoten==1.1.1
pipx install --force knoten==1.1.1
```

uv then stays with this version. To update again later, use `uv tool install --force knoten`.

From source, put the old program in its place:

```bash
install -m 755 ~/.local/bin/knoten-before-update ~/.local/bin/knoten
```

Then `knoten status` shows whether it accepts the database. If it refuses it, restore the backup. What you wrote since the update is not in it:

```bash
knoten backup restore ~/knoten-before-update.db
```

### Updating on a server

With [systemd](#with-systemd), bring the new program into your home folder on the server, as for the installation. If you installed it there with `uv` or `pipx`, update it first, and then copy it with `cp ~/.local/bin/knoten ~/knoten`. Then, on the server:

```bash
sudo systemctl stop knoten
sudo -u knoten -H /usr/local/bin/knoten check
sudo -u knoten -H /usr/local/bin/knoten backup /var/lib/knoten/before-update.db
sudo cp /usr/local/bin/knoten /usr/local/bin/knoten-before-update
sudo install -m 755 ~/knoten /usr/local/bin/knoten
sudo systemctl start knoten
```

If a command before the fifth one fails or reports damage, stop there, and start the service again: the old program and the notes are as they were.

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

[A container](#as-a-container) is updated in another way.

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
    uv tool uninstall knoten    # Or: pipx uninstall knoten
    rm ~/.local/bin/knoten      # If you built it from source
    ```

    If you added knoten [to the menu](#starting-it-from-the-menu-on-linux), remove that too:

    ```bash
    rm ~/.local/share/applications/knoten.desktop ~/.local/share/icons/knoten.svg
    ```

    On a server, make the backup of step 1 as in [Updating on a server](#updating-on-a-server), and copy it and the key to another computer. Then remove the service and the program:

    ```bash
    sudo systemctl disable --now knoten
    sudo rm /etc/systemd/system/knoten.service
    sudo systemctl daemon-reload
    sudo rm /usr/local/bin/knoten
    ```

    **Do not use `userdel -r` for the user `knoten`: it deletes `/var/lib/knoten`, with all notes and the key.**

4. The database and the key are still there. Delete them only when you are sure, one by one. **Do not delete the two folders**: on some systems they are one and the same.
