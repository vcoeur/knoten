// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, type LoadedNote, NoAnswer } from "../api/client";
import type { SavedNote, SyncState } from "../api/documents";
import { loginGate } from "../api/loginGate";
import { en } from "../texts/en";

vi.hoisted(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  Object.assign(window, { matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }) });
});

import { capture, openNotes } from "../session";
import { SyncButton, SyncLine, useSync } from "./Sync";

const now = new Date(2026, 11, 26, 14, 5);
const later = new Date(2026, 11, 26, 14, 6).toISOString();
const works: SyncState = {
  state: "works",
  error: null,
  message: "sync works",
  last_success: now.toISOString(),
  syncing: false,
  waiting: [],
  more_waiting: 0,
  need_owner: 0,
  connection: { address: "https://notes.example.org", name: "laptop", device_id: "DEVICE" },
  has_synced: true,
  notes_to_send: 0,
  notes_to_hide: 0,
  notes_to_receive: 0,
  files_to_receive: 0,
  problems: [],
  more_problems: 0,
};

let root: Root;
let place: HTMLElement;
let isHidden = false;

beforeEach(() => {
  vi.useFakeTimers({ now });
  isHidden = false;
  Object.defineProperty(document, "hidden", { configurable: true, get: () => isHidden });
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

function Both() {
  const sync = useSync();
  return (
    <>
      <nav>
        <SyncButton sync={sync} />
      </nav>
      <main>
        <SyncLine sync={sync} />
      </main>
    </>
  );
}

const draw = () =>
  act(async () =>
    root.render(
      <MemoryRouter>
        <Both />
      </MemoryRouter>,
    ),
  );
async function show(state: Partial<SyncState>) {
  const asked = vi.spyOn(api, "connection").mockImplementation(async () => ({ ...works, ...state }));
  await draw();
  return asked;
}

const line = () => place.querySelector("main")?.textContent ?? "";
const button = () => place.querySelector<HTMLButtonElement>("nav button");
const announced = () => place.querySelector("[role=status]")?.textContent;
const link = () => place.querySelector("main a")?.getAttribute("href");
const press = () => act(async () => button()?.click());
const pass = (time: number) => act(async () => void (await vi.advanceTimersByTimeAsync(time)));
function turn(hidden: boolean) {
  isHidden = hidden;
  return act(async () => void document.dispatchEvent(new Event("visibilitychange")));
}

it("says that everything is synced, and when, in words also for the icon", async () => {
  await show({});
  expect(line()).toMatch(/^Everything is synced\. Last sync: 2:05.PM\. Sync now$/);
  expect(button()?.getAttribute("aria-label")).toBe("Everything is synced. Sync now");
  expect(link()).toBeUndefined();
  expect(announced()).toBe("");
});

for (const [state, sentence, isProblem] of [
  [{ syncing: true }, en.sync.syncing, false],
  [{ syncing: true, state: "failed" }, en.sync.syncing, false],
  [{ notes_to_send: 1 }, en.sync.pending, false],
  [{ notes_to_receive: 1, files_to_receive: 1 }, en.sync.pending, false],
  [{ files_to_receive: 1 }, en.sync.works, false],
  [{ state: "starting", last_success: null }, en.sync.starting, false],
  [{ state: "waits", more_waiting: 2 }, "Sync works, but 2 notes and files must wait for a later one.", false],
  [{ state: "needs_owner", more_waiting: 1, need_owner: 1 }, "Sync works, but this needs you", true],
  [{ state: "failed", error: "unreachable" }, en.sync.failed, true],
  [{ state: "stopped", error: "unauthorized" }, en.sync.stopped, true],
  [{ state: "bad_connection", connection: null }, en.sync.badConnection, true],
] as const) {
  it(`says of ${JSON.stringify(state)}: ${sentence}`, async () => {
    await show(state);
    expect(line()).toContain(sentence);
    expect(button()?.title).toContain(sentence);
    expect(link()).toBe(isProblem ? "/settings#sync" : undefined);
  });
}

it("has another icon for each state, not only another colour", async () => {
  const drawings = new Set<string>();
  for (const state of [{}, { syncing: true }, { notes_to_send: 1 }, { state: "failed" }]) {
    await show(state);
    await turn(false); // Asks again.
    drawings.add(place.querySelector("nav svg")?.innerHTML ?? "");
  }
  expect(drawings.size).toBe(4);
});

it("does not wait for ever for a file that nobody has", async () => {
  await show({});
  const synced = place.querySelector("nav svg")?.innerHTML;
  await show({ files_to_receive: 1 });
  await turn(false);
  expect(line()).toContain(en.sync.works);
  expect(place.querySelector("nav svg")?.innerHTML).toBe(synced);
});

it("shows nothing without a server, and asks again only when the page is seen again", async () => {
  const asked = await show({ state: "not_connected", connection: null, last_success: null });
  expect(place.querySelector("button, p")).toBeNull();
  await pass(600_000);
  expect(asked).toHaveBeenCalledTimes(1);
  await turn(true);
  await turn(false);
  expect(asked).toHaveBeenCalledTimes(2);
});

it("asks seldom, and never while the page is hidden", async () => {
  const asked = await show({});
  await pass(29_000);
  expect(asked).toHaveBeenCalledTimes(1);
  await pass(2_000);
  expect(asked).toHaveBeenCalledTimes(2);
  await turn(true);
  await pass(600_000);
  expect(asked).toHaveBeenCalledTimes(2);
});

it("syncs at once with a click, follows it to its end, and reads that out", async () => {
  const asked = await show({ notes_to_send: 1 });
  let answer = (_: SyncState) => {};
  const post = vi.spyOn(api, "syncNow").mockImplementation(() => new Promise((resolve) => (answer = resolve)));
  await press();
  await press();
  expect(post).toHaveBeenCalledTimes(1);
  expect(announced()).toBe(en.sync.syncing);
  await act(async () => answer({ ...works, syncing: true }));
  expect(line()).toContain(en.sync.syncing);
  asked.mockImplementation(async () => ({ ...works, syncing: true }));
  await pass(2_100);
  await pass(2_100);
  expect(asked).toHaveBeenCalledTimes(3);
  asked.mockResolvedValue({ ...works, last_success: later });
  await pass(2_000);
  expect(announced()).toBe(en.sync.allSynced);
  await pass(20_000);
  expect(asked).toHaveBeenCalledTimes(4);
  // One that runs by itself later is seen, but not read out, and neither is its end.
  asked.mockImplementation(async () => ({ ...works, syncing: true }));
  await pass(12_000);
  expect(line()).toContain(en.sync.syncing);
  expect(announced()).toBe("");
  asked.mockImplementation(async () => ({ ...works, last_success: later }));
  await pass(2_100);
  expect(line()).toContain(en.sync.allSynced);
  expect(announced()).toBe("");
});

it("reads out also the sync that was asked for in the page, not in the bar", async () => {
  await show({});
  vi.spyOn(api, "syncNow").mockImplementation(() => new Promise(() => {}));
  await act(async () => place.querySelector<HTMLButtonElement>("main button")?.click());
  expect(announced()).toBe(en.sync.syncing);
});

describe("after a change of a note in this page", () => {
  const change = (answer: () => Promise<Response>) => {
    vi.stubGlobal("fetch", answer);
    return act(async () => void (await api.change("id", "R", { hidden: true }).catch(() => {})));
  };
  const isSaved = async () => new Response("{}");

  it("does not say that everything is synced, and follows the sync until it is", async () => {
    const asked = await show({});
    asked.mockImplementation(async () => ({ ...works, notes_to_send: 1 }));
    await change(isSaved);
    expect(line()).toContain(en.sync.pending);
    await pass(2_100);
    asked.mockImplementation(async () => ({ ...works, last_success: later }));
    await pass(2_000);
    expect(line()).toContain(en.sync.allSynced);
    expect(asked).toHaveBeenCalledTimes(4);
    await pass(20_000);
    expect(asked).toHaveBeenCalledTimes(4);
  });

  it("asks also if no answer came, because the change may have been saved", async () => {
    const asked = await show({});
    await change(() => Promise.reject(new TypeError("cut")));
    expect(asked).toHaveBeenCalledTimes(2);
  });

  it("does not ask without a server", async () => {
    const asked = await show({ state: "not_connected", connection: null, last_success: null });
    await change(isSaved);
    expect(asked).toHaveBeenCalledTimes(1);
  });
});

it("shows long enough why a click has failed, also while a sync runs", async () => {
  await show({ syncing: true });
  const post = vi.spyOn(api, "syncNow").mockRejectedValue(new NoAnswer("cut"));
  await press();
  expect(announced()).toBe(en.errors.noAnswer);
  for (let time = 0; time < 28_000; time += 2_000) {
    await pass(2_000);
    expect(line()).toContain(en.errors.noAnswer);
    expect(button()?.title).toContain(en.errors.noAnswer);
  }
  await pass(3_000);
  expect(line()).toContain(en.sync.syncing);
  await press();
  expect(line()).toContain(en.errors.noAnswer);
  post.mockResolvedValue({ ...works, syncing: true });
  await press();
  expect(line()).toContain(en.sync.syncing);
});

it("does not let an older answer take the place of the one to the click", async () => {
  const asked = await show({});
  let answerLate = (_: SyncState) => {};
  asked.mockImplementation(() => new Promise((resolve) => (answerLate = resolve)));
  await pass(31_000);
  vi.spyOn(api, "syncNow").mockResolvedValue({ ...works, syncing: true });
  await press();
  await act(async () => answerLate({ ...works, state: "failed" }));
  expect(line()).toContain(en.sync.syncing);
});

it("tells of a server that does not answer, until it does", async () => {
  const asked = await show({});
  vi.spyOn(api, "syncNow").mockRejectedValue(new NoAnswer("cut"));
  await press();
  expect(line()).toContain(en.errors.noAnswer);
  expect(announced()).toBe(en.errors.noAnswer);
  expect(link()).toBeUndefined();
  await pass(31_000);
  expect(line()).toContain(en.sync.allSynced);
  expect(announced()).toBe("");
  asked.mockRejectedValue(new NoAnswer("cut"));
  await pass(31_000);
  expect(button()?.title).toContain(en.errors.noAnswer);
});

describe("the question that repeats by itself", () => {
  const refused = () => Response.json({ error: "unauthorized", message: "" }, { status: 401 });
  afterEach(() => act(() => loginGate.loggedIn()));

  it("never opens the login, and claims nothing without one, but a click opens it", async () => {
    let isLoggedIn = true;
    vi.stubGlobal("fetch", async () => (isLoggedIn ? Response.json(works) : refused()));
    await draw();
    expect(line()).toContain(en.sync.allSynced);
    isLoggedIn = false;
    await pass(65_000);
    expect(loginGate.isClosed).toBe(false);
    expect(line()).toContain(en.errors.unauthorized);
    expect(button()?.title).toBe(`${en.errors.unauthorized} ${en.sync.now}`);
    await press();
    expect(loginGate.isClosed).toBe(true);
    isLoggedIn = true;
    await act(async () => loginGate.loggedIn());
    expect(line()).toContain(en.sync.allSynced);
    expect(announced()).toBe(en.sync.allSynced);
  });

  it("is asked at once after a login that something else has opened", async () => {
    let isLoggedIn = false;
    vi.stubGlobal("fetch", async () => (isLoggedIn ? Response.json(works) : refused()));
    await draw();
    await pass(1_000);
    expect(button()).toBeNull();
    await act(async () => void loginGate.waitForLogin(false));
    await pass(1_000);
    isLoggedIn = true;
    await act(async () => loginGate.loggedIn());
    expect(line()).toContain(en.sync.allSynced);
  });

  it("does not stay open when another one has taken its place", async () => {
    const signals: (AbortSignal | null | undefined)[] = [];
    vi.stubGlobal("fetch", (_: string, { signal }: RequestInit) => {
      signals.push(signal);
      return new Promise(() => {});
    });
    await draw();
    await act(async () => void loginGate.waitForLogin(false)); // A login asks again at once.
    expect(signals.map((signal) => signal?.aborted)).toEqual([true, false]);
    act(() => root.render(null));
    expect(signals[1]?.aborted).toBe(true);
  });
});

describe("as long as something in this tab is not saved", () => {
  const isClaimed = () => [line(), button()?.title, announced()].join().includes(en.sync.allSynced);

  it("does not say that everything is synced, and saves nothing by itself", async () => {
    const summary = { id: "oak", title: "Oak", kind: "note", hidden: false, created: "", updated: "", deleted: null };
    const content = { title: "Oak", kind: "note", body: "", aliases: [], hidden: false, properties: [] };
    vi.spyOn(api, "read").mockResolvedValue({ summary, revision: "R", content } satisfies LoadedNote);
    const change = vi.spyOn(api, "change").mockResolvedValue({ ...summary, revision: "S", changed: true } as SavedNote);
    vi.spyOn(api, "syncNow").mockResolvedValue(works);
    await show({});
    const editing = await openNotes.open("oak");
    act(() => openNotes.enter(editing));
    expect(isClaimed()).toBe(true);
    act(() => editing.edit({ body: "typed" }));
    expect(line()).toContain(en.sync.unsaved);
    await press();
    expect(announced()).toBe(en.sync.unsaved);
    expect(isClaimed()).toBe(false);
    expect(change).not.toHaveBeenCalled();
    await act(async () => void (await editing.save()));
    expect(line()).toContain(en.sync.allSynced);
    expect(announced()).toBe("");
    await act(async () => openNotes.leave(editing));
  });

  it("counts the text for the inbox too", async () => {
    await show({});
    act(() => capture.edit("typed"));
    expect(line()).toContain(en.sync.unsaved);
    act(() => capture.edit(""));
    expect(isClaimed()).toBe(true);
  });
});
