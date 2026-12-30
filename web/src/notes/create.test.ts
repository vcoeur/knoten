import { beforeEach, expect, it, vi } from "vitest";
import { ApiError, api, type LoadedNote } from "../api/client";
import type { SavedNote } from "../api/documents";
import type { NoteContent } from "./content";
import { createWithContent } from "./create";

const content: NoteContent = { title: "Oak", kind: "note", body: "", aliases: [], hidden: true, properties: [] };
const taken = new ApiError(409, { error: "title_taken", message: "", taken_by: "other" }, 0);

let there: NoteContent;
beforeEach(() => {
  vi.restoreAllMocks();
  there = content;
  vi.spyOn(api, "read").mockImplementation(async () => ({ content: there }) as LoadedNote);
});

it("takes a note for an earlier try only if all of it is the same", async () => {
  vi.spyOn(api, "create").mockRejectedValue(taken);
  expect(await createWithContent(content)).toBe("other");
  for (const difference of [{ aliases: ["Quercus"] }, { hidden: false }, { properties: [["a", "1"]] }]) {
    await expect(createWithContent({ ...content, ...difference } as NoteContent)).rejects.toBe(taken);
  }
});

it("makes a text of a property value that is not finished", async () => {
  const create = vi.spyOn(api, "create").mockResolvedValue({ id: "new" } as SavedNote);
  await createWithContent({
    ...content,
    properties: [
      ["data", '{"a": '],
      ["n", "1.50"],
    ],
  });
  expect(create.mock.calls[0]?.[0].properties).toEqual([
    ["data", '"{\\"a\\": "'],
    ["n", "1.50"],
  ]);
});
