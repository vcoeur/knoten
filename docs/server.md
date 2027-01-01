# The server of knoten

`knoten serve` offers your notes over HTTP: to you in a browser, and to agents with a token. The web pages have a start page with the notes that were added last and those that you consulted last, the list of all notes with the search, each note with its history and its graph, the inbox, the trash, [the schema](sorting.md#your-own-types-the-schema) with its history, the notes [to repair](sorting.md#to-repair), and the settings. [The HTTP API](api.md) describes every call.

It works on the same database as the commands, and you can use both at the same time. Only one server can use a database.

## On your computer

```bash
knoten serve
```

It prints a link that logs you in. The link works once and for 10 minutes. It opens the start page. If the page says that the web pages are missing, the program was built without them: run `make web` and then `make go-build`. A link that was used, or is too old, opens a page that says so. Start the server again to get another link. Only programs on this computer can reach the server. Ctrl+C ends it: requests that run get up to 10 seconds to finish.

A login lasts 7 days.

```bash
knoten open
```

This does all of it in one step: it starts the server, logs you in and shows your notes in a browser window. If a server already runs for the database, also one from `knoten serve`, it uses that one and ends at once. It prints no link.

- **The window.** If Chrome, Chromium, Edge or Brave is installed, the notes get a window of their own, without tabs and without an address bar. Otherwise your usual browser shows them in a tab.
- **Closing the last window or tab with your notes stops the server**, if `knoten open` started it. It waits about 5 seconds for another window, syncs a last time for at most 20 seconds, if the database is connected to a server, and ends. If that server cannot be reached, it ends all the same, and sends the rest at the next start. While knoten is closed, nothing syncs.
    - If you load a page again, or open your notes again meanwhile, the server goes on, or a new one starts.
    - A window that is only minimised keeps the server running, and so does a computer that sleeps.
    - Leaving your notes for another web site in the same tab counts as closing them.
    - **Only a window that says goodbye when it closes can stop the server.** The server can go on after the last window is gone: if the browser crashes or is ended from outside, if you log out before you close the window, and now and then because the browser does not send the goodbye. Then open your notes again, wait 5 minutes and close the window, or end the process of the server.
    - A window whose login has ended does not count, nor does a tab that the browser has put to sleep for more than 5 minutes. The server can stop while they are open. Text that is not saved stays in the browser. Use `knoten open` to go on.
- **Ctrl+C stops it too**, in the terminal where it was started. Without a terminal, you can end its process: `knoten open` shows its number when it finds the server running. Closing the terminal ends the server as well, and requests that run may not get the 10 seconds that Ctrl+C gives them. The window stays open.
- **Agents that use the address of `knoten open` lose it when you close the last window.** For them, use `knoten serve`, which never stops by itself. Agents that use the command `knoten` do not need a server.
- **It is only for this computer.** `--listen` takes only an address of this computer, such as `127.0.0.1:7980` for a second database. It refuses a server that was started with `--public-url https://…`: open that address in a browser and use the password. It needs a screen: over SSH, use `knoten serve`.
- **Do not use it on a computer that people you do not trust also use.** The login link is an argument of the browser, which other users can usually read on Linux and macOS, and use before your browser does. There, use `knoten serve`, and paste its link into a browser that already runs.
- **Each `knoten open` makes a new login link**, which works once and for 10 minutes, and gives it to the browser. A link or a pairing code that was not used yet stops working, as when the server starts. If no browser can be found, it makes no link and starts no server.
- **`knoten open` and `knoten serve` started at the same moment: either can become the server.** If `open` is first, `serve` fails with `in_use` until that `open` has stopped.
- A server writes its address to `<name>.address`, beside the database, and `knoten open` reads it there. The file stays when the server has ended, and holds nothing secret.

## Agents

```bash
knoten token create helper --access read --expires 2027-01-31
curl --header "Authorization: Bearer knoten_..." http://127.0.0.1:7979/api/v2/search?q=oak
```

This needs a `knoten serve` that runs. The server of `knoten open` stops when you close its last window.

- `read` allows reading, `append` also new notes, texts at the end of a note, and files, and `write` also changing and deleting. The history of a note names the agent.
- A token is shown once. If it is lost, or if someone else may have seen it, use `knoten token revoke helper` and make another one with another name. A request that is already at work with a revoked token still finishes, and an upload can take an hour. One that waits for others of its token, or whose text is still arriving, is refused. To end those too, stop the server.
- An agent gets 404 for a file that only you uploaded, until a note that it can read has the link to it.
- No token gives the rights of the owner: hidden notes, purging, tokens and sessions stay out of reach. Unlike with the command line, this is real protection, if the agent cannot read your files.
- Do not put a token in an address. The server refuses that.

## Your own devices

A device of yours, such as a laptop with its own knoten database, can be paired with the server. Then both have the same notes and files, and you can read and write on the device without a network. On the server, make a code:

```bash
knoten device add --public-url https://notes.example.org
```

On the device, which needs a database of its own (`knoten init`), give the code to `knoten connect`, which asks for it, and then sync:

```bash
knoten connect
knoten sync
```

[The commands](commands.md#sync) describe the details. `knoten disconnect` ends it, and every note stays on both sides.

**A `knoten serve` or `knoten open` that runs on the device syncs by itself:**

- It syncs at the start, a few seconds after a change of a note on the device, and at the latest a minute after the last sync, because only a sync tells what changed on the server. `knoten open` also syncs before it stops by itself.
- While many files are on their way, they take turns with the notes. So a change, also one that hides a note, waits for about a minute at most, or until a file that has begun is through. **One very large file on a slow line can still hold changes back**, for up to an hour.
- After an error, or if the server had no room for a note, it waits a minute, then longer each time, up to an hour, or as long as the server asks. If the server cannot be reached, it waits 5 minutes at most.
- "Sync now" in the web pages of the device makes it sync at once, or once more after a sync that runs. It ends the pause only if the server could not be reached. Every other pause stays: the server may have asked for it, or needs the time.
- `knoten sync` tries at once, but does not shorten the pause of a `knoten serve` that runs. A new start does.
- A file that cannot be sent or fetched does not slow the notes. Only that file is tried again later: after a minute, then after longer each time, up to an hour. The same holds for a file that the server takes and still lacks at the next sync, or says that it has and does not give. A file that one side refuses for good is tried again after a day.
- It stops trying if the server does not know the device any more, if another server or another version answers, or if the two databases are copies. After you have connected the database again, it goes on without a new start. After an update of the server, start it again. The server and the device need [versions with the same first number](install.md#updating).
- A sync is stopped after 12 hours, and the next one goes on from there.
- Its log says when sync works, fails or stops, once for each change. It never has a title, an id, the address of the server or the name of the device. If notes or files need you, or wait for a later try, it only says how many: `knoten sync` lists them. While a sync has no time for all files, it does not count them: it says at most that some wait, or keeps to what it said before. If a sync makes conflict notes, the log says how many.
- The settings in the web pages of the device show the same, and which notes and files wait. Only you see that, never an agent.
- Your pages and agents on the device go on working whatever happens to the sync.

**Not supported yet: a device that is itself a server for other devices.** Pair every device with the same server.

About the codes and the devices:

- This prints a pairing code, which holds the address of the server. It works once and for 10 minutes, and a new code ends the one before. Starting the server, changing or removing the password, or ending every login ends it too, so start the server first. The device gets a lasting token of its own for it, so that no lasting secret passes through the clipboard.
- **Do not send a code to anyone.** Whoever uses it first is a device of yours, which can read and change every note, also hidden ones. If a code does not work although it is new, look at `knoten device list`.
- If the name of your site has other letters than a to z, give it in its form that starts with `xn--`, also to `knoten serve`. Other letters can look like these, so a code with them is refused. A name with the sign `_` cannot be in a code at all.
- `knoten device remove laptop` stops the access of a device at once: its next request is refused, and so is one whose text is still arriving. One that is already at work finishes. The id that `knoten device list` shows works too, and is safer if two names look alike. **The notes that are on it stay there.** Do this first if a device is lost.
- **If the disk of the server has less than 1 GB free, it takes no notes from devices**, so that you can still save. A change that hides a note still passes while 100 MB are free, because agents can read the note until then. It has to wait too if the text is larger than about 1 MB, or if versions that are not hidden must be sent with it: then hide the note on the server itself.
- **A file from a device needs more: 1.25 GB must stay free besides the file.** So files never take the room that notes need. A file larger than `--max-upload` stays on the device, and its note comes without it. Until a file has come, the server says that its content is missing. That is no damage.
- A device token only opens the calls for sync. It cannot make tokens, codes or logins, and cannot remove other devices.
- **This is not end-to-end encryption: the server can read the notes.** Each device has its own encryption key, which protects its file, and HTTPS protects the way between them.

## On the internet

The server has no HTTPS of its own. Put a reverse proxy in front of it, on the same computer.

1. Set a password: `knoten password set`. It needs at least 12 characters. Use a long one from a password manager.
2. Start the server with the address that browsers use:

    ```bash
    knoten serve --public-url https://notes.example.org --trusted-proxy 127.0.0.1
    ```

3. Let the proxy pass requests on. For Caddy:

    ```
    {
        log {
            format filter {
                wrap json
                fields {
                    request>uri delete
                }
            }
        }
    }

    notes.example.org {
        header Strict-Transport-Security "max-age=31536000"
        reverse_proxy 127.0.0.1:7979
    }
    ```

The proxy must keep the header `Host`, and add the address of the visitor to `X-Forwarded-For`. Caddy does both by itself. With nginx, put this in the `server` block with your certificate:

```nginx
# Both logs would have searches and titles. These two lines stay outside of `location`,
# because nginx answers from another place if it has a page of its own for errors.
access_log off;
error_log /dev/null crit;

location / {
    proxy_pass http://127.0.0.1:7979;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    client_max_body_size 101m;

    # Files pass through without a copy on the disk.
    proxy_http_version 1.1;
    proxy_request_buffering off;
    proxy_buffering off;

    # `GET /api/v2/check` can take minutes.
    proxy_read_timeout 1h;
    add_header Strict-Transport-Security "max-age=31536000" always;
}
```

- **`--public-url` is needed as soon as other computers can reach the server.** It must be `https://`. No login link is printed then, only the password works. Without it, a server that listens on more than this computer does not start. One that listens on `127.0.0.1` starts, because it does not know of the proxy. It then prints a login link, and answers each request from the proxy with "this server has another name". If the proxy does not keep `Host`, such as nginx without the line above, logins even work, but their cookies are not limited to HTTPS. The log warns about both.
- **`--trusted-proxy` is the address from which the proxy connects**, or a range of addresses. If it is missing or wrong, the server sees all visitors as one, with one count of wrong passwords. **A stranger who keeps guessing can then keep you from logging in**, also with the right password. The log warns once if a request with `X-Forwarded-For` comes from an address that the option does not cover. Never name a range from which visitors come directly: they could invent their address. If another service stands in front of your proxy, such as a CDN, set the proxy up so that it passes on the address of the real visitor. Otherwise all visitors look like one here too, and no warning comes.
- **A proxy in a container** does not connect from `127.0.0.1`. Run knoten in the same container network, with `--listen 0.0.0.0:7979`, and name that network: `docker network inspect NAME` shows it as `Subnet`, for example `--trusted-proxy 172.18.0.0/16`. `0.0.0.0` also takes connections over IPv6, which such a range does not cover. So use a network without IPv6, as Docker makes it unless you ask for IPv6. [Installing knoten](install.md#as-a-container) has an example with Compose. Do not publish the port of knoten itself. Visitors could then go around the proxy, and Docker can make them look like a part of that network.
- **The logs of the proxy can have the addresses of requests, and these hold searches and titles.** Turn the access log off for this site. Caddy writes none unless you ask for it. The error log has them too: while knoten is down, both proxies write the whole address of each request there. The examples above avoid that. The one for Caddy leaves the address out of its main log, also for other sites. A site with a `log` block of its own needs the same `format` there. The one for nginx writes no errors for this site at all, so take that line out while you look for a fault. If you keep such a log, keep it as safe as the notes.
- **nginx usually writes large uploads and downloads to its disk for a while, without encryption.** With the lines above, it does not. Caddy does not write them to its disk.
- Run the server as a user of its own, who alone can read the database and the key. [Installing knoten](install.md#on-a-server-of-your-own) shows how, with systemd.

## Password and logins

The web pages ask for the password. A program can log in with a call, for example with `curl`:

```bash
umask 077
curl --cookie-jar knoten-login --json @- https://notes.example.org/api/v2/login
curl --cookie knoten-login https://notes.example.org/api/v2/notes
curl --cookie knoten-login --header "Origin: https://notes.example.org" --json '{"title": "Oak"}' https://notes.example.org/api/v2/notes
```

`umask 077` keeps the file with the login private. The first call waits for `{"password": "..."}`, a new line and Ctrl+D, so that the password does not stay in the history of the shell. The terminal shows it while you type. A change also needs `Origin`, as in the last line. Whoever has the file `knoten-login` is logged in as you for 7 days: delete it, after `DELETE /api/v2/sessions` if someone may have seen it.

| Command or call | What it does |
|---|---|
| `knoten password set` | Sets or changes the password, and ends every login. A login link or a pairing code that was not used yet stops working too |
| `knoten password remove` | Removes it, and ends every login, login link and pairing code. Tokens and devices go on working |
| `DELETE /api/v2/sessions` | Ends every login, login link and pairing code. Tokens and devices go on working |

The settings of the web pages can end one login or all of them, make and revoke tokens, and list, add and remove devices. A pairing code from there holds the `--public-url` of the server, or its address on this computer if it has none.

If you forget the password, set another one on the computer of the server.

**If someone else was logged in as you**, set another password, and also look at `knoten token list` and `knoten device list`. A login can make tokens and pair devices, and these go on working. Revoke or remove the ones that you do not know.

After 10 wrong passwords from one address, that address can try once a minute. All addresses together can try 50 times, and then once in 10 seconds. An address from which you have logged in since the server started does not share the second limit. So others cannot keep you out there, unless they share that address with you, or `--trusted-proxy` is missing or wrong.

During an attack from many addresses, a login from a new place can fail with `too_many_attempts`. One computer is enough for such an attack: with IPv6, a `/64` network counts as one address, and an ordinary connection often has many of them. If that happens, wait and try again, or stop the server and start it without `--public-url`: then its link logs you in on that computer, or through an SSH tunnel that uses the same port at both ends.

## Diagrams and drawings

A diagram or a drawing in a note can come from a web page or from an agent. It can be made to run a script, to load something from another site, or to take minutes. So the web pages do not draw it themselves. They give its text to a frame, `/static/frame.html`, and get an image back.

- The browser gives this frame no origin, so it reaches neither the page nor your login. Its policy allows it to load only the program files of this server, to connect to nothing and to send no form.
- A picture has 3 seconds. Then the frame is removed, the note shows the text and the reason, and the next picture gets a new frame. "Try again" gives it 20 seconds, and you can stop it. After three pictures that failed like that, the others of that note wait until you ask for them.
- Each note has a frame of its own, so a frame never gets the pictures of two notes.
- A drawing opens only after the frame has drawn it. While it is open, it is part of the page. If the frame needed more than 3 seconds for it, the page asks before it opens: it can then stop for about three times as long as the frame needed. In a test, that was 28 seconds.

**What this does not stop.** If someone found a way to run a script in the frame, through a fault in Mermaid or Excalidraw, that script could read and change the pictures of the same note, and send what is in them to another computer. A policy does not stop WebRTC, nor a link that asks the browser to load a page in advance. The script would not reach the rest of the note, other notes or your login. If it took the focus to read what you type, the page would remove the frame.

A frame without an origin can only load files that every site may load. So the server sends `Access-Control-Allow-Origin: *` with the files under `/assets/`. Other sites can read them, but not use them as scripts or images in their pages. These files are the same in every knoten of this version, and hold nothing of you. No other address has this header. Another site can find out with it that a knoten runs at an address that it knows.

**A proxy must not add two headers, or no diagram and no drawing is drawn:**

- `Content-Security-Policy` with `frame-ancestors 'none'`;
- `Access-Control-Allow-Origin`, also not with the same value: browsers refuse a file that has it twice.

It must not replace `Content-Security-Policy` or `X-Frame-Options` either.

## Backups

`knoten backup PATH` also works while the server runs. A backup has the hash of the password and of the tokens, also those of devices, never the password or a token.

**A restored backup brings back its old state of access**: the old password, logins that had not ended by then, tokens that you have revoked since, and **devices that you have removed since**. A device that was paired after the backup is unknown then, and must be paired again. After restoring one, use `knoten password set`, which also ends every login, and look at `knoten token list` and `knoten device list`. Stop the server before you restore.

## What is logged

One line for each request, on standard error: the time, the method, the pattern of the address such as `/api/v2/notes/{id}`, the status, how long it took and the kind of error. If a device asks for a damaged note, the line has the status 200 and `error=damaged`, because the other notes in the answer are good: `knoten check` finds out more. Never a title, a search, an id, a token, a pairing code, the name of a device, a cookie or the address of a visitor. If a request fails inside knoten, the log has the place in the program.

If the database itself [syncs with a server](#your-own-devices), a line tells each time that this starts to work, fails, stops or ends, or makes conflict notes. It can name the folder of the database, if the file with the connection cannot be used.

The login link is on standard output. If a service manager keeps that, it keeps the link too, which is useless after 10 minutes. `knoten open` prints no link and logs none: it gives the link to the browser.

## Limits

| What | Limit |
|---|---|
| A JSON request | 11 MB. A note of nearly 10 MB with many quotes or line breaks can be over it, because JSON writes those with two characters |
| A request that sends notes from a device | 68 MB, so that every note fits. nginx needs `client_max_body_size` for it, as above |
| An uploaded file | 100 MB, or `--max-upload` |
| Headers | about 32 KB, within 10 seconds |
| A pause in an upload | 30 seconds, and one hour for all of it |
| A pause while a device sends or receives notes | 30 seconds to send, a minute to receive, and 10 minutes for all of it |
| Notes over 1 MB | Read and saved one at a time for all agents, and one at a time for you. With the largest notes on both sides, the server used about 400 MB of memory |
| Lists, the search, links, the graph and the lookup of a title | One at a time for all agents, each for at most 5 seconds. Four at a time for you, each for at most a minute |
| Requests of one token | Four at a time, and four uploads or downloads. The others wait. There is no such limit for you |
| Requests of one device | One at a time. All devices together have two that move notes, and only one of these works at a time, in turn with the notes over 1 MB of agents. The largest note used about 240 MB of memory, and the worst request that a broken or stolen device can send about 630 MB |
| Waiting for a turn | 30 seconds. An upload or a download can wait up to 5 minutes for others of its token |

## What is not protected

- **Someone who controls the computer of the server.** The running server has the key of the database, so encryption only protects a copy of the file.
- **Your browser.** Someone who can use it while you are logged in is you.
- **Text that is not saved yet.** The browser keeps it on the disk of your computer, so that a crash or a login that has ended loses nothing. **It is not encrypted there**, also if the database is. It is removed once the note is saved. If a text could not be saved, it stays until you bring it back or throw it away, also after the login has ended. On a computer that is not yours, log out in the settings: that saves what it can, says how many texts are left, and then removes them from the browser.
- **The memory of your browser, for a moment.** A picture made for it can take several hundred MB until its 3 seconds are over. If you choose "Try again", it has 20 seconds, and took up to 2.6 GB in a test. The memory is free again afterwards. Only Chrome on a computer was tested: a browser that runs the frame in the same process as the page, perhaps also Chrome on a phone, can also stop for these seconds or longer.
- **Floods of requests.** The server limits what one request can use, not how many come. That is for the proxy or the provider.
- **The login link of `knoten open`, while the browser starts.** The link is an argument of the browser, and other programs on the computer can read the arguments of a program, on Linux and macOS also those of other users. A program that uses the link before your browser does is logged in as you for 7 days. Your window then says that the link does not work: if you see that for no reason, end every login in the settings, or with `knoten password set`. Once your browser has used the link, it is useless, also where it stays visible: in the list of processes, and in the history of the browser.
- **Other servers on `127.0.0.1`.** Browsers send cookies to every port of a computer. Another program that listens there, and that you open in the browser, receives the cookie of a local knoten. Do not log in on a computer whose users you do not trust.
- **What an agent does with what it reads.** Hide what it must not see, and give it an end date.
- **Traces of hidden notes**, as [How knoten works](internals.md#what-agents-can-see) describes.
