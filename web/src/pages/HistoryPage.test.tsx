// @vitest-environment jsdom
import { expect, it, vi } from "vitest";
import { en } from "../texts/en";
import { fr } from "../texts/fr";

vi.hoisted(() => {
  Object.assign(window, { matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }) });
});
vi.mock("../session", () => ({ openNotes: {} }));
vi.mock("../components/ReadOnlyText", () => ({ ReadOnlyText: () => null }));

import { describeAuthor } from "../components/Revisions";

it("names sync and a conflict as the author of a version, without saying whose versions met", () => {
  const asItIs = (name: string) => name;
  const conflict = "conflict:01a2b0dd-88cd-720a-887e-0e38af9330d6";
  expect(describeAuthor("sync", en, asItIs)).toBe("Sync");
  expect(describeAuthor(conflict, en, asItIs)).toBe("Conflict during sync");
  expect(describeAuthor("sync", fr, asItIs)).toBe("Synchronisation");
  expect(describeAuthor(conflict, fr, asItIs)).toBe("Conflit de synchronisation");
});
