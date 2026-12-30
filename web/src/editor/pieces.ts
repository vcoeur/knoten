import { syntaxTree } from "@codemirror/language";
import type { EditorState } from "@codemirror/state";
import type { SyntaxNode, SyntaxNodeRef } from "@lezer/common";
import { readAddress, type Target } from "./addresses";
import type { Found } from "./inlineReader";
import { definitionsOf, findInLeaf, longestLeaf, longestParagraph } from "./markdown";

export interface Range {
  from: number;
  to: number;
}

export type Style = "emphasis" | "strong" | "strike" | "code" | "html" | "tag" | "plain";

/** A part of a paragraph that is shown in another way than it is written. `hidden` are the signs of Markdown in it. */
export type Piece = Range & { hidden: Range[] } & (
    | { kind: "style"; style: Style }
    | { kind: "note"; title: string }
    | { kind: "address"; target: Target }
    | { kind: "image"; target: Target; alt: string }
  );

const styles: Record<string, Style> = {
  Emphasis: "emphasis",
  StrongEmphasis: "strong",
  Strikethrough: "strike",
  InlineCode: "code",
  HTMLTag: "html",
  Comment: "html",
  ProcessingInstruction: "html",
};
const links = new Set(["Link", "Image", "Autolink"]);
const nothing: Found = { links: [], tags: [], addresses: [] };

/** Tells whether a range overlaps one of many, which are sorted and do not overlap each other. */
function overlapsAny(sorted: Range[], range: Range): boolean {
  let low = 0;
  let high = sorted.length;
  while (low < high) {
    const middle = (low + high) >> 1;
    if (sorted[middle].to <= range.from) low = middle + 1;
    else high = middle;
  }
  return low < sorted.length && sorted[low].from < range.to;
}

/** Counts the signs behind an address that belong to the sentence around it, as in (see https://example.org). */
function trailingSigns(address: string): number {
  let length = address.length;
  while (length > 0) {
    const last = address[length - 1];
    const isOpen = last === ")" && address.lastIndexOf("(", length - 1) >= 0;
    if (isOpen || !"?!.,:;*_~'\")".includes(last)) break;
    length--;
  }
  return address.length - length;
}

function marksOf(node: SyntaxNode): Range[] {
  const marks: Range[] = [];
  for (let child = node.firstChild; child; child = child.nextSibling) {
    if (/^(Emphasis|Strikethrough|Code|Link)Mark$/.test(child.name)) marks.push({ from: child.from, to: child.to });
  }
  return marks;
}

/** Reads [text](address "title"), ![text](address) and <address>. A link of another form stays as it is written. */
function readLink(node: SyntaxNode, state: EditorState): Piece | null {
  const { from, to } = node;
  const url = node.getChild("URL");
  const target = url && readAddress(state.sliceDoc(url.from, url.to));
  if (!url || !target) return null;
  if (node.name === "Autolink") return { kind: "address", from, to, target, hidden: marksOf(node) };
  const [open, close] = marksOf(node);
  if (!close || state.sliceDoc(close.from, close.to + 1) !== "](") return null;
  const isEmpty = state.sliceDoc(open.to, close.from).trim() === "";
  if (node.name === "Image") {
    const alt = state.sliceDoc(open.to, close.from);
    // An image of another site is not loaded, or else its owner could tell when the note is read. Its address is shown.
    if (target.kind === "web") {
      const hidden = [
        { from, to: url.from },
        { from: url.to, to },
      ];
      return { kind: "image", from, to, target, alt, hidden };
    }
    if (isEmpty) return { kind: "image", from, to, target, alt, hidden: [] };
    return { kind: "image", from, to, target, alt, hidden: [open, { from: close.from, to }] };
  }
  if (isEmpty) return null;
  return { kind: "address", from, to, target, hidden: [open, { from: close.from, to }] };
}

function readNote(link: Found["links"][number], state: EditorState): Piece {
  const { from, to, target, label } = link;
  const written = state.sliceDoc(from, to);
  const start = from + written.indexOf("[[") + 2;
  const bar = written.indexOf("|");
  const hidden: Range[] = [];
  if (label !== "") hidden.push({ from, to: from + bar + 1 }, { from: to - 2, to });
  else hidden.push({ from, to: start }, { from: bar < 0 ? to - 2 : from + bar, to });
  return { kind: "note", from, to, title: target, hidden };
}

/**
 * Reads one paragraph, heading, task or table. The Markdown library and the reader of the core must agree on a link or a
 * tag. What only one of them sees stays as it is written.
 */
export function readPieces(leaf: SyntaxNodeRef, state: EditorState): Piece[] {
  const isShort = leaf.to - leaf.from <= longestLeaf;
  const found = isShort ? findInLeaf(leaf, state.doc, definitionsOf(syntaxTree(state), state.doc)) : nothing;
  const pieces: Piece[] = [];
  const opaque: Range[] = [];
  const noteLinks = new Set<string>();
  const candidates: SyntaxNode[] = [];
  leaf.node.cursor().iterate((cursor) => {
    const { name, from, to } = cursor;
    if (name === "NoteLink") noteLinks.add(`${from}-${to}`);
    else if (name === "Escape")
      pieces.push({ kind: "style", style: "plain", from, to, hidden: [{ from, to: from + 1 }] });
    else if (links.has(name)) candidates.push(cursor.node);
    else if (name in styles) {
      const style = styles[name];
      pieces.push({ kind: "style", style, from, to, hidden: marksOf(cursor.node) });
      if (style === "code" || style === "html") opaque.push({ from, to });
    }
  });

  const isClear = (range: Range) => !overlapsAny(opaque, range);
  // The library reads nothing in a line that is too long for it.
  const isLong = leaf.to - leaf.from > longestParagraph;
  const notes = found.links.filter((link) => isLong || noteLinks.has(`${link.from}-${link.to}`));
  const tags = found.tags.filter(isClear);
  const addresses = found.addresses.filter(isClear);
  const known = [...notes, ...tags, ...addresses].sort((a, b) => a.from - b.from);
  for (const node of candidates) {
    const link = overlapsAny(known, node) ? null : readLink(node, state);
    if (link) pieces.push(link);
  }
  for (const link of notes) pieces.push(readNote(link, state));
  for (const { from, to } of tags) pieces.push({ kind: "style", style: "tag", from, to, hidden: [] });
  for (const { from, to: end } of addresses) {
    const to = end - trailingSigns(state.sliceDoc(from, end));
    const target = readAddress(state.sliceDoc(from, to));
    if (target) pieces.push({ kind: "address", from, to, target, hidden: [] });
  }
  return pieces;
}
