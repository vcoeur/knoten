import { describe, expect, it } from "vitest";
import { readTextPieces } from "./propertyLinks";

const hash = "0123456789abcdef".repeat(4);
const shown = (text: string) =>
  readTextPieces(text).map((piece) => {
    if (piece.kind === "note") return `${piece.title} as ${piece.text}`;
    return piece.kind === "file" ? `file ${piece.hash.slice(0, 4)}` : JSON.stringify(piece.text);
  });

describe("the links in a property", () => {
  it.each([
    ["[[Oak]]", ["Oak as Oak"]],
    ["[[Oak|the tree]]", ["Oak as the tree"]],
    ["[[Oak#Bark]]", ["Oak as Oak#Bark"]],
    ["[[ Oak | ]]", ["Oak as Oak"]],
    ["[[Plan [draft]]]", ["Plan [draft] as Plan [draft]"]],
    ["see [[Oak]] and [[Elm]].", ['"see "', "Oak as Oak", '" and "', "Elm as Elm", '"."']],
    [`attachment:${hash}`, ["file 0123"]],
    [`[[Oak]], attachment:${hash}`, ["Oak as Oak", '", "', "file 0123"]],
    [`[[attachment:${hash}]]`, [`attachment:${hash} as attachment:${hash}`]],
    // It is no Markdown, so nothing hides a link.
    ["`[[Oak]]`", ['"`"', "Oak as Oak", '"`"']],
    ["[[a [[Oak]]", ['"[[a "', "Oak as Oak"]],
  ])("are found in %s", (text, pieces) => {
    expect(shown(text)).toEqual(pieces);
  });

  it.each([
    "",
    "Oak",
    "[[Oak",
    "[[]]",
    "[[#Bark]]",
    "[[Oak\n]]",
    "attachment:0123",
    "javascript:x",
    `[[${"a".repeat(1001)}]]`,
  ])("are not seen in %s", (text) => {
    expect(readTextPieces(text)).toEqual(text === "" ? [] : [{ kind: "text", text }]);
  });

  it("are found in time also in a hostile text, and nothing of it is lost", () => {
    for (const part of ["[[", "[", "[[a", "[[a|", "[[a]]", "]]", "attachment:", `attachment:${hash}`]) {
      const text = part.repeat(Math.ceil(1_000_000 / part.length));
      const start = performance.now();
      const pieces = readTextPieces(text);
      expect(performance.now() - start, part).toBeLessThan(2000);
      const length = pieces.reduce((sum, piece) => {
        if (piece.kind === "text") return sum + piece.text.length;
        return sum + (piece.kind === "file" ? "attachment:".length + hash.length : `[[${piece.title}]]`.length);
      }, 0);
      expect(length, part).toBe(text.length);
    }
  });
});
