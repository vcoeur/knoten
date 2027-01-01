// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { createMemoryRouter, RouterProvider } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, api, NoAnswer } from "../api/client";
import type { Misfit, Problem, Schema, SchemaCheck } from "../api/documents";
import { keepSchema } from "../schema/useSchema";
import { en } from "../texts/en";

vi.hoisted(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  Object.assign(window, { matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }) });
});

import { withType } from "../schema/rules";
import { testSchema } from "../schema/testing/schema";
import { ProblemsPage } from "./ProblemsPage";
import { SchemaHistoryPage } from "./SchemaHistoryPage";
import { SchemaPage } from "./SchemaPage";

const problem = (reason: string, more: Partial<Problem> = {}): Problem => ({
  ...{ property: "authors", reason, value: "", message: "said by the server" },
  ...more,
});
const misfit = (id: string, ...problems: Problem[]): Misfit => ({
  ...{ id, title: `Title of ${id}`, kind: "source", hidden: false, created: "", updated: "", deleted: null },
  ...{ problems, more_problems: 0 },
});
const check = (more: Partial<SchemaCheck> = {}): SchemaCheck => ({
  ...{ problems: [], more_problems: 0, data: [], total: 0 },
  ...more,
});
const refusal = (error: string, problems: Problem[] = []) => new ApiError(400, { error, message: "", problems }, 0);

let root: Root;
let place: HTMLElement;
let schema: Schema;

beforeEach(() => {
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true;
  };
  HTMLDialogElement.prototype.close = function () {
    this.open = false;
  };
  schema = testSchema();
  keepSchema(null);
  vi.spyOn(api, "schema").mockImplementation(async () => schema);
  vi.spyOn(api, "saveSchema").mockResolvedValue({ revision: "S2", changed: true });
  vi.spyOn(api, "checkSchema").mockResolvedValue(check());
  place = document.body.appendChild(document.createElement("div"));
  root = createRoot(place);
});
afterEach(() => {
  act(() => root.unmount());
  place.remove();
  vi.restoreAllMocks();
});

async function open(address: string) {
  const router = createMemoryRouter(
    [
      { path: "/schema", element: <SchemaPage /> },
      { path: "/schema/history", element: <SchemaHistoryPage /> },
      { path: "/problems", element: <ProblemsPage /> },
    ],
    { initialEntries: [address] },
  );
  await act(async () => root.render(<RouterProvider router={router} />));
  return router;
}
/** Longer than the page waits for the user to stop typing. */
const pause = () => act(() => new Promise((done) => setTimeout(done, 600)));
const dialog = () => place.querySelector("dialog");
const button = (name: string) => [...place.querySelectorAll("button")].find((one) => one.textContent === name);
const click = (name: string) => act(async () => button(name)?.click());
const field = (label: string) =>
  [...place.querySelectorAll("label")].find((one) => one.textContent === label)?.control as HTMLInputElement | null;
const enter = (input: HTMLInputElement | HTMLSelectElement | null, value: string) =>
  act(async () => {
    const isList = input instanceof HTMLSelectElement;
    const { prototype } = isList ? HTMLSelectElement : HTMLInputElement;
    Object.getOwnPropertyDescriptor(prototype, "value")?.set?.call(input, value);
    input?.dispatchEvent(new Event(isList ? "change" : "input", { bubbles: true }));
  });

describe("the number of notes", () => {
  it("is not shown, and never as 0, when the server has not counted them", async () => {
    await open("/schema");
    expect(place.textContent).toContain(en.notes(2));
    schema = JSON.parse(JSON.stringify(schema), (key, value) => (key === "notes" ? null : value));
    act(() => root.render(null));
    await open("/schema");
    expect(place.textContent).toContain("For book");
    expect(place.textContent).not.toMatch(/\d+ notes?/);
  });

  it.each([null, 0, 2])("does not decide whether a type can be removed: %s", async (notes) => {
    schema = withType(schema, "web", { kind: "source", type: "web", meant_for: "", requires: [], suggests: [], notes });
    vi.mocked(api.saveSchema).mockRejectedValue(
      refusal("invalid", [problem("in_use", { property: "type web", value: "web" })]),
    );
    await open("/schema?type=web");
    expect(dialog()?.textContent?.includes(en.schema.showNotes)).toBe(notes !== 0);
    expect(/\d+ notes?/.test(dialog()?.textContent ?? "")).toBe(notes === 2);
    await click(en.schema.removeType);
    await click(en.common.confirm);
    const [revision, sent] = vi.mocked(api.saveSchema).mock.calls[0];
    expect([revision, sent.kinds[0].types.map(({ type }) => type)]).toEqual(["S1", ["book"]]);
    expect(dialog()?.querySelector("[role=alert]")?.textContent).toContain(en.problems.reasons.in_use);
  });
});

describe("the type of the note of the day", () => {
  it("is sent with every change, also when there is none", async () => {
    const sent: unknown[] = [];
    vi.mocked(api.saveSchema).mockRestore();
    vi.stubGlobal("fetch", async (_path: string, { body }: RequestInit) => {
      sent.push(JSON.parse(String(body)).schema);
      return new Response('{"revision":"S2","changed":true}');
    });
    for (const today of ["journal", null]) {
      schema = testSchema({ today });
      await open("/schema?type=idea");
      await enter(field(en.schema.meantFor), "Changed");
      await pause();
      await click(en.note.save);
      expect(sent.pop()).toHaveProperty("today", today);
      act(() => root.render(null));
    }
    schema = testSchema();
    await open("/schema");
    await enter(field(en.schema.today), "");
    expect(sent.pop()).toHaveProperty("today", null);
    vi.unstubAllGlobals();
  });

  it("is chosen again on top of another change, but not against another choice", async () => {
    const now = testSchema({ revision: "S7", today: "journal" });
    vi.mocked(api.saveSchema).mockRejectedValueOnce(refusal("conflict"));
    await open("/schema");
    schema = now;
    await enter(field(en.schema.today), "idea");
    expect(vi.mocked(api.saveSchema).mock.calls.map(([revision]) => revision)).toEqual(["S1", "S7"]);
    vi.mocked(api.saveSchema).mockClear().mockRejectedValueOnce(refusal("conflict"));
    schema = testSchema({ revision: "S8", today: null });
    await enter(field(en.schema.today), "idea");
    expect(api.saveSchema).toHaveBeenCalledTimes(1);
    expect(place.querySelector("[role=alert]")?.textContent).toContain(en.errors.conflict);
  });
});

describe("the preview of a change", () => {
  it("names the notes, and looks nothing up by what was cut", async () => {
    const cut = `auth${"o".repeat(90)}…`;
    const wrong = problem("wrong_type", { property: cut, value: "[[Somebody with a long na…" });
    vi.mocked(api.checkSchema).mockResolvedValue(check({ data: [misfit("a", wrong)], total: 1 }));
    await open("/schema?type=idea");
    await enter(field(en.schema.meantFor), "Changed");
    await pause();
    expect(dialog()?.textContent).toContain(en.schema.misfits(1));
    expect(dialog()?.textContent).toContain(cut);
    expect(dialog()?.textContent).toContain(en.problems.reasons.wrong_type);
    expect(button(en.note.save)?.disabled).toBe(false);
  });

  it("stops a schema that is wrong, but a check that fails does not stop a change", async () => {
    const wrong = problem("unknown_property", { property: "type idea", value: "gone" });
    vi.mocked(api.checkSchema).mockResolvedValueOnce(check({ problems: [wrong] }));
    await open("/schema?type=idea");
    await enter(field(en.schema.meantFor), "One");
    await pause();
    expect(dialog()?.textContent).toContain(en.problems.type("idea"));
    expect(button(en.note.save)?.disabled).toBe(true);
    vi.mocked(api.checkSchema).mockRejectedValueOnce(new NoAnswer("cut"));
    await enter(field(en.schema.meantFor), "Two");
    await pause();
    expect(button(en.note.save)?.disabled).toBe(false);
  });
});

it("says that an entry of the address is not there, and that the schema cannot be read", async () => {
  await open("/schema?type=constructor");
  expect(dialog()).toBeNull();
  expect(place.textContent).toContain(en.errors.not_found);
  act(() => root.render(null));
  await open("/schema?property=date"); // Of knoten itself.
  expect(dialog()).toBeNull();
  act(() => root.render(null));
  keepSchema(null);
  vi.mocked(api.schema).mockRejectedValue(new NoAnswer("cut"));
  await open("/schema?type=idea");
  expect(place.querySelector("[role=alert]")?.textContent).toContain(en.errors.noAnswer);
});

describe("the notes to repair", () => {
  it("are shown with every problem, also one that only a newer server knows", async () => {
    const hostile = "<img src=x onerror=alert(1)>";
    vi.spyOn(api, "misfits").mockResolvedValue({
      data: [
        misfit("a", problem("missing"), problem("too_blue", { value: hostile, message: "it is too blue" })),
        { ...misfit("b", problem("constructor")), more_problems: 7 },
      ],
      total: 60,
    });
    await open("/problems");
    const links = [...place.querySelectorAll("a")].map((link) => link.getAttribute("href"));
    expect(links).toEqual(expect.arrayContaining(["/schema", "/notes/a", "/notes/b"]));
    const text = place.textContent ?? "";
    expect(text).toContain(en.problems.reasons.missing);
    expect(text).toContain(`${hostile} ${en.problems.unknown("too_blue", "it is too blue")}`);
    expect(text).toContain(en.problems.unknown("constructor", "said by the server"));
    expect(text).toContain(en.problems.more(7));
    expect(place.querySelector("img")).toBeNull();
    expect(vi.mocked(api.misfits).mock.calls[0].slice(0, 2)).toEqual([0, 25]);
  });

  it("are none, or cannot be read", async () => {
    const misfits = vi.spyOn(api, "misfits").mockResolvedValueOnce({ data: [], total: 0 });
    await open("/problems");
    expect(place.textContent).toContain(en.problems.empty);
    act(() => root.render(null));
    misfits.mockRejectedValue(new NoAnswer("cut"));
    await open("/problems");
    expect(place.querySelector("[role=alert]")?.textContent).toContain(en.errors.noAnswer);
  });
});

describe("the history of the schema", () => {
  const summary = (revision: string, parent: string | null) => ({
    ...{ revision, parent, created: "2027-01-01T00:00:00Z", author: "owner", title: "", deleted: false },
  });
  beforeEach(() => {
    const older = withType(schema, null, {
      ...{ kind: "note", type: "draft", meant_for: "", requires: [], suggests: [], notes: null },
    });
    const revisions = [summary("S1", "S0"), summary("S0", null)];
    vi.spyOn(api, "schemaRevisions").mockResolvedValue({ data: revisions as never, total: 2 });
    vi.spyOn(api, "schemaRevision").mockImplementation(
      async (revision) => ({ ...revisions.find((one) => one.revision === revision), schema: older }) as never,
    );
  });

  it("does not offer a version that the notes do not allow", async () => {
    const inUse = problem("in_use", { property: "type web" });
    vi.mocked(api.checkSchema).mockResolvedValue(check({ problems: [inUse] }));
    await open("/schema/history?revision=S0");
    await pause();
    expect(place.textContent).toContain(en.schema.takeBackInUse);
    expect(button(en.history.takeBack)?.disabled).toBe(true);
  });

  it("says so if the schema has changed when a version is brought back", async () => {
    vi.mocked(api.saveSchema).mockRejectedValue(refusal("conflict"));
    await open("/schema/history?revision=S0");
    await pause();
    await click(en.history.takeBack);
    await click(en.common.confirm);
    expect(place.querySelector("[role=alert]")?.textContent).toContain(en.errors.conflict);
    expect(place.textContent).not.toContain(en.schema.takenBack);
  });
});
