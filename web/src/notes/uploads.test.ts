import { expect, it } from "vitest";
import { Uploads } from "./uploads";

const note = () => ({ id: "oak", title: "Oak" });

it("counts an upload until it has ended, and names one that failed after its page was left", async () => {
  const uploads = new Uploads();
  let end = () => {};
  const waiting = new Promise<void>((resolve) => {
    end = resolve;
  });
  let isShown = true;
  const fail = async () => {
    await waiting;
    throw new Error("cut");
  };
  const first = uploads.follow("leaf.txt", note, () => isShown, fail);
  const second = uploads.follow("bark.txt", note, () => true, fail); // The page says itself what has failed.
  const third = uploads.follow(
    "root.txt",
    note,
    () => isShown,
    () => waiting,
  );
  expect(uploads.keys.length).toBe(3);
  isShown = false;
  end();
  await expect(first).rejects.toThrow("cut");
  await expect(second).rejects.toThrow("cut");
  await third;
  expect(uploads.keys).toEqual([]);
  expect(uploads.failed).toMatchObject([{ file: "leaf.txt", note: { title: "Oak" } }]);
  uploads.dismiss(uploads.failed[0]?.key ?? "");
  expect(uploads.failed).toEqual([]);
});

it("tells when an upload begins and ends", async () => {
  const uploads = new Uploads();
  const counts: number[] = [];
  uploads.subscribe(() => counts.push(uploads.keys.length));
  const isShown = () => true;
  await uploads.follow("leaf.txt", note, isShown, async () => {});
  expect(counts).toEqual([1, 0]);
});

it("does not count what the user has agreed to lose", () => {
  const uploads = new Uploads();
  void uploads.follow(
    "leaf.txt",
    note,
    () => true,
    () => new Promise(() => {}),
  );
  uploads.forgetRunning();
  expect(uploads.keys).toEqual([]);
});
