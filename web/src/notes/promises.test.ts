import { beforeEach, describe, expect, it, vi } from "vitest";
import { Capture } from "./capture";
import { FakeServer, FakeStore, lose, refusal } from "./fakes";
import { OpenNotes } from "./openNotes";
import { type UnsavedText, withTimeLimit } from "./unsaved";

// No typed text is lost silently, and "saved" is said only of what the server has.

let server: FakeServer;
let store: FakeStore;
let notes: OpenNotes;

beforeEach(() => {
  vi.useFakeTimers();
  server = new FakeServer();
  store = new FakeStore();
  notes = new OpenNotes(server, store, "tab1", async () => (tab) => tab === "tab1");
});

const settle = () => vi.advanceTimersByTimeAsync(1000);

async function enter() {
  const note = await notes.open("oak");
  notes.enter(note);
  return note;
}

const leftText = (changes: UnsavedText["changes"], revision = "r1"): UnsavedText => ({
  key: "oak/old",
  noteId: "oak",
  tab: "old",
  title: "Oak",
  revision,
  changes,
  at: 1,
});

describe("a kept copy", () => {
  it("is not removed by the late answer for a note that the user has left and opened again", async () => {
    const first = await enter();
    first.edit({ title: "Big oak" });
    let answer = () => {};
    server.beforeRead = [
      () =>
        new Promise<void>((resolve) => {
          answer = resolve;
        }),
    ];
    notes.leave(first);
    await settle();
    const second = await enter();
    second.edit({ body: "typed later" });
    await settle();
    expect(store.bodies).toEqual(["typed later"]);
    answer();
    await settle();
    expect(second.view.isDirty).toBe(true);
    expect(store.bodies).toEqual(["typed later"]);
    expect(notes.unsavedKeys).not.toEqual([]);
  });

  it("is never shared by two open notes of one tab", async () => {
    const first = await enter();
    notes.leave(first);
    await settle();
    const second = await notes.open("oak");
    expect(second).not.toBe(first);
    notes.enter(first); // A page can still hold the earlier one.
    notes.enter(second);
    first.edit({ body: "one text" });
    second.edit({ body: "another text" });
    await settle();
    expect(store.bodies.sort()).toEqual(["another text", "one text"]);
    expect(notes.unsavedKeys.length).toBe(2);
    await first.takeTheirs();
    expect(store.bodies).toEqual(["another text"]);
  });

  it("left by another tab stays when keeping it here has failed", async () => {
    const left = leftText({ body: "rescued" });
    await store.put(left);
    const note = await enter();
    store.isFull = true;
    await note.takeUp(left);
    expect(note.view.draft.body).toBe("rescued");
    expect([...store.texts.keys()]).toEqual(["oak/old"]);
    const capture = new Capture({ capture: async () => {} }, store, "tab1");
    await capture.takeUp(left);
    expect(capture.view.text).toBe("rescued");
    expect([...store.texts.keys()]).toEqual(["oak/old"]);
  });

  it("holds what the user took back from a change in doubt", async () => {
    const note = await enter();
    note.edit({ body: "a secret" });
    server.after = [lose];
    server.beforeRead = [lose];
    await note.save();
    note.edit({ body: "one" });
    await settle();
    expect(store.bodies).toEqual(["one"]);
  });

  it("holds what the user takes back while a save is on its way", async () => {
    const note = await enter();
    note.edit({ body: "a secret" });
    server.after = [() => new Promise(() => {})];
    void note.save();
    await settle();
    note.edit({ body: "one" });
    await settle();
    expect(server.content.body).toBe("a secret");
    expect(store.bodies).toEqual(["one"]);
    expect(notes.unsavedKeys).not.toEqual([]);
  });
});

describe("a note in the trash", () => {
  async function bringBack() {
    server.deleted = true;
    server.revisionNumber++;
    const note = await enter();
    const left = leftText({ body: "rescued" });
    await store.put(left);
    await note.takeUp(left);
    return note;
  }

  it("keeps a text that was brought back when it is restored, and the decision about it", async () => {
    const note = await bringBack();
    await note.restore();
    expect(note.view.draft.body).toBe("rescued");
    expect(note.view.decision).toMatchObject({ kind: "conflict", theirs: { summary: { deleted: null } } });
    expect(notes.unsavedKeys).not.toEqual([]);
    note.edit({ title: "Oak 2" });
    await settle();
    expect(store.bodies).toEqual(["rescued"]);
    expect(await note.keepMine()).toBe(true);
    expect(server.content).toMatchObject({ body: "rescued", title: "Oak 2" });
  });

  it("is still named when it was restored, left, and could not be saved", async () => {
    const note = await bringBack();
    await note.restore();
    notes.leave(note);
    await settle();
    expect(notes.left).toEqual([note]);
    expect(await notes.open("oak")).toBe(note);
  });

  it("is restored although the answer was lost", async () => {
    server.deleted = true;
    const note = await enter();
    server.after = [lose];
    server.beforeRead = [lose];
    await expect(note.restore()).rejects.toThrow();
    await note.restore();
    expect(note.view).toMatchObject({ isDirty: false, base: { revision: "r2", summary: { deleted: null } } });
  });

  it("does not hide what someone else wrote before it went there", async () => {
    const note = await enter();
    note.edit({ body: "mine" });
    server.changeElsewhere({ body: "theirs" });
    server.deleted = true;
    await note.save();
    expect(await note.restoreAndSave()).toBe(false);
    expect(note.view.decision?.kind).toBe("conflict");
    expect(server.content.body).toBe("theirs");
  });
});

it("a note is read again without losing what is typed", async () => {
  const note = await enter();
  server.changeElsewhere({ body: "theirs" });
  await note.readAgain();
  expect(note.view).toMatchObject({ isDirty: false, draft: { body: "theirs" } });
  note.edit({ body: "mine" });
  server.changeElsewhere({ body: "theirs again" });
  await note.readAgain();
  expect(note.view).toMatchObject({ isDirty: true, draft: { body: "mine" }, decision: { kind: "conflict" } });
});

describe("saved", () => {
  it("is not said of a change that was taken back while the server may have it", async () => {
    const note = await enter();
    note.edit({ hidden: true });
    server.after = [lose];
    server.beforeRead = [lose];
    expect(await note.save()).toBe(false);
    note.edit({ hidden: false });
    expect(note.view.isDirty).toBe(true);
    expect(await note.save()).toBe(true);
    expect(server.content.hidden).toBe(false);
    expect(note.view.isDirty).toBe(false);
  });

  it("is not said after a second lost answer either", async () => {
    const note = await enter();
    note.edit({ hidden: true });
    server.before = [lose, lose];
    expect(await note.save()).toBe(false);
    note.edit({ hidden: false });
    expect(await note.save()).toBe(false);
    expect(note.view.isDirty).toBe(true);
    server.before = [() => server.arrivals[0]?.()]; // The first change arrives late.
    expect(await note.save()).toBe(true);
    expect(server.content.hidden).toBe(false);
  });

  it("is a decision of the user if someone else has written since the change in doubt", async () => {
    const note = await enter();
    note.edit({ body: "two", kind: "topic" });
    server.after = [lose];
    server.beforeRead = [lose];
    await note.save();
    note.edit({ body: "one", kind: "note" });
    server.changeElsewhere({ body: "theirs" });
    expect(await note.save()).toBe(false);
    expect(note.view).toMatchObject({ isDirty: true, decision: { kind: "conflict" } });
    expect(await note.keepMine()).toBe(true);
    expect(server.content).toMatchObject({ body: "one", kind: "note" });
  });

  it("needs no answer from a store that hangs", async () => {
    store.hangs = true;
    notes = new OpenNotes(server, withTimeLimit(store), "tab1", async () => () => true);
    const note = await enter();
    for (let count = 0; count < 100; count++) {
      note.edit({ body: `two ${count}` });
      await vi.advanceTimersByTimeAsync(500);
    }
    void note.save();
    await vi.advanceTimersByTimeAsync(5000);
    expect(server.content.body).toBe("two 99");
    expect(note.view.isDirty).toBe(false);
  });

  it("follows a refusal that the user has taken back", async () => {
    const note = await enter();
    note.edit({ title: "Taken" });
    server.before = [
      () => {
        throw refusal(409, "title_taken");
      },
    ];
    await note.save();
    expect(note.view.activity.step).toBe("failed");
    note.edit({ title: "Oak" });
    expect(note.view).toMatchObject({ isDirty: false, activity: { step: "idle" }, decision: null });
  });
});

describe("a property value that is not finished", () => {
  it("is kept, stops the saving, and is saved once it is finished", async () => {
    const note = await enter();
    note.edit({ properties: [["height", '{"a long": "text']] });
    await settle();
    expect((await store.all())[0]?.changes.setProperties).toEqual([["height", '{"a long": "text']]);
    expect(await note.save()).toBe(false);
    expect(note.view).toMatchObject({ isDirty: true, decision: { kind: "unfinished", property: "height" } });
    expect(server.sent).toEqual([]);
    note.edit({ properties: [["height", '{"a long": "text"}']] });
    expect(await note.save()).toBe(true);
  });

  it("stays when the answer to an earlier save arrives", async () => {
    const note = await enter();
    note.edit({ properties: [["height", "[1]"]] });
    server.after = [() => note.edit({ properties: [["height", "[1, "]] })];
    await note.save();
    expect(note.view.draft.properties).toEqual([["height", "[1, "]]);
    expect(note.view.isDirty).toBe(true);
  });
});

it("a text that the browser cannot keep still counts as unsaved", async () => {
  const note = await enter();
  store.isFull = true;
  note.edit({ body: "two" });
  await settle();
  expect(await store.all()).toEqual([]);
  expect(notes.unsavedKeys).toEqual([note.key]);
  await notes.forgetAll();
  expect(notes.unsavedKeys).toEqual([]);
});

it("an alias that is typed after a new title does not drop the one that the server added", async () => {
  const note = await enter();
  note.edit({ title: "Big oak" });
  server.beforeRead = [lose];
  await note.save();
  note.edit({ aliases: ["Quercus"] });
  await note.save();
  expect(server.content.aliases).toEqual(["Quercus", "Oak"]);
});

it("the link to a file is added to a note that the user has left", async () => {
  const note = await enter();
  notes.leave(note);
  await settle();
  await notes.append("oak", "[leaf](attachment:1)");
  expect(server.content.body).toBe("one\n[leaf](attachment:1)");
});

it("a note reads again after it was saved from outside its page", async () => {
  const note = await enter();
  note.edit({ body: "two" });
  server.before = [lose];
  notes.leave(note);
  await settle();
  expect(notes.left).toEqual([note]);
  await note.save();
  expect(notes.left).toEqual([]);
  server.changeElsewhere({ body: "three" });
  expect((await notes.open("oak")).view.draft.body).toBe("three");
});
