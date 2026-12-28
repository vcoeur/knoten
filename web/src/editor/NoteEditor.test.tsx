// @vitest-environment jsdom
import { undo } from "@codemirror/commands";
import { act } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { closeEditors, OpenEditor } from "./testing/editor";

afterEach(closeEditors);

describe("the editor", () => {
  it("reports what the user types, and takes the echo for what it is", () => {
    const editor = new OpenEditor("one\r\n");
    editor.type("two", 3);
    expect(editor.changes).toEqual(["onetwo\r\n"]);
    editor.echo = false;
    editor.type("!");
    editor.type("?");
    editor.set({ text: "onetwo!\r\n" }); // A late echo.
    expect(editor.text).toBe("onetwo!?\r\n");
    editor.set({ text: "onetwo!?\r\n" });
    expect(editor.text).toBe("onetwo!?\r\n");
  });

  it("takes another text of the page exactly, without reporting it, and can undo it", () => {
    const editor = new OpenEditor("one\ntwo\n");
    editor.set({ text: "one\r\n2\rtwo" });
    expect(editor.text).toBe("one\r\n2\rtwo");
    expect(editor.changes).toEqual([]);
    act(() => void undo(editor.view));
    expect(editor.text).toBe("one\ntwo\n");
    expect(editor.changes).toEqual(["one\ntwo\n"]);
  });

  it("does not undo what was typed together with a text that came from the page", () => {
    const editor = new OpenEditor("one");
    editor.type("!", 3);
    editor.set({ text: "one!\ntwo" });
    editor.type("?", 8);
    act(() => void undo(editor.view));
    expect(editor.text).toBe("one!\ntwo");
    act(() => void undo(editor.view));
    expect(editor.text).toBe("one!");
    act(() => void undo(editor.view));
    expect(editor.text).toBe("one");
  });

  it("keeps a lone CR when Enter is undone with Backspace behind it", () => {
    const editor = new OpenEditor("x\ry\nz");
    act(() => editor.view.dispatch({ selection: { anchor: 2 } }));
    editor.press("Enter");
    editor.press("Backspace");
    expect(editor.text).toBe("x\ry\nz");
  });

  it("cuts a very long line for the browser, but not in the note", () => {
    const text = `a\n${"\u200d\ud83d\udc69".repeat(3_000)}\nb`;
    const editor = new OpenEditor(text);
    const line = editor.content.querySelectorAll(".cm-line")[1];
    expect(line.textContent).toBe(text.split("\n")[1]);
    // Text nodes that touch are one text for Chrome, which stops at a very long one.
    const pieces = line.innerHTML.split(/<[^>]*>/);
    expect(Math.max(...pieces.map((piece) => piece.length))).toBeLessThan(300);
    const at = text.length - 2;
    editor.type("!", at);
    editor.type("?", 1002);
    expect(editor.text).toBe(`${text.slice(0, 1002)}?${text.slice(1002, at)}!\nb`);
  });

  it("cuts a long line only where signs are joined, so that the browser finds its text", () => {
    const families = "\ud83d\udc69\u200d\ud83d\udc69\u200d\ud83d\udc67".repeat(100);
    const words = Array.from({ length: 900 }, (_, i) => `mot${i} `).join("");
    const flags = "\ud83c\uddeb\ud83c\uddf7".repeat(200);
    const lineOf = (text: string) =>
      new OpenEditor(`a\n${text}`).content.querySelectorAll(".cm-line")[1] as HTMLElement;
    expect(lineOf(words).children).toHaveLength(0);
    const cuts = lineOf(`${words}${families}${words}`).querySelectorAll("span");
    expect(cuts.length).toBeGreaterThan(1);
    expect(cuts.length).toBeLessThan(5);
    expect(lineOf(`${words}${flags}`).querySelectorAll("span").length).toBeGreaterThan(1);
    const before = (cut: Element) => {
      let node: ChildNode | null = cut.previousSibling;
      while (node && !node.textContent) node = node.previousSibling;
      return node?.textContent ?? "";
    };
    for (const cut of cuts) expect(before(cut)).toMatch(/[a-z0-9 ]$|\ud83d\udc67$/); // Not inside of a sign.
  });

  it("forgets the undo steps of another note", () => {
    const editor = new OpenEditor("one");
    editor.type("!", 3);
    editor.set({ documentKey: "2", text: "two\r\n" });
    expect(undo(editor.view)).toBe(false);
    expect(editor.text).toBe("two\r\n");
    expect(editor.changes).toEqual(["one!"]);
  });

  it("saves with Ctrl+S", () => {
    const editor = new OpenEditor("one");
    editor.press("s", { ctrlKey: true });
    expect(editor.props.onSave).toHaveBeenCalledOnce();
  });

  it("inserts text at the cursor with the line ends of the note", () => {
    const editor = new OpenEditor("one\r\ntwo\r\n");
    act(() => editor.handle.current?.focus("end"));
    act(() => editor.handle.current?.insertText("a\r\nb\n"));
    expect(editor.text).toBe("one\r\ntwo\r\na\r\nb\r\n");
  });

  it("takes a text of the page through no filter for line ends", () => {
    const editor = new OpenEditor("one\r\ntwo\r\n");
    editor.set({ text: "one\ntwo\rthree\r\n\n" });
    expect(editor.text).toBe("one\ntwo\rthree\r\n\n");
  });

  it("changes nothing when it is read only", () => {
    const editor = new OpenEditor("- a", { readOnly: true });
    act(() => editor.handle.current?.insertText("b"));
    for (const key of ["Enter", "Backspace", "Delete", "Tab"]) editor.press(key);
    editor.press("b", { ctrlKey: true });
    expect(editor.text).toBe("- a");
    expect(editor.content.getAttribute("contenteditable")).toBe("false");
  });
});
