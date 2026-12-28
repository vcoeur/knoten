import { syntaxTree } from "@codemirror/language";
import type { Text } from "@codemirror/state";
import { type EditorView, WidgetType } from "@codemirror/view";
import type { SyntaxNode } from "@lezer/common";
import { followLinksIn, imageAddress, type LinkAttributes, type LinkPiece, linkAttributes } from "./links";
import { pictureElement } from "./picture";
import { type Piece, type Range, readPieces } from "./pieces";
import { withSigns } from "./signs";
import type { EditorTexts } from "./texts";

const longestTable = 50_000;
const mostRows = 500;

/** A larger table stays text: the browser would need too long to lay it out. */
export function isTableToShow(node: SyntaxNode): boolean {
  if (node.to - node.from > longestTable) return false;
  let rows = 0;
  for (let row = node.firstChild; row; row = row.nextSibling) if (++rows > mostRows) return false;
  const delimiters = node.getChild("TableHeader")?.getChildren("TableDelimiter").length ?? 0;
  return rows * delimiters <= 5_000;
}

interface DrawnLink {
  element: HTMLElement;
  piece: LinkPiece;
}

/** The links in each table that is drawn. */
const linksOf = new WeakMap<Element, DrawnLink[]>();

/** Shows what the server has said about the links in the tables. A table is not drawn again: it can hold thousands. */
export function updateTables(view: EditorView): void {
  for (const table of view.contentDOM.querySelectorAll(".cm-table")) {
    const links = linksOf.get(table) ?? [];
    linksOf.set(
      table,
      links.filter((link) => !becomesPicture(view, link)),
    );
  }
}

/** Updates one link. An image is a link until its file is known; then the picture takes its place. */
function becomesPicture(view: EditorView, { element, piece }: DrawnLink): boolean {
  const link = linkAttributes(view, piece, true);
  const picture = pictureOf(view, piece, link);
  if (picture) {
    element.replaceWith(picture);
    view.requestMeasure();
    return true;
  }
  for (const [name, value] of Object.entries(link)) {
    if (element.getAttribute(name) !== value) element.setAttribute(name, value);
  }
  return false;
}

function pictureOf(view: EditorView, piece: LinkPiece, link: LinkAttributes): HTMLElement | null {
  if (piece.kind !== "image" || piece.target.kind !== "attachment") return null;
  const address = imageAddress(view, piece.target.hash, true);
  return address === null ? null : pictureElement(view, address, piece.alt, link);
}

/** The cells of a row, by their column. The library has no node for an empty cell. */
function cellsOf(row: SyntaxNode): (Range | null)[] {
  const cells: (Range | null)[] = [];
  let current: Range | null = null;
  let isFirst = true;
  for (let child = row.firstChild; child; child = child.nextSibling) {
    if (child.name === "TableCell") current = { from: child.from, to: child.to };
    else if (child.name === "TableDelimiter") {
      if (!isFirst || current) cells.push(current);
      current = null;
    }
    isFirst = false;
  }
  if (current) cells.push(current);
  return cells;
}

function alignments(delimiterRow: string): string[] {
  const inner = delimiterRow.trim().replace(/^\||\|$/g, "");
  return inner.split("|").map((cell) => {
    const text = cell.trim();
    if (text.endsWith(":")) return text.startsWith(":") ? "center" : "right";
    return text.startsWith(":") ? "left" : "";
  });
}

const tags: Partial<Record<string, string>> = { emphasis: "em", strong: "strong", strike: "s", code: "code" };

/** Writes one cell. Everything from the note is set as text or as an attribute, never as HTML. */
function drawCell(view: EditorView, parent: HTMLElement, cell: Range, pieces: Piece[], links: DrawnLink[]): void {
  const { state } = view;
  const open: { element: HTMLElement; to: number }[] = [{ element: parent, to: cell.to }];
  let position = cell.from;
  let hiddenUntil = 0;
  const writeUntil = (end: number) => {
    const from = Math.max(position, Math.min(hiddenUntil, end));
    // In a table, \| stands for |, even in code.
    if (from < end) open[open.length - 1].element.append(withSigns(state.sliceDoc(from, end)).replace(/\\\|/g, "|"));
    position = Math.max(position, end);
  };
  const hides = pieces.flatMap((piece) => piece.hidden);
  const steps = [
    ...pieces.map((piece) => ({ at: piece.from, piece, hide: null })),
    ...hides.map((hide) => ({ at: hide.from, piece: null, hide })),
  ].sort((a, b) => a.at - b.at || (b.piece?.to ?? 0) - (a.piece?.to ?? 0));
  const closeUntil = (end: number) => {
    while (open.length > 1 && open[open.length - 1].to <= end) {
      writeUntil(open[open.length - 1].to);
      open.pop();
    }
    writeUntil(end);
  };
  for (const { at, piece, hide } of steps) {
    if (at < position && piece) continue; // Inside a picture.
    closeUntil(Math.max(at, position));
    if (hide) hiddenUntil = Math.max(hiddenUntil, hide.to);
    if (!piece) continue;
    const element = document.createElement(piece.kind === "style" ? (tags[piece.style] ?? "span") : "span");
    if (piece.kind === "style") element.className = `cm-${piece.style}`;
    else {
      const link = linkAttributes(view, piece, true);
      const picture = pictureOf(view, piece, link);
      if (picture) {
        open[open.length - 1].element.append(picture);
        position = piece.to;
        continue;
      }
      for (const [name, value] of Object.entries(link)) element.setAttribute(name, value);
      links.push({ element, piece });
    }
    open[open.length - 1].element.append(element);
    open.push({ element, to: Math.min(piece.to, open[open.length - 1].to) });
  }
  closeUntil(cell.to);
}

function drawTable(view: EditorView, table: HTMLElement, start: number): DrawnLink[] {
  const { state } = view;
  const links: DrawnLink[] = [];
  const indent = /^\s*/.exec(state.doc.lineAt(start).text) as RegExpExecArray;
  let node: SyntaxNode | null = syntaxTree(state).resolveInner(start + indent[0].length, 1);
  while (node && node.name !== "Table") node = node.parent;
  if (!node) return links;
  const delimiterRow = node.getChild("TableDelimiter");
  const aligned = delimiterRow ? alignments(state.sliceDoc(delimiterRow.from, delimiterRow.to)) : [];
  const rows = [...node.getChildren("TableHeader"), ...node.getChildren("TableRow")].map(cellsOf);
  const columns = Math.max(...rows.map((row) => row.length));
  const pieces = readPieces(node, state).sort((a, b) => a.from - b.from);
  let next = 0;
  table.replaceChildren(
    ...rows.map((cells, index) => {
      const row = document.createElement("tr");
      for (let column = 0; column < columns; column++) {
        const element = document.createElement(index === 0 ? "th" : "td");
        const cell = cells[column];
        element.dir = "auto";
        if (aligned[column]) element.style.textAlign = aligned[column];
        if (cell) {
          while (next < pieces.length && pieces[next].from < cell.from) next++;
          const first = next;
          while (next < pieces.length && pieces[next].from < cell.to) next++;
          element.dataset.at = String(cell.from - start);
          drawCell(view, element, cell, pieces.slice(first, next), links);
        }
        row.append(element);
      }
      return row;
    }),
  );
  return links;
}

export class NoteTable extends WidgetType {
  constructor(
    private readonly source: Text,
    private readonly isDark: boolean,
    private readonly texts: EditorTexts,
  ) {
    super();
  }

  eq(other: NoteTable) {
    return other.isDark === this.isDark && other.texts === this.texts && other.source.eq(this.source);
  }

  get estimatedHeight() {
    return this.source.lines * 32;
  }

  toDOM(view: EditorView) {
    const parent = document.createElement("div");
    parent.className = "cm-table";
    const table = parent.appendChild(document.createElement("table"));
    // The table knows its place only once it is in the page.
    queueMicrotask(() => {
      if (!parent.isConnected) return;
      linksOf.set(parent, drawTable(view, table, view.posAtDOM(parent)));
      view.requestMeasure();
    });
    followLinksIn(view, parent);
    parent.addEventListener("click", (event) => {
      const cell = event.target instanceof Element ? event.target.closest<HTMLElement>("[data-at]") : null;
      const isSelecting = window.getSelection()?.isCollapsed === false;
      if (event.defaultPrevented || isSelecting) return;
      view.dispatch({ selection: { anchor: view.posAtDOM(parent) + Number(cell?.dataset.at ?? 0) } });
      view.focus();
    });
    return parent;
  }
}
