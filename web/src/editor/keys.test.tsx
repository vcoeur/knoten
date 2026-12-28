// @vitest-environment jsdom
import { act } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { closeEditors, OpenEditor } from "./testing/editor";

afterEach(closeEditors);

/** Presses keys in a text, where ^ is the cursor. Anything longer than one letter is typed. */
function press(text: string, ...steps: string[]): string {
  const at = text.indexOf("^");
  const editor = new OpenEditor(text.replace("^", ""));
  act(() => editor.view.dispatch({ selection: { anchor: at } }));
  for (const step of steps) {
    if (step.length > 1) editor.type(step);
    else editor.press(step, { ctrlKey: true });
  }
  const { head } = editor.view.state.selection.main;
  return `${editor.text.slice(0, head)}^${editor.text.slice(head)}`;
}

describe("the keys for bold, italic and code", () => {
  for (const [key, signs] of [
    ["b", "**"],
    ["i", "*"],
    ["e", "`"],
  ]) {
    it(`go out of ${signs} when they are pressed again`, () => {
      expect(press("^", key, "word", key, " plain")).toBe(`${signs}word${signs} plain^`);
      expect(press("a ^", key, "word ", key, "plain")).toBe(`a ${signs}word ${signs}plain^`);
      expect(press("a ^ b", key, key)).toBe("a ^ b");
    });

    it(`put new ${signs} in front of a format that starts there`, () => {
      expect(press(`a ^${signs}b${signs}`, key)).toBe(`a ${signs}^${signs}${signs}b${signs}`);
    });
  }

  it("work inside of each other", () => {
    expect(press("^", "b", "one ", "i", "two", "i", " three", "b", " four")).toBe("**one *two* three** four^");
    expect(press("^", "i", "one ", "b", "two", "b", "i", " three")).toBe("*one **two*** three^");
    expect(press("^", "b", "one ", "i", "two", "i", "b", " three")).toBe("**one *two*** three^");
    expect(press("^", "b", "one ", "e", "two", "e", "b", " three")).toBe("**one `two`** three^");
    expect(press("^", "b", "i", "both", "i", "b", " none")).toBe("***both*** none^");
    expect(press("**one ^**", "i", "i")).toBe("**one ^**");
    expect(press("*one ^*", "b", "b")).toBe("*one ^*");
    expect(press("**one *two*^**", "i")).toBe("**one *two**^***");
  });
});
