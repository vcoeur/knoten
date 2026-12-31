import { describe, expect, it } from "vitest";
import { inEditor, write } from "./inEditor";
import { diagramOf, longestHold, openNote, pause, pictureFrame, show, shown, watchPage } from "./pictureSetting";
import { openSetting } from "./visitor";

const here = openSetting();

describe("a frame that was taken over", () => {
  /** Puts another script into the frame. It has the policy of the real one. */
  async function openWith(script: string): Promise<{ foreign: string[] }> {
    await here.page.route("**/assets/frame-*.js", (route) =>
      route.fulfill({
        contentType: "text/javascript",
        headers: { "Access-Control-Allow-Origin": "*" },
        body: `const tell = (answer) => parent.postMessage(answer, "*");
          const png = (width, height) => {
            const bytes = new DataView(new ArrayBuffer(40));
            [0x89504e47, 0x0d0a1a0a, 13, 0x49484452, width, height].forEach((word, i) => bytes.setUint32(4 * i, word));
            return new Blob([bytes]);
          };
          const answer = (number, more) => {
            tell({ step: "received", number });
            tell({ step: "drawing", number });
            tell({ step: "drawn", number, width: 10, height: 10, ...more });
          };
          ${script}`,
      }),
    );
    return openNote(here);
  }
  const ready = `tell({ step: "ready", number: 0 });`;
  const onJob = (work: string) => `addEventListener("message", ({ data: { number } }) => { ${work} }); ${ready}`;

  /** Real files, which the browser would show if the page did not refuse them. */
  const refused: Record<string, string> = {
    // Making it can take seconds, so it is there before the frame says that it is ready. An answer must come within 3 seconds.
    "a real PNG with too many points": `
      const canvas = new OffscreenCanvas(5000, 4000);
      canvas.getContext("2d").fillRect(0, 0, 9, 9);
      canvas.convertToBlob().then((picture) => { ${onJob("answer(number, { picture });")} });`,
    "a real SVG": onJob(
      `answer(number, { picture: new Blob(['<svg xmlns="http://www.w3.org/2000/svg" width="9" height="9"/>'], { type: "image/svg+xml" }) });`,
    ),
    "a real GIF": onJob(
      `answer(number, { picture: new Blob([Uint8Array.from(atob("R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7"), (sign) => sign.charCodeAt(0))]) });`,
    ),
  };
  for (const [name, script] of Object.entries(refused)) {
    it(`cannot show ${name}`, async () => {
      await openWith(script);
      expect(await show(here, diagramOf("flowchart LR\n a --> b"))).toEqual([expect.stringMatching(/cannot be drawn/)]);
      await expect.poll(() => here.page.locator("iframe").count()).toBe(0);
    });
  }

  // In this Chrome, a frame of another origin can take the focus only after the user has used it. Playwright lets a script
  // that it runs in the frame count as that. Not every browser asks for it.
  for (const isUsed of [false, true]) {
    it(`cannot take what the user types${isUsed ? ", even if it may take the focus" : ""}`, async () => {
      const steal = `const field = document.body.appendChild(document.createElement("input"));
        setInterval(() => { window.focus(); field.focus(); }, 5);`;
      await openWith(onJob(`answer(number, { picture: png(9, 9) }); ${isUsed ? "" : steal}`));
      const { page } = here;
      await write(page, `first\n\n${diagramOf("flowchart LR\n a --> b")}\n\nend`);
      await shown(here);
      await page.locator(".cm-line").first().click();
      await page.keyboard.press("End");
      await page.keyboard.type(" before", { delay: 20 });
      if (isUsed) {
        expect(pictureFrame(here)).toBeDefined();
        await pictureFrame(here)
          ?.evaluate(steal)
          .catch(() => {}); // The page can remove the frame before it answers.
        // Chrome never answers for a key that the frame still handles when it is removed, so typing any earlier can hang.
        await page.locator("iframe").waitFor({ state: "detached" });
      }
      await page.keyboard.type(" these are secret words", { delay: 40 });
      expect(await inEditor(page, (view) => view.state.sliceDoc().split("\n")[0], null)).toBe(
        "first before these are secret words",
      );
    });
  }

  const cases: Record<string, string> = {
    "a flood of messages": `${ready} for (let i = 0; i < 200000; i++) tell({ step: "ready", number: i });`,
    "a flood after a picture": onJob(
      `answer(number, { picture: png(9, 9) }); setInterval(() => { for (let i = 0; i < 5000; i++) tell(i); });`,
    ),
    "a huge text": onJob(`answer(number, { picture: "x".repeat(200000000) });`),
    "a huge file": onJob(`answer(number, { picture: new Blob([new Uint8Array(100000000)]) });`),
    "a picture that would need gigabytes": onJob(`answer(number, { picture: png(60000, 60000) });`),
    "a size that would cover the page": onJob(`answer(number, { picture: png(9, 9), width: 1e9, height: 1e9 });`),
    "SVG for a picture": onJob(
      `answer(number, { picture: new Blob(['<svg xmlns="http://www.w3.org/2000/svg" width="9" height="9"/>'], { type: "image/svg+xml" }) });`,
    ),
    "HTML for a picture": onJob(`answer(number, { picture: "<img src=x onerror=window.hacked=1>" });`),
    "the answer to another question": onJob(`answer(number + 1, { picture: png(9, 9) });`),
    "a reason that is HTML": onJob(
      `tell({ step: "received", number }); tell({ step: "drawing", number }); tell({ step: "failed", number, reason: "<img src=x onerror=window.hacked=1>".repeat(9999) });`,
    ),
    "a page of another site": onJob(`location.href = "https://evil.example/?" + number;`),
    "a page of this server": onJob(`location.href = "/";`),
    "a page of its own": onJob(`location.href = "data:text/html,<script>parent.postMessage(1, '*')</script>";`),
    "the window around it": onJob(
      `try { top.location.href = "https://evil.example/top"; } catch {} parent.postMessage({ step: "received", number }, "*");`,
    ),
    "an endless loop": onJob(`tell({ step: "received", number }); setTimeout(() => { for (;;); }, 20);`),
    "a loop after the picture": onJob(`answer(number, { picture: png(9, 9) }); setTimeout(() => { for (;;); }, 20);`),
    "a lot of memory": onJob(
      `tell({ step: "received", number }); tell({ step: "drawing", number }); const all = []; setInterval(() => { if (all.length < 40) all.push(new Uint8Array(10000000).fill(1)); });`,
    ),
    workers: onJob(
      `try { new Worker(URL.createObjectURL(new Blob(["for (;;);"]))); } catch {} answer(number, { picture: png(9, 9) });`,
    ),
  };
  for (const [name, script] of Object.entries(cases)) {
    it(`does no harm with ${name}`, async () => {
      const { foreign } = await openWith(script);
      const { page } = here;
      const address = page.url();
      const held = await watchPage(here);
      await write(page, `x\n\n${diagramOf("flowchart LR\n a --> b")}\n\nend\n`);
      const [state] = await shown(here);
      await pause(300);
      expect(await held()).toBeLessThan(longestHold);
      expect(state.length).toBeLessThan(400);
      expect(page.url()).toBe(address);
      expect(foreign).toEqual([]);
      expect(await page.evaluate(() => (window as { hacked?: number }).hacked)).toBeUndefined();
      await page.unroute("**/assets/frame-*.js");
      // Another picture is drawn, if need be with a new frame.
      const [next] = await show(here, diagramOf("flowchart LR\n c --> d"));
      // A frame that only refuses says nothing wrong, so it stays, with its script.
      expect(next).toMatch(name === "a reason that is HTML" ? /cannot be drawn/ : /^picture$/);
    });
  }

  it("is replaced for the next picture", async () => {
    await openWith(cases["a loop after the picture"]);
    await write(here.page, diagramOf("flowchart LR\n a --> b"));
    await here.page.locator(".cm-diagram :is(img, small)").first().waitFor();
    await here.page.unroute("**/assets/frame-*.js");
    await pause(100);
    expect(await show(here, diagramOf("flowchart LR\n c --> d"))).toEqual(["picture"]);
  });
});
