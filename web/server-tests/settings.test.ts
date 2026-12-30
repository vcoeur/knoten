import type { Page } from "playwright-core";
import { expect, it } from "vitest";
import { keptTexts, logIn, newVisitor, openSetting, refusal, refuse } from "./visitor";

const here = openSetting();
const tokens = () => here.page.getByRole("region", { name: "Tokens for agents" });
const logins = () => here.page.getByRole("region", { name: "Logins" });
const dialog = () => here.page.getByRole("dialog");
const statusOf = async ({ context }: { context: typeof here.context }) =>
  (await context.request.get("/api/v1/me")).status();

/** Opens a note, and types a text into it that cannot be saved without a decision. */
async function typeUnsavable(page: Page, title: string): Promise<void> {
  here.create(title, "one");
  await logIn(page, `/notes/${here.read(title).id}`);
  await page.locator(".cm-content").fill("mine");
  here.knoten.run(["append", title, "--body", "theirs"]);
}

it("keeps a new token on the page when Enter is pressed again", async () => {
  await logIn(here.page, "/settings");
  await tokens().getByLabel("Name").fill("one");
  await here.page.keyboard.press("Enter");
  const secret = await tokens().locator("code").innerText();
  await expect.poll(() => tokens().getByLabel("Name").inputValue()).toBe("");
  await here.page.keyboard.press("Enter");
  // Also when the server refuses the next one.
  await tokens().getByLabel("Name").fill("one");
  await here.page.keyboard.press("Enter");
  await tokens().getByText("This name is or was used by another token.").waitFor();
  expect(await tokens().locator("code").innerText()).toBe(secret);
});

it("leaves no trace of a token outside the page", async () => {
  const { page } = here;
  const said: string[] = [];
  page.on("console", (message) => said.push(message.text()));
  await logIn(page, "/settings");
  await tokens().getByLabel("Name").fill("traced");
  await page.keyboard.press("Enter");
  const secret = await tokens().locator("code").innerText();
  const traces = await page.evaluate(() =>
    JSON.stringify([{ ...localStorage }, { ...sessionStorage }, history.state, location.href, document.title]),
  );
  expect(traces + said.join()).not.toContain(secret);
  await tokens().getByRole("button", { name: "Close" }).click();
  expect(await page.content()).not.toContain(secret);
  await page.goto("/");
  await page.goBack();
  await tokens().getByText("traced").waitFor();
  expect(await page.content()).not.toContain(secret);
});

it("says so when the server refuses to change logins and tokens", async () => {
  const { page, knoten, browser } = here;
  knoten.run(["token", "create", "refused", "--access", "read"]);
  const other = await newVisitor(browser, knoten.url);
  await logIn(other.page, "/settings");
  await logIn(page, "/settings");
  await refuse(page, "DELETE", "**/api/v1/sessions/*");
  await refuse(page, "POST", "**/api/v1/tokens/revoke");
  await refuse(page, "POST", "**/api/v1/tokens");
  await logins().getByRole("button", { name: "End", exact: true }).first().click();
  await logins().getByRole("alert").getByText(refusal).waitFor();
  expect(await statusOf(other)).toBe(200);
  await tokens().getByRole("button", { name: "Revoke refused" }).click();
  await tokens().getByRole("button", { name: "Confirm" }).click();
  await tokens().getByRole("alert").getByText(refusal).waitFor();
  await page.reload();
  await tokens().getByLabel("Name").fill("never made");
  await page.keyboard.press("Enter");
  await tokens().getByRole("alert").getByText(refusal).waitFor();
  expect(await tokens().getByLabel("Name").inputValue()).toBe("never made");
  expect(await tokens().locator("code").count()).toBe(0);
  await other.context.close();
});

it("keeps the focus near after each action", async () => {
  const { page, knoten, browser } = here;
  knoten.run(["token", "create", "focus", "--access", "read"]);
  const other = await newVisitor(browser, knoten.url);
  await logIn(other.page, "/settings");
  await logIn(page, "/settings");
  const focused = () => page.evaluate(() => document.activeElement?.ariaLabel ?? document.activeElement?.textContent);
  await logins().getByText("This one").waitFor();
  const count = await logins().getByRole("listitem").count();
  await logins().getByRole("button", { name: "End", exact: true }).first().press("Enter");
  await expect.poll(() => logins().getByRole("listitem").count()).toBe(count - 1);
  expect(await focused()).toBe("Logins");
  await tokens().getByRole("button", { name: "Revoke focus" }).press("Enter");
  await page.keyboard.press("Escape");
  await expect.poll(focused).toBe("Revoke focus");
  await page.keyboard.press("Enter");
  await page.keyboard.press("Enter");
  await tokens()
    .getByRole("listitem")
    .filter({ hasText: "focus" })
    .getByText(/Revoked on/)
    .waitFor();
  expect(await focused()).toBe("Tokens for agents");
  await page.getByRole("button", { name: "Log out" }).press("Enter");
  await dialog().getByRole("button", { name: "Cancel" }).press("Enter");
  await expect.poll(focused).toBe("Log out");
  await other.context.close();
});

it("gives the focus back when a button was disabled or goes away", async () => {
  const { page } = here;
  const focused = () => page.evaluate(() => document.activeElement?.textContent || document.activeElement?.tagName);
  await logIn(page, "/settings");
  await tokens().getByLabel("Name").fill("by its button");
  await tokens().getByRole("button", { name: "Make a token" }).press("Enter");
  await tokens().locator("code").waitFor();
  await expect.poll(focused).toBe("Make a token");
  await tokens().getByRole("button", { name: "Close" }).press("Enter");
  await expect.poll(focused).toBe("INPUT");
  await refuse(page, "DELETE", "**/api/v1/sessions/*");
  await page.getByRole("button", { name: "Log out" }).press("Enter");
  const logOut = dialog().getByRole("button", { name: "Log out" });
  await expect.poll(() => logOut.isEnabled()).toBe(true);
  await logOut.press("Enter");
  await dialog().getByText(refusal).waitFor();
  await expect.poll(() => logOut.evaluate((button) => button === document.activeElement)).toBe(true);
});

it("does not take the focus from a field when an answer comes late", async () => {
  const { page, knoten } = here;
  knoten.run(["token", "create", "slow", "--access", "read"]);
  await logIn(page, "/settings");
  await page.route("**/api/v1/tokens/revoke", async (route) => {
    await new Promise((done) => setTimeout(done, 800));
    await route.continue();
  });
  await tokens().getByRole("button", { name: "Revoke slow" }).click();
  await tokens().getByRole("button", { name: "Confirm" }).click();
  await tokens().getByLabel("Name").click();
  await page.keyboard.type("my");
  await tokens()
    .getByRole("listitem")
    .filter({ hasText: "slow" })
    .getByText(/Revoked on/)
    .waitFor();
  await page.keyboard.type("agent");
  expect(await tokens().getByLabel("Name").inputValue()).toBe("myagent");
});

it("ends all logins, also those of others", async () => {
  const { page, knoten, browser, context } = here;
  const other = await newVisitor(browser, knoten.url);
  await logIn(other.page, "/settings");
  await logIn(page, "/settings");
  await logins().getByRole("button", { name: "End all logins" }).click();
  await dialog().getByRole("button", { name: "End all logins" }).click();
  await page.waitForURL("**/login");
  expect(await statusOf({ context })).toBe(401);
  expect(await statusOf(other)).toBe(401);
  await other.context.close();
});

it("keeps everything when the logout fails, and goes on when only its answer is lost", async () => {
  const { page } = here;
  await typeUnsavable(page, "Ash");
  await page.getByRole("link", { name: "Settings" }).click();
  let answer: "refused" | "never arrives" | "lost" = "refused";
  await page.route("**/api/v1/sessions/*", async (route) => {
    if (answer === "refused") return route.fulfill({ status: 500, json: { error: "system", message: "" } });
    if (answer === "lost") await route.fetch();
    await route.abort();
  });
  await page.getByRole("button", { name: "Log out" }).click();
  await dialog().getByText("One text is not saved").waitFor();
  const logOut = dialog().getByRole("button", { name: "Log out" });
  await logOut.click();
  await dialog().getByText(refusal).waitFor();
  answer = "never arrives";
  await logOut.click();
  await dialog().getByText("The server does not answer.").waitFor();
  expect(await keptTexts(page)).toHaveLength(1);
  expect(new URL(page.url()).pathname).toBe("/settings");
  answer = "lost";
  await logOut.click();
  await page.waitForURL("**/login");
  expect(await keptTexts(page)).toHaveLength(0);
});

it("does not take a logout for done when the server names no current login", async () => {
  const { page } = here;
  await logIn(page, "/settings");
  await page.route("**/api/v1/sessions?*", (route) => route.fulfill({ json: { data: [], total: 0 } }));
  await page.getByRole("button", { name: "Log out" }).click();
  await dialog().getByRole("button", { name: "Log out" }).click();
  await dialog().getByRole("alert").waitFor();
  expect(new URL(page.url()).pathname).toBe("/settings");
  expect(await statusOf(here)).toBe(200);
});

it("asks again when there are more unsaved texts at the click", async () => {
  const { page, context } = here;
  await logIn(page, "/settings");
  await page.getByRole("button", { name: "Log out" }).click();
  await expect.poll(() => dialog().getByRole("button", { name: "Log out" }).isEnabled()).toBe(true);
  expect(await dialog().getByRole("alert").count()).toBe(0);
  const other = await context.newPage();
  await other.goto("/inbox");
  await other.locator(".cm-content").click();
  await other.keyboard.type("typed in the meantime");
  await expect.poll(() => keptTexts(page)).toHaveLength(1);
  await dialog().getByRole("button", { name: "Log out" }).click();
  await dialog().getByText("One text is not saved").waitFor();
  expect(await statusOf(here)).toBe(200);
  expect(await keptTexts(page)).toHaveLength(1);
});

it("lets the user cancel the logout while the server does not answer", async () => {
  const { page } = here;
  here.create("Fig", "one");
  await logIn(page, `/notes/${here.read("Fig").id}`);
  let release = () => {};
  const isReleased = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route("**/api/v1/notes/*", async (route) => {
    if (route.request().method() === "PATCH") await isReleased;
    await route.continue();
  });
  await page.locator(".cm-content").fill("mine");
  await page.getByRole("link", { name: "Settings" }).click();
  for (const cancel of [
    () => dialog().getByRole("button", { name: "Cancel" }).click(),
    () => page.keyboard.press("Escape"),
  ]) {
    await page.getByRole("button", { name: "Log out" }).click();
    await dialog().getByText("Saving what is not saved yet").waitFor();
    await cancel();
    await dialog().waitFor({ state: "detached" });
  }
  release();
  await expect.poll(() => here.read("Fig").body).toBe("mine");
  expect(await statusOf(here)).toBe(200);
});

it("does not log out after a cancel during the second count", async () => {
  const { page } = here;
  here.create("Rowan", "one");
  await logIn(page, `/notes/${here.read("Rowan").id}`);
  let isSlow = false;
  await page.route("**/api/v1/notes/*", async (route) => {
    if (route.request().method() !== "PATCH") return route.continue();
    if (isSlow) await new Promise((done) => setTimeout(done, 1500));
    await route.abort();
  });
  await page.locator(".cm-content").fill("mine");
  await page.getByRole("link", { name: "Settings" }).click();
  await page.getByRole("button", { name: "Log out" }).click();
  await dialog().getByText("One text is not saved").waitFor();
  isSlow = true;
  await dialog().getByRole("button", { name: "Log out" }).click();
  await dialog().getByText("Saving what is not saved yet").waitFor();
  await dialog().getByRole("button", { name: "Cancel" }).click();
  await page.waitForTimeout(2500);
  expect(await statusOf(here)).toBe(200);
  expect(await keptTexts(page)).toHaveLength(1);
});

it("tells the damage that a check finds", async () => {
  const { page } = here;
  await logIn(page, "/settings");
  const problem = { note_id: null, detail: "a piece of a file is missing", repairable: false };
  await page.route("**/api/v1/check", (route) => route.fulfill({ json: { ok: false, data: [problem], total: 1 } }));
  await page.getByRole("button", { name: "Check now" }).click();
  await page.getByText("1 problem was found:").waitFor();
  await page.getByText("a piece of a file is missing").waitFor();
  expect(await page.getByText("Everything is in order.").count()).toBe(0);
});
