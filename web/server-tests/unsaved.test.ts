import type { Browser, BrowserContext, Page } from "playwright-core";
import { afterAll, beforeAll, beforeEach, expect, it } from "vitest";
import { type RunningKnoten, startKnoten } from "./knoten";
import { logIn as logInOn, newVisitor, openBrowser } from "./visitor";

// No typed text is lost silently, and the page never shows a state that the server does not have.

let knoten: RunningKnoten;
let browser: Browser;
let context: BrowserContext;
let page: Page;
let problems: string[];

const read = (title: string) => JSON.parse(knoten.run(["read", title, "--json"]));
const create = (title: string, body: string) => knoten.run(["create", title, "--body-file", "-"], body);

beforeAll(async () => {
  knoten = await startKnoten({ isEncrypted: false });
  browser = await openBrowser();
});
afterAll(async () => {
  await browser?.close();
  await knoten?.stop();
});
beforeEach(async () => {
  await context?.close();
  ({ context, page, problems } = await newVisitor(browser, knoten.url));
  page.setDefaultTimeout(15_000);
});

const logIn = (address = "/") => logInOn(page, address);
const text = () => page.locator(".cm-content");
const status = () => page.getByRole("status").filter({ hasText: /\S/ }).allInnerTexts();
const saved = () =>
  page
    .getByRole("status")
    .filter({ hasText: /^Saved$/ })
    .waitFor();
const open = async (title: string) => {
  await page
    .getByRole("link", { name: new RegExp(title) })
    .first()
    .click();
  await text().waitFor();
};

/** Calls the API with the login of the page. */
const call = (method: string, path: string, body: unknown) =>
  page.evaluate(
    async ([method, path, body]) => {
      const headers = { "Content-Type": "application/json" };
      const answer = await fetch(path as string, { method: method as string, headers, body: JSON.stringify(body) });
      if (!answer.ok) throw new Error(await answer.text());
      return answer.json();
    },
    [method, path, body] as const,
  );

it("keeps a text that was brought back when its note is taken out of the trash", async () => {
  create("Fir", "one");
  await logIn();
  await open("Fir");
  await text().fill("rescued text");
  await page.waitForTimeout(1000); // The text is written to the browser during this pause.
  await page.close();
  knoten.run(["delete", "Fir"]);
  page = await context.newPage();
  await page.goto("/");
  await page.getByRole("status").getByRole("link", { name: "Fir" }).click();
  await page.getByRole("button", { name: "Bring it back" }).click();
  await expect.poll(() => text().innerText()).toContain("rescued text");
  await page.getByRole("button", { name: "Take it out of the trash" }).click();
  await page.getByRole("button", { name: "Save", exact: true }).waitFor();
  expect(await text().innerText()).toContain("rescued text");
  expect(read("Fir")).toMatchObject({ deleted: null, body: "one" });
  await page.getByRole("button", { name: "Save my version" }).click();
  await saved();
  expect(read("Fir").body).toBe("rescued text");
});

it("keeps a property value that is not finished, and says why the note is not saved", async () => {
  create("Elm", "one");
  await logIn();
  await open("Elm");
  await page.getByLabel("Name of the property").fill("data");
  await page.getByRole("button", { name: "Add" }).click();
  await page.getByLabel("Type: data").selectOption("JSON");
  await page.keyboard.press("Control+s");
  await saved();
  const unfinished = '{"a long": "text that took minutes to type"';
  const field = page.getByLabel("data", { exact: true });
  await field.fill(unfinished);
  await page.keyboard.press("Control+s");
  await page.getByText("The value of the property “data” is not finished or not correct.").waitFor();
  expect(await status()).toEqual(["Not saved yet"]);
  await page.getByRole("link", { name: "All notes", exact: true }).click();
  await page.getByText("“Elm” is not saved.").waitFor();
  await open("Elm");
  expect(await field.inputValue()).toBe(unfinished);
  await page.close({ runBeforeUnload: false });
  page = await context.newPage();
  await page.goto("/");
  await page.getByRole("status").getByRole("link", { name: "Elm" }).click();
  await page.getByRole("button", { name: "Bring it back" }).click();
  const later = page.getByLabel("data", { exact: true });
  await expect.poll(() => later.inputValue()).toBe(unfinished);
  await later.press("Control+End");
  await page.keyboard.type("}");
  await page.keyboard.press("Control+s");
  await saved();
  expect(read("Elm").properties).toEqual({ data: { "a long": "text that took minutes to type" } });
});

it("changes no value when the user goes through the types with the arrow keys", async () => {
  await logIn();
  await call("POST", "/api/v2/notes", { title: "Ash", properties: { story: "a long text" } });
  await page.goto("/");
  await open("Ash");
  const type = page.getByLabel("Type: story");
  await type.focus();
  for (let count = 0; count < 5; count++) await page.keyboard.press("ArrowDown");
  expect(await type.inputValue()).toBe("json");
  await page.keyboard.press("ArrowUp");
  await page.keyboard.press("ArrowUp");
  await page.keyboard.press("ArrowUp");
  await page.getByText("The value does not fit this type.").waitFor();
  for (let count = 0; count < 3; count++) await page.keyboard.press("ArrowUp");
  expect(await type.inputValue()).toBe("text");
  expect(await page.getByLabel("story", { exact: true }).inputValue()).toBe("a long text");
  expect(await status()).toEqual(["Saved"]);
  expect(read("Ash").properties).toEqual({ story: "a long text" });
});

it("saves although the store of the browser never answers, and counts what it cannot keep", async () => {
  create("Yew", "one");
  await page.addInitScript(() => {
    IDBFactory.prototype.open = () => ({}) as IDBOpenDBRequest;
  });
  await logIn();
  await open("Yew");
  await text().fill("two");
  await page.keyboard.press("Control+s");
  await expect.poll(() => read("Yew").body, { timeout: 5000 }).toBe("two");
  await page.getByRole("link", { name: "Settings" }).click();
  await page.getByRole("button", { name: "Log out" }).click();
  await page.getByText("This browser cannot tell whether some texts are not saved.").waitFor();
});

it("counts a text that the browser refused to keep before logging out", async () => {
  create("Lime", "one");
  create("Taken", "one");
  await page.addInitScript(() => {
    IDBObjectStore.prototype.put = () => {
      throw new DOMException("full", "QuotaExceededError");
    };
  });
  await logIn();
  await open("Lime");
  await page.getByLabel("Title", { exact: true }).fill("Taken");
  await page.keyboard.press("Control+s");
  await page.getByText("Another note has this title already.").waitFor();
  await page.getByText("This browser cannot keep your text.").waitFor();
  await page.getByRole("link", { name: "Settings" }).click();
  await page.getByRole("button", { name: "Log out" }).click();
  await page.getByRole("dialog").getByText("One text is not saved").waitFor();
});

it("calls a note saved only if the server has what the page shows", async () => {
  await logIn();
  const { id } = await call("POST", "/api/v2/notes", { title: "Secret", hidden: true });
  await page.goto(`/notes/${id}`);
  const box = page.getByLabel("Hidden from agents");
  await box.waitFor();
  let isCut = true;
  await page.route("**/api/v2/notes/*", async (route) => {
    const method = route.request().method();
    if (!isCut || !["GET", "PATCH"].includes(method)) return route.continue();
    if (method === "PATCH") await route.fetch(); // The server does it, but its answer is lost.
    return route.abort();
  });
  await box.uncheck();
  await page.getByRole("button", { name: "Try again" }).waitFor();
  expect(read("Secret").hidden).toBe(false);
  isCut = false;
  await box.check();
  await saved();
  expect(await box.isChecked()).toBe(true);
  expect(read("Secret").hidden).toBe(true);
});

it("takes a note for deleted if only the answer was lost", async () => {
  create("Plum", "one");
  const { id } = read("Plum");
  await logIn();
  await open("Plum");
  await page.route("**/api/v2/notes/*", async (route) => {
    if (route.request().method() !== "DELETE") return route.continue();
    await route.fetch();
    return route.abort();
  });
  await page.getByRole("button", { name: "Delete" }).click();
  await page.getByRole("button", { name: "Confirm" }).click();
  await page.waitForURL(`${knoten.url}/notes`);
  expect(read(id).deleted).not.toBe(null);
});

it("shows what someone else wrote when it refuses to delete a note", async () => {
  create("Cedar", "one");
  await logIn();
  await open("Cedar");
  knoten.run(["append", "Cedar", "--body", "theirs"]);
  await page.getByRole("button", { name: "Delete" }).click();
  await page.getByRole("button", { name: "Confirm" }).click();
  await page.getByText("The note has changed in the meantime.").waitFor();
  await expect.poll(() => text().innerText()).toContain("theirs");
  expect(read("Cedar").deleted).toBe(null);
});

it("puts the link to a file into the note for which it was uploaded", async () => {
  create("Pear", "one");
  create("Quince", "two [[Pear]]");
  await logIn();
  await open("Pear");
  let goOn = () => {};
  const isWaiting = new Promise<void>((resolve) => {
    goOn = resolve;
  });
  await page.route("**/api/v2/attachments", async (route) => {
    await isWaiting;
    await route.continue();
  });
  const file = { name: "leaf.txt", mimeType: "text/plain", buffer: Buffer.from("Green") };
  await page.locator("input[type=file]").setInputFiles(file);
  await page.getByRole("link", { name: /Quince/ }).click();
  await expect.poll(() => text().innerText()).toContain("two");
  goOn();
  await expect.poll(() => read("Pear").body).toMatch(/^one\n\[leaf\.txt\]\(attachment:[0-9a-f]{64}\)$/);
  expect(read("Quince").body).toBe("two [[Pear]]");
  expect(await text().innerText()).not.toContain("leaf.txt");
});

it("goes on in the new note after a link to a missing one was followed", async () => {
  create("Birch", "[[Bark]]");
  await logIn();
  await open("Birch");
  await text().click();
  await page.keyboard.press("Control+Home");
  await page.keyboard.press("ArrowRight");
  await page.keyboard.press("ArrowRight");
  await page.keyboard.press("ArrowRight");
  await page.keyboard.press("Control+Enter");
  await page.getByRole("dialog").getByRole("button", { name: "Put in the inbox" }).click();
  await page.getByRole("dialog").waitFor({ state: "detached" });
  await expect.poll(() => page.getByLabel("Title", { exact: true }).inputValue()).toBe("Bark");
});

it("runs nothing from a hostile note, and shows no line in the differences that is not true", async () => {
  const outside: string[] = [];
  page.on("request", (request) => {
    if (!request.url().startsWith(knoten.url) && !/^(data|blob):/.test(request.url())) outside.push(request.url());
  });
  page.on("dialog", (dialog) => {
    outside.push("dialog");
    void dialog.dismiss();
  });
  await logIn();
  const bad = `<img src=x onerror="window.ran=1"><script>window.ran=1</script>`;
  const tag = "x<img/src=x/onerror=window.ran=1>";
  const { link } = await page.evaluate(async (bad) => {
    const form = new FormData();
    form.set("file", new File(["<script>opener.ran=1</script>"], `${bad.replaceAll("/", "_")}.html`));
    return (await fetch("/api/v2/attachments", { method: "POST", body: form })).json();
  }, bad);
  const { id } = await call("POST", "/api/v2/notes", {
    title: `${bad} title`,
    aliases: [`${bad} alias`],
    body: `${bad}\n\n#${tag} #plain\n\n[x](javascript:window.ran=1)\n\n${link}\n`,
    properties: {
      [bad]: bad,
      tags: [tag, "plain"],
      address: "javascript:window.ran=1",
      json: { [bad]: [bad] },
      "x\nHidden: No": 1,
      "y\u2028Hidden: No": 1,
    },
  });
  await page.goto("/notes");
  await page.getByRole("searchbox", { name: "Search the notes" }).fill("img");
  await page.getByRole("link", { name: /title/ }).first().click();
  await page.getByLabel("Another title").waitFor();
  await page.getByRole("complementary").getByText("window.ran=1", { exact: false }).first().waitFor();
  await text().click();
  await page.keyboard.type("mine");
  knoten.run(["append", id, "--body", `theirs ${bad}`]);
  await page.getByRole("button", { name: /Remove x/ }).click();
  await page.keyboard.press("Control+s");
  await page.getByText(/changed this note/).waitFor();
  const notice = page.locator("section.notice");
  await notice.getByText("x\\u000aHidden: No: 1").waitFor();
  const lines = (await notice.innerText()).split("\n").map((line) => line.trim());
  expect(lines.filter((line) => line.startsWith("Hidden: No:"))).toEqual([]);
  await page.getByRole("link", { name: "All notes", exact: true }).click();
  await page.getByRole("link", { name: /title/ }).first().waitFor();
  const links = await page.evaluate(() => [...document.links].map((one) => one.protocol));
  expect(links.filter((protocol) => !/^https?:$/.test(protocol))).toEqual([]);
  expect(await page.evaluate(() => (window as unknown as { ran?: number }).ran)).toBe(undefined);
  expect(outside).toEqual([]);
  expect(problems.filter((problem) => !problem.includes("409"))).toEqual([]);
});
