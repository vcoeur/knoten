// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { api, type LoadedNote } from "../api/client";
import type { RevisionSummary } from "../api/documents";
import type { EditingView, NoteEditing } from "../notes/editing";
import { en } from "../texts/en";

vi.hoisted(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  Object.assign(window, { matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }) });
});

import { SaveNotices } from "./SaveNotices";

let root: Root;
afterEach(() => {
  act(() => root.unmount());
  vi.restoreAllMocks();
});

const theirs: LoadedNote = {
  summary: { id: "A", title: "Oak", kind: "note", hidden: false, created: "", updated: "", deleted: null },
  revision: "THEIRS",
  content: { title: "Oak", kind: "note", body: "theirs\n", aliases: [], hidden: false, properties: [] },
};

const view: EditingView = {
  base: theirs,
  draft: { ...theirs.content, body: "mine\n" },
  isDirty: true,
  canAgentsRead: false,
  activity: { step: "idle" },
  decision: { kind: "conflict", theirs, changedBy: "THEIRS" },
  comparedWith: null,
  browserKeepsText: true,
};

it("says that sync has changed a note that is open", async () => {
  const asked = vi
    .spyOn(api, "revision")
    .mockResolvedValue({ summary: { author: "sync" } as RevisionSummary, content: theirs.content });
  const parent = document.body.appendChild(document.createElement("div"));
  root = createRoot(parent);
  await act(async () =>
    root.render(<SaveNotices editing={{} as NoteEditing} view={view} editor={{ current: null }} />),
  );
  expect(asked.mock.calls).toEqual([["THEIRS"]]);
  const notice = parent.querySelector("[role=alert]")?.textContent;
  expect(notice).toContain(en.saving.conflict.sync);
  expect(notice).toContain(en.saving.nothingLost);
});
