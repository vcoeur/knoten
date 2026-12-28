// @vitest-environment jsdom
import { undo } from "@codemirror/commands";
import { act } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { readScene, writeScene } from "./drawingScene";
import { whileOpen, writeOpenDrawing } from "./openDrawing";
import { PictureFailure } from "./pictureFrame";
import { allowanceField } from "./pictures";
import { closeEditors, OpenEditor } from "./testing/editor";
import { aPicture, draw as drawInFrame, frames } from "./testing/pictureFrame";

type Element = Record<string, unknown>;
const png = { id: "p", dataURL: "data:image/png;base64,AA==" };

/** Stands in for Excalidraw, which needs a real canvas. `draw` is what the user does. */
const canvas = vi.hoisted(() => ({
  elements: [] as Record<string, unknown>[],
  deleted: [] as Record<string, unknown>[],
  files: {} as Record<string, unknown>,
  changed: () => {},
}));
vi.setConfig({ testTimeout: 20_000 });
vi.mock("./pictureFrame", async (original) => ({
  ...(await original<object>()),
  ...(await import("./testing/pictureFrame")).fake,
}));
vi.mock("./excalidraw", () => ({
  Excalidraw: (props: { initialData: typeof canvas; excalidrawAPI(api: object): void; onChange(): void }) => {
    if (canvas.changed !== props.onChange) {
      if (canvas.elements.length === 0) Object.assign(canvas, structuredClone(props.initialData));
      canvas.changed = props.onChange;
      props.excalidrawAPI({
        getSceneElements: () => canvas.elements,
        getSceneElementsIncludingDeleted: () => [...canvas.elements, ...canvas.deleted],
        getAppState: () => ({ viewBackgroundColor: "#fff", zoom: 3 }),
        getFiles: () => canvas.files,
      });
    }
    return null;
  },
}));

afterEach(() => {
  closeEditors();
  canvas.elements = [];
  canvas.deleted = [];
  canvas.files = {};
});

const box = (id: string): Element => ({ id, type: "rectangle", x: 0, y: 0, width: 10, height: 10 });
const drawingOf = (...elements: Element[]) => `{"elements":${JSON.stringify(elements)},"appState":{"theme":"kept"}}`;
const before = `a\r\n\r\n\`\`\`drawing\r\n${drawingOf(box("old"))}\r\n\`\`\`\r\nb\r\n`;

const dialog = () => document.querySelector(".note-drawing-dialog");
const button = (name: string) =>
  [...(dialog()?.querySelectorAll("button") ?? [])].find((one) => one.textContent === name) as HTMLButtonElement;

/** The window is loaded when it is needed, which takes a while on a busy computer. */
const untilOpen = (editor: OpenEditor) =>
  vi.waitFor(async () => {
    await editor.settle(10);
    expect(dialog()).not.toBeNull();
  }, 10_000);

/** A drawing can be opened once its picture is there. */
const clickDrawing = async (editor: OpenEditor) => {
  await vi.waitFor(() => expect(editor.find(".cm-drawing")).not.toBeNull(), 10_000);
  act(() => editor.find<HTMLButtonElement>(".cm-drawing")?.click());
};

/** Done waits for the picture of the drawing. */
async function done(editor: OpenEditor) {
  act(() => button("Done").click());
  await editor.settle();
}

async function openDrawing(text = before): Promise<OpenEditor> {
  const editor = new OpenEditor(text);
  await clickDrawing(editor);
  await untilOpen(editor);
  return editor;
}

function draw(...elements: Element[]) {
  act(() => {
    dialog()?.dispatchEvent(new Event("pointerdown", { bubbles: true }));
    canvas.elements = [...canvas.elements, ...elements];
    canvas.changed();
  });
}

/** The ids of the shapes in the only drawing of a note. */
const shapesIn = (text = "") => [...text.matchAll(/"id":"(\w+)"/g)].map(([, id]) => id);

describe("the window for a drawing", () => {
  it("writes the drawing with Done, and nothing else", async () => {
    const editor = await openDrawing();
    draw(box("new"));
    await done(editor);
    expect(dialog()).toBeNull();
    expect(shapesIn(editor.text)).toEqual(["old", "new"]);
    expect(editor.text).toMatch(/^a\r\n\r\n```drawing\r\n\{[^`]*\}\r\n```\r\nb\r\n$/);
    expect(editor.text.replaceAll("\r\n", "")).not.toMatch(/[\r\n]/);
    act(() => void undo(editor.view));
    expect(editor.text).toBe(before);
  });

  it("changes nothing with Cancel, or without a change", async () => {
    const editor = await openDrawing();
    draw(box("new"));
    act(() => button("Cancel").click());
    expect(editor.text).toBe(before);
    await clickDrawing(editor);
    canvas.elements = [box("old")];
    draw();
    await done(editor);
    expect(editor.text).toBe(before);
  });

  it("writes what was drawn last into its own note when another one is opened", async () => {
    const editor = await openDrawing();
    editor.echo = false;
    draw(box("new"));
    editor.set({ documentKey: "2", text: before });
    expect(dialog()).toBeNull();
    expect(editor.changes).toHaveLength(1);
    expect(shapesIn(editor.changes[0])).toEqual(["old", "new"]);
    expect(editor.text).toBe(before);
  });

  it("writes what was drawn last when the page removes the editor or ends", async () => {
    const first = await openDrawing();
    draw(box("new"));
    closeEditors();
    expect(shapesIn(first.changes.at(-1))).toEqual(["old", "new"]);
    canvas.elements = [];
    for (const [target, event] of [
      [window, "pagehide"],
      [window, "beforeunload"],
      [document, "visibilitychange"],
    ] as const) {
      const editor = await openDrawing();
      let kept = "";
      const keep = () => {
        writeOpenDrawing();
        kept = editor.changes.at(-1) ?? "";
      };
      target.addEventListener(event, keep); // As the page does. That a real event comes in time is a browser test.
      draw(box("new"));
      act(() => void target.dispatchEvent(new Event(event)));
      target.removeEventListener(event, keep);
      expect(shapesIn(kept), event).toEqual(["old", "new"]);
      closeEditors();
      canvas.elements = [];
    }
  });

  it("is not asked any more to write once it is closed", () => {
    const write = vi.fn();
    const end = whileOpen(write);
    writeOpenDrawing();
    end();
    writeOpenDrawing();
    expect(write).toHaveBeenCalledTimes(1);
  });

  it("writes nothing into a note that has become read-only, and says so", async () => {
    const editor = await openDrawing();
    draw(box("new"));
    editor.set({ readOnly: true });
    expect(dialog()).toBeNull();
    expect(editor.text).toBe(before);
    expect(editor.changes).toEqual([]);
    expect(editor.find("output")?.textContent).toContain("can no longer be changed");
  });

  it("stays open and says why if the drawing could not be opened again", async () => {
    const image = { ...box("new"), type: "image", fileId: "svg" };
    const refused: [make: () => void, reason: string][] = [
      [() => draw({ ...box("new"), type: "embeddable" }), "do not accept"],
      [
        () => {
          canvas.files = { svg: { dataURL: "data:image/svg+xml,x" } };
          draw(image);
        },
        "do not accept",
      ],
      [
        () => {
          drawInFrame.mockRejectedValueOnce(new PictureFailure("time"));
          draw(box("new"));
        },
        "longer than 3 seconds",
      ],
      [
        () => {
          canvas.files = { svg: { dataURL: `data:image/png,${"A".repeat(1_600_000)}` } };
          draw(image);
        },
        "too long",
      ],
    ];
    for (const [make, reason] of refused) {
      const editor = await openDrawing(before.replace('"old"', `"old${refused.findIndex(([one]) => one === make)}"`));
      make();
      await done(editor);
      expect(dialog()?.querySelector("output")?.textContent).toMatch(reason);
      // It is in the note all the same, so that a crash loses nothing.
      expect(shapesIn(editor.text)).toContain("new");
      canvas.elements = canvas.elements.slice(0, 1);
      draw(box("good"));
      await done(editor);
      expect(dialog(), reason).toBeNull();
      expect(shapesIn(editor.text)).toHaveLength(2);
      expect(shapesIn(editor.text)).toContain("good");
      closeEditors();
      canvas.elements = [];
      canvas.files = {};
    }
  });

  it("says at once that a part is not accepted, and keeps the drawing if the user insists", async () => {
    const editor = await openDrawing();
    draw({ ...box("new"), type: "embeddable" });
    await editor.settle(1_100);
    expect(dialog()?.querySelector("output")?.textContent).toContain("do not accept");
    await done(editor);
    expect(dialog()).not.toBeNull();
    await done(editor);
    expect(dialog()).toBeNull();
    expect(shapesIn(editor.text)).toEqual(["old", "new"]);
  });

  it("does not write what is only looked at, nor before the user pauses", async () => {
    const editor = await openDrawing();
    canvas.elements = [{ ...box("old"), completed: true }]; // Excalidraw does so with old drawings.
    act(() => canvas.changed());
    await done(editor);
    expect(editor.changes).toEqual([]);
    canvas.elements = [];
    await clickDrawing(editor);
    await untilOpen(editor);
    act(() => dialog()?.dispatchEvent(new Event("pointerdown", { bubbles: true })));
    act(() => canvas.changed());
    await editor.settle(1_100);
    await done(editor);
    expect(editor.changes).toEqual([]);
    await clickDrawing(editor);
    canvas.elements = [box("old")];
    draw(box("new"));
    expect(editor.changes).toEqual([]);
    await editor.settle(1_100);
    expect(shapesIn(editor.text)).toEqual(["old", "new"]);
  });

  it("writes before the note is saved with Ctrl+S", async () => {
    let saved = "";
    const editor = await openDrawing();
    editor.set({
      onSave: () => {
        saved = editor.text;
      },
    });
    draw(box("new"));
    act(() => {
      dialog()?.dispatchEvent(new KeyboardEvent("keydown", { key: "s", ctrlKey: true, bubbles: true }));
    });
    expect(shapesIn(saved)).toEqual(["old", "new"]);
  });

  it("opens only for a drawing that was drawn", async () => {
    let fail = (_: Error) => {};
    drawInFrame.mockReturnValueOnce(new Promise((_, reject) => (fail = reject)));
    const editor = new OpenEditor(before.replace("old", "slow"));
    await editor.settle();
    expect(editor.find(".cm-drawing-place")).not.toBeNull();
    expect(editor.find(".cm-drawing")).toBeNull();
    fail(new PictureFailure("time"));
    await vi.waitFor(() => expect(editor.find("small")?.textContent).toContain("longer than 3 seconds"));
    expect(editor.find(".cm-drawing")).toBeNull();
    expect(editor.find("pre")?.textContent).toContain('"slow"');
    act(() => editor.find<HTMLButtonElement>(".cm-drawing-place button")?.click());
    await clickDrawing(editor);
    await untilOpen(editor);
  });
});

describe("the note behind the window", () => {
  it("does not draw the open drawing, but keeps its picture, and draws it once with Done", async () => {
    const editor = await openDrawing(before.replace("old", "seen"));
    const picture = editor.find(".cm-drawing img");
    expect(picture).not.toBeNull();
    drawInFrame.mockClear();
    for (const id of ["one", "two"]) {
      draw(box(id));
      await editor.settle(1_100);
      expect(shapesIn(editor.text)).toContain(id);
    }
    expect(drawInFrame).not.toHaveBeenCalled();
    expect(editor.find(".cm-drawing img")).toBe(picture);
    await done(editor);
    await vi.waitFor(() => expect(editor.find(".cm-drawing img")).not.toBeNull());
    expect(editor.find(".cm-drawing img")).not.toBe(picture);
    expect(drawInFrame).toHaveBeenCalledTimes(1);
    expect(drawInFrame.mock.lastCall?.[1]).toBe(20_000);
  });

  it("draws other pictures meanwhile", async () => {
    const editor = await openDrawing(before.replace("old", "with"));
    drawInFrame.mockClear();
    editor.type("\n\n```mermaid\npie\n```\n\n", 1);
    await editor.settle();
    expect(drawInFrame.mock.calls.map(([{ kind }]) => kind)).toEqual(["diagram"]);
  });
});

describe("Done", () => {
  /** Holds the next picture back. */
  function hold(isStarted = true) {
    let give = (_?: Error) => {};
    drawInFrame.mockImplementationOnce((_request, _time, started = () => {}) => {
      if (isStarted) started();
      return new Promise((resolve, reject) => {
        give = (failure) => (failure ? reject(failure) : resolve(aPicture()));
      });
    });
    return (failure?: Error) => give(failure);
  }

  it("says that it is working, and writes what is drawn meanwhile", async () => {
    const editor = await openDrawing(before.replace("old", "during"));
    draw(box("one"));
    const give = hold();
    await done(editor);
    expect(dialog()?.textContent).toContain("Checking");
    expect(button("Done").disabled).toBe(true);
    draw(box("two"));
    give();
    await editor.settle();
    expect(dialog()).toBeNull();
    expect(shapesIn(editor.text)).toEqual(["during", "one", "two"]);
  });

  it("can be stopped, and be used again", async () => {
    const editor = await openDrawing(before.replace("old", "stopped"));
    draw(box("one"));
    hold();
    await done(editor);
    act(() => button("Go on drawing").click());
    await editor.settle();
    expect(dialog()?.textContent).not.toContain("Checking");
    expect(dialog()?.querySelector("output")?.textContent).toBe("");
    await done(editor);
    expect(dialog()).toBeNull();
    expect(shapesIn(editor.text)).toEqual(["stopped", "one"]);
  });

  it("closes after five seconds if the frame does not start", async () => {
    const editor = await openDrawing(before.replace("old", "unloaded"));
    draw(box("one"));
    const give = hold(false);
    await done(editor);
    await editor.settle(4_000);
    expect(dialog()).not.toBeNull();
    await editor.settle(1_300);
    expect(dialog()).toBeNull();
    expect(shapesIn(editor.text)).toEqual(["unloaded", "one"]);
    give(new PictureFailure("loading"));
    await editor.settle();
  });
});

describe("a picture that needs longer", () => {
  it("gets it with Try again, and can be stopped", async () => {
    drawInFrame.mockRejectedValueOnce(new PictureFailure("time"));
    const editor = new OpenEditor(before.replace("old", "long"));
    const buttonIn = () => editor.find<HTMLButtonElement>(".cm-drawing-place button");
    await vi.waitFor(() => expect(buttonIn()?.textContent).toBe("Try again"));
    drawInFrame.mockReturnValueOnce(new Promise(() => {}));
    buttonIn()?.focus();
    act(() => buttonIn()?.click());
    expect(editor.find(".cm-drawing-place")?.textContent).toContain("up to 20 seconds");
    expect(document.activeElement).toBe(buttonIn());
    await vi.waitFor(() => expect(drawInFrame.mock.lastCall?.[1]).toBe(20_000));
    expect(buttonIn()?.textContent).toBe("Stop");
    act(() => buttonIn()?.click());
    await vi.waitFor(() => expect(editor.find("small")?.textContent).toContain("was stopped"));
    act(() => buttonIn()?.click());
    await vi.waitFor(() => expect(editor.find(".cm-drawing img")).not.toBeNull());
  });

  it("lets the other pictures of its note be drawn again", async () => {
    const pie = (name: string) => `\n\n\`\`\`mermaid\npie\n "${name}": 1\n\`\`\`\n\n`;
    const editor = new OpenEditor("start\n\n");
    for (let i = 0; i < 3; i++) editor.view.state.field(allowanceField).countFailure(3_000, true);
    editor.type(pie("a"), 5);
    await vi.waitFor(() => expect(editor.find("small")?.textContent).toContain("other pictures"));
    act(() => editor.find<HTMLButtonElement>(".cm-diagram button")?.click());
    await vi.waitFor(() => expect(editor.parent.querySelectorAll(".cm-diagram img")).toHaveLength(1));
    editor.type(pie("b"), 5);
    await vi.waitFor(() => expect(editor.parent.querySelectorAll(".cm-diagram img")).toHaveLength(2));
  });

  it("frees the address of each picture once it is shown", async () => {
    const free = vi.spyOn(URL, "revokeObjectURL");
    const editor = new OpenEditor(before.replace("old", "freed"));
    await vi.waitFor(() => expect(editor.find(".cm-drawing img")).not.toBeNull());
    expect(free).not.toHaveBeenCalled();
    editor.find(".cm-drawing img")?.dispatchEvent(new Event("load"));
    expect(free).toHaveBeenCalledWith("blob:picture");
  });
});

describe("a drawing that can stop the page when it opens", () => {
  /** One that was drawn, but only in the longer time. */
  async function showSlow(id: string): Promise<OpenEditor> {
    drawInFrame.mockImplementationOnce(async () => {
      frames[frames.length - 1].time = 9_000;
      return aPicture();
    });
    const editor = new OpenEditor(before.replace("old", id));
    await clickDrawing(editor);
    return editor;
  }
  const buttonIn = (editor: OpenEditor, name: string) =>
    [...editor.parent.querySelectorAll("button")].find((one) => one.textContent === name);

  it("asks first, and opens only after the page has had the time to keep the text", async () => {
    const editor = await showSlow("asked");
    expect(editor.find("small")?.textContent).toContain("may not react");
    expect(document.activeElement).toBe(buttonIn(editor, "Open it"));
    await editor.settle(1_200);
    expect(dialog()).toBeNull();
    act(() => buttonIn(editor, "Open it")?.click());
    await editor.settle(700);
    expect(dialog()).toBeNull();
    await untilOpen(editor);
    expect(editor.find("small")).toBeNull();
    draw(box("new"));
    await done(editor);
    expect(shapesIn(editor.text)).toEqual(["asked", "new"]);
  });

  it("stays closed with Cancel, also right after the answer, and asks again at the next click", async () => {
    const editor = await showSlow("refused");
    act(() => buttonIn(editor, "Open it")?.click());
    act(() => buttonIn(editor, "Cancel")?.click());
    expect(editor.find("small")).toBeNull();
    expect(document.activeElement).toBe(editor.find(".cm-drawing"));
    await editor.settle(1_200);
    expect(dialog()).toBeNull();
    await clickDrawing(editor);
    await clickDrawing(editor);
    expect(editor.parent.querySelectorAll("small")).toHaveLength(1);
  });

  it("is not asked about after Done if it was drawn quickly", async () => {
    const editor = await openDrawing(before.replace("old", "quick"));
    draw(box("new"));
    await done(editor);
    await clickDrawing(editor);
    await untilOpen(editor);
  });
});

describe("a part that Excalidraw drops when it opens a drawing", () => {
  it("stays in the note, but not what the user removes", async () => {
    const text = { id: "tiny", type: "text", width: 0, height: 0, text: "Pay", link: "https://example.org" };
    const editor = await openDrawing(
      before.replace(drawingOf(box("old")), drawingOf(box("first"), text, box("second"))),
    );
    canvas.elements = [box("first")];
    canvas.deleted = [box("second")];
    draw(box("new"));
    await done(editor);
    expect(shapesIn(editor.text)).toEqual(["first", "new", "tiny"]);
    expect(editor.text).toContain('"link":"https://example.org"');
    expect(drawInFrame.mock.lastCall?.[0].source).toContain("tiny");
  });

  it("is found once, so that what goes later does not come back", async () => {
    const text = { id: "tiny", type: "text", width: 0, height: 0, text: "Pay" };
    const editor = await openDrawing(before.replace(drawingOf(box("old")), drawingOf(box("gone"), text)));
    canvas.elements = [box("gone")];
    act(() => canvas.changed()); // As Excalidraw does once it has read the drawing.
    canvas.elements = []; // Not even marked as deleted, as when a file replaces the drawing.
    draw(box("new"));
    await done(editor);
    expect(shapesIn(editor.text)).toEqual(["new", "tiny"]);
  });

  it("does not come twice if Excalidraw has given it an id", async () => {
    const editor = await openDrawing(before.replace('"old"', '""'));
    canvas.elements = [box("given")];
    draw(box("new"));
    await done(editor);
    expect(shapesIn(editor.text)).toEqual(["given", "new"]);
    expect(editor.text).not.toContain('"id":""');
  });
});

describe("a new drawing", () => {
  it("stands behind the block with the cursor, and is open", async () => {
    for (const [text, at, wanted] of [
      ["", 0, "```drawing\n```"],
      ["one", 1, "one\n\n```drawing\n```"],
      ["one\r\ntwo\r\n\r\nend\r\n", 1, "one\r\ntwo\r\n\r\n```drawing\r\n```\r\n\r\nend\r\n"],
      ["- a\n- b\nend", 1, "- a\n- b\nend\n\n```drawing\n```"],
      ["# a\nend", 1, "# a\n\n```drawing\n```\n\nend"],
      ["a\n\nb", 2, "a\n```drawing\n```\n\nb"],
      ["```\ncode\n```\n", 5, "```\ncode\n```\n\n```drawing\n```\n"],
    ] as const) {
      const editor = new OpenEditor(text);
      act(() => editor.view.dispatch({ selection: { anchor: at } }));
      act(() => editor.handle.current?.insertDrawing());
      await untilOpen(editor);
      expect(editor.text).toBe(wanted);
      act(() => button("Cancel").click());
      act(() => void undo(editor.view));
      expect(editor.text).toBe(text);
      closeEditors();
    }
  });

  it("does not split a code block at the end of a large note that is not read yet", async () => {
    const text = `${"Some *words*.\n\n".repeat(45_000)}\`\`\`js\n${"code\n".repeat(50_000)}\`\`\`\n`;
    const editor = new OpenEditor(text);
    act(() => editor.view.dispatch({ selection: { anchor: text.indexOf("code") + 2 } }));
    act(() => editor.handle.current?.insertDrawing());
    expect(editor.text).toBe(`${text.trimEnd()}\n\n\`\`\`drawing\n\`\`\`\n`);
    await untilOpen(editor);
  }, 60_000);

  it("is not put into a note that is too long for drawings, which says so", () => {
    const text = "word ".repeat(310_000);
    const editor = new OpenEditor(text);
    act(() => editor.handle.current?.insertDrawing());
    expect(editor.text).toBe(text);
    expect(editor.find("output")?.textContent).toContain("too long");
  });

  it("is not put into a note that cannot be changed", () => {
    const editor = new OpenEditor("one", { readOnly: true });
    act(() => editor.handle.current?.insertDrawing());
    expect(editor.text).toBe("one");
  });
});

describe("the text of a drawing", () => {
  it("keeps the files in use, the state, and fields that are not known here", () => {
    const scene = readScene(
      `{"type":"excalidraw","source":"somewhere","elements":[],"appState":{"theme":"dark"},"files":{}}`,
    );
    const image = { ...box("i"), type: "image", fileId: "p" };
    const state = { viewBackgroundColor: "#eee", scrollX: 5 };
    const text = writeScene(scene as never, [box("a"), image], state, { p: png, unused: png });
    expect(JSON.parse(text)).toEqual({
      type: "excalidraw",
      version: 2,
      source: "somewhere",
      elements: [box("a"), image],
      appState: { theme: "dark", viewBackgroundColor: "#eee" },
      files: { p: png },
    });
    expect(text.split("\n")).toHaveLength(4);
    expect(readScene(text)).not.toBeNull();
  });
});

describe("a drawing with an SVG image", () => {
  const read = (elements: object[], files: object = {}) => readScene(JSON.stringify({ elements, files }));

  it("is not read", () => {
    for (const dataURL of ["data:image/svg+xml;base64,PHN2Zy8+", "DATA:image/SVG+xml,%3Csvg/%3E"]) {
      expect(read([], { a: { dataURL } }), dataURL).toBeNull();
    }
  });

  it("is not mistaken for a usual one", () => {
    const filled = { ...box("a"), width: 90_000, height: 90_000, backgroundColor: "#f00" };
    for (const fillStyle of ["solid", "hachure", "cross-hatch", "zigzag"]) {
      expect(read(Array.from({ length: 500 }, () => ({ ...filled, fillStyle }))), fillStyle).not.toBeNull();
    }
    expect(read([{ ...box("a"), type: "frame", name: null }], { p: png })).not.toBeNull();
  });
});
