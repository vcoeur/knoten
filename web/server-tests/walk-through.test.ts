import type { Page } from "playwright-core";
import { describe, expect, it } from "vitest";
import { poorContrast } from "./contrast";
import { connectDevice } from "./device";
import { inEditor } from "./inEditor";
import { diagramOf, drawingOf, shown } from "./pictureSetting";
import { logIn, newVisitor, openSetting } from "./visitor";

// What a person has met on a walk through every screen.

const here = openSetting();
const textNow = () => inEditor(here.page, (view) => view.state.sliceDoc(), null);
const search = () => here.page.getByRole("searchbox", { name: "Search the notes" });
const pause = (milliseconds: number) => new Promise((done) => setTimeout(done, milliseconds));

async function open(title: string, body = ""): Promise<void> {
  here.create(title, body);
  await logIn(here.page, `/notes/${here.read(title).id}`);
  await here.page.locator(".cm-content").waitFor();
}

/** The list for an earlier input stays until the answer is there, and its rows cannot be opened with Enter. */
const found = (title: string) => here.page.getByRole("button", { name: `Create ${title}` }).waitFor();
const saved = () => here.page.getByText("Saved", { exact: true }).waitFor();

/** The window for a new note asks for its kind and type, unless it goes to the inbox. */
async function toInbox(): Promise<void> {
  await here.page.getByRole("dialog").getByRole("button", { name: "Put in the inbox" }).click();
  await here.page.locator(".cm-content:focus").waitFor();
}

/** Makes a note as a person does, so that the cursor is in its text. */
async function make(title: string): Promise<void> {
  await here.page.goto("/notes");
  await search().fill(title);
  await here.page.getByRole("button", { name: `Create ${title}` }).click();
  await toInbox();
}

const put = (at: number) =>
  inEditor(
    here.page,
    (view, anchor) => {
      view.focus();
      view.dispatch({ selection: { anchor } });
    },
    at,
  );

async function drawBox(): Promise<void> {
  const { page } = here;
  await page.locator(".note-drawing-canvas canvas.interactive").waitFor();
  await pause(300); // Excalidraw reads the drawing.
  await page.keyboard.press("r");
  await page.mouse.move(500, 350);
  await page.mouse.down();
  await page.mouse.move(630, 440, { steps: 5 });
  await page.mouse.up();
  await page.getByRole("button", { name: "Done", exact: true }).click();
  await page.locator(".note-drawing-dialog").waitFor({ state: "detached" });
}

const newDrawing = () => here.page.getByRole("button", { name: "New drawing", exact: true }).click();
const inShort = (text: string) => text.replaceAll(/```drawing\n\{[^`]*\}\n```/g, "DRAWING");

describe("a drawing", () => {
  it("is shown after Done on a blank line, and the next word is below it", async () => {
    const { page } = here;
    await logIn(page);
    await make("Sketch below");
    await page.keyboard.type("Some text");
    await page.keyboard.press("Enter");
    await page.keyboard.press("Enter");
    await newDrawing();
    await drawBox();
    await page.locator(".cm-drawing img").waitFor();
    await page.keyboard.type("next");
    await page.keyboard.press("Control+s");
    await page.getByText("Saved", { exact: true }).waitFor();
    expect(inShort(here.read("Sketch below").body)).toBe("Some text\n\nDRAWING\nnext");
    await page.reload();
    await page.locator(".cm-drawing img").waitFor();
    expect(here.problems).toEqual([]);
  });

  it("is shown wherever it is put, and goes with one step of undo", async () => {
    const { page } = here;
    await open("Places", "start");
    for (const [before, at, after] of [
      ["", 0, "DRAWING\nnext"],
      ["one\n\ntwo", 0, "one\n\nDRAWING\nnext\ntwo"],
      ["one\n\ntwo", 4, "one\nDRAWING\nnext\ntwo"],
      ["one\n\ntwo", 8, "one\n\ntwo\n\nDRAWING\nnext"],
    ] as const) {
      await page.locator(".cm-content").fill("");
      await inEditor(page, (view, insert) => view.dispatch({ changes: { from: 0, insert } }), before);
      await put(at);
      await newDrawing();
      await drawBox();
      expect(await shown(here)).toEqual(["picture"]);
      await page.keyboard.type("next");
      expect(inShort(await textNow())).toBe(after);
      expect(await shown(here)).toEqual(["picture"]);
      await page.keyboard.press("Control+z");
      await page.keyboard.press("Control+z");
      expect(await textNow()).toBe(before);
    }
  });

  it("is shown when an old one was changed, and stays as it was when it was only looked at", async () => {
    const { page } = here;
    const box = {
      id: "a", type: "rectangle", x: 0, y: 0, width: 90, height: 50, strokeColor: "#000", opacity: 100,
    }; // biome-ignore format: short
    const old = drawingOf([box]);
    await open("Old", old);
    await page.locator(".cm-drawing").click();
    await page.locator(".note-drawing-canvas canvas.interactive").waitFor();
    await pause(500);
    await page.getByRole("button", { name: "Done", exact: true }).click();
    await page.locator(".note-drawing-dialog").waitFor({ state: "detached" });
    await page.locator(".cm-drawing img").waitFor();
    expect(await textNow()).toBe(old);
    await page.locator(".cm-drawing").click();
    await drawBox();
    await page.locator(".cm-drawing img").waitFor();
    await page.keyboard.type("next");
    expect(inShort(await textNow())).toBe("DRAWING\nnext");
    await page.keyboard.press("Control+z");
    await page.keyboard.press("Control+z");
    expect(await textNow()).toBe(old);
  });
});

it("goes out of bold, italic and code with the same keys", async () => {
  const { page } = here;
  await logIn(page);
  for (const [key, name, signs] of [
    ["b", "bold", "**"],
    ["i", "slanted", "*"],
    ["e", "code", "`"],
  ]) {
    await make(`Keys ${name}`);
    await page.keyboard.press(`Control+${key}`);
    await page.keyboard.type(name);
    await page.keyboard.press(`Control+${key}`);
    await page.keyboard.type(" plain");
    expect(await textNow()).toBe(`${signs}${name}${signs} plain`);
    await page.keyboard.press(`Control+${key}`);
    await page.keyboard.press(`Control+${key}`);
    expect(await textNow()).toBe(`${signs}${name}${signs} plain`);
    await page.keyboard.press("Control+s");
    await saved();
  }
});

describe("Enter in the search", () => {
  const isInText = () => here.page.locator(".cm-content:focus").waitFor();

  it("opens the first note that was found, in the list and in the window, with the focus in its text", async () => {
    const { page } = here;
    here.create("Tools", `Look for the old spade.\n\n${"Long.\n\n".repeat(200)}`);
    await logIn(page, "/notes");
    const address = `**/notes/${here.read("Tools").id}`;
    await search().fill("spade");
    await found("spade");
    await page.keyboard.press("Enter");
    await page.waitForURL(address);
    await isInText();
    expect(await page.evaluate(() => window.scrollY)).toBe(0);
    await page.goto("/inbox");
    await page.locator("h1").waitFor(); // The pages listen to the keys from now on.
    await page.keyboard.press("Control+Shift+F");
    await page.keyboard.type("spade");
    await found("spade");
    await page.keyboard.press("Enter");
    await page.waitForURL(address);
    await isInText();
    expect(await page.evaluate(() => window.scrollY)).toBe(0);
    await page.keyboard.press("Control+Shift+F"); // Over the note that it finds.
    await page.keyboard.type("spade");
    await page.getByRole("dialog").getByRole("link", { name: /Tools/ }).press("Enter");
    await page.getByRole("dialog").waitFor({ state: "detached" });
    await isInText();
    expect(here.read("Tools").body).toMatch(/^Look/);
  });

  it("makes a note only if nothing was found, or if the user goes there", async () => {
    const { page } = here;
    here.create("Hedge", "Cut the thorns.");
    await logIn(page, "/notes");
    await search().fill("thorns");
    await found("thorns");
    await page.keyboard.press("ArrowUp");
    await page.keyboard.press("Enter");
    await toInbox();
    expect(here.read("thorns").body).toBe("");
    await page.goto("/notes");
    await search().fill("Nothing like it");
    await page.getByRole("button", { name: "Create Nothing like it" }).waitFor();
    await page.keyboard.press("Enter");
    await toInbox();
    expect(here.read("Nothing like it").body).toBe("");
  });

  it("shows a note that starts with a diagram as a picture", async () => {
    const { page } = here;
    here.create("Plan of roots", `${diagramOf("flowchart LR\n a --> b")}\n`);
    await logIn(page, "/notes");
    await search().fill("Plan of roots");
    await page.getByText("1 note", { exact: true }).waitFor();
    await page.keyboard.press("Enter");
    await page.getByLabel("Title", { exact: true }).and(page.locator(":focus")).waitFor();
    expect(await shown(here)).toEqual(["picture"]);
  });
});

it("gives the focus to the text after each answer to a conflict", async () => {
  const { page } = here;
  for (const answer of ["Save my version", "Put both together by hand", "Take the other version"]) {
    await open(answer, "one\n".repeat(150));
    await page.locator(".cm-content").fill(`mine\n${"one\n".repeat(150)}`);
    here.knoten.run(["append", answer, "--body", "theirs"]);
    await page.keyboard.press("Control+s");
    const button = page.getByRole("button", { name: answer });
    await button.press("Enter");
    if (answer.startsWith("Take")) await page.getByRole("button", { name: "Confirm" }).press("Enter");
    await button.waitFor({ state: "detached" });
    await page.locator(".cm-content:focus").waitFor();
    expect(await page.evaluate(() => window.scrollY)).toBe(0);
    await page.keyboard.press("Control+s");
    await saved();
    await here.context.clearCookies();
    await page.goto("about:blank");
  }
});

/** Another person, whose browser speaks French and is dark. */
async function frenchVisitor(address: string): Promise<{ page: Page; close(): Promise<void> }> {
  const context = await here.browser.newContext({
    baseURL: here.knoten.url,
    locale: "fr-FR",
    colorScheme: "dark",
    storageState: await here.context.storageState(),
  });
  const page = await context.newPage();
  await page.goto(address);
  return { page, close: () => context.close() };
}

it("says what is wrong with a title or a type in the language of the page", async () => {
  await open("Named", "x");
  const { id } = here.read("Named");
  const words = {
    en: ["The title is empty. Give the note a title.", "A title cannot contain |.", "This is required, and missing."],
    fr: [
      "Le titre est vide. Donnez un titre",
      "Un titre ne peut pas contenir |.",
      "C’est obligatoire, et cela manque.",
    ],
  };
  const french = await frenchVisitor(`/notes/${id}`);
  for (const [page, title, kind, [empty, sign, missing]] of [
    [here.page, "Title", "Kind", words.en],
    [french.page, "Titre", "Genre", words.fr],
  ] as const) {
    const said = page.getByRole("alert");
    const field = page.getByLabel(title, { exact: true });
    for (const [value, sentence] of [
      ["", empty],
      ["a|b", sign],
    ]) {
      await field.fill(value);
      await page.keyboard.press("Control+s");
      await said.getByText(sentence).waitFor();
    }
    await field.fill("Named");
    await page.getByLabel(kind, { exact: true }).selectOption("note");
    await page.keyboard.press("Control+s");
    await said.getByText(missing).waitFor();
    expect(await said.allInnerTexts()).not.toContainEqual(
      expect.stringMatching(/not a valid|server says|serveur indique/),
    );
  }
  await french.close();
});

it("writes each line in its own direction, also in a table and in the history", async () => {
  const { page } = here;
  const arabic = "الأشجار تحتاج إلى الماء.";
  await open("Directions", `Plain text.\n\n${arabic}\n\n- ${arabic}\n\n| a | ${arabic} |\n|---|---|\n| b | c |\n\nend`);
  const directions = () =>
    page
      .locator(".cm-line, .cm-table th")
      .evaluateAll((all) =>
        all
          .filter((one) => one.textContent !== "")
          .map((one) => `${getComputedStyle(one).direction} ${/[a-z]/.exec(one.textContent ?? "")?.[0] ?? "arabic"}`),
      );
  await page.locator(".cm-table th").first().waitFor();
  expect(await directions()).toEqual(["ltr l", "rtl arabic", "rtl arabic", "ltr a", "rtl arabic", "ltr e"]);
  // The full stop is at the left end, and the cursor behind it too.
  const line = page.locator(".cm-line").filter({ hasText: arabic }).first();
  await line.click();
  await page.keyboard.press("End");
  const place = await line.evaluate((one) => {
    const range = document.createRange();
    range.selectNodeContents(one);
    const caret = getSelection()?.getRangeAt(0).getBoundingClientRect();
    return (caret?.left ?? 0) - range.getBoundingClientRect().left;
  });
  expect(Math.abs(place)).toBeLessThan(3);
  await page.keyboard.type("!");
  expect(await textNow()).toContain(`${arabic}!`);
});

it("shows the page of the app for an unknown address", async () => {
  const { page } = here;
  await logIn(page);
  const answer = await page.goto("/nowhere/at/all");
  expect(answer?.status()).toBe(404);
  await page.getByText("This does not exist, or no longer.").waitFor();
  await page.getByRole("link", { name: "All notes", exact: true }).click();
  await search().waitFor();
});

it("says in the language of the browser that a login link was used", async () => {
  const link = here.knoten.loginLink;
  await here.page.goto(link);
  await search().waitFor();
  const other = await newVisitor(here.browser, here.knoten.url);
  await other.page.goto(link);
  await other.page.getByRole("heading", { name: "This link does not work" }).waitFor();
  await other.context.close();
  const french = await frenchVisitor(link);
  await french.page.getByRole("heading", { name: "Ce lien ne fonctionne pas" }).waitFor();
  expect(await poorContrast(french.page)).toEqual([]);
  await french.page.context().clearCookies();
  await french.page.getByRole("link", { name: "Utiliser le mot de passe" }).click();
  await french.page.getByLabel("Mot de passe", { exact: true }).waitFor();
  await french.close();
});

it("has enough contrast in both themes, and lists the keys for formatting", async () => {
  const everything =
    "# One\n\n**b** *i* ~~gone~~ `code` [site](https://example.org) [[Contrast]] [[Nowhere]] #garden\n\n> A quote\n\n- [x] done\n\n| ~~a~~ | #b |\n|---|---|\n| [[Nowhere]] | `c` |\n\n<b>html</b>\n";
  await open("Contrast", everything);
  here.create("Contrasts", "Another garden");
  await here.page.goto("/");
  const { id } = here.read("Contrast");
  const device = await connectDevice(here.page, here.knoten.url, "laptop");
  const conflict = await device.sendConflict(id, { title: "Contrast", body: "# Two\n", hidden: true });
  const french = await frenchVisitor("/");
  for (const page of [here.page, french.page]) {
    for (const address of [
      `/notes/${id}`,
      "/",
      "/notes",
      "/notes?q=garden",
      "/notes?q=contrast&kind=note",
      "/notes?type=idea&property=a%3Db",
      "/settings",
      "/schema",
      "/schema?type=book",
      "/schema?property=authors",
      "/schema?new=type",
      "/schema/history",
      "/problems",
      "/inbox",
      "/trash",
      "/conflicts",
      `/conflicts/${conflict.id}`,
      `/notes/${id}/history`,
      `/notes/${id}/graph`,
      "/nowhere",
    ]) {
      await page.goto(address);
      await page.waitForLoadState("networkidle");
      expect(await poorContrast(page), address).toEqual([]);
    }
    await page.goto(`/notes/${id}`);
    await page.locator(".button-icon").last().press("Enter");
    await page.locator(".button-danger").first().hover();
    expect(await poorContrast(page)).toEqual([]);
  }
  await here.page.goto("/settings");
  const list = here.page.getByRole("region", { name: "Formatting a text" });
  expect(await list.innerText()).toMatch(
    /Bold[\s\S]*Ctrl\+B[\s\S]*Ctrl\+I[\s\S]*Ctrl\+E[\s\S]*Ctrl\+K[\s\S]*Ctrl\+Enter[\s\S]*```mermaid/,
  );
  await french.page.goto("/settings");
  await french.page.getByRole("region", { name: "Mettre un texte en forme" }).getByText("Gras").waitFor();
  await french.close();
});
