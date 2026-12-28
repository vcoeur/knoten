import type { Frame } from "playwright-core";
import { expect } from "vitest";
import { write } from "./inEditor";
import { logIn, type TestSetting } from "./visitor";

// What the tests of diagrams and drawings share. These are drawn in a frame without an origin, which only a real browser has.

export const diagramOf = (source: string) => `\`\`\`mermaid\n${source}\n\`\`\``;
export const drawingOf = (elements: object[]) => `\`\`\`drawing\n${JSON.stringify({ elements })}\n\`\`\``;
export const place = ".cm-diagram, .cm-drawing-place";
export const pause = (milliseconds: number) => new Promise((done) => setTimeout(done, milliseconds));

let lastNote = 0;

/** Opens a new note. Gives back what was asked of other sites, which gets no answer. */
export async function openNote(here: TestSetting, body = "start"): Promise<{ title: string; foreign: string[] }> {
  const title = `Pictures ${++lastNote}`;
  here.create(title, body);
  const foreign: string[] = [];
  await here.context.route(
    (url) => url.origin !== here.knoten.url,
    (route) => {
      foreign.push(route.request().url());
      return route.abort();
    },
  );
  await logIn(here.page, `/notes/${here.read(title).id}`);
  await here.page.locator(".cm-content").waitFor();
  return { title, foreign };
}

/** Waits until nothing in the window waits for its picture. Gives back what each place shows. */
export async function shown(here: TestSetting): Promise<string[]> {
  const places = here.page.locator(place);
  await places.first().waitFor();
  const isDone = () =>
    here.page.evaluate(
      (place) => [...document.querySelectorAll(place)].every((one) => one.querySelector("img, small")),
      place,
    );
  await expect.poll(isDone, { timeout: 40_000 }).toBe(true);
  return places.evaluateAll((all) =>
    all.map((one) => (one.querySelector("img") ? "picture" : (one.querySelector("small")?.textContent ?? ""))),
  );
}

export async function show(here: TestSetting, text: string): Promise<string[]> {
  await write(here.page, `x\n\n${text}\n\nend\n`);
  await pause(50);
  return shown(here);
}

export const pictureFrame = (here: TestSetting): Frame | undefined =>
  here.page.frames().find((frame) => frame.url().endsWith("/static/frame.html"));

/** Measures the longest time in which the page did nothing else. */
export async function watchPage(here: TestSetting): Promise<() => Promise<number>> {
  await here.page.evaluate(() => {
    const watch = { longest: 0, last: performance.now() };
    setInterval(() => {
      const now = performance.now();
      watch.longest = Math.max(watch.longest, now - watch.last);
      watch.last = now;
    }, 10);
    Object.assign(window, { watch });
  });
  return () => here.page.evaluate(() => (window as unknown as { watch: { longest: number } }).watch.longest);
}
/** A picture that stops the page does so for many seconds. The rest is for a busy computer. */
export const longestHold = 1_500;

/** Counts the jobs that the page gives to its frames. */
export async function countJobs(here: TestSetting): Promise<() => Promise<number>> {
  await here.page.addInitScript(() => {
    if (window !== top) return;
    const counted = { jobs: 0 };
    Object.assign(window, { counted });
    window.addEventListener("message", (event) => {
      if ((event.data as { step?: string }).step === "received") counted.jobs++;
    });
  });
  return () => here.page.evaluate(() => (window as unknown as { counted: { jobs: number } }).counted.jobs);
}
