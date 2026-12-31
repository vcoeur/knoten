// @vitest-environment jsdom
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { createMemoryRouter, Outlet, RouterProvider } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, api, NoAnswer } from "../api/client";
import type { NoteSummary, SavedNote, SyncState } from "../api/documents";
import type { Sync } from "../components/Sync";
import { en } from "../texts/en";

vi.hoisted(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  Object.assign(window, { matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }) });
});

vi.mock("../components/LeftBehind", () => ({ TextsLeftElsewhere: () => null }));
vi.mock("../session", () => ({
  openNotes: { left: [], subscribe: () => () => {} },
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

beforeEach(() => {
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
  place = document.body.appendChild(document.createElement("div"));
  root = createRoot(place);
});
afterEach(() => {
  act(() => root.unmount());
  place.remove();
  vi.useRealTimers();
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

let endSync = () => {};
function WithSync() {
  const [count, setCount] = useState(0);
  endSync = () => setCount(count + 1);
  const state = { state: "works", last_success: new Date(count).toISOString() } as SyncState;
  return <Outlet context={{ ...sync, shown: { state, look: "synced", text: "" } }} />;
}

describe("after a sync, while the page stays", () => {
  const linkTo = (id: string) => place.querySelector<HTMLElement>(`a[href="/notes/${id}"]`);

  it("asks once for each list, and shows the old one until then", async () => {
    await open(["/"], <WithSync />);
    let answer = (_: ReturnType<typeof page>) => {};
    vi.mocked(api.list).mockImplementation(() => new Promise((resolve) => (answer = resolve)));
    vi.mocked(api.consulted).mockResolvedValue(page("yew", "ash"));
    const [added] = lists();
    await act(async () => endSync());
    expect(titles(added)).toEqual(["/notes/oak", "/notes/elm"]);
    expect(place.textContent).not.toContain(en.common.loading);
    await act(async () => answer(page("yew", "oak")));
    expect(lists().map(titles)).toEqual([
      ["/notes/yew", "/notes/oak"],
      ["/notes/yew", "/notes/ash"],
    ]);
    expect(lists()[0]).toBe(added);
    expect([api.list, api.consulted].map((one) => vi.mocked(one).mock.calls.length)).toEqual([2, 2]);
  });

  it("keeps the place of the keyboard, also when its note has left the list", async () => {
    await open(["/"], <WithSync />);
    const elm = linkTo("elm");
    act(() => elm?.focus());
    vi.mocked(api.list).mockResolvedValue(page("yew", "elm", "oak"));
    await act(async () => endSync());
    expect(document.activeElement).toBe(elm);
    vi.mocked(api.list).mockResolvedValue(page("yew"));
    await act(async () => endSync());
    expect(document.activeElement).toBe(lists()[0].querySelector("h2"));
  });

  it("does not take the keyboard to a list where it was not", async () => {
    await open(["/"], <WithSync />);
    act(() => linkTo("elm")?.focus());
    act(() => linkTo("elm")?.blur());
    vi.mocked(api.list).mockResolvedValue(page("yew"));
    await act(async () => endSync());
    expect(document.activeElement).toBe(document.body);
  });
});

it("follows each sync in the background that has worked, although nobody saw it run, and no other", async () => {
  vi.useFakeTimers();
  const counts = { notes_to_send: 0, notes_to_hide: 0, notes_to_receive: 0, files_to_receive: 0 };
  const answer = (last_success: string | null, state = "works") =>
    vi
      .mocked(api.connection)
      .mockImplementation(async () => ({ ...counts, state, syncing: false, last_success }) as SyncState);
  const pass = () => act(async () => void (await vi.advanceTimersByTimeAsync(31_000)));
  answer(null, "starting");
  await open(["/"], <Layout />);
  expect(api.list).toHaveBeenCalledTimes(1);
  vi.mocked(api.list).mockResolvedValue(page("yew"));
  answer("2026-12-26T14:05:00.000Z");
  await pass();
  expect(titles(lists()[0])).toEqual(["/notes/yew"]);
  await pass();
  answer("2026-12-26T14:05:00.000Z", "failed");
  await pass();
  expect(api.connection).toHaveBeenCalledTimes(4);
  expect(api.list).toHaveBeenCalledTimes(2);
  vi.mocked(api.list).mockResolvedValue(page("elm"));
  answer("2026-12-26T14:06:00.000Z");
  await pass();
  expect(titles(lists()[0])).toEqual(["/notes/elm"]);
  expect(api.list).toHaveBeenCalledTimes(3);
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
  expect(create).not.toHaveBeenCalled();
  await fill(field, "  Walnut ");
  await submit(field);
  expect(create.mock.calls).toEqual([[{ title: "Walnut" }]]);
  expect(addressOf(router)).toBe("/notes/new?focus=end");
});

it("opens the note that has the title already, and stays open after a failure", async () => {
  const create = vi.spyOn(api, "create");
  const refused = (error: string, more = {}) => new ApiError(409, { error, message: "", ...more }, 0);
  create.mockRejectedValueOnce(refused("invalid"));
  create.mockRejectedValueOnce(refused("title_taken", { taken_by: "oak" }));
  const router = await open(["/"]);
  await act(async () => buttonNamed(en.note.new)?.click());
  await fill(dialog()?.querySelector("input"), "Oak");
  await submit(dialog()?.querySelector("input"));
  expect(dialog()?.textContent).toContain(en.errors.invalid);
  expect(dialog()?.querySelector("input")?.value).toBe("Oak");
  await submit(dialog()?.querySelector("input"));
  expect(addressOf(router)).toBe("/notes/oak?focus=end");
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
    await submit(dialog()?.querySelector("input"));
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
