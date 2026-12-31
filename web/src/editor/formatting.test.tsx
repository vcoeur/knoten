// @vitest-environment jsdom
import { act } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { setFocused } from "./reveal";
import { closeEditors, OpenEditor } from "./testing/editor";

afterEach(() => {
  closeEditors();
  vi.restoreAllMocks();
});

const hash = "0123456789abcdef".repeat(4);

/** What a reader sees of each line. */
const shown = (editor: OpenEditor) =>
  Array.from(editor.content.children, (line) => line.textContent?.replaceAll("\u200b", "") ?? "");

function putCursor(editor: OpenEditor, anchor: number) {
  act(() => editor.view.dispatch({ selection: { anchor }, effects: setFocused.of(true) }));
}

function click(element: Element | null, init: MouseEventInit = {}) {
  if (!element) throw new Error("nothing to click");
  const event = (type: string) => new MouseEvent(type, { bubbles: true, cancelable: true, ...init });
  act(() => {
    element.dispatchEvent(event("mousedown"));
    element.dispatchEvent(event("mouseup"));
    element.dispatchEvent(event(init.button === 1 ? "auxclick" : "click"));
  });
}

describe("Markdown", () => {
  const cases: [name: string, text: string, seen: string[]][] = [
    ["headings", "# One\n\nTwo\n---\n\n### Three ###", ["One", "", "Two", "", "", "Three"]],
    ["emphasis", "*a* **b** ~~c~~ `d` _e_", ["a b c d e"]],
    ["lists", "- a\n  - b\n1. c", ["• a", "• b", "1. c"]],
    ["quotes", "> a\n> > b", ["a", "b"]],
    ["links", "[a](https://example.org) <https://example.org>", ["a https://example.org"]],
    ["links to notes", "[[A]] [[A|b]] [[A#c]] ![[A]]", ["A b A#c A"]],
    ["an address in a sentence", "(https://example.org/a_(b)).", ["(https://example.org/a_(b))."]],
    ["escaped signs", "\\*a\\* \\#b", ["*a* #b"]],
    ["code", "```js\n*a*\n```\nb", ["js", "*a*", "", "b"]],
    ["with CR LF", "# One\r\n\r\n> *a*\r\n", ["One", "", "a", ""]],
    ["HTML as text", "<b onclick=x>a</b>", ["<b onclick=x>a</b>"]],
    ["references as text", "[a][b]\n\n[b]: https://example.org", ["[a][b]", "", "[b]: https://example.org"]],
    [
      "unsafe links as text",
      "[a](javascript:alert(1)) [b](/api/v2/notes)",
      ["[a](javascript:alert(1)) [b](/api/v2/notes)"],
    ],
  ];
  for (const [name, text, seen] of cases) {
    it(`shows ${name}`, () => {
      const editor = new OpenEditor(text);
      expect(shown(editor)).toEqual(seen);
      editor.set({ plainText: true });
      expect(shown(editor)).toEqual(text.split(/\r?\n/));
      expect(editor.text).toBe(text);
    });
  }

  it("shows its signs in the line with the cursor", () => {
    const editor = new OpenEditor("*a*\n*b*");
    putCursor(editor, 5);
    expect(shown(editor)).toEqual(["a", "*b*"]);
    putCursor(editor, 0);
    expect(shown(editor)).toEqual(["*a*", "b"]);
  });

  it("marks tags where the core counts them", () => {
    const editor = new OpenEditor("#one `#two` [#three](https://example.org) a#b\n\n# #four");
    expect(Array.from(editor.content.querySelectorAll(".cm-tag"), (tag) => tag.textContent)).toEqual(["#one"]);
  });
});

describe("a task box", () => {
  it("changes one character", () => {
    const editor = new OpenEditor("- [ ] a\r\n  1. [X] b\r\n");
    click(editor.content.querySelectorAll(".cm-task")[1]);
    expect(editor.text).toBe("- [ ] a\r\n  1. [ ] b\r\n");
    click(editor.find(".cm-task"));
    expect(editor.text).toBe("- [x] a\r\n  1. [ ] b\r\n");
    editor.set({ readOnly: true });
    click(editor.find(".cm-task"));
    expect(editor.text).toBe("- [x] a\r\n  1. [ ] b\r\n");
  });

  it("changes one character behind a lone CR too", () => {
    const editor = new OpenEditor("a\n\r  - [ ] two\nb");
    click(editor.find(".cm-task"));
    expect(editor.text).toBe("a\n\r  - [x] two\nb");
  });
});

describe("a link", () => {
  it("leads to its note, and looks different if there is none", async () => {
    const editor = new OpenEditor("x\n\n[[A|b]] [[Missing]]");
    await editor.settle();
    const [found, missing] = editor.content.querySelectorAll(".cm-link-note");
    expect(found.className).not.toContain("missing");
    expect(missing.className).toContain("missing");
    click(found);
    click(found, { ctrlKey: true });
    click(found, { button: 1 });
    expect(vi.mocked(editor.props.openLink).mock.calls).toEqual([
      [{ id: "id of A" }, false],
      [{ id: "id of A" }, true],
      [{ id: "id of A" }, true],
    ]);
    click(missing);
    await editor.settle();
    expect(editor.props.openLink).toHaveBeenLastCalledWith({ missingTitle: "Missing" }, false);
    expect(editor.props.resolveLink).toHaveBeenLastCalledWith("Missing", true); // What was known before is not enough.
  });

  it("is only followed with Ctrl where the cursor is", async () => {
    const editor = new OpenEditor("[[A]]");
    await editor.settle();
    putCursor(editor, 2);
    click(editor.find(".cm-link-note"));
    expect(editor.props.openLink).not.toHaveBeenCalled();
    click(editor.find(".cm-link-note"), { ctrlKey: true });
    expect(editor.props.openLink).toHaveBeenCalledOnce();
  });

  it("to another site opens without telling where it was", () => {
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    const editor = new OpenEditor("x\n\n[a](https://example.org/b)");
    click(editor.find(".cm-link"));
    expect(open).toHaveBeenCalledWith("https://example.org/b", "_blank", "noopener,noreferrer");
  });

  it("asks once for each title, and not for the one being typed", async () => {
    const editor = new OpenEditor("[[A]] [[A]]\n[[B]]");
    await editor.settle();
    putCursor(editor, 14);
    editor.type("c");
    editor.type("d");
    await editor.settle();
    expect(
      vi
        .mocked(editor.props.resolveLink)
        .mock.calls.map(([title]) => title)
        .sort(),
    ).toEqual(["A", "B"]);
  });
});

describe("a file", () => {
  const files = (mediaType: string) => ({ attachmentInfo: async () => ({ name: "map", mediaType, size: 1 }) });

  it("is shown in place if it is an image that the server shows", async () => {
    const editor = new OpenEditor(`x\n\n![A map](attachment:${hash})`, files("image/png"));
    await editor.settle();
    const image = editor.find<HTMLImageElement>(".cm-picture");
    expect(image?.getAttribute("src")).toBe(`/api/v2/attachments/${hash}/content`);
    expect(image?.alt).toBe("A map");
  });

  it("is a link otherwise", async () => {
    const editor = new OpenEditor(`x\n\n![A map](attachment:${hash})`, files("image/svg+xml"));
    await editor.settle();
    expect(editor.find(".cm-picture")).toBeNull();
    expect(editor.find(".cm-link-file")?.textContent).toBe("A map");
  });

  it("is not loaded from another site", async () => {
    const editor = new OpenEditor("x\n\n![A map](https://example.org/a.png)");
    await editor.settle();
    expect(editor.find(".cm-picture")).toBeNull();
    expect(editor.find(".cm-link")?.textContent).toBe("https://example.org/a.png");
  });
});

describe("a table", () => {
  const text = "x\n\n| a | *b* |\n|:-:|--:|\n| [[A\\|c]] | |\n| `d\\|e` | #f | g |\n\ny";

  it("is shown as one", async () => {
    const editor = new OpenEditor(text);
    await editor.settle();
    const rows = Array.from(editor.content.querySelectorAll("tr"), (row) =>
      Array.from(row.children, (cell) => cell.textContent),
    );
    expect(rows).toEqual([
      ["a", "b", ""],
      ["c", "", ""],
      ["d|e", "#f", "g"],
    ]);
    expect(editor.find("em")?.textContent).toBe("b");
    expect(editor.find<HTMLElement>("th")?.style.textAlign).toBe("center");
    click(editor.find("table .cm-link-note"));
    expect(editor.props.openLink).toHaveBeenCalledWith({ id: "id of A" }, false);
  });

  it("is shown as one with CR LF", async () => {
    const editor = new OpenEditor(text.replaceAll("\n", "\r\n"));
    await editor.settle();
    expect(editor.content.querySelectorAll("td").length).toBe(6);
  });

  it("is not drawn again when the server answers, but its links and images are", async () => {
    const answers = new Map<string, (answer: { id: string; title: string } | null) => void>();
    const editor = new OpenEditor(`x\n\n| [[A]] | [[Missing]] |\n|---|---|\n| ![A map](attachment:${hash}) | |\n\ny`, {
      resolveLink: (title) => new Promise((resolve) => answers.set(title, resolve)),
      attachmentInfo: async () => ({ name: "map", mediaType: "image/png", size: 1 }),
    });
    await editor.settle(10);
    const table = editor.find("table tbody, table");
    const [found, missing] = editor.content.querySelectorAll("table .cm-link-note");
    answers.get("A")?.({ id: "1", title: "A" });
    answers.get("Missing")?.(null);
    await editor.settle();
    expect(editor.find("table tbody, table")).toBe(table);
    expect([...editor.content.querySelectorAll("table .cm-link-note")]).toEqual([found, missing]);
    expect(found.className).not.toContain("missing");
    expect(missing.className).toContain("missing");
    expect(editor.find<HTMLImageElement>("table .cm-picture")?.alt).toBe("A map");
  });

  it("shows invisible signs, as a line does, and so do the titles of links and images", async () => {
    const editor = new OpenEditor(
      `x\n\n| a\u202egnp.exe | [[b\u200bc]] |\n|---|---|\n| ![d\u202ee](attachment:${hash}) | |\n\ny`,
      { attachmentInfo: async () => ({ name: "map", mediaType: "image/png", size: 1 }) },
    );
    await editor.settle();
    expect(editor.find("th")?.textContent).toBe("a•gnp.exe");
    expect(editor.find("table .cm-link-note")?.textContent).toBe("b•c");
    expect(editor.find("table .cm-link-note")?.title).toContain("b•c");
    expect(editor.find<HTMLImageElement>("table .cm-picture")?.alt).toBe("d•e");
    click(editor.find("table .cm-link-note"));
    expect(editor.props.openLink).toHaveBeenCalledWith({ id: "id of b\u200bc" }, false);
  });

  it("shows its Markdown after a click into a cell", async () => {
    const editor = new OpenEditor(text);
    await editor.settle();
    putCursor(editor, 0);
    click(editor.content.querySelectorAll("td")[4]);
    expect(editor.view.state.selection.main.head).toBe(text.indexOf("#f"));
    expect(editor.find("table")).toBeNull();
    expect(editor.text).toBe(text);
  });
});
