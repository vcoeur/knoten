import { describe, expect, it } from "vitest";
import { box } from "./hostilePictures";
import { inEditor } from "./inEditor";
import { countJobs, drawingOf, openNote, shown } from "./pictureSetting";
import { keptTexts, logIn, openSetting } from "./visitor";

const here = openSetting();
const textNow = () => inEditor(here.page, (view) => view.state.sliceDoc(), null);
const pause = (milliseconds: number) => new Promise((done) => setTimeout(done, milliseconds));

describe("the window for a drawing", () => {
  const drawingIn = (text: string) => JSON.parse(/```drawing\n([^`]*)```/.exec(text)?.[1] ?? "null");

  async function openDrawing(title: string): Promise<void> {
    here.create(title, "start");
    await logIn(here.page, `/notes/${here.read(title).id}`);
    await here.page.locator(".cm-content").waitFor();
    await here.page.getByRole("button", { name: "New drawing" }).click();
    await here.page.locator(".note-drawing-canvas canvas.interactive").waitFor();
  }

  const canvas = () => here.page.locator(".note-drawing-canvas canvas.interactive");
  const boxesIn = async () => drawingIn(await textNow())?.elements.length;

  async function drawBox(left: number): Promise<void> {
    const { mouse, keyboard } = here.page;
    await keyboard.press("r");
    await mouse.move(left, 300);
    await mouse.down();
    await mouse.move(left + 90, 400, { steps: 4 });
    await mouse.up();
  }

  const dropFile = (name: string, type: string, content: string) =>
    here.page.locator(".note-drawing-canvas canvas.interactive").evaluate(
      (canvas, [name, type, content]) => {
        const dataTransfer = new DataTransfer();
        const bytes = Uint8Array.from(atob(content), (sign) => sign.charCodeAt(0));
        dataTransfer.items.add(new File([bytes], name, { type }));
        for (const event of ["dragover", "drop"]) {
          canvas.dispatchEvent(
            new DragEvent(event, { dataTransfer, bubbles: true, cancelable: true, clientX: 600, clientY: 400 }),
          );
        }
      },
      [name, type, content],
    );

  it("offers no web pages, and refuses an SVG file at once", async () => {
    const { page } = here;
    await openDrawing("Refusing");
    await page.locator(".App-toolbar__extra-tools-trigger").click();
    const menu = page.locator(".App-toolbar__extra-tools-dropdown");
    await menu.getByText("Frame tool").waitFor();
    expect(
      await menu
        .getByText(/Web Embed|Mermaid|Generate/)
        .filter({ visible: true })
        .count(),
    ).toBe(0);
    await page.keyboard.press("Escape");
    await drawBox(300);
    await dropFile("a.svg", "image/svg+xml", btoa('<svg xmlns="http://www.w3.org/2000/svg" width="50" height="50"/>'));
    await page.getByText("SVG images are not accepted").waitFor();
    await page.mouse.click(100, 600); // Beside the message.
    await page.locator(".excalidraw-modal-container").waitFor({ state: "detached" });
    const png = await page.evaluate(() => {
      const canvas = document.createElement("canvas");
      canvas.width = canvas.height = 40;
      canvas.getContext("2d")?.fillRect(0, 0, 40, 40);
      return canvas.toDataURL().split(",")[1];
    });
    await dropFile("a.png", "image/png", png);
    await pause(1_500);
    await page.getByRole("button", { name: "Done" }).click();
    await page.locator(".note-drawing-dialog").waitFor({ state: "detached" });
    const { elements, files } = drawingIn(await textNow());
    expect(elements.map(({ type }: { type: string }) => type)).toEqual(["rectangle", "image"]);
    expect(Object.values(files)).toHaveLength(1);
    await page.locator(".cm-drawing img").waitFor();
    await page.locator(".cm-drawing").click();
    await page.locator(".note-drawing-canvas canvas.interactive").waitFor();
    expect(here.problems).toEqual([]);
  });

  it("takes back only the drawing with Cancel", async () => {
    const { page } = here;
    await openDrawing("Cancelled");
    await drawBox(300);
    await expect.poll(textNow).toContain('"rectangle"');
    // As the page does when a file has been uploaded meanwhile.
    await inEditor(
      page,
      (view) => view.dispatch({ changes: { from: 0, insert: "[plan](attachment:1)\n\n" }, userEvent: "input" }),
      null,
    );
    await drawBox(500);
    await expect.poll(async () => drawingIn(await textNow()).elements.length).toBe(2);
    await page.getByRole("button", { name: "Cancel" }).click();
    expect(await textNow()).toBe("[plan](attachment:1)\n\nstart\n\n```drawing\n```");
  });

  async function openFirst(): Promise<void> {
    await here.page.locator(".cm-drawing").first().click();
    await canvas().waitFor();
    await pause(500); // Excalidraw reads the drawing.
  }

  /** Pastes a drawing that takes some seconds to draw, as if the user had drawn it. */
  async function pasteSlow(): Promise<void> {
    const points = [...Array.from({ length: 9_999 }, (_, i) => [(i * 37) % 900, (i * 91) % 900]), [0, 0]];
    const slow = {
      id: "s", type: "line", x: 0, y: 0, width: 900, height: 900, points, fillStyle: "cross-hatch",
      backgroundColor: "#f00", strokeWidth: 1,
    }; // biome-ignore format: short
    await canvas().evaluate(
      (canvas, text) => {
        const clipboardData = new DataTransfer();
        clipboardData.setData("text/plain", text);
        document.dispatchEvent(new ClipboardEvent("paste", { clipboardData, bubbles: true, cancelable: true }));
        canvas.dispatchEvent(new Event("pointerdown", { bubbles: true }));
      },
      JSON.stringify({ type: "excalidraw/clipboard", elements: [slow], files: {} }),
    );
    await expect.poll(boxesIn, { timeout: 30_000 }).toBe(2);
  }

  const done = () => here.page.getByRole("button", { name: "Done" }).click();
  const isClosed = (timeout = 15_000) =>
    here.page.locator(".note-drawing-dialog").waitFor({ state: "detached", timeout });

  /** The frame runs this many times slower, as on a slow computer. */
  const slowFrames = (rate: number) =>
    here.page.on("frameattached", async (frame) => {
      for (let i = 0; i < 100; i++) {
        try {
          const session = await here.context.newCDPSession(frame);
          await session.send("Emulation.setCPUThrottlingRate", { rate });
          return;
        } catch {
          await pause(10); // It has no process of its own yet.
        }
      }
      here.problems.push("a frame was not slowed");
    });

  it("waits for a drawing that takes long, says so, and can be told to go on", async () => {
    const { page } = here;
    slowFrames(2);
    await openDrawing("Long");
    await drawBox(300);
    await pasteSlow();
    await done();
    await page.getByText("Checking whether the note can show").waitFor();
    await page.getByRole("button", { name: "Go on drawing" }).click();
    expect(await page.getByText("Checking whether").count()).toBe(0);
    await done();
    await page.getByText("Checking whether the note can show").waitFor();
    await isClosed(25_000);
    await page.locator(".cm-drawing img").waitFor();
    expect(await boxesIn()).toBe(2);
    expect(here.problems).not.toContain("a frame was not slowed");
  });

  it("asks before it opens a drawing that takes long, and the browser has the text by then", async () => {
    const { page } = here;
    slowFrames(4); // More than 3 seconds also on a fast computer, and less than 20 on a slow one.
    await page.addInitScript(() => {
      if (window !== top) return;
      const keptBefore: string[] = [];
      Object.assign(window, { keptBefore });
      const { put } = IDBObjectStore.prototype;
      IDBObjectStore.prototype.put = function (...given) {
        if (!document.querySelector(".note-drawing-dialog")) keptBefore.push(JSON.stringify(given[0]));
        return put.apply(this, given);
      };
    });
    await openDrawing("Asking");
    await drawBox(300);
    await pasteSlow();
    await done();
    await isClosed(25_000);
    await page.locator(".cm-drawing").click();
    await page.getByText("may not react").waitFor();
    const openIt = page.getByRole("button", { name: "Open it" });
    const isInWindow = await openIt.evaluate((button) => button.getBoundingClientRect().bottom <= window.innerHeight);
    expect(isInWindow).toBe(true);
    expect(await canvas().count()).toBe(0);
    await inEditor(
      page,
      (view) => view.dispatch({ changes: { from: 0, insert: "LATEST " }, userEvent: "input" }),
      null,
    );
    await openIt.click();
    await canvas().waitFor({ timeout: 40_000 });
    const keptBefore = await page.evaluate(() => (window as unknown as { keptBefore: string[] }).keptBefore);
    expect(keptBefore.some((text) => text.includes("LATEST"))).toBe(true);
    expect(here.problems).not.toContain("a frame was not slowed");
  });

  it("stays open and says why if the drawing would take too long to draw", async () => {
    const { page } = here;
    slowFrames(20);
    await openDrawing("Slow");
    await drawBox(300);
    await pasteSlow();
    await done();
    await page.getByText("takes longer than 20 seconds").waitFor({ timeout: 40_000 });
    await page.getByRole("button", { name: "Undo" }).click();
    await expect.poll(boxesIn, { timeout: 30_000 }).toBe(1);
    await done();
    await page.locator(".cm-drawing img").waitFor({ timeout: 30_000 });
    expect(here.problems).not.toContain("a frame was not slowed");
  });

  it("leaves the note behind it alone while the user draws", async () => {
    const jobs = await countJobs(here);
    await openNote(here, `x\n\n${drawingOf([box()])}\n\nend\n`);
    await shown(here);
    await openFirst();
    const before = await jobs();
    for (let i = 0; i < 6; i++) {
      await drawBox(250 + i * 100);
      await pause(1_050);
    }
    expect(await boxesIn()).toBeGreaterThanOrEqual(6);
    expect(await jobs()).toBe(before);
    await done();
    await isClosed();
    expect(await shown(here)).toEqual(["picture"]);
    expect(await jobs()).toBe(before + 1);
    expect(await boxesIn()).toBe(7);
  });

  it("closes soon if the frame cannot be loaded, with the drawing in the note", async () => {
    await here.page.route("**/static/frame.html", (route) => route.abort());
    await openDrawing("Without a frame");
    await drawBox(300);
    const start = Date.now();
    await done();
    await isClosed();
    expect(Date.now() - start).toBeLessThan(8_000);
    expect(await boxesIn()).toBe(1);
  });

  it("keeps a text that Excalidraw drops because it has no size", async () => {
    const text = {
      id: "t",
      type: "text",
      text: "Pay",
      originalText: "Pay",
      fontSize: 20,
      link: "https://example.org/",
    };
    const point = { id: "p", type: "line", points: [[0, 0]] };
    await openNote(here, drawingOf([box(), box({ ...text, width: 0, height: 0 }), box(point), box({ id: "gone" })]));
    await shown(here);
    await openFirst();
    await here.page.keyboard.press("Control+a");
    await here.page.keyboard.press("Delete");
    await drawBox(500);
    await done();
    await isClosed();
    const { elements } = drawingIn(await textNow());
    expect(elements.map(({ type }: { type: string }) => type)).toEqual(["rectangle", "text", "line"]);
    expect(elements[1]).toMatchObject({ text: "Pay", link: "https://example.org/", width: 0 });
  });

  // An event that a script makes would come to the listeners in another order, and hide the fault.
  for (const end of ["reload", "close"] as const) {
    for (const isFirst of [true, false]) {
      it(`keeps ${isFirst ? "the only" : "the last"} shape after a real ${end} of the tab`, async () => {
        const { context } = here;
        let { page } = here;
        let asked = 0;
        page.removeAllListeners("dialog");
        page.on("dialog", (dialog) => {
          asked++;
          void dialog.accept();
        });
        await openNote(here, `x\n\n${drawingOf([box()])}\n\nend\n`);
        const address = page.url();
        await shown(here);
        await openFirst();
        if (!isFirst) {
          await drawBox(500);
          await pause(1_300);
        }
        await drawBox(700);
        if (end === "reload") await page.reload();
        else {
          const closed = page.waitForEvent("close");
          await page.close({ runBeforeUnload: true });
          await closed;
          page = await context.newPage();
          Object.assign(here, { page });
          await page.goto(address);
        }
        expect(asked).toBe(1);
        await page.getByRole("button", { name: "Bring it back" }).click();
        await expect.poll(boxesIn).toBe(isFirst ? 2 : 3);
      });
    }
  }

  it("keeps the last shape after each of many reloads of a slow page", async () => {
    const { page, context } = here;
    page.removeAllListeners("dialog");
    page.on("dialog", (dialog) => void dialog.accept());
    await openNote(here, `x\n\n${drawingOf([box()])}\n\nend\n`);
    const session = await context.newCDPSession(page);
    // Without the slowing, only about 1 of 17 reloads loses the shape if the write is not ended at once.
    const slowPage = (rate: number) => session.send("Emulation.setCPUThrottlingRate", { rate });
    for (let i = 1; i <= 8; i++) {
      await shown(here);
      await openFirst();
      await drawBox(700);
      await slowPage(6);
      await page.reload();
      await slowPage(1);
      await page.locator(".cm-content").waitFor();
      expect(await keptTexts(page)).toHaveLength(i);
    }
  });
});
