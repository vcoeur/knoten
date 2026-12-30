// @vitest-environment jsdom
import { act } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { longestFormatted } from "./NoteEditor";
import { closeEditors, OpenEditor } from "./testing/editor";
import { hostileTexts } from "./testing/hostileTexts";

afterEach(closeEditors);

const block =
  "## Heading\n\nSome *emphasis*, a [link](https://example.org), [[Note]] and #tag.\n\n- one\n- [ ] two\n\n> quoted\n\n| a | b |\n|---|---|\n| c | d |\n\n";

/** Types a few letters in the middle, and gives the median time of one in milliseconds. */
function timeOfKey(editor: OpenEditor): number {
  const { view } = editor;
  const middle = view.state.doc.lineAt(view.state.doc.length / 2).to;
  act(() => view.dispatch({ selection: { anchor: middle } }));
  const times: number[] = [];
  for (let i = 0; i < 9; i++) {
    const start = performance.now();
    act(() => view.dispatch(view.state.replaceSelection("a"), { userEvent: "input.type" }));
    times.push(performance.now() - start);
  }
  return times.sort((a, b) => a - b)[4] as number;
}

// The limits are generous, because a busy computer must not fail them: they find a freeze, not a small loss.
describe("one key", () => {
  it("is quick in a formatted note of 1 MB", async () => {
    const text = block.repeat(Math.ceil(2 ** 20 / block.length));
    expect(text.length).toBeLessThan(longestFormatted);
    const editor = new OpenEditor(text);
    await editor.settle();
    expect(timeOfKey(editor)).toBeLessThan(500);
  }, 60_000);

  it("is quick in a plain note of 10 MB", async () => {
    const editor = new OpenEditor(block.repeat(Math.ceil((10 * 2 ** 20) / block.length)));
    await editor.settle();
    // About 0.15 s here, 0.3 s next to other tests, and 0.03 s in Chrome.
    expect(timeOfKey(editor)).toBeLessThan(2_000);
  }, 60_000);
});

describe("a text made to be slow", () => {
  for (const [name, make] of Object.entries(hostileTexts)) {
    it(`can be opened and edited: ${name}`, async () => {
      const text = make(80_000);
      const start = performance.now();
      const editor = new OpenEditor(text);
      await editor.settle();
      timeOfKey(editor);
      expect(performance.now() - start).toBeLessThan(15_000);
    }, 60_000);
  }
});
