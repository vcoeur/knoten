import { beforeEach, describe, expect, it, vi } from "vitest";
import { NoteEditing } from "./editing";
import { FakeServer, FakeStore, lose, refusal } from "./fakes";
import { OpenNotes } from "./openNotes";
import type { UnsavedText } from "./unsaved";

let server: FakeServer;
let store: FakeStore;
let editing: NoteEditing;

const openIn = async (tab: string) => new NoteEditing("oak", await server.read(), server, store, tab);

beforeEach(async () => {
  vi.useFakeTimers();
  server = new FakeServer();
  store = new FakeStore();
  editing = await openIn("tab1");
});

describe("keeping unsaved text", () => {
  it("writes during typing without a pause, and removes it after the save", async () => {
    for (let count = 0; count < 9; count++) {
      editing.edit({ body: "x".repeat(count + 1) });
      await vi.advanceTimersByTimeAsync(100);
    }
    expect(store.bodies[0]?.length).toBeGreaterThanOrEqual(8);
    expect(await editing.save()).toBe(true);
    expect(store.texts.size).toBe(0);
    expect(server.content.body).toBe("xxxxxxxxx");
  });

  it("removes it, and sends nothing, when the user takes everything back", async () => {
    editing.edit({ body: "two" });
    await vi.advanceTimersByTimeAsync(1000);
    editing.edit({ body: "one" });
    await vi.advanceTimersByTimeAsync(1000);
    expect(store.texts.size).toBe(0);
    expect(await editing.save()).toBe(true);
    expect(server.sent).toEqual([]);
  });

  it("says so when the browser cannot keep it", async () => {
    store.isFull = true;
    editing.edit({ body: "two" });
    await vi.advanceTimersByTimeAsync(1000);
    expect(editing.view.browserKeepsText).toBe(false);
    store.isFull = false;
    editing.edit({ body: "three" });
    await vi.advanceTimersByTimeAsync(1000);
    expect(editing.view.browserKeepsText).toBe(true);
  });

  it("gives each tab a place of its own", async () => {
    const other = await openIn("tab2");
    editing.edit({ body: "mine" });
    other.edit({ body: "yours" });
    await vi.advanceTimersByTimeAsync(1000);
    expect(store.bodies.sort()).toEqual(["mine", "yours"]);
  });
});

describe("saving", () => {
  it("sends only what changed", async () => {
    editing.edit({ body: "one\r\ntwo\r" });
    await editing.save();
    expect(server.sent).toEqual([{ body: "one\r\ntwo\r" }]);
    expect(server.content.properties).toEqual([["height", "1.50"]]);
  });

  it("keeps what is typed while a save is on its way", async () => {
    editing.edit({ body: "two" });
    server.after = [() => editing.edit({ body: "two three" })];
    expect(await editing.save()).toBe(false);
    expect(editing.view.draft.body).toBe("two three");
    expect(store.bodies).toEqual(["two three"]);
    expect(await editing.save()).toBe(true);
    expect(server.content.body).toBe("two three");
  });

  it("saves again if the user asks during a save", async () => {
    editing.edit({ body: "two" });
    server.after = [
      () => {
        editing.edit({ body: "three" });
        void editing.save();
      },
    ];
    expect(await editing.save()).toBe(true);
    expect(server.content.body).toBe("three");
  });

  it("learns the alias that a new title leaves behind", async () => {
    editing.edit({ title: " Big oak " });
    await editing.save();
    expect(editing.view.draft.title).toBe("Big oak");
    expect(editing.view.draft.aliases).toEqual(["Oak"]);
    expect(editing.view.isDirty).toBe(false);
  });

  it("learns the alias later if the note cannot be read at once", async () => {
    editing.edit({ title: "Big oak" });
    server.beforeRead = [lose];
    await editing.save();
    editing.edit({ body: "two" });
    await editing.save();
    expect(server.content.aliases).toEqual(["Oak"]);
    expect(editing.view.draft.aliases).toEqual(["Oak"]);
  });

  it("keeps the text when the server refuses it", async () => {
    editing.edit({ title: "Taken" });
    server.before = [
      () => {
        throw refusal(409, "title_taken");
      },
    ];
    expect(await editing.save()).toBe(false);
    expect(editing.view.activity.step).toBe("failed");
    expect(store.texts.size).toBe(1);
    expect(await editing.save()).toBe(true);
  });
});

describe("a lost answer", () => {
  it("is not taken for a conflict if the change was saved", async () => {
    editing.edit({ body: "two" });
    server.after = [lose];
    expect(await editing.save()).toBe(true);
    expect(server.sent.length).toBe(1);
    expect(store.texts.size).toBe(0);
  });

  it("is looked into before anything is sent again", async () => {
    editing.edit({ body: "two" });
    server.after = [lose];
    server.beforeRead = [lose];
    expect(await editing.save()).toBe(false);
    expect(editing.view.activity.step).toBe("failed");
    editing.edit({ body: "two three" });
    expect(await editing.save()).toBe(true);
    expect(server.sent).toEqual([{ body: "two" }, { body: "two three" }]);
    expect(server.content.body).toBe("two three");
  });

  it("can belong to a change that the server saves later", async () => {
    editing.edit({ body: "two" });
    server.before = [lose];
    expect(await editing.save()).toBe(false);
    editing.edit({ body: "two three" });
    server.before = [() => server.arrivals[0]?.()];
    expect(await editing.save()).toBe(true);
    expect(server.content.body).toBe("two three");
  });

  it("does not hide what someone else wrote meanwhile", async () => {
    editing.edit({ body: "two" });
    server.after = [
      () => {
        server.changeElsewhere({ body: "theirs" });
        lose();
      },
    ];
    expect(await editing.save()).toBe(false);
    expect(editing.view.decision?.kind).toBe("conflict");
  });

  it("does not take their change into a text that goes on", async () => {
    editing.edit({ title: "Big oak" });
    server.after = [
      () => {
        editing.edit({ body: "mine" });
        server.changeElsewhere({ body: "theirs" });
        lose();
      },
    ];
    expect(await editing.save()).toBe(false);
    expect(editing.view.decision?.kind).toBe("conflict");
    expect(editing.view.draft.body).toBe("mine");
  });
});

describe("a conflict", () => {
  beforeEach(async () => {
    server.changeElsewhere({ body: "theirs", kind: "topic" });
    editing.edit({ body: "mine" });
    expect(await editing.save()).toBe(false);
  });

  it("overwrites nothing, however often the user saves", async () => {
    expect(await editing.save()).toBe(false);
    expect(server.content.body).toBe("theirs");
    expect(editing.view.draft.body).toBe("mine");
    expect(store.bodies).toEqual(["mine"]);
  });

  it("can put mine on top of theirs, and leaves alone what only they changed", async () => {
    expect(await editing.keepMine()).toBe(true);
    expect(server.content).toMatchObject({ body: "mine", kind: "topic" });
  });

  it("starts again if they change it once more", async () => {
    server.changeElsewhere({ body: "theirs again" });
    expect(await editing.keepMine()).toBe(false);
    expect(server.content.body).toBe("theirs again");
    expect(editing.view.decision?.kind).toBe("conflict");
  });

  it("can take theirs", async () => {
    await editing.takeTheirs();
    expect(editing.view).toMatchObject({ isDirty: false, activity: { step: "idle" }, decision: null });
    expect(editing.view.draft.body).toBe("theirs");
    expect(store.texts.size).toBe(0);
  });

  it("can be solved by hand", async () => {
    editing.editByHand();
    expect(editing.view.comparedWith?.content.body).toBe("theirs");
    expect(editing.view.draft.body).toBe("mine");
    editing.edit({ body: "both" });
    expect(await editing.save()).toBe(true);
    expect(server.content.body).toBe("both");
    expect(editing.view.comparedWith).toBe(null);
  });
});

it("is no conflict if the note only went to the trash and back", async () => {
  server.revisionNumber = 3;
  editing.edit({ body: "mine" });
  expect(await editing.save()).toBe(true);
  expect(server.content.body).toBe("mine");
});

it("restores a note from the trash to save it", async () => {
  server.deleted = true;
  server.revisionNumber++;
  editing.edit({ body: "mine" });
  expect(await editing.save()).toBe(false);
  expect(editing.view.decision?.kind).toBe("in trash");
  expect(await editing.restoreAndSave()).toBe(true);
  expect(server.content.body).toBe("mine");
});

it("keeps the text of a note that is gone", async () => {
  server.isPurged = true;
  editing.edit({ body: "mine" });
  expect(await editing.save()).toBe(false);
  expect(editing.view.decision?.kind).toBe("gone");
  expect(store.bodies).toEqual(["mine"]);
});

describe("after a crash", () => {
  const leftText = async () => (await store.all())[0] as UnsavedText;

  beforeEach(async () => {
    editing.edit({ body: "typed before the crash" });
    await vi.advanceTimersByTimeAsync(1000);
  });

  it("brings the text back, and keeps it until it is saved", async () => {
    const later = await openIn("tab2");
    await later.takeUp(await leftText());
    expect(later.view).toMatchObject({ isDirty: true, activity: { step: "idle" }, decision: null });
    expect(later.view.draft.body).toBe("typed before the crash");
    expect([...store.texts.keys()]).toEqual(["oak/tab2"]);
    expect(await later.save()).toBe(true);
    expect(server.content.body).toBe("typed before the crash");
  });

  it("shows a conflict if the note has changed since, also after a second crash", async () => {
    server.changeElsewhere({ body: "theirs" });
    for (const tab of ["tab2", "tab3"]) {
      const later = await openIn(tab);
      await later.takeUp(await leftText());
      expect(later.view.decision?.kind).toBe("conflict");
      expect(await later.save()).toBe(false);
      expect(server.content.body).toBe("theirs");
    }
  });

  it("sets aside what was typed since", async () => {
    const later = await openIn("tab2");
    later.edit({ body: "new" });
    await later.takeUp(await leftText());
    expect(store.bodies.sort()).toEqual(["new", "typed before the crash"]);
  });
});

describe("the open notes", () => {
  const isOpen = (tab: string) => tab === "tab3";
  const openNotes = () => new OpenNotes(server, store, "tab1", async () => isOpen);

  it("save a note that is left, and read it again next time", async () => {
    const notes = openNotes();
    const first = await notes.open("oak");
    notes.enter(first);
    first.edit({ body: "two" });
    notes.leave(first);
    await vi.runAllTimersAsync();
    expect(server.content.body).toBe("two");
    expect(await notes.open("oak")).not.toBe(first);
  });

  it("hold on to a note that could not be saved", async () => {
    const notes = openNotes();
    const first = await notes.open("oak");
    notes.enter(first);
    first.edit({ body: "two" });
    server.before = [lose];
    notes.leave(first);
    await vi.runAllTimersAsync();
    expect(notes.left).toEqual([first]);
    expect(notes.unsavedKeys).not.toEqual([]);
    expect(await notes.open("oak")).toBe(first);
    await first.save();
    expect(notes.left).toEqual([]);
  });

  it("find only the texts of closed tabs", async () => {
    for (const tab of ["tab1", "tab2", "tab3"]) {
      const one = await openIn(tab);
      one.edit({ body: tab });
      await one.keep();
    }
    expect((await openNotes().leftBehind()).map((text) => text.tab)).toEqual(["tab2"]);
  });
});
