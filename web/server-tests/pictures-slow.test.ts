import { describe, expect, it } from "vitest";
import { slowDiagrams, slowDrawings } from "./hostilePictures";
import { write } from "./inEditor";
import {
  countJobs,
  diagramOf,
  drawingOf,
  longestHold,
  openNote,
  pause,
  show,
  shown,
  watchPage,
} from "./pictureSetting";
import { openSetting } from "./visitor";

const here = openSetting();

describe("a picture that takes too long", () => {
  const slow = [
    ...Object.entries(slowDiagrams).map(([name, source]) => [name, diagramOf(source)] as const),
    ...Object.entries(slowDrawings).map(([name, elements]) => [name, drawingOf(elements)] as const),
  ];
  for (const [name, text] of slow) {
    it(`does not stop the page: ${name}`, async () => {
      await openNote(here);
      await show(here, diagramOf("flowchart LR\n warm --> up"));
      const held = await watchPage(here);
      const start = Date.now();
      const [state] = await show(here, text);
      expect(state).toMatch(/^picture$|longer than 3 seconds|cannot be drawn/);
      expect(Date.now() - start).toBeLessThan(6_000);
      expect(await held()).toBeLessThan(longestHold);
      expect(await show(here, diagramOf("flowchart LR\n next --> one"))).toEqual(["picture"]);
    });
  }

  it("shows its text and the reason, and is not tried again by itself", async () => {
    const jobs = await countJobs(here);
    const { page } = here;
    const { title } = await openNote(here);
    expect(await show(here, diagramOf(slowDiagrams["empty blocks"]))).toEqual([
      expect.stringContaining("longer than 3 seconds"),
    ]);
    expect(await page.locator(".cm-diagram pre").textContent()).toBe(slowDiagrams["empty blocks"]);
    expect(await jobs()).toBe(1);
    await page.locator(".cm-line").first().click();
    await page.keyboard.type("typing");
    await write(page, `x\n${"\n".repeat(200)}${diagramOf(slowDiagrams["empty blocks"])}\n`);
    for (const y of [0, 9_000, 0, 9_000]) {
      await page.evaluate((y) => window.scrollTo(0, y), y);
      await pause(200);
    }
    await shown(here);
    expect(await jobs()).toBe(1);
    await page.getByRole("button", { name: "Try again" }).click();
    await expect.poll(jobs).toBe(2);
    expect(here.read(title).body).toBe("start");
  });

  it("has 20 seconds with Try again, and can be stopped", async () => {
    await openNote(here);
    await show(here, diagramOf(slowDiagrams["empty blocks"]));
    const start = Date.now();
    await here.page.getByRole("button", { name: "Try again" }).click();
    await here.page.getByText("up to 20 seconds").waitFor();
    await pause(4_000);
    await here.page.getByText("up to 20 seconds").waitFor();
    await here.page.getByRole("button", { name: "Stop" }).click();
    expect(await shown(here)).toEqual(["Drawing this was stopped."]);
    expect(Date.now() - start).toBeLessThan(10_000);
    expect(await show(here, diagramOf("flowchart LR\n next --> one"))).toEqual(["picture"]);
  });

  it("uses up what its note may use, until the user asks again", async () => {
    const jobs = await countJobs(here);
    await openNote(here);
    const bad = Array.from({ length: 10 }, (_, i) => diagramOf(`block-beta\n space:${3_000_000 + i}\n a`));
    const start = Date.now();
    await write(here.page, `${diagramOf("flowchart LR\n a --> b")}\n\n${bad.slice(0, 5).join("\n\n")}\n\nend`);
    await pause(50);
    const states = await shown(here);
    expect(Date.now() - start).toBeLessThan(20_000);
    expect(states[0]).toBe("picture");
    expect(states.filter((state) => state.includes("longer than 3 seconds"))).toHaveLength(3);
    expect(states.filter((state) => state.includes("other pictures"))).toHaveLength(states.length - 4);
    expect(await jobs()).toBe(4);
  });
});
