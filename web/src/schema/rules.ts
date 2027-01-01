import type { Schema, SchemaKind, SchemaProperty, SchemaType } from "../api/documents";

/** The kinds that can have types. */
export const kindsWithTypes = ["source", "literature", "note", "entity"];

export const forms = ["text", "number", "date", "url", "link", "file"] as const;
export type Form = (typeof forms)[number];
export const isForm = (form: string): form is Form => (forms as readonly string[]).includes(form);

/** knoten checks this property by itself, so no type can name it. */
export const typeProperty = "type";

export interface TypeOfKind extends SchemaType {
  kind: string;
}

/** A name can be one that every object has, such as "constructor". */
export const propertyNamed = (schema: Schema, name: string): SchemaProperty | undefined =>
  Object.hasOwn(schema.properties, name) ? schema.properties[name] : undefined;

export const typesIn = (schema: Schema): TypeOfKind[] =>
  schema.kinds.flatMap(({ kind, types }) => types.map((type) => ({ ...type, kind })));

export const typeNamed = (schema: Schema, name: string): TypeOfKind | undefined =>
  typesIn(schema).find(({ type }) => type === name);

export const typesOf = (schema: Schema, kind: string): SchemaType[] =>
  schema.kinds.find((one) => one.kind === kind)?.types ?? [];

const byName = (one: string, other: string) => (one < other ? -1 : one > other ? 1 : 0);

/** All properties, those that knoten uses itself last. */
export const propertiesIn = (schema: Schema): [name: string, property: SchemaProperty][] =>
  Object.entries(schema.properties).sort(
    ([one, { fixed }], [other, { fixed: isOtherFixed }]) => Number(fixed) - Number(isOtherFixed) || byName(one, other),
  );

/** What a note of this kind and type must have, and what is offered for it. */
export function rulesFor(schema: Schema, kind: string, typeName: string): { requires: string[]; suggests: string[] } {
  const ofKind = schema.kinds.find((one) => one.kind === kind);
  const ofType = ofKind?.types.find(({ type }) => type === typeName);
  const requires = [...new Set([...(ofKind?.requires ?? []), ...(ofType?.requires ?? [])])];
  const suggests = new Set([...(ofKind?.suggests ?? []), ...(ofType?.suggests ?? [])]);
  return { requires, suggests: [...suggests].filter((name) => !requires.includes(name)) };
}

/** The types that name a property. */
export const typesWith = (schema: Schema, property: string): TypeOfKind[] =>
  typesIn(schema).filter(({ requires, suggests }) => requires.includes(property) || suggests.includes(property));

/** The properties whose links may only lead to some types, this one among them. */
export const propertiesLeadingTo = (schema: Schema, typeName: string): string[] =>
  propertiesIn(schema)
    .filter(([, { to }]) => to?.types.includes(typeName))
    .map(([name]) => name);

const withTypes = (schema: Schema, change: (kind: SchemaKind) => SchemaType[]): Schema => ({
  ...schema,
  kinds: schema.kinds.map((kind) => ({ ...kind, types: change(kind) })),
});

/** Puts a type in the place of the one with this name, or adds it. */
export function withType(schema: Schema, name: string | null, { kind, ...type }: TypeOfKind): Schema {
  const isThere = name !== null && typesOf(schema, kind).some((other) => other.type === name);
  return withTypes(schema, (one) => {
    if (one.kind !== kind) return one.types.filter((other) => other.type !== name);
    return isThere ? one.types.map((other) => (other.type === name ? type : other)) : [...one.types, type];
  });
}

export function withoutType(schema: Schema, name: string): Schema {
  const today = schema.today === name ? null : schema.today;
  return { ...withTypes(schema, ({ types }) => types.filter(({ type }) => type !== name)), today };
}

export const withoutProperty = (schema: Schema, name: string): Schema => ({
  ...schema,
  properties: Object.fromEntries(Object.entries(schema.properties).filter(([other]) => other !== name)),
});

/** Puts a property in the place of the one with this name, or adds it. */
export function withProperty(schema: Schema, name: string | null, newName: string, property: SchemaProperty): Schema {
  const { properties } = name === null ? schema : withoutProperty(schema, name);
  return { ...schema, properties: Object.fromEntries([...Object.entries(properties), [newName, property]]) };
}

const isSameSet = (one: string[], other: string[]) =>
  one.length === other.length && one.every((name) => other.includes(name));

export const isSameType = (one: TypeOfKind | undefined, other: TypeOfKind | undefined): boolean =>
  one === other ||
  (one !== undefined &&
    other !== undefined &&
    one.type === other.type &&
    one.kind === other.kind &&
    one.meant_for === other.meant_for &&
    one.requires.join("\n") === other.requires.join("\n") &&
    one.suggests.join("\n") === other.suggests.join("\n"));

export const isSameProperty = (one: SchemaProperty | undefined, other: SchemaProperty | undefined): boolean =>
  one === other ||
  (one !== undefined &&
    other !== undefined &&
    one.form === other.form &&
    one.several === other.several &&
    one.to?.kind === other.to?.kind &&
    isSameSet(one.to?.types ?? [], other.to?.types ?? []));

/** One type, one property or the type for "Today". */
export interface Entry {
  entry: "type" | "property" | "today";
  name: string;
}

export const keyOf = ({ entry, name }: Entry) => `${entry} ${name}`;

/** The entries in which two schemas differ. */
export function differingEntries(one: Schema, other: Schema): Entry[] {
  const names = (of: (schema: Schema) => string[]) => [...new Set([...of(one), ...of(other)])];
  const types = names((schema) => typesIn(schema).map(({ type }) => type)).filter(
    (name) => !isSameType(typeNamed(one, name), typeNamed(other, name)),
  );
  const properties = names((schema) => Object.keys(schema.properties)).filter(
    (name) => !isSameProperty(propertyNamed(one, name), propertyNamed(other, name)),
  );
  return [
    ...types.map((name): Entry => ({ entry: "type", name })),
    ...properties.map((name): Entry => ({ entry: "property", name })),
    ...(one.today === other.today ? [] : [{ entry: "today", name: "" } as const]),
  ];
}

export const isSameSchema = (one: Schema, other: Schema) => differingEntries(one, other).length === 0;

/** Adds a kind of another schema, without its types, if this one lacks it: a later version of knoten can have more kinds. */
const withKindOf = (schema: Schema, other: Schema, kind: string): Schema =>
  schema.kinds.some((one) => one.kind === kind)
    ? schema
    : {
        ...schema,
        kinds: [
          ...schema.kinds,
          ...other.kinds.filter((one) => one.kind === kind).map((one) => ({ ...one, types: [] })),
        ],
      };

/** Tells whether a type or a property is in the first schema and not in the second. */
export function isOnlyIn(one: Schema, other: Schema, { entry, name }: Entry): boolean {
  if (entry === "today") return false;
  const named = entry === "type" ? typeNamed : propertyNamed;
  return named(one, name) !== undefined && named(other, name) === undefined;
}

/** Takes these entries from another schema. One that is missing there is removed. */
export function withEntriesOf(schema: Schema, other: Schema, entries: Entry[]): Schema {
  const takes = (kind: Entry["entry"]) => entries.filter(({ entry }) => entry === kind).map(({ name }) => name);
  let result = takes("today").length > 0 ? { ...schema, today: other.today } : schema;
  for (const name of takes("type")) {
    const type = typeNamed(other, name);
    // Not withoutType: what "Today" makes is an entry of its own.
    const without = withTypes(result, ({ types }) => types.filter((one) => one.type !== name));
    result = type ? withType(withKindOf(result, other, type.kind), name, type) : without;
  }
  for (const name of takes("property")) {
    const property = propertyNamed(other, name);
    result = property ? withProperty(result, name, name, property) : withoutProperty(result, name);
  }
  return result;
}
