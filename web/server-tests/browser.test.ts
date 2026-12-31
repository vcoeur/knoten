import type { Browser, BrowserContext, Page } from "playwright-core";
import { afterAll, beforeAll, beforeEach, expect, it } from "vitest";
import { password, type RunningKnoten, startKnoten } from "./knoten";
import { logIn as logInOn, newVisitor, openBrowser } from "./visitor";

let knoten: RunningKnoten;
let browser: Browser;
let context: BrowserContext;
let page: Page;
let problems: string[];

const read = (title: string) => JSON.parse(knoten.run(["read", title, "--json"]));
const create = (title: string, body: string) => knoten.run(["create", title, "--body-file", "-"], body);

beforeAll(async () => {
  knoten = await startKnoten({ isEncrypted: true });
  create("Oak", "# Oak\r\nIt grows near the [[River]].\r\n");
  create("Beech", "See [[Oak]].");
  browser = await openBrowser();
});
afterAll(async () => {
  await browser?.close();
  await knoten?.stop();
});
beforeEach(async () => {
  await context?.close();
  ({ context, page, problems } = await newVisitor(browser, knoten.url));
});

const logIn = (address = "/") => logInOn(page, address);

const text = () => page.locator(".cm-content");
const saved = () =>
  page
    .getByRole("status")
    .filter({ hasText: /^Saved$/ })
    .waitFor();

it("logs in, finds a note, changes it, and shows the change again", async () => {
  await logIn("/login");
  await page.getByRole("searchbox", { name: "Search the notes" }).fill("river");
  await page.keyboard.press("Enter");
  await page.waitForURL("**/notes?q=river");
  await page.getByRole("link", { name: /Oak/ }).click();
  await expect.poll(() => text().innerText()).toContain("It grows near");
  await page.getByRole("link", { name: /Beech/ }).waitFor(); // Its link to this note.
  await text().click();
  await page.keyboard.press("Control+End");
  await page.keyboard.type("It is old.");
  await page.keyboard.press("Control+s");
  await saved();
  expect(read("Oak").body).toBe("# Oak\r\nIt grows near the [[River]].\r\nIt is old.");
  await page.reload();
  await expect.poll(() => text().innerText()).toContain("It is old.");
  expect(problems).toEqual([]);
});

it("saves the details, and what was typed before leaving", async () => {
  create("Elm", "one");
  await logIn();
  await page.getByRole("link", { name: /Elm/ }).click();
  await page.getByLabel("Title", { exact: true }).fill("Old elm");
  await page.getByLabel("Name of the property").fill("height");
  await page.getByRole("button", { name: "Add" }).click();
  await page.getByLabel("Type: height").selectOption("Number");
  await page.getByLabel("height", { exact: true }).fill("1.50");
  await page.getByLabel("Another title").fill("Ulmus");
  await page.getByRole("link", { name: "All notes", exact: true }).click();
  await expect.poll(() => read("Ulmus").title).toBe("Old elm");
  expect(read("Elm")).toMatchObject({ properties: { height: 1.5 }, aliases: expect.arrayContaining(["Elm", "Ulmus"]) });
  expect(problems).toEqual([]);
});

it("attaches a file, hides the note, deletes it and takes it back", async () => {
  create("Lime", "one");
  await logIn();
  await page.getByRole("link", { name: /Lime/ }).click();
  await text().click();
  await page.keyboard.press("Control+End");
  const file = { name: "leaf.txt", mimeType: "text/plain", buffer: Buffer.from("Green") };
  await page.locator("input[type=file]").setInputFiles(file);
  await page.getByRole("link", { name: "leaf.txt" }).waitFor();
  await page.getByLabel("Hidden from agents").check();
  await saved();
  expect(read("Lime").hidden).toBe(true);
  expect(read("Lime").body).toMatch(/^one\[leaf\.txt\]\(attachment:[0-9a-f]{64}\)$/);
  const address = page.url();
  await page.getByRole("button", { name: "Delete" }).click();
  await page.getByRole("button", { name: "Confirm" }).click();
  await page.waitForURL(`${knoten.url}/notes`);
  await page.goto(address);
  await page.getByRole("button", { name: "Take it out of the trash" }).click();
  await page.getByRole("button", { name: "Save", exact: true }).waitFor();
  expect(read("Lime").deleted).toBe(null);
  expect(problems).toEqual([]);
});

it("keeps the text when the title is taken", async () => {
  create("Pine", "one");
  await logIn();
  await page.getByRole("link", { name: /Pine/ }).click();
  await page.getByLabel("Title", { exact: true }).fill("oak");
  await text().fill("two");
  await page.keyboard.press("Control+s");
  await page.getByText("Another note has this title already.").waitFor();
  await page.getByLabel("Title", { exact: true }).fill("Pine");
  await page.getByRole("button", { name: "Try again" }).click();
  await saved();
  expect(read("Pine").body).toBe("two");
});

it("shows a conflict, and loses neither text", async () => {
  create("Ash", "one");
  await logIn();
  await page.getByRole("link", { name: /Ash/ }).click();
  await text().fill("mine");
  knoten.run(["append", "Ash", "--body", "theirs"]);
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await page.getByText(/changed this note/).waitFor();
  expect(read("Ash").body).toContain("theirs");
  await page.getByRole("button", { name: "Put both together by hand" }).click();
  await text().fill("mine and theirs");
  await page.keyboard.press("Control+s");
  await saved();
  expect(read("Ash").body).toBe("mine and theirs");
  expect(problems.filter((problem) => !problem.includes("409"))).toEqual([]);
});

it("offers a text that a closed tab left behind", async () => {
  create("Fir", "one");
  await logIn();
  await page.getByRole("link", { name: /Fir/ }).click();
  await text().fill("not saved");
  await page.waitForTimeout(1000); // The text is written to the browser during this pause.
  await page.close();
  page = await context.newPage();
  await page.goto("/");
  await page.getByRole("status").getByRole("link", { name: "Fir" }).click();
  expect(read("Fir").body).toBe("one");
  await page.getByRole("button", { name: "Bring it back" }).click();
  await expect.poll(() => text().innerText()).toContain("not saved");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await saved();
  expect(read("Fir").body).toBe("not saved");
});

it("goes on after a login that has ended", async () => {
  create("Yew", "one");
  await logIn();
  await page.getByRole("link", { name: /Yew/ }).click();
  await text().fill("two");
  await context.clearCookies();
  await page.keyboard.press("Control+s");
  await page.getByText("You are no longer logged in.").waitFor();
  await page.getByLabel("Password", { exact: true }).fill(password);
  await page.getByRole("button", { name: "Log in" }).click();
  await saved();
  expect(read("Yew").body).toBe("two");
});
