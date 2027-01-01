// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { createMemoryRouter, RouterProvider } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, api } from "../api/client";
import type { NoteSummary, SavedNote, Schema } from "../api/documents";
import { typeNamed, withType } from "../schema/rules";
import { testSchema } from "../schema/testing/schema";
import { keepSchema } from "../schema/useSchema";
import { en } from "../texts/en";

vi.hoisted(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  Object.assign(window, { matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }) });
});

import { NewNoteWindow } from "./NewNoteWindow";

const summary = (title: string, kind = "entity"): NoteSummary => ({
  ...{ id: title.toLowerCase().replaceAll(" ", "-"), title, kind, hidden: false, created: "", updated: "" },
  deleted: null,
});
const page = (...notes: NoteSummary[]) => ({
  data: notes.map((note) => ({ ...note, excerpt: "" })),
  total: notes.length,
});
const loaded = (title: string, kind: string, type: string) => ({
  ...{ summary: summary(title, kind), revision: "R1" },
  content: { title, kind, body: "", aliases: [], hidden: false, properties: [["type", JSON.stringify(type)]] as never },
});

let root: Root;
let place: HTMLElement;
let schema: Schema;
const onClose = vi.fn();

beforeEach(() => {
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true;
  };
  HTMLDialogElement.prototype.close = function () {
    this.open = false;
  };
  onClose.mockReset();
  schema = testSchema();
  keepSchema(null);
  vi.spyOn(api, "schema").mockImplementation(async () => schema);
  vi.spyOn(api, "list").mockResolvedValue(page());
  vi.spyOn(api, "search").mockResolvedValue(page());
  vi.spyOn(api, "create").mockResolvedValue({ id: "new" } as SavedNote);
  place = document.body.appendChild(document.createElement("div"));
  root = createRoot(place);
});
afterEach(() => {
  act(() => root.unmount());
  place.remove();
  vi.restoreAllMocks();
});

async function open() {
  const router = createMemoryRouter([
    { path: "/", element: <NewNoteWindow onClose={onClose} /> },
    { path: "/notes/:id", element: <p>A note</p> },
  ]);
  await act(async () => root.render(<RouterProvider router={router} />));
  return router;
}
const dialogs = () => [...place.querySelectorAll("dialog")];
const dialog = () => dialogs().at(-1) as HTMLDialogElement;
const button = (name: string) => [...dialog().querySelectorAll("button")].find((one) => one.textContent === name);
const click = (name: string) => act(async () => button(name)?.click());
const field = (label: string) =>
  [...dialog().querySelectorAll("label")].find((one) => one.textContent === label)?.control as HTMLInputElement | null;
const enter = (input: HTMLInputElement | HTMLSelectElement | null | undefined, value: string) =>
  act(async () => {
    const isList = input instanceof HTMLSelectElement;
    const { prototype } = isList ? HTMLSelectElement : HTMLInputElement;
    input?.focus();
    Object.getOwnPropertyDescriptor(prototype, "value")?.set?.call(input, value);
    input?.dispatchEvent(new Event(isList ? "change" : "input", { bubbles: true }));
  });
const startWith = async (title: string, kind: string, type: string) => {
  await enter(field(en.note.title), title);
  await enter(field(en.note.kind), kind);
  if (type !== "") await enter(field(en.note.type), type);
};
const links = () => [...dialog().querySelectorAll<HTMLInputElement>("input[role=combobox]")];
const rows = () => [...dialog().querySelectorAll<HTMLElement>("[role=option]")];
/** Longer than the field of a link waits for the user to stop typing. */
const pause = () => act(() => new Promise((done) => setTimeout(done, 200)));
const mouse = (type: string, target: Element | null | undefined, at = 0) =>
  act(async () => {
    target?.dispatchEvent(new MouseEvent(type, { bubbles: true, cancelable: true, clientX: at, clientY: at }));
  });
const press = (key: string) =>
  act(async () => {
    document.activeElement?.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true }));
  });

describe("what is typed", () => {
  it("is not lost by a click beside the window or in its border", async () => {
    await open();
    await mouse("mousedown", dialog(), 0); // In jsdom everything is at 0: this is the border.
    expect(onClose).not.toHaveBeenCalled();
    await mouse("mousedown", dialog(), 5);
    expect(onClose).toHaveBeenCalledTimes(1);
    await mouse("mouseup", dialog(), 5);
    onClose.mockReset();
    await enter(field(en.note.title), "Typed");
    await mouse("mousedown", dialog(), 5);
    await mouse("mouseup", dialog(), 5);
    expect(onClose).not.toHaveBeenCalled();
    await click(en.common.cancel);
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("stays in its list when a tab is pasted", async () => {
    await open();
    await startWith("Trees", "source", "book");
    await enter(links().at(-1), "Ines Alder");
    await enter(links().at(-1), "Lena\tBirch");
    await enter(links().at(-1), "Otto Elm");
    expect(links().map(({ value }) => value)).toEqual(["Ines Alder", "Lena Birch", "Otto Elm", ""]);
    await click(en.note.create);
    expect(vi.mocked(api.create).mock.calls[0][0].properties).toEqual([
      ["type", '"book"'],
      ["authors", '["[[Ines Alder]]","[[Lena Birch]]","[[Otto Elm]]"]'],
    ]);
  });

  it("stays when the schema allows only one value since", async () => {
    await open();
    await startWith("Trees", "source", "book");
    await enter(links().at(-1), "Ines Alder");
    await enter(links().at(-1), "Karl Ash");
    const { authors } = schema.properties;
    await act(async () =>
      keepSchema({ ...schema, properties: { ...schema.properties, authors: { ...authors, several: false } } }),
    );
    expect(links().map(({ value }) => value)).toEqual(["Ines Alder", "Karl Ash", ""]);
    expect(dialog().textContent).toContain(en.problems.reasons.several_values);
    expect(button(en.note.create)?.disabled).toBe(true);
  });
});

it("waits for every file before it makes the note", async () => {
  schema = withType(schema, "web", { ...typeNamed(schema, "web"), requires: ["files"] } as never);
  const ends: (() => void)[] = [];
  vi.spyOn(api, "upload").mockImplementation(
    ({ name }) => new Promise((done) => ends.push(() => done({ hash: name.repeat(64) } as never))),
  );
  vi.spyOn(api, "attachment").mockResolvedValue(null);
  await open();
  await startWith("Two files", "source", "web");
  const input = dialog().querySelector("input[type=file]") as HTMLInputElement;
  Object.defineProperty(input, "files", { value: [new File(["a"], "a"), new File(["b"], "b")], configurable: true });
  await act(async () => void input.dispatchEvent(new Event("change", { bubbles: true })));
  const areDisabled = () => [en.note.create, en.note.toInbox].map((name) => button(name)?.disabled);
  expect(areDisabled()).toEqual([true, true]);
  expect(dialog().textContent).toContain(en.note.uploading);
  await act(async () => ends[0]?.());
  expect(areDisabled()).toEqual([true, true]);
  await act(async () => ends[1]?.());
  expect(areDisabled()).toEqual([false, false]);
  await click(en.note.create);
  expect(vi.mocked(api.create).mock.calls[0][0].properties).toContainEqual([
    "files",
    `["attachment:${"a".repeat(64)}","attachment:${"b".repeat(64)}"]`,
  ]);
});

describe("the list below a field", () => {
  it("stays until the click on a button has ended, also if an answer comes meanwhile", async () => {
    await open();
    await startWith("Trees", "source", "book");
    await enter(links().at(-1), "Ines");
    await pause();
    const shown = rows().map(({ textContent }) => textContent);
    expect(shown).not.toEqual([]);
    const create = button(en.note.create);
    await mouse("mousedown", create);
    act(() => create?.focus());
    expect(rows().map(({ textContent }) => textContent)).toEqual(shown);
    act(() => {
      create?.dispatchEvent(new MouseEvent("mouseup", { bubbles: true }));
      expect(rows()).toHaveLength(shown.length); // The click comes now.
    });
    await pause();
    expect(rows()).toEqual([]);
  });

  it("keeps an entry that was emptied until the click has ended", async () => {
    await open();
    await startWith("Trees", "source", "book");
    await enter(links().at(-1), "Ines Alder");
    await enter(links().at(-1), "Karl Ash");
    await enter(links()[0], "");
    const create = button(en.note.create);
    await mouse("mousedown", create);
    act(() => create?.focus());
    expect(links()).toHaveLength(3);
    await mouse("mouseup", create);
    await pause();
    expect(links().map(({ value }) => value)).toEqual(["Karl Ash", ""]);
  });

  it("keeps the marked row when a later answer has others", async () => {
    vi.mocked(api.list).mockResolvedValue(page(summary("Ines Alder"), summary("Karl Ash")));
    let answer = (_: ReturnType<typeof page>) => {};
    vi.mocked(api.search).mockImplementation(() => new Promise((done) => (answer = done)));
    await open();
    await startWith("Trees", "source", "book");
    act(() => links().at(-1)?.focus());
    await pause();
    await enter(links().at(-1), "Karl");
    await pause();
    await press("ArrowDown");
    await press("ArrowDown");
    expect(dialog().querySelector("[aria-selected=true]")?.textContent).toContain("Karl Ash");
    await act(async () => answer(page(summary("Karl Ash"), summary("Karl Alder"))));
    expect(dialog().querySelector("[aria-selected=true]")?.textContent).toContain("Karl Ash");
    await press("Enter");
    expect(links()[0]?.value).toBe("Karl Ash");
  });
});

describe("a link to a note that needs more than a title", () => {
  it("has a window of its own for that note, above this one", async () => {
    const router = await open();
    await startWith("A claim", "literature", "");
    await enter(links()[0], "Book of trees");
    await pause();
    const row = rows().find(({ textContent }) => textContent?.startsWith(en.properties.createWithMore));
    await act(async () => row?.click());
    expect(dialogs()).toHaveLength(2);
    expect(field(en.note.title)?.value).toBe("Book of trees");
    const choices = (label: string) => [...(field(label) as unknown as HTMLSelectElement).options].map((o) => o.value);
    expect(choices(en.note.kind)).toEqual(["source"]);
    expect(button(en.note.toInbox)).toBeUndefined();
    await enter(field(en.note.type), "web");
    await enter(field("url"), "https://example.org");
    await click(en.note.create);
    expect(api.create).toHaveBeenLastCalledWith({
      title: "Book of trees",
      kind: "source",
      properties: [
        ["type", '"web"'],
        ["url", '"https://example.org"'],
      ],
      ...{ body: "", aliases: [], hidden: false },
    });
    expect(router.state.location.pathname).toBe("/");
    expect(dialogs()).toHaveLength(1);
    expect([field(en.note.title)?.value, links()[0]?.value]).toEqual(["A claim", "Book of trees"]);
    expect(button(en.note.create)?.disabled).toBe(false);
  });

  it("offers only the types that the link allows", async () => {
    const { source } = schema.properties;
    const types = ["web", "book"];
    schema = {
      ...schema,
      properties: { ...schema.properties, source: { ...source, to: { kind: "source", types: ["web"] } } },
    };
    await open();
    await startWith("A claim", "literature", "");
    await enter(links()[0], "A page");
    await pause();
    await act(async () => rows().at(-1)?.click());
    const list = field(en.note.type) as unknown as HTMLSelectElement;
    expect([...list.options].map(({ value }) => value).filter((value) => types.includes(value))).toEqual(["web"]);
    await enter(field("url"), "https://example.org");
    expect(button(en.note.create)?.disabled).toBe(false);
    await enter(list as never, "");
    expect(button(en.note.create)?.disabled).toBe(true);
  });
});

it("says that a title is taken by a note of another kind, and opens it only on request", async () => {
  vi.mocked(api.create).mockRejectedValue(
    new ApiError(409, { error: "title_taken", message: "", taken_by: "kim-scott" }, 0),
  );
  const read = vi.spyOn(api, "read").mockResolvedValue(loaded("Kim Scott", "entity", "person"));
  const router = await open();
  await startWith("Kim Scott", "note", "idea");
  await click(en.note.create);
  expect(router.state.location.pathname).toBe("/");
  expect(dialog().textContent).toContain(en.errors.title_taken);
  expect(dialog().querySelector('a[href="/notes/kim-scott"]')).not.toBeNull();
  read.mockResolvedValue(loaded("Kim Scott", "note", "idea"));
  await click(en.note.create);
  expect(router.state.location.pathname).toBe("/notes/kim-scott");
});
