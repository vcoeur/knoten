import type { Page } from "playwright-core";
import { expect, it } from "vitest";
import { pairDevice, password, startKnoten, statusOfDevice } from "./knoten";
import { keptTexts, logIn, newVisitor, openSetting, refusal, refuse } from "./visitor";

const here = openSetting();
const tokens = () => here.page.getByRole("region", { name: "Tokens for agents" });
const logins = () => here.page.getByRole("region", { name: "Logins" });
const devices = () => here.page.getByRole("region", { name: "Devices", exact: true });
const pairingCode = () =>
  devices()
    .getByRole("alert")
    .locator("code", { hasText: /^knoten_pair_/ });
/** What the page holds right after the browser has told it that it is left or shown again, before anything else can run. */
const pageRightAfter = (event: "pagehide" | "pageshow") =>
  here.page.evaluate((event) => {
    window.dispatchEvent(new PageTransitionEvent(event, { persisted: true }));
    return document.documentElement.outerHTML;
  }, event);
/** Pairs a device with a code from the command line, which works as well as one from the pages. */
const pairWithNewCode = (name: string) =>
  pairDevice(here.knoten.url, JSON.parse(here.knoten.run(["device", "add", "--json"])).code, name);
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

it("says so when there is no device", async () => {
  // On a server of its own: the other tests of this file leave their devices in the list.
  const empty = await startKnoten({ isEncrypted: false });
  try {
    const visitor = await newVisitor(here.browser, empty.url);
    await logIn(visitor.page, "/settings");
    const section = visitor.page.getByRole("region", { name: "Devices", exact: true });
    await section.getByText("No devices").waitFor();
    expect(await section.getByRole("listitem").count()).toBe(0);
    await visitor.context.close();
  } finally {
    await empty.stop();
  }
});

it("pairs a device with the code that it shows once, and removes it", async () => {
  const { page, knoten } = here;
  await logIn(page, "/settings");
  await devices().getByText("run knoten connect on the device, which asks for the code").waitFor();
  await devices().getByRole("button", { name: "Add a device" }).click();
  const code = await pairingCode().innerText();
  expect(code).toMatch(/^knoten_pair_/);
  const said = await devices().getByRole("alert").innerText();
  expect(said).toMatch(/It works once and for 10 minutes, until .*, and a new code ends it\./);
  expect(said).toContain("Do not send it to anyone");
  expect(said).toContain("On the device, run knoten connect and paste the code there.");
  const laptop = await pairDevice(knoten.url, code, "laptop");
  expect(await statusOfDevice(knoten.url, laptop.token)).toBe(200);
  await devices().getByRole("button", { name: "Close" }).click();
  const entry = devices().getByRole("listitem").filter({ hasText: laptop.id });
  await entry.getByText("laptop").waitFor();
  await entry.getByText(/Paired on/).waitFor();
  expect(await devices().getByText("No devices").count()).toBe(0);
  expect(await page.content()).not.toContain(code);
  await entry.getByRole("button", { name: "Remove laptop" }).click();
  await entry.getByText("Its access stops at once. The notes that are on it stay there.").waitFor();
  await entry.getByRole("button", { name: "Confirm" }).click();
  await entry.getByText(/Removed on/).waitFor();
  expect(await entry.getByRole("button").count()).toBe(0);
  expect(await statusOfDevice(knoten.url, laptop.token)).toBe(401);
  expect(here.problems).toEqual([]);
});

it("ends a pairing code when it makes another one", async () => {
  const { page, knoten } = here;
  await logIn(page, "/settings");
  const add = devices().getByRole("button", { name: "Add a device" });
  await add.click();
  const first = await pairingCode().innerText();
  await add.click();
  const second = pairingCode().filter({ hasNotText: first });
  await second.waitFor();
  expect(await page.content()).not.toContain(first);
  await expect(pairDevice(knoten.url, first, "tablet")).rejects.toThrow("401");
  expect((await pairDevice(knoten.url, await second.innerText(), "tablet")).id).not.toBe("");
});

it("shows no pairing code while it asks for another one, nor when none comes", async () => {
  const { page } = here;
  await logIn(page, "/settings");
  const add = devices().getByRole("button", { name: "Add a device" });
  await add.click();
  const first = await pairingCode().innerText();
  let tellAsked = () => {};
  let answer = () => {};
  const isAsked = new Promise<void>((resolve) => {
    tellAsked = resolve;
  });
  const mayAnswer = new Promise<void>((resolve) => {
    answer = resolve;
  });
  await page.route("**/api/v1/devices/code", async (route) => {
    tellAsked();
    await mayAnswer;
    await route.fulfill({ status: 500, json: { error: "system", message: "refused by the test" } });
  });
  await add.click();
  // The request is on its way: a real server ends the first code now, whatever becomes of the answer.
  await isAsked;
  expect(await add.isDisabled()).toBe(true);
  expect(await pairingCode().count()).toBe(0);
  expect(await page.content()).not.toContain(first);
  answer();
  await devices().getByRole("alert").getByText(refusal).waitFor();
  expect(await pairingCode().count()).toBe(0);
  expect(await page.content()).not.toContain(first);
});

it("takes a pairing code off the page when its 10 minutes are over", async () => {
  const { page } = here;
  await logIn(page, "/settings");
  await page.clock.install();
  await devices().getByRole("button", { name: "Add a device" }).click();
  await pairingCode().waitFor();
  await page.clock.fastForward("09:00");
  expect(await pairingCode().count()).toBe(1);
  await page.clock.fastForward("01:01");
  await pairingCode().waitFor({ state: "detached" });
});

it("leaves no trace of a pairing code outside the page, and drops it when the page is left", async () => {
  const { page } = here;
  const said: string[] = [];
  page.on("console", (message) => said.push(message.text()));
  await logIn(page, "/settings");
  const add = devices().getByRole("button", { name: "Add a device" });
  await add.click();
  const first = await pairingCode().innerText();
  const traces = await page.evaluate(() =>
    JSON.stringify([{ ...localStorage }, { ...sessionStorage }, history.state, location.href, document.title]),
  );
  expect(traces + said.join()).not.toContain(first);
  await page.getByRole("link", { name: "Trash" }).click();
  await page.getByRole("heading", { name: "Trash" }).waitFor();
  await page.goBack();
  await add.waitFor();
  expect(await page.content()).not.toContain(first);
  await add.click();
  const second = await pairingCode().innerText();
  // A browser tells a page so when it leaves it, also when it keeps the page to show it again. It can put the page aside right then.
  expect(await pageRightAfter("pagehide")).not.toContain(second);
  await add.click();
  const third = await pairingCode().innerText();
  expect(await pageRightAfter("pageshow")).not.toContain(third);
});

it("says so when the server refuses to add or remove a device", async () => {
  const { page, knoten } = here;
  await pairWithNewCode("refused");
  await logIn(page, "/settings");
  await refuse(page, "DELETE", "**/api/v1/devices/*");
  await refuse(page, "POST", "**/api/v1/devices/code");
  const entry = devices().getByRole("listitem").filter({ hasText: "refused" });
  await entry.getByRole("button", { name: "Remove refused" }).click();
  await entry.getByRole("button", { name: "Confirm" }).click();
  await devices().getByRole("alert").getByText(refusal).waitFor();
  await entry.getByRole("button", { name: "Remove refused" }).waitFor();
  await page.reload();
  await devices().getByRole("button", { name: "Add a device" }).click();
  await devices().getByRole("alert").getByText(refusal).waitFor();
  expect(await pairingCode().count()).toBe(0);
  const message =
    "--public-url of this server: not a usable address of a server: its port must be a number from 1 to 65535";
  await page.route("**/api/v1/devices/code", (route) =>
    route.fulfill({ status: 400, json: { error: "invalid", message } }),
  );
  await devices().getByRole("button", { name: "Add a device" }).click();
  await devices().getByRole("alert").getByText("A pairing code cannot hold the address of this server.").waitFor();
  expect(await devices().getByText("not a usable address").count()).toBe(0);
  expect(JSON.parse(knoten.run(["device", "list", "--json"])).data).toContainEqual(
    expect.objectContaining({ name: "refused", removed: null }),
  );
});

it("asks for the login again when it has ended, and then shows the pairing code", async () => {
  const { page, context } = here;
  await logIn(page, "/settings");
  const add = devices().getByRole("button", { name: "Add a device" });
  await add.waitFor();
  await context.clearCookies();
  await add.click();
  await page.getByText("You are no longer logged in.").waitFor();
  expect(await pairingCode().count()).toBe(0);
  await page.getByLabel("Password", { exact: true }).fill(password);
  await page.getByRole("button", { name: "Log in" }).click();
  expect(await pairingCode().innerText()).toMatch(/^knoten_pair_/);
});

it("keeps the focus near after a device is added or removed", async () => {
  const { page } = here;
  await pairWithNewCode("focused");
  await logIn(page, "/settings");
  const focused = () => page.evaluate(() => document.activeElement?.ariaLabel ?? document.activeElement?.textContent);
  await devices().getByRole("button", { name: "Add a device" }).press("Enter");
  const first = await pairingCode().innerText();
  // The button is disabled while the request waits: a key tells whether it has the focus back and takes it.
  await page.keyboard.press("Enter");
  await pairingCode().filter({ hasNotText: first }).waitFor();
  await devices().getByRole("button", { name: "Close" }).press("Enter");
  await expect.poll(focused).toBe("Add a device");
  await devices().getByRole("button", { name: "Remove focused" }).press("Enter");
  await expect.poll(focused).toBe("Confirm");
  await page.keyboard.press("Enter");
  await devices()
    .getByRole("listitem")
    .filter({ hasText: "focused" })
    .getByText(/Removed on/)
    .waitFor();
  expect(await focused()).toBe("Devices");
});

it("shows the devices and a pairing code in French", async () => {
  const { browser, knoten, page, context } = here;
  await pairWithNewCode("portable");
  await logIn(page, "/settings");
  const french = await browser.newContext({
    baseURL: knoten.url,
    locale: "fr-FR",
    storageState: await context.storageState(),
  });
  const frenchPage = await french.newPage();
  await frenchPage.goto("/settings");
  const section = frenchPage.getByRole("region", { name: "Appareils", exact: true });
  await section.getByText("lancez knoten connect sur l’appareil, qui demande le code").waitFor();
  const entry = section.getByRole("listitem").filter({ hasText: "portable" });
  await entry.getByText(/Associé le/).waitFor();
  await entry.getByText("Jamais utilisé").waitFor();
  await section.getByRole("button", { name: "Ajouter un appareil" }).click();
  const said = await section.getByRole("alert").innerText();
  expect(said).toMatch(/Il sert une seule fois et pendant 10 minutes, jusqu’au .*, et un nouveau code l’annule\./);
  expect(said).toContain("Ne l’envoyez à personne");
  expect(said).toContain("Sur l’appareil, lancez knoten connect et collez-y le code.");
  await entry.getByRole("button", { name: "Retirer portable" }).click();
  await section.getByText("Son accès s’arrête aussitôt. Les notes qui sont sur l’appareil y restent.").waitFor();
  await french.close();
});

it("stays at the section that the address names while the others get their content, until the user scrolls", async () => {
  const { page, knoten } = here;
  for (let number = 1; number <= 12; number++) knoten.run(["token", "create", `tall ${number}`, "--access", "read"]);
  const heading = page.getByRole("heading", { name: "Sync with a server" });
  const top = () => heading.evaluate((element) => Math.round(element.getBoundingClientRect().top));
  const isFocused = () => heading.evaluate((element) => element === document.activeElement);
  const height = () => page.evaluate(() => document.body.scrollHeight);
  // Chrome would keep the place by itself, but not every browser does.
  await page.addInitScript(() => {
    addEventListener("DOMContentLoaded", () => document.documentElement.style.setProperty("overflow-anchor", "none"));
  });
  await page.setViewportSize({ width: 800, height: 300 });
  await logIn(page, "/settings#sync");
  await tokens().getByText("tall 12", { exact: true }).waitFor();
  await expect.poll(top).toBeLessThan(30);
  expect(await top()).toBeGreaterThanOrEqual(0);
  expect(await isFocused()).toBe(true);

  let answer = () => {};
  const mayAnswer = new Promise<void>((resolve) => {
    answer = resolve;
  });
  await page.route("**/api/v1/tokens?*", async (route) => {
    await mayAnswer;
    await route.continue();
  });
  await page.goto("/");
  await page.goto("/settings#sync");
  await expect.poll(isFocused).toBe(true);
  await expect.poll(top).toBeLessThan(30);
  const before = await height();
  answer();
  await expect.poll(height).toBeGreaterThan(before + 300);
  await expect.poll(top).toBeLessThan(30);
  expect(await top()).toBeGreaterThanOrEqual(0);

  await page.mouse.move(400, 150);
  await page.mouse.wheel(0, -200);
  await expect.poll(top).toBeGreaterThan(150);
  const chosen = await top();
  await page.getByRole("main").evaluate((main) => {
    main.style.paddingBottom = "500px";
  });
  await page.waitForTimeout(300);
  expect(await top()).toBe(chosen);
  expect(here.problems).toEqual([]);
});

it("does not go back to the section that the address names once the user clicks or types", async () => {
  const { page } = here;
  // Chrome would keep the place by itself, but not every browser does.
  await page.addInitScript(() => {
    addEventListener("DOMContentLoaded", () => document.documentElement.style.setProperty("overflow-anchor", "none"));
  });
  await page.setViewportSize({ width: 1000, height: 700 });
  await logIn(page, "/settings");
  const add = devices().getByRole("button", { name: "Add a device" });
  const scrolled = () => page.evaluate(() => window.scrollY);
  for (const press of [() => add.click(), () => add.press("Enter")]) {
    await page.goto("/");
    await page.goto("/settings#sync");
    await add.waitFor();
    await page.waitForLoadState("networkidle");
    const before = await scrolled();
    expect(before).toBeGreaterThan(0);
    await press();
    await pairingCode().waitFor();
    await page.waitForTimeout(300);
    expect(await scrolled()).toBe(before);
  }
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
