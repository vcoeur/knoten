import { beforeEach, describe, expect, it, vi } from "vitest";
import type { NoteContent } from "./content";
import { FakeServer, FakeStore, lose, refusal } from "./fakes";
import { OpenNotes } from "./openNotes";
import type { UnsavedText } from "./unsaved";

// What happens when several things are asked of a note at once, and what the page may then say about it.

let server: FakeServer;
let store: FakeStore;
let notes: OpenNotes;
beforeEach(() => {
  vi.useFakeTimers();
  server = new FakeServer();
  store = new FakeStore();
  notes = new OpenNotes(server, store, "tab1", async () => (tab) => tab === "tab1");
});
const settle = (time = 1000) => vi.advanceTimersByTimeAsync(time);
const enter = async () => {
  const note = await notes.open("oak");
  notes.enter(note);
  return note;
};
const left = (changes: UnsavedText["changes"], revision: string): UnsavedText => ({
  key: "oak/old",
  noteId: "oak",
  tab: "old",
  title: "Oak",
  revision,
  changes,
  at: 1,
});
function held() {
  let go = () => {};
  const wait = new Promise<void>((resolve) => {
    go = resolve;
  });
  return { wait: () => wait, go };
}

describe("a text brought back while a save is on its way", () => {
  for (const isRefused of [false, true]) {
    it(`does not overwrite what someone else wrote (save ${isRefused ? "refused" : "works"})`, async () => {
      server.changeElsewhere({ body: "theirs" }); // r2; the left text started from r1
      await store.put(left({ body: "old mine" }, "r1"));
      const note = await enter();
      const answer = held();
      server.before = [
        async () => {
          await answer.wait();
          if (isRefused) throw refusal(413, "too_large");
        },
      ];
      note.edit({ hidden: true });
      void note.save();
      await settle();
      void note.takeUp(left({ body: "old mine" }, "r1"));
      await settle();
      answer.go();
      await settle();
      expect.soft(note.view.decision?.kind).toBe("conflict");
      notes.leave(note);
      await settle();
      expect(server.content.body).toBe("theirs");
    });
  }
});

describe("a change that was taken back while its request can still arrive", () => {
  const takeBack = async () => {
    server.content = { ...server.content, hidden: true };
    const note = await enter();
    note.edit({ hidden: false });
    server.before = [lose];
    await note.save();
    note.edit({ hidden: true });
    return note;
  };
  const arriveLate = async () => server.arrivals[0]?.();

  it("is not called saved before the server has a new revision, which then refuses the request", async () => {
    const note = await takeBack();
    expect(note.view).toMatchObject({ isDirty: true, canAgentsRead: true, decision: null });
    expect(await note.save()).toBe(true);
    expect(note.view).toMatchObject({ isDirty: false, canAgentsRead: false });
    await expect(arriveLate()).rejects.toMatchObject({ kind: "conflict" });
    expect(server.content.hidden).toBe(true);
  });

  it("is taken back again if it arrives first", async () => {
    const note = await takeBack();
    await arriveLate();
    expect(server.content.hidden).toBe(false);
    expect(await note.save()).toBe(true);
    expect(server.content.hidden).toBe(true);
    expect(note.view).toMatchObject({ isDirty: false, canAgentsRead: false });
  });

  it("is taken back again if it arrives while a property is not finished", async () => {
    const note = await takeBack();
    note.edit({ properties: [["height", "[1"]] });
    await arriveLate();
    expect(await note.save()).toBe(false);
    expect(server.content.hidden).toBe(true);
    expect(note.view).toMatchObject({ canAgentsRead: false, decision: { kind: "unfinished" } });
  });

  it("is settled by the next change that is saved", async () => {
    const note = await takeBack();
    await note.save();
    note.edit({ body: "two" });
    expect(await note.save()).toBe(true);
    await expect(arriveLate()).rejects.toMatchObject({ kind: "conflict" });
    expect(server.content).toMatchObject({ body: "two", hidden: true });
  });
});

it("a note is read again if the user went elsewhere before it was there", async () => {
  await notes.open("oak"); // never entered
  await settle();
  server.changeElsewhere({ body: "newer" });
  expect((await enter()).view.draft.body).toBe("newer");
});

it("keep mine, pressed while the browser still writes the copy, saves", async () => {
  const note = await enter();
  note.edit({ body: "mine" });
  server.changeElsewhere({ body: "theirs" });
  store.delay = 50;
  void note.save();
  await settle(60);
  expect(note.view.decision?.kind).toBe("conflict");
  expect(note.isAtWork).toBe(true);
  void note.keepMine();
  await settle(5000);
  expect.soft(note.view).toMatchObject({ activity: { step: "idle" }, decision: null });
  expect(server.content.body).toBe("mine");
});

it("what is typed while another text is set aside is not lost", async () => {
  const note = await enter();
  note.edit({ body: "first" });
  await settle();
  store.delay = 50;
  void note.takeUp(left({ body: "old mine" }, "r1"));
  await settle(20);
  note.edit({ body: "first and more" });
  await settle();
  expect([note.view.draft.body, ...store.bodies]).toContain("first and more");
});

it("a title with a space at its end is no conflict after a lost answer", async () => {
  const note = await enter();
  note.edit({ title: "Big oak " });
  server.after = [lose];
  await note.save();
  expect(note.view).toMatchObject({ activity: { step: "idle" }, decision: null });
});

it("what the user gave up does not come back with a late answer", async () => {
  const note = await enter();
  const answer = held();
  note.edit({ body: "secret" });
  server.after = [answer.wait];
  void note.save();
  await settle();
  await notes.forgetAll();
  answer.go();
  await settle();
  expect(store.bodies).toEqual([]);
});

it("a page that still shows a note after the logout writes nothing of it to the browser", async () => {
  const note = await enter();
  note.edit({ body: "secret" });
  await settle();
  await notes.forgetAll();
  note.edit({ body: "secret, and more" });
  await note.keep();
  await notes.keepAll();
  expect(store.bodies).toEqual([]);
  expect(notes.unsavedKeys).toEqual([]);
});

describe("a note that the user wants hidden", () => {
  it("is called readable as long as the server cannot be reached, also with an unfinished property", async () => {
    const note = await enter();
    expect(note.view.canAgentsRead).toBe(false);
    note.edit({ properties: [["height", "[1"]] });
    note.edit({ hidden: true });
    server.before = [lose];
    await note.save();
    expect(server.content.hidden).toBe(false);
    expect(note.view).toMatchObject({ canAgentsRead: true, activity: { step: "failed" } });
    note.edit({ properties: [["height", "[1]"]] });
    expect(note.view.decision).toBe(null);
    await note.save();
    expect(note.view.canAgentsRead).toBe(false);
  });

  it("is called readable as long as a conflict or a failure holds up the saving", async () => {
    const note = await enter();
    note.edit({ hidden: true, body: "mine" });
    server.before = [lose, lose];
    await note.save();
    expect(note.view).toMatchObject({ canAgentsRead: true, activity: { step: "failed" } });
    server.changeElsewhere({ body: "theirs" });
    await note.save();
    expect(note.view).toMatchObject({ canAgentsRead: true, decision: { kind: "conflict" } });
    await note.keepMine();
    expect(note.view.canAgentsRead).toBe(false);
  });

  it("is called readable if someone else has made it visible", async () => {
    server.content = { ...server.content, hidden: true };
    const note = await enter();
    note.edit({ body: "mine" });
    server.changeElsewhere({ body: "theirs", hidden: false });
    await note.save();
    expect(note.view).toMatchObject({ canAgentsRead: true, decision: { kind: "conflict" } });
  });
});

describe("the page knows its own change after a lost answer", () => {
  const isKnown = async (changes: Partial<NoteContent>) => {
    const note = await enter();
    note.edit(changes);
    server.after = [lose];
    return note.save();
  };

  it("if the server has written JSON in its own form", async () => {
    expect(await isKnown({ properties: [["height", '{"b": [1.50, "x"], "a": 2}']] })).toBe(true);
  });

  it("if the server has added the old title to the other titles", async () => {
    expect(await isKnown({ title: "Big oak ", aliases: ["Quercus "] })).toBe(true);
  });

  it("but not if a number has other digits", async () => {
    server.after = [];
    const note = await enter();
    note.edit({ properties: [["height", "12345678901234567890"]] });
    server.changeElsewhere({ setProperties: [["height", "12345678901234567891"]] });
    expect(await note.save()).toBe(false);
    expect(note.view.decision?.kind).toBe("conflict");
  });
});

describe("a doubt", () => {
  it("stays when the same text is refused later", async () => {
    const note = await enter();
    note.edit({ body: "a secret" });
    server.before = [
      lose,
      () => {
        throw refusal(413, "over_limit");
      },
    ];
    await note.save();
    await note.save();
    expect(note.view.activity).toMatchObject({ step: "failed", error: { kind: "over_limit" } });
    note.edit({ body: "one" });
    expect(note.view.isDirty).toBe(true);
  });

  it("ends when the user takes a newer version", async () => {
    const note = await enter();
    note.edit({ body: "mine" });
    server.before = [lose];
    await note.save();
    server.changeElsewhere({ body: "theirs" });
    await note.save();
    await note.takeTheirs();
    expect(note.view).toMatchObject({ isDirty: false, draft: { body: "theirs" } });
    expect(await note.save()).toBe(true);
    expect(server.content.body).toBe("theirs");
  });

  it("ends when the note is gone", async () => {
    const note = await enter();
    note.edit({ body: "mine" });
    server.before = [lose];
    await note.save();
    server.isPurged = true;
    await note.save();
    expect(note.view.decision?.kind).toBe("gone");
    await note.takeTheirs();
    notes.leave(note);
    await settle();
    expect(notes.left).toEqual([]);
  });
});

describe("an open question", () => {
  const ask = async () => {
    const note = await enter();
    note.edit({ body: "mine" });
    server.changeElsewhere({ body: "theirs" });
    await note.save();
    expect(note.view.decision?.kind).toBe("conflict");
    return note;
  };

  it("stays a conflict when the note goes to the trash", async () => {
    const note = await ask();
    server.deleted = true;
    server.revisionNumber++;
    await note.readAgain();
    expect(note.view.decision).toMatchObject({ kind: "conflict", theirs: { summary: { deleted: "now" } } });
  });

  it("is not answered by an answer to an earlier one", async () => {
    const note = await ask();
    const reading = held();
    server.changeElsewhere({ body: "theirs, and more" });
    server.beforeRead = [reading.wait];
    const isRead = note.readAgain();
    const isSaved = note.keepMine();
    const isGivenUp = note.takeTheirs();
    reading.go();
    await Promise.all([isRead, isGivenUp]);
    expect(await isSaved).toBe(false);
    expect(server.content.body).toBe("theirs, and more");
    expect(note.view).toMatchObject({
      draft: { body: "mine" },
      decision: { kind: "conflict", theirs: { content: { body: "theirs, and more" } } },
    });
  });

  it("does not take away what is typed after the text was given up", async () => {
    const note = await ask();
    const reading = held();
    server.beforeRead = [reading.wait];
    void note.readAgain();
    const isGivenUp = note.takeTheirs();
    note.edit({ title: "Typed since" });
    reading.go();
    await isGivenUp;
    expect(note.view).toMatchObject({ draft: { title: "Typed since", body: "theirs" }, isDirty: true, decision: null });
  });
});

it("giving up a text does not put what is typed after that over theirs", async () => {
  const note = await enter();
  note.edit({ body: "mine" });
  server.changeElsewhere({ body: "theirs" });
  await note.save();
  const reading = held();
  server.beforeRead = [reading.wait];
  void note.readAgain();
  const isGivenUp = note.takeTheirs();
  note.edit({ body: "mine, and more" });
  reading.go();
  await isGivenUp;
  expect(await note.save()).toBe(false);
  expect(server.content.body).toBe("theirs");
  expect(note.view).toMatchObject({ draft: { body: "mine, and more" }, decision: { kind: "conflict" } });
});

describe("reading again", () => {
  it("waits for the running save", async () => {
    const note = await enter();
    const answer = held();
    let reads = 0;
    server.before = [answer.wait];
    server.beforeRead = [() => reads++];
    note.edit({ body: "two" });
    const isSaved = note.save();
    const isRead = note.readAgain();
    await settle();
    expect(reads).toBe(0);
    answer.go();
    await isRead;
    expect(reads).toBe(1);
    expect(await isSaved).toBe(true);
    expect(note.view).toMatchObject({ isDirty: false, draft: { body: "two" }, decision: null });
  });

  it("holds back a save, which then starts from what was read", async () => {
    const note = await enter();
    const reading = held();
    server.beforeRead = [reading.wait];
    const isRead = note.readAgain();
    note.edit({ body: "two" });
    const isSaved = note.save();
    await settle();
    expect(server.sent).toEqual([]);
    server.changeElsewhere({ kind: "topic" });
    reading.go();
    await isRead;
    expect(await isSaved).toBe(false);
    expect(server.sent).toEqual([]);
    expect(note.view).toMatchObject({ draft: { body: "two" }, decision: { kind: "conflict" } });
  });
});

describe("restoring", () => {
  it("does not hide that it was refused", async () => {
    server.deleted = true;
    const note = await enter();
    const refused = refusal(409, "title_taken");
    server.before = [
      () => {
        throw refused;
      },
    ];
    await expect(note.restore()).rejects.toBe(refused);
    note.edit({ body: "mine" });
    await note.save();
    server.before = [
      () => {
        throw refused;
      },
    ];
    expect(await note.restoreAndSave()).toBe(false);
    expect(note.view).toMatchObject({ activity: { step: "failed", error: refused }, decision: { kind: "in trash" } });
  });

  it("names the revision that the user has seen", async () => {
    server.deleted = true;
    const note = await enter();
    server.changeElsewhere({ body: "theirs" });
    await expect(note.restore()).rejects.toMatchObject({ kind: "conflict" });
    expect(server.deleted).toBe(true);
    expect(note.view.draft.body).toBe("theirs");
  });
});

it("a text that is brought back twice at once is there once, and nothing else is lost", async () => {
  const old = left({ body: "old mine" }, "r1");
  await store.put(old);
  const note = await enter();
  note.edit({ body: "new" });
  store.delay = 50;
  void note.takeUp(old);
  void note.takeUp(old);
  await settle();
  expect(note.view.draft.body).toBe("old mine");
  expect(store.bodies.sort()).toEqual(["new", "old mine"]);
});

it("a save that is asked for after a text was brought back saves that text too", async () => {
  const note = await enter();
  const reading = held();
  server.beforeRead = [reading.wait];
  void note.readAgain();
  void note.save();
  void note.takeUp(left({ body: "old mine" }, "r1"));
  const isSaved = note.save();
  reading.go();
  expect(await isSaved).toBe(true);
  expect(server.content.body).toBe("old mine");
});

it("two texts that are brought back one after the other set aside each other", async () => {
  const note = await enter();
  note.edit({ body: "new" });
  await Promise.all([
    note.takeUp(left({ body: "first" }, "r1")),
    note.takeUp({ ...left({ body: "second" }, "r1"), key: "oak/older" }),
  ]);
  expect(store.bodies.sort()).toEqual(["first", "new", "second"]);
});

it("a note that is used again after its page was left stays on the list", async () => {
  const note = await notes.open("oak");
  await notes.open("oak");
  server.before = [lose];
  note.edit({ body: "typed" });
  await note.save();
  expect(notes.left).toEqual([note]);
  expect(await notes.open("oak")).toBe(note);
});
