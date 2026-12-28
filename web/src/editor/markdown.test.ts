import { readFileSync } from "node:fs";
import { Text } from "@codemirror/state";
import { describe, expect, it, vi } from "vitest";
import { definitionsOf, findInLeaf, isLeaf, markdownLanguage } from "./markdown";
import coreCases from "./testing/core-cases.json";

interface CoreCase {
  body: string;
  links: { target: string; heading: string; label: string }[];
  tags: string[];
}

function find(body: string) {
  const doc = Text.of(body.split("\n"));
  const tree = markdownLanguage.parser.parse(body);
  const links: (CoreCase["links"][number] & { from: number; to: number })[] = [];
  const tags: { name: string; from: number; to: number }[] = [];
  tree.iterate({
    enter(node) {
      if (!isLeaf(node)) return;
      const found = findInLeaf(node, doc, definitionsOf(tree, doc));
      links.push(...found.links);
      tags.push(...found.tags);
    },
  });
  return { links, tags };
}

/** As the core stores tags: composed, in lowercase, sorted by their bytes, each once. */
function stored(tags: { name: string }[]): string[] {
  const names = tags.map((tag) =>
    tag.name
      .normalize("NFC")
      .replace(/\u0130/g, "i") // Go changes each letter by itself.
      .replace(/\u03a3/g, "\u03c3")
      .toLowerCase()
      .normalize("NFC"),
  );
  const encoder = new TextEncoder();
  const byBytes = (a: string, b: string) => Buffer.compare(encoder.encode(a), encoder.encode(b));
  return [...new Set(names)].sort(byBytes);
}

function summary(body: string) {
  const { links, tags } = find(body);
  return { links: links.map(({ target, heading, label }) => ({ target, heading, label })), tags: stored(tags) };
}

// Another set, written by the core, can be given in KNOTEN_CORE_CASES.
const file = process.env.KNOTEN_CORE_CASES;
const cases: CoreCase[] = file ? JSON.parse(readFileSync(file, "utf8")) : coreCases;

vi.setConfig({ testTimeout: 120_000 }); // For a large set.

describe("links and tags", () => {
  it("are those that the core finds", () => {
    const differences = cases.filter((one) => {
      const got = summary(one.body);
      return JSON.stringify(got) !== JSON.stringify({ links: one.links, tags: one.tags });
    });
    const shown = differences
      .sort((a, b) => a.body.length - b.body.length)
      .slice(0, 25)
      .map((one) => ({ body: one.body, core: { links: one.links, tags: one.tags }, here: summary(one.body) }));
    console.log(`${cases.length} notes, ${differences.length} differences`);
    for (const one of shown) console.log(JSON.stringify(one));
    // The two libraries differ on rare broken notes, such as a line of HTML right after a definition.
    expect(differences.length).toBeLessThanOrEqual(cases.length / 2000);
  });

  it("stand where they are written", () => {
    for (const { body } of cases) {
      const { links, tags } = find(body);
      for (const link of links) {
        const written = body.slice(link.from, link.to);
        expect(written).toMatch(/^!?\[\[[\s\S]*\]\]$/);
        expect(written).toContain(link.target);
      }
      for (const tag of tags) expect(body.slice(tag.from, tag.to)).toBe(`#${tag.name}`);
    }
  });
});
