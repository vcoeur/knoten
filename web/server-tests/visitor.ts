import { type Browser, type BrowserContext, chromium, type Page } from "playwright-core";
import { afterAll, beforeAll, beforeEach } from "vitest";
import { password, type RunningKnoten, startKnoten } from "./knoten";

// KNOTEN_BROWSER names another Chromium than the installed Chrome.
const browserProgram = process.env.KNOTEN_BROWSER;

export const openBrowser = (): Promise<Browser> =>
  chromium.launch(browserProgram ? { executablePath: browserProgram } : { channel: "chrome" });

export interface Visitor {
  context: BrowserContext;
  page: Page;
  /** What the console says, except for the answer 401 to the first question of a visitor without a login. */
  problems: string[];
}

/** Opens a browser window that knows nothing of earlier ones. */
export async function newVisitor(browser: Browser, url: string): Promise<Visitor> {
  const context = await browser.newContext({ baseURL: url, locale: "en-GB" });
  context.setDefaultTimeout(15_000);
  const page = await context.newPage();
  const problems: string[] = [];
  page.on("pageerror", (error) => problems.push(String(error)));
  page.on("console", (message) => {
    const isLoginQuestion = message.text().includes("401");
    if (["error", "warning"].includes(message.type()) && !isLoginQuestion) problems.push(message.text());
  });
  return { context, page, problems };
}

export async function logIn(page: Page, address = "/"): Promise<void> {
  await page.goto(address);
  await page.getByLabel("Password", { exact: true }).fill(password);
  await page.getByRole("button", { name: "Log in" }).click();
  await page.getByRole("dialog").waitFor({ state: "detached" });
}

export interface TestSetting extends Visitor {
  browser: Browser;
  knoten: RunningKnoten;
  read(title: string): { id: string; body: string; deleted: string | null };
  create(title: string, body: string): void;
}

/** Gives the tests of a file one server and one browser, and each test a new visitor. */
export function openSetting(): TestSetting {
  const setting = {
    read: (title) => JSON.parse(setting.knoten.run(["read", title, "--json"])),
    create: (title, body) => void setting.knoten.run(["create", title, "--body-file", "-"], body),
  } as TestSetting;
  beforeAll(async () => {
    setting.knoten = await startKnoten({ isEncrypted: false });
    setting.browser = await openBrowser();
  });
  afterAll(async () => {
    await setting.browser?.close();
    await setting.knoten?.stop();
  });
  beforeEach(async () => {
    await setting.context?.close();
    Object.assign(setting, await newVisitor(setting.browser, setting.knoten.url));
    setting.page.on("dialog", (dialog) => {
      setting.problems.push(`dialog: ${dialog.message()}`);
      void dialog.dismiss();
    });
  });
  return setting;
}

/** Lets the server refuse some requests, as if something had gone wrong in it. */
export async function refuse(page: Page, method: string, address: string): Promise<void> {
  await page.route(address, (route) =>
    route.request().method() === method
      ? route.fulfill({ status: 500, json: { error: "system", message: "refused by the test" } })
      : route.fallback(),
  );
}

export const refusal = "Something went wrong in the server.";

/** The unsaved texts that the browser holds. */
export const keptTexts = (page: Page) =>
  page.evaluate(
    () =>
      new Promise<string[]>((resolve, reject) => {
        const opening = indexedDB.open("knoten-unsaved", 1);
        opening.onerror = () => reject(opening.error);
        opening.onsuccess = () => {
          const all = opening.result.transaction("texts").objectStore("texts").getAll();
          all.onsuccess = () => {
            opening.result.close();
            resolve(all.result.map((text) => JSON.stringify(text.changes)));
          };
        };
      }),
  );
