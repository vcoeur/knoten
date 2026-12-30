import { describe, expect, it } from "vitest";
import type { LoadedNote } from "../api/client";
import { compare, type Known } from "./compare";
import type { NoteContent } from "./content";
import type { Decision } from "./editing";

// What another version of a note means for the text of the user, case by case.

const start: NoteContent = { title: "Oak", kind: "note", body: "one", aliases: [], hidden: false, properties: [] };
const version = (revision: string, content: Partial<NoteContent> = {}, deleted: string | null = null) =>
  ({ summary: { id: "oak", deleted }, revision, content: { ...start, ...content } }) as LoadedNote;
const base = version("r1");
const mine = { ...start, body: "mine" };
const doubt = { revision: "mine", from: "r1", content: mine };
const known = (part: Partial<Known> = {}): Known => ({ base, draft: mine, decision: null, doubts: [doubt], ...part });
const unfinished: Decision = { kind: "unfinished", property: "p" };
const question: Decision = { kind: "conflict", theirs: version("r2"), changedBy: "r2" };
const saved = { doubt, content: { ...mine, kind: "tidied" } };
const theirs = version("r3", { body: "theirs" });
const hiddenBase = version("r1", { hidden: true });

interface Case {
  known: Known;
  found: LoadedNote;
  saved?: typeof saved;
  next: Partial<Known>;
  hasMore?: boolean;
}
const cases: Record<string, Case> = {
  "has all of it: nothing is left": {
    known: known({ decision: question }),
    found: version("r3", { body: "mine" }),
    next: { draft: mine, decision: null },
  },
  "is a change of this page, and more was typed: the rest goes on top": {
    known: known({ draft: { ...mine, title: "Elm" } }),
    found: version("mine", saved.content),
    saved,
    next: { draft: { ...saved.content, title: "Elm" }, decision: null },
    hasMore: true,
  },
  "is only another state of what the user did not change: it is taken over": {
    known: known({ decision: unfinished }),
    found: version("r3"),
    next: { draft: mine, decision: unfinished },
    hasMore: true,
  },
  "has a text of someone else: the page asks": {
    known: known(),
    found: theirs,
    next: { base, draft: mine, decision: { kind: "conflict", theirs, changedBy: "who" } },
  },
  "has a text of someone else on top of a saved doubt: that one is counted as saved": {
    known: known({ draft: { ...mine, title: "Elm" } }),
    found: theirs,
    saved,
    next: {
      base,
      draft: { ...saved.content, title: "Elm" },
      decision: { kind: "conflict", theirs, changedBy: "who" },
      doubts: [{ ...doubt, content: saved.content }],
    },
  },
  "comes during a question, on top of a saved doubt: that one is counted as saved": {
    known: known({ draft: { ...mine, title: "Elm" }, decision: question }),
    found: theirs,
    saved,
    next: {
      base,
      draft: { ...saved.content, title: "Elm" },
      decision: { kind: "conflict", theirs, changedBy: "who" },
      doubts: [{ ...doubt, content: saved.content }],
    },
  },
  "comes during a question: the question stays": {
    known: known({ decision: question }),
    found: version("r3"),
    next: { base, draft: mine, decision: { kind: "conflict", theirs: version("r3"), changedBy: "who" } },
  },
  "is in the trash": {
    known: known(),
    found: version("r3", {}, "now"),
    next: { base, draft: mine, decision: { kind: "in trash", theirs: version("r3", {}, "now") } },
  },
  "is in the trash, with a saved doubt": {
    known: known({ draft: { ...mine, title: "Elm" } }),
    found: version("r3", saved.content, "now"),
    saved,
    next: {
      base,
      draft: { ...saved.content, title: "Elm" },
      decision: { kind: "in trash", theirs: version("r3", saved.content, "now") },
      doubts: [{ ...doubt, content: saved.content }],
    },
  },
  "is hidden, as the user wants it: there is nothing to ask": {
    known: known({ draft: { ...mine, hidden: true } }),
    found: version("r3", { hidden: true }),
    next: { draft: { ...mine, hidden: true }, decision: null },
    hasMore: true,
  },
  "was made visible, and the user wants it hidden: the page asks": {
    known: known({ base: hiddenBase, draft: { ...mine, hidden: true }, doubts: [] }),
    found: version("r3"),
    next: { base: hiddenBase, decision: { kind: "conflict", theirs: version("r3"), changedBy: "who" } },
  },
  "is the same version: what is in doubt can still arrive": {
    known: known({ draft: start }),
    found: version("r1"),
    next: { draft: start, decision: null, doubts: [doubt] },
  },
};

describe("the version that was found", () => {
  for (const [name, { known, found, saved = null, next, hasMore = false }] of Object.entries(cases)) {
    it(name, () => {
      const before = structuredClone(known);
      expect(compare(known, found, saved, "who")).toEqual({
        next: { ...known, base: found, doubts: [], ...next },
        hasMore,
      });
      expect(known).toEqual(before);
    });
  }
});
