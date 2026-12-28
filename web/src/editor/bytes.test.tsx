// @vitest-environment jsdom
import { redo, undo } from "@codemirror/commands";
import { act } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { setFocused } from "./reveal";
import { closeEditors, OpenEditor } from "./testing/editor";
import { variedNotes } from "./testing/notes";
import { Random } from "./testing/random";

afterEach(closeEditors);

// More rounds can be asked for with KNOTEN_ROUNDS.
const rounds = Number(process.env.KNOTEN_ROUNDS ?? 6);

const keys: [key: string, modifiers?: KeyboardEventInit][] = [
  ["Enter"], ["Enter", { shiftKey: true }], ["Backspace"], ["Delete"], ["Tab"], ["Tab", { shiftKey: true }],
  ["Backspace", { ctrlKey: true }], ["Delete", { ctrlKey: true }], ["b", { ctrlKey: true }], ["i", { ctrlKey: true }],
  ["e", { ctrlKey: true }], ["k", { ctrlKey: true }], ["z", { ctrlKey: true }], ["y", { ctrlKey: true }],
]; // biome-ignore format: a list

describe("a note", () => {
  for (const [name, text] of Object.entries(variedNotes)) {
    describe(`with ${name}`, () => {
      it("keeps every byte when it is opened and read", async () => {
        const editor = new OpenEditor(text);
        act(() => {
          editor.handle.current?.focus("start");
          for (let at = 0; at <= text.length; at += 3) {
            editor.view.dispatch({ selection: { anchor: at }, effects: setFocused.of(true) });
          }
          editor.handle.current?.focus("end");
        });
        await editor.settle(30);
        editor.press("s", { ctrlKey: true });
        expect(editor.text).toBe(text);
        expect(editor.changes).toEqual([]);
      });

      it("keeps every byte when it is shown in each way", async () => {
        const editor = new OpenEditor(text);
        act(() => editor.handle.current?.focus("end"));
        await editor.settle(30);
        for (const props of [
          { plainText: true },
          { darkTheme: true },
          { plainText: false },
          { language: "fr" as const },
          { readOnly: true },
        ]) {
          editor.set(props);
        }
        editor.press("s", { ctrlKey: true });
        expect(editor.text).toBe(text);
        expect(editor.changes).toEqual([]);
      });

      it("has every byte again after random work is undone", async () => {
        for (let seed = 0; seed < rounds; seed++) {
          const random = new Random(seed);
          const editor = new OpenEditor(text);
          for (let step = 0; step < 60; step++) {
            const { length } = editor.view.state.doc;
            const anchor = random.below(length + 1);
            const head = random.below(3) > 0 ? anchor : Math.min(length, anchor + random.below(40));
            act(() => editor.view.dispatch({ selection: { anchor, head }, effects: setFocused.of(true) }));
            const boxes = editor.content.querySelectorAll<HTMLElement>(".cm-task");
            const choice = random.below(10);
            if (choice === 0 && boxes.length > 0) act(() => boxes[random.below(boxes.length)].click());
            else if (choice < 6) editor.press(...random.pick(keys));
            else editor.type(random.pick(["a", "[[", "|", "`", "*", "\n", "é", "> ", "- [ ] ", "#"]));
          }
          act(() => {
            while (redo(editor.view)); // The last key can have been an undo.
          });
          const last = editor.text;
          expect(editor.changes.at(-1) ?? text).toBe(last);
          act(() => {
            while (undo(editor.view));
          });
          expect(editor.text, `seed ${seed}`).toBe(text);
          act(() => {
            while (redo(editor.view));
          });
          expect(editor.text, `seed ${seed}`).toBe(last);
          closeEditors();
        }
      }, 600_000);
    });
  }
});
