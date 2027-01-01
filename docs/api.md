# The HTTP API of `knoten serve`

`knoten serve` answers the calls below. [server.md](server.md) tells how to start it and how to put it on the internet. The JSON is the same as that of the command line with `--json`: see [commands.md](commands.md).

## The version

The calls are at `/api/v2`. Those at `/api/v1` are gone: every call of knoten 1 there gets the error `old_address`, whoever asks. Only [`GET /api/v1/sync`](#get-apiv1sync) stays, for every version. A device asks there first, so that it can tell when it does not fit the server.

## Asking

- **An agent** sends its token with each request: `Authorization: Bearer knoten_…`. `knoten token create NAME --access read` makes one. A token in an address is refused.
- **The owner** has a session cookie from the login. A change with the cookie also needs the header `Origin` or `Sec-Fetch-Site`, which browsers send by themselves.
- **A device of the owner** sends its own token in the same way: `Authorization: Bearer knoten_device_…`. It gets the token once, for a pairing code: see [Devices](#devices).
- If a request has a token and a cookie, only the token counts.
- `Host` must be the name of the server. Changes that come from other web sites are refused. Reading is not, but browsers send no cookie with such a request, or do not show the answer to the other site.
- A body is JSON with `Content-Type: application/json`, except for an uploaded file and a [file from a device](#post-apiv2syncfiles). An unknown field and an unknown parameter are errors, and so is a parameter that is given twice, except `property`.
- **The shape of a JSON body is limited**, and a body that breaks one of these rules gets `over_limit` before it is read. Every note that keeps [the limits of a note](internals.md#what-a-note-is) fits them, however its text is escaped:
    - It has at most 750,000 values and names, and 400,000 in the calls for sync. Lists and objects count too.
    - Each name, text and number has at most 6000 bytes, as it is written in the JSON. Only these fields can be longer: `body`, `properties`, `set_properties`, `unset_properties`, the `text` for the inbox, and `body` and `properties` of a revision. Write their names exactly like this: with an escape or a capital letter in the name, the limit stays 6000 bytes.
    - At most 10 lists and objects are in each other, except inside properties.

Each call says what it needs: **nobody** (no login), **read**, **append**, **write** or **owner**. Each one includes those before it. **device** stands apart: only the token of a device opens these calls, not even the owner's login, and it opens nothing else. These calls include hidden notes. No token is ever the owner. A hidden note does not exist for an agent, and the answers never tell that there is one.

## Answers

- A change answers with the note without its body, and `changed`. It is false if the note was already like that.
- A list is `{"data": [...], "total": n}`, with `total` on all pages. Notes in lists have no body.
- Dates are in UTC. An id stays for good. `revision` changes with each change of the note.
- **Requests of agents take turns**, so that they cannot keep the owner waiting. This is for every call that reads more than one note or revision, such as lists, the search, links and the graph, and for the lookup of a title. One of them runs at a time for all agents together, and up to four for the owner. Each token waits with one request at a time, so many requests of one agent do not keep another one waiting. After 30 seconds without a turn, a request gets `in_use`.
- **The work of these calls is given up with `too_slow`**, after 5 seconds for an agent and a minute for the owner. There is never a part of the answer.
- **Each token has at most four requests at work**, and four uploads or downloads apart from these. You can send more at once: the others wait, and get `in_use` after 30 seconds. An upload or a download waits longer, up to 5 minutes. A token that is revoked meanwhile gets `unauthorized`.
- **Each device has one request at work**, and all devices together have two that read or send revisions. The others wait, and get `in_use` after 30 seconds. Apart from these, each device can send or get one file at a time, and another one waits up to 5 minutes. So a large file on a slow line keeps no note waiting.
- **A login, a token or a device that ends while the body of a request arrives, or while the request waits for its turn, gets `unauthorized`**, except for a file that an agent or the owner uploads. A request that is already at work finishes.
- Notes over 1 MB, and bodies with more than about 10,000 values, are read and saved one at a time for all agents, and one at a time for the owner. Changes of agents wait for each other in the same way.

An error has a status other than 2xx, and says more in `error`, `message` and sometimes other fields:

```json
{"current_revision": "06F3X2J9Q8W7V6T5S4R3P2N1M0", "error": "conflict", "id": "0f8fad5b-d9cb-469f-a165-70867728950e", "message": "the note has changed since the revision that this edit started from"}
```

| Status | `error` | Meaning |
|---|---|---|
| 400 | `usage` | The request is wrong: an address, a parameter, a header or a missing field |
| 400 | `bad_revision` | A revision from a device breaks a rule or does not fit its hash. Sending it again does not help |
| 400 | `invalid` | A title, a text, properties, a file name, an id, a token or the name of a device cannot be used, or a note does not fit [the schema](#the-schema), or a schema is wrong: `problems` then has up to 100 of them, each with its `property`, a `reason` as a code, the `value`, and a `message` |
| 401 | `unauthorized` | A login or a token is needed, or the one given is not accepted |
| 403 | `forbidden` | The token does not allow that, or the request comes from another web site |
| 404 | `not_found` | There is no such note, revision, attachment, session, token, device or call |
| 404 | `content_missing` | A note that you can read names this attachment, but its content is not on the server. A device may still send it. Nothing is damaged |
| 409 | `conflict` | The note, or the schema, has changed since `from` |
| 409 | `title_taken` | Another note has this title: `taken_by` is its id |
| 409 | `in_trash` | The note must be restored first |
| 409 | `not_in_trash` | Only a note in the trash can be restored or purged |
| 409 | `exists` | A token has or had this name, or another device has it |
| 409 | `unknown_position` | The server does not know this place in its changes, because it was restored from a backup. The device must compare everything |
| 409 | `missing_parent` | The server lacks an earlier revision of the note. The device must compare everything |
| 409 | `outdated` | The note has changed on the server. The device must get the new version and merge |
| 409 | `changed_meanwhile` | The note was changed on the server all the time. Try again in the next round |
| 409 | `waiting_full` | Too many revisions of other notes wait on the server for the rest of their notes. Finish those, or try again later |
| 410 | `old_address` | The address begins with `/api/v1/`, as in knoten 1. The calls are at `/api/v2` now |
| 413 | `over_limit` | A note, a name, a request or a file is too large |
| 429 | `too_many_attempts` | Too many wrong passwords, tokens or codes. Wait for the seconds in `Retry-After` |
| 500 | `damaged` | The database or an attachment is damaged. The owner can run `knoten check` |
| 500 | `system` | Anything else |
| 503 | `in_use` | Another program or request holds what this one needs. Try again in a moment |
| 503 | `too_slow` | Finding the answer takes too long, for example because many notes share their aliases. Ask for less, such as a smaller `depth`. The same request will probably fail again |
| 503 | `stopped` | The request took too long, or the server stops. A change may have been saved: look before you repeat it |
| 503 | `newer_version` | A newer knoten has changed the database. Update the server |
| 507 | `disk_full` | The disk of the server has less than 1 GB free, so it takes no notes from devices, except to [hide them](#post-apiv2syncpush). Files need [more](#post-apiv2syncfiles). Reading goes on |

A request with too large headers gets 431 without JSON.

## Calls

In the examples, `$NOTE` stands for the id of a note, `$REVISION` for its revision, `$EARLIER` for an earlier one, `$TRASHED` for the id of a note in the trash, `$HASH` for the hash of an attachment, `$SESSION` for the id of a session, `$SCHEMA` for the revision of the schema, `$LAPTOP` for the id of a device, `$DEVICE_TOKEN` for its token, `$PAIRING` for the secret of a pairing code, `$PROOF` for the newest position, `$CREATED` for a date in milliseconds and `$SUM` for the hash of the revision in the example. Headers for the login are left out.

## Without a login

### The web pages

These addresses are for browsers. A page holds no notes: its script asks for them with the calls below. If the program was built without the pages, the answer says so. What follows `?` in the address of a page is only for its script.

`GET` for any other address gives the same page with the status `404`, and the page says that there is nothing. Below `/api/`, `/assets/`, `/static/` and `/healthz`, and for every other method, an unknown address gives the error `not_found`, or `old_address` below `/api/v1/`.

| Address | What it is |
|---|---|
| `GET /` | The start page: the search, the notes that were added last and those that you consulted last |
| `GET /notes` | The list of all notes and the search |
| `GET /notes/{id}` | A note |
| `GET /notes/{id}/history` | The history of a note |
| `GET /notes/{id}/graph` | The notes around a note |
| `GET /inbox` | The inbox |
| `GET /trash` | The trash |
| `GET /conflicts` | The conflicts of sync that are not settled |
| `GET /conflicts/{id}` | The two versions of a conflict, by the id of its conflict note |
| `GET /settings` | The settings |
| `GET /schema` | The types and properties of notes |
| `GET /schema/history` | The versions of the schema |
| `GET /problems` | The notes that do not fit the schema |
| `GET /assets/{name}` | A file of the pages with a hash in its name. Browsers keep it for good |
| `GET /static/{name}` | Another file of the pages |

### `GET /healthz`

Needs: **nobody**

For a program that watches the server. It does not look at the database.

```http
GET /healthz
```

```json
{"ok": true}
```

### `GET /login`

Needs: **nobody**

The link that `knoten serve` prints. `code` works once and for 10 minutes. Answers `303` to `/` with the session cookie, or `401` with a page that says what is wrong. Without `code`, it is the web page for the login.

```http
GET /login?code=$CODE
```

### `POST /api/v2/login`

Needs: **nobody**

Logs the owner in with the password, and sets the session cookie. If no password is set, the answer is the same as for a wrong one, and takes as long.

```http
POST /api/v2/login
Content-Type: application/json

{"password": "$PASSWORD"}
```

```json
{
  "id": "3AGAJIP2U2G5KLHMKDO5N5ZQYU",
  "login": "password",
  "created": "2026-12-26T05:40:37.995Z",
  "expires": "2027-01-02T05:40:37.995Z",
  "current": true
}
```

### `POST /api/v2/pair`

Needs: **nobody**

Makes a device for a pairing code. `secret` is the start of the code, not all of it: see [Devices](#devices). `name` has 1 to 60 bytes on one line, without control characters or invisible ones, and in the Unicode form NFC. `token` is only shown in this answer. `server_id` tells this database from every other one, also after a backup was restored: a device should stop if it ever changes.

A code works once. If it is wrong, was used or is too old, the answer is the same `unauthorized`. After `invalid`, or `exists` for a name that another device has, the code still works.

```http
POST /api/v2/pair
Content-Type: application/json

{"secret": "$PAIRING", "name": "tablet"}
```

```json
{
  "id": "R5V2ZK3YQJ7M4XWC6TNA2HDPLE",
  "name": "tablet",
  "token": "knoten_device_EXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXA",
  "server_id": "5f0c7a3e9b1d48264c8e0f7a2b6d9513"
}
```

## Who and how much

### `GET /api/v2/me`

Needs: **read**

Who is asking. `agent` is null for the owner. `expires` is the end of the session or the token, or null.

```http
GET /api/v2/me
```

```json
{"agent": null, "access": "owner", "expires": "2027-01-02T05:40:38.777Z"}
```

### `GET /api/v2/limits`

Needs: **read**

The limits of notes and requests, in bytes or in numbers.

```http
GET /api/v2/limits
```

```json
{
  "body_bytes": 10485760,
  "body_different_words": 100000,
  "body_lines": 500000,
  "body_words": 1000000,
  "json_bytes": 11534336,
  "links_tags_aliases_attachments": 20000,
  "name_bytes": 1000,
  "page_results": 200,
  "title_aliases_properties_bytes": 1048576,
  "upload_bytes": 104857600
}
```

## Notes

### `GET /api/v2/notes`

Needs: **read**

The notes. `order` is `updated`, the latest change first, or `created`, the note that was made last first. It is `updated` if left out. `limit` (50, at most 200) and `offset` choose the page. With `title` alone, it finds the one note with this title or alias. If there is none, the error has `close_titles`, and `in_trash` if there is one in the trash.

`kind`, `type`, `tag` and `property` choose some of them. `property` is a name and a value, such as `property=authors=Kim Scott`, and can be there up to 20 times: a note must have all of them. Only its first `=` ends the name. Case does not count. A link is found by the title or an alias of the note that it leads to, and a date also by its year or month. A value over 1000 bytes finds nothing.

```http
GET /api/v2/notes?kind=entity&type=topic&property=type=Topic&tag=wood&limit=1
```

```json
{
  "data": [
    {
      "id": "01a2b0dd-88cd-720a-887e-0e38af9330d6",
      "title": "Tree",
      "kind": "entity",
      "hidden": false,
      "created": "2026-12-26T05:40:38.221Z",
      "updated": "2026-12-26T05:40:38.227Z",
      "deleted": null
    }
  ],
  "total": 1
}
```

### `POST /api/v2/notes`

Needs: **append**

Makes a note. Only `title` is needed. The others are `kind`, `body`, `aliases`, `properties` and, for the owner, `hidden`. The answer leaves the body out.

A note without a `kind` goes to the inbox, which has no rules. A note of another kind must follow [the schema](#the-schema), or the error is `invalid` with `problems`.

```http
POST /api/v2/notes
Content-Type: application/json

{"title": "Bark", "body": "Part of a [[Tree]].", "properties": {"height": 2}}
```

```json
{
  "id": "01a2b0dd-85f2-7f7b-8ff1-72268425f15e",
  "title": "Bark",
  "kind": "inbox",
  "hidden": false,
  "created": "2026-12-26T05:40:37.490Z",
  "updated": "2026-12-26T05:40:37.490Z",
  "deleted": null,
  "revision": "3T46WJCNDR7QI42EXGYVDY4SWK",
  "changed": true
}
```

### `GET /api/v2/resolve`

Needs: **read**

Where a link with this `title` leads: to the note with this title or alias. `note` is null if that is nowhere, also for a title that no note can have. This is quicker than the list with `title`, and looks for no similar titles. It takes a turn as a search does, so it can wait and then answer `in_use`.

```http
GET /api/v2/resolve?title=trees
```

```json
{
  "note": {
    "id": "01a2b0dd-88cd-720a-887e-0e38af9330d6",
    "title": "Tree",
    "kind": "entity",
    "hidden": false,
    "created": "2026-12-26T05:40:38.221Z",
    "updated": "2026-12-26T05:40:38.227Z",
    "deleted": null
  }
}
```

### `GET /api/v2/notes/{id}`

Needs: **read**

A note in full, also from the trash.

```http
GET /api/v2/notes/$NOTE
```

```json
{
  "id": "01a2b0dd-8b52-7b98-9fa2-5ddfee8c82b4",
  "title": "Tree",
  "kind": "entity",
  "hidden": false,
  "created": "2026-12-26T05:40:38.866Z",
  "updated": "2026-12-26T05:40:38.873Z",
  "deleted": null,
  "revision": "UMXX6QCMDWG6VIN47LY3DPPCFV",
  "body": "See [[Leaf|leaves]] and [[Root]]. #wood",
  "aliases": [
    "Trees"
  ],
  "properties": {
    "type": "topic"
  }
}
```

### `PATCH /api/v2/notes/{id}`

Needs: **write**

Changes a note. `from` is needed: the revision that you read. If the note has changed since, nothing is saved, and the error `conflict` has the `current_revision`. The other fields are `title`, `kind`, `body`, `aliases`, `properties`, `set_properties`, `unset_properties` and, for the owner, `hidden`. What you leave out stays as it is.

If nothing differs, the note keeps its revision, and `changed` is false.

**`new_revision` is for a program that must know whether a change without an answer was saved.** Only the owner can send it. It holds the id that the new revision gets: 26 characters from `A` to `Z` and `2` to `7`, made with a safe random generator.

- The change then always makes a revision, even if nothing differs. `changed` is true, and the history shows a version without differences.
- If the answer is lost, read the note, then ask for the revision with this id. If it is there, the change was saved. If it is not there, and the note has another revision than `from`, the change can never be saved any more.
- After any new revision, an earlier request that is still on its way no longer fits its `from`, and gets `conflict`. The same request sent twice is answered with the note, or with `conflict` if the note is not like that any more.
- An id that a revision of any note has, one in another form, or one that starts with `HIDDENBY` is `invalid`.

```http
PATCH /api/v2/notes/$NOTE
Content-Type: application/json

{"from": "$REVISION", "title": "Oak", "set_properties": {"height": 20}}
```

```json
{
  "id": "01a2b0dd-8be5-7ca7-a95e-e31c779c61c6",
  "title": "Oak",
  "kind": "entity",
  "hidden": false,
  "created": "2026-12-26T05:40:39.013Z",
  "updated": "2026-12-26T05:40:39.077Z",
  "deleted": null,
  "revision": "IQCXKAHF5MHEB4T7WSKVQULJR7",
  "changed": true
}
```

### `POST /api/v2/notes/{id}/append`

Needs: **append**

Adds a text at the end of a note. This needs no revision, because it cannot lose anything.

```http
POST /api/v2/notes/$NOTE/append
Content-Type: application/json

{"body": "It grows slowly."}
```

```json
{
  "id": "01a2b0dd-752b-7170-99a0-a660e6d807a5",
  "title": "Tree",
  "kind": "entity",
  "hidden": false,
  "created": "2026-12-26T05:40:33.195Z",
  "updated": "2026-12-26T05:40:33.274Z",
  "deleted": null,
  "revision": "VSGVCOXN3ZO7BCUAXCX6T4HTH2",
  "changed": true
}
```

### `DELETE /api/v2/notes/{id}`

Needs: **write**

Moves a note to the trash. With `from`, only if it is still at this revision.

```http
DELETE /api/v2/notes/$NOTE?from=$REVISION
```

```json
{
  "id": "01a2b0dd-8c7d-7360-b18c-2c56bf87bb9d",
  "title": "Tree",
  "kind": "entity",
  "hidden": false,
  "created": "2026-12-26T05:40:39.165Z",
  "updated": "2026-12-26T05:40:39.224Z",
  "deleted": "2026-12-26T05:40:39.224Z",
  "revision": "XA4QYDLPRB7LC3PUW5WDQDR5DC",
  "changed": true
}
```

### `POST /api/v2/notes/{id}/restore`

Needs: **write**

Takes a note out of the trash. `title` gives it another title, if its own is taken now. `from` is as for deleting. Both can be left out, and the body too.

```http
POST /api/v2/notes/$TRASHED/restore
Content-Type: application/json

{"title": "Old tree"}
```

```json
{
  "id": "01a2b0dd-8d24-7b19-9dff-444cea55c948",
  "title": "Old tree",
  "kind": "entity",
  "hidden": false,
  "created": "2026-12-26T05:40:39.332Z",
  "updated": "2026-12-26T05:40:39.366Z",
  "deleted": null,
  "revision": "FIE2AEOZDGCUJYDCXD6EXQ2RYQ",
  "changed": true
}
```

### `POST /api/v2/notes/{id}/revert`

Needs: **write**

Gives a note the content of one of its earlier revisions, as a new revision. `from` is as for deleting.

```http
POST /api/v2/notes/$NOTE/revert
Content-Type: application/json

{"revision": "$EARLIER"}
```

```json
{
  "id": "01a2b0dd-809a-799e-9bca-f38cf84482a8",
  "title": "Tree",
  "kind": "entity",
  "hidden": false,
  "created": "2026-12-26T05:40:36.122Z",
  "updated": "2026-12-26T05:40:36.179Z",
  "deleted": null,
  "revision": "T7PNT2US7CMUQA3N4UFKRB4D7V",
  "changed": true
}
```

### `POST /api/v2/notes/{id}/hide`

Needs: **owner**

Hides a note from every agent. `from` is as for deleting.

```http
POST /api/v2/notes/$NOTE/hide
```

```json
{
  "id": "01a2b0dd-8648-7313-83d3-3652ad771f5a",
  "title": "Tree",
  "kind": "entity",
  "hidden": true,
  "created": "2026-12-26T05:40:37.576Z",
  "updated": "2026-12-26T05:40:37.634Z",
  "deleted": null,
  "revision": "SOWTCF3NDJ6GDRGBEOXXTJ5JLV",
  "changed": true
}
```

### `POST /api/v2/notes/{id}/unhide`

Needs: **owner**

Lets agents see a note again.

```http
POST /api/v2/notes/$NOTE/unhide
```

```json
{
  "id": "01a2b0dd-7d48-71ab-abc7-ffacbf45f007",
  "title": "Tree",
  "kind": "entity",
  "hidden": false,
  "created": "2026-12-26T05:40:35.272Z",
  "updated": "2026-12-26T05:40:35.285Z",
  "deleted": null,
  "revision": "OLA3KHDV2QYAHG2BF5KTPVKRW2",
  "changed": false
}
```

### `POST /api/v2/notes/{id}/purge`

Needs: **owner**

Removes a note in the trash for good from this database, with its history. [Another device can still have it](internals.md#sync). `from` is as for deleting.

```http
POST /api/v2/notes/$TRASHED/purge
```

```json
{"purged_id": "01a2b0dd-7938-7da5-874d-9a2680c8b7c0"}
```

### `POST /api/v2/notes/{id}/consulted`

Needs: **owner**

Puts a note at the start of [the list of consulted notes](#get-apiv2consulted). The web pages do this when you open a note. The note does not change, and there is nothing to sync.

```http
POST /api/v2/notes/$NOTE/consulted
```

```json
{"consulted": true}
```

### `GET /api/v2/consulted`

Needs: **owner**

The notes that you consulted last, the last one first, and each one once. The list is the same in every browser. It has the last 200 notes and belongs to this database: no sync takes it to another one, and no agent can read it. A note in the trash is left out until it is restored, and one that is purged is gone from the list. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v2/consulted
```

```json
{
  "data": [
    {
      "id": "01a2b0dd-88cd-720a-887e-0e38af9330d6",
      "title": "Tree",
      "kind": "entity",
      "hidden": false,
      "created": "2026-12-26T05:40:38.221Z",
      "updated": "2026-12-26T05:40:38.227Z",
      "deleted": null
    }
  ],
  "total": 1
}
```

## Finding

### `GET /api/v2/search`

Needs: **read**

Searches titles, aliases and texts for `q`. `kind`, `type`, `tag` and `property` are as in [the list of notes](#get-apiv2notes). `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v2/search?q=leaves
```

```json
{
  "data": [
    {
      "id": "01a2b0dd-8128-759d-8002-a67b5f32e519",
      "title": "Tree",
      "kind": "entity",
      "hidden": false,
      "created": "2026-12-26T05:40:36.264Z",
      "updated": "2026-12-26T05:40:36.269Z",
      "deleted": null,
      "excerpt": "See [[Leaf|leaves]] and [[Root]]. #wood"
    }
  ],
  "total": 1
}
```

### `GET /api/v2/notes/{id}/links`

Needs: **read**

The links in a note: those of the text in their order, then those in [its properties](internals.md#links-and-tags). `note` is null if a link leads nowhere. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v2/notes/$NOTE/links?limit=1&offset=1
```

```json
{"data": [{"target": "Root", "heading": "", "text": "", "note": null}], "total": 2}
```

### `GET /api/v2/notes/{id}/backlinks`

Needs: **read**

The notes that link to a note, in their text or in a property. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v2/notes/$NOTE/backlinks
```

```json
{"data": [], "total": 0}
```

### `GET /api/v2/notes/{id}/graph`

Needs: **read**

The notes around a note, and the links between them. `depth` is from 0 to 5, and 1 if left out. `direction` is `both`, `out` or `in`.

An answer has at most 300 notes, the nearest ones, and at most 2,000 links. `more_nodes` and `more_edges` tell that notes, or links between these notes, are left out. Each note keeps the link by which it was found.

```http
GET /api/v2/notes/$NOTE/graph?depth=1&direction=out
```

```json
{
  "nodes": [
    {
      "id": "01a2b0dd-86d7-7d59-a5da-4e4dcdcf01a0",
      "title": "Tree",
      "kind": "entity",
      "hidden": false,
      "created": "2026-12-26T05:40:37.719Z",
      "updated": "2026-12-26T05:40:37.725Z",
      "deleted": null,
      "distance": 0
    },
    {
      "id": "01a2b0dd-86e1-7f91-9142-70edf5f069f4",
      "title": "Leaf",
      "kind": "entity",
      "hidden": false,
      "created": "2026-12-26T05:40:37.729Z",
      "updated": "2026-12-26T05:40:37.729Z",
      "deleted": null,
      "distance": 1
    }
  ],
  "edges": [
    {
      "from": "01a2b0dd-86d7-7d59-a5da-4e4dcdcf01a0",
      "to": "01a2b0dd-86e1-7f91-9142-70edf5f069f4"
    }
  ],
  "more_nodes": false,
  "more_edges": false
}
```

### `GET /api/v2/tags`

Needs: **read**

The tags, and how many notes have each. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v2/tags
```

```json
{"data": [{"tag": "wood", "notes": 1}], "total": 1}
```

### `GET /api/v2/kinds`

Needs: **read**

The kinds, and how many notes have each. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v2/kinds
```

```json
{
  "data": [
    {
      "kind": "entity",
      "notes": 4
    },
    {
      "kind": "inbox",
      "notes": 1
    }
  ],
  "total": 2
}
```

### `GET /api/v2/unresolved`

Needs: **read**

The links that lead to no note, also those in properties. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v2/unresolved
```

```json
{
  "data": [
    {
      "target": "Root",
      "from": {
        "id": "01a2b0dd-7e8d-7359-ad05-e3e7456db011",
        "title": "Tree",
        "kind": "entity",
        "hidden": false,
        "created": "2026-12-26T05:40:35.597Z",
        "updated": "2026-12-26T05:40:35.602Z",
        "deleted": null
      }
    }
  ],
  "total": 1
}
```

### `GET /api/v2/duplicates`

Needs: **read**

Groups of notes with one title. This happens when an agent takes the title of a hidden note. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v2/duplicates
```

```json
{
  "data": [
    {
      "notes": [
        {
          "id": "01a2b0dd-7ae9-76e9-9ac4-9d0696b4dea0",
          "title": "Twin",
          "kind": "entity",
          "hidden": true,
          "created": "2026-12-26T05:40:34.665Z",
          "updated": "2026-12-26T05:40:34.665Z",
          "deleted": null
        },
        {
          "id": "01a2b0dd-7aef-73a7-b3f0-9da5e5021a3f",
          "title": "Twin",
          "kind": "entity",
          "hidden": false,
          "created": "2026-12-26T05:40:34.671Z",
          "updated": "2026-12-26T05:40:34.671Z",
          "deleted": null
        }
      ]
    }
  ],
  "total": 1
}
```

### `GET /api/v2/trash`

Needs: **read**

The notes in the trash, each with its `revision`. Send that as `from` to restore or purge exactly what you saw: if the note has changed since, the error is `conflict`. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v2/trash
```

```json
{
  "data": [
    {
      "id": "01a2b0dd-8db2-7b3e-bb8b-6c3ba06f1433",
      "title": "Old",
      "kind": "entity",
      "hidden": false,
      "created": "2026-12-26T05:40:39.474Z",
      "updated": "2026-12-26T05:40:39.479Z",
      "deleted": "2026-12-26T05:40:39.479Z",
      "revision": "Q3ZK7M2XWB5NHT6RDYPC4JAVEU"
    }
  ],
  "total": 1
}
```

### `GET /api/v2/conflicts`

Needs: **owner**

The [conflict notes](internals.md#merging-two-versions) that the owner has not settled yet, the last received first. `conflict` is the note that keeps the version of a device, and `first` the note with the version of the server, also from the trash. `first` is null if that one was removed for good, or if the conflict is about the schema, which is no note to read: `conflict` then has the kind `schema`, and [this call](#get-apiv2schemarevisionsrevision) gives its version. Moving the conflict note to the trash or giving it another title settles the conflict. `note` keeps the conflicts of one note, by the id of either note; the one that this note was made for comes first. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v2/conflicts?note=$NOTE
```

```json
{
  "data": [
    {
      "conflict": {
        "id": "01a2b0dd-91c4-7d02-9a1e-2f5b7c3d8e60",
        "title": "Tree (conflict, 2026-12-26, tablet)",
        "kind": "entity",
        "hidden": false,
        "created": "2026-12-26T05:40:40.516Z",
        "updated": "2026-12-26T05:40:40.516Z",
        "deleted": null
      },
      "first": {
        "id": "01a2b0dd-7b6f-77f1-8472-ac6df55e9b42",
        "title": "Tree",
        "kind": "entity",
        "hidden": false,
        "created": "2026-12-26T05:40:34.799Z",
        "updated": "2026-12-26T05:40:40.516Z",
        "deleted": null
      }
    }
  ],
  "total": 1
}
```

## The schema

[The schema](internals.md#the-schema) has the types of the notes and the properties that they can have. Every save of a note is checked against it.

**What a change must not break** is listed in `problems`, in the error `invalid` and in the answers of `schema/check` and `problems`. Each one has:

- `property`: the name of a property, or `kind`. For a schema, it is `type` or `property` with a name after it, such as `type book`, or `today`.
- `reason`: one of the codes below. New ones can come with a new version.
- `value`: what is wrong, as it is written, or empty. Only its first 1000 bytes are there.
- `message`: all of it as a sentence. It can change, so decide by `reason`.

The answers of `schema/check` and `problems` are lists, and can have thousands of them. So there, `property`, `value` and each text that `message` repeats end after 100 bytes, with `…`. The error `invalid` has the whole `property`.

| `reason` | About | Meaning |
|---|---|---|
| `unknown_kind` | Note, schema | There is no such kind. A schema cannot give a type to `inbox` |
| `missing` | Note | The kind or the type requires this property, and the note has no value for it |
| `unknown_type` | Note, schema | The schema has no such type |
| `type_of_other_kind` | Note, schema | The type belongs to another kind |
| `several_values` | Note | The property takes one value, and this is a list |
| `not_a_text` | Note, schema | The value is not a text |
| `not_a_number` | Note | The value is not a number |
| `not_a_date` | Note | The value is not a text such as `2023`, `2023-05` or `2023-05-14` |
| `not_a_url` | Note | The value is not an address that starts with `http://` or `https://` |
| `not_a_link` | Note | The value is not one `[[link]]` and nothing else |
| `not_a_file` | Note | The value is not `attachment:` with the hash of a file |
| `source_not_found` | Note | The `source` of a literature note leads to no note |
| `wrong_kind` | Note | The link leads to a note of a kind that the property does not allow |
| `wrong_type` | Note | The link leads to a note of a type that the property does not allow |
| `has_literature` | Note | A literature note has this source, so it cannot be deleted or get another kind. `value` is the title of that note |
| `bad_name` | Schema | A name is one line of text, with at most 1000 bytes and without spaces around it |
| `reserved` | Schema | Knoten uses `type`, `source`, `date` and `files` itself, so they cannot be changed, and a type cannot name `type` |
| `unknown_form` | Schema | There is no such form |
| `destination_without_links` | Schema | The property has `to`, but its form is not `link` |
| `unknown_property` | Schema | A type names a property that the schema does not have |
| `repeated` | Schema | A type is there twice, or names a property twice |
| `in_use` | Schema | The type would be removed or get another kind, and notes have it |
| `similar_name` | Schema | Two names are the same, apart from capitals and accents |
| `has_both` | Schema | A property cannot be renamed, because a note has the old name and the new one. `value` is the title of that note |

### `GET /api/v2/schema`

Needs: **read**

The schema, as `knoten schema --json` gives it. An agent gets only the numbers of the notes that it can see.

- `kinds` has every kind. `requires` and `suggests` of a kind are for each of its notes, whatever its type. Those of a type come on top.
- `notes` counts the notes of a kind or of a type. Those in the trash do not count. It is null everywhere if counting takes too long, which very large properties can cause.
- `form` is `text`, `number`, `date`, `url`, `link` or `file`. `several` allows a list. `to` says where a link may lead: no `types` means every type of this kind, and null means any note.
- A property that is `fixed` is used by knoten itself, and cannot be changed.
- `today` is the type of [the note of the day](#post-apiv2today), or null.

```http
GET /api/v2/schema
```

```json
{
  "revision": "KNOTENSCHEMAFIRSTREVISION2",
  "today": "journal",
  "kinds": [
    {"kind": "source", "notes": 0, "requires": ["type"], "suggests": [], "types": [
      {"type": "book", "meant_for": "A printed or electronic book", "requires": ["authors"], "suggests": ["date"], "notes": 0}
    ]},
    {"kind": "literature", "notes": 0, "requires": ["source"], "suggests": [], "types": []},
    {"kind": "note", "notes": 0, "requires": ["type"], "suggests": [], "types": [
      {"type": "journal", "meant_for": "What belongs to one day", "requires": ["date"], "suggests": [], "notes": 0}
    ]},
    {"kind": "entity", "notes": 4, "requires": ["type"], "suggests": [], "types": [
      {"type": "thing", "meant_for": "", "requires": [], "suggests": ["url"], "notes": 3},
      {"type": "topic", "meant_for": "A subject that several notes are about", "requires": [], "suggests": ["url"], "notes": 1}
    ]},
    {"kind": "inbox", "notes": 1, "requires": [], "suggests": [], "types": []}
  ],
  "properties": {
    "authors": {"form": "link", "several": true, "to": {"kind": "entity", "types": ["thing"]}, "fixed": false},
    "date": {"form": "date", "several": false, "to": null, "fixed": true},
    "files": {"form": "file", "several": true, "to": null, "fixed": true},
    "source": {"form": "link", "several": false, "to": {"kind": "source", "types": []}, "fixed": true},
    "type": {"form": "text", "several": false, "to": null, "fixed": true},
    "url": {"form": "url", "several": false, "to": null, "fixed": false}
  }
}
```

### `PUT /api/v2/schema`

Needs: **owner**

Replaces the schema. `from` is needed: the revision of the schema that you read. If it has changed since, the error is `conflict`, and nothing is saved.

- `schema` has the form of the answer above, so you can read it, change it and send it back. **What you leave out of `kinds` and `properties` is removed.** All three of `kinds`, `properties` and `today` must be there, or the error is `usage`: `"today": null` means that no type is for the note of the day. `revision`, `notes`, `fixed`, the fixed properties as they are, and `requires` and `suggests` of a kind are not needed, and change nothing.
- A schema that is wrong gets `invalid` with `problems`. What was wrong before stops no other change.
- A type that notes have cannot be removed. To change its name, [rename it](#post-apiv2schematypesrename): another name here means that the old type is gone.
- No note changes. Those that no longer fit are in [the list of problems](#get-apiv2problems).
- The body has at most 1 MB, and each text in it at most 6000 bytes.

```http
PUT /api/v2/schema
Content-Type: application/json

{
  "from": "$SCHEMA",
  "schema": {
    "today": "journal",
    "kinds": [
      {"kind": "source", "types": [
        {"type": "book", "meant_for": "A printed or electronic book", "requires": ["authors"], "suggests": ["date"]}
      ]},
      {"kind": "note", "types": [{"type": "journal", "meant_for": "What belongs to one day", "requires": ["date"]}]},
      {"kind": "entity", "types": [
        {"type": "thing", "suggests": ["url"]},
        {"type": "topic", "meant_for": "A subject that several notes are about", "requires": ["url"], "suggests": []}
      ]}
    ],
    "properties": {
      "authors": {"form": "link", "several": true, "to": {"kind": "entity", "types": ["thing"]}},
      "url": {"form": "url"}
    }
  }
}
```

```json
{"revision": "3T46WJCNDR7QI42EXGYVDY4SWK", "changed": true}
```

### `POST /api/v2/schema/check`

Needs: **read**

Tells what a change of the schema would do, and saves nothing. `schema` is as in the call above.

- `problems` has the first 100 reasons why it could not be saved, and `more_problems` counts the others. It can be saved if there are none.
- `data` has the notes that would get a problem, each only with its new ones, as in [the list of problems](#get-apiv2problems). `total` counts them. `limit` (50, at most 200) and `offset`, in the address, choose the page.

An agent learns only of notes that it can see. So for the owner, there can be more problems and more notes.

```http
POST /api/v2/schema/check?limit=10
Content-Type: application/json

{
  "schema": {
    "today": "journal",
    "kinds": [
      {"kind": "source", "types": [
        {"type": "book", "meant_for": "A printed or electronic book", "requires": ["authors"], "suggests": ["date"]}
      ]},
      {"kind": "note", "types": [{"type": "journal", "meant_for": "What belongs to one day", "requires": ["date"]}]},
      {"kind": "entity", "types": [
        {"type": "thing", "suggests": ["url"]},
        {"type": "topic", "meant_for": "A subject that several notes are about", "requires": ["url"], "suggests": []}
      ]}
    ],
    "properties": {
      "authors": {"form": "link", "several": true, "to": {"kind": "entity", "types": ["thing"]}},
      "url": {"form": "url"}
    }
  }
}
```

```json
{
  "problems": [],
  "more_problems": 0,
  "data": [
    {
      "id": "01a2b0dd-88cd-720a-887e-0e38af9330d6",
      "title": "Tree",
      "kind": "entity",
      "hidden": false,
      "created": "2026-12-26T05:40:38.221Z",
      "updated": "2026-12-26T05:40:38.227Z",
      "deleted": null,
      "problems": [
        {"property": "url", "reason": "missing", "value": "", "message": "url: it is required and missing"}
      ],
      "more_problems": 0
    }
  ],
  "total": 1
}
```

### `POST /api/v2/schema/types/rename`

Needs: **owner**

Gives the type `name` the name `new_name`, in the schema and in every note that has it: also in hidden notes, in the inbox and in the trash. `from` is needed: the revision of the schema that you read. `notes` is the number of notes that have changed, and `revision` the new one of the schema.

**Everything is renamed or nothing.** It takes 1 to 2 ms for each note. Reading goes on meanwhile. Other changes wait for 30 seconds, then they get `in_use`. If another program writes to the database, this call waits 10 seconds for it, and then gets `in_use` itself. If you go away before the end, nothing is renamed, unless it was already saved: the revision of the schema tells.

```http
POST /api/v2/schema/types/rename
Content-Type: application/json

{"from": "$SCHEMA", "name": "thing", "new_name": "object"}
```

```json
{"revision": "3T46WJCNDR7QI42EXGYVDY4SWK", "changed": true, "notes": 4}
```

### `POST /api/v2/schema/properties/rename`

Needs: **owner**

The same for a property. If a note that is not in the trash has both names, nothing is renamed: the error is `invalid`, with up to 100 of these notes in `problems`.

```http
POST /api/v2/schema/properties/rename
Content-Type: application/json

{"from": "$SCHEMA", "name": "url", "new_name": "address"}
```

```json
{"revision": "3T46WJCNDR7QI42EXGYVDY4SWK", "changed": true, "notes": 0}
```

### `GET /api/v2/schema/revisions`

Needs: **owner**

The history of the schema, the latest first, in the form of the history of a note. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v2/schema/revisions?limit=1
```

```json
{
  "data": [
    {
      "id": "00000000-0000-4000-8000-736368656d61",
      "revision": "3T46WJCNDR7QI42EXGYVDY4SWK",
      "parent": "KNOTENSCHEMAFIRSTREVISION2",
      "created": "2026-12-26T05:40:34.804Z",
      "author": "owner",
      "title": "Schema",
      "hidden": false,
      "deleted": false
    }
  ],
  "total": 2
}
```

### `GET /api/v2/schema/revisions/{revision}`

Needs: **owner**

The schema as it was at a revision. `notes` is null, because nobody counted them then. To bring it back, send `schema` to `PUT /api/v2/schema`, with the current revision as `from`.

**This also reads the version that a conflict keeps.** If two devices changed the same type or property, [the list of conflicts](#get-apiv2conflicts) has a note of the kind `schema`. [Read this note](#get-apiv2notesid) for its `revision`, and ask for that one here. To settle the conflict, save the schema that you want, then move the conflict note to the trash.

```http
GET /api/v2/schema/revisions/$SCHEMA
```

```json
{
  "id": "00000000-0000-4000-8000-736368656d61",
  "revision": "3T46WJCNDR7QI42EXGYVDY4SWK",
  "parent": "KNOTENSCHEMAFIRSTREVISION2",
  "created": "2026-12-26T05:40:34.804Z",
  "author": "owner",
  "title": "Schema",
  "hidden": false,
  "deleted": false,
  "schema": {
    "revision": "3T46WJCNDR7QI42EXGYVDY4SWK",
    "today": "journal",
    "kinds": [
      {"kind": "source", "notes": null, "requires": ["type"], "suggests": [], "types": [
        {"type": "book", "meant_for": "A printed or electronic book", "requires": ["authors"], "suggests": ["date"], "notes": null}
      ]},
      {"kind": "literature", "notes": null, "requires": ["source"], "suggests": [], "types": []},
      {"kind": "note", "notes": null, "requires": ["type"], "suggests": [], "types": [
        {"type": "journal", "meant_for": "What belongs to one day", "requires": ["date"], "suggests": [], "notes": null}
      ]},
      {"kind": "entity", "notes": null, "requires": ["type"], "suggests": [], "types": [
        {"type": "thing", "meant_for": "", "requires": [], "suggests": ["url"], "notes": null},
        {"type": "topic", "meant_for": "A subject that several notes are about", "requires": [], "suggests": ["url"], "notes": null}
      ]},
      {"kind": "inbox", "notes": null, "requires": [], "suggests": [], "types": []}
    ],
    "properties": {
      "authors": {"form": "link", "several": true, "to": {"kind": "entity", "types": ["thing"]}, "fixed": false},
      "date": {"form": "date", "several": false, "to": null, "fixed": true},
      "files": {"form": "file", "several": true, "to": null, "fixed": true},
      "source": {"form": "link", "several": false, "to": {"kind": "source", "types": []}, "fixed": true},
      "type": {"form": "text", "several": false, "to": null, "fixed": true},
      "url": {"form": "url", "several": false, "to": null, "fixed": false}
    }
  }
}
```

### `GET /api/v2/problems`

Needs: **read**

The notes that do not fit the schema, the note that was made last first. Sync brings such notes, and a change of the schema or of another note can leave some. Notes in the inbox and in the trash are not among them. `limit` (50, at most 200) and `offset` choose the page.

`problems` has the first 20 of each note, and `more_problems` counts the others. For an agent, a link to a hidden note counts as one that leads nowhere.

```http
GET /api/v2/problems
```

```json
{
  "data": [
    {
      "id": "01a2b0dd-88cd-720a-887e-0e38af9330d6",
      "title": "Tree",
      "kind": "entity",
      "hidden": false,
      "created": "2026-12-26T05:40:38.221Z",
      "updated": "2026-12-26T05:40:38.227Z",
      "deleted": null,
      "problems": [
        {"property": "url", "reason": "missing", "value": "", "message": "url: it is required and missing"}
      ],
      "more_problems": 0
    }
  ],
  "total": 1
}
```

### `POST /api/v2/today`

Needs: **append**

The note of a day, whose title is its date. If there is none, it is made with the type that the schema has for it in `today`, and `changed` is true. `day` is needed: the date where you are, because the server can be in another time zone. If the schema has no such type, the error is `invalid`. If this type requires more than `date`, the error is `invalid` too, with what is missing in `problems`: make the note with [`POST /api/v2/notes`](#post-apiv2notes) then. The answer leaves the body out.

```http
POST /api/v2/today
Content-Type: application/json

{"day": "2027-01-02"}
```

```json
{
  "id": "01a2b0dd-85f2-7f7b-8ff1-72268425f15e",
  "title": "2027-01-02",
  "kind": "note",
  "hidden": false,
  "created": "2026-12-26T05:40:37.490Z",
  "updated": "2026-12-26T05:40:37.490Z",
  "deleted": null,
  "revision": "3T46WJCNDR7QI42EXGYVDY4SWK",
  "changed": true
}
```

## History

### `GET /api/v2/notes/{id}/revisions`

Needs: **read**

The history of a note, the latest first. `author` is null for an agent, which is never told. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v2/notes/$NOTE/revisions?limit=1
```

```json
{
  "data": [
    {
      "id": "01a2b0dd-7b6f-77f1-8472-ac6df55e9b42",
      "revision": "35DY7XIRYK3QKXQDDSKFDTPBGY",
      "parent": "RC3N3EKBY642MXPWSEE2WTJCHC",
      "created": "2026-12-26T05:40:34.804Z",
      "author": "owner",
      "title": "Tree",
      "hidden": false,
      "deleted": false
    }
  ],
  "total": 2
}
```

### `GET /api/v2/revisions/{revision}`

Needs: **read**

A note as it was at a revision.

```http
GET /api/v2/revisions/$EARLIER
```

```json
{
  "id": "01a2b0dd-8513-7263-9ab6-c8c0759b6820",
  "revision": "LMMNKGCD675T4NXU735TJQQGHS",
  "parent": null,
  "created": "2026-12-26T05:40:37.267Z",
  "author": "owner",
  "title": "Tree",
  "hidden": false,
  "deleted": false,
  "kind": "entity",
  "body": "See [[Leaf]].",
  "aliases": [
    "Trees"
  ],
  "properties": {
    "type": "topic"
  }
}
```

## Capture

### `GET /api/v2/inbox`

Needs: **read**

The notes to sort later. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v2/inbox
```

```json
{
  "data": [
    {
      "id": "01a2b0dd-762b-7cc4-9026-c89663c17139",
      "title": "2026-12-26 0640 inbox look-at-the-oak",
      "kind": "inbox",
      "hidden": false,
      "created": "2026-12-26T05:40:33.451Z",
      "updated": "2026-12-26T05:40:33.451Z",
      "deleted": null
    }
  ],
  "total": 1
}
```

### `POST /api/v2/inbox`

Needs: **append**

Keeps a text or a web address as a note to sort later, with a title made of the date and its first words.

**With `id`, the same request can be sent again when its answer was lost.** Only the owner can send it. It is the id that the note gets: a UUID of version 7 in lowercase, made with a safe random generator. If the note is there already and was made by this request, the answer is the note as it is now, and `changed` is false. If another note has the id, also in the trash, or if the id has another form, the error is `invalid`. A note that was removed for good leaves nothing behind, so the request makes it again.

```http
POST /api/v2/inbox
Content-Type: application/json

{"text": "https://example.org/trees"}
```

```json
{
  "id": "01a2b0dd-8990-705f-a009-c99be7d7950f",
  "title": "2026-12-26 0640 inbox example-org-trees",
  "kind": "inbox",
  "hidden": false,
  "created": "2026-12-26T05:40:38.416Z",
  "updated": "2026-12-26T05:40:38.416Z",
  "deleted": null,
  "revision": "DMRHFVN2SNDOKZIQU2FCX3CLXT",
  "changed": true
}
```

## Attachments

### `POST /api/v2/attachments`

Needs: **append**

Stores a file: a form with one part named `file`, as browsers and `curl --form file=@leaf.txt` send it. `link` is what to write in a note. A file that no note uses is removed when the owner cleans up, after a day at the earliest. The same content is stored once, and keeps its first name.

```http
POST /api/v2/attachments
Content-Type: multipart/form-data; boundary=line

--line
Content-Disposition: form-data; name="file"; filename="bark.txt"
Content-Type: text/plain

Brown
--line--
```

```json
{
  "hash": "18f285592896ec8ead1b69d90ee4080300ba8dc31665a6ad97550c8f81b15502",
  "name": "bark.txt",
  "media_type": "text/plain",
  "size": 5,
  "link": "[bark.txt](attachment:18f285592896ec8ead1b69d90ee4080300ba8dc31665a6ad97550c8f81b15502)"
}
```

### `GET /api/v2/attachments/{hash}`

Needs: **read**

What is known about a file. An agent gets 404 for a file that only the owner uploaded, until a note that it can read has the link to it.

```http
GET /api/v2/attachments/$HASH
```

```json
{
  "hash": "3346fc6a1ee910aa7326664785f916a981588580bbe314ffffecef74e2223816",
  "name": "leaf.txt",
  "media_type": "text/plain",
  "size": 6,
  "link": "[leaf.txt](attachment:3346fc6a1ee910aa7326664785f916a981588580bbe314ffffecef74e2223816)"
}
```

### `GET /api/v2/attachments/{hash}/content`

Needs: **read**

The file itself. An agent gets 404 for the same files as above. PNG, JPEG, GIF, WebP and PDF have their type. Every other file is sent as a download of unknown type, because it could be a page with scripts. If the stored file is damaged, the connection is cut before the end.

```http
GET /api/v2/attachments/$HASH/content
```

```html
Green
```

### `POST /api/v2/attachments/clean`

Needs: **owner**

Removes the files that no note and no revision has used for a day.

```http
POST /api/v2/attachments/clean
```

```json
{"removed": 0}
```

## Owner

### `GET /api/v2/status`

Needs: **owner**

What is in the database.

```http
GET /api/v2/status
```

```json
{
  "database": "/srv/knoten/knoten.db",
  "encrypted": true,
  "notes": 5,
  "trash": 1,
  "inbox": 1,
  "agent": null,
  "access": "owner"
}
```

### `GET /api/v2/connection`

Needs: **owner**

How this database syncs with the server that it is [connected to](internals.md#sync). It is about this database as a device, while the calls [under `sync/`](#sync) are for the devices of this server. It asks nothing of the other server, and never waits for a sync. The token is never in the answer.

`state` is one of:

| State | What it means |
|---|---|
| `not_connected` | The database is not connected to a server |
| `bad_connection` | The file with the connection is damaged, or others can read it |
| `starting` | No sync has ended yet, since the start or since `knoten connect` |
| `works` | Everything went across in the last sync, except files that the server did not give. The next one may be bringing more. A note can name a file that nobody has, and `files_to_receive` counts it for ever |
| `waits` | Sync works, but some notes or files wait for a later one |
| `needs_owner` | Sync works, but some notes or files need the owner |
| `failed` | The last sync failed. Another one follows by itself |
| `stopped` | No sync can work with this connection any more |

- `message` says it in the words of the log. After an error, it also has the reason and what to do, and can name an address. `error` is the kind of the error, also one that only [the commands](commands.md#output-for-programs) have, or `null`.
- `syncing` is true while a sync runs, and from the moment when one was [asked for](#post-apiv2connectionsync) until it begins. Once it is false, the other fields tell how that sync ended.
- `last_success` is when the last sync that worked ended. `waiting`, `more_waiting` and `need_owner` are what it left, as in the answer of [`knoten sync`](commands.md#sync), and stay after an error. `waiting` lists 100 at most, `more_waiting` counts the others, and `need_owner` counts in both. Only what this server did is there, not a `knoten sync` beside it.
- The other fields are those of `knoten sync status`, as the database is now. `notes_to_hide` counts the notes that are hidden here and that agents can perhaps still read on the other server.

```http
GET /api/v2/connection
```

```json
{
  "state": "needs_owner",
  "error": null,
  "message": "sync works, but some notes or files need the owner. `knoten sync` lists them",
  "last_success": "2026-12-26T05:40:32.962Z",
  "syncing": false,
  "waiting": [
    {
      "id": null,
      "file": "8a1a2e2a9ab1c1ff3b0f1d5a3ed1d5f6cb0b7a4c0e7a4e6d3c1b9f8e7d6c5b4a",
      "to_server": true,
      "error": "over_limit",
      "message": "the file is too large for the server",
      "needs_owner": true
    }
  ],
  "more_waiting": 0,
  "need_owner": 1,
  "connection": {
    "address": "https://notes.example.org",
    "name": "laptop",
    "device_id": "6LGSPR3Z2APHEJRNAHUY5SLJ4E"
  },
  "has_synced": true,
  "notes_to_send": 1,
  "notes_to_hide": 0,
  "notes_to_receive": 0,
  "files_to_receive": 0,
  "problems": [],
  "more_problems": 0
}
```

### `POST /api/v2/connection/sync`

Needs: **owner**

Asks for a sync now, and does not wait for it. The answer is the one of [the call above](#get-apiv2connection), with `syncing`: ask that call again until it is false.

- If a sync runs already, one more follows it, however often this is called.
- Without a connection it does nothing, and `state` is `not_connected`. It also does nothing if `state` is `bad_connection` or `stopped`.
- After an error, or if the other server had no room for a note, knoten waits before it asks that server again. **This pause stays**, and `syncing` is then false: the server may have asked for it, or needs the time. If too many unfinished notes wait on the server (`waiting_full`), the sync itself has worked: `state` is `waits` or `needs_owner`, and `error` is `null`. Only if the server could not be reached, this call tries at once.

```http
POST /api/v2/connection/sync
```

```json
{
  "state": "needs_owner",
  "error": null,
  "message": "sync works, but some notes or files need the owner. `knoten sync` lists them",
  "last_success": "2026-12-26T05:40:32.962Z",
  "syncing": true,
  "waiting": [
    {
      "id": null,
      "file": "8a1a2e2a9ab1c1ff3b0f1d5a3ed1d5f6cb0b7a4c0e7a4e6d3c1b9f8e7d6c5b4a",
      "to_server": true,
      "error": "over_limit",
      "message": "the file is too large for the server",
      "needs_owner": true
    }
  ],
  "more_waiting": 0,
  "need_owner": 1,
  "connection": {
    "address": "https://notes.example.org",
    "name": "laptop",
    "device_id": "6LGSPR3Z2APHEJRNAHUY5SLJ4E"
  },
  "has_synced": true,
  "notes_to_send": 1,
  "notes_to_hide": 0,
  "notes_to_receive": 0,
  "files_to_receive": 0,
  "problems": [],
  "more_problems": 0
}
```

### `POST /api/v2/pages/here`

Needs: **owner**

A web page says that it is open: when it starts, about once a minute after that, and when it comes back. `page` is a random name that the page gives itself, with at most 64 bytes.

The server of `knoten open` [stops after its last page was closed](server.md#on-your-computer). A page that was not heard for 5 minutes no longer counts, but only a goodbye can stop the server, never a silence. `knoten serve` answers in the same way, and never stops by itself.

```http
POST /api/v2/pages/here

{"page": "2094417283-771906554"}
```

```json
{"here": true}
```

### `POST /api/v2/pages/gone`

Needs: **owner**

A web page says goodbye, because it is closed or left. If no other page is open, the server of `knoten open` waits about 5 seconds, syncs a last time and stops. A page that comes meanwhile prevents that. The name of a page that has said goodbye does not count again: a page that comes back needs a new one.

```http
POST /api/v2/pages/gone

{"page": "2094417283-771906554"}
```

```json
{"here": false}
```

### `GET /api/v2/check`

Needs: **owner**

Reads everything and reports damage. This can take minutes, and only one check runs at a time.

```http
GET /api/v2/check
```

```json
{"ok": true, "data": [], "total": 0}
```

### `GET /api/v2/sessions`

Needs: **owner**

The logins that have not ended. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v2/sessions?limit=1
```

```json
{
  "data": [
    {
      "id": "6LGSPR3Z2APHEJRNAHUY5SLJ4E",
      "login": "link",
      "created": "2026-12-26T05:40:32.962Z",
      "expires": "2027-01-02T05:40:32.962Z",
      "current": true
    }
  ],
  "total": 2
}
```

### `DELETE /api/v2/sessions`

Needs: **owner**

Ends every session, also this one, and every login link and pairing code that was not used yet. Tokens and devices go on working.

```http
DELETE /api/v2/sessions
```

```json
{"ended": true}
```

### `DELETE /api/v2/sessions/{session}`

Needs: **owner**

Ends one session, by its `id`.

```http
DELETE /api/v2/sessions/$SESSION
```

```json
{"ended": true}
```

### `GET /api/v2/tokens`

Needs: **owner**

The tokens of agents, also revoked ones, without their secret. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v2/tokens
```

```json
{
  "data": [
    {
      "name": "helper",
      "access": "write",
      "created": "2026-12-26T05:40:34.971Z",
      "expires": null,
      "revoked": null,
      "last_used": null
    }
  ],
  "total": 1
}
```

### `POST /api/v2/tokens`

Needs: **owner**

Makes a token. `access` is `read`, `append` or `write`. `expires` can be left out. `token` is only shown in this answer.

```http
POST /api/v2/tokens
Content-Type: application/json

{"name": "reader", "access": "read", "expires": "2099-01-31T00:00:00Z"}
```

```json
{
  "name": "reader",
  "access": "read",
  "created": "2026-12-26T05:40:36.970Z",
  "expires": "2099-01-31T00:00:00.000Z",
  "revoked": null,
  "last_used": null,
  "token": "knoten_EXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXA"
}
```

### `POST /api/v2/tokens/revoke`

Needs: **owner**

Makes a token useless for good. Its name cannot be used again.

```http
POST /api/v2/tokens/revoke
Content-Type: application/json

{"name": "helper"}
```

```json
{
  "name": "helper",
  "access": "write",
  "created": "2026-12-26T05:40:37.093Z",
  "expires": null,
  "revoked": "2026-12-26T05:40:37.119Z",
  "last_used": null
}
```

## Devices

A device is a computer of the owner with a database of its own. It is paired once:

1. The owner makes a pairing code, with the call below or with `knoten device add`, and copies it to the device.
2. The device takes the code apart, and sends its secret and a name with `POST /api/v2/pair` to the address in the code.
3. It keeps the token, its own `id` and the `server_id` of the answer.

A pairing code is one text without spaces, in three parts:

| Part | Content |
|---|---|
| The first 64 characters | The secret: `knoten_pair_` and 52 characters |
| The rest without the last 8 | The address of the server, such as `https://notes.example.org`, in Base32 (RFC 4648) without `=` |
| The last 8 | A checksum: the start of the SHA-256 of everything before it, in Base32 |

The checksum only shows that a part is missing. Anyone can make a code, so a device must refuse every address except `https://`, or `http://` to its own computer, and should show the address before it sends anything. The name in it must be an IP address or have only the letters a to z, digits, dots and hyphens, as other letters could look like these. A name with other letters is written in its form that starts with `xn--`. A port is a number from 1 to 65535.

The calls that move notes are described under [Sync](#sync).

### `GET /api/v2/devices`

Needs: **owner**

The devices, also removed ones, without their token. `last_used` is only kept to the hour. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v2/devices
```

```json
{
  "data": [
    {
      "id": "R5V2ZK3YQJ7M4XWC6TNA2HDPLE",
      "name": "laptop",
      "created": "2026-12-27T05:40:34.971Z",
      "removed": null,
      "last_used": null
    }
  ],
  "total": 1
}
```

### `POST /api/v2/devices/code`

Needs: **owner**

Makes a pairing code with the address of this server. It works once and for 10 minutes, and is only shown in this answer. A code from before no longer works. Starting the server, changing or removing the password, or ending every session ends it too.

```http
POST /api/v2/devices/code
```

```json
{
  "code": "knoten_pair_EXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXANB2HI4DTHIXS63TPORSXGLTFPBQW24DMMUXG64THABCDEFGH",
  "expires": "2026-12-27T05:50:36.970Z"
}
```

### `DELETE /api/v2/devices/{device}`

Needs: **owner**

Removes a device, by its `id`. Its next request is refused. The notes that are on it stay there. Its name can be used again.

```http
DELETE /api/v2/devices/$LAPTOP
```

```json
{
  "id": "R5V2ZK3YQJ7M4XWC6TNA2HDPLE",
  "name": "laptop",
  "created": "2026-12-27T05:40:34.971Z",
  "removed": "2026-12-27T05:40:37.119Z",
  "last_used": null
}
```

## Sync

A device keeps its own copy of all notes. [How knoten works](internals.md#sync) tells how it merges. One round uses the calls below in this order:

1. `sync/push` for the changes that hide a note, so that agents lose sight of it first.
2. `sync/changes`, page by page, until `more` is false.
3. `sync/read` for the notes that changed.
4. `sync/push` for changes that hide a note, once more.
5. `sync/files/missing` for the files of the notes that changed on the device since it began to list the files of the last round in which every file arrived (see below), also of those that steps 1 and 4 have sent, then `sync/files` for each that is missing.
6. `sync/push` for everything else that the device has changed or merged.
7. `sync/files/missing` for the files that the device lacks, then `GET sync/files` for each that the server has.

**So a note comes to the server after its files, and to a device before them.** Only a change that hides a note comes before its files, and a note whose files do not all fit in one round.

**In steps 5 and 7, a device begins no other file after 30 seconds each**, and goes on with the next step. If files are left, another round follows at once, for as long as new files come across and the server keeps those that it took. Otherwise the device takes its usual pause after five such rounds at most. So a change waits for about a minute at most, or until a file that has begun is through.

A file that cannot be sent or fetched stops no note, and nothing else. The device tries that file again later, after longer and longer pauses, and goes on with the notes and the other files as usual. It does the same with a file that the server takes and then still calls missing, and with one that `sync/files/missing` does not name and that then gets `content_missing` or `not_found`: otherwise a server that is wrong about its files would keep the device busy for ever.

**A device never relies on the server having a file**, because a restored server can have lost it, and a clean-up can remove a file that no note there uses yet. So it asks about the files of all its notes when it starts, when it compares everything, and once a day. In between, it asks about the notes that still wait to be sent, and about those that changed after the **start** of the last round in which every file arrived. That is the newest change on the device at the moment when it began to list the files, not when the last one had arrived: a note that hides something can be created meanwhile, and the next round sends it before its files. **A file has arrived only when `sync/files/missing` does not name it any more**, so a device asks once more after it has sent files.

**A position** is a place in the changes of the server, such as `"14-0123456789abcdef"`: a number, and a random mark that a restored server does not know. `"0"` is the place before the first change. A device keeps two: `after`, up to where it has read the changes, and `proof`, the newest one that an answer gave it as `newest`. **It sends the proof with every call.** If the server does not know a position, the whole request gets `unknown_position`, nothing is accepted, and the device compares everything from `"0"`.

**A revision** has everything that [its hash](internals.md#the-hash-of-a-revision) covers:

- `id` is that of the note, and `revision` its own. `parent` and `second_parent` are null if there is none.
- `created_ms` and `note_created_ms` are milliseconds since 1970.
- `properties` is a text that holds the JSON. The hash covers it byte for byte, so do not write it anew.
- `hash` is in Base64.

**Each note has its own result**, in the status 200: `error` and `message` are null, or say what is wrong with this note only.

| `error` of a note | What the device does |
|---|---|
| `outdated` | Gets the changes again, merges and sends the result |
| `missing_parent` | Compares everything |
| `changed_meanwhile` | Tries again in the next round |
| `not_found` | Only from `sync/read`: the note was purged. `newest` is the proof. `"0"` proves nothing, so a note that is still wanted stays wanted |
| `waiting_full` | Finishes the other notes that it has sent in part, then sends this one again from its start. If there are none, it tries again in later rounds, with longer and longer pauses |
| `bad_revision`, `over_limit` | Leaves the note, and tells its owner. The server will never take this revision |
| `damaged` | Leaves the note. The owner must look at the server |

After an error of a note, nothing of it from this device waits on the server any more, except after `missing_parent`, `outdated` and `changed_meanwhile`.

An answer that was lost does no harm: send the same request again.

### `GET /api/v1/sync`

Needs: **device**

What a device must know before it syncs: the version of these calls, the identity and the time of the server, and its own name there. If `protocol` or `server_id` is not what the device expects, it must not sync. `protocol` is 1 for knoten 1, and 2 for knoten 2. This address is the same in every version.

```http
GET /api/v1/sync
Authorization: Bearer $DEVICE_TOKEN
```

```json
{
  "protocol": 2,
  "server_id": "5f0c7a3e9b1d48264c8e0f7a2b6d9513",
  "time": "2026-12-27T05:40:37.119Z",
  "device": "laptop"
}
```

### `GET /api/v2/sync/changes`

Needs: **device**

The notes that changed after a position, each once, with its current revision. Notes in the trash and hidden ones are there too, and so is [the schema](internals.md#the-schema), which is a note for sync. `after` and `proof` are needed, and `limit` (200, at most 200) is the size of the page. `last` is `after` for the next page, and `newest` is the next `proof`.

```http
GET /api/v2/sync/changes?after=0&proof=0&limit=2
Authorization: Bearer $DEVICE_TOKEN
```

```json
{
  "data": [
    {
      "id": "01a2b5d8-f2b9-7fe2-9bbe-9d1d1f7d9ece",
      "revision": "B2RHY5YCLLHRZIKP7SYXJHKVPT",
      "number": 2
    },
    {
      "id": "01a2b5d8-f2c4-7fb0-b97c-156a26881729",
      "revision": "6NVCSMPW6DIDIGQWZRJFQZJ5KV",
      "number": 4
    }
  ],
  "last": "4-af84c2ab269c92ae",
  "newest": "10-cbac9ba630ae3238",
  "more": true
}
```

### `POST /api/v2/sync/read`

Needs: **device**

The revisions that a device lacks of up to 200 notes, each after its parents. A note can only be named once. `have` names revisions that it has, so that they and everything before them are left out. Unknown ones do not matter. `head` is the current revision of the note.

One answer has about 4 MB of revisions, or one that is larger, alone, and at most 1000 of each note. So look at two things:

- If `more` is true, ask for this note again, with the last revision of this part as `after` and the same `have`.
- **Notes that did not fit are missing in `data`.** Ask for them again. The first one is always there.

`newest` is there for each note, also with `not_found`. It is the next `proof`, but only once the note is merged or given up.

```http
POST /api/v2/sync/read
Authorization: Bearer $DEVICE_TOKEN

{"proof": "$PROOF", "notes": [{"id": "$NOTE", "have": ["$EARLIER"], "after": ""}]}
```

```json
{
  "data": [
    {
      "id": "01a2b5d8-f2b9-7fe2-9bbe-9d1d1f7d9ece",
      "head": "B2RHY5YCLLHRZIKP7SYXJHKVPT",
      "revisions": [
        {
          "id": "01a2b5d8-f2b9-7fe2-9bbe-9d1d1f7d9ece",
          "revision": "B2RHY5YCLLHRZIKP7SYXJHKVPT",
          "parent": "LUUEO3VDDFL3IZMGYE2LDHDSPW",
          "second_parent": null,
          "created_ms": 1798347223743,
          "note_created_ms": 1798347223737,
          "author": "owner",
          "title": "Tree",
          "kind": "entity",
          "body": "See [[Leaf|leaves]] and [[Root]]. #wood",
          "properties": "{\"type\":\"topic\"}",
          "hidden": false,
          "deleted": false,
          "aliases": [
            "Trees"
          ],
          "hash": "ViuIB2PFKVFW5Que8jhW4mUOQ7TbdOknKDtHPSG+7rc="
        }
      ],
      "more": false,
      "newest": "9-cbac9ba630ae3238",
      "error": null,
      "message": null
    }
  ]
}
```

### `POST /api/v2/sync/push`

Needs: **device**

Sends up to 1000 revisions, each after its parents, and names up to 200 notes in `accept`, each once, with the revision that becomes their current one. A request can have 68 MB, so the largest note always fits, however its text is escaped. With more than one revision, send about 4 MB at once, as `sync/read` does: then the limit for the number of values is never reached.

A long history comes in several requests: only the last one names the note in `accept`. Until then its revisions wait on the server, for a week, and only for this device. They change nothing. `accepted` is then false and `error` null. A device can have 1 GB waiting there.

**A request that only hides notes passes on a nearly full disk**: 100 MB of free space are enough instead of 1 GB if the whole body has at most 1 MB (1,048,576 bytes), it brings revisions that are all `hidden`, and it brings one for each note in `accept`. So send such a change alone, before anything else.

**The server accepts a revision only if it continues from the current one.** Otherwise the note is `outdated`. If it has the revision already, it says `accepted` again. `newest` is the next `proof`, and null unless the note was accepted.

```http
POST /api/v2/sync/push
Authorization: Bearer $DEVICE_TOKEN

{
  "proof": "$PROOF",
  "revisions": [
    {
      "id": "$NOTE",
      "revision": "NEWREVISIONNEWREVISIONNEWR",
      "parent": "$REVISION",
      "second_parent": null,
      "created_ms": $CREATED,
      "note_created_ms": $CREATED,
      "author": "owner",
      "title": "Tree",
      "kind": "entity",
      "body": "An oak.",
      "properties": "{\"type\":\"topic\"}",
      "hidden": false,
      "deleted": false,
      "aliases": ["Trees"],
      "hash": "$SUM"
    }
  ],
  "accept": [{"id": "$NOTE", "revision": "NEWREVISIONNEWREVISIONNEWR"}]
}
```

```json
{
  "data": [
    {
      "id": "01a2b5d8-f2b9-7fe2-9bbe-9d1d1f7d9ece",
      "accepted": true,
      "newest": "10-13fda4611f6ea01a",
      "error": null,
      "message": null
    }
  ]
}
```

### `POST /api/v2/sync/files/missing`

Needs: **device**

Which files the server lacks, of up to 1000 hashes. `max_size` is the size in bytes of the largest file that it takes. A device should not send a larger one: it leaves that file, tells its owner, and sends the note without it.

Each hash comes back once at most, also if it was asked twice. A file that the server has stays there for at least 23 hours after this answer, even if no note uses it yet.

```http
POST /api/v2/sync/files/missing
Authorization: Bearer $DEVICE_TOKEN

{"hashes": ["$HASH", "18f285592896ec8ead1b69d90ee4080300ba8dc31665a6ad97550c8f81b15502"]}
```

```json
{
  "data": [
    "18f285592896ec8ead1b69d90ee4080300ba8dc31665a6ad97550c8f81b15502"
  ],
  "max_size": 104857600
}
```

### `POST /api/v2/sync/files`

Needs: **device**

Sends one file. The body is **one line of JSON, and the content directly after the end of that line**, byte for byte. The line has at most 32 KB. `Content-Type` does not matter.

- `hash` is the SHA-256 of the content in small hexadecimal letters, and `size` its number of bytes. If one of them does not fit the content, the file is refused with `invalid`, and nothing of it is kept.
- `name` and `media_type` are those that the owner sees.
- `agent_name` and `agent_media_type` are what an agent gave with the same content on the device, or null. Agents see these, because the name that the owner gave can tell of a hidden note.

**No agent sees the file until a note that it can read names it.** A file that the server has already is not stored again, and keeps its names there. A file that was cut or came too slowly leaves nothing behind: send it again from its start.

| `error` | What the device does |
|---|---|
| `over_limit` | Leaves this file, and tells its owner. The server can be started with a higher `--max-upload` later, so ask for `max_size` in each round. The answer can come before the content is read, and then the connection ends |
| `invalid` | Leaves this file, and tells its owner. The content on the device is damaged, or was changed on the way |
| `disk_full` | Tries again in a later round. The server keeps 1.25 GB free, more than for notes, so files never take the room that notes and hiding need |
| `usage` | If the body ended too early, or did not arrive in time: tries again in a later round. All of a file must arrive within an hour, and no pause may be longer than 30 seconds. So a large file can be too much for a slow line: wait longer after each try, and tell the owner |
| `stopped` | The same. The server stopped, or the time was over |

```http
POST /api/v2/sync/files
Authorization: Bearer $DEVICE_TOKEN

{"hash": "18f285592896ec8ead1b69d90ee4080300ba8dc31665a6ad97550c8f81b15502", "size": 5, "name": "bark.txt", "media_type": "text/plain", "agent_name": null, "agent_media_type": null}
Brown
```

```json
{
  "hash": "18f285592896ec8ead1b69d90ee4080300ba8dc31665a6ad97550c8f81b15502",
  "name": "bark.txt",
  "media_type": "text/plain",
  "size": 5,
  "link": "[bark.txt](attachment:18f285592896ec8ead1b69d90ee4080300ba8dc31665a6ad97550c8f81b15502)"
}
```

### `GET /api/v2/sync/files/{hash}`

Needs: **device**

Gets one file, in the form in which it is sent: a line of JSON, then the content. `Content-Length` counts both. **Compare the content with the hash before you use it.** If the file on the server is damaged, the answer is `damaged`, or the connection ends before the last piece.

A file that the server lacks too gets `content_missing` or `not_found`. A text can name a file that nobody has, so this can last for ever.

```http
GET /api/v2/sync/files/$HASH
Authorization: Bearer $DEVICE_TOKEN
```

```html
{"hash":"3346fc6a1ee910aa7326664785f916a981588580bbe314ffffecef74e2223816","size":6,"name":"leaf.txt","media_type":"text/plain","agent_name":null,"agent_media_type":null}
Green
```
