import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  type ConflictServer,
  Conflicts,
  type ShownConflict,
  titleBeforeConflict,
  titleToAdd,
  UnsavedText,
  withOtherVersion,
} from "./conflicts";
import type { NoteContent } from "./content";
import { FakeServer, lose, refusal } from "./fakes";

const ofDevice = "Oak (conflict, 2026-12-26, laptop)";
let first: FakeServer;
let other: FakeServer;
let server: ConflictServer;
let conflicts: Conflicts;
/** The notes whose text cannot be saved. */
let unsaved: Set<string>;

const noteOf = (id: string) => (id === first.id ? first : other);

beforeEach(() => {
  first = new FakeServer("oak");
  other = new FakeServer("elm");
  other.content = { ...first.content, title: ofDevice, kind: "topic", body: "two", properties: [["height", "2.0"]] };
  unsaved = new Set();
  const stored = new Map<string, string>();
  vi.stubGlobal("sessionStorage", {
    getItem: (key: string) => stored.get(key) ?? null,
    setItem: (key: string, value: string) => stored.set(key, value),
  });
  server = {
    conflicts: async () => {
      if (other.isPurged || other.deleted || other.content.title !== ofDevice) return { data: [], total: 0 };
      const conflict = (await other.read()).summary;
      return { data: [{ conflict, first: first.isPurged ? null : (await first.read()).summary }], total: 1 };
    },
    read: (id: string) => noteOf(id).read(),
    change: (id, ...rest) => noteOf(id).change(id, ...rest),
    remove: (id, from) => noteOf(id).remove(id, from),
    restore: (id, options) => noteOf(id).restore(id, options),
  };
  openTab();
});

/** Starts as after a reload: only the storage of the browser is left. */
function openTab(): void {
  conflicts = new Conflicts(server, async (id) => !unsaved.has(id));
}

async function show(): Promise<ShownConflict> {
  const shown = await conflicts.read("elm");
  if (!shown) throw new Error("there is no conflict");
  return shown;
}

describe("the three choices", () => {
  it("keeps the current version", async () => {
    await conflicts.keepCurrent(await show());
    expect(first.sent).toEqual([]);
    expect(other.deleted).toBe(true);
    expect(await conflicts.read("elm")).toBeNull();
  });

  it("uses the other version", async () => {
    await conflicts.takeOther(await show());
    expect(first.content).toMatchObject({ title: "Oak", kind: "topic", body: "two", properties: [["height", "2.0"]] });
    expect(other.deleted).toBe(true);
  });

  it("never shows agents a hidden text, not even for a moment", async () => {
    other.content = { ...other.content, hidden: true };
    await conflicts.takeOther(await show());
    expect(first.sent).toEqual([expect.objectContaining({ body: "two", hidden: true })]);
  });

  it("keeps both", async () => {
    await conflicts.keepBoth(await show(), "Elm");
    expect(other.content).toMatchObject({ title: "Elm", body: "two" });
    expect([first.sent, first.deleted, other.deleted]).toEqual([[], false, false]);
    expect(await conflicts.read("elm")).toBeNull();
  });
});

describe("a note that has changed since the page showed it", () => {
  const choices = {
    keepCurrent: (shown: ShownConflict) => conflicts.keepCurrent(shown),
    takeOther: (shown: ShownConflict) => conflicts.takeOther(shown),
  };
  for (const [name, choose] of Object.entries(choices)) {
    for (const changed of ["oak", "elm"]) {
      it(`${name} changes nothing if ${changed} has changed`, async () => {
        const shown = await show();
        noteOf(changed).changeElsewhere({ body: "later" });
        await expect(choose(shown)).rejects.toMatchObject({ kind: "conflict" });
        expect([first.deleted, other.deleted]).toEqual([false, false]);
        expect(noteOf(changed).content.body).toBe("later");
        expect(first.content.kind).toBe("note");
      });
    }
  }

  it("does not put both into the trash", async () => {
    const shown = await show();
    first.deleted = true;
    first.changeElsewhere({});
    await expect(conflicts.keepCurrent(shown)).rejects.toMatchObject({ kind: "conflict" });
    expect(other.deleted).toBe(false);
  });

  it("does not rename a version that was not shown", async () => {
    const shown = await show();
    other.changeElsewhere({ body: "later" });
    await expect(conflicts.keepBoth(shown, "Elm")).rejects.toMatchObject({ kind: "conflict" });
    expect(other.content.title).toBe(ofDevice);
  });
});

describe("a step that fails", () => {
  it("keeps the conflict open, and a second try only does the rest", async () => {
    other.before = [
      () => {
        throw refusal(503, "in_use");
      },
    ];
    await expect(conflicts.takeOther(await show())).rejects.toMatchObject({ kind: "in_use" });
    expect([first.content.body, other.deleted]).toEqual(["two", false]);
    await conflicts.takeOther(await show());
    expect([first.sent.length, other.deleted]).toEqual([1, true]);
  });

  it("goes on if only the answer to the first step was lost", async () => {
    first.after = [lose];
    await conflicts.takeOther(await show());
    expect([first.content.body, first.sent.length, other.deleted]).toEqual(["two", 1, true]);
  });

  it("stops if the first step may still arrive, and nothing arrives twice", async () => {
    first.before = [lose];
    await expect(conflicts.takeOther(await show())).rejects.toThrow("cut");
    expect([first.content.body, other.deleted]).toEqual(["one", false]);
    await conflicts.takeOther(await show());
    expect(() => first.arrivals[0]?.()).toThrow("conflict");
    expect([first.content.body, other.deleted]).toEqual(["two", true]);
  });

  it("finds the conflict settled if only the last answer was lost", async () => {
    other.after = [lose];
    await expect(conflicts.keepCurrent(await show())).rejects.toThrow("cut");
    expect(await conflicts.read("elm")).toBeNull();
  });
});

describe("a request without an answer that can still arrive", () => {
  const next = {
    keepCurrent: async () => conflicts.keepCurrent(await show()),
    keepBoth: async () => conflicts.keepBoth(await show(), "Elm"),
  };

  /** The browser gives up, and the server has not got the request yet. */
  async function loseUseOfOther(): Promise<void> {
    first.before = [lose];
    await expect(conflicts.takeOther(await show())).rejects.toThrow("cut");
  }

  for (const [name, choose] of Object.entries(next)) {
    it(`cannot undo ${name}`, async () => {
      await loseUseOfOther();
      await choose();
      expect(() => first.arrivals[0]?.()).toThrow("conflict");
      expect([first.content.body, await conflicts.read("elm")]).toEqual(["one", null]);
    });

    it(`cannot undo ${name} after a reload`, async () => {
      await loseUseOfOther();
      openTab();
      await choose();
      expect(() => first.arrivals[0]?.()).toThrow("conflict");
      expect(first.content.body).toBe("one");
    });

    it(`stops ${name} if it cannot be ended, until it can`, async () => {
      await loseUseOfOther();
      for (const failure of [lose, () => Promise.reject(refusal(503, "in_use"))]) {
        first.before = [failure];
        await expect(choose()).rejects.toThrow();
        expect([other.deleted, other.content.title]).toEqual([false, ofDevice]);
      }
      await choose();
      for (const arrive of first.arrivals.slice(0, 3)) expect(arrive).toThrow("conflict");
      expect(first.content.body).toBe("one");
    });

    it(`stops ${name} if it has arrived meanwhile, and shows what is so`, async () => {
      await loseUseOfOther();
      const shown = await show();
      first.arrivals[0]?.();
      const choice = name === "keepBoth" ? conflicts.keepBoth(shown, "Elm") : conflicts.keepCurrent(shown);
      await expect(choice).rejects.toMatchObject({ kind: "conflict" });
      expect((await show()).first?.content.body).toBe("two");
    });
  }

  it("is remembered before it leaves, because a page can be reloaded while it is on its way", async () => {
    const shown = await show();
    first.before = [
      () => {
        openTab();
        return lose();
      },
    ];
    await expect(conflicts.takeOther(shown)).rejects.toThrow("cut");
    await conflicts.keepCurrent(await show());
    expect(() => first.arrivals[0]?.()).toThrow("conflict");
    expect([first.content.body, other.deleted]).toEqual(["one", true]);
  });

  it("goes on if only the answer to its end was lost", async () => {
    await loseUseOfOther();
    first.after = [lose];
    await conflicts.keepCurrent(await show());
    expect([first.sent.length, other.deleted]).toEqual([2, true]);
  });

  it("cannot move the other version to the trash after the user has taken the first one out", async () => {
    first.deleted = true;
    other.before = [lose];
    await expect(conflicts.keepCurrent(await show())).rejects.toThrow("cut");
    await conflicts.restoreFirst(await show());
    expect(() => other.arrivals[0]?.()).toThrow("conflict");
    expect(other.deleted).toBe(false);
  });

  it("cannot rename the other version while its text is put into the first one", async () => {
    other.before = [lose];
    await expect(conflicts.keepBoth(await show(), "Elm")).rejects.toThrow("cut");
    first.before = [() => expect(() => other.arrivals[0]?.()).toThrow("conflict")];
    await conflicts.takeOther(await show());
    expect([first.content.body, other.deleted, other.content.title]).toEqual(["two", true, ofDevice]);
  });

  it("is waited for if the page is opened again while the choice is at work", async () => {
    const shown = await show();
    let goOn = () => {};
    first.beforeRead = [() => new Promise<void>((resolve) => (goOn = resolve))];
    first.before = [lose];
    const earlier = expect(conflicts.takeOther(shown)).rejects.toThrow("cut");
    const later = conflicts.keepCurrent(shown);
    await new Promise((resolve) => setTimeout(resolve));
    expect(other.deleted).toBe(false);
    goOn();
    await Promise.all([earlier, later]);
    expect(() => first.arrivals[0]?.()).toThrow("conflict");
    expect([first.content.body, other.deleted]).toEqual(["one", true]);
  });

  it("adds no revision if every answer came", async () => {
    other.before = [() => Promise.reject(refusal(503, "in_use"))];
    await expect(conflicts.keepCurrent(await show())).rejects.toMatchObject({ kind: "in_use" });
    await conflicts.keepCurrent(await show());
    expect([first.sent, other.sent, other.deleted]).toEqual([[], [], true]);
  });
});

it("finds the conflict if the address has capital letters", async () => {
  expect((await conflicts.read("ELM"))?.other.summary.id).toBe("elm");
});

it("changes nothing while one of the notes has a text that is not saved", async () => {
  for (const id of ["oak", "elm"]) {
    unsaved = new Set([id]);
    const shown = await show();
    for (const choice of [conflicts.keepCurrent(shown), conflicts.takeOther(shown), conflicts.keepBoth(shown, "Elm")])
      await expect(choice).rejects.toBeInstanceOf(UnsavedText);
  }
  expect([first.sent, other.sent, other.deleted]).toEqual([[], [], false]);
});

it("settles a conflict whose first note was removed for good", async () => {
  first.isPurged = true;
  const shown = await show();
  expect(shown.first).toBeNull();
  await conflicts.keepCurrent(shown);
  expect(other.deleted).toBe(true);
});

it("takes the first note out of the trash", async () => {
  first.deleted = true;
  await conflicts.restoreFirst(await show());
  expect((await show()).first?.summary.deleted).toBeNull();
});

it("counts the choices, so that the open conflicts are counted again", async () => {
  let told = 0;
  conflicts.subscribe(() => told++);
  await conflicts.keepCurrent(await show());
  expect([told, conflicts.choices]).toEqual([1, 1]);
});

describe("the note with the other version", () => {
  const note = (part: Partial<NoteContent>): NoteContent => ({
    title: "Oak",
    kind: "note",
    body: "",
    aliases: [],
    hidden: false,
    properties: [],
    ...part,
  });

  it("keeps its title, and gets the other titles that links use", () => {
    const result = withOtherVersion(
      note({ aliases: ["Tree"] }),
      note({ title: ofDevice, aliases: ["Oak", "Elm", "Tree"] }),
    );
    expect([result.title, result.aliases]).toEqual(["Oak", ["Tree", "Elm"]]);
  });

  it("names the title of the device only if it is added", () => {
    const ofBirch = "Birch (conflict, 2026-12-26, laptop)";
    expect(titleToAdd(note({}), note({ title: ofBirch, aliases: ["Elm", "Birch"] }))).toBe("Birch");
    expect(titleToAdd(note({}), note({ title: ofBirch, aliases: ["Birch with a long title"] }))).toBe(
      "Birch with a long title",
    );
    expect(titleToAdd(note({ aliases: ["Birch"] }), note({ title: ofBirch }))).toBeUndefined();
    expect(titleToAdd(note({}), note({ title: ofDevice, aliases: ["Elm"] }))).toBeUndefined();
  });

  it("is hidden if one of the two is", () => {
    expect(withOtherVersion(note({ hidden: true }), note({})).hidden).toBe(true);
    expect(withOtherVersion(note({}), note({ hidden: true })).hidden).toBe(true);
    expect(withOtherVersion(note({}), note({})).hidden).toBe(false);
  });
});

it("finds the title from before the conflict", () => {
  expect(titleBeforeConflict(ofDevice)).toBe("Oak");
  expect(titleBeforeConflict("Oak (conflict, 2026-12-26, laptop (old))")).toBe("Oak");
  expect(titleBeforeConflict(`${ofDevice.replace("Oak", ofDevice)}`)).toBe(ofDevice);
  expect(titleBeforeConflict("Oak")).toBe("Oak");
});
