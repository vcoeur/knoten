import type { Schema, SchemaProperty } from "../api/documents";
import { inOneLine } from "../components/Differences";
import type { Texts } from "../texts/en";
import { type Entry, propertiesIn, propertyNamed, type TypeOfKind, typeNamed, typesIn } from "./rules";

/** What a property holds, such as "Several links to notes". Another version of knoten can have more forms. */
export function formText({ schema }: Texts, { form, several }: Pick<SchemaProperty, "form" | "several">): string {
  const names = several ? schema.severalOf : schema.forms;
  return Object.hasOwn(names, form) ? names[form] : form;
}

const linesOfType = ({ schema }: Texts, { kind, meant_for, requires, suggests }: TypeOfKind): string[] => [
  `${schema.kind}: ${kind}`,
  ...(meant_for === "" ? [] : [`${schema.meantFor}: ${meant_for}`]),
  ...requires.map((name) => `${schema.requires}: ${name}`),
  ...suggests.map((name) => `${schema.suggests}: ${name}`),
];

function linesOfProperty(texts: Texts, property: SchemaProperty): string[] {
  const { schema } = texts;
  const { to } = property;
  const destinations = to ? (to.types.length > 0 ? to.types.map((type) => `${to.kind} / ${type}`) : [to.kind]) : [];
  return [
    `${schema.holds}: ${formText(texts, property)}`,
    ...destinations.map((destination) => `${schema.leadsTo}: ${destination}`),
  ];
}

/** Says all about one entry, one thing in a line, and nothing if the schema does not have it. */
export function linesOf(texts: Texts, schema: Schema, { entry, name }: Entry): string[] {
  const lines = () => {
    if (entry === "today") return [schema.today ?? texts.schema.noToday];
    if (entry === "type") {
      const type = typeNamed(schema, name);
      return type ? linesOfType(texts, type) : [];
    }
    const property = propertyNamed(schema, name);
    return property ? linesOfProperty(texts, property) : [];
  };
  return lines().map(inOneLine);
}

const asText = (lines: string[]) => lines.map((line) => `${line}\n`).join("");

export const entryAsText = (texts: Texts, schema: Schema, entry: Entry) => asText(linesOf(texts, schema, entry));

/** The whole schema as a text, to compare two of them line by line. Each line names its entry. */
export function schemaAsText(texts: Texts, schema: Schema): string {
  const withName = (label: string, entry: Entry) =>
    linesOf(texts, schema, entry).map((line) => `${inOneLine(label)} – ${line}`);
  return asText([
    `${texts.schema.today}: ${inOneLine(schema.today ?? texts.schema.noToday)}`,
    ...typesIn(schema).flatMap(({ type, kind }) =>
      withName(texts.schema.lineOfType(type, kind), { entry: "type", name: type }),
    ),
    ...propertiesIn(schema)
      .filter(([, { fixed }]) => !fixed)
      .flatMap(([name]) => withName(texts.schema.lineOfProperty(name), { entry: "property", name })),
  ]);
}
