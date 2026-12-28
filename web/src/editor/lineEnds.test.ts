// @vitest-environment jsdom
import "./testing/dom";
import {
  cursorCharLeft,
  cursorCharRight,
  cursorDocEnd,
  cursorDocStart,
  cursorGroupLeft,
  cursorGroupRight,
  cursorLineEnd,
  cursorLineStart,
  deleteCharBackwardStrict,
  deleteCharForward,
  deleteGroupBackward,
  deleteGroupForward,
  deleteToLineEnd,
  deleteToLineStart,
  redo,
  selectAll,
  selectCharLeft,
  selectCharRight,
  selectGroupLeft,
  selectGroupRight,
  selectLineEnd,
  undo,
} from "@codemirror/commands";
import { EditorState } from "@codemirror/state";
import { type Command, EditorView } from "@codemirror/view";
import { afterEach, describe, expect, it } from "vitest";
import { commands, insertLineBreak } from "./commands";
import { lineEnds } from "./lineEnds";
import { markdownLanguage } from "./markdown";
import { Random } from "./testing/random";

// More rounds can be asked for with KNOTEN_ROUNDS.
const rounds = Number(process.env.KNOTEN_ROUNDS ?? 100);
const views: EditorView[] = [];
afterEach(() => {
  for (const view of views.splice(0)) view.destroy();
});

function open(doc: string): EditorView {
  const state = EditorState.create({ doc, extensions: [lineEnds, commands, markdownLanguage] });
  const view = new EditorView({ state, parent: document.body });
  views.push(view);
  return view;
}

const textOf = (view: EditorView) => view.state.sliceDoc();

const words = [
  "a",
  "Word",
  " ",
  "  ",
  "\t",
  "é",
  "😀",
  "👨‍👩‍👧",
  "\u2028",
  "\u00a0",
  "- ",
  "> ",
  "1. ",
  "- [ ] ",
  "# ",
  "**b**",
];
const allEnds = ["\n", "\r\n", "\r", "\n\n", "\r\n\r\n", "\n\r", "\r\r\n", "\ufeff"];

const fixed = {
  "CR LF": "one\r\ntwo\r\n\r\nthree\r\n",
  "a single CR": "one\rtwo\r\rthree\r",
  "mixed line ends": "one\r\ntwo\nthree\rfour\n\r\n",
  "no last line end": "one\r\ntwo",
  tabs: "\tone\n\t\ttwo\t\n",
  "spaces at line ends": "one  \r\ntwo \n   \n",
  "a byte order mark": "\ufeffone\r\ntwo\n",
  "U+2028": "one\u2028two\u2029\r\n",
  emoji: "👨‍👩‍👧 one 😀\r\n🇫🇷\n",
  nothing: "",
};

/** What the user means by an edit, in a plain string: a CR LF is one character, and new lines end as their neighbours. */
function edited(text: string, from: number, to: number, insert: string): string {
  const outside = (position: number) => (text.slice(position - 1, position + 1) === "\r\n" ? position - 1 : position);
  const before = text.lastIndexOf("\n", from - 1);
  let end = text.indexOf("\n", from);
  if (end < 0) end = before; // In the last line, the line end before counts.
  const lineEnd = end > 0 && text[end - 1] === "\r" ? "\r\n" : "\n";
  return text.slice(0, outside(from)) + insert.replaceAll("\n", lineEnd) + text.slice(outside(to));
}

function expectOutsideLineEnds(view: EditorView) {
  const text = textOf(view);
  for (const position of [view.state.selection.main.anchor, view.state.selection.main.head]) {
    expect(text.slice(position - 1, position + 1)).not.toBe("\r\n");
  }
}

describe("a text", () => {
  for (const [name, text] of Object.entries(fixed)) {
    it(`with ${name} stays as it is`, () => {
      const view = open(text);
      expect(textOf(view)).toBe(text);
      for (const move of [cursorDocEnd, cursorCharLeft, cursorDocStart, cursorCharRight, cursorLineEnd, selectAll])
        move(view);
      expect(textOf(view)).toBe(text);
    });

    it(`with ${name} is the same after each edit is undone`, () => {
      for (let position = 0; position <= text.length; position++) {
        const view = open(text);
        for (const command of [insertLineBreak, deleteCharBackwardStrict, deleteCharForward, deleteGroupForward]) {
          view.dispatch({ selection: { anchor: position } });
          command(view);
          undo(view);
          expect(textOf(view)).toBe(text);
        }
      }
    });
  }
});

describe("random edits", () => {
  it("change what a plain string says, and nothing else", () => {
    for (let seed = 0; seed < rounds; seed++) {
      const random = new Random(seed);
      const start = random.text([...words, ...allEnds], 30);
      const view = open(start);
      let want = start;
      for (let step = 0; step < 25; step++) {
        const from = random.below(want.length + 1);
        const to = random.below(3) === 0 ? from : Math.min(want.length, from + random.below(8));
        const insert = random.text([...words, "\n"], 3);
        view.dispatch({ changes: { from, to, insert }, userEvent: "input" });
        want = edited(want, from, to, insert);
        expect(textOf(view), `seed ${seed}, step ${step}`).toBe(want);
      }
      while (undo(view));
      expect(textOf(view), `seed ${seed}, all undone`).toBe(start);
      while (redo(view));
      expect(textOf(view), `seed ${seed}, all done again`).toBe(want);
      view.destroy();
    }
  }, 600_000);
});

const keys: Command[] = [
  cursorCharLeft, cursorCharRight, cursorGroupLeft, cursorGroupRight, cursorLineStart, cursorLineEnd, selectCharLeft,
  selectCharRight, selectGroupLeft, selectGroupRight, selectLineEnd, deleteCharBackwardStrict, deleteCharForward,
  deleteGroupBackward, deleteGroupForward, deleteToLineEnd, deleteToLineStart, insertLineBreak, insertLineBreak,
]; // biome-ignore format: a list

// Half of a joined emoji, as deleting can leave it, joins with the CR for the cursor. That moves the cursor, not the text.
const wholeWords = words.filter((word) => !word.includes("\u200d"));

describe("the keyboard", () => {
  it("does the same in a note with CR LF as in one with LF", () => {
    for (let seed = 0; seed < rounds; seed++) {
      const random = new Random(seed);
      const plain = `x\n${random.text([...wholeWords, "\n", "\n\n"], 30)}\nx\n`;
      const start = plain.replaceAll("\n", "\r\n");
      const [withLf, withCrLf] = [open(plain), open(start)];
      const position = random.below(plain.length - 4) + 2;
      withLf.dispatch({ selection: { anchor: position } });
      withCrLf.dispatch({ selection: { anchor: plain.slice(0, position).replaceAll("\n", "\r\n").length } });
      let done = "";
      for (let step = 0; step < 40 && withLf.state.doc.lines > 2; step++) {
        if (random.below(4) === 0) {
          const typed = random.pick(wholeWords);
          for (const view of [withLf, withCrLf])
            view.dispatch(view.state.replaceSelection(typed), { userEvent: "input.type" });
        } else {
          const key = random.pick(keys); // Not undo: which edits it takes together depends on the time.
          done = `${key.name || keys.indexOf(key)} at ${withLf.state.selection.main.head} in ${JSON.stringify(textOf(withLf))}`;
          for (const view of [withLf, withCrLf]) key(view);
        }
        const context = `seed ${seed}, step ${step}, ${done}`;
        expect(textOf(withCrLf), context).toBe(textOf(withLf).replaceAll("\n", "\r\n"));
        const head = textOf(withCrLf).slice(0, withCrLf.state.selection.main.head);
        expect(head.replaceAll("\r\n", "\n").length, context).toBe(withLf.state.selection.main.head);
        expectOutsideLineEnds(withCrLf);
      }
      while (undo(withCrLf));
      expect(textOf(withCrLf), `seed ${seed}, all undone`).toBe(start);
      withLf.destroy();
      withCrLf.destroy();
    }
  }, 600_000);

  it("never leaves the cursor inside a line end, or a line end without its CR", () => {
    for (let seed = 0; seed < rounds; seed++) {
      const random = new Random(seed);
      const start = random.text([...words, ...allEnds], 30);
      const view = open(start);
      for (let step = 0; step < 40; step++) {
        random.pick([...keys, undo, redo])(view);
        expectOutsideLineEnds(view);
      }
      while (undo(view));
      expect(textOf(view), `seed ${seed}`).toBe(start);
      view.destroy();
    }
  }, 600_000);
});

describe("Enter", () => {
  const cases: [name: string, before: string, after: string][] = [
    ["goes on with a list", "- a|", "- a\n- |"],
    ["goes on with a task", "  - [x] a|b", "  - [x] a\n  - [ ] |b"],
    ["counts on, and leaves the other numbers", "1. a|\n2. b", "1. a\n2. |\n2. b"],
    ["goes on with a quote", "> a|", "> a\n> |"],
    ["ends a list", "- a\n- |", "- a\n|"],
    ["keeps the spaces around the cursor", "a | b  ", "a \n| b  "],
    ["only breaks the line in front of the signs", "|- a", "\n|- a"],
    ["copies only the indent in code", "```\n  - a|\n```", "```\n  - a\n  |\n```"],
  ];
  for (const [name, before, after] of cases) {
    it(name, () => {
      const view = open(before.replace("|", ""));
      view.dispatch({ selection: { anchor: before.indexOf("|") } });
      insertLineBreak(view);
      const { head } = view.state.selection.main;
      const text = textOf(view);
      expect(`${text.slice(0, head)}|${text.slice(head)}`).toBe(after);
    });
  }
});
