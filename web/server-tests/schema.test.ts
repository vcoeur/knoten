import type { Page } from "playwright-core";
import { describe, expect, it } from "vitest";
import type { Schema, SchemaProperty } from "../src/api/documents";
import { typeNamed, typesIn, withProperty, withType } from "../src/schema/rules";

import { connectDevice } from "./device";
import { logIn, openSetting, refusal, refuse } from "./visitor";

const here = openSetting();
const schemaId = "00000000-0000-4000-8000-736368656d61";
const text: SchemaProperty = { form: "text", several: false, to: null, fixed: false };

/** Asks the server as another tab of the owner does. */
async function call<Answer>(method: string, path: string, body?: unknown): Promise<Answer> {
  const answer = await here.page.evaluate(
    async ([method, path, body]) => {
      const headers = { "Content-Type": "application/json" };
      const response = await fetch(`/api/v2/${path}`, { method, ...(body && { headers, body }) });
      return { isGood: response.ok, document: await response.json() };
    },
    [method, path, body === undefined ? "" : JSON.stringify(body)] as const,
  );
  if (!answer.isGood) throw new Error(JSON.stringify(answer.document));
  return answer.document;
}
const schema = () => call<Schema>("GET", "schema");
const change = async (make: (schema: Schema) => Schema) => {
  const now = await schema();
  await call("PUT", "schema", { from: now.revision, schema: make(now) });
};
const create = (title: string, kind: string, properties: object) =>
  call<{ id: string }>("POST", "notes", { title, kind, properties });
const note = async (title: string) => {
  const { id } = here.read(title);
  return call<{ kind: string; properties: Record<string, unknown>; body: string }>("GET", `notes/${id}`);
};
const addType = (kind: string, type: string, requires: string[] = [], suggests: string[] = []) =>
  change((now) => withType(now, null, { kind, type, meant_for: "", requires, suggests, notes: null }));
const addProperty = (name: string, property: Partial<SchemaProperty> = {}) =>
  change((now) => withProperty(now, null, name, { ...text, ...property }));

const dialog = () => here.page.getByRole("dialog");
const button = (name: string, place: Pick<Page, "getByRole"> = here.page) =>
  place.getByRole("button", { name, exact: true });
const field = (name: string, place: Pick<Page, "getByLabel"> = here.page) => place.getByLabel(name, { exact: true });
const choose = async (list: string, name: string) => {
  await field(`Add to “${list}”`, dialog()).selectOption(name);
  await dialog().getByRole("group", { name: list }).getByRole("button", { name: "Add" }).click();
};
const save = () => button("Save", dialog()).click();
const isClosed = () => dialog().waitFor({ state: "detached" });
const savedNote = () => here.page.getByText("Saved", { exact: true }).waitFor();

describe("the page of the schema", () => {
  it("tells which notes get a problem before a type is saved, and brings an older version back", async () => {
    const { page } = here;
    await logIn(page);
    await addProperty("isbn");
    await addType("source", "atlas", [], ["isbn"]);
    await create("World map", "source", { type: "atlas" });
    await create("Sea map", "source", { type: "atlas", isbn: "1" });
    await page.goto("/schema");
    await page.getByRole("link", { name: /atlas.*isbn.*2 notes/s }).click();
    expect(await button("Save", dialog()).isDisabled()).toBe(true);
    await button("Remove isbn", dialog()).click();
    await choose("Requires", "isbn");
    await dialog().getByText("1 note would get a problem.").waitFor();
    await dialog().getByText("Show them").click();
    await dialog().getByRole("link", { name: "World map" }).waitFor();
    expect(await dialog().getByText("Sea map").count()).toBe(0);
    await save();
    await isClosed();
    await page.getByText("“atlas” is saved.").waitFor();
    expect(typeNamed(await schema(), "atlas")?.requires).toEqual(["isbn"]);

    await page.getByRole("link", { name: "To repair" }).click();
    await page.getByRole("link", { name: /World map/ }).waitFor();
    await page.getByText("This is required, and missing.").waitFor();

    await page.goto("/schema/history");
    await page.getByRole("navigation", { name: "History" }).getByRole("link").nth(1).click();
    await button("Go back to this version").click();
    await button("Confirm").click();
    await page.getByText("The schema has the content of the earlier version now.").waitFor();
    expect(typeNamed(await schema(), "atlas")).toMatchObject({ requires: [], suggests: ["isbn"] });
    await page.goto("/problems");
    await page.getByText("Every note fits the schema.").waitFor();
  });

  it("adds, renames and removes a property and a type, and every note follows a new name", async () => {
    const { page } = here;
    await logIn(page);
    await page.goto("/schema?new=property");
    await field("Name", dialog()).fill("authors");
    await dialog().getByText("This name is taken already.").waitFor();
    await field("Name", dialog()).fill("leads to");
    await field("Holds", dialog()).selectOption("link");
    await field("Leads to", dialog()).selectOption("entity");
    await choose("Leads to", "topic");
    await save();
    await isClosed();
    expect((await schema()).properties["leads to"]).toEqual({
      form: "link",
      several: false,
      to: { kind: "entity", types: ["topic"] },
      fixed: false,
    });
    await page.getByRole("link", { name: "New type" }).click();
    await field("Name", dialog()).fill("trail");
    await field("Kind", dialog()).selectOption("entity");
    await field("Meant for", dialog()).fill("A way to walk");
    await choose("Suggests", "leads to");
    await save();
    await isClosed();
    await create("River path", "entity", { type: "trail", "leads to": "[[Nowhere]]" });

    await page.goto("/schema?property=leads+to");
    await dialog().getByText("These types name it, so it cannot be removed:").waitFor();
    expect(await button("Remove the property", dialog()).count()).toBe(0);
    await field("Name", dialog()).fill("ends at");
    await save();
    await isClosed();
    await page.getByRole("link", { name: /trail/ }).first().click();
    await field("Name", dialog()).fill("path");
    await save();
    await isClosed();
    expect((await note("River path")).properties).toEqual({ type: "path", "ends at": "[[Nowhere]]" });

    await page.getByRole("link", { name: /path/ }).first().click();
    await dialog().getByText("1 note has this type.").waitFor();
    expect(await button("Remove the type", dialog()).count()).toBe(0);
    here.knoten.run(["delete", "River path"]);
    await page.goto("/schema?type=path");
    // A note gets the type after the page has counted them: the server refuses.
    await button("Remove the type", dialog()).waitFor();
    const { id } = await create("Forest path", "entity", { type: "path" });
    await button("Remove the type", dialog()).click();
    await button("Confirm", dialog()).click();
    await dialog().getByText("Notes have this type.").waitFor();
    here.knoten.run(["delete", id]);
    await button("Remove the type", dialog()).click();
    await button("Confirm", dialog()).click();
    await isClosed();
    await page.getByText("“path” is removed from the schema.").waitFor();
    expect(typeNamed(await schema(), "path")).toBeUndefined();
  });

  it("loses nothing that was typed when another tab changes the same type", async () => {
    const { page } = here;
    await logIn(page);
    await addType("entity", "tool");
    await page.goto("/schema?type=tool");
    await field("Meant for", dialog()).fill("What I work with");
    await change((now) =>
      withType(now, "tool", { ...typeNamed(now, "tool"), meant_for: "Theirs", suggests: ["rating"] } as never),
    );
    await save();
    await dialog().getByText("The schema was changed elsewhere in the meantime.").waitFor();
    await dialog().getByText("What you edit was changed too.").waitFor();
    expect(await field("Meant for", dialog()).inputValue()).toBe("What I work with");
    expect(typeNamed(await schema(), "tool")?.meant_for).toBe("Theirs");
    await button("Take the other version", dialog()).click();
    expect(await field("Meant for", dialog()).inputValue()).toBe("Theirs");
    await field("Meant for", dialog()).fill("Both");
    await save();
    await isClosed();
    expect(typeNamed(await schema(), "tool")).toMatchObject({ meant_for: "Both", suggests: ["rating"] });
  });

  it("keeps the change of another tab to another type, and adds again what was removed there", async () => {
    const { page } = here;
    await logIn(page);
    await addType("entity", "engine");
    await page.goto("/schema?type=engine");
    await field("Meant for", dialog()).fill("It moves");
    await addType("entity", "wheel");
    await save();
    await isClosed();
    expect(typeNamed(await schema(), "engine")?.meant_for).toBe("It moves");
    await page.goto("/schema?type=engine");
    await field("Meant for", dialog()).fill("It moves things");
    await dialog().getByText("Every note stays as it should be.").waitFor();
    await call("PUT", "schema", await withoutEngine());
    await save();
    await dialog().getByText("What you edit was removed or renamed there.").waitFor();
    await save();
    await isClosed();
    const now = await schema();
    expect([typeNamed(now, "engine")?.meant_for, typeNamed(now, "wheel")?.type]).toEqual(["It moves things", "wheel"]);
  });

  it("keeps the focus where it was, in the list after Add and in the window after a refusal", async () => {
    const { page } = here;
    await logIn(page);
    await page.goto("/schema?type=topic");
    const list = field("Add to “Requires”", dialog());
    await list.selectOption("rating");
    await dialog().getByRole("group", { name: "Requires" }).getByRole("button", { name: "Add" }).press("Enter");
    await button("Remove rating", dialog()).waitFor();
    expect(await list.evaluate((element) => element === document.activeElement)).toBe(true);
    await refuse(page, "PUT", "**/api/v2/schema");
    await page.waitForFunction(() => !document.querySelector<HTMLButtonElement>("dialog [type=submit]")?.disabled);
    await button("Save", dialog()).press("Enter");
    await dialog().getByText(refusal).waitFor();
    await page.waitForFunction(() => document.activeElement?.textContent === "Save");
  });

  it("does not close by a click in its border, nor beside it once something is typed", async () => {
    const { page } = here;
    await logIn(page);
    await page.goto("/schema?type=idea");
    await dialog().waitFor();
    expect(await field("Name", dialog()).evaluate((element) => element === document.activeElement)).toBe(true);
    const { x, y } = (await dialog().boundingBox()) ?? { x: 0, y: 0 };
    await page.mouse.click(x + 8, y + 60);
    expect(await dialog().count()).toBe(1);
    await field("Meant for", dialog()).fill("Typed with care");
    await page.mouse.click(x - 20, y + 60);
    expect(await field("Meant for", dialog()).inputValue()).toBe("Typed with care");
    await field("Meant for", dialog()).press("Escape");
    await isClosed();
    await page.goto("/schema?type=idea");
    await dialog().waitFor();
    await page.mouse.click(x - 20, y + 60);
    await isClosed();
  });

  async function withoutEngine() {
    const now = await schema();
    const kinds = now.kinds.map((kind) => ({ ...kind, types: kind.types.filter(({ type }) => type !== "engine") }));
    return { from: now.revision, schema: { ...now, kinds } };
  }

  it("shows nothing without a login, and keeps what is typed when the login ends", async () => {
    const { page } = here;
    await page.goto("/schema");
    await field("Password").waitFor();
    expect(await page.getByText("article").count()).toBe(0);
    await logIn(page);
    await page.goto("/schema?type=idea");
    await field("Meant for", dialog()).fill("One thought");
    await dialog().getByText("Every note stays as it should be.").waitFor();
    await here.context.clearCookies();
    await save();
    await field("Password").fill("a long invented password");
    await button("Log in").click();
    await field("Password").waitFor({ state: "detached" });
    await page.getByText("“idea” is saved.").waitFor();
    expect(typeNamed(await schema(), "idea")?.meant_for).toBe("One thought");
  });

  it("says when the server refuses, and keeps the window", async () => {
    const { page } = here;
    await logIn(page);
    await page.goto("/schema?type=draft");
    await refuse(page, "PUT", "**/api/v2/schema");
    await field("Meant for", dialog()).fill("Later");
    await dialog().getByText("Every note stays as it should be.").waitFor();
    await save();
    await dialog().getByText(refusal).waitFor();
    expect(await field("Meant for", dialog()).inputValue()).toBe("Later");
  });

  it("shows hostile names as they are", async () => {
    const { page } = here;
    await logIn(page);
    const names = ["<img src=x onerror=alert(1)>", "constructor", "a=b&c#d ?/%", "\u05d0\u05d1 x", "n".repeat(200)];
    for (const name of names) {
      await addProperty(name);
      await addType("entity", name, [], [name]);
    }
    for (const name of names) {
      await page.goto(`/schema?${new URLSearchParams({ type: name })}`);
      expect(await field("Name", dialog()).inputValue()).toBe(name);
      await create(`note of ${name.slice(0, 20).replaceAll(/[[\]|#]/g, "")}`, "entity", { type: name, [name]: "here" });
      await page.goto(`/notes?${new URLSearchParams({ type: name, property: `${name.replaceAll("=", "")}=here` })}`);
      await page.getByText(/^\d+ notes?$/).waitFor();
      await page.goto(`/schema?${new URLSearchParams({ property: name })}`);
      await dialog().getByRole("link").first().waitFor();
    }
    await page.goto("/schema");
    await page
      .getByRole("link", { name: /constructor/ })
      .first()
      .waitFor();
    expect(await page.locator("main img").count()).toBe(0);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    await page.setViewportSize({ width: 360, height: 740 });
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    expect(here.problems.filter((problem) => !problem.includes("404"))).toEqual([]);
  });
});

describe("a conflict of the schema", () => {
  it("takes over single entries of the other version, and then goes away", async () => {
    const { page } = here;
    await logIn(page);
    await addProperty("colour");
    const other = await asOfDevice((now) => {
      const both = withType(now, null, {
        ...{ kind: "entity", type: "plant", meant_for: "It grows", requires: [], suggests: ["colour"], notes: null },
      });
      return withProperty(both, "colour", "colour", { ...text, several: true });
    });
    const device = await connectDevice(page, here.knoten.url, "phone");
    await device.sendConflict(schemaId, { title: "Schema", body: "", kind: "schema", properties: other });
    await page.goto("/conflicts");
    await page.getByText("Two devices have changed the schema.").waitFor();
    expect(await page.getByText("removed for good").count()).toBe(0);
    await page
      .getByRole("link", { name: /Compare|Schema/ })
      .first()
      .click();
    const plant = page.getByRole("group", { name: "Type “plant”" });
    await plant.getByText("It grows").waitFor();
    expect(await plant.getByRole("radio", { name: /Take over/ }).isChecked()).toBe(true);
    await page.getByText("Every note stays as it should be.").waitFor();
    await change((now) => ({ ...now, today: null }));
    await button("Take over 1 entry").click();
    await page.getByText("The schema was changed in the meantime.").waitFor();
    expect(await plant.getByRole("radio", { name: /Take over/ }).isChecked()).toBe(true);
    await button("Take over 1 entry").click();
    await page.getByText("The conflict is settled.").waitFor();
    await button("Today").waitFor({ state: "detached" });
    const now = await schema();
    expect([typeNamed(now, "plant")?.meant_for, now.properties.colour?.several]).toEqual(["It grows", false]);
    expect((await call<{ total: number }>("GET", "conflicts")).total).toBe(0);
    await change((now) => ({ ...now, today: "journal" }));
  });

  /** The schema with a change, as the note of the schema keeps it: each type and each property is a property of that note. */
  async function asOfDevice(make: (schema: Schema) => Schema): Promise<string> {
    const changed = make(await schema());
    const some = (names: string[]) => (names.length > 0 ? names : undefined);
    const entries = [
      ...Object.entries(changed.properties).flatMap(([name, { form, several, to, fixed }]) =>
        fixed
          ? []
          : [
              [
                `property ${name}`,
                { form, several: several || undefined, to: to ? { ...to, types: some(to.types) } : undefined },
              ],
            ],
      ),
      ...typesIn(changed).map(({ type, kind, meant_for, requires, suggests }) => [
        `type ${type}`,
        { kind, meant_for: meant_for || undefined, requires: some(requires), suggests: some(suggests) },
      ]),
      ["today", changed.today],
    ] as [string, unknown][];
    return JSON.stringify(Object.fromEntries(entries.sort(([one], [other]) => (one < other ? -1 : 1))));
  }
});

describe("the window for a new note", () => {
  it("asks for what the type requires, and makes an author on the way", async () => {
    const { page } = here;
    await logIn(page, "/notes");
    await page.getByRole("searchbox").fill("Trees of the north");
    await page.getByRole("button", { name: "Create Trees of the north" }).click();
    expect(await field("Title", dialog()).inputValue()).toBe("Trees of the north");
    expect(await button("Create", dialog()).isDisabled()).toBe(true);
    await field("Kind", dialog()).selectOption("source");
    await field("Type", dialog()).selectOption("book");
    await dialog().getByText("Still missing: authors.").waitFor();
    await dialog().getByRole("combobox", { name: "Another entry" }).fill("Ines Alder");
    await dialog().getByRole("option", { name: "Create with the type person: Ines Alder" }).waitFor();
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("Enter");
    await dialog().getByText("The note “Ines Alder” is created.").waitFor();
    await button("Create", dialog()).click();
    await page.locator(".cm-content:focus").waitFor();
    expect(await note("Trees of the north")).toMatchObject({
      kind: "source",
      properties: { type: "book", authors: ["[[Ines Alder]]"] },
    });
    expect(await note("Ines Alder")).toMatchObject({ kind: "entity", properties: { type: "person" } });
  });

  it("takes a title alone into the inbox", async () => {
    const { page } = here;
    await logIn(page);
    await button("New note").click();
    await field("Title", dialog()).fill("Only a thought");
    await button("Put in the inbox", dialog()).click();
    await page.locator(".cm-content:focus").waitFor();
    expect((await note("Only a thought")).kind).toBe("inbox");
  });

  it.each([
    ["source", "book", "A second book", "Nobody yet"],
    ["literature", "", "A second claim", "Old film of mine"],
  ])("makes a %s with the first click while the list of notes is open", async (kind, type, title, text) => {
    const { page } = here;
    await logIn(page);
    if (kind === "literature") await create(text, "source", { type: "web", url: "https://example.org" });
    await button("New note").click();
    await dialog().waitFor();
    await page.keyboard.type(title); // The first field has the focus.
    await field("Kind", dialog()).selectOption(kind);
    if (type !== "") await field("Type", dialog()).selectOption(type);
    await dialog().getByRole("combobox").last().click();
    await page.keyboard.type(text);
    await dialog().getByRole("option", { name: text }).first().waitFor();
    const { x, y, width, height } = (await button("Create", dialog()).boundingBox()) as never;
    await page.mouse.click(x + width / 2, y + height / 2, { delay: 300 });
    await page.locator(".cm-content:focus").waitFor();
    expect((await note(title)).kind).toBe(kind);
  });

  it("opens a second time for a source that is not there yet, and then links it", async () => {
    const { page } = here;
    await logIn(page);
    await button("New note").click();
    await field("Title", dialog()).fill("What moss needs");
    await field("Kind", dialog()).selectOption("literature");
    await field("source", dialog()).fill("All about moss");
    await dialog().getByRole("option", { name: "Create, and fill in what it requires: All about moss" }).click();
    const above = dialog().last();
    await field("Type", above).selectOption("web");
    await field("url", above).fill("https://example.org/moss");
    await button("Create", above).click();
    await page.waitForFunction(() => document.querySelectorAll("dialog").length === 1);
    expect(await field("source", dialog()).inputValue()).toBe("All about moss");
    await button("Create", dialog()).click();
    await page.locator(".cm-content:focus").waitFor();
    expect((await note("What moss needs")).properties).toMatchObject({ source: "[[All about moss]]" });
    expect(await note("All about moss")).toMatchObject({ kind: "source", properties: { type: "web" } });
  });

  it("closes only its list of notes with Escape, and then itself", async () => {
    const { page } = here;
    await logIn(page);
    await create("Lena Birch", "entity", { type: "person" });
    await button("New note").click();
    await field("Kind", dialog()).selectOption("source");
    await field("Type", dialog()).selectOption("book");
    await dialog().getByRole("combobox", { name: "Another entry" }).click();
    await page.getByRole("option", { name: /Lena Birch/ }).waitFor();
    await page.keyboard.press("Escape");
    await page.getByRole("listbox").waitFor({ state: "detached" });
    await dialog().waitFor();
    await page.keyboard.press("Escape");
    await isClosed();
  });

  it("does not open a note that has the title already if more than a title was entered", async () => {
    const { page } = here;
    await logIn(page);
    await create("Taken title", "note", { type: "idea" });
    await button("New note").click();
    await field("Title", dialog()).fill("Taken title");
    await field("Kind", dialog()).selectOption("source");
    await field("Type", dialog()).selectOption("web");
    await field("url", dialog()).fill("https://example.org");
    await button("Create", dialog()).click();
    await dialog().getByRole("link", { name: "Show the other note" }).waitFor();
    expect(await field("url", dialog()).inputValue()).toBe("https://example.org");
  });
});

describe("Today", () => {
  const day = () => here.page.evaluate(() => new Date().toLocaleDateString("sv"));

  it("asks for what its type requires besides the date, and is not there without a type", async () => {
    const { page } = here;
    await logIn(page);
    const requireMore = (requires: string[]) =>
      change((now) => withType(now, "journal", { ...typeNamed(now, "journal"), requires } as never));
    await requireMore(["date", "rating"]);
    await button("Today").click();
    await dialog().getByText("A note of the type “journal” needs more than its date.").waitFor();
    const title = await day();
    expect(await field("Title", dialog()).inputValue()).toBe(title);
    expect(await field("date", dialog()).inputValue()).toBe(title);
    await field("rating", dialog()).fill("four");
    await dialog().getByText("This is not a number.").waitFor();
    await field("rating", dialog()).fill("4");
    await button("Create", dialog()).click();
    await page.waitForURL("**/notes/*");
    expect(await note(title)).toMatchObject({ kind: "note", properties: { type: "journal", date: title, rating: 4 } });
    await page.goto("/");
    await button("Today").click();
    await page.waitForURL(`**/notes/${here.read(title).id}*`);
    await requireMore(["date"]);

    await page.goto("/schema");
    await field("Type of the note of the day").selectOption("");
    await page.getByText("The type of the note of the day is saved.").waitFor();
    await button("Today").waitFor({ state: "detached" });
    expect((await schema()).today).toBeNull();
    await field("Type of the note of the day").selectOption("journal");
    await button("Today").waitFor();
  });
});

describe("the properties of a note", () => {
  it("have the fields of their forms, and a refused save tells the reason beside the field", async () => {
    const { page } = here;
    await logIn(page);
    await create("Karl Ash", "entity", { type: "topic" });
    await create("Old film", "source", { type: "media", url: "https://example.org/film", odd: { a: 1 } });
    await page.goto(`/notes/${here.read("Old film").id}`);
    await field("date").fill("May");
    await page.getByText("This is not a date. Write it as").waitFor();
    await field("date").fill("2023-05");
    await page.getByRole("combobox", { name: "Another entry" }).fill("Karl Ash");
    await page.keyboard.press("Control+s");
    await page
      .getByText("This leads to a note of another type. Allowed is: entity: person, organization.")
      .last()
      .waitFor();
    await page.getByRole("combobox", { name: "authors, entry 1" }).fill("Somebody new");
    await page.keyboard.press("Control+s");
    await savedNote();
    expect((await note("Old film")).properties).toEqual({
      type: "media",
      url: "https://example.org/film",
      odd: { a: 1 },
      date: "2023-05",
      authors: ["[[Somebody new]]"],
    });
    await field("Type").selectOption("book");
    await button("Remove authors, entry 1").click();
    await page.getByText("This is required, and missing.").first().waitFor();
    await page.locator(".cm-content").fill("Typed in the meantime");
    await page.keyboard.press("Control+s");
    await button("Put in the inbox").click();
    await savedNote();
    expect(await note("Old film")).toMatchObject({ kind: "inbox", body: "Typed in the meantime" });
  });

  it("can be edited in a note that has a problem already", async () => {
    const { page } = here;
    await logIn(page);
    await addType("entity", "bird");
    await create("Blackbird", "entity", { type: "bird" });
    await addProperty("song");
    await change((now) => withType(now, "bird", { ...typeNamed(now, "bird"), requires: ["song"] } as never));
    await page.goto(`/notes/${here.read("Blackbird").id}`);
    await page.getByText("This is required, and missing.").waitFor();
    await page.locator(".cm-content").fill("It sings.");
    await page.keyboard.press("Control+s");
    await savedNote();
    expect((await note("Blackbird")).body).toBe("It sings.");
  });

  it("have a year that is a number as a text after the next save", async () => {
    const { page } = here;
    await logIn(page);
    await create("Old diary", "note", { type: "idea", year: 1999 });
    await addProperty("year", { form: "date" });
    await page.goto(`/notes/${here.read("Old diary").id}`);
    await page.getByText("This date is stored as a number.").waitFor();
    await page.locator(".cm-content").fill("Found in the attic.");
    await page.keyboard.press("Control+s");
    await savedNote();
    expect(await note("Old diary")).toMatchObject({ body: "Found in the attic.", properties: { year: "1999" } });
    expect(await page.getByText("This date is stored as a number.").count()).toBe(0);
  });

  it("take a file", async () => {
    const { page } = here;
    await logIn(page);
    await create("Report", "source", { type: "book", authors: ["[[Nobody]]"] });
    await page.goto(`/notes/${here.read("Report").id}`);
    const choosing = page.waitForEvent("filechooser");
    await page.getByRole("button", { name: "Attach a file: files" }).click();
    await (await choosing).setFiles({ name: "leaf.txt", mimeType: "text/plain", buffer: Buffer.from("green") });
    await page.getByRole("link", { name: "leaf.txt" }).first().waitFor();
    await page.keyboard.press("Control+s");
    await savedNote();
    expect((await note("Report")).properties.files).toEqual([expect.stringMatching(/^attachment:[0-9a-f]{64}$/)]);
  });
});

it("filters the list by type and property, and keeps both in the address", async () => {
  const { page } = here;
  await logIn(page);
  await create("Maple", "entity", { type: "thing", rating: 5 });
  await create("Cedar", "entity", { type: "thing", rating: 3 });
  await page.goto("/notes");
  await button("Filters").click();
  await field("Type").selectOption("thing");
  await page.waitForURL("**type=thing*");
  await field("Property").fill("rating");
  await field("Value").fill("5");
  await page.keyboard.press("Enter");
  await page.getByText("1 note", { exact: true }).waitFor();
  await page.getByRole("link", { name: /Maple/ }).waitFor();
  await page.reload();
  await page.getByText("1 note", { exact: true }).waitFor();
  await button("Remove rating=5").click();
  await page.getByRole("link", { name: /Cedar/ }).waitFor();
  await page.getByRole("button", { name: /^source \d/ }).click();
  await page.waitForURL(
    (address) => !address.searchParams.has("type") && address.searchParams.get("kind") === "source",
  );
  await page.goto("/?type=thing");
  await page.waitForURL("**/notes?type=thing");
});

it("comes back to the place in a list, in the notes to repair and in all notes", async () => {
  const { page } = here;
  await logIn(page);
  await addType("entity", "stone");
  for (let number = 1; number <= 24; number++) await create(`Stone ${number}`, "entity", { type: "stone" });
  await addProperty("weight");
  await change((now) => withType(now, "stone", { ...typeNamed(now, "stone"), requires: ["weight"] } as never));
  for (const address of ["/problems", "/notes"]) {
    await page.goto(address);
    const row = page.getByRole("main").getByRole("link", { name: /^Stone 9/ });
    await row.scrollIntoViewIfNeeded();
    await page.evaluate(() => window.scrollBy(0, 40));
    const place = await page.evaluate(() => window.scrollY);
    expect(place).toBeGreaterThan(100);
    await row.click();
    await page.locator(".cm-content").waitFor();
    await page.goBack();
    await row.waitFor();
    await page.waitForFunction((place) => Math.abs(window.scrollY - place) < 2, place);
  }
});
