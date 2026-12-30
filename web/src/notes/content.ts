/**
 * A property with its value as JSON text. The text stays as it was written, unless the user edits it. While the user types, it
 * can be a text that is not JSON yet: it is kept like everything else, but cannot be saved.
 */
export type Property = [name: string, json: string];

export interface NoteContent {
  title: string;
  kind: string;
  body: string;
  aliases: string[];
  hidden: boolean;
  properties: Property[];
}

/** What a user changed in a note. What is missing stays as it is. */
export interface NoteChanges {
  title?: string;
  kind?: string;
  body?: string;
  aliases?: string[];
  hidden?: boolean;
  setProperties?: Property[];
  unsetProperties?: string[];
}

const isSameList = (a: string[], b: string[]) =>
  a.length === b.length && a.every((item, position) => item === b[position]);

export const changesBetween = (before: NoteContent, after: NoteContent) => changesFromAny([before], after);

/** The changes that lead to `after`, whichever of `starts` the note is like now. */
export function changesFromAny(starts: NoteContent[], after: NoteContent): NoteChanges {
  const changes: NoteChanges = {};
  if (starts.some(({ title }) => title !== after.title)) changes.title = after.title;
  if (starts.some(({ kind }) => kind !== after.kind)) changes.kind = after.kind;
  if (starts.some(({ body }) => body !== after.body)) changes.body = after.body;
  if (starts.some(({ hidden }) => hidden !== after.hidden)) changes.hidden = after.hidden;
  if (starts.some(({ aliases }) => !isSameList(aliases, after.aliases))) changes.aliases = after.aliases;
  const earlier = starts.map(({ properties }) => new Map(properties));
  const later = new Map(after.properties);
  const set = after.properties.filter(([name, json]) => earlier.some((properties) => properties.get(name) !== json));
  const unset = new Set(earlier.flatMap((properties) => [...properties.keys()]).filter((name) => !later.has(name)));
  if (set.length > 0) changes.setProperties = set;
  if (unset.size > 0) changes.unsetProperties = [...unset];
  return changes;
}

export const isUnchanged = (changes: NoteChanges) => Object.keys(changes).length === 0;

export function applyChanges(content: NoteContent, changes: NoteChanges): NoteContent {
  const { setProperties = [], unsetProperties = [], ...fields } = changes;
  const properties = new Map(content.properties);
  for (const name of unsetProperties) properties.delete(name);
  for (const [name, json] of setProperties) properties.set(name, json);
  return { ...content, ...fields, properties: [...properties] };
}

/**
 * Repeats on `onto` what the user changed from `before` to `after`. Aliases are taken one by one, because the server adds an old
 * title to them by itself, and links lead to it.
 */
export function repeatChanges(before: NoteContent, after: NoteContent, onto: NoteContent): NoteContent {
  const changes = changesBetween(before, after);
  if (changes.aliases) {
    const [earlier, mine, theirs] = [before, after, onto].map(({ aliases }) => new Set(aliases)) as [
      Set<string>,
      Set<string>,
      Set<string>,
    ];
    changes.aliases = [
      ...after.aliases.filter((alias) => theirs.has(alias) || !earlier.has(alias)),
      ...onto.aliases.filter((alias) => !earlier.has(alias) && !mine.has(alias)),
    ];
  }
  return applyChanges(onto, changes);
}

/** Adds lines at the end of a text. */
export const withTextAtEnd = (text: string, added: string) =>
  text === "" || text.endsWith("\n") ? text + added : `${text}\n${added}`;

export function isJson(text: string): boolean {
  try {
    JSON.parse(text);
    return true;
  } catch {
    return false;
  }
}

/** Tells whether two people changed the same thing in different ways. */
export function doClash(before: NoteContent, mine: NoteContent, theirs: NoteContent): boolean {
  const { setProperties = [], unsetProperties = [], ...fields } = changesBetween(before, mine);
  const other = changesBetween(before, theirs);
  const touchedByOther = new Set([
    ...(other.setProperties ?? []).map(([name]) => name),
    ...(other.unsetProperties ?? []),
  ]);
  const open = changesBetween(theirs, mine);
  const stillDifferent = new Set([
    ...(open.setProperties ?? []).map(([name]) => name),
    ...(open.unsetProperties ?? []),
  ]);
  const touchedByMe = [...setProperties.map(([name]) => name), ...unsetProperties];
  return (
    Object.keys(fields).some((field) => field in other && field in open) ||
    touchedByMe.some((name) => touchedByOther.has(name) && stillDifferent.has(name))
  );
}

/** Tells whether a note has these changes already. */
export const isAlreadyIn = (content: NoteContent, changes: NoteChanges) =>
  isUnchanged(changesBetween(content, applyChanges(content, changes)));

/** Writes an object of values that are JSON already. */
const encodeObject = (fields: Property[]) =>
  `{${fields.map(([name, json]) => `${JSON.stringify(name)}:${json}`).join(",")}}`;

export function encodeChanges(from: string, changes: NoteChanges, revision?: string): string {
  const { setProperties, unsetProperties, ...fields } = changes;
  const encoded: Property[] = [["from", JSON.stringify(from)]];
  if (revision !== undefined) encoded.push(["new_revision", JSON.stringify(revision)]);
  for (const [name, value] of Object.entries(fields)) encoded.push([name, JSON.stringify(value)]);
  if (setProperties) encoded.push(["set_properties", encodeObject(setProperties)]);
  if (unsetProperties) encoded.push(["unset_properties", JSON.stringify(unsetProperties)]);
  return encodeObject(encoded);
}

export function encodeContent(content: Partial<NoteContent>): string {
  const { properties, ...fields } = content;
  const encoded: Property[] = Object.entries(fields).map(([name, value]) => [name, JSON.stringify(value)]);
  if (properties) encoded.push(["properties", encodeObject(properties)]);
  return encodeObject(encoded);
}
