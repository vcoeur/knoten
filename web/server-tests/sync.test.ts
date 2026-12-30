import type { Page } from "playwright-core";
import { afterAll, beforeAll, expect, it } from "vitest";
import { type RunningKnoten, startKnoten } from "./knoten";
import { logIn, newVisitor, openSetting } from "./visitor";

// Two real servers: the second is a laptop, whose database is connected to the first. Its settings tell how it syncs.

const here = openSetting();
let laptop: RunningKnoten;
const long = { timeout: 60_000 }; // The server looks every few seconds, and the page asks every 10 seconds.

beforeAll(async () => {
  laptop = await startKnoten({ isEncrypted: false });
});
afterAll(() => laptop?.stop());

const section = (page: Page, name = "Sync with a server") => page.getByRole("region", { name, exact: true });

it("tells by itself how the sync goes, from the connection to the end of the device", async () => {
  const { page, context, problems } = await newVisitor(here.browser, laptop.url);
  await logIn(page, "/settings");
  await section(page).getByText("This database is not connected to a server.").waitFor();
  expect(await section(page).getByRole("button").count()).toBe(0);

  const { code } = JSON.parse(here.knoten.run(["device", "add", "--public-url", here.knoten.url, "--json"]));
  laptop.run(["connect", "--yes", "--name", "laptop"], code);
  await section(page).getByText("Sync works.").waitFor(long);
  await section(page).getByText(here.knoten.url).waitFor();
  await section(page)
    .getByText(/Last sync: \d/)
    .waitFor();
  laptop.run(["create", "Oak"]);
  await expect.poll(() => here.knoten.run(["list"]), long).toContain("Oak");

  const [device] = JSON.parse(here.knoten.run(["device", "list", "--json"])).data;
  here.knoten.run(["device", "remove", device.id]);
  laptop.run(["create", "Elm"]);
  await section(page).getByRole("status").getByText("Sync has stopped").waitFor(long);
  await section(page).getByText("The server does not know this device any more.").waitFor();
  await section(page).getByText("1 note", { exact: true }).waitFor();
  const answer = await page.evaluate(async () => (await fetch("/api/v1/connection")).text());
  expect(answer).toContain(device.id);
  expect(answer + (await page.content())).not.toMatch(/knoten_(device|pair)_/);

  await page.setViewportSize({ width: 320, height: 700 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320);
  const french = await here.browser.newContext({
    baseURL: laptop.url,
    locale: "fr-FR",
    storageState: await context.storageState(),
  });
  const frenchPage = await french.newPage();
  await frenchPage.goto("/settings");
  const inFrench = section(frenchPage, "Synchronisation avec un serveur");
  await inFrench.getByRole("status").getByText("La synchronisation s’est arrêtée").waitFor();
  await inFrench.getByText("Le serveur ne connaît plus cet appareil.").waitFor();
  await french.close();
  await context.close();
  expect(problems).toEqual([]);
});
