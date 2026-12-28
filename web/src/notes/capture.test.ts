import { beforeEach, expect, it, vi } from "vitest";
import { ApiError } from "../api/client";
import { Capture } from "./capture";
import { FakeStore, lose, refusal } from "./fakes";

/** The inbox of the server: the texts by the ids of their notes. */
let inbox: Map<string, string>;
let store: FakeStore;
let server: { capture: ReturnType<typeof vi.fn<(text: string, id: string) => Promise<void>>> };
let capture: Capture;

beforeEach(() => {
  inbox = new Map();
  store = new FakeStore();
  server = {
    capture: vi.fn(async (text, id) => {
      if (inbox.has(id) && inbox.get(id) !== text) throw refusal(400, "invalid");
      inbox.set(id, text);
    }),
  };
  capture = new Capture(server, store, "tab1");
});
const texts = () => [...inbox.values()];
const arriveAndLose = async (text: string, id: string) => {
  inbox.set(id, text);
  lose();
};

it("makes one note, and forgets the text only then", async () => {
  capture.edit("a\r\nb");
  await capture.keep();
  expect(store.texts.size).toBe(1);
  expect(await capture.send()).toBe(true);
  expect(texts()).toEqual(["a\r\nb"]);
  expect(capture.view.text).toBe("");
  expect(store.texts.size).toBe(0);
});

it("does not make two notes after a lost answer", async () => {
  server.capture.mockImplementationOnce(arriveAndLose);
  capture.edit("look at the oak");
  expect(await capture.send()).toBe(false);
  expect(capture.view.text).toBe("look at the oak");
  expect(await capture.send()).toBe(true);
  expect(texts()).toEqual(["look at the oak"]);
  capture.edit("look at the oak"); // The same reminder once more is another entry.
  expect(await capture.send()).toBe(true);
  expect(texts()).toEqual(["look at the oak", "look at the oak"]);
});

it("does not make two notes after a crash either", async () => {
  server.capture.mockImplementationOnce(async (text, id) => {
    inbox.set(id, text);
    await new Promise(() => {});
  });
  capture.edit("look at the oak");
  void capture.send();
  await vi.waitFor(() => expect(inbox.size).toBe(1));
  const [left] = await store.all();
  const later = new Capture(server, store, "tab2");
  if (left) await later.takeUp(left);
  expect(later.view.text).toBe("look at the oak");
  expect(await later.send()).toBe(true);
  expect(texts()).toEqual(["look at the oak"]);
  expect(store.texts.size).toBe(0);
});

it("sends a text that has changed since a lost answer as another note", async () => {
  server.capture.mockImplementationOnce(arriveAndLose);
  capture.edit("first");
  await capture.send();
  capture.edit("first and second");
  expect(await capture.send()).toBe(true);
  expect(texts()).toEqual(["first", "first and second"]);
});

it("keeps what is typed during the sending", async () => {
  server.capture.mockImplementationOnce(async (text, id) => {
    inbox.set(id, text);
    capture.edit("first second");
  });
  capture.edit("first");
  await capture.send();
  expect(capture.view.text).toBe("first second");
});

it("keeps a text that the server refuses", async () => {
  server.capture.mockRejectedValueOnce(refusal(413, "over_limit"));
  capture.edit("much");
  expect(await capture.send()).toBe(false);
  expect(capture.view.error).toBeInstanceOf(ApiError);
  expect(store.bodies).toEqual(["much"]);
});

it("puts a text that is brought back behind the one that is there", async () => {
  const left = { key: "inbox/old", noteId: null, tab: "old", title: "", revision: "", at: 1 };
  capture.edit("new");
  await capture.takeUp({ ...left, changes: { body: "old" }, sentAs: "id of old" });
  expect(capture.view.text).toBe("new\n\nold");
  await capture.send();
  expect(texts()).toEqual(["new\n\nold"]);
  expect(inbox.has("id of old")).toBe(false);
});

it("takes the link to a file whose upload ended after the user had left", async () => {
  capture.append("[leaf](attachment:1)");
  capture.append("[bark](attachment:2)");
  await capture.keep();
  expect(store.bodies).toEqual(["[leaf](attachment:1)\n[bark](attachment:2)"]);
});
