import type { Page } from "playwright-core";
import { beforeEach, expect, it } from "vitest";
import { connectDevice, type TestDevice } from "./device";
import { logIn, openSetting, refusal, refuse } from "./visitor";

// Conflicts that a device has sent through the calls of sync, and how a person settles them.

const here = openSetting();
let device: TestDevice;
let number = 0;
let title = "";
let firstId = "";
let other = { id: "", title: "" };

const read = (id: string) => JSON.parse(here.knoten.run(["read", id, "--json"]));
const isInTrash = (id: string) => read(id).deleted !== null;
const button = (name: string, page = here.page) => page.getByRole("button", { name, exact: true });
const counted = (count: number) => here.page.getByRole("link", { name: `Conflicts: ${count}`, exact: true });
const outcome = (text: string) => here.page.getByRole("status").getByText(text).waitFor();
const changedMeanwhile = "The note has changed in the meantime.";

beforeEach(async () => {
  title = `Trip ${++number}`;
  here.create(title, "Pack the bags.\nTrain at nine.\n");
  firstId = here.read(title).id;
  await logIn(here.page, "/settings");
  device ??= await connectDevice(here.page, here.knoten.url, "laptop");
  other = await device.sendConflict(firstId, {
    title,
    body: "Pack the bags.\nTrain at ten.\n",
    properties: '{"price":1.50}',
    aliases: ["Journey"],
  });
  await here.page.goto(`/conflicts/${other.id}`);
  await button("Keep the current version").waitFor();
});

/** So that each test starts without open conflicts. */
async function settleAll(): Promise<void> {
  if (!isInTrash(other.id)) here.knoten.run(["delete", other.id]);
}

it("leads from the bar and from both notes to the comparison, and keeps the current version", async () => {
  const { page } = here;
  await counted(1).click();
  await page.getByRole("link", { name: other.title }).click();
  await page.getByText("Train at ten.").waitFor();
  await page.getByText("Train at nine.").waitFor();
  await page.getByText("price: 1.50").waitFor();
  for (const id of [firstId, other.id]) {
    await page.goto(`/notes/${id}`);
    await page.getByText("Sync has kept two versions of this note.").waitFor();
    await page.getByRole("link", { name: "Compare them" }).click();
    await page.waitForURL(`**/conflicts/${other.id}`);
  }
  const { revision } = read(firstId);
  await button("Keep the current version").dblclick();
  await outcome("The current version is kept.");
  expect(read(firstId).revision).toBe(revision);
  expect(isInTrash(other.id)).toBe(true);
  await counted(1).waitFor({ state: "detached" });
  await page.getByRole("link", { name: "Show the note" }).click();
  await page.getByText("Train at nine.").waitFor();
  expect(await page.getByText("Sync has kept").count()).toBe(0);
  expect(here.problems).toEqual([]);
});

it("uses the other version, with its properties and its other titles", async () => {
  await button("Use the other version").dblclick();
  await outcome("The note has the other version now.");
  const { title: titleNow, body, aliases, properties } = read(firstId);
  expect([titleNow, body, aliases, properties]).toEqual([
    title,
    "Pack the bags.\nTrain at ten.\n",
    ["Journey"],
    { price: 1.5 },
  ]);
  expect(isInTrash(other.id)).toBe(true);
  await here.page.goto(`/notes/${firstId}/history`);
  await here.page.getByRole("navigation", { name: "History" }).getByRole("listitem").nth(1).waitFor();
  expect(await here.page.getByRole("navigation", { name: "History" }).getByRole("listitem").count()).toBe(2);
});

it("keeps both under a title of its own, which no other note has", async () => {
  const { page } = here;
  const field = page.getByLabel("New title of the other version");
  expect(await button("Keep both").isDisabled()).toBe(true);
  await field.fill(title);
  await button("Keep both").click();
  await page.getByText("Another note has this title already.").waitFor();
  expect(await page.getByRole("link", { name: "Show the other note" }).getAttribute("href")).toBe(`/notes/${firstId}`);
  expect(await field.inputValue()).toBe(title);
  await field.fill(`${title} by the later train`);
  await field.press("Enter");
  await page.getByRole("status").getByText(`${title} by the later train`).waitFor();
  expect(read(other.id)).toMatchObject({ title: `${title} by the later train`, deleted: null });
  expect(isInTrash(firstId)).toBe(false);
  await counted(1).waitFor({ state: "detached" });
});

it("changes nothing if one of the notes has changed since the page showed it", async () => {
  const { page } = here;
  for (const [changed, choice] of [
    [firstId, "Keep the current version"],
    [firstId, "Use the other version"],
    [other.id, "Keep the current version"],
    [other.id, "Use the other version"],
  ] as const) {
    const added = `Added before ${choice} ${changed}`;
    here.knoten.run(["append", changed, "--body", added]);
    await button(choice).click();
    await page.getByText(changedMeanwhile).waitFor();
    await page.getByText(added).first().waitFor();
    expect([isInTrash(firstId), isInTrash(other.id)]).toEqual([false, false]);
    expect(read(changed).body).toContain(added);
  }
  await button("Use the other version").click();
  await outcome("The note has the other version now.");
});

it("keeps the conflict if the second step fails, and finishes it later", async () => {
  const { page } = here;
  await refuse(page, "DELETE", `**/api/v1/notes/${other.id}?*`);
  await button("Use the other version").click();
  await page.getByText(refusal).waitFor();
  await page.getByText("Both versions have the same content.").waitFor();
  expect(read(firstId).body).toContain("Train at ten.");
  expect(isInTrash(other.id)).toBe(false);
  await counted(1).waitFor();
  await page.unroute(`**/api/v1/notes/${other.id}?*`);
  await button("Keep the current version").click();
  await outcome("The current version is kept.");
  expect(isInTrash(other.id)).toBe(true);
});

it("finds out what a request without an answer has done", async () => {
  const { page } = here;
  /** The server does its work, and its answer gets lost. */
  const loseAnswers = (method: string) =>
    page.route("**/api/v1/notes/*", async (route) => {
      if (route.request().method() !== method) return route.fallback();
      await route.fetch();
      return route.abort();
    });
  await loseAnswers("PATCH");
  await loseAnswers("DELETE");
  await button("Use the other version").click();
  await outcome("This conflict is settled");
  expect(read(firstId).body).toContain("Train at ten.");
  expect(isInTrash(other.id)).toBe(true);
});

it("does not say that the conflict is open if the server cannot be reached any more", async () => {
  const { page } = here;
  await page.route("**/api/**", (route) => route.abort());
  await button("Use the other version").click();
  await page.getByText("It is not known whether the conflict is settled").waitFor();
  expect(await page.getByText("The conflict is not settled.").count()).toBe(0);
  await page.unroute("**/api/**");
  await page.getByRole("button", { name: "Try again" }).click();
  await page.getByText("The conflict is not settled.").waitFor();
  await settleAll();
});

for (const [choice, told, isReloaded] of [
  ["Keep the current version", "The current version is kept.", false],
  ["Keep both", "by the later train", true],
] as const) {
  it(`lets no late request undo "${choice}"${isReloaded ? " after a reload" : ""}`, async () => {
    const { page } = here;
    let arrive: (() => Promise<number>) | undefined;
    // The browser gets no answer, and the server gets the request only when the test lets it arrive.
    await page.route(`**/api/v1/notes/${firstId}`, (route) => {
      const request = route.request();
      if (request.method() !== "PATCH" || arrive) return route.fallback();
      const sent = { method: "PATCH", headers: request.headers(), data: request.postData() ?? "" };
      arrive = async () => (await page.request.fetch(request.url(), sent)).status();
      return route.abort();
    });
    await button("Use the other version").click();
    await page.getByText("The conflict is not settled.").waitFor();
    if (isReloaded) await page.reload();
    await page.getByLabel("New title of the other version").fill(`${title} by the later train`);
    await button(choice).click();
    await outcome(told);
    expect(await arrive?.()).toBe(409);
    expect(read(firstId).body).toContain("Train at nine.");
  });
}

it("changes nothing while the note has a text that could not be saved", async () => {
  const { page } = here;
  await page.goto(`/notes/${firstId}`);
  await refuse(page, "PATCH", "**/api/v1/notes/*");
  await page.locator(".cm-content").fill("Only typed so far");
  await page.getByRole("link", { name: "Compare them" }).click();
  await button("Use the other version").click();
  await page.getByText("The latest text of the note could not be saved.").waitFor();
  expect(isInTrash(other.id)).toBe(false);
  await page.waitForTimeout(1000); // The page reads both notes again, and tries to save the text before.
  await page.unroute("**/api/v1/notes/*");
  // The text is saved first. Then it is not what the page has shown, and the user sees it before choosing again.
  await button("Use the other version").click();
  await page.getByText(changedMeanwhile).waitFor();
  await page.getByText("Only typed so far").waitFor();
  expect(read(firstId).body).toBe("Only typed so far");
  await button("Keep the current version").click();
  await outcome("The current version is kept.");
});

it("offers what is possible if the first note is in the trash, or removed for good", async () => {
  const { page } = here;
  here.knoten.run(["delete", firstId]);
  await page.goto("/conflicts");
  await page.getByText("The note is in the trash.").waitFor();
  await page.getByRole("link", { name: other.title }).click();
  await button("Move the other version to the trash").waitFor();
  expect(await button("Use the other version").count()).toBe(0);
  await button("Take the note out of the trash").click();
  await button("Use the other version").waitFor();
  expect(isInTrash(firstId)).toBe(false);

  here.knoten.run(["delete", firstId]);
  here.knoten.run(["purge", firstId, "--yes"]);
  await page.reload();
  await page.getByText("The note was removed for good. Only this version is left.").waitFor();
  await page.getByText("Train at ten.").waitFor();
  expect(await button("Take the note out of the trash").count()).toBe(0);
  expect(await page.getByLabel("New title of the other version").inputValue()).toBe(title);
  await button("Keep it as a note").click();
  await page.getByRole("status").getByText(title).waitFor();
  expect(read(other.id)).toMatchObject({ title, deleted: null });
});

it("leads from a note with several conflicts to its own ones, and names the title that is added", async () => {
  const { page } = here;
  here.create("Elsewhere", "Something\n");
  const elsewhere = await device.sendConflict(here.read("Elsewhere").id, { title: "Elsewhere", body: "Another\n" });
  const tour = `Tour ${number}`;
  const renamed = await device.sendConflict(firstId, { title: tour, body: "", aliases: [tour] });
  await page.goto(`/notes/${firstId}`);
  await page.getByRole("link", { name: "Compare them" }).click();
  await page.getByRole("link", { name: other.title }).waitFor();
  expect(await page.getByRole("link", { name: /\(conflict, / }).count()).toBe(2);
  await page.getByRole("heading", { name: `Conflicts of the note ${title}`, exact: true }).waitFor();
  expect(await page.title()).toContain(title);
  await page.getByRole("link", { name: "All conflicts" }).click();
  await page.getByRole("link", { name: elsewhere.title }).waitFor();
  await page.getByRole("heading", { name: "Conflicts", exact: true }).waitFor();
  await page.goto(`/conflicts/${renamed.id.toUpperCase()}`);
  await page.getByText(new RegExp(`keeps its title, and .*${tour}.* becomes one of its other titles`)).waitFor();
  for (const { id } of [elsewhere, renamed, other]) here.knoten.run(["delete", id]);
});

it("marks hidden notes, and keeps the first note hidden with the other version", async () => {
  const { page } = here;
  await settleAll();
  other = await device.sendConflict(firstId, { title, body: "Surprise for Anna\n", hidden: true });
  await page.goto("/conflicts");
  await page.getByRole("img", { name: "Hidden from agents" }).waitFor();
  await page.getByRole("link", { name: other.title }).click();
  await page.getByRole("img", { name: "Hidden from agents" }).waitFor();
  await button("Use the other version").click();
  await outcome("The note has the other version now.");
  expect(read(firstId)).toMatchObject({ hidden: true, body: "Surprise for Anna\n" });
});

it("fits on a small phone", async () => {
  const { page } = here;
  await page.setViewportSize({ width: 320, height: 700 });
  for (const address of ["/conflicts", `/conflicts/${other.id}`, `/notes/${firstId}`]) {
    await page.goto(address);
    await counted(1).waitFor();
    await page.waitForLoadState("networkidle");
    expect(await widthOf(page), address).toBeLessThanOrEqual(320);
  }
  await settleAll();
});

const widthOf = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth);
