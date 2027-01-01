// @vitest-environment jsdom
import "../editor/testing/dom";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { createMemoryRouter, RouterProvider } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import type { OpenLink } from "../components/PropertiesForm";
import { testSchema } from "../schema/testing/schema";

import { en } from "../texts/en";

const world = vi.hoisted(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  Object.assign(window, { matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }) });
  return {
    edits: [] as string[],
    appended: [] as string[],
    finish: (_: object) => {},
    consulted: [] as string[],
    created: (_: object) => {},
  };
});

function fakeNote(id: string) {
  const summary = { id, title: id, kind: "note" };
  const view = {
    draft: { title: id, body: `text of ${id}\n` },
    base: { summary, revision: 1 },
    activity: { step: "idle" },
    isDirty: false,
  };
  const edit = ({ body }: { body?: string }) => world.edits.push(`${id}: ${body}`);
  return { id, view, subscribe: () => () => {}, edit, save: async () => true };
}

vi.mock("../session", () => ({
  openNotes: {
    open: async (id: string) => {
      if (id === "lost") throw new Error("lost");
      return fakeNote(id);
    },
    enter() {},
    leave() {},
    append: async (id: string, link: string) => world.appended.push(`${id}: ${link}`),
  },
}));
vi.mock("../api/client", () => ({
  ApiError: class extends Error {},
  NoAnswer: class extends Error {},
  attachmentAddress: (hash: string) => hash,
  api: {
    upload: () => new Promise((resolve) => (world.finish = resolve)),
    links: async () => ({ data: [], total: 0 }),
    remove: async () => ({}),
    create: () => new Promise((resolve) => (world.created = resolve)),
    schema: async () => testSchema(),
    consult: async (id: string) => {
      world.consulted.push(id);
      throw new Error("the page must not care");
    },
  },
}));
vi.mock("../notes/editing", () => ({ isReadOnly: () => false, isUncertain: () => false }));
vi.mock("../components/ConflictLinks", () => ({ ConflictsOfNote: () => null }));
vi.mock("../components/LeftBehind", () => ({ TextsLeftForNote: () => null, TextsLeftForLostNote: () => null }));
vi.mock("../components/NoteDetails", () => ({
  NoteDetails: ({ openLink }: { openLink: OpenLink }) => (
    <button type="button" onClick={() => openLink({ missingTitle: "Elm" }, false)}>
      missing link
    </button>
  ),
}));
vi.mock("../components/SaveNotices", () => ({ SaveNotices: () => null }));

import { NotePage } from "./NotePage";

let root: Root;
afterEach(() => {
  act(() => root.unmount());
  world.edits = [];
  world.appended = [];
  world.consulted = [];
});

const wait = () => act(() => new Promise((resolve) => setTimeout(resolve, 50)));

async function openNoteA() {
  const router = createMemoryRouter(
    [
      { path: "/notes/:id", element: <NotePage /> },
      { path: "*", element: null },
    ],
    { initialEntries: ["/notes/A"] },
  );
  const parent = document.body.appendChild(document.createElement("div"));
  root = createRoot(parent);
  act(() => root.render(<RouterProvider router={router} />));
  await wait();
  return { router, parent };
}

const answer = { hash: "a".repeat(64), name: "f.txt", media_type: "text/plain", link: "[f.txt](attachment:x)" };
const file = new File(["x"], "f.txt");

it("puts the link of an attached file into the note where it was attached", async () => {
  const { router, parent } = await openNoteA();
  const input = parent.querySelector("input[type=file]") as HTMLInputElement;
  Object.defineProperty(input, "files", { value: [file] });
  act(() => void input.dispatchEvent(new Event("change", { bubbles: true })));
  await act(() => router.navigate("/notes/B"));
  await wait();
  expect(parent.querySelector(".cm-content")?.textContent).toContain("text of B");
  world.finish(answer);
  await wait();
  expect(world.edits).toEqual([]);
  expect(world.appended).toEqual(["A: [f.txt](attachment:x)"]);
});

it("puts the link of a file dropped into the text into the same note", async () => {
  const { router, parent } = await openNoteA();
  const paste = Object.assign(new Event("paste", { bubbles: true, cancelable: true }), {
    clipboardData: { files: [file], getData: () => "" },
  });
  act(() => void parent.querySelector(".cm-content")?.dispatchEvent(paste));
  await act(() => router.navigate("/notes/B"));
  await wait();
  world.finish(answer);
  await wait();
  expect(world.edits).toEqual([]);
  expect(world.appended).toEqual([`A: [f.txt](attachment:${answer.hash})`]);
});

it("tells the server of each opening of a note once, and not of one that failed", async () => {
  const { router, parent } = await openNoteA();
  expect(world.consulted).toEqual(["A"]);
  await act(() => router.navigate("/notes/A?focus=start"));
  await act(() => router.navigate("/notes/lost"));
  await wait();
  expect(world.consulted).toEqual(["A"]);
  await act(() => router.navigate("/notes/B"));
  await wait();
  await act(() => router.navigate("/notes/A"));
  await wait();
  expect(world.consulted).toEqual(["A", "B", "A"]);
  expect(parent.querySelector("[role=alert]")).toBeNull();
});

it("does not count a note in a tab that nobody has looked at yet", async () => {
  let isHidden = true;
  Object.defineProperty(document, "hidden", { configurable: true, get: () => isHidden });
  const { router } = await openNoteA();
  await act(() => router.navigate("/notes/B"));
  await wait();
  expect(world.consulted).toEqual([]);
  isHidden = false;
  document.dispatchEvent(new Event("visibilitychange"));
  document.dispatchEvent(new Event("visibilitychange"));
  expect(world.consulted).toEqual(["B"]);
});

const click = (parent: Element, name: string) =>
  act(async () => {
    const buttons = [...parent.querySelectorAll("button")];
    buttons.find((one) => (one.ariaLabel ?? one.textContent) === name || one.textContent === name)?.click();
  });

it("leads to the list of all notes after the note was deleted", async () => {
  const { router, parent } = await openNoteA();
  await click(parent, en.common.delete);
  await click(parent, en.common.confirm);
  await wait();
  expect(router.state.location.pathname).toBe("/notes");
});

it("stays if the user has closed the window that makes a missing note before that is done", async () => {
  HTMLDialogElement.prototype.showModal ??= () => {};
  HTMLDialogElement.prototype.close ??= () => {};
  const { router, parent } = await openNoteA();
  for (const [button, address] of [
    [en.common.cancel, "/notes/A"],
    [null, "/notes/elm"],
  ] as const) {
    await click(parent, "missing link");
    await click(parent, en.note.toInbox);
    if (button) await click(parent, button);
    await act(async () => world.created({ id: "elm" }));
    await wait();
    expect(router.state.location.pathname).toBe(address);
    expect(parent.querySelector("dialog")).toBeNull();
  }
});
