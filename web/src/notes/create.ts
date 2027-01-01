import { ApiError, api } from "../api/client";
import { changesBetween, isJson, isUnchanged, type NoteContent, type Property } from "./content";
import { isUncertain } from "./editing";

export interface NewNote {
  title: string;
  kind: string;
  properties: Property[];
}

const typeOf = ({ properties }: Pick<NoteContent, "properties">): unknown => {
  const json = properties.find(([name]) => name === "type")?.[1];
  return json === undefined ? null : JSON.parse(json);
};

/**
 * Makes a note and returns its id. A note with this title, kind and type that is there already is as good, which also covers an answer
 * that was lost. Any other note with this title is an error: the user has asked for something else.
 */
export async function createOrFind(note: NewNote): Promise<string> {
  try {
    return (await api.create(note)).id;
  } catch (error) {
    const holder = error instanceof ApiError ? error.document.taken_by : undefined;
    const id = holder ?? (isUncertain(error) ? (await api.resolve(note.title))?.id : undefined);
    if (!id) throw error;
    const { content } = await api.read(id);
    if (content.kind === note.kind && typeOf(content) === typeOf(note)) return id;
    throw error;
  }
}

/**
 * Makes a note with a text that must not be lost. A title that is taken is an error here. A property value that is not finished
 * becomes a text.
 */
export async function createWithContent(unsaved: NoteContent): Promise<string> {
  const properties = unsaved.properties.map(([name, json]): [string, string] => [
    name,
    isJson(json) ? json : JSON.stringify(json),
  ]);
  const content = { ...unsaved, properties };
  try {
    return (await api.create(content)).id;
  } catch (error) {
    const holder = error instanceof ApiError ? error.document.taken_by : undefined;
    const id = holder ?? (isUncertain(error) ? (await api.resolve(content.title))?.id : undefined);
    if (!id) throw error;
    // An earlier try may have worked. If anything differs, it is another note, and the text must stay.
    const found = (await api.read(id)).content;
    if (isUnchanged(changesBetween(found, { ...content, title: found.title }))) return id;
    throw error;
  }
}
