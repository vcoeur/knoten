import {
  forceCollide,
  forceLink,
  forceManyBody,
  forceSimulation,
  forceX,
  forceY,
  type SimulationNodeDatum,
} from "d3-force";
import type { Graph, GraphNode } from "./api/documents";
import { withoutDirectionSigns } from "./names";

export interface PlacedNote {
  note: GraphNode;
  label: string;
  x: number;
  y: number;
  width: number;
}

export interface PlacedLink {
  key: string;
  from: { x: number; y: number };
  to: { x: number; y: number };
  isBothWays: boolean;
}

export interface PlacedGraph {
  notes: PlacedNote[];
  links: PlacedLink[];
  /** The server has left some out. */
  hasMoreNotes: boolean;
  hasMoreLinks: boolean;
  bounds: { left: number; top: number; width: number; height: number };
}

export const labelHeight = 24;
const longestLabel = 24;
const letterWidth = 7.3; // Of the font with letters of one width, at 12 pixels.
const wideLetter =
  /[\u1100-\u115f\u2e80-\ua4cf\uac00-\ud7a3\uf900-\ufaff\ufe30-\ufe4f\uff00-\uff60\p{Extended_Pictographic}]/u;
const steps = 150;
/** Labels are wide, so they need less distance above each other than beside each other. */
const flatness = 2;

function shorten(title: string): string {
  const letters = Array.from(title);
  return letters.length > longestLabel ? `${letters.slice(0, longestLabel - 1).join("")}…` : title;
}

function widthOf(label: string): number {
  const letters = Array.from(label).reduce((sum, letter) => sum + (wideLetter.test(letter) ? 2 : 1), 0);
  return letters * letterWidth + 16;
}

interface Pair {
  from: string;
  to: string;
  isBothWays: boolean;
}

/** Makes one link of both directions. */
function pairsBetween(nodes: GraphNode[], edges: Graph["edges"]): Pair[] {
  const known = new Set(nodes.map((node) => node.id));
  const pairs = new Map<string, Pair>();
  for (const { from, to } of edges) {
    if (from === to || !known.has(from) || !known.has(to)) continue;
    const opposite = pairs.get(`${to} ${from}`);
    if (opposite) opposite.isBothWays = true;
    else pairs.set(`${from} ${to}`, { from, to, isBothWays: false });
  }
  return [...pairs.values()];
}

/** Where a line to another note leaves the label of a note. */
function edgeOf(note: PlacedNote, other: PlacedNote): { x: number; y: number } {
  const [dx, dy] = [other.x - note.x, other.y - note.y];
  const part = Math.min(note.width / 2 / Math.abs(dx), labelHeight / 2 / Math.abs(dy), 1);
  return { x: note.x + dx * part, y: note.y + dy * part };
}

/**
 * Gives the notes of a graph their places, with the first one in the middle. The same graph always looks the same. `showName` makes
 * the text of a label from a title.
 */
export function layOut(graph: Graph, showName: (title: string) => string = withoutDirectionSigns): PlacedGraph {
  const pairs = pairsBetween(graph.nodes, graph.edges);
  const bodies = graph.nodes.map((note, position) => {
    const label = shorten(showName(note.title));
    const middle: SimulationNodeDatum = position === 0 ? { fx: 0, fy: 0 } : {};
    return { ...middle, id: note.id, note, label, width: widthOf(label) };
  });
  type Body = (typeof bodies)[number];
  forceSimulation(bodies)
    .force("charge", forceManyBody().strength(-400))
    .force(
      "links",
      forceLink<Body, { source: string; target: string }>(pairs.map(({ from, to }) => ({ source: from, target: to })))
        .id((body) => body.id)
        .distance(150),
    )
    .force("x", forceX(0).strength(0.05))
    .force("y", forceY(0).strength(0.05))
    .force("space", forceCollide<Body>((body) => body.width / 2 + 6).iterations(3))
    .alphaDecay(1 - 0.001 ** (1 / steps))
    .stop()
    .tick(steps);

  const notes = bodies.map(({ note, label, width, x = 0, y = 0 }) => ({ note, label, width, x, y: y / flatness }));
  const placed = new Map(notes.map((note) => [note.note.id, note]));
  const links = pairs.flatMap(({ from, to, isBothWays }) => {
    const [start, end] = [placed.get(from), placed.get(to)];
    if (!start || !end) return [];
    return [{ key: `${from} ${to}`, from: edgeOf(start, end), to: edgeOf(end, start), isBothWays }];
  });
  const left = Math.min(...notes.map((note) => note.x - note.width / 2));
  const right = Math.max(...notes.map((note) => note.x + note.width / 2));
  const top = Math.min(...notes.map((note) => note.y - labelHeight / 2));
  const bottom = Math.max(...notes.map((note) => note.y + labelHeight / 2));
  const bounds = { left, top, width: right - left, height: bottom - top };
  return { notes, links, hasMoreNotes: graph.more_nodes, hasMoreLinks: graph.more_edges, bounds };
}
