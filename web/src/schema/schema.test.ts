// @vitest-environment jsdom
import { describe, expect, it, vi } from "vitest";
import { ApiError, NoAnswer } from "../api/client";
import type { Schema } from "../api/documents";
import type { Property } from "../notes/content";
import { en } from "../texts/en";
import { fr } from "../texts/fr";

vi.hoisted(() => {
  Object.assign(window, { matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }) });
});

import { formText, linesOf, schemaAsText } from "./describe";
import { jsonOf, linkTo, problemsOf, textsIn, withDatesAsTexts } from "./fit";
import {
  differingEntries,
  forms,
  isSameSchema,
  keyOf,
  propertyNamed,
  rulesFor,
  typeNamed,
  typesOf,
  withEntriesOf,
  withoutProperty,
  withoutType,
  withProperty,
  withType,
} from "./rules";
import { type SchemaServer, saveEntry } from "./saveEntry";
import { testSchema } from "./testing/schema";

const schema = testSchema();
const text = { form: "text", several: false, to: null, fixed: false };
const named = (name: string) => ({
  kind: "entity",
  type: name,
  meant_for: "",
  requires: [],
  suggests: [],
  notes: null,
});

describe("the rules of a schema", () => {
  it("come from the kind and the type", () => {
    expect(rulesFor(schema, "source", "book")).toEqual({
      requires: ["type", "authors"],
      suggests: ["date", "files"],
    });
    expect(rulesFor(schema, "literature", "")).toEqual({ requires: ["source"], suggests: ["location"] });
    expect(rulesFor(schema, "inbox", "book")).toEqual({ requires: [], suggests: [] });
  });

  it("do not know the names that every object has", () => {
    expect(propertyNamed(schema, "constructor")).toBeUndefined();
    expect(typeNamed(schema, "toString")).toBeUndefined();
    const hostile = withProperty(withType(schema, null, named("__proto__")), null, "__proto__", text);
    expect(propertyNamed(hostile, "__proto__")).toEqual(text);
    expect(differingEntries(schema, hostile).map(keyOf)).toEqual(["type __proto__", "property __proto__"]);
    expect(isSameSchema(schema, withoutProperty(withoutType(hostile, "__proto__"), "__proto__"))).toBe(true);
  });

  it("change in one entry only, which keeps its place", () => {
    const renamed = withType(schema, "book", { ...named("tome"), kind: "source" });
    expect(typesOf(renamed, "source").map(({ type }) => type)).toEqual(["tome", "web"]);
    const moved = withType(schema, "book", named("book"));
    expect([typesOf(moved, "source"), typesOf(moved, "entity")].map((types) => types.length)).toEqual([1, 3]);
    expect(withoutType(schema, "journal").today).toBeNull();
    expect(withoutType(schema, "book").today).toBe("journal");
  });

  it("can take single entries of another version, also one that is gone there", () => {
    const other = withoutType(
      withProperty(withType(schema, null, named("plant")), "rating", "rating", text),
      "journal",
    );
    const entries = differingEntries(schema, other);
    expect(entries.map(keyOf)).toEqual(["type journal", "type plant", "property rating", "today "]);
    const some = withEntriesOf(schema, other, entries.slice(0, 2));
    expect(typeNamed(some, "plant")).toBeDefined();
    expect(typeNamed(some, "journal")).toBeUndefined();
    expect([some.today, propertyNamed(some, "rating")?.form]).toEqual(["journal", "number"]);
    expect(isSameSchema(withEntriesOf(schema, other, entries), other)).toBe(true);
  });

  it("can take a type of a kind that only a later version has", () => {
    const trip = { ...named("trip"), kind: "plan" };
    const plan = { kind: "plan", requires: [], suggests: [], notes: null, types: [trip] };
    const other = { ...schema, kinds: [...schema.kinds, plan] };
    const taken = withEntriesOf(schema, other, differingEntries(schema, other));
    expect(typeNamed(taken, "trip")).toEqual(trip);
    expect(isSameSchema(taken, other)).toBe(true);
  });
});

describe("what is wrong with a note", () => {
  const reasons = (kind: string, ...properties: Property[]) =>
    problemsOf(schema, { kind, properties }).map(({ property, reason }) => `${property} ${reason}`);

  it("is found before the server says it", () => {
    expect(reasons("source", ["type", '"book"'])).toEqual(["authors missing"]);
    expect(reasons("source", ["type", '"book"'], ["authors", '[" ",null]'])).toEqual(["authors missing"]);
    expect(reasons("source", ["type", '"topic"'])).toEqual(["type type_of_other_kind"]);
    expect(reasons("note", ["type", '"nothing"'])).toEqual(["type unknown_type"]);
    expect(reasons("note")).toEqual(["type missing"]);
    expect(reasons("recipe")).toEqual(["kind unknown_kind"]);
    expect(reasons("literature")).toEqual(["source missing"]);
  });

  it.each([
    ["rating", "4.50", '"4"', "not_a_number"],
    ["url", '"https://example.org/a"', '"javascript:alert(1)"', "not_a_url"],
    ["date", '"2024-02-29"', '"2023-02-29"', "not_a_date"],
    ["date", '"2023-05"', '"2023-13"', "not_a_date"],
    ["authors", '["[[A|b]]"]', '["[[A]] and [[B]]"]', "not_a_link"],
    ["files", `"attachment:${"a".repeat(64)}"`, '"attachment:a"', "not_a_file"],
    ["location", '"p. 4"', "4", "not_a_text"],
    ["location", "null", '["a","b"]', "several_values"],
  ])("depends on the form of %s", (name, good, bad, reason) => {
    const others: Property[] = [["type", '"idea"']];
    expect(reasons("note", ...others, [name, good])).toEqual([]);
    expect(reasons("note", ...others, [name, bad])).toEqual([`${name} ${reason}`]);
  });

  it("is not what the server accepts", () => {
    const later = withProperty(schema, null, "place", { ...text, form: "of a later version" });
    const properties: Property[] = [
      ["type", '"idea"'],
      ["url", '"https://example.org/a\u00a0b"'],
      ["place", "[1,2]"],
    ];
    expect(problemsOf(later, { kind: "note", properties })).toEqual([]);
  });

  it("is named a few times for each property, however many values it has", () => {
    const many = `[${Array(1000).fill("1").join(",")}]`;
    const found = problemsOf(schema, { kind: "note", properties: [["type", '"idea"'], ["authors", many], ["files", many]] }); // biome-ignore format: short
    expect(found.map(({ property }) => property)).toEqual([...Array(10).fill("authors"), ...Array(10).fill("files")]);
  });

  it("is nothing in the inbox, or for a property that the schema does not know", () => {
    expect(reasons("inbox", ["rating", '"x"'])).toEqual([]);
    expect(reasons("note", ["type", '"idea"'], ["odd", '{"a":1}'], ["constructor", "1"])).toEqual([]);
  });
});

describe("the fields of a property", () => {
  const list = { form: "text", several: true };
  it("keep what they cannot show", () => {
    for (const json of ['{"a":1}', "true", '"a\\nb"', '["a","b"]', "not json"]) expect(textsIn(text, json)).toBeNull();
    expect(textsIn({ form: "of a later version", several: false }, '"x"')).toBeNull();
    expect(textsIn(list, '["a",["b"]]')).toBeNull();
  });

  it("keep the digits of a number, and a text that is none", () => {
    const number = { form: "number", several: true };
    for (const json of ["[1.50,12345678901234567890,-2e3]", '[1,"four"]'])
      expect(jsonOf(number, textsIn(number, json) ?? [])).toBe(json);
    expect(jsonOf({ form: "number", several: false }, ["007"])).toBe('"007"');
  });

  it("are empty for no value, and remove the property when they are emptied", () => {
    for (const json of [null, "null", '""']) expect(textsIn(text, json)).toEqual([]);
    expect([jsonOf(text, [""]), jsonOf(list, []), jsonOf(list, [""])]).toEqual([null, null, '[""]']);
  });

  it("make a text of a date that is a number, and of nothing else", () => {
    const several = withProperty(schema, null, "years", { ...text, form: "date", several: true });
    const properties: Property[] = [
      ["date", "2023"],
      ["years", '[1999,"2001-05",20]'],
      ["rating", "2023"],
    ];
    expect(withDatesAsTexts(several, properties)).toEqual([
      ["date", '"2023"'],
      ["years", '["1999","2001-05",20]'],
      ["rating", "2023"],
    ]);
    const good: Property[] = [["date", '"2023"'], ["years", "[20]"]]; // biome-ignore format: short
    expect(withDatesAsTexts(several, good)).toBe(good);
  });

  it("write a link only if it leads to the title", () => {
    expect(linkTo("Oak")).toBe("[[Oak]]");
    expect(linkTo("a]] [[b")).toBe("a]] [[b");
  });
});

describe.each([
  ["English", en],
  ["French", fr],
])("the words for a schema in %s", (_name, texts) => {
  it("exist for every form", () => {
    for (const form of forms)
      for (const several of [true, false]) expect(formText(texts, { form, several })).not.toBe(form);
    expect(formText(texts, { form: "constructor", several: false })).toBe("constructor");
  });

  it("cannot be feigned with a line break in a name", () => {
    const hostile = withType(schema, null, { ...named("a\nb"), meant_for: "x\r\ny" });
    expect(schemaAsText(texts, hostile).split("\n")).toHaveLength(schemaAsText(texts, schema).split("\n").length + 2);
    expect(linesOf(texts, schema, { entry: "type", name: "nothing" })).toEqual([]);
  });
});

describe("saving one entry", () => {
  const error = (kind: string) => new ApiError(409, { error: kind, message: "" }, 0);
  const tome = { ...named("tome"), kind: "source" };
  const wanted = {
    entry: "type",
    name: "book",
    newName: "tome",
    change: (schema: Schema, name: string | null) => withType(schema, name, tome),
  } as const;
  const renamed = {
    ...withType(schema, "book", { ...typeNamed(schema, "book"), ...{ type: "tome" } } as never),
    revision: "S2",
  };
  const server = (more: Partial<SchemaServer> = {}) =>
    Object.assign(
      {
        schema: vi.fn<SchemaServer["schema"]>(async () => renamed),
        saveSchema: vi.fn<SchemaServer["saveSchema"]>(async () => ({ revision: "S3", changed: true })),
        renameInSchema: vi.fn<SchemaServer["renameInSchema"]>(async () => ({
          revision: "S2",
          changed: true,
          notes: 2,
        })),
      },
      more,
    );

  it("renames it first, and saves the rest on top", async () => {
    const one = server();
    expect(await saveEntry(one, schema, wanted)).toMatchObject({ name: "tome", failure: null });
    expect(one.renameInSchema.mock.calls).toEqual([["type", "S1", "book", "tome"]]);
    expect(one.saveSchema.mock.calls[0][0]).toBe("S2");
    expect(typeNamed(one.saveSchema.mock.calls[0][1], "tome")).toEqual(tome);
  });

  it("gives the schema of now after a conflict, and has saved nothing", async () => {
    const now = { ...withType(schema, "book", { ...named("book"), kind: "source" }), revision: "S9" };
    const one = server({
      schema: async () => now,
      renameInSchema: vi.fn(() => Promise.reject(error("conflict"))),
    });
    expect(await saveEntry(one, schema, wanted)).toMatchObject({
      schema: now,
      name: "book",
      failure: { kind: "conflict" },
    });
    expect(one.saveSchema).not.toHaveBeenCalled();
  });

  it("goes on with the schema of now if only other entries were changed, but not for ever", async () => {
    let now: Schema = { ...withType(schema, null, named("plant")), revision: "S9" };
    const renameInSchema = vi.fn<SchemaServer["renameInSchema"]>(async () => {
      now = { ...withType(now, "book", { ...typeNamed(now, "book"), type: "tome" } as never), revision: "S10" };
      return { revision: "S10", changed: true, notes: 2 };
    });
    renameInSchema.mockRejectedValueOnce(error("conflict"));
    const one = server({ schema: async () => now, renameInSchema });
    expect(await saveEntry(one, schema, wanted)).toMatchObject({ name: "tome", failure: null });
    expect(one.renameInSchema.mock.calls.map(([, revision]) => revision)).toEqual(["S1", "S9"]);
    expect(typeNamed(one.saveSchema.mock.calls[0][1], "plant")).toBeDefined();
    const busy = server({
      schema: async () => ({ ...schema, revision: "S11" }),
      renameInSchema: vi.fn(() => Promise.reject(error("conflict"))),
    });
    expect((await saveEntry(busy, schema, wanted)).failure).toMatchObject({ kind: "conflict" });
    expect(busy.renameInSchema).toHaveBeenCalledTimes(2);
  });

  it("stops for a new entry if there is one with its name since", async () => {
    const now = { ...withType(schema, null, named("plant")), revision: "S9" };
    const one = server({ schema: async () => now, saveSchema: vi.fn(() => Promise.reject(error("conflict"))) });
    const mine = { ...named("plant"), meant_for: "Mine" };
    const change = (schema: Schema, name: string | null) => withType(schema, name, mine);
    const result = await saveEntry(one, schema, { entry: "type", name: null, newName: "plant", change });
    expect(result).toMatchObject({ name: "plant", failure: { kind: "conflict" } });
    expect(one.saveSchema).toHaveBeenCalledTimes(1);
  });

  it("is done if the lost answer was a good one", async () => {
    const now = { ...withType(renamed, "tome", tome), revision: "S3" };
    const schemas = [renamed, now];
    const one = server({
      schema: async () => schemas.shift() as Schema,
      saveSchema: vi.fn(() => Promise.reject(new NoAnswer("cut"))),
    });
    expect(await saveEntry(one, schema, wanted)).toEqual({ schema: now, name: "tome", failure: null });
  });

  it("does not read the schema again after a refusal", async () => {
    const one = server({ renameInSchema: vi.fn(() => Promise.reject(error("in_use"))) });
    expect(await saveEntry(one, schema, wanted)).toMatchObject({ schema, name: "book", failure: { kind: "in_use" } });
    expect(one.schema).not.toHaveBeenCalled();
  });
});
