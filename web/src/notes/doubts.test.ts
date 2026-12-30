import { beforeEach, describe, expect, it, vi } from "vitest";
import { type EditingView, isReadOnly, type NoteEditing } from "./editing";
import { FakeServer, FakeStore, lose, refusal } from "./fakes";
import { Keeper } from "./keeper";
import { OpenNotes } from "./openNotes";
import type { UnsavedText } from "./unsaved";

// Hiding a note at once, what the page knows after a lost answer because it has named each revision, and how a barrier ends a request.

let server: FakeServer;
let store: FakeStore;
let notes: OpenNotes;
const openIn = (tab: string) => new OpenNotes(server, store, tab, async () => (other) => other === tab);
beforeEach(() => {
  vi.useFakeTimers();
  server = new FakeServer();
  store = new FakeStore();
  notes = openIn("tab1");
});
const settle = (time = 1000) => vi.advanceTimersByTimeAsync(time);
const enter = async (from = notes) => {
  const note = await from.open("oak");
  from.enter(note);
  return note;
};
const left = (changes: UnsavedText["changes"], revision = "r0"): UnsavedText => ({
  key: "oak/old",
  noteId: "oak",
  tab: "old",
  title: "Oak",
  revision,
  changes,
  at: 1,
});
const refuse = (status: number, kind: string) => () => {
  throw refusal(status, kind);
};
const hide = (note: NoteEditing) => {
  note.edit({ hidden: true });
  return note.save();
};
const startHidden = () => {
  server.content = { ...server.content, hidden: true };
};

describe("hiding", () => {
  it("does not wait for a property that is not finished", async () => {
    const note = await enter();
    note.edit({ properties: [["height", "[1"]], body: "private" });
    expect(await hide(note)).toBe(false);
    expect(server.sent).toEqual([{ hidden: true }]);
    expect(server.content).toMatchObject({ hidden: true, body: "one" });
    expect(note.view).toMatchObject({
      canAgentsRead: false,
      decision: { kind: "unfinished" },
      draft: { body: "private" },
    });
    note.edit({ properties: [["height", "[1]"]] });
    expect(await note.save()).toBe(true);
    expect(server.content).toMatchObject({ hidden: true, body: "private", properties: [["height", "[1]"]] });
  });

  it("goes before a text, and does not wait for a title that is taken", async () => {
    const note = await enter();
    note.edit({ title: "Taken", body: "private" });
    server.before = [() => {}, refuse(409, "title_taken")];
    expect(await hide(note)).toBe(false);
    expect(server.sent[0]).toEqual({ hidden: true });
    expect(server.content).toMatchObject({ hidden: true, title: "Oak" });
    expect(note.view).toMatchObject({
      canAgentsRead: false,
      activity: { step: "failed", error: { kind: "title_taken" } },
    });
  });

  it("waits for a save that is on its way", async () => {
    const note = await enter();
    note.edit({ body: "two" });
    server.after = [() => void hide(note)];
    await note.save();
    await settle();
    expect(server.sent).toEqual([{ body: "two" }, { hidden: true }]);
    expect(note.view).toMatchObject({ isDirty: false, canAgentsRead: false });
  });

  it("that is taken back at once ends as the user left it", async () => {
    const note = await enter();
    void hide(note);
    note.edit({ hidden: false });
    expect(await note.save()).toBe(true);
    expect(server.content.hidden).toBe(false);
    expect(note.view).toMatchObject({ isDirty: false, canAgentsRead: false });
  });

  it("needs no question if someone else has changed only something else", async () => {
    const note = await enter();
    server.changeElsewhere({ body: "theirs" });
    expect(await hide(note)).toBe(true);
    expect(note.view).toMatchObject({ decision: null, draft: { body: "theirs", hidden: true } });
    expect(server.content).toMatchObject({ body: "theirs", hidden: true });
  });

  it("is given up after some tries if the note keeps changing", async () => {
    const note = await enter();
    note.edit({ body: "mine" });
    server.changeElsewhere({ body: "theirs" });
    await note.save();
    server.before = Array.from({ length: 5 }, (_, count) => () => server.changeElsewhere({ body: `theirs ${count}` }));
    await hide(note);
    expect(note.view).toMatchObject({ canAgentsRead: true, decision: { kind: "conflict" } });
    await note.save();
    expect(note.view).toMatchObject({ canAgentsRead: false, decision: { kind: "conflict" } });
  });

  it("is not sent to the trash, and comes first when the note is restored", async () => {
    const note = await enter();
    note.edit({ body: "mine" });
    server.deleted = true;
    server.revisionNumber++;
    await hide(note);
    expect(note.view).toMatchObject({ canAgentsRead: true, decision: { kind: "in trash" } });
    server.sent = [];
    expect(await note.restoreAndSave()).toBe(true);
    expect(server.sent).toEqual([{ hidden: true }, { body: "mine" }]);
  });

  for (const isLost of [false, true]) {
    describe(`during a question${isLost ? ", with a lost answer" : ""}`, () => {
      const ask = async () => {
        const note = await enter();
        note.edit({ body: "mine" });
        server.changeElsewhere({ body: "theirs" });
        await note.save();
        if (isLost) server.after = [lose];
        await hide(note);
        expect(server.content).toMatchObject({ hidden: true, body: "theirs" });
        expect(note.view).toMatchObject({ canAgentsRead: isLost, decision: { kind: "conflict", changedBy: "r2" } });
        return note;
      };

      it("leaves the question open", async () => {
        const note = await ask();
        await note.save();
        expect(note.view).toMatchObject({
          canAgentsRead: false,
          decision: { kind: "conflict" },
          draft: { body: "mine" },
        });
        expect(server.content.body).toBe("theirs");
      });
      it("then mine goes on top", async () => {
        expect(await (await ask()).keepMine()).toBe(true);
        expect(server.content).toMatchObject({ hidden: true, body: "mine" });
      });
      it("then both are put together by hand", async () => {
        const note = await ask();
        await note.editByHand();
        note.edit({ body: "both" });
        expect(await note.save()).toBe(true);
        expect(server.content).toMatchObject({ hidden: true, body: "both" });
      });
      it("then theirs is taken", async () => {
        const note = await ask();
        await note.save();
        await note.takeTheirs();
        expect(note.view).toMatchObject({ isDirty: false, draft: { hidden: true, body: "theirs" } });
      });
    });
  }

  describe("a note that only someone else has made visible", () => {
    const ask = async (theirs: UnsavedText["changes"]) => {
      startHidden();
      const note = await enter();
      note.edit({ body: "mine" });
      server.changeElsewhere({ hidden: false, ...theirs });
      expect(await note.save()).toBe(false);
      expect(note.view).toMatchObject({ canAgentsRead: true, decision: { kind: "conflict" } });
      return note;
    };

    it("asks before a private text goes into it, although nothing else has changed", async () => {
      await ask({});
      expect(server.content).toMatchObject({ hidden: false, body: "one" });
    });
    it("is hidden by a click during the question, but not without one", async () => {
      const note = await ask({ body: "theirs" });
      note.edit({ hidden: false });
      await note.save();
      note.edit({ hidden: true });
      await note.save();
      expect(server.content.hidden).toBe(false);
      await note.hide();
      expect(server.content).toMatchObject({ hidden: true, body: "theirs" });
      expect(note.view).toMatchObject({
        canAgentsRead: false,
        decision: { kind: "conflict" },
        draft: { body: "mine" },
      });
    });
    it("is hidden by a click whose save finds the question", async () => {
      startHidden();
      const note = await enter();
      note.edit({ body: "mine" });
      server.changeElsewhere({ hidden: false, body: "theirs" });
      await note.hide();
      expect(note.view).toMatchObject({ canAgentsRead: false, decision: { kind: "conflict" } });
      expect(server.content).toMatchObject({ hidden: true, body: "theirs" });
    });
    it("is hidden by a click also if nothing else is left to save", async () => {
      const note = await ask({ body: "theirs" });
      note.edit({ body: "one" });
      expect(await note.hide()).toBe(true);
      expect(server.content).toMatchObject({ hidden: true, body: "theirs" });
      expect(note.view).toMatchObject({
        canAgentsRead: false,
        decision: null,
        draft: { hidden: true, body: "theirs" },
      });
    });
  });

  it("does not make an answer fail that was given while it was sent", async () => {
    const note = await enter();
    note.edit({ body: "mine" });
    server.changeElsewhere({ body: "theirs" });
    await note.save();
    void hide(note);
    expect(await note.keepMine()).toBe(true);
    expect(server.content).toMatchObject({ hidden: true, body: "mine" });
  });

  it("keeps the question about a text that was brought back, also after a crash", async () => {
    server.content = { ...server.content, body: "theirs" };
    const note = await enter();
    await note.takeUp(left({ body: "old mine" }));
    await hide(note);
    expect(server.content).toMatchObject({ hidden: true, body: "theirs" });
    expect(note.view.decision?.kind).toBe("conflict");
    const later = await enter(openIn("tab2"));
    await later.takeUp((await store.all())[0] as UnsavedText);
    expect(later.view).toMatchObject({ draft: { body: "old mine", hidden: true }, decision: { kind: "conflict" } });
    expect(await later.keepMine()).toBe(true);
    expect(server.content).toMatchObject({ hidden: true, body: "old mine" });
  });
});

describe("a change in doubt", () => {
  const loseUnhiding = async () => {
    startHidden();
    const note = await enter();
    note.edit({ hidden: false });
    server.before = [lose];
    await note.save();
    note.edit({ hidden: true });
    return note;
  };

  it("does not close the question about another text when it turns out to be saved", async () => {
    const note = await loseUnhiding();
    server.before = [() => server.arrivals[0]?.()]; // Just before the barrier.
    await note.takeUp(left({ body: "old mine" }));
    await note.readAgain();
    expect(note.view.decision?.kind).toBe("conflict");
    notes.leave(note);
    await settle();
    expect(server.content).toMatchObject({ body: "one", hidden: true });
    expect(await note.keepMine()).toBe(true);
    expect(server.content).toMatchObject({ body: "old mine", hidden: true });
  });

  it("is no reason for a warning once it has arrived and the note was hidden again elsewhere", async () => {
    const note = await loseUnhiding();
    note.edit({ body: "mine" });
    server.arrivals[0]?.();
    server.changeElsewhere({ body: "theirs", hidden: true });
    await note.save();
    expect(note.view).toMatchObject({ decision: { kind: "conflict" }, canAgentsRead: false });
  });

  it("is settled after a crash, without a word to the user", async () => {
    await loseUnhiding();
    await settle();
    const later = await enter(openIn("tab2"));
    const [kept] = (await store.all()) as [UnsavedText];
    expect(kept.changes).toEqual({ hidden: true });
    expect(kept.doubts?.length).toBe(1);
    expect(await later.hasSaved(kept)).toBe(true);
    await later.dismiss(kept);
    expect(() => server.arrivals[0]?.()).toThrow("conflict");
    expect(server.content.hidden).toBe(true);
    expect(later.view.isDirty).toBe(false);
    expect(store.texts.size).toBe(0);
  });

  it("is warned of after a crash until a barrier has blocked it, and the text is still offered", async () => {
    const note = await loseUnhiding();
    note.edit({ body: "typed after that" });
    await settle();
    const [kept] = (await store.all()) as [UnsavedText];
    const later = await enter(openIn("tab2"));
    expect(await later.hasSaved(kept)).toBe(false);
    server.before = [() => expect(later.view).toMatchObject({ canAgentsRead: true, isDirty: false })];
    const blocking = later.block(kept);
    expect(later.view.canAgentsRead).toBe(true);
    expect(await blocking).toBe(true);
    expect(server.sent.at(-1)).toEqual({});
    expect(later.view).toMatchObject({ canAgentsRead: false, isDirty: false, draft: { body: "one", hidden: true } });
    expect(() => server.arrivals[0]?.()).toThrow("conflict");
    expect(await later.hasSaved(kept)).toBe(false);
    const count = server.sent.length;
    expect(await later.block(kept)).toBe(false);
    expect(server.sent.length).toBe(count); // Nothing can arrive any more.
    await later.takeUp(kept);
    expect([...store.texts.values()].map(({ tab }) => tab)).toEqual(["tab2"]); // Nothing was typed that would be set aside.
    expect(later.view).toMatchObject({ canAgentsRead: false, decision: null, draft: { body: "typed after that" } });
    expect(await later.save()).toBe(true);
    expect(server.content).toMatchObject({ hidden: true, body: "typed after that" });
  });

  it("of a text that is thrown away during a question does not undo what someone else has changed", async () => {
    const note = await enter();
    const doubt = { revision: "B".repeat(26), from: "r1", content: { ...note.view.draft, body: "old mine" } };
    note.edit({ title: "Elm" });
    server.changeElsewhere({ title: "Ash", body: "theirs" });
    await note.save();
    await note.dismiss({ ...left({ body: "old mine" }, "r1"), doubts: [doubt] });
    expect(await note.keepMine()).toBe(true);
    expect(server.content).toMatchObject({ title: "Elm", body: "theirs" });
  });

  it("that cannot make the note visible is blocked without a warning, and changes nothing", async () => {
    startHidden();
    const note = await enter();
    note.edit({ body: "two" });
    server.before = [lose];
    await note.save();
    await settle();
    const later = await enter(openIn("tab2"));
    const blocking = later.block((await store.all())[0] as UnsavedText);
    expect(later.view.canAgentsRead).toBe(false);
    await blocking;
    expect(later.view).toMatchObject({ isDirty: false, canAgentsRead: false, draft: { body: "one" } });
    expect(() => server.arrivals[0]?.()).toThrow("conflict");
    expect(store.bodies).toEqual(["two"]);
  });

  it("that shows the note is blocked although a property is not finished", async () => {
    const note = await loseUnhiding();
    note.edit({ properties: [["height", "1."]] });
    await note.save();
    expect(() => server.arrivals[0]?.()).toThrow("conflict");
    expect(note.view).toMatchObject({ canAgentsRead: false, decision: { kind: "unfinished" } });
  });

  it("is not forgotten after a crash if the server cannot be reached then", async () => {
    await loseUnhiding();
    await settle();
    const later = await enter(openIn("tab2"));
    server.before = [lose, lose];
    const [kept] = (await store.all()) as [UnsavedText];
    for (const work of [() => later.block(kept), () => later.dismiss(kept)]) {
      await expect(work()).rejects.toThrow("cut");
      expect(later.view.canAgentsRead).toBe(true);
      expect([...store.texts.values()].map(({ tab, doubts }) => [tab, doubts?.length])).toEqual([["tab1", 1]]);
    }
    await later.save();
    expect(later.view.canAgentsRead).toBe(false);
    expect(() => server.arrivals[0]?.()).toThrow("conflict");
  });

  it("that has arrived before a crash is not offered again", async () => {
    const note = await enter();
    note.edit({ title: " Big oak ", properties: [["height", "[1, 2]"]] });
    server.after = [lose];
    server.beforeRead = [lose];
    await note.save();
    await settle();
    const [kept] = (await store.all()) as [UnsavedText];
    for (const isChanged of [false, true]) {
      if (isChanged) server.changeElsewhere({ body: "theirs" });
      expect(await (await openIn("tab2").open("oak")).hasSaved(kept)).toBe(true);
    }
  });

  it("that has arrived before a crash is where the text goes on", async () => {
    const note = await enter();
    note.edit({ title: "Big oak" });
    server.after = [lose];
    server.beforeRead = [lose];
    await note.save();
    note.edit({ body: "two" });
    await settle();
    const later = await enter(openIn("tab2"));
    const [kept] = (await store.all()) as [UnsavedText];
    expect(await later.hasSaved(kept)).toBe(false);
    await later.takeUp(kept);
    expect(later.view).toMatchObject({ decision: null, draft: { title: "Big oak", body: "two", aliases: ["Oak"] } });
    expect(await later.save()).toBe(true);
    expect(server.content).toMatchObject({ title: "Big oak", body: "two", aliases: ["Oak"] });
  });

  it("goes out again with the same id, so the doubts do not pile up", async () => {
    const note = await enter();
    note.edit({ body: "two" });
    server.before = [lose, lose, lose];
    for (let count = 0; count < 3; count++) await note.save();
    expect([...store.texts.values()][0]?.doubts?.length).toBe(1);
    server.before = [() => server.arrivals[0]?.()];
    expect(await note.save()).toBe(true);
    expect(server.content.body).toBe("two");
  });

  for (const [name, error] of [
    ["503 stopped", refusal(503, "stopped")],
    ["500", refusal(500, "system")],
  ] as const) {
    it(`stays after ${name}`, async () => {
      const note = await enter();
      note.edit({ body: "two" });
      server.before = [
        () => {
          throw error;
        },
      ];
      await note.save();
      note.edit({ body: "one" });
      expect(note.view.isDirty).toBe(true);
    });
  }

  it("does not stay after the note was found in the trash, so the text can be given up", async () => {
    server.deleted = true;
    const note = await enter();
    await note.takeUp(left({ body: "old mine" }, "r1"));
    await note.save();
    expect(note.view.decision?.kind).toBe("in trash");
    await note.takeTheirs();
    expect(note.view).toMatchObject({ isDirty: false, draft: { body: "one" } });
  });

  it("needs no barrier in the trash, which it could not leave without a new revision", async () => {
    server.deleted = true;
    const note = await enter();
    await note.takeUp(left({ body: "old mine" }, "r1"));
    server.before = [lose];
    await note.save();
    const count = server.sent.length;
    await note.save();
    expect(note.view).toMatchObject({ activity: { step: "idle" }, decision: { kind: "in trash" } });
    expect(server.sent.length).toBe(count + 1);
  });

  it("does not stay after 503 in_use, which says that nothing was done", async () => {
    const note = await enter();
    note.edit({ body: "two" });
    server.before = [refuse(503, "in_use")];
    await note.save();
    note.edit({ body: "one" });
    expect(note.view.isDirty).toBe(false);
  });

  it("cannot bring back a note that was purged", async () => {
    const note = await enter();
    note.edit({ body: "two" });
    server.before = [lose];
    await note.save();
    server.isPurged = true;
    expect(() => server.arrivals[0]?.()).toThrow("not_found");
    await note.save();
    expect(note.view.decision?.kind).toBe("gone");
  });
});

describe("a request of a closed tab", () => {
  /** Types a text and makes the note visible, without an answer, and is closed. */
  const close = async () => {
    startHidden();
    const note = await enter();
    note.edit({ body: "mine", hidden: false });
    server.before = [lose];
    await note.save();
    await settle();
    return (await store.all())[0] as UnsavedText;
  };

  it("that arrives before the barrier is counted as saved", async () => {
    const kept = await close();
    const later = await enter(openIn("tab2"));
    server.before = [() => server.arrivals[0]?.()];
    expect(await later.block(kept)).toBe(true);
    expect(later.view).toMatchObject({ isDirty: false, decision: null, draft: { body: "mine", hidden: false } });
    expect(await later.hasSaved(kept)).toBe(true);
  });

  it("does not come in under a text that is typed after opening", async () => {
    const kept = await close();
    const later = await enter(openIn("tab2"));
    await later.block(kept);
    later.edit({ body: "other" });
    expect(() => server.arrivals[0]?.()).toThrow("conflict");
    expect(await later.save()).toBe(true);
    expect(server.content).toMatchObject({ body: "other", hidden: true });
    expect(await later.hasSaved(kept)).toBe(false);
    expect(store.bodies).toEqual(["mine"]);
  });

  it("leads to a question if it arrives without a barrier while something else is typed", async () => {
    const kept = await close();
    const later = await enter(openIn("tab2"));
    server.beforeRead = [lose];
    await expect(later.block(kept)).rejects.toThrow("cut");
    later.edit({ body: "other" });
    server.arrivals[0]?.();
    expect(await later.save()).toBe(false);
    expect(later.view.decision?.kind).toBe("conflict");
    expect(server.content.body).toBe("mine");
  });

  it("is blocked by two tabs at once", async () => {
    const kept = await close();
    const both = [await enter(openIn("tab2")), await enter(openIn("tab3"))];
    await Promise.all(both.map((note) => note.block(kept)));
    for (const note of both) expect(note.view).toMatchObject({ isDirty: false, decision: null, canAgentsRead: false });
    expect(() => server.arrivals[0]?.()).toThrow("conflict");
    expect(server.content).toMatchObject({ body: "one", hidden: true });
  });

  for (const answer of ["keepMine", "takeTheirs"] as const) {
    it(`is blocked during a question, whose answer changes nothing else (${answer})`, async () => {
      startHidden();
      const note = await enter();
      note.edit({ title: "Elm" });
      server.changeElsewhere({ title: "Ash", body: "theirs" });
      await note.save();
      const other = await enter(openIn("tab2"));
      other.edit({ hidden: false });
      server.before = [lose];
      await other.save();
      const late = server.arrivals.at(-1);
      other.edit({ hidden: true, body: "theirs and more" });
      await settle();
      const kept = (await store.all()).find(({ tab }) => tab === "tab2") as UnsavedText;
      await note.block(kept);
      expect(note.view).toMatchObject({ canAgentsRead: false, decision: { kind: "conflict", changedBy: "r2" } });
      await note[answer]();
      expect(late).toThrow("conflict");
      expect(note.view).toMatchObject({ isDirty: false, canAgentsRead: false });
      expect(server.content).toMatchObject({
        body: "theirs",
        hidden: true,
        title: answer === "keepMine" ? "Elm" : "Ash",
      });
    });
  }

  it("needs no barrier in the trash, and none in a note that was purged", async () => {
    const kept = await close();
    server.deleted = true;
    server.revisionNumber++;
    const later = await enter(openIn("tab2"));
    const count = server.sent.length;
    await later.block(kept);
    expect(later.view.canAgentsRead).toBe(false);
    server.isPurged = true;
    await later.dismiss(kept);
    expect(later.view).toMatchObject({ canAgentsRead: false, decision: { kind: "gone" } });
    expect(server.sent.length).toBe(count);
    expect(store.texts.size).toBe(0);
  });
});

describe("a text that is set aside while a request of it has no answer", () => {
  for (const isEarly of [false, true]) {
    it(`is ${isEarly ? "saved if the request arrives before the barrier" : "still offered after another text was saved"}`, async () => {
      const note = await enter();
      note.edit({ body: "mine" });
      server.before = [lose, () => isEarly && server.arrivals[0]?.()];
      await note.save();
      await note.takeUp(left({ body: "old mine" }, "r1"));
      expect(store.bodies.sort()).toEqual(isEarly ? ["old mine"] : ["mine", "old mine"]);
      expect(note.view.decision?.kind).toBe(isEarly ? "conflict" : undefined);
      if (isEarly) return expect(server.content.body).toBe("mine");
      expect(() => server.arrivals[0]?.()).toThrow("conflict");
      expect(await note.save()).toBe(true);
      const [aside] = (await notes.leftBehind()) as [UnsavedText];
      expect(await note.hasSaved(aside)).toBe(false);
      expect(aside.changes.body).toBe("mine");
    });
  }

  it("stays in its place as long as the server does not answer", async () => {
    const note = await enter();
    note.edit({ body: "mine" });
    server.before = [lose, lose];
    await note.save();
    await expect(note.takeUp(left({ body: "old mine" }))).rejects.toThrow("cut");
    expect(note.view).toMatchObject({ isDirty: true, draft: { body: "mine" } });
    expect(store.bodies).toEqual(["mine"]);
  });
});

describe("an answer to a question", () => {
  const ask = async (theirs: Partial<EditingView["draft"]> = {}) => {
    const note = await enter();
    note.edit({ body: "mine" });
    server.changeElsewhere({ body: "theirs", ...theirs });
    await note.save();
    return note;
  };

  it("does not make a note visible that the page shows as hidden", async () => {
    startHidden();
    const note = await ask({ hidden: false });
    expect(note.view.canAgentsRead).toBe(true);
    expect(await note.keepMine()).toBe(true);
    expect(note.view).toMatchObject({ draft: { hidden: true }, canAgentsRead: false });
    expect(server.content.hidden).toBe(true);
  });

  it("does not make a note visible that was hidden elsewhere", async () => {
    const note = await ask({ hidden: true });
    expect(await note.keepMine()).toBe(true);
    expect(server.content).toMatchObject({ hidden: true, body: "mine" });
  });

  it("leaves a text that can be edited if the note is in the trash by then", async () => {
    const note = await ask();
    server.deleted = true;
    server.revisionNumber++;
    await note.readAgain();
    await note.editByHand();
    expect(note.view.decision?.kind).toBe("in trash");
    expect(isReadOnly(note.view)).toBe(false);
  });

  it("is kept in the browser at once", async () => {
    const note = await ask();
    await note.editByHand();
    expect([...store.texts.values()][0]?.revision).toBe("r2");
  });

  it("is not called readable if both sides have hidden the note", async () => {
    const note = await enter();
    note.edit({ body: "mine", hidden: true });
    server.changeElsewhere({ body: "theirs", hidden: true });
    await note.save();
    expect(note.view).toMatchObject({ decision: { kind: "conflict" }, canAgentsRead: false });
  });
});

describe("the question about a text that was brought back", () => {
  const keptBy = (tab: string) => [...store.texts.values()].find((text) => text.tab === tab) as UnsavedText;
  const ask = async () => {
    const note = await enter();
    await note.takeUp(left({ body: "old mine" })); // It started before "one".
    expect(note.view.decision?.kind).toBe("conflict");
    return note;
  };
  /** Another tab loses a request and is closed, so the open note sends a barrier. */
  const askThroughBarrier = async () => {
    const note = await ask();
    const other = await enter(openIn("tab2"));
    other.edit({ title: "Elm" });
    server.before = [lose];
    await other.save();
    await settle();
    expect(await note.block(keptBy("tab2"))).toBe(true);
    expect(note.view.decision?.kind).toBe("conflict");
    return note;
  };
  const expectQuestion = async (note: NoteEditing) => {
    expect(await note.save()).toBe(false);
    expect(note.view).toMatchObject({ draft: { body: "old mine" }, decision: { kind: "conflict" } });
    expect(server.content.body).toBe("one");
  };

  it("comes again in a later tab, although a barrier has made a new version", async () => {
    await askThroughBarrier();
    await settle();
    expect(keptBy("tab1").revision).toBe("");
    const later = await enter(openIn("tab3"));
    await later.takeUp(keptBy("tab1"));
    await expectQuestion(later);
  });

  it("comes again in the same tab, after another text was brought back in between", async () => {
    const note = await askThroughBarrier();
    await note.takeUp(keptBy("tab2"));
    expect(note.view.decision).toBe(null);
    await note.takeUp(keptBy("aside"));
    await expectQuestion(note);
  });

  it("comes again after the note was hidden during the question and shown elsewhere", async () => {
    const note = await ask();
    await note.hide();
    await settle();
    server.changeElsewhere({ hidden: false });
    const later = await enter(openIn("tab3"));
    await later.takeUp(keptBy("tab1"));
    await expectQuestion(later);
  });

  it("is over once it is answered: what is typed then started from theirs", async () => {
    const note = await ask();
    await note.editByHand();
    note.edit({ body: "both" });
    await settle();
    expect(keptBy("tab1").revision).toBe("r1");
    const later = await enter(openIn("tab3"));
    await later.takeUp(keptBy("tab1"));
    expect(later.view.decision).toBe(null);
  });
});

describe("an answer that was given while a text is brought back", () => {
  for (const answer of ["keepMine", "takeTheirs", "editByHand"] as const) {
    it(`does not count for the question about that text (${answer})`, async () => {
      const note = await enter();
      note.edit({ title: "Elm" });
      server.changeElsewhere({ title: "Ash" });
      await note.save();
      const bringing = note.takeUp(left({ body: "old mine" }));
      const answering = note[answer]();
      await Promise.all([bringing, answering]);
      await note.save();
      expect(note.view).toMatchObject({
        draft: { title: "Ash", body: "old mine" },
        decision: { kind: "conflict" },
        comparedWith: null,
      });
      expect(server.content).toMatchObject({ title: "Ash", body: "one" });
      expect([...store.texts.values()].find(({ tab }) => tab === "aside")?.changes).toEqual({ title: "Elm" });
      await note[answer](); // Now the user has seen it.
      expect(note.view.decision).toBe(null);
      expect(note.view.draft.body).toBe(answer === "takeTheirs" ? "one" : "old mine");
    });
  }

  it("does not count for a later question that looks the same, about a text that needed none at first", async () => {
    const note = await enter();
    note.edit({ title: "Elm" });
    server.changeElsewhere({ title: "Ash" });
    await note.save();
    server.changeElsewhere({ body: "two" });
    const doubt = { revision: "B".repeat(26), from: "r3", content: { ...server.content, body: "two and mine" } };
    const bringing = note.takeUp({ ...left({ body: "two and mine" }, "r3"), doubts: [doubt] });
    const saving = note.save();
    const keeping = note.keepMine();
    // After the barrier, the change of someone else is taken back.
    server.before = [() => {}, () => server.changeElsewhere({ body: "one" })];
    await Promise.all([bringing, saving, keeping]);
    expect(note.view).toMatchObject({ draft: { body: "two and mine" }, decision: { kind: "conflict" } });
    expect(server.content.body).toBe("one");
  });
});

// Decided: when in doubt the note stays hidden. The box and the warning show it before the save.
it("a text that is brought back leaves the note hidden, although it was made visible elsewhere", async () => {
  startHidden();
  const note = await enter();
  note.edit({ body: "mine" });
  server.changeElsewhere({ hidden: false, body: "theirs" });
  await note.save();
  expect(note.view.decision?.kind).toBe("conflict");
  await note.takeUp(left({ body: "theirs and more" }, "r2"));
  expect(note.view).toMatchObject({ decision: null, canAgentsRead: true, draft: { hidden: true } });
  expect(server.content.hidden).toBe(false);
  expect(await note.save()).toBe(true);
  expect(server.content).toMatchObject({ hidden: true, body: "theirs and more" });
});

for (const revision of ["r0", "the current one"]) {
  it(`an old title stays an alias when a text is brought back before the note was read again (${revision})`, async () => {
    const note = await enter();
    note.edit({ title: "Big oak" });
    server.beforeRead = [lose];
    expect(await note.save()).toBe(true);
    const isDecided = revision !== "r0";
    await note.takeUp(left({ body: "old mine" }, isDecided ? note.view.base.revision : "r0"));
    if (!isDecided) await note.keepMine();
    note.edit({ aliases: [...note.view.draft.aliases, "Quercus"] });
    await note.save();
    expect(server.content.aliases).toContain("Oak");
  });
}

describe("a text that was brought back keeps an old title that the server has added", () => {
  it("after a rename elsewhere", async () => {
    const note = await enter();
    note.edit({ aliases: ["Tree"] });
    await settle();
    await server.change("oak", "r1", { title: "Elm" }, "A".repeat(26));
    const later = await enter(openIn("tab2"));
    await later.takeUp((await store.all())[0] as UnsavedText);
    expect(later.view.decision?.kind).toBe("conflict");
    expect(await later.keepMine()).toBe(true);
    expect(server.content).toMatchObject({ title: "Elm", aliases: ["Tree", "Oak"] });
  });
  it("after a rename of its own whose result was not read", async () => {
    const note = await enter();
    note.edit({ title: "Elm" });
    server.beforeRead = [lose];
    expect(await note.save()).toBe(true);
    note.edit({ aliases: ["Tree"] });
    await settle();
    const later = await enter(openIn("tab2"));
    await later.takeUp((await store.all())[0] as UnsavedText);
    expect(await later.save()).toBe(true);
    expect(server.content).toMatchObject({ title: "Elm", aliases: ["Tree", "Oak"] });
  });
  it("but not without the earlier list, which copies of an older page lack", async () => {
    server.content = { ...server.content, aliases: ["Tree"] };
    const note = await enter();
    await note.takeUp(left({ aliases: ["Wood"] }, "r1"));
    expect(note.view.draft.aliases).toEqual(["Wood"]);
  });
  it("but not one that the user has removed", async () => {
    server.content = { ...server.content, aliases: ["Tree", "Wood"] };
    const note = await enter();
    note.edit({ aliases: ["Wood"] });
    await settle();
    const later = await enter(openIn("tab2"));
    await later.takeUp((await store.all())[0] as UnsavedText);
    expect(await later.save()).toBe(true);
    expect(server.content.aliases).toEqual(["Wood"]);
  });
});

describe("the copy in the browser", () => {
  it("goes when reading again shows that nothing is unsaved", async () => {
    const note = await enter();
    note.edit({ body: "theirs" });
    await settle();
    server.changeElsewhere({ body: "theirs" });
    await note.readAgain();
    expect(note.view.isDirty).toBe(false);
    expect(store.texts.size).toBe(0);
  });

  it("of a text that was set aside is offered at once, under a new key for each write", async () => {
    const note = await enter();
    note.edit({ body: "first" });
    store.delay = 50;
    void note.takeUp(left({ body: "old mine" }, "r1"));
    await settle(20);
    note.edit({ body: "first and more" });
    await settle();
    const aside = (await notes.leftBehind()).filter(({ tab }) => tab === "aside");
    expect(aside.map(({ key, changes }) => [key.split("/").at(-1), changes.body])).toEqual([
      ["aside-2", "first and more"],
    ]);
  });

  it("is removed even if its writing was called failed and ended later", async () => {
    let text: string | null = "typed";
    const keeper = new Keeper(
      {
        ...store,
        put: async (copy) => {
          store.texts.set(copy.key, copy); // It arrives all the same.
          throw new Error("no answer in time");
        },
      },
      "key",
      () => (text === null ? null : { ...left({ body: text }) }),
      () => {},
    );
    await keeper.keep();
    expect(keeper.hasFailed).toBe(true);
    text = null;
    await keeper.keep();
    expect(store.texts.size).toBe(0);
  });
});

describe("the notes that were left", () => {
  it("are not named while they are being saved", async () => {
    const note = await enter();
    note.edit({ body: "two" });
    server.before = [() => new Promise(() => {})];
    notes.leave(note);
    await settle();
    expect(notes.left).toEqual([]);
  });

  it("are not named after the logout", async () => {
    const note = await enter();
    note.edit({ body: "two" });
    server.before = [lose];
    notes.leave(note);
    await settle();
    expect(notes.left).toEqual([note]);
    await notes.forgetAll();
    note.edit({ body: "three" });
    expect(notes.left).toEqual([]);
  });

  it("get a link where their text is already open", async () => {
    const note = await enter();
    note.edit({ body: "typed" });
    await notes.append("oak", "[leaf](attachment:1)");
    expect(note.view.draft.body).toBe("typed\n[leaf](attachment:1)");
  });
});

it("reading the same revision again keeps what is typed", async () => {
  const note = await enter();
  note.edit({ body: "two" });
  await note.readAgain();
  expect(note.view).toMatchObject({ draft: { body: "two" }, isDirty: true, decision: null });
});
