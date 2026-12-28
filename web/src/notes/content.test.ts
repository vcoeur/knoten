import { expect, it } from "vitest";
import { rawFields } from "../api/rawJson";
import { applyChanges, changesBetween, encodeChanges, encodeContent, type NoteContent } from "./content";

const content: NoteContent = {
  title: "Oak",
  kind: "note",
  body: "a\r\nb",
  aliases: ["Tree"],
  hidden: false,
  properties: [
    ["height", "1.50"],
    ["big", "12345678901234567890"],
  ],
};

it("splits JSON without changing its values", () => {
  const json = '{ "a": 1.50 ,"b":"x\\"},{\\\\","c":[1,{"d":"]"}], "\\u0065":{}, "__proto__": null,"last":-1e400}';
  expect(rawFields(json)).toEqual([
    ["a", "1.50"],
    ["b", '"x\\"},{\\\\"'],
    ["c", '[1,{"d":"]"}]'],
    ["e", "{}"],
    ["__proto__", "null"],
    ["last", "-1e400"],
  ]);
  expect(rawFields("{}")).toEqual([]);
  for (const broken of ["", "[1]", '{"a', '{"a":"b', "{a:1}"]) expect(() => rawFields(broken)).toThrow(SyntaxError);
});

it("splits a large text quickly", () => {
  const body = '\\"line\n'.repeat(1_000_000);
  expect(rawFields(JSON.stringify({ body, after: 1 }))[1]).toEqual(["after", "1"]);
});

it("sends only the properties that changed, as they are written", () => {
  const later = {
    ...content,
    properties: [
      ["big", "12345678901234567890"],
      ["__proto__", "2.0"],
    ] as [string, string][],
  };
  const changes = changesBetween(content, later);
  expect(encodeChanges("r1", changes)).toBe(
    '{"from":"r1","set_properties":{"__proto__":2.0},"unset_properties":["height"]}',
  );
  expect(applyChanges(content, changes)).toEqual(later);
});

it("ignores the order of properties", () => {
  expect(changesBetween(content, { ...content, properties: [...content.properties].reverse() })).toEqual({});
});

it("writes a new note with its properties as they are", () => {
  expect(encodeContent({ title: "A", properties: [["n", "1.0"]] })).toBe('{"title":"A","properties":{"n":1.0}}');
});
