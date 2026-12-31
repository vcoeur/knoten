import { expect, it } from "vitest";
import { keptTexts, logIn, openSetting, refusal, refuse } from "./visitor";

const here = openSetting();
const text = () => here.page.locator(".cm-content");
const versions = () => here.page.getByRole("navigation", { name: "History" }).getByRole("link");
const entry = (name: string) => here.page.getByRole("listitem").filter({ hasText: name });
const inboxTotal = () => JSON.parse(here.knoten.run(["inbox", "list", "--json"])).total as number;
const kept = () => here.page.getByText("It is in the inbox.");
const pause = (milliseconds: number) => new Promise((done) => setTimeout(done, milliseconds));

/** Makes a note through the API, which allows more than the command line, and with a token of any name. */
async function createAsAgent(agent: string, note: object): Promise<string> {
  const { knoten } = here;
  const { token } = JSON.parse(knoten.run(["token", "create", agent, "--access", "write", "--json"]));
  const answer = await fetch(`${knoten.url}/api/v1/notes`, {
    method: "POST",
    headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
    body: JSON.stringify(note),
  });
  return (await answer.json()).id;
}

it("does not say that a note is restored or removed when the server refuses", async () => {
  const { page, knoten } = here;
  here.create("Larch", "one");
  knoten.run(["delete", "Larch"]);
  await logIn(page, "/trash");
  await refuse(page, "POST", "**/restore");
  await refuse(page, "POST", "**/purge");
  await entry("Larch").getByRole("button", { name: "Restore" }).click();
  await page.getByRole("alert").getByText(refusal).waitFor();
  await page.reload();
  await entry("Larch").getByRole("button", { name: "Remove for good" }).click();
  await page.getByRole("button", { name: "Confirm" }).click();
  await page.getByRole("alert").getByText(refusal).waitFor();
  expect(await page.getByText(/is restored|is removed for good/).count()).toBe(0);
  await entry("Larch").waitFor();
});

it("does not remove a note for good that has changed since the question", async () => {
  const { page, knoten } = here;
  here.create("Fir", "old");
  const { id } = here.read("Fir");
  knoten.run(["delete", "Fir"]);
  await logIn(page, "/trash");
  await entry("Fir").getByRole("button", { name: "Remove for good" }).click();
  await page.getByText("“Fir” and its whole history are lost.").waitFor();
  knoten.run(["restore", id]);
  knoten.run(["append", "Fir", "--body", "much newer work"]);
  knoten.run(["delete", "Fir"]);
  await page.getByRole("button", { name: "Confirm" }).click();
  await page.getByText("The note has changed in the meantime.").waitFor();
  expect(here.read(id).body).toContain("much newer work");
  await entry("Fir").getByRole("button", { name: "Remove for good" }).click();
  await page.getByRole("button", { name: "Confirm" }).click();
  await page.getByText("“Fir” is removed for good.").waitFor();
  await entry("Fir").waitFor({ state: "detached" });
});

it("does not remove a note for good that has changed since the list was shown, and says what changed", async () => {
  const { page, knoten } = here;
  for (const title of ["Maple", "Shopping"]) {
    here.create(title, "old");
    knoten.run(["delete", title]);
  }
  const listed = JSON.parse(knoten.run(["trash", "--json"])).data as { id: string; title: string }[];
  const [maple, shopping] = ["Maple", "Shopping"].map((title) => listed.find((note) => note.title === title)?.id ?? "");
  await logIn(page, "/trash");
  await entry("Shopping").waitFor();
  knoten.run(["restore", maple]);
  knoten.run(["append", "Maple", "--body", "much newer work"]);
  knoten.run(["delete", "Maple"]);
  knoten.run(["restore", shopping]);
  knoten.run(["rename", "Shopping", "Diary of ten years"]);
  knoten.run(["delete", "Diary of ten years"]);
  await entry("Maple").getByRole("button", { name: "Remove for good" }).click();
  await page.getByRole("button", { name: "Confirm" }).click();
  const alert = page.getByRole("alert");
  await alert.getByText("The note has changed in the meantime. It is not removed.").waitFor();
  await alert.getByText(/deleted again on/).waitFor();
  expect(await alert.getByText("Its title is").count()).toBe(0);
  expect(here.read(maple).body).toContain("much newer work");
  // The list has been read again, and shows the new title of the other one: so another page goes back to the old list.
  await entry("Diary of ten years").waitFor();
  await page.route("**/api/v1/trash?*", async (route) => {
    const answer = await (await route.fetch()).text();
    await route.fulfill({ contentType: "application/json", body: answer.replace("Diary of ten years", "Shopping") });
  });
  await page.reload();
  await entry("Shopping").getByRole("button", { name: "Remove for good" }).click();
  await page.getByText("“Shopping” and its whole history are lost.").waitFor();
  await page.getByRole("button", { name: "Confirm" }).click();
  await alert.getByText("Its title is “Diary of ten years” now.").waitFor();
  expect(await alert.getByText(/deleted again on/).count()).toBe(0);
  expect(await page.getByText("is removed for good").count()).toBe(0);
  expect(here.read(shopping).body).toBe("old");
});

it("warns before it removes a hidden note for good, and only then", async () => {
  const { page, knoten } = here;
  knoten.run(["create", "Seen willow"]);
  knoten.run(["create", "Secret willow", "--hidden"]);
  const warning = "agents may still be able to read it on the server";
  for (const title of ["Seen willow", "Secret willow"]) knoten.run(["delete", title]);
  await logIn(page, "/trash");
  await entry("Seen willow").getByRole("button", { name: "Remove for good" }).click();
  await page.getByText("“Seen willow” and its whole history are lost.").waitFor();
  expect(await page.getByText(warning).count()).toBe(0);
  await entry("Secret willow").getByRole("button", { name: "Remove for good" }).click();
  await entry("Secret willow").getByText(warning).waitFor();
  expect(await page.getByText(warning).count()).toBe(1);
});

it("does not remove a note for good when Enter is pressed twice", async () => {
  const { page, knoten } = here;
  here.create("Cedar", "x");
  knoten.run(["delete", "Cedar"]);
  await logIn(page, "/trash");
  const remove = entry("Cedar").getByRole("button", { name: "Remove for good" });
  await remove.press("Enter");
  await page.getByRole("button", { name: "Confirm" }).waitFor();
  await page.keyboard.press("Enter");
  await page.getByRole("button", { name: "Confirm" }).waitFor({ state: "detached" });
  await expect.poll(() => remove.evaluate((button) => button === document.activeElement)).toBe(true);
  await entry("Cedar").waitFor();
});

it("gives the focus back in the trash, but never takes it from a field", async () => {
  const { page, knoten } = here;
  for (const title of ["Taken", "Slow one", "Refused"]) {
    here.create(title, "1");
    knoten.run(["delete", title]);
  }
  here.create("Taken", "2");
  await logIn(page, "/trash");
  await refuse(page, "POST", "**/restore");
  const restore = entry("Refused").getByRole("button", { name: "Restore" });
  await restore.press("Enter");
  await page.getByRole("alert").getByText(refusal).waitFor();
  await expect.poll(() => restore.evaluate((button) => button === document.activeElement)).toBe(true);
  await page.unroute("**/restore");
  await restore.press("Enter");
  await page.getByText("“Refused” is restored.").waitFor();
  await entry("Refused").waitFor({ state: "detached" });
  await expect.poll(() => page.evaluate(() => document.activeElement?.textContent)).toBe("Trash");

  await entry("Taken").getByRole("button", { name: "Restore" }).click();
  const field = entry("Taken").getByRole("textbox");
  await expect.poll(() => field.evaluate((input) => input === document.activeElement)).toBe(true);
  await page.route("**/restore", async (route) => {
    await pause(800);
    await route.continue();
  });
  await entry("Slow one").getByRole("button", { name: "Restore" }).click();
  await field.fill("");
  await page.keyboard.type("New ");
  await page.getByText("“Slow one” is restored.").waitFor();
  await entry("Slow one").waitFor({ state: "detached" });
  await page.keyboard.type("title");
  expect(await field.inputValue()).toBe("New title");
});

it("does not say that a text is in the inbox when it is not", async () => {
  const { page } = here;
  await logIn(page, "/inbox");
  await text().click();
  const before = inboxTotal();
  await refuse(page, "POST", "**/api/v1/inbox");
  await page.keyboard.type("first thought");
  await page.keyboard.press("Control+s");
  await page.getByRole("alert").getByText(refusal).waitFor();
  expect(await kept().count()).toBe(0);
  expect(await text().innerText()).toContain("first thought");
  await page.unroute("**/api/v1/inbox");
  // What is typed while the answer is on its way is not in the inbox either.
  await page.route("**/api/v1/inbox", async (route) => {
    if (route.request().method() === "POST") await pause(1000);
    await route.continue();
  });
  await page.keyboard.press("Control+s");
  await page.getByText("Saving…").waitFor();
  await page.keyboard.type(" and a second one");
  await page.getByText("Saving…").waitFor({ state: "detached" });
  await expect.poll(inboxTotal).toBe(before + 1);
  expect(await text().innerText()).toContain("second");
  expect(await kept().count()).toBe(0);
  await page.keyboard.press("Control+s");
  await kept().waitFor();
});

it("keeps a text that was left behind if the browser cannot keep it under its new name", async () => {
  const { context } = here;
  await logIn(here.page, "/inbox");
  await text().click();
  await here.page.keyboard.type("left behind");
  await expect.poll(() => keptTexts(here.page)).toHaveLength(1);
  await here.page.close();
  here.page = await context.newPage();
  await here.page.goto("/inbox");
  await here.page.evaluate(() => {
    IDBObjectStore.prototype.put = () => {
      throw new DOMException("full", "QuotaExceededError");
    };
  });
  await here.page.getByRole("button", { name: "Bring it back" }).click();
  await expect.poll(() => text().innerText()).toContain("left behind");
  await here.page.getByText("This browser cannot keep your text.").waitFor();
  expect(await keptTexts(here.page)).toHaveLength(1);
});

it("does not take a version back while the note has unsaved text", async () => {
  const { page, knoten } = here;
  here.create("Yew", "one");
  knoten.run(["append", "Yew", "--body", "two"]);
  await logIn(page, `/notes/${here.read("Yew").id}`);
  await text().fill("mine");
  knoten.run(["append", "Yew", "--body", "three"]);
  await page.getByRole("link", { name: "History" }).click();
  await versions().last().click();
  await page.getByRole("button", { name: "Go back to this version" }).click();
  await page.getByRole("button", { name: "Confirm" }).click();
  await page.getByText("its latest text could not be saved").waitFor();
  expect(here.read("Yew").body).toContain("three");
  expect(await keptTexts(page)).toEqual([expect.stringContaining("mine")]);
});

it("stays where the user has gone when a version is taken back late", async () => {
  const { page, knoten } = here;
  here.create("Oak", "one");
  knoten.run(["append", "Oak", "--body", "two"]);
  await logIn(page, `/notes/${here.read("Oak").id}/history`);
  await page.route("**/revert", async (route) => {
    await pause(800);
    await route.continue();
  });
  await versions().last().click();
  await page.getByRole("button", { name: "Go back to this version" }).click();
  const answer = page.waitForResponse("**/revert");
  await page.getByRole("button", { name: "Confirm" }).click();
  await page.getByRole("link", { name: "Settings" }).click();
  await answer;
  await page.waitForTimeout(500);
  expect(new URL(page.url()).pathname).toBe("/settings");
  expect(here.read("Oak").body).toBe("one");
});

it("reads the versions again after a late answer, and says which version was not brought back", async () => {
  const { page, knoten } = here;
  here.create("Elm", "one");
  for (const text of ["two", "three"]) knoten.run(["append", "Elm", "--body", text]);
  await logIn(page, `/notes/${here.read("Elm").id}/history`);
  let isRefused = true;
  await page.route("**/revert", async (route) => {
    await pause(800);
    if (isRefused) await route.fulfill({ status: 500, json: { error: "system", message: "refused by the test" } });
    else await route.continue();
  });
  const takeBackAndGoOn = async () => {
    await versions().last().click();
    await page.getByRole("button", { name: "Go back to this version" }).click();
    await page.getByRole("button", { name: "Confirm" }).click();
    await versions().first().click();
  };
  await takeBackAndGoOn();
  knoten.run(["append", "Elm", "--body", "four"]);
  await page.getByText(/^The version of .* was not brought back\.$/).waitFor();
  await page.getByRole("alert").getByText(refusal).waitFor();
  await expect.poll(() => versions().count()).toBe(4);
  isRefused = false;
  await takeBackAndGoOn();
  await expect.poll(() => versions().count()).toBe(5);
  expect(here.read("Elm").body).toBe("one");
  expect(new URL(page.url()).pathname).toContain("/history");
  expect(await page.getByRole("alert").count()).toBe(0);
});

it("shows a revision that was only asked for as one without differences", async () => {
  const { page } = here;
  here.create("Ginkgo", "one");
  const { id } = here.read("Ginkgo");
  await logIn(page, "/settings");
  const isChanged = await page.evaluate(async (address) => {
    const { revision } = await (await fetch(address)).json();
    const body = JSON.stringify({ from: revision, new_revision: "ABCDEFGHIJKLMNOPQRSTUVWXYZ" });
    const headers = { "Content-Type": "application/json" };
    return (await (await fetch(address, { method: "PATCH", headers, body })).json()).changed;
  }, `/api/v1/notes/${id}`);
  expect(isChanged).toBe(true);
  await page.goto(`/notes/${id}/history`);
  await expect.poll(() => versions().count()).toBe(2);
  await versions().first().click();
  await page.getByText("No differences").waitFor();
});

it("shows everything that the first version has, and which words are a mark", async () => {
  const { page } = here;
  const id = await createAsAgent("x · Current version", { title: "Only properties", properties: { shape: "round" } });
  await logIn(page, `/notes/${id}/history`);
  await versions().first().click();
  await page.getByText('shape: "round"').waitFor();
  expect(await page.getByText("No differences").count()).toBe(0);
  expect(await versions().first().innerText()).toContain("Agent");
  expect(await versions().getByText("· Current version", { exact: true }).count()).toBe(1);
});

it("waits for the text of the note before it asks for its graph", async () => {
  const { page } = here;
  here.create("Leaf", "");
  here.create("Tree", "nothing yet");
  await logIn(page, `/notes/${here.read("Tree").id}`);
  await page.route("**/api/v1/notes/*", async (route) => {
    if (route.request().method() === "PATCH") await pause(800);
    await route.continue();
  });
  await text().fill("See [[Leaf]]");
  await page.getByRole("link", { name: "Graph" }).click();
  await page.getByRole("group", { name: "Graph" }).getByRole("link", { name: "Leaf" }).waitFor();
});

it("cuts a label at its box, and says when the server has left something out", async () => {
  const { page } = here;
  const title = "Some wide signs";
  here.create(title, "[[Neighbour]]");
  here.create("Neighbour", "");
  await logIn(page);
  await page.route("**/graph?*", async (route) => {
    if (route.request().resourceType() === "document") return route.continue();
    const answer = await route.fetch();
    await route.fulfill({ json: { ...(await answer.json()), more_nodes: true, more_edges: true } });
  });
  await page.goto(`/notes/${here.read(title).id}/graph?depth=1`);
  await page.getByText("The 2 nearest notes are shown. There are more. 1 links are drawn.").waitFor();
  const label = page.getByRole("group", { name: "Graph" }).getByRole("link").first();
  const places = await label.evaluate((link) => {
    // How wide a sign is depends on the fonts of the computer, so they are made wide here.
    (link.querySelector("text") as SVGTextElement).style.letterSpacing = "3em";
    const [text, box] = ["text", "rect"].map((name) => link.querySelector(name)?.getBoundingClientRect() as DOMRect);
    const isHit = (x: number) => link.contains(document.elementFromPoint(x, box.y + box.height / 2));
    return { isWider: text.width > box.width, inside: isHit(box.x + 10), outside: isHit(box.x - 20) };
  });
  expect(places).toEqual({ isWider: true, inside: true, outside: false });
});

it("ignores a late answer for another page of a list", async () => {
  const { page } = here;
  const pageOf = (name: string) => ({
    data: Array.from({ length: 3 }, (_, position) => ({
      id: `${name}${position}`,
      title: `${name} ${position}`,
      kind: "fleeting",
      hidden: false,
      created: "2026-12-26T00:00:00Z",
      updated: "2026-12-26T00:00:00Z",
      deleted: null,
    })),
    total: 120,
  });
  await logIn(page);
  await page.route("**/api/v1/inbox?*", async (route) => {
    const offset = new URL(route.request().url()).searchParams.get("offset");
    if (offset === "50") await pause(1000);
    await route.fulfill({ json: pageOf(offset === "50" ? "second" : offset === "100" ? "third" : "first") });
  });
  await page.goto("/inbox");
  await page.getByText("first 0").waitFor();
  const late = page.waitForResponse((response) => response.url().includes("offset=50"));
  await page.getByRole("link", { name: "Page 2" }).click();
  await page.getByRole("link", { name: "Page 3" }).click();
  await page.getByText("third 0").waitFor();
  await late;
  await page.waitForTimeout(300);
  expect(await page.getByText("third 0").count()).toBe(1);
  expect(await page.getByText("second 0").count()).toBe(0);
});

it("leads to the trash from every page, also on a narrow window and in French", async () => {
  const { page } = here;
  await page.setViewportSize({ width: 320, height: 700 });
  await logIn(page, "/inbox");
  await page.getByRole("link", { name: "Trash", exact: true }).click();
  await page.getByRole("heading", { name: "Trash" }).waitFor();
  await page.evaluate(() => localStorage.clear());
  await page.goto("/settings");
  await page.getByLabel("Language").selectOption("Français");
  await page.getByRole("link", { name: "Corbeille", exact: true }).click();
  await page.getByRole("heading", { name: "Corbeille" }).waitFor();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320);
});
