// @vitest-environment jsdom
import { Text } from "@codemirror/state";
import { afterEach, describe, expect, it, vi } from "vitest";
import { readAddress } from "./addresses";
import { readScene } from "./drawingScene";
import { prepare } from "./frame/diagram";
import { definitionsOf, findInLeaf, isLeaf, longestLeaf, markdownLanguage } from "./markdown";
import { PictureFailure } from "./pictureFrame";
import { closeEditors, OpenEditor } from "./testing/editor";
import { hostileTexts } from "./testing/hostileTexts";
import { draw } from "./testing/pictureFrame";

const drawn = vi.hoisted(() => ({ render: vi.fn(), initialize: vi.fn(), parse: vi.fn() }));
vi.mock("mermaid", () => ({ default: drawn }));
vi.mock("./pictureFrame", async (original) => ({
  ...(await original<object>()),
  ...(await import("./testing/pictureFrame")).fake,
}));

afterEach(closeEditors);

const hash = "a".repeat(64);
const script = `<img src=x onerror=window.hacked=1><script>window.hacked=1</script>`;
const attribute = `" onmouseover="window.hacked=1" x="`;

/** Fails if the page holds anything that could run, load from elsewhere, or lead to a script. */
function expectHarmless(editor: OpenEditor) {
  for (const element of editor.parent.querySelectorAll("*")) {
    expect(["SCRIPT", "IFRAME", "OBJECT", "EMBED", "LINK", "BASE", "FORM", "svg", "STYLE"]).not.toContain(
      element.tagName,
    );
    for (const { name, value } of element.attributes) {
      expect(name).not.toMatch(/^on|^srcdoc$|^href$/);
      if (name === "src") expect(value).toMatch(/^(\/api\/v2\/attachments\/|blob:)/);
      if (name === "style") expect(value).not.toMatch(/url|expression|@import/i);
    }
  }
  expect((window as { hacked?: number }).hacked).toBeUndefined();
}

const notes: Record<string, string> = {
  HTML: `${script}\n\n<div onclick="window.hacked=1">\n${script}\n</div>`,
  "link labels": `[${script}](https://example.org) [[A|${script}]] [[${script}]] [[${attribute}]] ![${attribute}](attachment:${hash})`,
  addresses: `[a](javascript:window.hacked=1) [b](JaVaScRiPt:x) [c](data:text/html,x) <javascript:x> [d](&#106;avascript:x) [e](//example.org) [f](vbscript:x) [g](java\\script:x)`,
  "a title of a link": `[a](https://example.org "${attribute}")`,
  images: `![a](https://example.org/a.png) ![b](//example.org/a.png) ![c](data:image/svg+xml,<svg/>) ![d](/api/v2/notes)`,
  headings: `# ${script}\n\n${script}\n===`,
  tags: `#a${script} #b"onclick=x`,
  code: `\`${script}\`\n\n\`\`\`${script}\n${script}\n\`\`\``,
  tables: `| ${script} | [${script}](https://example.org) |\n|--|:--:|\n| [[${attribute}]] | ![${attribute}](attachment:${hash}) |\n| \`${script}\` | ![a](https://example.org/a.png) |`,
  Mermaid: `\`\`\`mermaid\nflowchart LR\n  a["${script}"]\n\`\`\``,
  drawings: `\`\`\`drawing\n{"elements":[{"type":"iframe","link":"https://example.org"}]}\n\`\`\`\n\n\`\`\`drawing\n${script}\n\`\`\``,
};

describe("a hostile note", () => {
  for (const [name, text] of Object.entries(notes)) {
    it(`runs and loads nothing with ${name}`, async () => {
      const editor = new OpenEditor(`x\n\n${text}\n`, {
        attachmentInfo: async () => ({ name: script + attribute, mediaType: "image/png", size: 1 }),
      });
      await editor.settle();
      expectHarmless(editor);
      editor.set({ plainText: true });
      expectHarmless(editor);
      expect(editor.text).toBe(`x\n\n${text}\n`);
    });
  }

  it("runs nothing with the reason why a picture is missing", async () => {
    draw.mockRejectedValueOnce(new PictureFailure("refused", script));
    const editor = new OpenEditor("x\n\n```mermaid\npie\n```\n");
    await editor.settle();
    expect(editor.find("small")?.textContent).toContain(script);
    expectHarmless(editor);
  });

  it("cannot put a script into the name of a file or a suggestion", async () => {
    const editor = new OpenEditor("x", { attachmentInfo: async () => ({ name: script, mediaType: script, size: 1 }) });
    editor.set({ documentKey: "2", text: `x\n\n[a](attachment:${hash})` });
    await editor.settle();
    expect(editor.find(".cm-link-file")?.title).toContain(script);
    expectHarmless(editor);
  });
});

describe("an address", () => {
  it("must be complete and of a known kind", () => {
    const refused =
      "javascript:x|JAVASCRIPT:x|\tjavascript:x|data:text/html,x|file:///etc|/a|//a.b|a.b|#a|https:/a|blob:x|attachment:12|https://a b";
    for (const address of refused.split("|")) expect(readAddress(address), address).toBeNull();
    expect(readAddress("mailto:a@example.org")).toEqual({ kind: "web", address: "mailto:a@example.org" });
    expect(readAddress(`attachment:${hash}`)).toEqual({ kind: "attachment", hash });
  });
});

describe("a diagram", () => {
  it("is drawn with settings that a note cannot change", async () => {
    drawn.render.mockResolvedValue({ svg: "" });
    const job = {
      number: 1,
      kind: "diagram",
      source: "%%{init: {}}%%\nflowchart LR\n a",
      isDark: true,
      sharpness: 1,
    } as const;
    await prepare(job);
    const [settings] = drawn.initialize.mock.lastCall ?? [];
    expect(settings).toMatchObject({ securityLevel: "strict", htmlLabels: false, theme: "dark" });
    // Mermaid has its own list of what a note cannot change, with `securityLevel`. Another one would replace it.
    expect(settings.secure).toBeUndefined();
    expect(drawn.parse).toHaveBeenLastCalledWith("flowchart", { suppressErrors: true });
  });
});

describe("a drawing", () => {
  const withElement = (element: object, files = {}) => JSON.stringify({ elements: [element], files });

  it("is only read if it is surely harmless", () => {
    const refused = [
      "{",
      "[]",
      '{"elements":{}}',
      withElement({ type: "embeddable" }),
      withElement({ type: "constructor" }),
      withElement({ type: "iframe" }),
      withElement({ type: "image" }, { a: { dataURL: "https://example.org/a.png" } }),
      withElement({ type: "image" }, { a: { dataURL: "data:text/html,x" } }),
    ];
    for (const text of refused) expect(readScene(text), text).toBeNull();
    expect(readScene(withElement({ type: "rectangle", x: 1, width: 5 }))?.elements.length).toBe(1);
  });
});

describe("a text made to be slow", () => {
  // The slowest took 0.4 s at this size. Before the limits in markdown.ts, some took minutes.
  const size = 80_000;
  const longest = 3_000;
  it("is read in time", () => {
    for (const [name, make] of Object.entries(hostileTexts)) {
      const body = make(size);
      const start = performance.now();
      const tree = markdownLanguage.parser.parse(body);
      const doc = Text.of(body.split("\n"));
      let left = 200; // More than a window shows.
      tree.iterate({
        enter(node) {
          if (isLeaf(node) && node.to - node.from <= longestLeaf && left-- > 0)
            findInLeaf(node, doc, definitionsOf(tree, doc));
        },
      });
      expect(performance.now() - start, name).toBeLessThan(longest);
    }
  }, 120_000);
});
