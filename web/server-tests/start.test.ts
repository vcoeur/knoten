import type { Page } from "playwright-core";
import { describe, expect, it } from "vitest";
import { poorContrast } from "./contrast";
import { inEditor } from "./inEditor";
import { logIn, openSetting } from "./visitor";

const here = openSetting();
const list = (name: string) => here.page.getByRole("region", { name, exact: true });
const added = () => list("Added last");
const consulted = () => list("Consulted last");
const titlesIn = (place: ReturnType<typeof list>) =>
  place.locator("a").evaluateAll((links) => links.map((link) => link.querySelector("bdi")?.textContent));
const width = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth);
const addressOf = (title: string) => `/notes/${here.read(title).id}`;
const newNote = () => here.page.getByRole("dialog", { name: "New note" });
const pencil = (name: string) => here.page.getByRole("button", { name: `Edit: ${name}` });
const details = () => here.page.getByRole("complementary");

const makeNote = (note: object) =>
  here.page.evaluate(async (note) => {
    const headers = { "Content-Type": "application/json" };
    const answer = await fetch("/api/v2/notes", { method: "POST", headers, body: JSON.stringify(note) });
    if (!answer.ok) throw new Error(await answer.text());
    return (await answer.json()).id as string;
  }, note);

describe("the start page", () => {
  it("says so when there are no notes, and then lists what was added and what was opened", async () => {
    const { page } = here;
    await logIn(page);
    await added().getByText("No notes yet.").waitFor();
    await consulted().getByText("The notes that you open are listed here.").waitFor();
    for (let number = 1; number <= 12; number++) here.create(`Tree ${number}`, "[[Tree 1]]");
    for (const title of ["Tree 1", "Tree 5"]) {
      const told = page.waitForResponse((response) => response.url().endsWith("/consulted"));
      await page.goto(addressOf(title));
      expect((await told).status()).toBe(200);
    }
    await page.goto("/");
    await expect.poll(() => titlesIn(consulted())).toEqual(["Tree 5", "Tree 1"]);
    expect(await titlesIn(added())).toEqual(Array.from({ length: 10 }, (_, position) => `Tree ${12 - position}`));
    await page.setViewportSize({ width: 320, height: 700 });
    expect(await width(page)).toBeLessThanOrEqual(320);
    const [first, second] = [await added().boundingBox(), await consulted().boundingBox()];
    expect(second?.y).toBeGreaterThan((first?.y ?? 0) + (first?.height ?? 0));
    expect(here.problems).toEqual([]);
  });

  it("searches in the list, and Back comes home", async () => {
    const { page } = here;
    here.create("Walnut", "It has a hard shell.");
    await logIn(page);
    await page.getByRole("searchbox", { name: "Search the notes" }).fill("shell");
    await page.keyboard.press("Enter");
    await page.waitForURL("**/notes?q=shell");
    await page.getByText("1 note", { exact: true }).waitFor();
    await page.keyboard.press("Enter");
    await page.waitForURL(`**${addressOf("Walnut")}`);
    await page.goBack();
    await page.waitForURL("**/notes?q=shell");
    await page.goBack();
    await added().waitFor();
    expect(new URL(page.url()).search).toBe("");
  });

  it("leads an old address of the list to the list, without a trap for Back", async () => {
    const { page } = here;
    await logIn(page, "/inbox");
    await page.goto("/?q=shell&kind=note");
    await page.waitForURL("**/notes?q=shell&kind=note");
    await page.goBack();
    await page.waitForURL("**/inbox");
  });
});

describe("a new note", () => {
  it("starts with the shortcut, also while a text is written, which stays as it was", async () => {
    const { page } = here;
    here.create("Being written", "one");
    await logIn(page, addressOf("Being written"));
    await page.locator(".cm-content").click();
    await page.keyboard.press("Control+End");
    await page.keyboard.type(" two");
    await page.keyboard.press("Alt+c");
    await page.keyboard.type("Rowan");
    await page.keyboard.press("Escape");
    await newNote().waitFor({ state: "detached" });
    await page.keyboard.type(" three");
    expect(await inEditor(page, (view) => view.state.sliceDoc(), null)).toBe("one two three");
    await page.keyboard.press("Alt+c");
    await page.keyboard.type("Rowan");
    await newNote().getByRole("button", { name: "Put in the inbox" }).press("Enter");
    await page.waitForURL("**/notes/*?focus=end");
    await page.locator(".cm-content:focus").waitFor();
    expect(new URL(page.url()).pathname).toBe(addressOf("Rowan"));
    expect(here.read("Being written").body).toBe("one two three");
    expect(here.problems).toEqual([]);
  });

  it("is the note that has this title already", async () => {
    const { page } = here;
    here.create("Hornbeam", "old");
    await logIn(page);
    await page.getByRole("button", { name: "New note" }).click();
    await newNote().getByLabel("Title").fill("hornbeam");
    await newNote().getByRole("button", { name: "Put in the inbox" }).click();
    await page.waitForURL("**/notes/*?focus=end");
    expect(new URL(page.url()).pathname).toBe(addressOf("Hornbeam"));
    expect(here.read("Hornbeam").body).toBe("old");
  });
});

describe("a property with links", () => {
  it("leads to its notes and files, counts as a link, and can be changed", async () => {
    const { page } = here;
    await logIn(page);
    here.create("Alma Reed", "She writes.");
    const file = await page.evaluate(async () => {
      const form = new FormData();
      form.set("file", new File(["Green"], "leaf.txt", { type: "text/plain" }));
      return (await (await fetch("/api/v2/attachments", { method: "POST", body: form })).json()).hash as string;
    });
    const id = await makeNote({
      title: "Book of trees",
      properties: { authors: ["[[Alma Reed]]", "[[Nobody Yet|a friend]]"], pdf: `attachment:${file}`, year: 2023 },
    });
    await page.goto(`/notes/${id}`);
    await details().getByRole("link", { name: "leaf.txt" }).first().waitFor();
    for (const colorScheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme });
      expect(await poorContrast(page), colorScheme).toEqual([]);
    }
    await details().getByRole("list", { name: "authors" }).getByRole("link", { name: "Alma Reed" }).click();
    await page.waitForURL(`**${addressOf("Alma Reed")}`);
    await details()
      .getByRole("link", { name: /Book of trees/ })
      .waitFor(); // Its link to this note.
    await page.goto(`/notes/${id}`);
    await pencil("authors").press("Enter");
    await page.keyboard.press("Tab");
    await page.keyboard.press("Tab");
    await page.keyboard.press("End");
    await page.keyboard.type("!");
    await pencil("authors").click();
    await page.keyboard.press("Control+s");
    await page.getByText("Saved", { exact: true }).waitFor();
    expect(await pencil("authors").getAttribute("aria-pressed")).toBe("false");
    expect(JSON.parse(here.knoten.run(["read", id, "--json"])).properties.authors).toEqual([
      "[[Alma Reed!]]",
      "[[Nobody Yet|a friend]]",
    ]);
    await details().getByRole("link", { name: "a friend" }).click();
    await page.getByRole("dialog").getByRole("button", { name: "Put in the inbox" }).click();
    await page.waitForURL("**/notes/*?focus=end");
    expect(new URL(page.url()).pathname).toBe(addressOf("Nobody Yet"));
    expect(here.problems).toEqual([]);
  });

  it("is only text if it is hostile, and can be followed from the trash", async () => {
    const { page } = here;
    const outside: string[] = [];
    page.on("request", (request) => {
      if (!/^(data|blob):/.test(request.url()) && !request.url().startsWith(here.knoten.url))
        outside.push(request.url());
    });
    await logIn(page);
    here.create("Safe place", "");
    const bad = `<img src=https://evil.example/a onerror=alert(1)> ${"W".repeat(300)}`;
    const links = [`[[Safe place|${bad}]]`, `[[${bad}]]`, `javascript:alert(2) [[//evil.example]] ${bad}`];
    const id = await makeNote({ title: "Hostile links", properties: { links } });
    await page.setViewportSize({ width: 390, height: 800 });
    await page.goto(`/notes/${id}`);
    await expect.poll(() => details().getByRole("list", { name: "links" }).getByRole("link").count()).toBe(3);
    expect(await width(page)).toBeLessThanOrEqual(390);
    here.knoten.run(["delete", id]);
    await page.reload();
    await page.getByText("Take it out of the trash").waitFor();
    await details().getByRole("list", { name: "links" }).getByRole("link").first().click();
    await page.waitForURL(`**${addressOf("Safe place")}`);
    expect({ outside, problems: here.problems }).toEqual({ outside: [], problems: [] });
  });
});
