import { afterEach, expect, it, vi } from "vitest";
import { Unanswered } from "./unanswered";

afterEach(() => vi.unstubAllGlobals());

function keep(text: string | null) {
  vi.stubGlobal("sessionStorage", { getItem: () => text, setItem: () => {} });
}

it("starts with nothing if the storage of the browser is damaged", () => {
  for (const damaged of [
    null,
    "",
    "{",
    "null",
    "7",
    '"text"',
    "{}",
    '{"oak":"r1"}',
    "[null]",
    "[7]",
    "[[]]",
    '[["oak"]]',
  ]) {
    keep(damaged);
    const unanswered = new Unanswered();
    expect(unanswered.has("oak", "r1"), String(damaged)).toBe(false);
    unanswered.add("oak", "r1");
    expect(unanswered.has("oak", "r1")).toBe(true);
  }
});

it("keeps what can still be read", () => {
  keep('[["oak","r1"],["elm",7],null,["ash","r2","r3"]]');
  const unanswered = new Unanswered();
  expect(unanswered.has("oak", "r1")).toBe(true);
  expect(unanswered.has("ash", "r2")).toBe(false);
});
