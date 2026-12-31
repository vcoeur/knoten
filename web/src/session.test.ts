// @vitest-environment jsdom
import { afterAll, beforeAll, beforeEach, expect, it, vi } from "vitest";

vi.hoisted(() => {
  Object.assign(window, { matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }) });
});

import { loginGate } from "./api/loginGate";
import { tellPresence } from "./session";

let isLoggedIn = true;
let isHidden = false;
let said: string[] = [];
const beacons: { path: string; body: Blob }[] = [];

// The page is one for all tests, as in a browser: what it listens to stays.
beforeAll(async () => {
  vi.useFakeTimers();
  Object.defineProperty(document, "hidden", { configurable: true, get: () => isHidden });
  vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
    said.push(`${init.method} ${path} ${JSON.parse(String(init.body)).page}`);
    return isLoggedIn ? Response.json({ here: true }) : Response.json({ error: "unauthorized" }, { status: 401 });
  });
  Object.assign(navigator, {
    sendBeacon: (path: string, body: Blob) => {
      beacons.push({ path, body });
      return true;
    },
  });
  tellPresence();
  await vi.advanceTimersByTimeAsync(0);
});
afterAll(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});
beforeEach(() => {
  isLoggedIn = true;
  isHidden = false;
});

const readText = (body: Blob) =>
  new Promise<string>((resolve) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result));
    reader.readAsText(body);
  });
const pass = (time: number) => vi.advanceTimersByTimeAsync(time);
/** The names with which the page has said since the last question that it is here. */
function names(): string[] {
  const found = said.map((line) => line.replace("POST /api/v2/pages/here ", ""));
  said = [];
  return found;
}
const turn = (name: "pagehide" | "pageshow", persisted: boolean) =>
  window.dispatchEvent(Object.assign(new Event(name), { persisted }));

let firstName = "";

it("says at once that it is here, and again each minute", async () => {
  const [name = "", ...more] = names();
  firstName = name;
  expect(name).toMatch(/^\d+-\d+$/);
  expect(more).toEqual([]);
  await pass(59_000);
  expect(names()).toEqual([]);
  await pass(1_000);
  expect(names()).toEqual([name]);
});

it("says it when the user comes back to it, not when it is hidden", async () => {
  isHidden = true;
  document.dispatchEvent(new Event("visibilitychange"));
  expect(names()).toEqual([]);
  isHidden = false;
  document.dispatchEvent(new Event("visibilitychange"));
  expect(names()).toEqual([firstName]);
});

it("does not open the login, and says it as soon as the user has logged in", async () => {
  isLoggedIn = false;
  await pass(60_000);
  expect(names()).toEqual([firstName]);
  expect(loginGate.isClosed).toBe(false);
  void loginGate.waitForLogin(true);
  expect(names()).toEqual([]);
  isLoggedIn = true;
  loginGate.loggedIn();
  expect(names()).toEqual([firstName]);
});

it("says no goodbye when the browser only asks whether to leave", () => {
  window.dispatchEvent(new Event("beforeunload", { cancelable: true }));
  expect(beacons).toEqual([]);
  expect(said).toEqual([]);
});

it("says goodbye when it goes, and comes back with a new name", async () => {
  turn("pageshow", false); // Every page gets this once it is loaded.
  expect(names()).toEqual([]);
  turn("pagehide", true);
  turn("pageshow", true);
  const [name = ""] = names();
  expect(name).toMatch(/^\d+-\d+$/);
  expect(name).not.toBe(firstName);
  turn("pagehide", false);
  expect(said).toEqual([]);
  vi.useRealTimers(); // Reading a Blob needs them.
  expect(beacons.map(({ path, body }) => [path, body.type])).toEqual([
    ["/api/v2/pages/gone", "application/json"],
    ["/api/v2/pages/gone", "application/json"],
  ]);
  const texts = await Promise.all(beacons.map(({ body }) => readText(body)));
  expect(texts.map((text) => JSON.parse(text))).toEqual([{ page: firstName }, { page: name }]);
});
