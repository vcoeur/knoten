import { expect, it } from "vitest";
import { newNoteId, newRevisionId } from "./newIds";

it("makes ids in the form that the server takes", () => {
  const revisions = Array.from({ length: 1000 }, newRevisionId);
  const notes = Array.from({ length: 1000 }, newNoteId);
  expect(revisions.filter((id) => !/^[A-Z2-7]{26}$/.test(id))).toEqual([]);
  expect(
    notes.filter((id) => !/^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(id)),
  ).toEqual([]);
  expect(new Set([...revisions, ...notes]).size).toBe(2000);
  expect(Number.parseInt((notes[0] ?? "").replace("-", "").slice(0, 12), 16)).toBeCloseTo(Date.now(), -5);
});
