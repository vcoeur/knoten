import type { Problem, Schema, SchemaProperty } from "../api/documents";
import { readNoteLink } from "../editor/inlineReader";
import { isJson, type Property } from "../notes/content";
import { isForm, kindsWithTypes, propertyNamed, rulesFor, typeNamed, typeProperty } from "./rules";

const webAddress = /^https?:\/\/[^\s/?#]\S*$/;
const file = /^attachment:[0-9a-f]{64}$/;
const date = /^(\d{4})(?:-(\d{2})(?:-(\d{2}))?)?$/;
/** A field of one line can show such a text without changing it. */
const isOneLine = (text: string) => !/\p{Cc}/u.test(text);

export const isWebAddress = (text: string) => webAddress.test(text);

/** A date can also be a month or a year. */
function isDate(text: string): boolean {
  const [whole, year, month = "01", day = "01"] = date.exec(text) ?? [];
  return whole !== undefined && new Date(`${year}-${month}-${day}T00:00:00Z`).toJSON()?.slice(8, 10) === day;
}

/** An empty value counts as none, as an empty field of a page does. */
function isBlank(value: unknown): boolean {
  if (Array.isArray(value)) return value.every(isBlank);
  return value === null || (typeof value === "string" && value.trim() === "");
}

/** The title in a text that is one link and nothing else, or "". */
export function titleInLink(text: string): string {
  const trimmed = text.trim();
  const link = readNoteLink(trimmed, 0);
  return link?.to === trimmed.length ? link.target : "";
}

/** The link to a title, or the text itself if no link can lead to such a title. */
export function linkTo(title: string): string {
  const link = `[[${title}]]`;
  const read = readNoteLink(link, 0);
  return read?.to === link.length && read.target === title.trim() ? link : title;
}

/** What is wrong with the form of one value, or "". Where a link leads is for the server to say. */
function reasonFor(form: string, value: unknown): string {
  const text = typeof value === "string" ? value : null;
  switch (form) {
    case "text":
      return text === null ? "not_a_text" : "";
    case "number":
      return typeof value === "number" ? "" : "not_a_number";
    case "date":
      return text !== null && isDate(text) ? "" : "not_a_date";
    case "url":
      return text !== null && isWebAddress(text) ? "" : "not_a_url";
    case "link":
      return text !== null && titleInLink(text) !== "" ? "" : "not_a_link";
    case "file":
      return text !== null && file.test(text) ? "" : "not_a_file";
    default:
      return "";
  }
}

const problem = (property: string, reason: string, value: unknown = ""): Problem => ({
  property,
  reason,
  value: typeof value === "string" ? value : JSON.stringify(value),
  message: "",
});

interface Judged {
  kind: string;
  properties: Property[];
}

/**
 * Finds what the server would refuse in a note, as far as the page can know it: it does not know the notes that links lead to. So it only
 * helps the user before a save, and what the server says counts.
 */
export function problemsOf(schema: Schema, { kind, properties }: Judged): Problem[] {
  if (kind === "inbox") return [];
  const values = new Map(
    properties.flatMap(([name, json]): [string, unknown][] => (isJson(json) ? [[name, JSON.parse(json)]] : [])),
  );
  const isMissing = (name: string) => isBlank(values.get(name) ?? null) && !properties.some(isUnfinished(name));
  const type = values.get(typeProperty);
  const typeName = typeof type === "string" && !isBlank(type) ? type : "";
  const found: Problem[] = [];
  if (!kindsWithTypes.includes(kind)) found.push(problem("kind", "unknown_kind", kind));
  else if (typeName !== "" && !typeNamed(schema, typeName)) found.push(problem(typeProperty, "unknown_type", typeName));
  else if (typeName !== "" && typeNamed(schema, typeName)?.kind !== kind)
    found.push(problem(typeProperty, "type_of_other_kind", typeName));
  for (const name of rulesFor(schema, kind, typeName).requires) {
    if (isMissing(name)) found.push(problem(name, "missing"));
  }
  for (const [name, value] of values) {
    const rule = propertyNamed(schema, name);
    if (!rule || isBlank(value)) continue;
    if (Array.isArray(value) && !rule.several) found.push(problem(name, "several_values"));
    else {
      for (const one of Array.isArray(value) ? value : [value]) {
        const reason = isBlank(one) ? "" : reasonFor(rule.form, one);
        if (reason !== "") found.push(problem(name, reason, one));
      }
    }
  }
  return found;
}

/** The user is still typing the value. It is not missing, and it cannot be saved. */
const isUnfinished =
  (name: string) =>
  ([other, json]: Property) =>
    other === name && !isJson(json);

const mostTexts = 200;

/** A text or a number as it is written, so that a number keeps its digits while it is typed. */
const entryInList = /"(?:[^"\\]|\\.)*"|[^\s,"[\]]+/g;

/**
 * The texts that the fields of a property show, or null if such fields would change the value: then it needs the field for any value.
 * None stands for a property that is missing or empty.
 */
export function textsIn({ form, several }: Pick<SchemaProperty, "form" | "several">, json: string | null) {
  if (json === null) return [];
  if (!isForm(form) || !isJson(json)) return null;
  const value: unknown = JSON.parse(json);
  if (isBlank(value) && !Array.isArray(value)) return [];
  if (Array.isArray(value) && !several) return null;
  const values: unknown[] = Array.isArray(value) ? value : [value];
  const written = json.match(entryInList) ?? [];
  const texts = values.flatMap((one, position) => {
    if (typeof one === "number") return [written[position] ?? ""];
    return typeof one === "string" && isOneLine(one) ? [one] : [];
  });
  return texts.length === values.length && texts.length <= mostTexts ? texts : null;
}

const numberText = /^-?(0|[1-9]\d*)(\.\d+)?([eE][+-]?\d+)?$/;

/** A text that is no number stays a text, so that it is not lost: the page and the server say that it is wrong. */
function jsonForText(form: string, text: string): string {
  const trimmed = text.trim();
  return form === "number" && numberText.test(trimmed) ? trimmed : JSON.stringify(text);
}

/** The value for the texts in the fields of a property, or null if it is empty. */
export function jsonOf({ form, several }: Pick<SchemaProperty, "form" | "several">, texts: string[]): string | null {
  if (several) return texts.length === 0 ? null : `[${texts.map((text) => jsonForText(form, text)).join(",")}]`;
  const [text = ""] = texts;
  return text === "" ? null : jsonForText(form, text);
}
