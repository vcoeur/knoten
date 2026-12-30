import { expect, it } from "vitest";
import { ApiError } from "../src/api/client";
import type { ErrorDocument } from "../src/api/documents";
import { describeFailure } from "../src/failures";
import { en } from "../src/texts/en";
import { fr } from "../src/texts/fr";
import { startKnoten } from "./knoten";
import { logIn, newVisitor, openSetting } from "./visitor";

// src/failures.ts knows the sentences of the server by their words. If one changes there, this test fails.

const here = openSetting();

/** Sends something that is refused, and gives the error. Text goes as a file, and null means no body. */
const refused = (
  path: string,
  sent: object | string | null,
  page = here.page,
): Promise<{ status: number; document: ErrorDocument }> =>
  page.evaluate(
    async ([path, sent]) => {
      const form = new FormData();
      if (typeof sent === "string") form.set("file", new File(["x"], sent));
      const body =
        typeof sent === "string"
          ? { body: form }
          : { body: JSON.stringify(sent), headers: { "Content-Type": "application/json" } };
      const response = await fetch(`/api/v1/${path}`, { method: "POST", ...(sent !== null && body) });
      return { status: response.status, document: await response.json() };
    },
    [path, sent] as const,
  );

it("has an own sentence for each error of the server that a person can cause", async () => {
  await logIn(here.page);
  const { errors, settings } = en;
  const { limitNames } = settings;
  const cases: [path: string, sent: object | string, sentence: string][] = [
    ["notes", { title: "" }, errors.titleEmpty],
    ["notes", { title: "a|b" }, errors.titleSigns("|")],
    ["notes", { title: "a [[b" }, errors.titleSigns("[[")],
    ["notes", { title: "a\nb" }, errors.titleLineBreak],
    ["notes", { title: "a\\" }, errors.titleEnd],
    ["notes", { title: "x".repeat(1001) }, errors.atMost(limitNames.name_bytes, "1 kB")],
    ["notes", { title: "x".repeat(7000) }, errors.over_limit],
    ["notes", { title: "a", aliases: ["a|b"] }, errors.titleSigns("|")],
    ["notes", { title: "a", aliases: ["x".repeat(1001)] }, errors.atMost(limitNames.name_bytes, "1 kB")],
    ["notes", { title: "a", kind: "Not one" }, errors.kind],
    ["notes", { title: "a", kind: "x".repeat(1001) }, errors.kind],
    ["notes", { title: "a", body: "\n".repeat(500_001) }, errors.atMost(limitNames.body_lines, "500,000")],
    [
      "notes",
      { title: "a", body: Array.from({ length: 100_001 }, (_, number) => `w${number}`).join(" ") },
      errors.atMost(limitNames.body_different_words, "100,000"),
    ],
    ["notes", { title: "a", body: "w ".repeat(1_000_001) }, errors.atMost(limitNames.body_words, "1,000,000")],
    [
      "notes",
      { title: "a", body: Array.from({ length: 20_001 }, (_, number) => `[[${number}]]`).join(" ") },
      errors.atMost(limitNames.links_tags_aliases_attachments, "20,000"),
    ],
    [
      "notes",
      { title: "a", properties: { long: "x".repeat(1_100_000) } },
      errors.atMost(limitNames.title_aliases_properties_bytes, "1 MB"),
    ],
    ["tokens", { name: "a\nb", access: "read" }, errors.tokenName],
    ["tokens", { name: "a", access: "read", expires: "2020-01-01T00:00:00Z" }, errors.tokenEnd],
    ["attachments", "x".repeat(1001), errors.fileName],
  ];
  const wrong: unknown[] = [];
  for (const [path, sent, sentence] of cases) {
    const { status, document } = await refused(path, sent);
    const failure = new ApiError(status, document, 0);
    const said = describeFailure(en, failure);
    if (said !== sentence) wrong.push([document.message.slice(0, 200), said, sentence]);
    if (describeFailure(fr, failure) === said || describeFailure(fr, failure).includes(document.message)) {
      wrong.push(["in French", document.message.slice(0, 200)]);
    }
  }
  expect(wrong).toEqual([]);
});

it("has an own sentence when no pairing code can hold the address of the server", async () => {
  // Only a server says this whose own name has other letters than a to z.
  const knoten = await startKnoten({ isEncrypted: false, publicUrl: "https://nötes.example.org" });
  try {
    const { page, context } = await newVisitor(here.browser, knoten.url);
    await logIn(page);
    const { status, document } = await refused("devices/code", null, page);
    await context.close();
    const failure = new ApiError(status, document, 0);
    const said = [describeFailure(en, failure), describeFailure(fr, failure)];
    expect(said, document.message.slice(0, 200)).toEqual([en.errors.pairingAddress, fr.errors.pairingAddress]);
  } finally {
    await knoten.stop();
  }
});
