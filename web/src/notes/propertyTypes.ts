import { isJson } from "./content";

export const propertyTypes = ["text", "number", "boolean", "date", "list", "json"] as const;
export type PropertyType = (typeof propertyTypes)[number];

const mostEntries = 200;
const numberText = /^-?(0|[1-9]\d*)(\.\d+)?([eE][+-]?\d+)?$/;
const dateText = /^\d{4}-\d{2}-\d{2}$/;

/** An `<input>` would remove line breaks, and nobody would see other control characters in it. */
const fitsInput = (text: string) => !/\p{Cc}/u.test(text);

const isDate = (text: string) =>
  dateText.test(text) && !text.startsWith("0000") && new Date(`${text}T00:00:00Z`).toJSON()?.startsWith(text) === true;

/** The form in which a value can be edited without changing it. */
export function typeOf(json: string): PropertyType {
  if (!isJson(json)) return "json"; // The user has not finished typing it.
  const value: unknown = JSON.parse(json);
  if (typeof value === "number") return "number";
  if (typeof value === "boolean") return "boolean";
  if (typeof value === "string") return isDate(value) ? "date" : fitsInput(value) ? "text" : "json";
  const isShortList = Array.isArray(value) && value.length <= mostEntries;
  return isShortList && value.every((item) => typeof item === "string" && fitsInput(item)) ? "list" : "json";
}

/** What the field of a type shows. A number keeps its digits. */
export function textFor(type: PropertyType, json: string): string {
  if (type === "json" || !isJson(json)) return json;
  const value: unknown = JSON.parse(json);
  return typeof value === "string" ? value : json;
}

/** The value for a text in the field of a type, or null if there is none. */
export function jsonFor(type: PropertyType, text: string): string | null {
  const trimmed = text.trim();
  switch (type) {
    case "text":
      return JSON.stringify(text);
    case "date":
      return trimmed === "" || isDate(trimmed) ? JSON.stringify(trimmed) : null;
    case "number":
      return numberText.test(trimmed) ? trimmed : null;
    case "boolean":
      if (trimmed === "") return "false";
      return trimmed === "true" || trimmed === "false" ? trimmed : null;
    case "list":
      return JSON.stringify(trimmed === "" ? [] : [text]);
    case "json":
      return isJson(trimmed) ? trimmed : null;
  }
}

/** The value after the user has chosen another type, or null if the old one says nothing in the new type. */
export const converted = (json: string, type: PropertyType) =>
  type === "json" || typeOf(json) === type ? json : jsonFor(type, textFor("text", json));
