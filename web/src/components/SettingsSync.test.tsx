// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { api, type LoadedNote, NoAnswer } from "../api/client";
import type { SyncState, SyncWaiting } from "../api/documents";
import { loginGate } from "../api/loginGate";
import { fullDate, timeOrDate } from "../dates";
import { en } from "../texts/en";
import { fr } from "../texts/fr";

vi.hoisted(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  Object.assign(window, { matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }) });
});

import { SyncWithServer } from "./SettingsSync";

const now = new Date(2026, 11, 26, 14, 5);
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
const file: SyncWaiting = {
  id: null,
  file: "abc",
  to_server: true,
  error: "over_limit",
  message: "the file has 9 bytes",
  needs_owner: true,
};
const note: SyncWaiting = { ...file, id: "oak", file: null, error: null, message: "it breaks a rule" };

let root: Root;
let place: HTMLElement;
let isHidden = false;

beforeEach(() => {
  vi.useFakeTimers({ now });
  isHidden = false;
  Object.defineProperty(document, "hidden", { configurable: true, get: () => isHidden });
  vi.spyOn(api, "attachment").mockResolvedValue({ hash: "abc", name: "photo.jpg", media_type: "", size: 9, link: "" });
  vi.spyOn(api, "read").mockResolvedValue({ summary: { title: "Oak" } } as LoadedNote);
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

const draw = () =>
  act(async () =>
    root.render(
      <MemoryRouter>
        <SyncWithServer />
      </MemoryRouter>,
    ),
  );
async function show(state: Partial<SyncState>) {
  const asked = vi.spyOn(api, "connection").mockImplementation(async () => ({ ...works, ...state }));
  await draw();
  return asked;
}

const said = () => place.textContent ?? "";
const pass = (time: number) => act(async () => void (await vi.advanceTimersByTimeAsync(time)));
function turn(hidden: boolean) {
  isHidden = hidden;
  return act(async () => void document.dispatchEvent(new Event("visibilitychange")));
}

it("says first that sync works, and when", async () => {
  await show({});
  expect(said()).toMatch(/^Sync works\. Last sync: 2:05.PM/);
  expect(said()).toContain("https://notes.example.org");
  expect(place.querySelector("[role=alert], button")).toBeNull();
});

it("only tells how to connect a database that is not connected", async () => {
  await show({ state: "not_connected", connection: null, last_success: null });
  expect(place.querySelector("code")?.textContent).toBe("knoten connect");
  expect(place.querySelectorAll("p, dl, ul")).toHaveLength(1);
});

it("lists what needs the user apart from what only waits", async () => {
  const later = { ...note, needs_owner: false };
  await show({ state: "needs_owner", waiting: [file, later], more_waiting: 3, need_owner: 2 });
  expect(said()).toContain("this needs you: 2 notes and files.");
  const [needs, waits] = [...place.querySelectorAll("ul")].map((list) => list.textContent);
  expect(needs).toContain("File photo.jpg");
  expect(needs).toContain("Too large. the file has 9 bytes");
  expect(needs).toContain("And 1 more.");
  expect(waits).toContain("Note Oak");
  expect(waits).toContain("And 2 more.");
  expect([...place.querySelectorAll("ul a")].map((link) => link.getAttribute("href"))).toEqual([
    "/notes?q=abc",
    "/notes/oak",
  ]);
});

it("counts what waits in words", async () => {
  await show({
    state: "waits",
    waiting: [file, { ...file, file: "def" }].map((one) => ({ ...one, needs_owner: false })),
  });
  expect(said()).toContain("2 files must wait for a later one");
});

it("does not list a problem of a note twice", async () => {
  const problems = ["oak", "elm"].map((id) => ({ id, to_server: true, message: "it breaks a rule" }));
  await show({ state: "needs_owner", waiting: [note], need_owner: 1, problems });
  const lists = [...place.querySelectorAll("ul")];
  expect(lists.map((list) => [list.ariaLabel ?? list.getAttribute("aria-label"), list.children.length])).toEqual([
    [en.sync.needYouList, 1],
    [en.sync.problemList, 1],
  ]);
});

for (const [state, error, sentence, style] of [
  ["failed", "unreachable", en.sync.reasons.unreachable, "notice"],
  ["stopped", "unauthorized", "The server does not know this device any more.", "notice-bad"],
  ["bad_connection", "file", "Its file is damaged", "notice-bad"],
  ["failed", "bad_changes", "the network may ask for a login first", "notice"],
  ["failed", "an unknown kind", en.sync.failed, "notice"],
] as const) {
  it(`explains the state ${state} with the error ${error}, and shows the words of the server as text only`, async () => {
    await show({ state, error, message: "it says: `<b>x</b>` \u202eevil", last_success: null });
    expect(said()).toContain(sentence);
    expect(said()).toContain("it says: `<b>x</b>` evil");
    expect(place.querySelector("b")).toBeNull();
    expect(place.firstElementChild?.className).toBe(style);
    expect(said().includes("None has worked since knoten was started.")).toBe(state !== "bad_connection");
  });
}

it("explains the same reasons in both languages", () => {
  expect(Object.keys(fr.sync.reasons)).toEqual(Object.keys(en.sync.reasons));
  expect(Object.keys(fr.sync.waitingReasons)).toEqual(Object.keys(en.sync.waitingReasons));
});

it("warns of notes that agents can still read on the server", async () => {
  await show({ notes_to_hide: 1 });
  expect(place.querySelector("[role=alert]")?.textContent).toContain(
    "1 note is hidden here, but perhaps not on the server yet. Agents may still be able to read it there.",
  );
});

it("says that a file may stay away for ever, after a sync that worked", async () => {
  await show({ files_to_receive: 1 });
  expect(said()).toContain("0 notes, 1 fileNot here yet. If that does not change, perhaps nobody has this file.");
  await show({ files_to_receive: 0 });
  await pass(11_000);
  expect(said()).not.toContain("perhaps nobody");
});

it("does not say so while a sync can still bring the file", async () => {
  await show({ state: "failed", files_to_receive: 1 });
  expect(said()).toContain("1 file");
  expect(said()).not.toContain("perhaps nobody");
});

it("asks again while it is seen, and never while it is hidden", async () => {
  const asked = await show({});
  await pass(9_000);
  expect(asked).toHaveBeenCalledTimes(1);
  await pass(1_500);
  expect(asked).toHaveBeenCalledTimes(2);
  asked.mockRejectedValue(new NoAnswer("cut"));
  await pass(11_000);
  expect(said()).toContain(en.errors.noAnswer);
  asked.mockImplementation(async () => ({ ...works, state: "waits", waiting: [{ ...file, needs_owner: false }] }));
  await pass(11_000);
  expect(said()).toContain("1 file must wait");
  expect(asked).toHaveBeenCalledTimes(4);
  await turn(true);
  await pass(600_000);
  expect(asked).toHaveBeenCalledTimes(4);
  await turn(false);
  expect(asked).toHaveBeenCalledTimes(5);
  await act(async () => root.render(null));
  await pass(600_000);
  expect(asked).toHaveBeenCalledTimes(5);
});

it("stays quiet if an answer comes after the page was hidden", async () => {
  const asked = await show({});
  let answerLate = () => {};
  asked.mockImplementation(() => new Promise((resolve) => (answerLate = () => resolve({ ...works }))));
  await pass(11_000);
  await turn(true);
  await act(async () => answerLate());
  await pass(600_000);
  expect(asked).toHaveBeenCalledTimes(2);
});

it("names the day unless it is today", () => {
  const yesterday = new Date(2026, 11, 25, 14, 5).toISOString();
  expect(timeOrDate(now.toISOString(), "en", now)).not.toContain("2026");
  expect(timeOrDate(yesterday, "en", now)).toBe(fullDate(yesterday, "en"));
});

it("opens the login with a click only, not with the question that repeats", async () => {
  vi.stubGlobal("fetch", async () => Response.json({ error: "unauthorized", message: "" }, { status: 401 }));
  await draw();
  await pass(21_000);
  expect(said()).toContain(en.errors.unauthorized);
  expect(loginGate.isClosed).toBe(false);
  await act(async () => place.querySelector("button")?.click());
  await pass(1_000);
  expect(loginGate.isClosed).toBe(true);
  vi.stubGlobal("fetch", async () => Response.json(works));
  await act(async () => loginGate.loggedIn());
  expect(said()).toContain(en.sync.works);
});
