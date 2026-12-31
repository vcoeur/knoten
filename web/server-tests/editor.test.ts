import type { CDPSession } from "playwright-core";
import { describe, expect, it } from "vitest";
import { Random } from "../src/editor/testing/random";
import { inEditor, write as writeInto } from "./inEditor";
import { logIn, openSetting } from "./visitor";

// How Chrome itself changes the page can only be seen in Chrome. Most of these tests failed while the editor let it.

const here = openSetting();

const textNow = () => inEditor(here.page, (view) => view.state.sliceDoc(), null);
const write = (text: string) => writeInto(here.page, text);
const select = (from: number, to: number) =>
  inEditor(
    here.page,
    (view, [anchor, head]) => {
      view.focus();
      view.dispatch({ selection: { anchor, head }, scrollIntoView: true });
    },
    [from, to],
  );
const pause = (milliseconds: number) => new Promise((done) => setTimeout(done, milliseconds));

async function openNote(title: string, body = "start"): Promise<{ id: string; devtools: CDPSession }> {
  here.create(title, body);
  const { id } = here.read(title);
  await logIn(here.page, `/notes/${id}`);
  await here.page.locator(".cm-content").waitFor();
  return { id, devtools: await here.context.newCDPSession(here.page) };
}

/** What the server has after Ctrl+S. */
async function saved(title: string): Promise<string> {
  await here.page.keyboard.press("Control+s");
  await here.page.getByText("Saved", { exact: true }).waitFor();
  return here.read(title).body;
}

/** Runs a command of the browser, as its menus and some keyboards do, and not a key. */
async function command(devtools: CDPSession, name: string): Promise<void> {
  const key = { key: "F20", code: "F20", windowsVirtualKeyCode: 131 };
  await devtools.send("Input.dispatchKeyEvent", { type: "rawKeyDown", ...key, commands: [name] });
  await devtools.send("Input.dispatchKeyEvent", { type: "keyUp", ...key });
}

/** Writes as an input method does: the letters change until the last ones are taken. */
async function compose(devtools: CDPSession, steps: string[]): Promise<void> {
  for (const text of steps) {
    await devtools.send("Input.imeSetComposition", { text, selectionStart: text.length, selectionEnd: text.length });
  }
  await devtools.send("Input.insertText", { text: steps.at(-1) as string });
  await pause(10);
}

const table = "| a | b |\n|---|---|\n| [[c]] | d |";
const diagram = "```mermaid\nflowchart LR\n a --> b\n```";
const drawing = '```drawing\n{"elements": [ ]}\n```';
const korean = ["ㅎ", "하", "한"];

describe("only what is selected changes", () => {
  const cases: [name: string, before: string, selected: string, after: string][] = [
    ["in front of a table", "on", "e\nt", `wo\n\n${table}\n\nend\n`],
    ["in front of a diagram", "on", "e\nt", `wo\n${diagram}\nend\n`],
    ["in front of a drawing", "on", "e\nt", `wo\n${drawing}\n    end`],
    ["in front of two diagrams", "on", "e\nt", `wo\n${diagram}\nmiddle\n${diagram}\nend`],
    ["over a table", "on", `e\n\n${table}\n\ne`, "nd\n"],
    ["in front of invisible signs", "on", "e\nt", "w\u202eo\u202c \u200b \ufeff end\nnext\n"],
    ["in front of a lone CR", "on", "e\nt", "wo\rthree\nnext\n"],
    ["over a link", "x\nabc ", "[x](https://a.b) d", "ef\n"],
  ];
  const changes: [name: string, inserted: string, make: (devtools: CDPSession) => Promise<void>][] = [
    ["a key", "*", () => here.page.keyboard.press("*")],
    ["the Backspace key", "", () => here.page.keyboard.press("Backspace")],
    ["the delete command", "", (devtools) => command(devtools, "deleteBackward")],
    ["an input method", "한", (devtools) => compose(devtools, korean)],
  ];

  for (const lineEnd of ["\n", "\r\n"]) {
    it(`with ${JSON.stringify(lineEnd)}`, async () => {
      const title = `Fixed ${lineEnd.length}`;
      const { devtools } = await openNote(title);
      const wrong: string[] = [];
      let last = "";
      for (const [place, ...parts] of cases) {
        const [before, selected, after] = parts.map((part) => part.replaceAll("\n", lineEnd));
        for (const [change, inserted, make] of changes) {
          await write(before + selected + after);
          await pause(60); // Tables, diagrams and drawings appear.
          await select(before.length, before.length + selected.length);
          await make(devtools);
          await pause(15);
          last = await textNow();
          if (last !== before + inserted + after) wrong.push(`${change} ${place}: ${JSON.stringify(last)}`);
        }
      }
      expect(wrong).toEqual([]);
      expect(await saved(title)).toBe(last);
      expect(here.problems).toEqual([]);
    });
  }
});

it("changes one character with a click on a task box, also behind a lone CR", async () => {
  await openNote("Task");
  await write("a\n\r  - [ ] two\n- [x] three\nend");
  await here.page.locator(".cm-task").first().click();
  await here.page.locator(".cm-task").last().click();
  expect(await textNow()).toBe("a\n\r  - [x] two\n- [ ] three\nend");
});

describe("a change that comes from a menu, a dictation or an extension", () => {
  /** As the browser announces it. What it would then do itself is not tested, because no change must be left to it. */
  const announce = (inputType: string, text: string | null) =>
    here.page.evaluate(
      ([inputType, text]) => {
        const dataTransfer = new DataTransfer();
        if (text !== null) dataTransfer.setData("text/plain", text);
        const event = new InputEvent("beforeinput", {
          inputType: inputType as string, dataTransfer, bubbles: true, cancelable: true,
        }); // biome-ignore format: short
        return document.querySelector(".cm-content")?.dispatchEvent(event) === false;
      },
      [inputType, text],
    );
  const note = `one\ntwo\n\n${table}\n\n\u202eend\u202c\n`;

  it("changes only what is selected", async () => {
    await openNote("Announced");
    for (const [inputType, text, wanted] of [
      ["insertReplacementText", "x", "x"],
      ["insertFromYank", "x\r\ny", "x\ny"],
      ["insertParagraph", null, "\n"],
      ["insertLineBreak", null, "\n"],
    ] as const) {
      await write(note);
      await pause(60);
      await select(2, 5);
      expect(await announce(inputType, text), inputType).toBe(true);
      await pause(15);
      expect(await textNow(), inputType).toBe(note.slice(0, 2) + wanted + note.slice(5));
    }
    await write(note);
    await select(3, 3);
    expect(await announce("insertParagraph", null)).toBe(true);
    expect(await textNow()).toBe(`one\n${note.slice(3)}`);
  });

  it("changes the lines right with the commands of the browser", async () => {
    const { devtools } = await openNote("Commands");
    for (const [name, at, wanted] of [
      ["insertNewline", 3, `one\n${note.slice(3)}`],
      ["insertParagraph", 3, `one\n${note.slice(3)}`],
    ] as const) {
      await write(note);
      await pause(60);
      await select(at, at);
      await command(devtools, name);
      await pause(15);
      expect(await textNow(), name).toBe(wanted);
    }
  });

  it("deletes to the end of the paragraph, not of the visible line", async () => {
    await openNote("Paragraph");
    const long = "word ".repeat(100);
    for (const [inputType, wanted] of [
      ["deleteHardLineForward", `a\r\n${long.slice(0, 50)}\r\nb\r\n`],
      ["deleteHardLineBackward", `a\r\n${long.slice(50)}\r\nb\r\n`],
    ] as const) {
      await write(`a\r\n${long}\r\nb\r\n`);
      await select(53, 53);
      expect(await announce(inputType, null)).toBe(true);
      expect(await textNow(), inputType).toBe(wanted);
    }
  });

  it("composes between a lone CR and an LF without changing their order", async () => {
    const { devtools } = await openNote("Between");
    await write("x\ryes\nend");
    await select(2, 5);
    await compose(devtools, ["に", "日本"]);
    expect(await textNow()).toBe("x\r日本\nend");
  });
});

it("lets the browser find a text in a long paragraph", async () => {
  await openNote("Long");
  const words = Array.from({ length: 700 }, (_, i) => `w${i}`).join(" ");
  await write(`start\n\n${words}\n`);
  await select(0, 0);
  for (const at of [240, 490, 1_245, 2_495]) {
    const wanted = words.slice(at, at + 20);
    expect(
      await here.page.evaluate((wanted) => (window as unknown as { find(text: string): boolean }).find(wanted), wanted),
    ).toBe(true);
    expect(await here.page.evaluate(() => getSelection()?.toString())).toBe(wanted);
    await select(0, 0);
  }
});

describe("random work changes only the text at the cursor", () => {
  const pieces = [
    table, diagram, drawing, "", "plain word", "trailing   ", "- one", "  - [ ] two", "> quote", "é 😀 x", "Under\n===",
    "[[Note]] and [[Other|label]] #tag", "**bold** `code`", "\u202eabc\u202c \u200b", "[x](https://a.b 'c')", "x\ry",
    "日本語", "```js\n\tcode \n```", "***", "    indented",
  ]; // biome-ignore format: a list
  const kinds: Record<string, string[]> = { LF: ["\n"], "CR LF": ["\r\n"], mixed: ["\n", "\r\n", "\r\r\n"] };
  const commands = ["deleteBackward", "deleteForward", "deleteWordBackward", "deleteWordForward", "deleteToEndOfLine"];
  const composed = [["に", "にほ", "日本"], ["e", "é"], korean]; // biome-ignore format: a list
  // More can be asked for with KNOTEN_ROUNDS.
  const notes = Number(process.env.KNOTEN_ROUNDS ?? 12);
  const stepsInNote = 14;

  for (const [kind, lineEnds] of Object.entries(kinds)) {
    it(`in a note with ${kind}`, async () => {
      const { devtools } = await openNote(`Random ${kind}`);
      const wrong: string[] = [];
      const letters = new Intl.Segmenter();
      let last = "";
      for (let seed = 0; seed < notes; seed++) {
        const random = new Random(seed);
        const lines = Array.from({ length: 4 + random.below(8) }, () => random.pick(pieces))
          .join("\n")
          .split("\n");
        last = lines.map((line) => line + random.pick(lineEnds)).join("");
        await write(last);
        await pause(60);
        for (let step = 0; step < stepsInNote; step++) {
          const text = last;
          // Only places between two whole letters, where a user can put the cursor.
          const places = [0];
          for (const { index, segment } of letters.segment(text)) places.push(index + segment.length);
          const first = random.below(places.length);
          const isSelecting = random.below(3) > 0;
          const second = isSelecting ? Math.min(places.length - 1, first + random.below(12)) : first;
          const [from, to] = [places[first], places[second]];
          const [head, tail] = [text.slice(0, from), text.slice(to)];
          if (head.endsWith("\r") && tail.startsWith("\n")) continue; // Together they become one line end.
          await select(from, to);
          const work = random.pick(["type", "key", "command", "compose"]);
          const name = work === "command" ? random.pick(commands) : random.pick(["Backspace", "Delete"]);
          let inserted = "";
          if (work === "type") {
            inserted = random.pick(["a", "é", "*", " ", "|", "#", "`", ">", "-"]);
            await here.page.keyboard.insertText(inserted);
          } else if (work === "compose") {
            const steps = random.pick(composed);
            inserted = steps.at(-1) as string;
            await compose(devtools, steps);
          } else if (work === "command") await command(devtools, name);
          else await here.page.keyboard.press(name);
          await pause(5);
          last = await textNow();
          const lost = text.length - last.length;
          const isDeleting = (work === "command" || work === "key") && from === to && lost >= 0;
          const isBackward = name.endsWith("Backward") || name === "Backspace";
          const aroundDeleted = isBackward ? text.slice(0, from - lost) + tail : head + text.slice(from + lost);
          if (last !== (isDeleting ? aroundDeleted : head + inserted + tail)) {
            wrong.push(
              `seed ${seed} step ${step} ${work} ${name} ${inserted} at ${from}-${to}: ${JSON.stringify([text, last])}`,
            );
          }
        }
      }
      expect(wrong).toEqual([]);
      expect(await saved(`Random ${kind}`)).toBe(last);
      expect(here.problems).toEqual([]);
    });
  }
});

describe("a note that the user leaves", () => {
  /** Opens a note from a link in another one, so that Back leads away from it without loading the page again. */
  async function openFromOther(title: string): Promise<void> {
    const { page } = here;
    here.create(title, "one");
    await openNote(`Before ${title}`, `x\n\n[[${title}]]`);
    await page.locator(".cm-link-note").click();
    await page.waitForURL(`**/notes/${here.read(title).id}`);
    await page.locator(".cm-content").getByText("one").waitFor();
  }

  it("gets what was drawn in the last second", async () => {
    const { page } = here;
    await openFromOther("Drawn");
    await page.getByRole("button", { name: "New drawing" }).click();
    await page.locator(".note-drawing-canvas canvas.interactive").waitFor();
    await page.keyboard.press("r");
    await page.mouse.move(500, 300);
    await page.mouse.down();
    await page.mouse.move(620, 420, { steps: 4 });
    await page.mouse.up();
    await page.goBack();
    await page.locator(".cm-link-note").waitFor();
    await expect.poll(() => here.read("Drawn").body, { timeout: 10_000 }).toContain('"type":"rectangle"');
    expect(here.read("Drawn").body).toMatch(/^one\n\n```drawing\n\{[^`]*\}\n```$/);
    expect(here.read("Before Drawn").body).toBe("x\n\n[[Drawn]]");
  });

  it("gets the link of a file whose upload was not finished", async () => {
    const { page } = here;
    await openFromOther("Dropped");
    await page.route("**/api/v2/attachments*", async (route) => {
      await pause(1_000);
      await route.continue();
    });
    await page.locator(".cm-content").evaluate((content) => {
      const clipboardData = new DataTransfer();
      clipboardData.items.add(new File(["x"], "plan.txt", { type: "text/plain" }));
      content.dispatchEvent(new ClipboardEvent("paste", { clipboardData, bubbles: true, cancelable: true }));
    });
    await page.locator(".cm-upload").waitFor();
    await page.goBack();
    await page.locator(".cm-link-note").waitFor();
    await expect
      .poll(() => here.read("Dropped").body, { timeout: 10_000 })
      .toMatch(/^one\n+\[plan\.txt\]\(attachment:[0-9a-f]{64}\)\n?$/);
    expect(here.read("Before Dropped").body).toBe("x\n\n[[Dropped]]");
  });
});
