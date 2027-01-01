import type { Browser, BrowserContext, Page } from "playwright-core";
import { afterAll, beforeAll, beforeEach, expect, it } from "vitest";
import { type RunningKnoten, startKnoten } from "./knoten";
import { logIn, newVisitor, openBrowser } from "./visitor";

let knoten: RunningKnoten;
let browser: Browser;
let context: BrowserContext;
let page: Page;
let problems: string[];

const read = (title: string) => JSON.parse(knoten.run(["read", title, "--json"]));
const sorted = ["--kind", "note", "--set-property", "type=idea"]; // So the inbox stays empty.
const create = (title: string, body: string) => knoten.run(["create", title, ...sorted, "--body-file", "-"], body);
const hostile = "<img src=x onerror=alert(1)>";

beforeAll(async () => {
  knoten = await startKnoten({ isEncrypted: true });
  browser = await openBrowser();
});
afterAll(async () => {
  await browser?.close();
  await knoten?.stop();
});
beforeEach(async () => {
  await context?.close();
  ({ context, page, problems } = await newVisitor(browser, knoten.url));
  page.on("dialog", (dialog) => problems.push(`dialog: ${dialog.message()}`));
});

const text = () => page.locator(".cm-content");
const heading = (name: string) => page.getByRole("heading", { name, exact: true }).waitFor();

it("shows what a version changed, and takes one back", async () => {
  create(`Oak ${hostile}`, "one\nsame\n");
  await logIn(page);
  await page.getByRole("link", { name: /Oak/ }).click();
  await text().fill("two\nsame\n");
  // Leaving the note saves it, and the history waits for that.
  await page.getByRole("link", { name: "History" }).click();
  const versions = page.getByRole("navigation", { name: "History" }).getByRole("link");
  await expect.poll(() => versions.count()).toBe(2);
  expect(await versions.first().innerText()).toMatch(/You · Current version/);
  await versions.first().click();
  await page.getByText("Only in the other version:").waitFor({ state: "attached" });
  expect(await page.getByRole("button", { name: "Go back to this version" }).count()).toBe(0);
  await versions.last().click();
  await page.getByRole("link", { name: "Its text" }).click();
  await expect.poll(() => text().innerText()).toContain("one");
  await page.getByRole("link", { name: "Compared with now" }).click();
  await page.getByRole("button", { name: "Go back to this version" }).click();
  await page.getByRole("button", { name: "Confirm" }).click();
  await page.waitForURL(/notes\/[^/]+$/);
  await expect.poll(() => text().innerText()).toContain("one");
  expect(read(`Oak ${hostile}`).body).toBe("one\nsame\n");
  expect(problems).toEqual([]);
});

it("does not take a version back over a change that the page has not seen", async () => {
  create("Beech", "one");
  knoten.run(["append", "Beech", "--body", "two"]);
  await logIn(page, `/notes/${read("Beech").id}/history`);
  const versions = page.getByRole("navigation", { name: "History" }).getByRole("link");
  await versions.last().click();
  await page.getByRole("button", { name: "Go back to this version" }).click();
  knoten.run(["append", "Beech", "--body", "three"]);
  await page.getByRole("button", { name: "Confirm" }).click();
  await page.getByText("The note has changed in the meantime.").waitFor();
  await expect.poll(() => versions.count()).toBe(3);
  expect(read("Beech").body).toContain("three");
  expect(problems.filter((problem) => !problem.includes("409"))).toEqual([]);
});

it("shows the notes around a note, and goes from one to the next with the keyboard", async () => {
  create(`Leaf ${hostile}`, "");
  create("Tree", `See [[Leaf ${hostile}]] and [[Root]].`);
  create("Root", "Below a [[Tree]]. [[Water]]");
  create("Water", "");
  await logIn(page, `/notes/${read(`Leaf ${hostile}`).id}/graph?depth=1`);
  const graph = page.getByRole("group", { name: "Graph" });
  await expect.poll(() => graph.getByRole("link").count()).toBe(2);
  await page.getByLabel("Links in a row").selectOption("3");
  await expect.poll(() => graph.getByRole("link").count()).toBe(4);
  expect(await graph.locator("line").count()).toBe(3);
  await graph.getByRole("link", { name: "Leaf" }).focus();
  await page.keyboard.press("Tab");
  await page.keyboard.press("Enter");
  await page.waitForURL(`**/notes/${read("Tree").id}/graph?depth=3`);
  await page.getByRole("button", { name: "Larger" }).click();
  await page.getByRole("button", { name: "Show everything" }).click();
  await graph.getByRole("link", { name: "Tree" }).click();
  await page.waitForURL(`**/notes/${read("Tree").id}`);
  expect(problems).toEqual([]);
});

it("restores a note, also with another title, and removes one for good", async () => {
  for (const title of ["Fir", `Pine ${hostile}`, "Yew"]) {
    create(title, "one");
    knoten.run(["delete", title]);
  }
  create("Yew", "another one");
  await logIn(page, "/trash");
  const entry = (name: string) => page.getByRole("listitem").filter({ hasText: name });
  await entry("Fir").getByRole("button", { name: "Restore" }).click();
  await page.getByText("“Fir” is restored.").waitFor();
  expect(read("Fir").deleted).toBe(null);
  await entry("Pine").getByRole("button", { name: "Remove for good" }).click();
  await page.getByRole("button", { name: "Confirm" }).click();
  await page.getByText("is removed for good.").waitFor();
  await entry("Yew").getByRole("button", { name: "Restore" }).click();
  await page.getByLabel(/another title/).fill("Old yew");
  await page.keyboard.press("Enter");
  await page.getByText("The trash is empty.").waitFor();
  expect(read("Old yew").body).toBe("one");
  expect(problems.filter((problem) => !problem.includes("409"))).toEqual([]);
});

it("keeps a thought, and offers one that a closed tab left behind", async () => {
  await logIn(page);
  await page.goto("/inbox");
  await page.getByText("The inbox is empty.").waitFor();
  await page.keyboard.type("Look at the oak"); // The text has the focus from the start.
  await page.keyboard.press("Control+s");
  await page.getByText("It is in the inbox.").waitFor();
  await page.getByRole("link", { name: /look-at-the-oak/ }).waitFor();
  expect((await text().innerText()).trim()).toBe("");
  await page.keyboard.type(`Not kept ${hostile}`);
  await page.waitForTimeout(1000); // The text is written to the browser during this pause.
  await page.close();
  page = await context.newPage();
  await page.goto("/");
  await page.getByRole("link", { name: "a text for the inbox" }).click();
  await page.getByRole("button", { name: "Show the text" }).click();
  await expect.poll(() => text().first().innerText()).toContain("Not kept");
  await page.getByRole("button", { name: "Bring it back" }).click();
  await expect.poll(() => text().count()).toBe(1);
  await expect.poll(() => text().innerText()).toContain(`Not kept ${hostile}`);
  await page.getByRole("button", { name: "Keep" }).click();
  await page.getByText("It is in the inbox.").waitFor();
  expect(JSON.parse(knoten.run(["list", "--kind", "inbox", "--json"])).total).toBe(2);
  await page.goto("/");
  await page.getByRole("searchbox", { name: "Search the notes" }).waitFor();
  expect(await page.getByRole("link", { name: "a text for the inbox" }).count()).toBe(0);
  expect(problems).toEqual([]);
});

it("makes a token, shows it once, and revokes it", async () => {
  await logIn(page, "/settings");
  const tokens = page.getByRole("region", { name: "Tokens for agents" });
  await tokens.getByLabel("Name").fill("helper");
  await tokens.getByLabel("Access").selectOption("Read and add");
  await tokens.getByLabel("Last day").fill("2099-01-31");
  await tokens.getByRole("button", { name: "Make a token" }).click();
  const secret = await tokens.locator("code").innerText();
  expect(secret).toMatch(/^knoten_/);
  await tokens.getByText(/Until Jan 31, 2099/).waitFor();
  const asAgent = () => fetch(`${knoten.url}/api/v2/me`, { headers: { Authorization: `Bearer ${secret}` } });
  expect(await (await asAgent()).json()).toMatchObject({ agent: "helper", access: "append" });
  await page.reload();
  await tokens.getByText("helper").waitFor();
  expect(await page.content()).not.toContain(secret);
  await tokens.getByRole("button", { name: "Revoke helper" }).click();
  await tokens.getByRole("button", { name: "Confirm" }).click();
  await tokens.getByText(/Revoked on/).waitFor();
  expect((await asAgent()).status).toBe(401);
  expect(problems).toEqual([]);
});

it("changes language, theme and shortcuts, and checks the database", async () => {
  await logIn(page, "/settings");
  await page.getByLabel("Theme").selectOption("Dark");
  await expect.poll(() => page.locator("html.dark").count()).toBe(1);
  await page.getByRole("button", { name: "Alt+N" }).click();
  await page.keyboard.press("Control+s");
  await page.getByText("These keys are for “Save” already.").waitFor();
  await page.keyboard.press("Alt+j");
  await page.getByRole("button", { name: "Alt+J" }).waitFor();
  await page.getByRole("button", { name: "Check now" }).click();
  await page.getByText("Everything is in order.").waitFor();
  await page.getByLabel("Language").selectOption("Français");
  await heading("Réglages");
  await page.reload();
  await heading("Réglages");
  expect(problems).toEqual([]);
});

it("asks before logging out removes a text, and then removes it", async () => {
  create("Elm", "one");
  await logIn(page);
  await page.getByRole("link", { name: /Elm/ }).click();
  await text().fill("mine");
  knoten.run(["append", "Elm", "--body", "theirs"]); // So the text cannot be saved without a decision.
  await page.getByRole("link", { name: "Settings" }).click();
  await page.getByRole("button", { name: "Log out" }).click();
  const question = page.getByRole("dialog");
  await question.getByText("One text is not saved").waitFor();
  await question.getByRole("button", { name: "Cancel" }).click();
  await page.getByRole("button", { name: "Log out" }).click();
  await question.getByText("One text is not saved").waitFor();
  await question.getByRole("button", { name: "Log out" }).click();
  await page.waitForURL("**/login");
  await logIn(page, "/");
  expect(await page.getByText("not saved").count()).toBe(0);
  expect(read("Elm").body).not.toContain("mine");
  expect(problems.filter((problem) => !problem.includes("409"))).toEqual([]);
});

it("ends another login, and all of them", async () => {
  await logIn(page, "/settings");
  const other = await newVisitor(browser, knoten.url);
  await logIn(other.page, "/settings");
  const logins = page.getByRole("region", { name: "Logins" });
  await page.reload();
  await logins.getByRole("button", { name: "End", exact: true }).first().click();
  await expect.poll(async () => (await other.context.request.get("/api/v2/me")).status()).toBe(401);
  await other.context.close();
  await logins.getByRole("button", { name: "End all logins" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "End all logins" }).click();
  await page.waitForURL("**/login");
  expect((await context.request.get("/api/v2/me")).status()).toBe(401);
  expect(problems).toEqual([]);
});
