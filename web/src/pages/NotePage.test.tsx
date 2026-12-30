// @vitest-environment jsdom
import "../editor/testing/dom";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { createMemoryRouter, RouterProvider } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

const world = vi.hoisted(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  Object.assign(window, { matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }) });
  return { edits: [] as string[], appended: [] as string[], finish: (_: object) => {} };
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
    open: async (id: string) => fakeNote(id),
    enter() {},
    leave() {},
    append: async (id: string, link: string) => world.appended.push(`${id}: ${link}`),
  },
}));
vi.mock("../api/client", () => ({
  ApiError: class extends Error {},
  attachmentAddress: (hash: string) => hash,
  api: { upload: () => new Promise((resolve) => (world.finish = resolve)) },
}));
vi.mock("../notes/editing", () => ({ isReadOnly: () => false, isUncertain: () => false }));
vi.mock("../components/ConflictLinks", () => ({ ConflictsOfNote: () => null }));
vi.mock("../components/LeftBehind", () => ({ TextsLeftForNote: () => null, TextsLeftForLostNote: () => null }));
vi.mock("../components/NoteDetails", () => ({ NoteDetails: () => null }));
vi.mock("../components/SaveNotices", () => ({ SaveNotices: () => null }));

import { NotePage } from "./NotePage";

let root: Root;
afterEach(() => {
  act(() => root.unmount());
  world.edits = [];
  world.appended = [];
});

const wait = () => act(() => new Promise((resolve) => setTimeout(resolve, 50)));

async function openNoteA() {
  const router = createMemoryRouter([{ path: "/notes/:id", element: <NotePage /> }], { initialEntries: ["/notes/A"] });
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
