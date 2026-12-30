import { describe, expect, it } from "vitest";
import type { Graph, GraphNode } from "./api/documents";
import { labelHeight, layOut } from "./graphLayout";

const node = (id: string, distance: number, title = id): GraphNode => ({
  id,
  title,
  kind: "note",
  hidden: false,
  created: "2026-12-26T00:00:00Z",
  updated: "2026-12-26T00:00:00Z",
  deleted: null,
  distance,
});

/** A note in the middle, and others in a chain around it. */
function star(count: number): Graph {
  const others = Array.from({ length: count }, (_, position) => `n${position}`);
  return {
    nodes: [node("middle", 0), ...others.map((id) => node(id, 1, `Note with the number ${id}`))],
    edges: others.flatMap((id, position) => [
      { from: "middle", to: id },
      { from: id, to: others[(position + 1) % count] },
    ]),
    more_nodes: false,
    more_edges: false,
  };
}

describe("the layout of a graph", () => {
  it("puts the note in the middle, and no label on another one", () => {
    const { notes, links } = layOut(star(40));
    expect(notes[0]).toMatchObject({ x: 0, y: 0, label: "middle" });
    expect(links).toHaveLength(80);
    const overlaps = notes.flatMap((a, position) =>
      notes
        .slice(position + 1)
        .filter((b) => Math.abs(a.x - b.x) < (a.width + b.width) / 2 && Math.abs(a.y - b.y) < labelHeight)
        .map((b) => `${a.label} / ${b.label}`),
    );
    expect(overlaps).toEqual([]);
  });

  it("shows both directions as one link, and leaves out a link to the note itself or to a note that is not there", () => {
    const { links } = layOut({
      nodes: [node("a", 0), node("b", 1)],
      edges: [
        { from: "a", to: "b" },
        { from: "b", to: "a" },
        { from: "a", to: "a" },
        { from: "a", to: "elsewhere" },
      ],
      more_nodes: false,
      more_edges: false,
    });
    expect(links).toMatchObject([{ key: "a b", isBothWays: true }]);
  });

  it("draws all that the server sends at most, and knows that there is more", () => {
    const nodes = Array.from({ length: 300 }, (_, position) => node(`n${position}`, Math.min(position, 2)));
    const all = nodes.flatMap((from) => nodes.slice(0, 40).map((to) => ({ from: to.id, to: from.id })));
    const edges = all.filter(({ from, to }) => Number(from.slice(1)) < Number(to.slice(1))).slice(0, 2000);
    const placed = layOut({ nodes, edges, more_nodes: true, more_edges: true });
    expect(placed.notes).toHaveLength(300);
    expect(placed.links).toHaveLength(2000);
    expect(placed).toMatchObject({ hasMoreNotes: true, hasMoreLinks: true });
    expect(layOut(star(1))).toMatchObject({ hasMoreNotes: false, hasMoreLinks: false });
  });

  it("shortens a long title, also one of signs that take two units", () => {
    const { notes } = layOut({
      nodes: [node("a", 0, "😀".repeat(400))],
      edges: [],
      more_nodes: false,
      more_edges: false,
    });
    expect(notes[0].label).toBe(`${"😀".repeat(23)}…`);
    expect(notes[0].width).toBeLessThan(400);
  });
});
