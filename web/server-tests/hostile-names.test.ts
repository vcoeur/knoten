import type { Locator } from "playwright-core";
import { expect, it } from "vitest";
import { pairDevice } from "./knoten";
import { logIn, openSetting } from "./visitor";

const here = openSetting();
const pair = (name: string) =>
  pairDevice(here.knoten.url, JSON.parse(here.knoten.run(["device", "add", "--json"])).code, name);
const devices = () => here.page.getByRole("region", { name: "Devices", exact: true }).getByRole("listitem");

function askAs(token: string) {
  return async (method: string, path: string, body?: object) => {
    const answer = await fetch(`${here.knoten.url}${path}`, {
      method,
      headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
      ...(body && { body: JSON.stringify(body) }),
    });
    if (!answer.ok) throw new Error(await answer.text());
    return answer.json();
  };
}
const newToken = (name: string) =>
  JSON.parse(here.knoten.run(["token", "create", name, "--access", "write", "--json"])).token as string;

/** Tells whether the words of the page run from left to right where they stand. */
const runsForwards = (place: Locator, words: string) =>
  place.evaluate((element, words) => {
    const walker = document.createTreeWalker(element, NodeFilter.SHOW_TEXT);
    while (walker.nextNode()) {
      const node = walker.currentNode as Text;
      const start = node.data.indexOf(words);
      if (start < 0) continue;
      const [first, last] = [start, start + words.length - 1].map((position) => {
        const range = document.createRange();
        range.setStart(node, position);
        range.setEnd(node, position + 1);
        return range.getBoundingClientRect().x;
      });
      return first < last;
    }
    throw new Error(`"${words}" is not there`);
  }, words);

/** How a text looks beside what stands around it. */
const lookOf = (text: Locator) =>
  text.evaluate((element) => {
    const [own, around] = [element, element.parentElement as Element].map((place) => getComputedStyle(place));
    return {
      isMarked: own.backgroundColor !== around.backgroundColor && own.fontWeight !== around.fontWeight,
      overflow: own.overflow,
      height: element.getBoundingClientRect().height,
    };
  });

it("does not let a name turn the words around it", async () => {
  const { page, knoten } = here;
  const turned = "\u202e txt.eno";
  const ask = askAs(newToken(`agent ${turned}`));
  const note = await ask("POST", "/api/v1/notes", { title: `Pine ${turned}`, body: "one" });
  await logIn(page, `/notes/${note.id}/history`);
  const version = page.getByRole("navigation", { name: "History" }).getByRole("link").first();
  expect(await runsForwards(version, "Current version")).toBe(true);
  knoten.run(["delete", note.id]);
  await page.goto("/trash");
  const entry = page.getByRole("listitem").filter({ hasText: "Pine" });
  await entry.getByRole("button", { name: "Remove for good" }).click();
  expect(await runsForwards(entry, "and its whole history")).toBe(true);
  await page.keyboard.press("Escape");
  await entry.getByRole("button", { name: "Restore" }).click();
  await page.getByText(/is restored/).waitFor();
  expect(await runsForwards(page.getByRole("status").first(), "is restored")).toBe(true);
});

it("runs nothing from a name on any screen, and no page is wider than the window", async () => {
  const { page, problems, knoten } = here;
  const foreign: string[] = [];
  page.on("request", (request) => {
    if (!request.url().startsWith(knoten.url) && !/^(data|blob):/.test(request.url())) foreign.push(request.url());
  });
  const bad = "<img src=x onerror=alert(1)><script>alert(2)</script>\"'><svg onload=alert(3)>";
  const ask = askAs(newToken(bad.slice(0, 95)));
  const long = `${bad} ${"W".repeat(800)}`;
  const body = `${bad}\n[x](javascript:alert(4)) ![y](https://evil.example/a.png)\n[[Linked ${bad}]]\n`;
  await ask("POST", "/api/v1/notes", { title: `Linked ${bad}` });
  const properties = { [bad]: bad, list: [bad], url: "javascript:alert(5)" };
  const note = await ask("POST", "/api/v1/notes", { title: long, body, aliases: [`alias ${bad}`], properties });
  await ask("PATCH", `/api/v1/notes/${note.id}`, { from: note.revision, body: `${body}more ${bad}`, aliases: [] });
  await ask("POST", "/api/v1/inbox", { text: `${bad} ${"M".repeat(500)}` });
  const trashed = await ask("POST", "/api/v1/notes", { title: `Trashed ${long}`.slice(0, 900) });
  await ask("DELETE", `/api/v1/notes/${trashed.id}`);
  await pair(bad.slice(0, 60));
  await pair("W".repeat(60));

  const wide: string[] = [];
  const look = async (name: string, shown: Locator) => {
    await shown.first().waitFor();
    await page.waitForTimeout(200); // A script of an image would run a moment later.
    const width = await page.evaluate(() => document.documentElement.scrollWidth);
    if (width > 390) wide.push(`${name}: ${width}`);
  };
  await page.setViewportSize({ width: 390, height: 800 });
  await logIn(page, "/settings");
  await look("settings", page.getByRole("region", { name: "Tokens for agents" }).getByRole("listitem"));
  await look("settings, devices", devices().filter({ hasText: "<img" }));
  await page.goto(`/notes/${note.id}/history`);
  const versions = page.getByRole("navigation", { name: "History" }).getByRole("link");
  await versions.first().click();
  await look("history, what it changed", page.getByText("more <img"));
  await versions.last().click();
  await look("history, first version", page.getByText("javascript:alert(5)"));
  await page.getByRole("link", { name: "Compared with now" }).click();
  await look("history, compared with now", page.getByText("more <img"));
  await page.getByRole("link", { name: "Its text" }).click();
  await look("history, text", page.locator(".cm-content"));
  await page.goto(`/notes/${note.id}/graph`);
  await look("graph", page.getByRole("group", { name: "Graph" }).getByRole("link").nth(1));
  await page.goto("/");
  await look("start", page.getByRole("region", { name: "Added last" }).getByRole("link", { name: /img/ }));
  await page.goto("/notes");
  await look("all notes", page.getByRole("link", { name: /img/ }));
  await page.goto("/inbox");
  await look("inbox", page.getByRole("link", { name: /img/ }));
  await page.goto("/trash");
  const entry = page.getByRole("listitem").filter({ hasText: "Trashed" });
  await look("trash", entry);
  await entry.getByRole("button", { name: "Remove for good" }).click();
  await look("trash, question", page.getByRole("button", { name: "Confirm" }));
  await page.getByRole("button", { name: "Confirm" }).click();
  await look("trash, removed", page.getByText("is removed for good."));
  expect({ wide, problems, foreign }).toEqual({ wide: [], problems: [], foreign: [] });
});

it("shows a name in a style of its own, inside its box, and never as nothing", async () => {
  const { page, knoten } = here;
  const ask = askAs(newToken("titles"));
  const titles = {
    fake: "Tree” is restored. Nothing was lost. “Oak",
    invisible: "\u200b\u200b",
    piled: `Z${"\u0335\u0350\u0363\u0316\u0317".repeat(90)}`,
    arabic: "ملاحظات عن الكتاب 2024",
  };
  const ids: Record<string, string> = {};
  for (const [name, title] of Object.entries(titles)) {
    ids[name] = (await ask("POST", "/api/v1/notes", { title })).id;
    await ask("DELETE", `/api/v1/notes/${ids[name]}`);
  }
  await logIn(page, "/trash");
  for (const [name, title] of Object.entries(titles)) {
    const row = page.getByRole("listitem").filter({ has: page.locator(`a[href="/notes/${ids[name]}"]`) });
    const shown = name === "invisible" ? "(nothing visible)" : title;
    expect((await row.getByRole("link").boundingBox())?.width).toBeGreaterThan(0);
    await row.getByRole("button", { name: "Remove for good" }).click();
    await page.keyboard.press("Escape");
    await row.getByRole("button", { name: "Restore" }).click();
    const message = page.getByRole("status").first();
    await message.getByText(/is restored\. Open$/).waitFor();
    await expect.poll(() => message.locator("bdi").textContent()).toBe(shown);
    const styles = await lookOf(message.locator("bdi"));
    expect(styles).toMatchObject({ isMarked: true, overflow: "hidden" });
    expect(styles.height).toBeLessThan(60);
    knoten.run(["delete", ids[name]]);
  }
});

it("shows the name of a device in a box of its own, so that it cannot pass for the state of its entry", async () => {
  const { page, knoten } = here;
  const fake = "old-phone Removed on 3 Dec 2026, 10:02";
  const pretending = await pair(fake);
  const removed = await pair("tablet");
  knoten.run(["device", "remove", removed.id]);
  await logIn(page, "/settings");
  const entry = devices().filter({ hasText: pretending.id });
  expect(await entry.locator("bdi").textContent()).toBe(fake);
  expect(await lookOf(entry.locator("bdi"))).toMatchObject({ isMarked: true, overflow: "hidden" });
  await entry.getByRole("button", { name: `Remove ${fake}` }).waitFor();
  // The real state of an entry stands outside of any such box.
  const state = devices()
    .filter({ hasText: removed.id })
    .getByText(/^Removed on /);
  expect(await lookOf(state)).toMatchObject({ isMarked: false });
});

it("does not let a name leave its element, nor turn the title of the window", async () => {
  const { page } = here;
  const ask = askAs(newToken("turning"));
  const note = await ask("POST", "/api/v1/notes", { title: "Larch \u202e\u2069 txt.eno" });
  await logIn(page, `/notes/${note.id}/history`);
  const name = page.locator("main a").filter({ hasText: "Larch" }).locator("bdi").first();
  expect(await name.textContent()).toBe("Larch  txt.eno");
  await expect.poll(() => page.title()).toBe("History: Larch txt.eno – knoten");
  await page.goto("/settings");
  const tokens = page.getByRole("region", { name: "Tokens for agents" });
  for (const [name, signs] of Object.entries({
    override: "\u202e",
    ended: "\u2069\u202e",
    paragraph: "\u2029\u202e",
  })) {
    await tokens.getByLabel("Name").fill(`${name}${signs}x`);
    await page.keyboard.press("Enter");
    const created = tokens.getByRole("alert").filter({ hasText: name });
    await created.waitFor();
    expect(await created.locator("bdi").textContent()).toBe(`${name}x`);
    expect(await runsForwards(created, "This is the token")).toBe(true);
    await created.getByRole("button", { name: "Close" }).click();
  }
});
