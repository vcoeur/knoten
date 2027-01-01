// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, NoAnswer } from "../api/client";
import type { NoteLink, NoteSummary, Problem, Schema } from "../api/documents";
import { NoteLinks } from "../noteLinks";
import type { Property } from "../notes/content";
import type { EditingView, NoteEditing } from "../notes/editing";
import { keepSchema } from "../schema/useSchema";
import { en } from "../texts/en";

vi.hoisted(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  Object.assign(window, { matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }) });
});

import { problemsOf } from "../schema/fit";
import { testSchema } from "../schema/testing/schema";

vi.mock("../schema/fit", { spy: true });

import { typeIn } from "./KindAndType";
import { NoteDetails } from "./NoteDetails";
import { PropertiesForm } from "./PropertiesForm";
import type { AttachFile } from "./ValueField";

const summary = (id: string, title: string): NoteSummary => ({
  id,
  title,
  kind: "note",
  hidden: false,
  created: "",
  updated: "",
  deleted: null,
});
const hash = (sign: string) => sign.repeat(64);

let root: Root;
let place: HTMLElement;
let properties: Property[];
let isReadOnly: boolean;
let schema: Schema | null;
let kind: string;
let problems: Problem[];
const attachFile = vi.fn<AttachFile>();
const resolve = vi.fn<(title: string) => Promise<NoteSummary | null>>();
const openLink = vi.fn();
let links: NoteLinks;
/** What the server lists as the links of the note when it is opened. */
let listed: NoteLink[];
const link = (target: string, note: NoteSummary | null = null): NoteLink => ({ target, heading: "", text: "", note });

beforeEach(() => {
  vi.mocked(problemsOf).mockClear();
  isReadOnly = false;
  schema = null;
  kind = "note";
  problems = [];
  keepSchema(null);
  attachFile.mockReset();
  vi.spyOn(api, "schema").mockImplementation(async () => schema ?? Promise.reject(new NoAnswer("")));
  resolve.mockReset().mockImplementation(async (title) => (title === "Oak" ? summary("oak", "Oak") : null));
  openLink.mockReset();
  listed = [];
  vi.spyOn(api, "resolve").mockImplementation((title) => resolve(title));
  vi.spyOn(api, "links").mockImplementation(async (_, offset) => ({
    data: listed.slice(offset, offset + 200),
    total: listed.length,
  }));
  vi.spyOn(api, "attachment").mockImplementation(async (hash) =>
    hash.startsWith("f") ? { hash, name: "leaf.pdf", media_type: "application/pdf", size: 9, link: "" } : null,
  );
  place = document.body.appendChild(document.createElement("div"));
  root = createRoot(place);
});
afterEach(() => {
  act(() => root.unmount());
  place.remove();
  vi.restoreAllMocks();
});

/** Draws the form as the page of a note does: what is typed comes back as the new value. */
function draw() {
  root.render(
    <MemoryRouter>
      <PropertiesForm
        properties={properties}
        schema={schema}
        kind={kind}
        type={typeIn(properties)}
        problems={problems}
        isReadOnly={isReadOnly}
        onChange={(next) => {
          properties = next;
          draw();
        }}
        links={links}
        openLink={openLink}
        attachFile={attachFile}
      />
    </MemoryRouter>,
  );
}
/** Answers arrive a moment later, all at once. */
const settle = () => act(() => new Promise((done) => setTimeout(done, 40)));
async function show(...shown: Property[]) {
  properties = shown;
  links = new NoteLinks("note");
  act(draw);
  await settle();
}

const anchors = () => [...place.querySelectorAll("a")];
const addresses = () => anchors().map((one) => [one.textContent, one.getAttribute("href")]);
const labelled = (label: string) => place.querySelector<HTMLInputElement>(`[aria-label="${label}"]`);
const pencil = (name: string) => labelled(`Edit: ${name}`) as unknown as HTMLButtonElement | null;
const field = () => place.querySelector<HTMLInputElement>("input.w-full");
const click = (element: HTMLElement | null, options: MouseEventInit = {}) =>
  act(
    async () => void element?.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, ...options })),
  );
function type(input: HTMLInputElement | null, value: string) {
  act(() => {
    input?.focus();
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")?.set?.call(input, value);
    input?.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

describe("a property with links", () => {
  it("shows them, and says which one has no note", async () => {
    await show(
      ["tree", '"[[Oak]]"'],
      ["trees", '["[[Oak|the tree]], old", "[[Elm]]", "", "plain"]'],
      ["year", "2023"],
      ["place", '"garden"'],
    );
    expect(addresses()).toEqual([
      ["Oak", "/notes/oak"],
      ["the tree", "/notes/oak"],
      ["Elm", "/notes?q=Elm"],
    ]);
    expect(anchors().map((one) => [one.className, one.title])).toEqual([
      ["link", "Open “Oak”"],
      ["link", "Open “Oak”"],
      ["link-missing", "There is no note “Elm” yet. Click to create it."],
    ]);
    expect([...(labelled("trees")?.children ?? [])].map((line) => line.textContent)).toEqual([
      "the tree, old",
      "Elm",
      "plain",
    ]);
    expect([...place.querySelectorAll<HTMLInputElement>("input.w-full")].map(({ value }) => value)).toEqual([
      "2023",
      "garden",
    ]);
    expect([pencil("tree"), pencil("year"), pencil("place")].map((one) => one !== null)).toEqual([true, false, false]);
    expect(resolve).toHaveBeenCalledTimes(2);
  });

  it("offers to create a missing note, but opens one that was created since", async () => {
    listed = [link("Elm")];
    await show(["tree", '"[[Elm]]"']);
    expect(anchors()[0].className).toBe("link-missing");
    expect(resolve).not.toHaveBeenCalled();
    await click(anchors()[0]);
    expect(openLink.mock.lastCall).toEqual([{ missingTitle: "Elm" }, false]);
    resolve.mockResolvedValue(summary("elm", "Elm"));
    await click(anchors()[0]);
    expect(openLink.mock.lastCall).toEqual([{ id: "elm" }, false]);
    await settle();
    expect(addresses()).toEqual([["Elm", "/notes/elm"]]);
  });

  it("leaves a click for another tab to the browser", async () => {
    await show(["tree", '"[[Elm]]"']);
    const stop = (event: Event) => event.preventDefault(); // jsdom cannot open one.
    window.addEventListener("click", stop);
    await click(anchors()[0], { ctrlKey: true });
    window.removeEventListener("click", stop);
    expect(openLink).not.toHaveBeenCalled();
  });

  it("says so if the server does not answer, and tries again with a click", async () => {
    resolve.mockRejectedValue(new NoAnswer("cut"));
    await show(["tree", '"[[Oak]]"']);
    expect(anchors()[0].className).toBe("link");
    await click(anchors()[0]);
    expect(place.querySelector("[role=alert]")?.textContent).toContain(en.errors.noAnswer);
    expect(openLink).not.toHaveBeenCalled();
    resolve.mockResolvedValue(summary("oak", "Oak"));
    await click(anchors()[0]);
    expect(place.querySelector("[role=alert]")).toBeNull();
    expect(openLink.mock.lastCall).toEqual([{ id: "oak" }, false]);
  });

  it("opens a file under its name, and tells that one is missing", async () => {
    await show(["pdf", `"attachment:${hash("f")}"`], ["lost", `["attachment:${hash("0")}"]`]);
    expect(addresses()).toEqual([["leaf.pdf", `/api/v2/attachments/${hash("f")}/content`]]);
    expect(anchors()[0].rel).toBe("noopener noreferrer");
    expect(labelled("lost")?.textContent).toBe(`${en.note.missingFile} 000000000000…`);
  });

  it("can be followed when the note cannot be changed", async () => {
    isReadOnly = true;
    await show(["tree", '"[[Oak]]"'], ["other", '"[[Elm]]"']);
    expect(pencil("tree")?.matches(":disabled")).toBe(true);
    expect(anchors()[0].getAttribute("href")).toBe("/notes/oak");
    await click(anchors()[1]);
    expect(openLink.mock.lastCall).toEqual([{ missingTitle: "Elm" }, false]);
  });

  it("shows its links again when the note goes to the trash while its field is open", async () => {
    await show(["tree", '"[[Oak]]"']);
    await click(pencil("tree"));
    expect(anchors()).toEqual([]);
    isReadOnly = true;
    act(draw);
    await settle();
    expect(addresses()).toEqual([["Oak", "/notes/oak"]]);
    expect(pencil("tree")?.getAttribute("aria-pressed")).toBe("false");
  });

  it("shows a web address as before, also one that looks like a link", async () => {
    await show(["site", '"https://example.org/[[Oak]]"']);
    expect(field()?.value).toBe("https://example.org/[[Oak]]");
    expect(anchors().map((one) => one.getAttribute("href"))).toEqual(["https://example.org/[[Oak]]"]);
    expect(pencil("site")).toBeNull();
  });
});

describe("the pencil", () => {
  it("brings the fields back, keeps the focus, and loses nothing that was typed", async () => {
    await show(["tree", '"[[Oak]]"']);
    const button = pencil("tree");
    button?.focus();
    expect(button?.getAttribute("aria-pressed")).toBe("false");
    await click(button);
    expect(document.activeElement).toBe(button);
    expect(button?.getAttribute("aria-pressed")).toBe("true");
    expect(field()?.value).toBe("[[Oak]]");
    type(field(), "[[Oak]] and [[Elm]]");
    await click(button);
    await settle();
    expect(properties).toEqual([["tree", '"[[Oak]] and [[Elm]]"']]);
    expect(addresses().map(([text]) => text)).toEqual(["Oak", "Elm"]);
  });

  it("is the only way back to the links: neither typing one, nor saving, nor sync takes the field away", async () => {
    await show(["tree", '"oak"']);
    const input = field();
    type(input, "[[Oak]]");
    await settle();
    expect(field()).toBe(input);
    expect(document.activeElement).toBe(input);
    // The server has tidied up the note, and then sync has changed the property.
    properties = [
      ["tree", '"[[Oak]]"'],
      ["new", "1"],
    ];
    act(draw);
    expect(field()).toBe(input);
    properties = [["tree", '"[[Oak]], [[Elm]]"']];
    act(draw);
    expect(field()).toBe(input);
    expect(input?.value).toBe("[[Oak]], [[Elm]]");
    expect(document.activeElement).toBe(input);
  });

  it("keeps a field in which the cursor only stands when sync brings a link", async () => {
    await show(["tree", '"oak"']);
    act(() => field()?.focus());
    const input = field();
    properties = [["tree", '"[[Oak]]"']];
    act(draw);
    expect(document.activeElement).toBe(input);
    expect(input?.value).toBe("[[Oak]]");
  });

  it("brings the fields of a list back", async () => {
    await show(["trees", '["[[Oak]]"]']);
    await click(pencil("trees"));
    type(labelled(en.properties.newItem), "[[Elm]]");
    expect(properties).toEqual([["trees", '["[[Oak]]","[[Elm]]"]']]);
    await click(pencil("trees"));
    expect(addresses().map(([text]) => text)).toEqual(["Oak", "Elm"]);
  });
});

describe("a note in the trash", () => {
  const more = () => [...place.querySelectorAll("button")].find((one) => one.textContent === en.common.more);
  const readAll = async () => {
    let clicks = 0;
    for (let button = more(); button; button = more()) {
      expect(button.matches(":disabled")).toBe(false);
      expect(++clicks).toBeLessThan(20);
      await click(button);
    }
    return clicks;
  };
  async function open(...shown: Property[]) {
    vi.spyOn(api, "kinds").mockResolvedValue({ data: [], total: 0 });
    vi.spyOn(api, "backlinks").mockResolvedValue({ data: [], total: 0 });
    const aliases = Array.from({ length: 110 }, (_, number) => `alias ${number}`);
    const draft = { title: "T", kind: "note", body: "", aliases, hidden: false, properties: shown };
    const base = { summary: summary("note", "T"), revision: "R", content: draft };
    const view = { draft, base, activity: { step: "idle" }, decision: null } as unknown as EditingView;
    act(() =>
      root.render(
        <MemoryRouter>
          <NoteDetails
            editing={{ id: "note" } as NoteEditing}
            view={view}
            isReadOnly
            links={new NoteLinks("note")}
            openLink={openLink}
            attachFile={attachFile}
          />
        </MemoryRouter>,
      ),
    );
    await settle();
  }

  it("can be read in full, a part at a time, and nothing in it can be changed", async () => {
    const words = Array.from({ length: 600 }, (_, number) => `word${number}`).join(" ");
    const label = `${"long label ".repeat(300)}end`;
    const names = Array.from({ length: 70 }, (_, number) => `[[Tree ${number}]]`);
    const plain = Array.from({ length: 110 }, (_, number) => `plain ${number}`);
    await open(
      ["text", JSON.stringify(`[[Oak|${label}]] ${words}`)],
      ["trees", JSON.stringify(names)],
      ["plain", JSON.stringify(plain)],
    );
    expect(labelled("text")?.textContent?.length).toBeLessThan(2000);
    expect(labelled("trees")?.children).toHaveLength(60);
    await readAll();
    expect(labelled("text")?.textContent).toBe(`${label} ${words}`);
    expect(labelled("trees")?.children).toHaveLength(70);
    expect(labelled(en.properties.item("plain", 110))).not.toBeNull();
    expect(labelled(en.properties.item(en.note.aliases, 110))).not.toBeNull();
    const controls = [...place.querySelectorAll("input, select, textarea, button")];
    expect(controls.length).toBeGreaterThan(400);
    expect(controls.filter((one) => !one.matches(":disabled"))).toEqual([]);
  });
});

describe("the details of a note that is edited", () => {
  let view: EditingView;
  const edit = vi.fn<NoteEditing["edit"]>();
  const draw = () =>
    act(async () =>
      root.render(
        <MemoryRouter>
          <NoteDetails
            editing={{ id: "note", edit } as unknown as NoteEditing}
            view={view}
            isReadOnly={false}
            links={links}
            openLink={openLink}
            attachFile={attachFile}
          />
        </MemoryRouter>,
      ),
    );
  const open = async (...properties: Property[]) => {
    schema = testSchema();
    links = new NoteLinks("note");
    const draft = { title: "Oak", kind: "note", body: "", aliases: [], hidden: false, properties };
    view = {
      ...{ base: { summary: summary("note", "Oak"), revision: "R1", content: draft }, draft, isDirty: false },
      ...{ canAgentsRead: false, activity: { step: "idle" }, decision: null, comparedWith: null },
      browserKeepsText: true,
    };
    vi.spyOn(api, "backlinks").mockResolvedValue({ data: [], total: 0 });
    edit.mockReset();
    await draw();
  };
  const type = async (body: string) => {
    view = { ...view, isDirty: true, draft: { ...view.draft, body } };
    await draw();
  };

  it("make a text of a year that is a number, but only with a change of the user", async () => {
    await open(["type", '"idea"'], ["date", "2023"]);
    expect(place.textContent).toContain(en.problems.dateAsNumber);
    expect(edit).not.toHaveBeenCalled();
    await type("One letter");
    expect(edit.mock.calls).toEqual([[{ properties: [["type", '"idea"'], ["date", '"2023"']] }]]); // biome-ignore format: short
  });

  it("do not judge the properties again for a letter in the text", async () => {
    await open(["type", '"idea"'], ["date", '"2023"']);
    const count = () => vi.mocked(problemsOf).mock.calls.length;
    const before = count();
    await type("One letter");
    expect([before, count()]).toEqual([1, 1]);
  });
});

describe("a property with a field for any value", () => {
  it("ties what is wrong to its field", async () => {
    schema = testSchema();
    properties = [["type", '"idea"'], ["location", '["a","b"]'], ["rating", '{"a":1}']]; // biome-ignore format: short
    problems = [
      { property: "location", reason: "several_values", value: "", message: "" },
      { property: "rating", reason: "not_a_number", value: "", message: "" },
    ];
    await show(...properties);
    const described = (field: Element | null) => {
      expect(field?.getAttribute("aria-invalid")).toBe("true");
      return document.getElementById(field?.getAttribute("aria-describedby") ?? "")?.textContent;
    };
    expect(described(labelled(en.properties.item("location", 1)))).toBe(en.problems.reasons.several_values);
    expect(described(place.querySelector("textarea"))).toBe(en.problems.reasons.not_a_number);
  });
});

describe("a hostile property", () => {
  const script = '<img src=x onerror=window.hacked=1>" onclick="window.hacked=1';

  it("is only text, and leads nowhere else", async () => {
    const values = [`[[${script}]]`, `[[A|${script}\u202e]]`, `javascript:x [[//example.org]]`, "[[\u200b]]"];
    await show(["list", JSON.stringify(values)], ["html", JSON.stringify(`${script}[[Oak]]`)]);
    expect(place.querySelector("img, script")).toBeNull();
    for (const anchor of anchors()) expect(anchor.getAttribute("href")).toMatch(/^\/notes(\/oak$|\?q=)/);
    for (const element of place.querySelectorAll("*")) {
      for (const { name } of element.attributes) expect(name).not.toMatch(/^on/);
    }
    expect(place.textContent).toContain(en.common.nothingVisible);
    expect(place.textContent).not.toContain("\u202e");
  });

  it("is shown in parts, and asks the server for a few notes at a time", async () => {
    let running = 0;
    let most = 0;
    resolve.mockImplementation(async () => {
      most = Math.max(most, ++running);
      await new Promise((done) => setTimeout(done, 1));
      running--;
      return null;
    });
    await show(["text", JSON.stringify(Array.from({ length: 1000 }, (_, number) => `[[${number}]]`).join(""))]);
    expect(anchors()).toHaveLength(60);
    expect(most).toBe(4);
    await click([...place.querySelectorAll("button")].find((one) => one.textContent === en.common.more) ?? null);
    expect(anchors()).toHaveLength(120);
  });

  it("asks the server for its links with few requests, however many there are, and a click still asks", async () => {
    const titles = Array.from({ length: 300 }, (_, number) => `T${number}`);
    listed = titles.slice(0, 150).map((title) => link(title));
    await show(
      ...Array.from({ length: 5 }, (_, row): Property => {
        const names = titles.slice(row * 60, (row + 1) * 60).map((title) => `[[${title}]]`);
        return [`p${row}`, JSON.stringify(names)];
      }),
    );
    await settle();
    expect(anchors()).toHaveLength(300);
    expect(api.links).toHaveBeenCalledTimes(1);
    expect(resolve).toHaveBeenCalledTimes(100);
    const unknown = anchors().find((one) => one.className === "link");
    resolve.mockResolvedValue(summary("there", "There"));
    await click(unknown ?? null);
    expect(openLink.mock.lastCall).toEqual([{ id: "there" }, false]);
  });

  it("asks for few of its files", async () => {
    const files = Array.from({ length: 300 }, (_, number) => `attachment:${String(number).padStart(64, "0")}`);
    await show(
      ...[0, 1, 2, 3, 4].map((row): Property => [`f${row}`, JSON.stringify(files.slice(row * 60, row * 60 + 60))]),
    );
    expect(place.querySelectorAll("li")).toHaveLength(300);
    expect(api.attachment).toHaveBeenCalledTimes(100);
  });
});
