import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, expect, test } from "vitest";
import { describe as describePackage } from "./libraries.ts";

let folder = "";
beforeEach(() => {
  folder = mkdtempSync(join(tmpdir(), "libraries-"));
});
afterEach(() => rmSync(folder, { recursive: true }));

function textsOf(name: string, files: string[]): string[] {
  writeFileSync(join(folder, "package.json"), JSON.stringify({ name, version: "1.0.0" }));
  for (const file of files) writeFileSync(join(folder, file), file);
  return describePackage(folder).texts;
}

test("files about licenses are read under all their usual names, and code is not", () => {
  const files = ["COPYRIGHT", "CopyrightNotice.txt", "LICENSE", "MIT-LICENSE.md", "NOTICE", "THIRD-PARTY-LICENSES.txt"];
  expect(textsOf("planted", [...files, "license.js", "Notice.d.ts", "README.md"])).toEqual(files);
});

test("what the bundler says of its own program is left out", () => {
  expect(textsOf("rolldown", ["LICENSE", "THIRD-PARTY-LICENSE"])).toEqual(["LICENSE"]);
});
