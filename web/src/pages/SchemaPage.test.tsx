// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { createMemoryRouter, RouterProvider } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, api, NoAnswer } from "../api/client";
import type { Misfit, Problem, Schema, SchemaCheck } from "../api/documents";
import { keepSchema, useKnownSchema } from "../schema/useSchema";
import { en } from "../texts/en";

vi.hoisted(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  Object.assign(window, { matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }) });
});

import { SchemaConflict } from "../components/SchemaConflict";
import type { ShownConflict } from "../notes/conflicts";
import { typeNamed, withoutProperty, withoutType, withType } from "../schema/rules";
import { testSchema } from "../schema/testing/schema";
import { conflicts } from "../session";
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

  it("takes the button to remove a type away as long as notes have it", async () => {
    await open("/schema?type=book");
    expect(dialog()?.textContent).toContain(en.schema.typeInUse(2));
    expect(button(en.schema.removeType)).toBeUndefined();
  });

  it.each([null, 0])("does not decide whether a type can be removed if it is %s", async (notes) => {
    schema = withType(schema, "web", { kind: "source", type: "web", meant_for: "", requires: [], suggests: [], notes });
    vi.mocked(api.saveSchema).mockRejectedValue(
      refusal("invalid", [problem("in_use", { property: "type web", value: "web" })]),
    );
    await open("/schema?type=web");
    expect(dialog()?.textContent?.includes(en.schema.showNotes)).toBe(notes !== 0);
    expect(dialog()?.textContent).not.toMatch(/\d+ notes?/);
    await click(en.schema.removeType);
    await click(en.common.confirm);
    const [revision, sent] = vi.mocked(api.saveSchema).mock.calls[0];
    expect([revision, sent.kinds[0].types.map(({ type }) => type)]).toEqual(["S1", ["book"]]);
    const alert = dialog()?.querySelector("[role=alert]")?.textContent;
    expect(alert).toContain(`${en.problems.type("web")}: ${en.problems.reasons.in_use}`);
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

describe("a window of the schema", () => {
  const changed = (name: string, more: object, from = schema): Schema => ({
    ...withType(from, name, { ...typeNamed(from, name), ...more } as never),
    revision: "S7",
  });

  it("goes on with the schema of now when another tab has removed what it did not touch", async () => {
    await open("/schema?type=idea");
    schema = { ...withoutProperty(schema, "rating"), revision: "S7" };
    vi.mocked(api.checkSchema).mockImplementation(async ({ properties }) =>
      check({ problems: "rating" in properties ? [problem("in_use", { property: "property rating" })] : [] }),
    );
    await enter(field(en.schema.meantFor), "Typed for a long time");
    await pause();
    await pause();
    expect(dialog()?.textContent).not.toContain(en.problems.reasons.in_use);
    expect(field(en.schema.meantFor)?.value).toBe("Typed for a long time");
    await click(en.note.save);
    const [revision, sent] = vi.mocked(api.saveSchema).mock.calls[0];
    expect([revision, "rating" in sent.properties]).toEqual(["S7", false]);
    expect(typeNamed(sent, "idea")?.meant_for).toBe("Typed for a long time");
    expect(dialog()).toBeNull();
  });

  it("tells when another tab has removed what it changes", async () => {
    await open("/schema?type=idea");
    vi.mocked(api.checkSchema).mockResolvedValueOnce(check({ problems: [problem("unknown_type")] }));
    schema = { ...withoutType(schema, "idea"), revision: "S7" };
    await enter(field(en.schema.meantFor), "Mine");
    await pause();
    await pause();
    expect(dialog()?.textContent).toContain(en.schema.entryGone);
    expect(field(en.schema.meantFor)?.value).toBe("Mine");
    expect(button(en.note.save)?.disabled).toBe(false);
  });

  it("saves by itself on top of a change to another type", async () => {
    await open("/schema?type=idea");
    await enter(field(en.schema.meantFor), "Mine");
    await pause();
    schema = changed("web", { meant_for: "Theirs" });
    vi.mocked(api.saveSchema).mockRejectedValueOnce(refusal("conflict"));
    await click(en.note.save);
    expect(dialog()).toBeNull();
    const [revision, sent] = vi.mocked(api.saveSchema).mock.calls[1];
    expect([revision, typeNamed(sent, "web")?.meant_for]).toEqual(["S7", "Theirs"]);
  });

  it("is not closed by a save of the window before it, and neither is another page", async () => {
    let answer = () => {};
    vi.mocked(api.saveSchema).mockImplementation(
      () => new Promise((done) => (answer = () => done({ revision: "S2", changed: true }))),
    );
    const startSaving = async () => {
      const router = await open("/schema?type=idea");
      await enter(field(en.schema.meantFor), "Changed");
      await pause();
      await click(en.note.save);
      await click(en.common.cancel);
      expect(dialog()).toBeNull();
      return router;
    };
    let router = await startSaving();
    await act(() => router.navigate("/schema?type=web"));
    await enter(field(en.schema.meantFor), "Just typed");
    await act(async () => answer());
    expect(field(en.schema.meantFor)?.value).toBe("Just typed");
    act(() => root.render(null));
    router = await startSaving();
    await act(() => router.navigate("/problems"));
    await act(async () => answer());
    expect(router.state.location.pathname).toBe("/problems");
  });

  it("tells that a new name is saved when the rest is refused, and so does the page", async () => {
    vi.spyOn(api, "renameInSchema").mockImplementation(async () => {
      schema = changed("idea", { type: "thought" });
      return { revision: "S7", changed: true, notes: 3 };
    });
    vi.mocked(api.saveSchema).mockRejectedValue(refusal("system"));
    await open("/schema?type=idea");
    await enter(field(en.schema.name), "thought");
    await enter(field(en.schema.meantFor), "Changed");
    await pause();
    await click(en.note.save);
    expect(dialog()?.textContent).toContain(en.schema.nameSaved("thought"));
    expect(dialog()?.textContent).not.toContain(en.schema.notSavedYet);
    await click(en.common.cancel);
    expect(place.querySelector('a[href="/schema?type=thought"]')).not.toBeNull();
    expect(place.querySelector('a[href="/schema?type=idea"]')).toBeNull();
  });

  it("counts a name that is chosen in a list and not added", async () => {
    await open("/schema?type=idea");
    const list = (name: string) =>
      dialog()?.querySelector<HTMLSelectElement>(`[aria-label="${en.schema.addTo(name)}"]`) ?? null;
    await enter(list(en.schema.requires), "url");
    await enter(list(en.schema.suggests), "rating");
    await pause();
    await click(en.note.save);
    expect(typeNamed(vi.mocked(api.saveSchema).mock.calls[0][1], "idea")).toMatchObject({
      requires: ["url"],
      suggests: ["rating"],
    });
    await open("/schema?property=authors");
    await enter(list(en.schema.leadsTo), "topic");
    await pause();
    await click(en.note.save);
    const { authors } = vi.mocked(api.saveSchema).mock.calls[1][1].properties;
    expect(authors.to).toEqual({ kind: "entity", types: ["person", "topic"] });
  });

  it("has the name of what it changes, and ties a name that is taken to its field", async () => {
    await open("/schema?type=idea");
    expect(dialog()?.getAttribute("aria-label")).toContain("idea");
    await enter(field(en.schema.name), "web");
    const described = field(en.schema.name)?.getAttribute("aria-describedby") ?? "";
    expect(document.getElementById(described)?.textContent).toBe(en.schema.nameTaken);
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

const TodayOfBar = () => <p id="today">{String(useKnownSchema()?.today)}</p>;

describe("a conflict of the schema", () => {
  const onSettled = vi.fn();
  const draft = { kind: "note", type: "draft", meant_for: "", requires: [], suggests: [], notes: null };
  /** It has a type that the schema now lacks, lacks one, and has another `today`. */
  const other = () => ({ ...withoutType(withType(schema, null, draft), "web"), today: null });
  const show = async () => {
    vi.spyOn(api, "schemaRevision").mockResolvedValue({ schema: other() } as never);
    const shown = { other: { revision: "C1" } } as unknown as ShownConflict;
    await act(async () =>
      root.render(
        <>
          <TodayOfBar />
          <SchemaConflict shown={shown} onSettled={onSettled} onFailure={() => {}} />
        </>,
      ),
    );
    await pause();
  };
  const group = (name: string) =>
    [...place.querySelectorAll("fieldset")].find((one) => one.querySelector("legend")?.textContent === name);
  const isTaken = (name: string) => group(name)?.querySelectorAll<HTMLInputElement>("input")[1]?.checked;
  beforeEach(() => void onSettled.mockReset());

  it("takes what only the other version has at first, and keeps the rest", async () => {
    await show();
    const names = [en.problems.type("draft"), en.problems.type("web"), en.schema.today];
    expect(names.map(isTaken)).toEqual([true, false, false]);
  });

  it("lets the whole page know the schema once it is settled", async () => {
    vi.spyOn(conflicts, "keepCurrent").mockResolvedValue(undefined);
    await show();
    await act(async () => group(en.schema.today)?.querySelectorAll("input")[1]?.click());
    await pause();
    vi.mocked(api.saveSchema).mockImplementation(async (_, next) => {
      schema = { ...next, revision: "S2" };
      return { revision: "S2", changed: true };
    });
    expect(place.querySelector("#today")?.textContent).toBe("journal");
    await click(en.schemaConflict.save(2));
    expect(onSettled).toHaveBeenCalledTimes(1);
    expect(place.querySelector("#today")?.textContent).toBe("null");
  });

  it("does not say that nothing is saved if only the other version could not be removed", async () => {
    vi.spyOn(conflicts, "keepCurrent").mockRejectedValue(refusal("conflict"));
    await show();
    await click(en.schemaConflict.save(1));
    expect(api.saveSchema).toHaveBeenCalledTimes(1);
    expect(onSettled).not.toHaveBeenCalled();
    expect(place.textContent).not.toContain(en.schemaConflict.changed);
    expect(place.textContent).toContain(`${en.schemaConflict.saved} ${en.schemaConflict.notRemoved}`);
  });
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

  it("say which types a link allows, why a year is no date, and that the update can be the cause", async () => {
    const elsewhere = problem("wrong_type", { value: "[[Nobody]]" });
    const year = problem("not_a_date", { property: "date", value: "2023" });
    vi.spyOn(api, "misfits").mockResolvedValue({ data: [misfit("a", elsewhere, year)], total: 1 });
    await open("/problems");
    keepSchema(schema);
    await act(async () => {});
    expect(place.textContent).toContain(en.problems.allowed("entity: person"));
    expect(place.textContent).toContain(en.problems.dateAsNumber);
    expect(place.textContent).not.toContain(en.problems.reasons.not_a_date);
    expect(place.textContent).toContain("knoten convert");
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

  it("calls the first version the one that knoten starts with, without a date", async () => {
    await open("/schema/history?revision=S0");
    await pause();
    expect(place.textContent?.split(en.schema.firstVersion)).toHaveLength(3); // In the list, and above the version.
    expect(place.querySelectorAll("nav time")).toHaveLength(1);
    vi.mocked(api.saveSchema).mockRejectedValue(refusal("system"));
    await click(en.history.takeBack);
    await click(en.common.confirm);
    expect(place.textContent).toContain(en.schema.takeBackFirstFailed);
  });

  it("looks again if the schema has changed since, instead of refusing a version", async () => {
    await open("/schema/history");
    schema = testSchema({ revision: "S7" });
    vi.mocked(api.checkSchema).mockResolvedValueOnce(check({ problems: [problem("in_use")] }));
    await act(async () => place.querySelector<HTMLElement>('a[href*="revision=S0"]')?.click());
    await pause();
    await pause();
    expect(place.textContent).not.toContain(en.schema.takeBackInUse);
    expect(button(en.history.takeBack)?.disabled).toBe(false);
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
