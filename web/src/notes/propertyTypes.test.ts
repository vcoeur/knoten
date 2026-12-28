import { expect, it } from "vitest";
import { converted, jsonFor, textFor, typeOf } from "./propertyTypes";

it("finds the form that can show a value", () => {
  const types = {
    '"oak"': "text",
    '""': "text",
    "1.50": "number",
    "12345678901234567890": "number",
    true: "boolean",
    '"2026-12-31"': "date",
    '"2026-02-30"': "text",
    '"2026-12-31T10:00"': "text",
    '["a","b"]': "list",
    "[]": "list",
    '["a",1]': "json",
    '["a\\nb"]': "json",
    '"a\\nb"': "json",
    '"a\\rb"': "json",
    null: "json",
    '{"a":1}': "json",
    [JSON.stringify(new Array(201).fill("a"))]: "json",
  };
  for (const [json, type] of Object.entries(types)) expect([json, typeOf(json)]).toEqual([json, type]);
});

it("keeps the digits of a number", () => {
  expect(textFor("number", "1.50")).toBe("1.50");
  expect(jsonFor("number", " 1.50 ")).toBe("1.50");
  for (const wrong of ["", "1.", "01", "1,5", "NaN", "0x1"]) expect(jsonFor("number", wrong)).toBe(null);
});

it("takes only correct JSON and dates", () => {
  expect(jsonFor("json", '{"a": 1.50}')).toBe('{"a": 1.50}');
  expect(jsonFor("json", '1},"title":{')).toBe(null);
  expect(jsonFor("date", "2026-02-30")).toBe(null);
});

it("changes the type of a value", () => {
  expect(converted('"12"', "number")).toBe("12");
  expect(converted('"oak"', "number")).toBe(null);
  expect(converted("12", "text")).toBe('"12"');
  expect(converted('"oak"', "list")).toBe('["oak"]');
  expect(converted('""', "list")).toBe("[]");
  expect(converted('["a"]', "text")).toBe('"[\\"a\\"]"');
  expect(converted('"oak"', "json")).toBe('"oak"');
});

it("does not make yes or no of any other text", () => {
  for (const json of ['"a long text"', "12", '["a"]', "null"]) expect(converted(json, "boolean")).toBe(null);
  expect(converted('"true"', "boolean")).toBe("true");
  expect(converted('""', "boolean")).toBe("false");
});

it("shows a value that is not finished as JSON", () => {
  expect(typeOf('{"a": ')).toBe("json");
  expect(textFor("json", '{"a": ')).toBe('{"a": ');
  expect(converted('{"a": ', "text")).toBe('"{\\"a\\": "');
});
