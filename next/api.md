# The HTTP API of `knoten serve`

`knoten serve` answers the calls below. [server.md](server.md) tells how to start it and how to put it on the internet. The JSON is the same as that of the command line with `--json`: see [commands.md](commands.md).

## Asking

- **An agent** sends its token with each request: `Authorization: Bearer knoten_…`. `knoten token create NAME --access read` makes one. A token in an address is refused.
- **The owner** has a session cookie from the login. A change with the cookie also needs the header `Origin` or `Sec-Fetch-Site`, which browsers send by themselves.
- If a request has both, only the token counts.
- `Host` must be the name of the server. Changes that come from other web sites are refused. Reading is not, but browsers send no cookie with such a request, or do not show the answer to the other site.
- A body is JSON with `Content-Type: application/json`, except for an uploaded file. An unknown field and an unknown parameter are errors.

Each call says what it needs: **nobody** (no login), **read**, **append**, **write** or **owner**. Each one includes those before it. No token is ever the owner. A hidden note does not exist for an agent, and the answers never tell that there is one.

## Answers

- A change answers with the note without its body, and `changed`. It is false if the note was already like that.
- A list is `{"data": [...], "total": n}`, with `total` on all pages. Notes in lists have no body.
- Dates are in UTC. An id stays for good. `revision` changes with each change of the note.
- **Following links and searching take turns.** These are the calls for the links, the backlinks and the graph of a note, the search, `unresolved`, `duplicates`, `tags`, and the list with `title`. One of them runs at a time for all agents together, and one for the owner. A request waits up to 30 seconds for its turn, and then gets `in_use`. The work itself is given up after 5 seconds with `too_slow`, never with a part of the answer.
- Notes over 1 MB are read and saved one at a time, so these requests can wait for each other.

An error has a status other than 2xx, and says more in `error`, `message` and sometimes other fields:

```json
{"current_revision": "06F3X2J9Q8W7V6T5S4R3P2N1M0", "error": "conflict", "id": "0f8fad5b-d9cb-469f-a165-70867728950e", "message": "the note has changed since the revision that this edit started from"}
```

| Status | `error` | Meaning |
|---|---|---|
| 400 | `usage` | The request is wrong: an address, a parameter, a header or a missing field |
| 400 | `invalid` | A title, a kind, a text, properties, a file name, an id or a token cannot be used |
| 401 | `unauthorized` | A login or a token is needed, or the one given is not accepted |
| 403 | `forbidden` | The token does not allow that, or the request comes from another web site |
| 404 | `not_found` | There is no such note, revision, attachment, session, token or call |
| 409 | `conflict` | The note has changed since `from` |
| 409 | `title_taken` | Another note has this title: `taken_by` is its id |
| 409 | `in_trash` | The note must be restored first |
| 409 | `not_in_trash` | Only a note in the trash can be restored or purged |
| 409 | `exists` | A token has or had this name |
| 413 | `over_limit` | A note, a name, a request or a file is too large |
| 429 | `too_many_attempts` | Too many wrong passwords or tokens. Wait for the seconds in `Retry-After` |
| 500 | `damaged` | The database or an attachment is damaged. The owner can run `knoten check` |
| 500 | `system` | Anything else |
| 503 | `in_use` | Another program or request holds what this one needs. Try again in a moment |
| 503 | `too_slow` | Finding the answer takes too long, for example because many notes share their aliases. Ask for less, such as a smaller `depth`. The same request will probably fail again |
| 503 | `stopped` | The request took too long, or the server stops. A change may have been saved: look before you repeat it |
| 503 | `newer_version` | A newer knoten has changed the database. Update the server |

A request with too large headers gets 431 without JSON.

## Calls

In the examples, `$NOTE` stands for the id of a note, `$REVISION` for its revision, `$EARLIER` for an earlier one, `$TRASHED` for the id of a note in the trash, `$HASH` for the hash of an attachment and `$SESSION` for the id of a session. Headers for the login are left out.

## Without a login

### The web pages

These addresses are for browsers. A page holds no notes: its script asks for them with the calls below. If the program was built without the pages, the answer says so. What follows `?` in the address of a page is only for its script.

`GET` for any other address gives the same page with the status `404`, and the page says that there is nothing. Below `/api/`, `/assets/`, `/static/` and `/healthz`, and for every other method, an unknown address gives the error `not_found`.

| Address | What it is |
|---|---|
| `GET /` | The list of notes and the search |
| `GET /notes/{id}` | A note |
| `GET /notes/{id}/history` | The history of a note |
| `GET /notes/{id}/graph` | The notes around a note |
| `GET /inbox` | The inbox |
| `GET /trash` | The trash |
| `GET /settings` | The settings |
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

### `POST /api/v1/login`

Needs: **nobody**

Logs the owner in with the password, and sets the session cookie. If no password is set, the answer is the same as for a wrong one, and takes as long.

```http
POST /api/v1/login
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

## Who and how much

### `GET /api/v1/me`

Needs: **read**

Who is asking. `agent` is null for the owner. `expires` is the end of the session or the token, or null.

```http
GET /api/v1/me
```

```json
{"agent": null, "access": "owner", "expires": "2027-01-02T05:40:38.777Z"}
```

### `GET /api/v1/limits`

Needs: **read**

The limits of notes and requests, in bytes or in numbers.

```http
GET /api/v1/limits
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

### `GET /api/v1/notes`

Needs: **read**

The notes, the latest change first. `kind` and `tag` choose some of them. `limit` (50, at most 200) and `offset` choose the page. With `title` alone, it finds the one note with this title or alias. If there is none, the error has `close_titles`, and `in_trash` if there is one in the trash.

```http
GET /api/v1/notes?kind=topic&limit=1
```

```json
{
  "data": [
    {
      "id": "01a2b0dd-88cd-720a-887e-0e38af9330d6",
      "title": "Tree",
      "kind": "topic",
      "hidden": false,
      "created": "2026-12-26T05:40:38.221Z",
      "updated": "2026-12-26T05:40:38.227Z",
      "deleted": null
    }
  ],
  "total": 1
}
```

### `POST /api/v1/notes`

Needs: **append**

Makes a note. Only `title` is needed. The others are `kind`, `body`, `aliases`, `properties` and, for the owner, `hidden`. The answer leaves the body out.

```http
POST /api/v1/notes
Content-Type: application/json

{"title": "Bark", "body": "Part of a [[Tree]].", "properties": {"height": 2}}
```

```json
{
  "id": "01a2b0dd-85f2-7f7b-8ff1-72268425f15e",
  "title": "Bark",
  "kind": "note",
  "hidden": false,
  "created": "2026-12-26T05:40:37.490Z",
  "updated": "2026-12-26T05:40:37.490Z",
  "deleted": null,
  "revision": "3T46WJCNDR7QI42EXGYVDY4SWK",
  "changed": true
}
```

### `GET /api/v1/resolve`

Needs: **read**

Where a link with this `title` leads: to the note with this title or alias. `note` is null if that is nowhere, also for a title that no note can have. This is quicker than the list with `title`, and looks for no similar titles.

```http
GET /api/v1/resolve?title=trees
```

```json
{
  "note": {
    "id": "01a2b0dd-88cd-720a-887e-0e38af9330d6",
    "title": "Tree",
    "kind": "topic",
    "hidden": false,
    "created": "2026-12-26T05:40:38.221Z",
    "updated": "2026-12-26T05:40:38.227Z",
    "deleted": null
  }
}
```

### `GET /api/v1/notes/{id}`

Needs: **read**

A note in full, also from the trash.

```http
GET /api/v1/notes/$NOTE
```

```json
{
  "id": "01a2b0dd-8b52-7b98-9fa2-5ddfee8c82b4",
  "title": "Tree",
  "kind": "topic",
  "hidden": false,
  "created": "2026-12-26T05:40:38.866Z",
  "updated": "2026-12-26T05:40:38.873Z",
  "deleted": null,
  "revision": "UMXX6QCMDWG6VIN47LY3DPPCFV",
  "body": "See [[Leaf|leaves]] and [[Root]]. #wood",
  "aliases": [
    "Trees"
  ],
  "properties": {}
}
```

### `PATCH /api/v1/notes/{id}`

Needs: **write**

Changes a note. `from` is needed: the revision that you read. If the note has changed since, nothing is saved, and the error `conflict` has the `current_revision`. The other fields are `title`, `kind`, `body`, `aliases`, `properties`, `set_properties`, `unset_properties` and, for the owner, `hidden`. What you leave out stays as it is.

If nothing differs, the note keeps its revision, and `changed` is false.

**`new_revision` is for a program that must know whether a change without an answer was saved.** Only the owner can send it. It holds the id that the new revision gets: 26 characters from `A` to `Z` and `2` to `7`, made with a safe random generator.

- The change then always makes a revision, even if nothing differs. `changed` is true, and the history shows a version without differences.
- If the answer is lost, read the note, then ask for the revision with this id. If it is there, the change was saved. If it is not there, and the note has another revision than `from`, the change can never be saved any more.
- After any new revision, an earlier request that is still on its way no longer fits its `from`, and gets `conflict`. The same request sent twice is answered with the note, or with `conflict` if the note is not like that any more.
- An id that a revision of any note has, or one in another form, is `invalid`.

```http
PATCH /api/v1/notes/$NOTE
Content-Type: application/json

{"from": "$REVISION", "title": "Oak", "set_properties": {"height": 20}}
```

```json
{
  "id": "01a2b0dd-8be5-7ca7-a95e-e31c779c61c6",
  "title": "Oak",
  "kind": "topic",
  "hidden": false,
  "created": "2026-12-26T05:40:39.013Z",
  "updated": "2026-12-26T05:40:39.077Z",
  "deleted": null,
  "revision": "IQCXKAHF5MHEB4T7WSKVQULJR7",
  "changed": true
}
```

### `POST /api/v1/notes/{id}/append`

Needs: **append**

Adds a text at the end of a note. This needs no revision, because it cannot lose anything.

```http
POST /api/v1/notes/$NOTE/append
Content-Type: application/json

{"body": "It grows slowly."}
```

```json
{
  "id": "01a2b0dd-752b-7170-99a0-a660e6d807a5",
  "title": "Tree",
  "kind": "topic",
  "hidden": false,
  "created": "2026-12-26T05:40:33.195Z",
  "updated": "2026-12-26T05:40:33.274Z",
  "deleted": null,
  "revision": "VSGVCOXN3ZO7BCUAXCX6T4HTH2",
  "changed": true
}
```

### `DELETE /api/v1/notes/{id}`

Needs: **write**

Moves a note to the trash. With `from`, only if it is still at this revision.

```http
DELETE /api/v1/notes/$NOTE?from=$REVISION
```

```json
{
  "id": "01a2b0dd-8c7d-7360-b18c-2c56bf87bb9d",
  "title": "Tree",
  "kind": "topic",
  "hidden": false,
  "created": "2026-12-26T05:40:39.165Z",
  "updated": "2026-12-26T05:40:39.224Z",
  "deleted": "2026-12-26T05:40:39.224Z",
  "revision": "XA4QYDLPRB7LC3PUW5WDQDR5DC",
  "changed": true
}
```

### `POST /api/v1/notes/{id}/restore`

Needs: **write**

Takes a note out of the trash. `title` gives it another title, if its own is taken now. `from` is as for deleting. Both can be left out, and the body too.

```http
POST /api/v1/notes/$TRASHED/restore
Content-Type: application/json

{"title": "Old tree"}
```

```json
{
  "id": "01a2b0dd-8d24-7b19-9dff-444cea55c948",
  "title": "Old tree",
  "kind": "part",
  "hidden": false,
  "created": "2026-12-26T05:40:39.332Z",
  "updated": "2026-12-26T05:40:39.366Z",
  "deleted": null,
  "revision": "FIE2AEOZDGCUJYDCXD6EXQ2RYQ",
  "changed": true
}
```

### `POST /api/v1/notes/{id}/revert`

Needs: **write**

Gives a note the content of one of its earlier revisions, as a new revision. `from` is as for deleting.

```http
POST /api/v1/notes/$NOTE/revert
Content-Type: application/json

{"revision": "$EARLIER"}
```

```json
{
  "id": "01a2b0dd-809a-799e-9bca-f38cf84482a8",
  "title": "Tree",
  "kind": "topic",
  "hidden": false,
  "created": "2026-12-26T05:40:36.122Z",
  "updated": "2026-12-26T05:40:36.179Z",
  "deleted": null,
  "revision": "T7PNT2US7CMUQA3N4UFKRB4D7V",
  "changed": true
}
```

### `POST /api/v1/notes/{id}/hide`

Needs: **owner**

Hides a note from every agent. `from` is as for deleting.

```http
POST /api/v1/notes/$NOTE/hide
```

```json
{
  "id": "01a2b0dd-8648-7313-83d3-3652ad771f5a",
  "title": "Tree",
  "kind": "topic",
  "hidden": true,
  "created": "2026-12-26T05:40:37.576Z",
  "updated": "2026-12-26T05:40:37.634Z",
  "deleted": null,
  "revision": "SOWTCF3NDJ6GDRGBEOXXTJ5JLV",
  "changed": true
}
```

### `POST /api/v1/notes/{id}/unhide`

Needs: **owner**

Lets agents see a note again.

```http
POST /api/v1/notes/$NOTE/unhide
```

```json
{
  "id": "01a2b0dd-7d48-71ab-abc7-ffacbf45f007",
  "title": "Tree",
  "kind": "topic",
  "hidden": false,
  "created": "2026-12-26T05:40:35.272Z",
  "updated": "2026-12-26T05:40:35.285Z",
  "deleted": null,
  "revision": "OLA3KHDV2QYAHG2BF5KTPVKRW2",
  "changed": false
}
```

### `POST /api/v1/notes/{id}/purge`

Needs: **owner**

Removes a note in the trash for good, with its history. `from` is as for deleting.

```http
POST /api/v1/notes/$TRASHED/purge
```

```json
{"purged_id": "01a2b0dd-7938-7da5-874d-9a2680c8b7c0"}
```

## Finding

### `GET /api/v1/search`

Needs: **read**

Searches titles, aliases and texts for `q`. `kind` and `tag` are as in the list of notes. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v1/search?q=leaves
```

```json
{
  "data": [
    {
      "id": "01a2b0dd-8128-759d-8002-a67b5f32e519",
      "title": "Tree",
      "kind": "topic",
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

### `GET /api/v1/notes/{id}/links`

Needs: **read**

The links in a note, in their order. `note` is null if a link leads nowhere. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v1/notes/$NOTE/links?limit=1&offset=1
```

```json
{"data": [{"target": "Root", "heading": "", "text": "", "note": null}], "total": 2}
```

### `GET /api/v1/notes/{id}/backlinks`

Needs: **read**

The notes that link to a note. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v1/notes/$NOTE/backlinks
```

```json
{"data": [], "total": 0}
```

### `GET /api/v1/notes/{id}/graph`

Needs: **read**

The notes around a note, and the links between them. `depth` is from 0 to 5, and 1 if left out. `direction` is `both`, `out` or `in`.

An answer has at most 300 notes, the nearest ones, and at most 2,000 links. `more_nodes` and `more_edges` tell that notes, or links between these notes, are left out. Each note keeps the link by which it was found.

```http
GET /api/v1/notes/$NOTE/graph?depth=1&direction=out
```

```json
{
  "nodes": [
    {
      "id": "01a2b0dd-86d7-7d59-a5da-4e4dcdcf01a0",
      "title": "Tree",
      "kind": "topic",
      "hidden": false,
      "created": "2026-12-26T05:40:37.719Z",
      "updated": "2026-12-26T05:40:37.725Z",
      "deleted": null,
      "distance": 0
    },
    {
      "id": "01a2b0dd-86e1-7f91-9142-70edf5f069f4",
      "title": "Leaf",
      "kind": "part",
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

### `GET /api/v1/tags`

Needs: **read**

The tags, and how many notes have each. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v1/tags
```

```json
{"data": [{"tag": "inbox", "notes": 1}, {"tag": "wood", "notes": 1}], "total": 2}
```

### `GET /api/v1/kinds`

Needs: **read**

The kinds, and how many notes have each. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v1/kinds
```

```json
{
  "data": [
    {
      "kind": "fleeting",
      "notes": 1
    },
    {
      "kind": "part",
      "notes": 3
    },
    {
      "kind": "topic",
      "notes": 1
    }
  ],
  "total": 3
}
```

### `GET /api/v1/unresolved`

Needs: **read**

The links that lead to no note. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v1/unresolved
```

```json
{
  "data": [
    {
      "target": "Root",
      "from": {
        "id": "01a2b0dd-7e8d-7359-ad05-e3e7456db011",
        "title": "Tree",
        "kind": "topic",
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

### `GET /api/v1/duplicates`

Needs: **read**

Groups of notes with one title. This happens when an agent takes the title of a hidden note. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v1/duplicates
```

```json
{
  "data": [
    {
      "notes": [
        {
          "id": "01a2b0dd-7ae9-76e9-9ac4-9d0696b4dea0",
          "title": "Twin",
          "kind": "part",
          "hidden": true,
          "created": "2026-12-26T05:40:34.665Z",
          "updated": "2026-12-26T05:40:34.665Z",
          "deleted": null
        },
        {
          "id": "01a2b0dd-7aef-73a7-b3f0-9da5e5021a3f",
          "title": "Twin",
          "kind": "part",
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

### `GET /api/v1/trash`

Needs: **read**

The notes in the trash. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v1/trash
```

```json
{
  "data": [
    {
      "id": "01a2b0dd-8db2-7b3e-bb8b-6c3ba06f1433",
      "title": "Old",
      "kind": "part",
      "hidden": false,
      "created": "2026-12-26T05:40:39.474Z",
      "updated": "2026-12-26T05:40:39.479Z",
      "deleted": "2026-12-26T05:40:39.479Z"
    }
  ],
  "total": 1
}
```

## History

### `GET /api/v1/notes/{id}/revisions`

Needs: **read**

The history of a note, the latest first. `author` is null for an agent, which is never told. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v1/notes/$NOTE/revisions?limit=1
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

### `GET /api/v1/revisions/{revision}`

Needs: **read**

A note as it was at a revision.

```http
GET /api/v1/revisions/$EARLIER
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
  "kind": "topic",
  "body": "See [[Leaf]].",
  "aliases": [
    "Trees"
  ],
  "properties": {}
}
```

## Capture

### `GET /api/v1/inbox`

Needs: **read**

The notes to sort later. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v1/inbox
```

```json
{
  "data": [
    {
      "id": "01a2b0dd-762b-7cc4-9026-c89663c17139",
      "title": "2026-12-26 0640 inbox look-at-the-oak",
      "kind": "fleeting",
      "hidden": false,
      "created": "2026-12-26T05:40:33.451Z",
      "updated": "2026-12-26T05:40:33.451Z",
      "deleted": null
    }
  ],
  "total": 1
}
```

### `POST /api/v1/inbox`

Needs: **append**

Keeps a text or a web address as a note to sort later, with a title made of the date and its first words.

**With `id`, the same request can be sent again when its answer was lost.** Only the owner can send it. It is the id that the note gets: a UUID of version 7 in lowercase, made with a safe random generator. If the note is there already and was made from the same text, the answer is the note as it is now, and `changed` is false. If another note has the id, also in the trash, or if the id has another form, the error is `invalid`. A note that was removed for good leaves nothing behind, so the request makes it again.

```http
POST /api/v1/inbox
Content-Type: application/json

{"text": "https://example.org/trees"}
```

```json
{
  "id": "01a2b0dd-8990-705f-a009-c99be7d7950f",
  "title": "2026-12-26 0640 inbox example-org-trees",
  "kind": "fleeting",
  "hidden": false,
  "created": "2026-12-26T05:40:38.416Z",
  "updated": "2026-12-26T05:40:38.416Z",
  "deleted": null,
  "revision": "DMRHFVN2SNDOKZIQU2FCX3CLXT",
  "changed": true
}
```

## Attachments

### `POST /api/v1/attachments`

Needs: **append**

Stores a file: a form with one part named `file`, as browsers and `curl --form file=@leaf.txt` send it. `link` is what to write in a note. A file that no note uses is removed when the owner cleans up, after a day at the earliest. The same content is stored once, and keeps its first name.

```http
POST /api/v1/attachments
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

### `GET /api/v1/attachments/{hash}`

Needs: **read**

What is known about a file. An agent gets 404 for a file that only the owner uploaded, until a note that it can read has the link to it.

```http
GET /api/v1/attachments/$HASH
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

### `GET /api/v1/attachments/{hash}/content`

Needs: **read**

The file itself. An agent gets 404 for the same files as above. PNG, JPEG, GIF, WebP and PDF have their type. Every other file is sent as a download of unknown type, because it could be a page with scripts. If the stored file is damaged, the connection is cut before the end.

```http
GET /api/v1/attachments/$HASH/content
```

```html
Green
```

### `POST /api/v1/attachments/clean`

Needs: **owner**

Removes the files that no note and no revision has used for a day.

```http
POST /api/v1/attachments/clean
```

```json
{"removed": 0}
```

## Owner

### `GET /api/v1/status`

Needs: **owner**

What is in the database.

```http
GET /api/v1/status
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

### `GET /api/v1/check`

Needs: **owner**

Reads everything and reports damage. This can take minutes, and only one check runs at a time.

```http
GET /api/v1/check
```

```json
{"ok": true, "data": [], "total": 0}
```

### `GET /api/v1/sessions`

Needs: **owner**

The logins that have not ended. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v1/sessions?limit=1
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

### `DELETE /api/v1/sessions`

Needs: **owner**

Ends every session, also this one.

```http
DELETE /api/v1/sessions
```

```json
{"ended": true}
```

### `DELETE /api/v1/sessions/{session}`

Needs: **owner**

Ends one session, by its `id`.

```http
DELETE /api/v1/sessions/$SESSION
```

```json
{"ended": true}
```

### `GET /api/v1/tokens`

Needs: **owner**

The tokens of agents, also revoked ones, without their secret. `limit` (50, at most 200) and `offset` choose the page.

```http
GET /api/v1/tokens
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

### `POST /api/v1/tokens`

Needs: **owner**

Makes a token. `access` is `read`, `append` or `write`. `expires` can be left out. `token` is only shown in this answer.

```http
POST /api/v1/tokens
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

### `POST /api/v1/tokens/revoke`

Needs: **owner**

Makes a token useless for good. Its name cannot be used again.

```http
POST /api/v1/tokens/revoke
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
