// @vitest-environment jsdom
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { createMemoryRouter, Outlet, RouterProvider } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, api, NoAnswer } from "../api/client";
import type { NoteSummary, SavedNote, SyncState } from "../api/documents";
import { loginGate } from "../api/loginGate";
import type { Sync } from "../components/Sync";
import { testSchema } from "../schema/testing/schema";
import { keepSchema } from "../schema/useSchema";

import { en } from "../texts/en";

vi.hoisted(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  Object.assign(window, { matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }) });
});

vi.mock("../components/LeftBehind", () => ({ TextsLeftElsewhere: () => null }));
const left = vi.hoisted(() => [] as unknown[]);
vi.mock("../session", () => ({
  openNotes: { left, subscribe: () => () => {} },
  conflicts: { choices: 0, subscribe: () => () => {} },
  unsaved: { isThere: () => false, subscribe: () => () => {} },
}));

import { Layout } from "../components/Layout";
import { ListPage } from "./ListPage";
import { HomePage } from "./StartPage";

const note = (id: string): NoteSummary => ({
  id,
  title: `Title of ${id}`,
  kind: "note",
  hidden: false,
  created: "2026-12-01T00:00:00Z",
  updated: "2026-12-01T00:00:00Z",
  deleted: null,
});
const page = (...ids: string[]) => ({ data: ids.map(note), total: ids.length });
const sync: Sync = { shown: null, error: null, isAsking: false, syncNow: () => {} };

let root: Root;
let place: HTMLElement;
let isHidden = false;

beforeEach(() => {
  isHidden = false;
  Object.defineProperty(document, "hidden", { configurable: true, get: () => isHidden });
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true;
  };
  HTMLDialogElement.prototype.close = function () {
    this.open = false;
  };
  Element.prototype.scrollIntoView = () => {};
  vi.spyOn(api, "list").mockResolvedValue(page("oak", "elm"));
  vi.spyOn(api, "consulted").mockResolvedValue(page("ash"));
  vi.spyOn(api, "search").mockResolvedValue({ data: [], total: 0 });
  vi.spyOn(api, "conflicts").mockResolvedValue({ data: [], total: 0 });
  vi.spyOn(api, "connection").mockRejectedValue(new NoAnswer("not asked for here"));
  vi.spyOn(api, "kinds").mockResolvedValue({ data: [], total: 0 });
  vi.spyOn(api, "tags").mockResolvedValue({ data: [], total: 0 });
  keepSchema(null);
  vi.spyOn(api, "schema").mockImplementation(async () => testSchema());
  place = document.body.appendChild(document.createElement("div"));
  root = createRoot(place);
});
afterEach(() => {
  act(() => root.unmount());
  place.remove();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

async function open(addresses: string[], around = <Outlet context={sync} />) {
  const router = createMemoryRouter(
    [
      {
        element: around,
        children: [
          { path: "/", element: <HomePage /> },
          { path: "/notes", element: <ListPage /> },
          { path: "/notes/:id", element: <input aria-label="a note" /> },
        ],
      },
    ],
    { initialEntries: addresses },
  );
  await act(async () => root.render(<RouterProvider router={router} />));
  return router;
}

const lists = () => [...place.querySelectorAll("section")];
const titles = (list: Element) => [...list.querySelectorAll("a")].map((link) => link.getAttribute("href"));
const buttonNamed = (name: string) => [...place.querySelectorAll("button")].find((one) => one.textContent === name);
const addressOf = ({ state }: Awaited<ReturnType<typeof open>>) => state.location.pathname + state.location.search;
const press = (keys: KeyboardEventInit) =>
  act(async () => {
    const target = document.activeElement ?? document.body;
    target.dispatchEvent(new KeyboardEvent("keydown", { bubbles: true, cancelable: true, ...keys }));
  });
const altC = { key: "c", altKey: true };
const dialog = () => place.querySelector("dialog");
async function fill(input: HTMLInputElement | null | undefined, value: string) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set?.call(input, value);
    input?.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
/** Chooses in the list behind a label. */
const choose = (label: string, value: string) =>
  act(async () => {
    const labels = [...place.querySelectorAll("label")];
    const list = labels.find((one) => one.textContent === label)?.control as HTMLSelectElement;
    list.value = value;
    list.dispatchEvent(new Event("change", { bubbles: true }));
  });
const pass = (time: number) => act(async () => void (await vi.advanceTimersByTimeAsync(time)));
function turn(hidden: boolean) {
  isHidden = hidden;
  return act(async () => void document.dispatchEvent(new Event("visibilitychange")));
}
const timesAsked = () => [api.list, api.consulted].map((one) => vi.mocked(one).mock.calls.length);
const linkTo = (id: string) => place.querySelector<HTMLElement>(`a[href="/notes/${id}"]`);
const submit = (inside: Element | null | undefined) => act(async () => inside?.closest("form")?.requestSubmit());

it("shows the notes that were added last and consulted last", async () => {
  await open(["/"]);
  expect(lists().map((list) => list.querySelector("h2")?.textContent)).toEqual([en.start.added, en.start.consulted]);
  expect(lists().map(titles)).toEqual([["/notes/oak", "/notes/elm"], ["/notes/ash"]]);
  expect(vi.mocked(api.list).mock.lastCall?.[0]).toEqual({ order: "created", limit: 10 });
  expect(vi.mocked(api.consulted).mock.lastCall?.slice(0, 2)).toEqual([0, 10]);
});

it("shows one list although the other one fails, and asks for that one again", async () => {
  vi.mocked(api.consulted).mockRejectedValueOnce(new NoAnswer("cut"));
  await open(["/"]);
  const [added, consulted] = lists();
  expect(titles(added)).toHaveLength(2);
  expect(consulted.querySelector("[role=alert]")?.textContent).toContain(en.errors.noAnswer);
  await act(async () => buttonNamed(en.common.tryAgain)?.click());
  expect(titles(lists()[1])).toEqual(["/notes/ash"]);
  expect(api.list).toHaveBeenCalledTimes(1);
});

it("says that there are no notes yet, and that it waits for the answer", async () => {
  vi.mocked(api.list).mockResolvedValue(page());
  vi.mocked(api.consulted).mockReturnValue(new Promise(() => {}));
  await open(["/"]);
  expect(lists()[0].textContent).toContain(en.start.noneAdded);
  expect(lists()[1].textContent).toContain(en.common.loading);
});

let setSync = (_: Partial<Sync>) => {};
const synced = (count: number, look: "synced" | "syncing" = "synced"): Partial<Sync> => ({
  isAsking: false,
  shown: { state: { state: "works", last_success: new Date(count).toISOString() } as SyncState, look, text: "" },
});
let syncs = 0;
function WithSync() {
  const [now, setNow] = useState({ ...sync, ...synced(syncs) });
  setSync = (next) => setNow({ ...now, ...next });
  return <Outlet context={now} />;
}
/** What the page sees of a sync after a click on "Sync now". */
async function endSync() {
  await act(async () => setSync({ isAsking: true }));
  await act(async () => setSync(synced(syncs, "syncing")));
  await act(async () => setSync(synced(++syncs)));
}

describe("after a sync that the user has asked for", () => {
  it("asks once for each list, and shows the old one until then", async () => {
    await open(["/"], <WithSync />);
    let answer = (_: ReturnType<typeof page>) => {};
    vi.mocked(api.list).mockImplementation(() => new Promise((resolve) => (answer = resolve)));
    vi.mocked(api.consulted).mockResolvedValue(page("yew", "ash"));
    const [added] = lists();
    await endSync();
    expect(titles(added)).toEqual(["/notes/oak", "/notes/elm"]);
    expect(place.textContent).not.toContain(en.common.loading);
    await act(async () => answer(page("yew", "oak")));
    expect(lists().map(titles)).toEqual([
      ["/notes/yew", "/notes/oak"],
      ["/notes/yew", "/notes/ash"],
    ]);
    expect(lists()[0]).toBe(added);
    expect(timesAsked()).toEqual([2, 2]);
  });

  it("keeps the place of the keyboard, also when its note has left the list", async () => {
    await open(["/"], <WithSync />);
    const elm = linkTo("elm");
    act(() => elm?.focus());
    vi.mocked(api.list).mockResolvedValue(page("yew", "elm", "oak"));
    await endSync();
    expect(document.activeElement).toBe(elm);
    vi.mocked(api.list).mockResolvedValue(page("yew"));
    await endSync();
    expect(document.activeElement).toBe(lists()[0].querySelector("h2"));
  });

  it("does not take the keyboard to a list where it was not", async () => {
    await open(["/"], <WithSync />);
    act(() => linkTo("elm")?.focus());
    act(() => linkTo("elm")?.blur());
    vi.mocked(api.list).mockResolvedValue(page("yew"));
    await endSync();
    expect(document.activeElement).toBe(document.body);
  });

  it("asks once, although the lists would be renewed just then", async () => {
    vi.useFakeTimers();
    await open(["/"], <WithSync />);
    await pass(29_900);
    vi.mocked(api.list).mockImplementation(() => new Promise(() => {}));
    vi.mocked(api.consulted).mockImplementation(() => new Promise(() => {}));
    await endSync();
    await pass(1_000);
    expect(timesAsked()).toEqual([2, 2]);
  });
});

describe("while the page stays open", () => {
  beforeEach(() => void vi.useFakeTimers());

  it.each([
    ["without a server", { state: "not_connected" }],
    [
      "with a server that has stopped",
      { state: "failed", error: "unreachable", last_success: "2026-12-26T14:05:00.000Z" },
    ],
  ])("shows the notes that something else adds on this computer, %s", async (_, state) => {
    vi.mocked(api.connection).mockResolvedValue({ syncing: false, last_success: null, ...state } as SyncState);
    await open(["/"], <Layout />);
    const [added] = lists();
    expect(timesAsked()).toEqual([1, 1]);
    vi.mocked(api.list).mockResolvedValue(page("yew", "oak"));
    await pass(29_000);
    expect(timesAsked()).toEqual([1, 1]);
    await pass(1_100);
    expect(titles(added)).toEqual(["/notes/yew", "/notes/oak"]);
    expect(lists()[0]).toBe(added);
    expect(timesAsked()).toEqual([2, 2]);
  });

  it("asks nothing while it is hidden, and once when it is seen again, also if a sync has worked since", async () => {
    const connected = { syncing: false, state: "works", last_success: "2026-12-26T14:05:00.000Z" } as SyncState;
    vi.mocked(api.connection).mockResolvedValue(connected);
    await open(["/"], <Layout />);
    await turn(true);
    await pass(600_000);
    expect(timesAsked()).toEqual([1, 1]);
    vi.mocked(api.connection).mockResolvedValue({ ...connected, last_success: "2026-12-26T14:15:00.000Z" });
    vi.mocked(api.list).mockResolvedValue(page("yew"));
    await turn(false);
    expect(titles(lists()[0])).toEqual(["/notes/yew"]);
    expect(timesAsked()).toEqual([2, 2]);
  });

  it("keeps the old list if there is no answer, and tries again later", async () => {
    await open(["/"]);
    vi.mocked(api.list).mockRejectedValueOnce(new NoAnswer("cut"));
    await pass(30_100);
    expect(titles(lists()[0])).toEqual(["/notes/oak", "/notes/elm"]);
    expect(place.querySelector("[role=alert]")).toBeNull();
    vi.mocked(api.list).mockResolvedValue(page("yew"));
    await pass(30_100);
    expect(titles(lists()[0])).toEqual(["/notes/yew"]);
  });

  it("keeps the place of the keyboard for a user who is in another window", async () => {
    await open(["/"]);
    act(() => linkTo("elm")?.focus());
    // The browser tells of a blur then, but the link stays the active element.
    act(() => void linkTo("elm")?.dispatchEvent(new FocusEvent("focusout", { bubbles: true })));
    vi.mocked(api.list).mockResolvedValue(page("yew"));
    await pass(30_100);
    expect(document.activeElement).toBe(lists()[0].querySelector("h2"));
  });
});

it("opens the login for the first question and for a click, never when it renews the lists", async () => {
  vi.useFakeTimers();
  vi.mocked(api.list).mockRestore();
  vi.mocked(api.consulted).mockRestore();
  const answer = (isLoggedIn: boolean) =>
    vi.stubGlobal("fetch", async () =>
      isLoggedIn ? Response.json(page("oak")) : Response.json({ error: "unauthorized", message: "" }, { status: 401 }),
    );
  const logIn = async () => {
    answer(true);
    await act(async () => loginGate.loggedIn());
    expect(lists().map(titles)).toEqual([["/notes/oak"], ["/notes/oak"]]);
  };
  answer(false);
  await open(["/"]);
  await pass(1_000);
  expect(loginGate.isClosed).toBe(true);
  await logIn();
  answer(false);
  await pass(65_000);
  await turn(true);
  await turn(false);
  expect(loginGate.isClosed).toBe(false);
  expect(lists().map(titles)).toEqual([["/notes/oak"], ["/notes/oak"]]);

  await act(async () => root.render(null));
  vi.stubGlobal("fetch", () => Promise.reject(new TypeError("cut")));
  await open(["/"]);
  answer(false);
  await pass(65_000);
  expect(loginGate.isClosed).toBe(false);
  await act(async () => buttonNamed(en.common.tryAgain)?.click());
  expect(loginGate.isClosed).toBe(true);
  answer(true);
  await act(async () => loginGate.loggedIn());
  expect(titles(lists()[0])).toEqual(["/notes/oak"]);
});

it("leads an old address of the list to the list, and Back does not come here again", async () => {
  const router = await open(["/notes/oak", "/?q=old+oak&kind=note&tag=wood&page=2"]);
  expect(addressOf(router)).toBe("/notes?q=old+oak&kind=note&tag=wood&page=2");
  expect(place.querySelector<HTMLInputElement>("input[type=search]")?.value).toBe("old oak");
  await act(async () => router.navigate(-1));
  expect(addressOf(router)).toBe("/notes/oak");
});

it.each(["q=oak", "kind=note", "tag=wood", "page=2", "tag=a%26b"])("does so for /?%s", async (parameters) => {
  expect(addressOf(await open([`/?${parameters}`]))).toBe(`/notes?${parameters}`);
});

it("searches in the list, where the keyboard goes on", async () => {
  const router = await open(["/"]);
  const field = place.querySelector<HTMLInputElement>("input[type=search]");
  await fill(field, "a|b & c");
  await submit(field);
  expect(new URLSearchParams(router.state.location.search).get("q")).toBe("a|b & c");
  const inList = place.querySelector<HTMLInputElement>("input[type=search]");
  expect(inList?.value).toBe("a|b & c");
  expect(document.activeElement).toBe(inList);
});

it("makes a note from the button", async () => {
  const create = vi.spyOn(api, "create").mockResolvedValue({ id: "new" } as SavedNote);
  const router = await open(["/"]);
  await act(async () => buttonNamed(en.note.new)?.click());
  const field = dialog()?.querySelector("input");
  expect(document.activeElement).toBe(field);
  await submit(field);
  await fill(field, "  Walnut ");
  await submit(field); // It has no type yet.
  expect(create).not.toHaveBeenCalled();
  await choose(en.note.type, "idea");
  await submit(field);
  expect(create.mock.calls).toEqual([[{ title: "Walnut", kind: "note", properties: [["type", '"idea"']] }]]);
  expect(addressOf(router)).toBe("/notes/new?focus=end");
});

it("puts a note with a title alone in the inbox, also when the schema cannot be read", async () => {
  vi.mocked(api.schema).mockRejectedValue(new NoAnswer("cut"));
  const create = vi.spyOn(api, "create").mockResolvedValue({ id: "new" } as SavedNote);
  const router = await open(["/"]);
  await act(async () => buttonNamed(en.note.new)?.click());
  expect(dialog()?.querySelector("[role=alert]")?.textContent).toContain(en.errors.noAnswer);
  expect(buttonNamed(en.note.toInbox)?.disabled).toBe(true);
  await fill(dialog()?.querySelector("input"), "Walnut");
  await act(async () => buttonNamed(en.note.toInbox)?.click());
  expect(create.mock.calls).toEqual([[{ title: "Walnut", kind: "inbox", properties: [] }]]);
  expect(addressOf(router)).toBe("/notes/new?focus=end");
});

describe("the note of the day", () => {
  const needsMore = { property: "rating", reason: "missing", value: "", message: "" };
  const withProblems = new ApiError(400, { error: "invalid", message: "", problems: [needsMore] }, 0);
  const todayButton = () =>
    [...place.querySelectorAll("button")].find((one) => one.textContent?.includes(en.nav.today));

  it("is made by the server for the date of the browser", async () => {
    vi.setSystemTime(new Date(2027, 0, 2, 0, 30));
    const made = vi.spyOn(api, "today").mockResolvedValue({ id: "day" } as SavedNote);
    const router = await open(["/"], <Layout />);
    await act(async () => todayButton()?.click());
    expect(made.mock.calls).toEqual([["2027-01-02"]]);
    expect(addressOf(router)).toBe("/notes/day?focus=end");
  });

  it("is asked for in the window, filled in, if its type requires more than the date", async () => {
    vi.setSystemTime(new Date(2027, 0, 2));
    vi.spyOn(api, "today").mockRejectedValue(withProblems);
    vi.mocked(api.schema).mockResolvedValue(
      testSchema({
        kinds: testSchema().kinds.map((kind) => ({
          ...kind,
          types: kind.types.map((type) => (type.type === "journal" ? { ...type, requires: ["rating"] } : type)),
        })),
      }),
    );
    const create = vi.spyOn(api, "create").mockResolvedValue({ id: "day" } as SavedNote);
    const router = await open(["/"], <Layout />);
    await act(async () => todayButton()?.click());
    const fields = [...(dialog()?.querySelectorAll<HTMLInputElement | HTMLSelectElement>("input, select") ?? [])];
    expect(fields.map(({ value }) => value)).toEqual(["2027-01-02", "note", "journal", "", "2027-01-02"]);
    expect(dialog()?.textContent).toContain(en.note.todayRequires("journal"));
    await fill(fields[3] as HTMLInputElement, "4");
    await submit(fields[3]);
    const properties = [["type", '"journal"'], ["date", '"2027-01-02"'], ["rating", "4"]]; // biome-ignore format: a list
    expect(create.mock.calls[0][0]).toMatchObject({ title: "2027-01-02", kind: "note" });
    expect(create.mock.calls[0][0].properties?.toSorted()).toEqual(properties.toSorted());
    expect(addressOf(router)).toBe("/notes/day?focus=end");
  });

  it("is only an error for any other refusal", async () => {
    vi.spyOn(api, "today").mockRejectedValue(new NoAnswer("cut"));
    await open(["/"], <Layout />);
    await act(async () => todayButton()?.click());
    expect(dialog()).toBeNull();
    expect(place.textContent).toContain(en.errors.noAnswer);
  });

  it("is not offered if the schema has no type for it", async () => {
    vi.mocked(api.schema).mockResolvedValue(testSchema({ today: null }));
    const made = vi.spyOn(api, "today");
    await open(["/"], <Layout />);
    expect(todayButton()).toBeUndefined();
    await press({ key: "n", altKey: true });
    expect(made).not.toHaveBeenCalled();
  });
});

it("opens the note that has the title already, and stays open after a failure", async () => {
  const create = vi.spyOn(api, "create");
  const content = { title: "Oak", kind: "note", body: "", aliases: [], hidden: false };
  const properties: [string, string][] = [["type", '"idea"']];
  vi.spyOn(api, "read").mockResolvedValue({
    ...{ summary: note("oak"), revision: "R1", content: { ...content, properties } },
  });
  const refused = (error: string, more = {}) => new ApiError(409, { error, message: "", ...more }, 0);
  create.mockRejectedValueOnce(refused("invalid"));
  create.mockRejectedValueOnce(refused("title_taken", { taken_by: "oak" }));
  const router = await open(["/"]);
  await act(async () => buttonNamed(en.note.new)?.click());
  await fill(dialog()?.querySelector("input"), "Oak");
  await choose(en.note.type, "idea");
  await submit(dialog()?.querySelector("input"));
  expect(dialog()?.textContent).toContain(en.errors.invalid);
  expect(dialog()?.querySelector("input")?.value).toBe("Oak");
  await submit(dialog()?.querySelector("input"));
  expect(addressOf(router)).toBe("/notes/oak?focus=end");
});

describe("a note that was left and could not be saved", () => {
  const show = async (error: unknown) => {
    const save = vi.fn();
    left.push({ id: "oak", save, view: { draft: { title: "Oak" }, activity: { step: "failed", error } } });
    await open(["/notes/elm"], <Layout />);
    return save;
  };
  afterEach(() => void left.splice(0));
  const again = () => buttonNamed(en.common.tryAgain);

  it("says what the schema refuses, and offers only to open it", async () => {
    const wrong = { property: "authors", reason: "wrong_type", value: "[[Elm]]", message: "" };
    await show(new ApiError(400, { error: "invalid", message: "", problems: [wrong] }, 0));
    expect(place.textContent).toContain(en.problems.reasons.wrong_type);
    expect(place.textContent).toContain(en.problems.allowed("entity: person"));
    expect(linkTo("oak")).not.toBeNull();
    expect(again()).toBeUndefined();
  });

  it("can be saved again after any other failure", async () => {
    const save = await show(new NoAnswer("cut"));
    expect(place.textContent).toContain(en.errors.noAnswer);
    await act(async () => again()?.click());
    expect(save).toHaveBeenCalledTimes(1);
  });
});

describe("a window that was closed while it made a note", () => {
  let finish = (_: SavedNote) => {};
  beforeEach(() => {
    vi.spyOn(api, "create").mockImplementation(() => new Promise((resolve) => (finish = resolve)));
  });
  const end = () => act(async () => finish({ id: "new" } as SavedNote));

  it("leads nowhere, and leaves the next window open", async () => {
    const router = await open(["/notes/oak"], <Layout />);
    await press(altC);
    await fill(dialog()?.querySelector("input"), "Walnut");
    await act(async () => buttonNamed(en.note.toInbox)?.click());
    await act(async () => buttonNamed(en.common.cancel)?.click());
    await press(altC);
    await end();
    expect(addressOf(router)).toBe("/notes/oak");
    expect(dialog()).not.toBeNull();
  });

  it("leads nowhere from the search either", async () => {
    const router = await open(["/notes/oak"], <Layout />);
    await press({ key: "F", ctrlKey: true, shiftKey: true });
    await fill(dialog()?.querySelector("input"), "Walnut");
    await act(() => new Promise((done) => setTimeout(done, 200)));
    await press({ key: "Enter" });
    expect(dialog()?.querySelector("input")?.value).toBe("Walnut");
    await act(async () => buttonNamed(en.note.toInbox)?.click());
    expect(api.create).toHaveBeenCalledTimes(1);
    await act(async () => void dialog()?.dispatchEvent(new Event("cancel", { cancelable: true })));
    expect(dialog()).toBeNull();
    await end();
    expect(addressOf(router)).toBe("/notes/oak");
  });
});

it("asks for a title with the shortcut on every page, once, and keeps what was typed there", async () => {
  await open(["/notes/oak"], <Layout />);
  const field = place.querySelector<HTMLInputElement>("[aria-label='a note']");
  await fill(field, "typed");
  act(() => field?.focus());
  await press(altC);
  expect(place.querySelectorAll("dialog")).toHaveLength(1);
  await press(altC);
  expect(place.querySelectorAll("dialog")).toHaveLength(1);
  await act(async () => buttonNamed(en.common.cancel)?.click());
  expect(dialog()).toBeNull();
  expect(field?.value).toBe("typed");
});

it("does nothing with the shortcut behind another window, or if the page has used the keys itself", async () => {
  await open(["/notes/oak"], <Layout />);
  await press({ key: "F", ctrlKey: true, shiftKey: true });
  await press(altC);
  expect([...place.querySelectorAll("dialog")].map((one) => one.getAttribute("aria-label"))).toEqual([en.nav.search]);
  await act(async () => root.render(null));
  await open(["/notes/oak"], <Layout />);
  const use = (event: Event) => event.preventDefault();
  document.addEventListener("keydown", use);
  await press(altC);
  document.removeEventListener("keydown", use);
  expect(dialog()).toBeNull();
});
