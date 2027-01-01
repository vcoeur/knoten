// @vitest-environment jsdom
import { acceptCompletion, CompletionContext, currentCompletions, startCompletion } from "@codemirror/autocomplete";
import { redo, undo } from "@codemirror/commands";
import { act } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { DrawingSession, insertDrawing } from "./drawingSession";
import { suggestTitles } from "./suggestions";
import { closeEditors, OpenEditor } from "./testing/editor";
import { attachmentLink } from "./uploads";

afterEach(closeEditors);

const hash = "a".repeat(64);

describe("[[", () => {
  const found = [{ id: "1", title: "Été [1]", kind: "topic" }];
  const suggest = { suggestTitles: vi.fn(async () => found) };

  it("offers titles, and puts the chosen one between brackets", async () => {
    for (const [text, at] of [
      ["a [[Ét\r\n", 6],
      ["a [[Ét]]\r\n", 6],
    ] as const) {
      const editor = new OpenEditor(text, { ...suggest, language: "fr" });
      act(() => editor.view.dispatch({ selection: { anchor: at } }));
      act(() => void startCompletion(editor.view));
      await vi.waitFor(() => expect(currentCompletions(editor.view.state)).toHaveLength(1), 5_000);
      await editor.settle(150); // CodeMirror ignores a choice made right after the list appears.
      expect(suggest.suggestTitles).toHaveBeenLastCalledWith("Ét");
      expect(currentCompletions(editor.view.state)[0]).toMatchObject({ label: "Été [1]", detail: "topic" });
      act(() => void acceptCompletion(editor.view));
      expect(editor.text).toBe("a [[Été [1]]]\r\n");
      expect(editor.view.state.selection.main.head).toBe(13);
    }
  });

  it("replaces only the old title in a link that is there already", async () => {
    for (const [text, at, wanted] of [
      ["[[Ab|label]] c", 4, "[[New|label]]| c"],
      ["[[Ab#part|label]]", 4, "[[New#part|label]]|"],
      ["[[Abc]] [[d]]", 4, "[[New]]| [[d]]"],
      ["| [[Ab\\|x]] |", 6, "| [[New\\|x]]| |"],
      ["[[Ab and [[c]]", 4, "[[New]]| and [[c]]"],
      ["[[Ab and | more", 4, "[[New]]| and | more"],
    ] as const) {
      const editor = new OpenEditor(text, { suggestTitles: async () => [{ id: "1", title: "New", kind: "note" }] });
      act(() => editor.view.dispatch({ selection: { anchor: at } }));
      act(() => void startCompletion(editor.view));
      await vi.waitFor(() => expect(currentCompletions(editor.view.state)).toHaveLength(1), 5_000);
      await editor.settle(150);
      act(() => void acceptCompletion(editor.view));
      const { head } = editor.view.state.selection.main;
      expect(`${editor.text.slice(0, head)}|${editor.text.slice(head)}`, text).toBe(wanted);
    }
  });

  it("does not offer a title that would lead to another note, and shows its invisible signs", async () => {
    const titles = ["a|b", "a#b", "a]]b", "[[a", " a", "good", "\u202egnp.exe"];
    const editor = new OpenEditor("[[a", {
      suggestTitles: async () => titles.map((title) => ({ id: title, title, kind: "note" })),
    });
    const found = await suggestTitles(new CompletionContext(editor.view.state, 3, true));
    expect(found?.options.map(({ label, displayLabel }) => [label, displayLabel])).toEqual([
      ["good", "good"],
      ["\u202egnp.exe", "•gnp.exe"],
    ]);
  });

  it("offers nothing in code, after the title, or without an answer", async () => {
    const ask = (text: string, props = {}) => {
      const { state } = new OpenEditor(text, { ...suggest, ...props }).view;
      return suggestTitles(new CompletionContext(state, text.length, true));
    };
    expect(await ask("    [[a")).toBeNull();
    expect(await ask("[[a|")).toBeNull();
    expect(await ask("[a")).toBeNull();
    expect(await ask("[[a", { suggestTitles: () => Promise.reject(new Error()) })).toBeNull();
  });
});

function drop(editor: OpenEditor, ...files: File[]) {
  const event = Object.assign(new Event("paste", { bubbles: true, cancelable: true }), {
    clipboardData: { files, getData: () => "" },
  });
  act(() => void editor.content.dispatchEvent(event));
}

const png = new File(["x"], "a [b].png", { type: "image/png" });

describe("a file", () => {
  it("is linked where it was pasted, although the text has changed since", async () => {
    let finish = (_: { hash: string; name: string; mediaType: string }) => {};
    const upload = () =>
      new Promise<{ hash: string; name: string; mediaType: string }>((resolve) => (finish = resolve));
    const editor = new OpenEditor("one\r\ntwo\r\n", { upload });
    act(() => editor.view.dispatch({ selection: { anchor: 5 } }));
    drop(editor, png);
    expect(editor.find(".cm-upload")?.textContent).toContain("a [b].png");
    expect(editor.text).toBe("one\r\ntwo\r\n");
    editor.type("0\n", 0);
    finish({ hash, name: png.name, mediaType: png.type });
    await editor.settle();
    expect(editor.text).toBe(`0\r\none\r\n![a \\[b\\].png](attachment:${hash})two\r\n`);
    act(() => void undo(editor.view));
    expect(editor.text).toBe("0\r\none\r\ntwo\r\n");
    expect(editor.find(".cm-upload")).toBeNull();
  });

  it("is not put into another note", async () => {
    let finish = (_: { hash: string; name: string; mediaType: string }) => {};
    const upload = () =>
      new Promise<{ hash: string; name: string; mediaType: string }>((resolve) => (finish = resolve));
    const editor = new OpenEditor("one", { upload });
    drop(editor, png);
    editor.set({ documentKey: "2", text: "two" });
    finish({ hash, name: png.name, mediaType: png.type });
    await editor.settle();
    expect(editor.text).toBe("two");
    expect(editor.changes).toEqual([]);
    expect(editor.find("output")?.textContent).toContain("another note");
  });

  it("is linked at the end of its own note when the user has left that", async () => {
    for (const leave of [(editor: OpenEditor) => editor.set({ documentKey: "2", text: "two" }), closeEditors]) {
      let finish = (_: { hash: string; name: string; mediaType: string }) => {};
      const upload = () =>
        new Promise<{ hash: string; name: string; mediaType: string }>((resolve) => (finish = resolve));
      const appendLink = vi.fn();
      const editor = new OpenEditor("one", { upload, appendLink });
      drop(editor, png);
      editor.props = { ...editor.props, appendLink: vi.fn() };
      const later = editor.props.appendLink;
      leave(editor);
      finish({ hash, name: png.name, mediaType: png.type });
      await vi.waitFor(() => expect(appendLink).toHaveBeenCalledWith(`![a \\[b\\].png](attachment:${hash})`));
      expect(later).not.toHaveBeenCalled();
      expect(editor.changes).toEqual([]);
    }
  });

  it("is not put into a note that has become read-only", async () => {
    let finish = (_: { hash: string; name: string; mediaType: string }) => {};
    const upload = () =>
      new Promise<{ hash: string; name: string; mediaType: string }>((resolve) => (finish = resolve));
    const appendLink = vi.fn();
    const editor = new OpenEditor("one", { upload, appendLink });
    drop(editor, png);
    editor.set({ readOnly: true });
    finish({ hash, name: png.name, mediaType: png.type });
    await editor.settle();
    expect(editor.text).toBe("one");
    expect(editor.changes).toEqual([]);
    expect(appendLink).not.toHaveBeenCalled();
    expect(editor.find("output")?.textContent).toContain("can no longer be changed");
    expect(editor.find(".cm-upload")).toBeNull();
  });

  it("that cannot be uploaded is named, and the others are linked", async () => {
    const editor = new OpenEditor("", {
      upload: async (file) => {
        if (file.name === "bad") throw new Error("too large");
        return { hash, name: file.name, mediaType: "application/pdf" };
      },
    });
    drop(editor, new File([], "bad"), new File([], "b.pdf"));
    await editor.settle();
    expect(editor.text).toBe(`[b.pdf](attachment:${hash})`);
    expect(editor.find("output")?.textContent).toContain("bad");
  });

  it("is linked as soon as it is there, and the rest at the end of the note that the user has left", async () => {
    const waiting: (() => void)[] = [];
    const appendLink = vi.fn();
    const editor = new OpenEditor("one\r\ntwo", {
      upload: (file) => new Promise((resolve) => waiting.push(() => resolve({ hash, name: file.name, mediaType: "" }))),
      appendLink,
    });
    act(() => editor.view.dispatch({ selection: { anchor: 3 } }));
    drop(editor, new File([], "a"), new File([], "b"), new File([], "c"));
    waiting[0]();
    await editor.settle();
    expect(editor.text).toBe(`one[a](attachment:${hash})\r\ntwo`);
    waiting[1]();
    await editor.settle();
    expect(editor.text).toBe(`one[a](attachment:${hash})\r\n[b](attachment:${hash})\r\ntwo`);
    editor.set({ documentKey: "2", text: "two" });
    waiting[2]();
    await editor.settle();
    expect(appendLink.mock.calls).toEqual([[`[c](attachment:${hash})`]]);
    expect(editor.text).toBe("two");
  });

  it("is followed by the page until its link is in the text, also if the editor has gone", async () => {
    const seen: string[] = [];
    let isStillShown = () => true;
    const followUpload = async <Result,>(name: string, isShown: () => boolean, work: () => Promise<Result>) => {
      isStillShown = isShown;
      seen.push(`starts ${name}`);
      try {
        return await work();
      } catch (error) {
        seen.push(`${(error as Error).message} ${isShown()}`);
        throw error;
      } finally {
        seen.push(`ends ${name}`);
      }
    };
    let fail = (_: Error) => {};
    const upload = () => new Promise<never>((_, reject) => (fail = reject));
    const first = new OpenEditor("one", { upload, followUpload });
    drop(first, png);
    expect(seen).toEqual([`starts ${png.name}`]);
    fail(new Error("shown"));
    await first.settle();
    const second = new OpenEditor("one", { upload, followUpload });
    drop(second, png);
    expect(isStillShown()).toBe(true);
    closeEditors();
    fail(new Error("gone"));
    await vi.waitFor(() => expect(seen).toHaveLength(6));
    expect(seen.slice(1)).toEqual([
      "shown true",
      `ends ${png.name}`,
      `starts ${png.name}`,
      "gone false",
      `ends ${png.name}`,
    ]);
    const third = new OpenEditor("one", {
      upload: async () => ({ hash, name: "x", mediaType: "" }),
      appendLink: () => Promise.reject(new Error("not appended")),
      followUpload,
    });
    drop(third, png);
    closeEditors(); // The link then goes to the end of the note, which fails too.
    await vi.waitFor(() => expect(seen).toContain("not appended false"));
  });

  it("cannot write Markdown with its name", () => {
    const name = "](javascript:x) [[a]] `<b>`\n# x|y";
    expect(attachmentLink({ hash, name, mediaType: "" })).toBe(
      `[\\](javascript:x) \\[\\[a\\]\\] \\\`\\<b>\\\` # x\\|y](attachment:${hash})`,
    );
  });
});

describe("a drawing", () => {
  const before = '```drawing\r\n{ "elements": [] }\r\n```\r\n';
  const text = `a\r\n\r\n${before}b`;
  const open = (editor: OpenEditor) => DrawingSession.open(editor.view, editor.text.indexOf("```")) as DrawingSession;
  const run = (work: () => unknown) => act(() => void work());

  it("is one step for undo, whatever was written while it was open", () => {
    const editor = new OpenEditor(text);
    editor.type("!", 1);
    for (const drawings of [
      ["1", "2\n3"],
      ["4", "5"],
    ]) {
      const session = open(editor);
      for (const drawing of drawings) run(() => session.write(drawing));
      run(() => session.close());
    }
    expect(editor.text).toBe("a!\r\n\r\n```drawing\r\n5\r\n```\r\nb");
    run(() => undo(editor.view));
    expect(editor.text).toBe("a!\r\n\r\n```drawing\r\n2\r\n3\r\n```\r\nb");
    run(() => undo(editor.view));
    expect(editor.text).toBe(text.replace("a", "a!"));
    run(() => undo(editor.view));
    expect(editor.text).toBe(text);
  });

  it("leaves every byte when it is cancelled", () => {
    const editor = new OpenEditor(text);
    const session = open(editor);
    run(() => session.write("1"));
    run(() => session.write("2"));
    run(() => session.cancel());
    expect(editor.text).toBe(text);
    run(() => session.write("3")); // The user went on drawing.
    editor.type("!", 1);
    run(() => session.cancel());
    expect(editor.text).toBe(text.replace("a", "a!"));
  });

  it("leaves what arrived while it was open, with Cancel and with Undo", () => {
    for (const arrive of [
      (editor: OpenEditor) => editor.set({ text: `${editor.text}\r\nadded` }), // By the page, as with `openNotes.append`.
      (editor: OpenEditor) => {
        act(() => editor.view.dispatch({ selection: { anchor: editor.text.length } }));
        act(() => editor.handle.current?.insertText("\nadded"));
      },
    ]) {
      const editor = new OpenEditor(text);
      const session = open(editor);
      run(() => session.write("1"));
      arrive(editor);
      run(() => session.write("2"));
      run(() => session.write("3"));
      run(() => session.cancel());
      expect(editor.text).toBe(`${text}\r\nadded`);
      run(() => session.write("4"));
      run(() => session.close());
      run(() => undo(editor.view));
      expect(editor.text).toBe(`${text}\r\nadded`);
      const other = new OpenEditor(text);
      const done = open(other);
      run(() => done.write("1"));
      arrive(other);
      run(() => done.write("2"));
      run(() => done.close());
      run(() => undo(other.view));
      expect(other.text).toBe(`${text.replace('{ "elements": [] }', "1")}\r\nadded`);
    }
  });

  it("is not written over a text that has changed", () => {
    const editor = new OpenEditor(text);
    const session = open(editor);
    const changed = text.replace("[]", "[ ]");
    editor.set({ text: changed });
    let isWritten = true;
    run(() => {
      isWritten = session.write("1");
    });
    expect(isWritten).toBe(false);
    expect(editor.text).toBe(changed);
  });

  it("is not written into a note that has become read-only", () => {
    const editor = new OpenEditor(text);
    const session = open(editor);
    editor.set({ readOnly: true });
    let isWritten = true;
    run(() => {
      isWritten = session.write("1");
    });
    expect(isWritten).toBe(false);
    expect(editor.text).toBe(text);
  });

  /** Draws something in the drawing at a position, as with Done. */
  const drawIn = (editor: OpenEditor, at: number, isNew = false) => {
    const session = DrawingSession.open(editor.view, at, isNew) as DrawingSession;
    run(() => session.write("1"));
    run(() => session.close());
  };
  const withCursor = ({ text, view }: OpenEditor) => {
    const { head } = view.state.selection.main;
    return `${text.slice(0, head)}^${text.slice(head)}`;
  };

  it("leaves the cursor on a line behind it, and is one step for undo together with that line", () => {
    const fence = "```drawing\n```";
    const drawn = "```drawing\n1\n```";
    for (const [note, at, wanted] of [
      ["", 0, `${drawn}\n^`],
      ["text", 4, `text\n\n${drawn}\n^`],
      ["text\n\n", 6, `text\n\n${drawn}\n^`],
      ["one\n\ntwo", 0, `one\n\n${drawn}\n^\ntwo`],
      ["one\n\ntwo", 4, `one\n${drawn}\n^\ntwo`],
      ["one\r\n\r\n", 7, `one\r\n\r\n${drawn.replaceAll("\n", "\r\n")}\r\n^`],
      ["one\n\n```js\n```", 4, `one\n${drawn}\n^\n\`\`\`js\n\`\`\``],
    ] as const) {
      const editor = new OpenEditor(note);
      act(() => editor.view.dispatch({ selection: { anchor: at } }));
      let place: number | null = null;
      run(() => {
        place = insertDrawing(editor.view);
      });
      expect(editor.text.replaceAll("\r", "")).toContain(fence);
      drawIn(editor, place as unknown as number, true);
      expect(withCursor(editor), JSON.stringify(note)).toBe(wanted);
      run(() => undo(editor.view));
      expect(editor.text).toBe(note);
      run(() => redo(editor.view));
      expect(editor.text).toBe(wanted.replace("^", ""));
    }
  });

  it("leaves the cursor behind it when an old one was changed, and gets a line only if there is none", () => {
    const old = "```drawing\n{}\n```";
    const drawn = "```drawing\n1\n```";
    for (const [note, wanted] of [
      [old, `${drawn}\n^`],
      [`${old}\n`, `${drawn}\n^`],
      [`a\n\n${old}\nb`, `a\n\n${drawn}\n^b`],
      [`${old}\n\`\`\`mermaid\npie\n\`\`\``, `${drawn}\n^\n\`\`\`mermaid\npie\n\`\`\``],
    ] as const) {
      const editor = new OpenEditor(note);
      drawIn(editor, note.indexOf("```"));
      expect(withCursor(editor), JSON.stringify(note)).toBe(wanted);
      run(() => undo(editor.view));
      expect(editor.text).toBe(note);
    }
  });

  it("changes no byte when it was only looked at, and moves the cursor only out of it", () => {
    const old = "```drawing\n{}\n```";
    for (const [note, at, wanted, hasPlace] of [
      [`ab\n${old}`, 1, `a^b\n${old}`, true],
      [`ab\n${old}`, 5, `^ab\n${old}`, true],
      [`${old}\nb`, 0, `${old}\n^b`, true],
      [old, 0, `^${old}`, false],
    ] as const) {
      const editor = new OpenEditor(note);
      act(() => editor.view.dispatch({ selection: { anchor: at } }));
      const session = DrawingSession.open(editor.view, note.indexOf("```")) as DrawingSession;
      let isBeside = !hasPlace;
      run(() => {
        isBeside = session.close();
      });
      expect(withCursor(editor)).toBe(wanted);
      expect(isBeside).toBe(hasPlace);
      expect(editor.changes).toEqual([]);
    }
  });

  it("stays in the note without its content when a new one is cancelled", () => {
    const editor = new OpenEditor("a");
    let place: number | null = null;
    run(() => {
      place = insertDrawing(editor.view);
    });
    const session = DrawingSession.open(editor.view, place as unknown as number, true) as DrawingSession;
    run(() => session.write("1"));
    run(() => session.cancel());
    run(() => session.close());
    expect(editor.text).toBe("a\n\n```drawing\n```");
    run(() => undo(editor.view));
    expect(editor.text).toBe("a");
  });

  it("can start empty", () => {
    const editor = new OpenEditor("```drawing\n```");
    const session = DrawingSession.open(editor.view, 0) as DrawingSession;
    run(() => session.write("{}"));
    expect(editor.text).toBe("```drawing\n{}\n```");
  });
});
