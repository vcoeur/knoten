import type { Page } from "playwright-core";
import { expect, it } from "vitest";
import { keptTexts, logIn, openSetting } from "./visitor";

// What happens to a text when several things go on at once: a save, a click, another tab, a request that comes late.

const here = openSetting();

const text = (page: Page) => page.locator(".cm-content");
const status = (page: Page) => page.getByRole("status").filter({ hasText: /\S/ }).allInnerTexts();
const saved = (page: Page) =>
  page
    .getByRole("status")
    .filter({ hasText: /^Saved$/ })
    .waitFor();
const hiddenBox = (page: Page) => page.getByLabel("Hidden from agents");
const pause = (page: Page) => page.waitForTimeout(1000); // The text is written to the browser during this time.

/** Calls the API with the login of the page. */
const call = (page: Page, method: string, path: string, body: unknown) =>
  page.evaluate(
    async ([method, path, body]) => {
      const headers = { "Content-Type": "application/json" };
      const answer = await fetch(path as string, { method: method as string, headers, body: JSON.stringify(body) });
      if (!answer.ok) throw new Error(await answer.text());
      return answer.json();
    },
    [method, path, body] as const,
  );
const readNote = (id: string) => JSON.parse(here.knoten.run(["read", id, "--json"]));

async function typeUnsavable(page: Page, title: string): Promise<void> {
  here.create(title, "one");
  await logIn(page, `/notes/${here.read(title).id}`);
  await text(page).fill("a private text");
  here.knoten.run(["append", title, "--body", "theirs"]);
  await page.keyboard.press("Control+s");
  await page.getByText(/changed this note/).waitFor();
}

async function logOut(page: Page): Promise<void> {
  await page.goto("/settings");
  await page.getByRole("button", { name: "Log out" }).click();
  await page.getByRole("dialog").getByText("One text is not saved").waitFor();
  await page.getByRole("dialog").getByRole("button", { name: "Log out" }).click();
  await page.waitForURL("**/login");
}

it("keeps the question about a text that is brought back during a save", async () => {
  here.create("Fir", "one");
  const { id } = here.read("Fir");
  await logIn(here.page, `/notes/${id}`);
  await text(here.page).fill("old text of mine");
  await pause(here.page);
  await here.page.close();
  here.knoten.run(["append", "Fir", "--body", "IMPORTANT, written by someone else"]);
  const page = await here.context.newPage();
  await page.route("**/api/v2/notes/*", async (route) => {
    if (route.request().method() === "PATCH") await new Promise((resolve) => setTimeout(resolve, 1500));
    return route.continue();
  });
  await page.goto(`/notes/${id}`);
  await page.getByRole("button", { name: "Bring it back" }).waitFor();
  await hiddenBox(page).check();
  await page.getByRole("button", { name: "Bring it back" }).click();
  await page.getByText(/changed this note/).waitFor();
  await page.waitForTimeout(2500);
  expect(await page.getByText(/changed this note/).isVisible()).toBe(true);
  await page.getByRole("link", { name: "All notes", exact: true }).click();
  await page.getByText("“Fir” is not saved.").waitFor();
  await page.waitForTimeout(2000);
  expect(readNote(id)).toMatchObject({ hidden: true, body: expect.stringContaining("IMPORTANT") });
});

/** Lets the first change of a note get lost on its way, and returns it, so that it can arrive late. */
async function loseFirstChange(page: Page, act: () => Promise<void>): Promise<unknown> {
  let lost: unknown = null;
  await page.route("**/api/v2/notes/*", (route) => {
    if (lost || route.request().method() !== "PATCH") return route.continue();
    lost = route.request().postDataJSON();
    return route.abort();
  });
  await act();
  await page.getByRole("button", { name: "Try again" }).waitFor();
  return lost;
}

it("does not let a late request make a note visible that was hidden again", async () => {
  const { page } = here;
  await logIn(page);
  const { id, revision } = await call(page, "POST", "/api/v2/notes", { title: "Secret", hidden: true });
  await page.goto(`/notes/${id}`);
  await hiddenBox(page).waitFor();
  const lost = await loseFirstChange(page, () => hiddenBox(page).uncheck());
  expect(lost).toMatchObject({ from: revision, hidden: false, new_revision: expect.stringMatching(/^[A-Z2-7]{26}$/) });
  await hiddenBox(page).check();
  await saved(page);
  expect(readNote(id).revision).not.toBe(revision);
  await expect(call(page, "PATCH", `/api/v2/notes/${id}`, lost)).rejects.toThrow("conflict");
  expect(readNote(id).hidden).toBe(true);
});

it("remembers after a reload that a request can still make the note visible", async () => {
  const { page, context } = here;
  await logIn(page);
  const { id, revision } = await call(page, "POST", "/api/v2/notes", { title: "Private", hidden: true });
  await page.goto(`/notes/${id}`);
  await hiddenBox(page).waitFor();
  const lost = await loseFirstChange(page, () => hiddenBox(page).uncheck());
  await page.route("**/api/v2/notes/*", (route) => route.abort());
  await hiddenBox(page).check();
  await pause(page);
  await page.close({ runBeforeUnload: false });
  const later = await context.newPage();
  await later.goto(`/notes/${id}`);
  await expect.poll(() => readNote(id).revision).not.toBe(revision);
  await expect.poll(() => keptTexts(later)).toEqual([]);
  await expect(call(later, "PATCH", `/api/v2/notes/${id}`, lost)).rejects.toThrow("conflict");
  expect(readNote(id).hidden).toBe(true);
  expect(await later.getByRole("button", { name: "Bring it back" }).count()).toBe(0);
});

/** Lets the next change of a note wait in this page. The answer sends it on, or lets it get lost. */
async function holdNextChange(page: Page): Promise<(isSentOn: boolean) => void> {
  let isHeld = false;
  let answer = (_isSentOn: boolean) => {};
  const isSentOn = new Promise<boolean>((resolve) => {
    answer = resolve;
  });
  await page.route("**/api/v2/notes/*", async (route) => {
    if (isHeld || route.request().method() !== "PATCH") return route.continue();
    isHeld = true;
    return (await isSentOn) ? route.continue() : route.abort();
  });
  return answer;
}

const warning = (page: Page) => page.getByText("Save again to hide it.");
const offers = (page: Page) => page.getByRole("button", { name: "Bring it back" });

it("warns after a reload until no request can show the note, although a typed text waits to be brought back", async () => {
  const { page, context } = here;
  await logIn(page);
  const { id } = await call(page, "POST", "/api/v2/notes", { title: "Diary", body: "one", hidden: true });
  await page.goto(`/notes/${id}`);
  await hiddenBox(page).waitFor();
  const lost = await loseFirstChange(page, () => hiddenBox(page).uncheck());
  await page.route("**/api/v2/notes/*", (route) =>
    route.request().method() === "PATCH" ? route.abort() : route.continue(),
  );
  await hiddenBox(page).check();
  await text(page).fill("private");
  await pause(page);
  await page.close({ runBeforeUnload: false });
  const later = await context.newPage();
  const answer = await holdNextChange(later);
  await later.goto(`/notes/${id}`);
  await offers(later).waitFor();
  await warning(later).waitFor();
  answer(false);
  await pause(later);
  expect(await warning(later).isVisible()).toBe(true); // The barrier was lost.
  expect(await hiddenBox(later).isChecked()).toBe(true);
  await later.getByRole("button", { name: "Save", exact: true }).click();
  // The hint to save goes away when the save begins, and this sentence only when no request can arrive any more.
  await later.getByText("Agents may still be able to read this note.").waitFor({ state: "detached" });
  await expect(call(later, "PATCH", `/api/v2/notes/${id}`, lost)).rejects.toThrow("conflict");
  expect(readNote(id)).toMatchObject({ hidden: true, body: "one" });
  expect(await offers(later).count()).toBe(1);
});

/** Types a text and makes the note visible, in a tab that is closed before the answer. Returns the request, which can still arrive. */
async function closeWithoutAnswer(id: string): Promise<unknown> {
  const { page } = here;
  await page.goto(`/notes/${id}`);
  await text(page).fill("typed first");
  const lost = await loseFirstChange(page, () => hiddenBox(page).uncheck());
  expect(lost).toMatchObject({ hidden: false, body: "typed first" });
  await pause(page);
  await page.close({ runBeforeUnload: false });
  return lost;
}

it("still offers the text of a closed tab after another one was typed, because its request cannot arrive any more", async () => {
  const { page, context } = here;
  await logIn(page);
  const { id } = await call(page, "POST", "/api/v2/notes", { title: "Hawthorn", body: "one", hidden: true });
  const lost = await closeWithoutAnswer(id);
  const later = await context.newPage();
  await later.goto(`/notes/${id}`);
  await offers(later).waitFor();
  await warning(later).waitFor({ state: "detached" });
  await expect(call(later, "PATCH", `/api/v2/notes/${id}`, lost)).rejects.toThrow("conflict");
  await text(later).fill("typed later");
  await later.keyboard.press("Control+s");
  await saved(later);
  await later.goto(`/notes/${id}`);
  await offers(later).waitFor();
  expect(readNote(id)).toMatchObject({ hidden: true, body: "typed later" });
  expect(await keptTexts(later)).toEqual([expect.stringContaining("typed first")]);
});

it("shows the text of a closed tab as saved if its request arrives just before the barrier", async () => {
  const { page, context } = here;
  await logIn(page);
  const { id } = await call(page, "POST", "/api/v2/notes", { title: "Blackthorn", body: "one", hidden: true });
  const lost = await closeWithoutAnswer(id);
  const later = await context.newPage();
  const answer = await holdNextChange(later);
  await later.goto(`/notes/${id}`);
  await offers(later).waitFor();
  await warning(later).waitFor();
  await call(later, "PATCH", `/api/v2/notes/${id}`, lost);
  answer(true);
  await text(later).getByText("typed first").waitFor();
  await offers(later).waitFor({ state: "detached" });
  expect(await hiddenBox(later).isChecked()).toBe(false);
  await expect.poll(() => keptTexts(later)).toEqual([]);
});

it("does not forget during a question that a closed tab can still show the note", async () => {
  const { page, context } = here;
  await logIn(page);
  const { id, revision } = await call(page, "POST", "/api/v2/notes", { title: "Medlar", body: "one", hidden: true });
  await page.goto(`/notes/${id}`);
  await text(page).fill("mine");
  await call(page, "PATCH", `/api/v2/notes/${id}`, { from: revision, body: "theirs" });
  await page.keyboard.press("Control+s");
  await page.getByText(/changed this note/).waitFor();
  const other = await context.newPage();
  await other.goto(`/notes/${id}`);
  await hiddenBox(other).waitFor();
  const lost = await loseFirstChange(other, () => hiddenBox(other).uncheck());
  await other.route("**/api/v2/notes/*", (route) =>
    route.request().method() === "PATCH" ? route.abort() : route.continue(),
  );
  await hiddenBox(other).check();
  await text(other).fill("theirs and more");
  await pause(other);
  await other.close({ runBeforeUnload: false });
  const before = readNote(id).revision;
  await page.getByRole("link", { name: "All notes", exact: true }).click();
  await page
    .getByRole("link", { name: /Medlar/ })
    .first()
    .click();
  await offers(page).waitFor();
  await expect.poll(() => readNote(id).revision).not.toBe(before);
  await page.getByRole("button", { name: "Take the other version" }).click();
  await page.getByRole("button", { name: "Confirm" }).click();
  await page.getByText(/changed this note/).waitFor({ state: "detached" });
  await expect(call(page, "PATCH", `/api/v2/notes/${id}`, lost)).rejects.toThrow("conflict");
  expect(readNote(id)).toMatchObject({ hidden: true, body: "theirs" });
});

it("hides a note by a click during a question, although only someone else has made it visible", async () => {
  const { page } = here;
  await logIn(page);
  const letter = { title: "Letter", body: "one", hidden: true };
  const { id, revision } = await call(page, "POST", "/api/v2/notes", letter);
  await page.goto(`/notes/${id}`);
  await text(page).fill("a private text");
  await call(page, "PATCH", `/api/v2/notes/${id}`, { from: revision, hidden: false, body: "theirs" });
  await page.keyboard.press("Control+s");
  await page.getByText(/changed this note/).waitFor();
  await page.getByText("Agents may still be able to read this note.").waitFor();
  expect(await page.getByText("Save again to hide it.").count()).toBe(0); // Saving asks again, and hides nothing.
  await hiddenBox(page).uncheck();
  await hiddenBox(page).check();
  await expect.poll(() => readNote(id).hidden).toBe(true);
  await page.getByText(/changed this note/).waitFor();
});

it("hides a note at once, although a property is not finished", async () => {
  const { page } = here;
  const warning = page.getByText("Agents may still be able to read this note.");
  await logIn(page);
  const { id } = await call(page, "POST", "/api/v2/notes", { title: "Yew", properties: { height: 1 } });
  await page.goto(`/notes/${id}`);
  await page.getByLabel("height", { exact: true }).fill("1.");
  await hiddenBox(page).check();
  await page.getByText("The value of the property “height” is not finished").waitFor();
  expect(readNote(id)).toMatchObject({ hidden: true, properties: { height: 1 } });
  expect(await warning.count()).toBe(0);
  await page.getByLabel("height", { exact: true }).fill("1.5");
  await page.keyboard.press("Control+s");
  await saved(page);
  expect(readNote(id)).toMatchObject({ hidden: true, properties: { height: 1.5 } });
});

it("says that agents may still read a note as long as the server has not hidden it", async () => {
  const { page } = here;
  const warning = page.getByText("Agents may still be able to read this note.");
  here.create("Rowan", "one");
  const { id } = here.read("Rowan");
  await logIn(page, `/notes/${id}`);
  await hiddenBox(page).waitFor();
  await loseFirstChange(page, () => hiddenBox(page).check());
  await warning.waitFor();
  await page.getByText("Save again to hide it.").waitFor();
  await page.getByRole("button", { name: "Try again" }).click();
  await saved(page);
  expect(await warning.count()).toBe(0);
  expect(readNote(id).hidden).toBe(true);
});

it("names who has changed the note, and hides it during the question", async () => {
  const { page } = here;
  await typeUnsavable(page, "Hazel");
  await page.getByText("You have changed this note elsewhere").waitFor();
  await page.getByText("The other version stays in the history.").waitFor();
  await hiddenBox(page).check();
  await expect.poll(() => readNote("Hazel").hidden).toBe(true);
  await page.getByText("You have changed this note elsewhere").waitFor();
  await page.getByRole("button", { name: "Save my version" }).click();
  await saved(page);
  expect(readNote("Hazel")).toMatchObject({ hidden: true, body: "a private text" });
});

it("says that an action waits for the server", async () => {
  const { page } = here;
  await typeUnsavable(page, "Maple");
  await page.route("**/api/v2/notes/*", async (route) => {
    await new Promise((resolve) => setTimeout(resolve, 1500));
    return route.continue();
  });
  await hiddenBox(page).check(); // This is sent at once, and the answer to the question has to wait for it.
  const button = page.getByRole("button", { name: "Save my version" });
  await button.click();
  await page.getByText("Waiting for the server…").waitFor();
  expect(await button.isDisabled()).toBe(true);
  await saved(page);
  expect(here.read("Maple").body).toBe("a private text");
});

it("stays with the note that the user has opened while another one is deleted", async () => {
  const { page } = here;
  here.create("Alder", "one");
  here.create("Aspen", "two [[Alder]]");
  await logIn(page, `/notes/${here.read("Alder").id}`);
  await page.route("**/api/v2/notes/*", async (route) => {
    if (route.request().method() === "DELETE") await new Promise((resolve) => setTimeout(resolve, 1500));
    return route.continue();
  });
  await page.getByRole("button", { name: "Delete" }).click();
  await page.getByRole("button", { name: "Confirm" }).click();
  await page.waitForTimeout(300);
  await page.getByRole("link", { name: /Aspen/ }).click();
  await page.waitForTimeout(2500);
  expect(page.url()).toContain(here.read("Aspen").id);
});

it("shows a note as it is now although an earlier visit was cut short", async () => {
  const { page } = here;
  here.create("Elm", "[[Ash]]");
  here.create("Ash", "old");
  const { id } = here.read("Ash");
  await logIn(page, `/notes/${here.read("Elm").id}`);
  await text(page).waitFor();
  await page.route(`**/api/v2/notes/${id}`, async (route) => {
    await new Promise((resolve) => setTimeout(resolve, 1000));
    return route.continue();
  });
  await page.evaluate((id) => {
    history.pushState({}, "", `/notes/${id}`);
    dispatchEvent(new PopStateEvent("popstate", { state: {} }));
  }, id);
  await page.waitForTimeout(200);
  await page.getByRole("link", { name: "All notes", exact: true }).click();
  await page.waitForTimeout(1500);
  here.knoten.run(["append", "Ash", "--body", "new"]);
  await page.getByRole("link", { name: /Ash/ }).first().click();
  await expect.poll(() => text(page).innerText(), { timeout: 5000 }).toContain("new");
});

it("makes the types of a property from the value of this note, not of the one before", async () => {
  const { page } = here;
  await logIn(page);
  const one = await call(page, "POST", "/api/v2/notes", { title: "One", properties: { p: "7" } });
  const two = await call(page, "POST", "/api/v2/notes", { title: "Two", body: "[[One]]", properties: { p: 7 } });
  await page.goto(`/notes/${one.id}`);
  const type = page.getByLabel("Type: p");
  await type.selectOption("number"); // The value is 7 now, and the field remembers "7".
  await page.getByRole("link", { name: "Two" }).click();
  await page.waitForURL(`**/notes/${two.id}`);
  await page.waitForTimeout(1000);
  await type.selectOption("json");
  expect(await page.getByLabel("p", { exact: true }).inputValue()).toBe("7");
});

it("says nothing about saving on a note that was not touched", async () => {
  const { page } = here;
  here.create("Pear", "one");
  here.create("Quince", "two [[Pear]]");
  await logIn(page, `/notes/${here.read("Pear").id}`);
  await text(page).fill("one more");
  await page.keyboard.press("Control+s");
  await saved(page);
  await page.getByRole("link", { name: /Quince/ }).click();
  await expect.poll(() => text(page).innerText()).toContain("two");
  expect(await status(page)).toEqual([]);
});

it("keeps a text for the inbox that was not sent, although an older entry has the same words", async () => {
  const { page, knoten } = here;
  const total = () => JSON.parse(knoten.run(["inbox", "list", "--json"])).total;
  await logIn(page, "/inbox");
  for (const older of ["Buy wood\n\nand nails", "and nails"]) {
    await text(page).click();
    await page.keyboard.insertText(older);
    await page.keyboard.press("Control+s");
    await page.getByText("It is in the inbox.").waitFor();
  }
  const before = total();
  let isCut = true;
  await page.route("**/api/v2/inbox", (route) =>
    isCut && route.request().method() === "POST" ? route.abort() : route.continue(),
  );
  await page.keyboard.insertText("and nails");
  await page.keyboard.press("Control+s");
  await page.getByText("The server does not answer.").waitFor();
  expect(await page.getByText("It is in the inbox.").count()).toBe(0);
  expect(await text(page).innerText()).toContain("and nails");
  expect(await keptTexts(page)).toHaveLength(1);
  isCut = false;
  await page.keyboard.press("Control+s");
  await page.getByText("It is in the inbox.").waitFor();
  expect(total()).toBe(before + 1);
});

it("does not put a text into the inbox twice after a lost answer, also after a crash", async () => {
  const { page, knoten, context } = here;
  const total = () => JSON.parse(knoten.run(["inbox", "list", "--json"])).total;
  const before = total();
  await logIn(page, "/inbox");
  await page.route("**/api/v2/inbox", async (route) => {
    if (route.request().method() !== "POST") return route.continue();
    await route.fetch(); // The server does it, but its answer is lost.
    return route.abort();
  });
  await text(page).click();
  await page.keyboard.insertText("look at the oak");
  await page.keyboard.press("Control+s");
  await page.getByText("The server does not answer.").waitFor();
  await pause(page);
  await page.close({ runBeforeUnload: false });
  const later = await context.newPage();
  await later.goto("/inbox");
  await later.getByRole("button", { name: "Bring it back" }).click();
  await expect.poll(() => text(later).innerText()).toContain("look at the oak");
  await later.keyboard.press("Control+s");
  await later.getByText("It is in the inbox.").waitFor();
  expect(total()).toBe(before + 1);
  expect(await keptTexts(later)).toEqual([]);
});

it("counts at a logout what another tab could not keep, and clears its text for the inbox", async () => {
  const { page, context } = here;
  await page.addInitScript(() => {
    IDBObjectStore.prototype.put = () => {
      throw new DOMException("full", "QuotaExceededError");
    };
  });
  const questions: string[] = [];
  page.on("dialog", (dialog) => {
    questions.push(dialog.type());
    void dialog.accept();
  });
  await logIn(page, "/inbox");
  await text(page).click();
  await page.keyboard.insertText("only in this tab");
  const other = await context.newPage();
  await logOut(other);
  await page.waitForURL("**/login");
  expect(questions).toEqual([]); // The browser asks only if something is left.
});

/** A tab whose changes never arrive, and which is closed. Returns its first change. */
async function loseTab(id: string, work: (page: Page) => Promise<void>): Promise<unknown> {
  const page = await here.context.newPage();
  await page.goto(`/notes/${id}`);
  await hiddenBox(page).waitFor();
  const sent: unknown[] = [];
  await page.route("**/api/v2/notes/*", (route) => {
    if (route.request().method() !== "PATCH") return route.continue();
    sent.push(route.request().postDataJSON());
    return route.abort();
  });
  await work(page);
  await expect.poll(() => sent.length).toBeGreaterThan(0);
  await pause(page);
  await page.close({ runBeforeUnload: false });
  return sent[0];
}
const writeOldText = async (page: Page) => {
  await text(page).fill("old mine");
  await page.keyboard.press("Control+s");
};
const question = (page: Page) => page.getByText(/changed this note/);

it("asks again about a text that was brought back, after a barrier and a closed tab", async () => {
  const { page, context } = here;
  await logIn(page);
  const { id, revision } = await call(page, "POST", "/api/v2/notes", { title: "Birch", body: "one" });
  await loseTab(id, writeOldText);
  await call(page, "PATCH", `/api/v2/notes/${id}`, { from: revision, body: "theirs" });
  const first = await context.newPage();
  await first.goto(`/notes/${id}`);
  await offers(first).click();
  await question(first).waitFor();
  await loseTab(id, (tab) => hiddenBox(tab).check());
  await first.getByRole("link", { name: "All notes", exact: true }).click();
  const before = readNote(id).revision;
  await first.getByRole("link", { name: /Birch/ }).first().click();
  await question(first).waitFor();
  await expect.poll(() => readNote(id).revision).not.toBe(before);
  await pause(first);
  await first.close({ runBeforeUnload: false });
  await page.goto(`/notes/${id}`);
  await expect.poll(() => offers(page).count()).toBe(2);
  const cards = page.getByRole("alert").filter({ has: offers(page) });
  for (const card of await cards.all()) await card.getByRole("button", { name: "Show the differences" }).click();
  await cards.filter({ hasText: "old mine" }).getByRole("button", { name: "Bring it back" }).click();
  await expect.poll(() => text(page).innerText()).toBe("old mine");
  await question(page).waitFor();
  await page.keyboard.press("Control+s");
  await pause(page);
  expect(readNote(id).body).toBe("theirs");
});

it("does not count an answer that was given while a text is brought back over a slow network", async () => {
  const { page, context } = here;
  await logIn(page);
  const { id, revision } = await call(page, "POST", "/api/v2/notes", { title: "Cedar", body: "one" });
  await loseTab(id, writeOldText);
  const { revision: second } = await call(page, "PATCH", `/api/v2/notes/${id}`, { from: revision, body: "theirs" });
  await page.goto(`/notes/${id}`);
  await offers(page).waitFor();
  await page.getByLabel("Title", { exact: true }).fill("Cedar of mine");
  await call(page, "PATCH", `/api/v2/notes/${id}`, { from: second, title: "Cedar of theirs" });
  await page.keyboard.press("Control+s");
  await question(page).waitFor();
  await context.route("**/api/v2/**", async (route) => {
    await new Promise((resolve) => setTimeout(resolve, 700));
    await route.continue();
  });
  await offers(page).click();
  await page.getByRole("button", { name: "Save my version" }).click();
  await expect.poll(() => text(page).innerText(), { timeout: 10_000 }).toBe("old mine");
  await page.waitForTimeout(3000); // A save would have arrived by then.
  expect(await question(page).count()).toBe(1);
  expect(readNote(id)).toMatchObject({ title: "Cedar of theirs", body: "theirs" });
});

it("offers the last wish of a closed tab if its earlier request arrives while the page looks", async () => {
  const { page } = here;
  await logIn(page);
  const { id } = await call(page, "POST", "/api/v2/notes", { title: "Whitebeam", body: "one", hidden: true });
  const late = await loseTab(id, async (tab) => {
    await hiddenBox(tab).uncheck();
    await hiddenBox(tab).check();
  });
  const other = await here.context.newPage();
  await other.goto("/");
  let reads = 0;
  await page.route(`**/api/v2/notes/${id}`, async (route) => {
    // The page has read the note once. It reads it again before it removes the text.
    if (route.request().method() === "GET" && ++reads === 2) await call(other, "PATCH", `/api/v2/notes/${id}`, late);
    return route.continue();
  });
  await page.goto(`/notes/${id}`);
  await offers(page).click();
  await expect.poll(() => hiddenBox(page).isChecked()).toBe(true);
  await page.keyboard.press("Control+s");
  await expect.poll(() => readNote(id).hidden).toBe(true);
  await expect.poll(() => keptTexts(page)).toEqual([]);
});

/** Holds back every upload until the returned function is called. */
async function holdUploads(page: Page) {
  let end = (_isGood: boolean) => {};
  const isGood = new Promise<boolean>((resolve) => {
    end = resolve;
  });
  await page.route("**/api/v2/attachments", async (route) => ((await isGood) ? route.continue() : route.abort()));
  return end;
}
// The server keeps the first name of equal files, so other tests must not have the same content.
const leaf = { name: "leaf.txt", mimeType: "text/plain", buffer: Buffer.from("Dropped") };
/** Drops the file into the text, as from the desktop. */
const dropLeaf = async (page: Page) => {
  const data = await page.evaluateHandle(() => {
    const transfer = new DataTransfer();
    transfer.items.add(new File(["Dropped"], "leaf.txt", { type: "text/plain" }));
    return transfer;
  });
  await text(page).dispatchEvent("drop", { dataTransfer: data });
};

it("names a file whose upload fails after the user has left the note", async () => {
  const { page } = here;
  here.create("Linden", "one");
  await logIn(page, `/notes/${here.read("Linden").id}`);
  const end = await holdUploads(page);
  await page.locator("input[type=file]").setInputFiles(leaf);
  await page.getByRole("link", { name: "All notes", exact: true }).click();
  await page.waitForTimeout(300);
  end(false);
  const notice = page.getByRole("alert").filter({ hasText: "leaf.txt" });
  await notice.getByText("Linden").waitFor();
  await page.getByRole("link", { name: "Settings" }).click();
  await notice.waitFor();
  await notice.getByRole("button", { name: "OK" }).click();
  expect(await notice.count()).toBe(0);
});

it("asks before a running upload is lost, at a logout and when the page is closed", async () => {
  const { page, context } = here;
  here.create("Willow", "one");
  await logIn(page, `/notes/${here.read("Willow").id}`);
  await holdUploads(page);
  await page.locator("input[type=file]").setInputFiles(leaf);
  const other = await context.newPage();
  await other.goto("/settings");
  await other.getByRole("button", { name: "Log out" }).click();
  await other.getByRole("dialog").getByText("One file is still being uploaded.").waitFor();
  const isAsked = await page.evaluate(() => {
    const closing = new Event("beforeunload", { cancelable: true });
    dispatchEvent(closing);
    return closing.defaultPrevented;
  });
  expect(isAsked).toBe(true);
});

for (const isSameTab of [false, true]) {
  it(`ends a logout during an upload at the login, without another question (${isSameTab ? "the same" : "another"} tab)`, async () => {
    const { page, context, problems } = here;
    here.create(isSameTab ? "Spruce" : "Larch", "one");
    await logIn(page, `/notes/${here.read(isSameTab ? "Spruce" : "Larch").id}`);
    await holdUploads(page);
    await page.locator("input[type=file]").setInputFiles(leaf);
    const other = isSameTab ? page : await context.newPage();
    if (isSameTab) await page.getByRole("link", { name: "Settings" }).click();
    else await other.goto("/settings");
    await other.getByRole("button", { name: "Log out" }).click();
    await other.getByRole("dialog").getByText("One file is still being uploaded.").waitFor();
    await other.getByRole("dialog").getByRole("button", { name: "Log out" }).click();
    await Promise.all([page.waitForURL("**/login"), other.waitForURL("**/login")]);
    expect(problems.filter((problem) => problem.startsWith("dialog"))).toEqual([]);
  });
}

it("names each of several files that could not be attached, while the note is open", async () => {
  const { page } = here;
  here.create("Poplar", "one");
  await logIn(page, `/notes/${here.read("Poplar").id}`);
  let count = 0;
  await page.route("**/api/v2/attachments", (route) => (++count === 2 ? route.continue() : route.abort()));
  const files = ["first", "second", "third"].map((name) => ({
    ...leaf,
    name: `${name}.txt`,
    buffer: Buffer.from(name),
  }));
  await page.locator("input[type=file]").setInputFiles(files);
  const notices = page.getByRole("alert").filter({ hasText: "could not be attached" });
  await expect.poll(() => notices.count()).toBe(2);
  const shown = (await notices.allInnerTexts()).join(" ");
  expect(["first.txt", "second.txt", "third.txt"].filter((name) => shown.includes(name))).toEqual([
    "first.txt",
    "third.txt",
  ]);
  await expect.poll(() => text(page).innerText()).toContain("second.txt");
});

for (const isGood of [true, false]) {
  it(`${isGood ? "adds the link to" : "names"} a file that was dropped into the inbox before the user left`, async () => {
    const { page } = here;
    await logIn(page, "/inbox");
    await text(page).waitFor();
    const end = await holdUploads(page);
    await dropLeaf(page);
    await page.getByRole("link", { name: "All notes", exact: true }).click();
    await page.waitForTimeout(300);
    end(isGood);
    if (!isGood) {
      await page.getByRole("alert").filter({ hasText: "leaf.txt" }).getByText("It was for the inbox.").waitFor();
      return;
    }
    await expect.poll(() => keptTexts(page)).toHaveLength(1);
    await page.getByRole("link", { name: "Inbox", exact: true }).click();
    await expect.poll(() => text(page).innerText()).toContain("leaf.txt");
  });
}

it("sends the other tabs to the login after a logout, and none of them writes its text again", async () => {
  const { page, context } = here;
  await typeUnsavable(page, "Lime");
  await logOut(await context.newPage());
  await page.waitForURL("**/login");
  await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
  await page.close();
  const later = context.pages()[0] as Page;
  await pause(later);
  expect(await keptTexts(later)).toEqual([]);
});

it("does not wait for ever for a tab that sleeps, which forgets its text as soon as it wakes up", async () => {
  const { page, context } = here;
  await page.addInitScript(() => {
    const { addEventListener } = BroadcastChannel.prototype;
    const isAwake = new Promise<void>((resolve) => {
      (window as unknown as { wakeUp: () => void }).wakeUp = resolve;
    });
    BroadcastChannel.prototype.addEventListener = function (type: string, listener: unknown) {
      const later = (event: Event) => void isAwake.then(() => (listener as EventListener)(event));
      addEventListener.call(this, type as "message", later);
    };
  });
  await typeUnsavable(page, "Plum");
  const other = await context.newPage();
  await logOut(other);
  expect(await keptTexts(other)).toEqual([]);
  await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
  await expect.poll(() => keptTexts(other)).toHaveLength(1);
  await page.evaluate(() => (window as unknown as { wakeUp: () => void }).wakeUp());
  await page.waitForURL("**/login");
  await expect.poll(() => keptTexts(other)).toEqual([]);
});

it("does not let the sign that turns a text around reach the words beside a name", async () => {
  const { page, context } = here;
  const turned = "\u202etxt.eno";
  const closedOff = "\u2068txt.eno\u2069";
  await logIn(page);
  const { link } = await page.evaluate(async (name) => {
    const form = new FormData();
    form.set("file", new File(["Green"], `leaf ${name}`));
    return (await fetch("/api/v2/attachments", { method: "POST", body: form })).json();
  }, turned);
  const properties = { [turned]: "https://example.org/" };
  const { id } = await call(page, "POST", "/api/v2/notes", { title: `Kept ${turned}`, body: link, properties });
  await call(page, "POST", "/api/v2/notes", { title: `Back ${turned}`, body: `[[Kept ${turned}]]` });
  await page.goto(`/notes/${id}`);
  const alone = (name: string) => page.locator("aside bdi", { hasText: name });
  await alone(`leaf ${turned}`).waitFor();
  await alone(`Back ${turned}`).waitFor();
  expect(await page.locator("label bdi").innerText()).toBe(turned);
  expect(await page.getByLabel(`Type: ${closedOff}`, { exact: true }).count()).toBe(1);
  expect(await page.getByRole("link", { name: `Open the address: ${closedOff}`, exact: true }).count()).toBe(1);
  await page.getByLabel(turned, { exact: true }).fill("mine");
  await pause(page);
  await page.close();
  const later = await context.newPage();
  await later.goto("/");
  await later
    .getByRole("status")
    .locator("bdi", { hasText: `Kept ${turned}` })
    .click();
  await later.getByRole("button", { name: "Show the differences" }).click();
  await later.getByText('\\u202etxt.eno: "mine"').waitFor();
});
