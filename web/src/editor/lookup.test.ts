import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { Lookup } from "./lookup";

beforeEach(() => void vi.useFakeTimers());
afterEach(() => void vi.useRealTimers());

it("asks for four at a time, the last wanted first", async () => {
  const answers = new Map<string, (value: string) => void>();
  const ask = vi.fn((key: string) => new Promise<string>((resolve) => answers.set(key, resolve)));
  const lookup = new Lookup(ask, () => {});
  for (const key of ["a", "b", "c", "d", "e", "f"]) lookup.get(key);
  await vi.advanceTimersByTimeAsync(0);
  expect(ask.mock.calls.flat()).toEqual(["a", "b", "c", "d"]);
  answers.get("b")?.("B");
  await vi.advanceTimersByTimeAsync(0);
  expect(ask.mock.calls.flat()).toEqual(["a", "b", "c", "d", "f"]);
  expect(lookup.peek("b")).toEqual({ state: "found", value: "B" });
});

it("tells once about the answers that arrive together", async () => {
  const changed = vi.fn();
  const lookup = new Lookup(async (key: string) => key, changed);
  for (const key of ["a", "b", "c"]) lookup.get(key);
  await vi.advanceTimersByTimeAsync(100);
  expect(changed).toHaveBeenCalledOnce();
});

it("asks again only after a while, and never for what was found", async () => {
  const ask = vi.fn(async (key: string) => {
    if (key === "failed") throw new Error();
    return key === "found" ? key : null;
  });
  const lookup = new Lookup(ask, () => {});
  const get = async () => {
    const states = ["found", "missing", "failed"].map((key) => lookup.get(key).state);
    await vi.advanceTimersByTimeAsync(100);
    return states;
  };
  expect(await get()).toEqual(["waiting", "waiting", "waiting"]);
  expect(await get()).toEqual(["found", "missing", "failed"]);
  expect(ask).toHaveBeenCalledTimes(3);
  await vi.advanceTimersByTimeAsync(60_000);
  await get();
  expect(ask.mock.calls.flat().slice(3).sort()).toEqual(["failed", "missing"]);
});
