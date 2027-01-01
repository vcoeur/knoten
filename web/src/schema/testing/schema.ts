import type { Schema, SchemaProperty, SchemaType } from "../../api/documents";

const property = (form: string, more: Partial<SchemaProperty> = {}): SchemaProperty => ({
  form,
  several: false,
  to: null,
  fixed: false,
  ...more,
});
const type = (
  name: string,
  requires: string[] = [],
  suggests: string[] = [],
  notes: number | null = 0,
): SchemaType => ({
  type: name,
  meant_for: `For ${name}`,
  requires,
  suggests,
  notes,
});

/** A small schema for tests, with every form in it. */
export const testSchema = (more: Partial<Schema> = {}): Schema => ({
  revision: "S1",
  today: "journal",
  kinds: [
    {
      kind: "source",
      requires: ["type"],
      suggests: [],
      types: [type("book", ["authors"], ["date", "files"], 2), type("web", ["url"])],
      notes: 2,
    },
    { kind: "literature", requires: ["source"], suggests: ["location"], types: [], notes: 0 },
    { kind: "note", requires: ["type"], suggests: [], types: [type("idea"), type("journal", ["date"])], notes: 0 },
    { kind: "entity", requires: ["type"], suggests: [], types: [type("person"), type("topic", [], ["url"])], notes: 0 },
  ],
  properties: {
    authors: property("link", { several: true, to: { kind: "entity", types: ["person"] } }),
    location: property("text"),
    rating: property("number"),
    url: property("url"),
    date: property("date", { fixed: true }),
    files: property("file", { several: true, fixed: true }),
    source: property("link", { to: { kind: "source", types: [] }, fixed: true }),
    type: property("text", { fixed: true }),
  },
  ...more,
});
