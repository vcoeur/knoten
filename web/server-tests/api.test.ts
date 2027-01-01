import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { afterAll, beforeAll, describe, expect, it, vi } from "vitest";
import { ApiError, api } from "../src/api/client";
import { NoteEditing } from "../src/notes/editing";
import { newNoteId } from "../src/notes/newIds";
import type { UnsavedStore } from "../src/notes/unsaved";
import { TestDevice } from "./device";
import { pairDevice, password, type RunningKnoten, startKnoten } from "./knoten";

const noStore: UnsavedStore = { put: async () => {}, remove: async () => {}, all: async () => [] };

// Every kind of line end and sign that an editor or a form likes to change.
const difficultBody =
  '\uFEFF# Oak\r\nmixed\nlone\rtabs\t\tand spaces  \r\n\r\n\u2028\u2029\u00a0é e\u0301 😀 [[Leaf]] #wood\n\n\n- [ ] a\r\n\\ "quoted"   ';

describe.each([
  ["encrypted", true],
  ["plain", false],
])("the calls of the pages, with a database that is %s", (_name, isEncrypted) => {
  let knoten: RunningKnoten;
  let cookie = "";
  let lastAnswer = "";
  const answers: [type: string, json: string][] = [];

  /** Runs a call, and keeps the answer of the server for the comparison with the type. */
  async function recorded<Answer>(type: string, call: Promise<Answer>): Promise<Answer> {
    const answer = await call;
    answers.push([type, lastAnswer]);
    return answer;
  }

  beforeAll(async () => {
    knoten = await startKnoten({ isEncrypted });
    const realFetch = globalThis.fetch;
    // Does what a browser does by itself.
    vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
      const headers = { ...(init.headers as Record<string, string>), Origin: knoten.url, Cookie: cookie };
      const response = await realFetch(knoten.url + path, { ...init, headers });
      cookie = response.headers.get("Set-Cookie")?.split(";")[0] ?? cookie;
      lastAnswer = await response.clone().text();
      return response;
    });
  });
  afterAll(async () => {
    vi.unstubAllGlobals();
    await knoten?.stop();
  });

  it("answers as documents.ts says", async () => {
    expect(await api.isLoggedIn()).toBe(false);
    answers.push(["ErrorDocument", lastAnswer]);
    await recorded("Session", api.logIn(password));
    await recorded("Caller", api.me());
    await recorded("Limits", api.limits());
    await recorded("Status", api.status());
    expect(await recorded("SyncState", api.connection())).toMatchObject({ state: "not_connected", connection: null });
    const unconnected = { state: "not_connected", syncing: false };
    expect(await recorded("SyncState", api.syncNow())).toMatchObject(unconnected);
    expect(await recorded("Presence", api.pageIsHere("a page"))).toEqual({ here: true });

    const file = await recorded("Attachment", api.upload(new File(["Green\n"], "leaf.txt", { type: "text/plain" })));
    await recorded("Attachment", api.attachment(file.hash));
    expect(await api.attachment("0".repeat(64))).toBe(null);
    const leaf = await recorded(
      "SavedNote",
      api.create({ title: "Leaf", kind: "entity", properties: [["type", '"topic"']], body: file.link }),
    );
    const { id, revision } = await api.create({
      title: "Tree",
      kind: "entity",
      body: "See [[Leaf|leaves]] and [[Root#top]]. #wood",
      aliases: ["Trees"],
      properties: [
        ["height", "1.50"],
        ["type", '"topic"'],
      ],
    });
    await recorded("SavedNote", api.capture("Look at the oak", newNoteId()));

    const tree = await recorded("NoteDocument", api.read(id));
    expect(tree.content.properties).toEqual([
      ["height", "1.50"],
      ["type", '"topic"'],
    ]);
    await recorded("Page<NoteSummary>", api.list({ kind: "entity", limit: 1 }));
    await api.change(leaf.id, leaf.revision, { body: `${file.link}\n` }); // The last changed is not the last added.
    const titles = ({ data }: { data: { title: string }[] }) => data.map(({ title }) => title);
    const created = await recorded("Page<NoteSummary>", api.list({ order: "created", kind: "entity", limit: 10 }));
    expect(titles(created)).toEqual(["Tree", "Leaf"]);
    expect((await recorded("Page<NoteSummary>", api.consulted(0, 10))).total).toBe(0);
    expect(await recorded("Consulted", api.consult(id))).toEqual({ consulted: true });
    for (const opened of [leaf.id, id, leaf.id]) await api.consult(opened);
    expect(titles(await recorded("Page<NoteSummary>", api.consulted(0, 10)))).toEqual(["Leaf", "Tree"]);
    await recorded("Page<SearchResult>", api.search("leaves", { limit: 10 }));
    await recorded("Page<NoteLink>", api.links(id, 0));
    expect((await recorded("Page<NoteSummary>", api.backlinks(leaf.id, 0))).total).toBe(1);
    await recorded("Graph", api.graph(id, 1));
    await recorded("Page<KindCount>", api.kinds());
    await recorded("Page<TagCount>", api.tags(0));
    await recorded("Page<NoteSummary>", api.inbox(0, 10));
    expect((await recorded("ResolvedTitle", api.resolve("trees")))?.id).toBe(id);
    expect(await recorded("ResolvedTitle", api.resolve("no such [[title"))).toBe(null);

    const changed = await recorded("SavedNote", api.change(id, revision, { kind: "inbox" }));
    await expect(api.change(id, revision, { kind: "entity" })).rejects.toMatchObject({ kind: "conflict" });
    answers.push(["ErrorDocument", lastAnswer]);
    await expect(api.create({ title: "Page", kind: "note" })).rejects.toMatchObject({
      document: { problems: [{ property: "type", reason: "missing", value: "" }] },
    });
    answers.push(["ErrorDocument", lastAnswer]);
    await expect(api.create({ title: "tree" })).rejects.toMatchObject({ document: { taken_by: id } });
    answers.push(["ErrorDocument", lastAnswer]);
    await recorded("Page<RevisionSummary>", api.revisions(id, 0));
    await recorded("RevisionDocument", api.revision(revision));
    const reverted = await recorded("SavedNote", api.revert(id, revision, changed.revision));
    const deleted = await recorded("SavedNote", api.remove(id, reverted.revision));
    await recorded("Page<TrashedSummary>", api.trash(0, 10));
    const restored = await recorded("SavedNote", api.restore(id, { from: deleted.revision, title: "Old tree" }));
    await api.remove(id, restored.revision);
    await recorded("PurgedNote", api.purge(id));

    await recorded("NewToken", api.createToken({ name: "reader", access: "read", expires: "2099-01-31T00:00:00Z" }));
    await recorded("Page<Token>", api.tokens());
    await recorded("Token", api.revokeToken("reader"));
    const { code } = await recorded("PairingCode", api.createPairingCode());
    const paired = await pairDevice(knoten.url, code, "laptop");
    expect((await recorded("Page<Device>", api.devices())).data).toMatchObject([{ id: paired.id, removed: null }]);
    const device = new TestDevice(knoten.url, paired.token, "laptop");
    const separate = await device.sendConflict(leaf.id, { title: "Leaf", body: "Red" });
    expect(await recorded("Page<OpenConflict>", api.conflicts(0, 1, leaf.id))).toMatchObject({
      data: [{ conflict: { id: separate.id }, first: { id: leaf.id } }],
      total: 1,
    });
    const { summary, revision: last } = await api.read(leaf.id);
    await api.purge(leaf.id, (await api.remove(summary.id, last)).revision);
    expect((await recorded("Page<OpenConflict>", api.conflicts(0, 50))).data[0]?.first).toBe(null);
    expect((await recorded("Device", api.removeDevice(paired.id))).removed).not.toBe(null);
    await api.create({ title: "Bark", kind: "entity", properties: [["type", '"topic"']] });
    const schema = await recorded("Schema", api.schema());
    const withUrl = { ...schema, today: null };
    for (const { types } of withUrl.kinds)
      for (const type of types) if (type.type === "topic") Object.assign(type, { requires: ["url"], suggests: [] });
    const check = await recorded("SchemaCheck", api.checkSchema(withUrl, 0, 10));
    expect(check).toMatchObject({ problems: [], data: [{ title: "Bark" }], total: 1 });
    await recorded("SavedSchema", api.saveSchema(schema.revision, withUrl));
    expect((await recorded("Page<Misfit>", api.misfits(0, 10))).data[0].problems).toMatchObject([
      { property: "url", reason: "missing" },
    ]);
    const { revision: second, today } = await recorded("Schema", api.schema());
    expect(today).toBe(null);
    await expect(api.today("2027-01-02")).rejects.toMatchObject({ kind: "invalid" });
    await recorded("RenamedInSchema", api.renameInSchema("type", second, "topic", "theme"));
    await expect(api.saveSchema(second, schema)).rejects.toMatchObject({ kind: "conflict" });
    const { data: schemas } = await recorded("Page<RevisionSummary>", api.schemaRevisions(0));
    expect(schemas).toHaveLength(3);
    const first = await recorded("SchemaRevision", api.schemaRevision(schemas[2].revision));
    await api.saveSchema((await api.schema()).revision, { ...first.schema, kinds: (await api.schema()).kinds });
    const day = await recorded("SavedNote", api.today("2027-01-02"));
    expect((await api.today("2027-01-02")).id).toBe(day.id);

    await recorded("Health", api.check(new AbortController().signal));
    await recorded("Page<Session>", api.sessions());

    // TypeScript refuses a literal that lacks a field of its type, and also one that has another field.
    const folder = mkdtempSync(join(tmpdir(), "knoten-web-types-"));
    try {
      const types = JSON.stringify(resolve(import.meta.dirname, "../src/api/documents.ts"));
      const lines = answers.map(([type, json], position) => {
        const named = type.replace(/\w+/g, (name) => `D.${name}`);
        return `export const answer${position}: ${named} = ${json};`;
      });
      writeFileSync(join(folder, "answers.ts"), `import type * as D from ${types};\n${lines.join("\n")}\n`);
      const compiler = resolve(import.meta.dirname, "../node_modules/.bin/tsc");
      const options = ["--noEmit", "--strict", "--ignoreConfig", "--allowImportingTsExtensions", "--module", "esnext"];
      let mistakes = "";
      try {
        execFileSync(compiler, [...options, join(folder, "answers.ts")], { encoding: "utf8", stdio: "pipe" });
      } catch (error) {
        mistakes = (error as { stdout: string }).stdout;
      }
      expect(mistakes).toBe("");
    } finally {
      rmSync(folder, { recursive: true });
    }
  });

  it("keeps every byte of a note", async () => {
    const { id } = await api.create({
      title: "Difficult",
      body: difficultBody,
      properties: [["big", "12345678901234567890"]],
    });
    const loaded = await api.read(id);
    expect(loaded.content.body).toBe(difficultBody);
    const editing = new NoteEditing(id, loaded, api, noStore, "tab");
    expect(await editing.save()).toBe(true);
    expect((await api.revisions(id, 0)).total).toBe(1);

    editing.edit({ body: `${difficultBody}x`, title: "Very difficult" });
    expect(await editing.save()).toBe(true);
    const saved = await api.read(id);
    expect(saved.content).toEqual(editing.view.draft);
    expect(saved.content.body).toBe(`${difficultBody}x`);
    expect(saved.content.aliases).toEqual(["Difficult"]);
    expect(saved.content.properties).toEqual([["big", "12345678901234567890"]]);
  });

  it("finds a conflict, and puts the changes on top when the user says so", async () => {
    const { id } = await api.create({ title: "Shared", body: "one" });
    const [mine, theirs] = [await api.read(id), await api.read(id)].map(
      (loaded, position) => new NoteEditing(id, loaded, api, noStore, `tab${position}`),
    );
    theirs.edit({ body: "theirs", kind: "note", properties: [["type", '"idea"']] });
    expect(await theirs.save()).toBe(true);
    mine.edit({ body: "mine" });
    expect(await mine.save()).toBe(false);
    expect(mine.view.decision).toMatchObject({ kind: "conflict", theirs: { content: { body: "theirs" } } });
    expect((await api.read(id)).content.body).toBe("theirs");
    expect(await mine.keepMine()).toBe(true);
    expect((await api.read(id)).content).toMatchObject({ body: "mine", kind: "note" });
  });

  it("knows a note that is gone", async () => {
    await expect(api.read("01a2b0dd-88cd-720a-887e-0e38af9330d6")).rejects.toSatisfy(
      (error) => error instanceof ApiError && error.kind === "not_found",
    );
  });
});
