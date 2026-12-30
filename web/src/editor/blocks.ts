import { syntaxTree } from "@codemirror/language";
import { type EditorState, type Extension, Prec, StateField, type Transaction } from "@codemirror/state";
import {
  type Command,
  Decoration,
  type DecorationSet,
  EditorView,
  keymap,
  ViewPlugin,
  type WidgetType,
} from "@codemirror/view";
import type { SyntaxNode } from "@lezer/common";
import { Diagram } from "./diagram";
import { DrawingPreview } from "./drawing";
import { readScene, sourceOf } from "./drawingScene";
import { lookFacet } from "./host";
import { answersArrived } from "./lookups";
import { drawingPlace } from "./openDrawing";
import { allowanceField } from "./pictures";
import { isRevealed, revealField } from "./reveal";
import { isTableToShow, NoteTable, updateTables } from "./table";

/** A table, a diagram or a drawing, which is shown in place of its lines. */
interface Block {
  from: number;
  to: number;
  kind: "table" | "mermaid" | "drawing";
  widget: WidgetType;
}

interface Blocks {
  all: readonly Block[];
  shown: DecorationSet;
}

/** The lines between the fences, with their line ends. Null if the second fence is missing. */
export function fencedContent(state: EditorState, node: SyntaxNode): { from: number; to: number } | null {
  const marks = node.getChildren("CodeMark");
  if (marks.length < 2) return null;
  return { from: state.doc.lineAt(marks[0].from).to + 1, to: state.doc.lineAt(marks[1].from).from };
}

export function fenceName(state: EditorState, node: SyntaxNode): string {
  const info = node.getChild("CodeInfo");
  return info ? state.sliceDoc(info.from, info.to).trim() : "";
}

/** Whether the drawing between two positions is open in its window. */
function isOpenAt(state: EditorState, from: number, to: number): boolean {
  const place = state.field(drawingPlace, false);
  return place ? place.from > from && place.to <= to : false;
}

function readBlock(state: EditorState, node: SyntaxNode, from: number, to: number): Block | null {
  const { isDark, texts } = state.facet(lookFacet);
  if (node.name === "Table") {
    return isTableToShow(node)
      ? { from, to, kind: "table", widget: new NoteTable(state.doc.slice(from, to), isDark, texts) }
      : null;
  }
  const kind = fenceName(state, node);
  if (kind !== "mermaid" && kind !== "drawing") return null;
  const content = fencedContent(state, node);
  if (!content) return null;
  if (kind === "mermaid") {
    const source = state.sliceDoc(content.from, content.to).trim();
    return source ? { from, to, kind, widget: new Diagram(source, isDark, texts) } : null;
  }
  if (isOpenAt(state, from, to)) {
    return { from, to, kind, widget: new DrawingPreview("", false, isDark, texts, false, true) };
  }
  const source = sourceOf(state.sliceDoc(content.from, content.to));
  const scene = readScene(source);
  // What is not surely a harmless drawing stays text, and cannot be opened.
  if (!scene) return null;
  return {
    from,
    to,
    kind,
    widget: new DrawingPreview(source, scene.elements.length === 0, isDark, texts, state.readOnly, false),
  };
}

/** Finds the blocks. Those that did not change are kept, because a drawing can be long. Only the outer level is read. */
function findBlocks(state: EditorState, old: readonly Block[], transaction: Transaction | null): Block[] {
  const kept = new Map<number, Block>();
  for (const block of old) {
    if (transaction?.changes.touchesRange(block.from, block.to)) continue;
    const from = transaction ? transaction.changes.mapPos(block.from, 1) : block.from;
    const to = from + block.to - block.from;
    const { widget } = block;
    if (widget instanceof DrawingPreview && widget.isOpen !== isOpenAt(state, from, to)) continue;
    kept.set(from, { ...block, from, to });
  }
  const blocks: Block[] = [];
  for (let node = syntaxTree(state).topNode.firstChild; node; node = node.nextSibling) {
    if (node.name !== "Table" && node.name !== "FencedCode") continue;
    const { from } = state.doc.lineAt(node.from);
    const { to } = state.doc.lineAt(node.to);
    const same = kept.get(from);
    const block = same?.to === to ? same : readBlock(state, node, from, to);
    if (block) blocks.push(block);
  }
  return blocks;
}

function show(state: EditorState, all: readonly Block[]): DecorationSet {
  const closed = all.filter((block) => !isRevealed(state, block.from, block.to));
  return Decoration.set(
    closed.map(({ from, to, widget }) => Decoration.replace({ widget, block: true }).range(from, to)),
  );
}

const blocksField = StateField.define<Blocks>({
  create(state) {
    const all = findBlocks(state, [], null);
    return { all, shown: show(state, all) };
  },
  update(value, transaction) {
    const { startState, state } = transaction;
    const isOtherLook =
      startState.facet(lookFacet) !== state.facet(lookFacet) || startState.readOnly !== state.readOnly;
    const isOtherText = transaction.docChanged || syntaxTree(startState) !== syntaxTree(state);
    const isOtherReveal = startState.field(revealField) !== state.field(revealField);
    const isOtherOpen = !startState.field(drawingPlace, false) !== !state.field(drawingPlace, false);
    if (!isOtherLook && !isOtherText && !isOtherReveal && !isOtherOpen) return value;
    let { all } = value;
    if (isOtherLook || isOtherText || isOtherOpen) all = findBlocks(state, isOtherLook ? [] : all, transaction);
    return { all, shown: show(state, all) };
  },
  provide: (field) => EditorView.decorations.from(field, (value) => value.shown),
});

/** Whether a position is in a block that is shown in place of its text. */
export function blockAt(state: EditorState, position: number): boolean {
  let isInside = false;
  state.field(blocksField).shown.between(position, position, () => {
    isInside = true;
    return false;
  });
  return isInside;
}

/** Up and down go into a table or a diagram instead of over it. The text of a drawing is of no use to a reader. */
function enterBlock(isDown: boolean): Command {
  return (view) => {
    const { main } = view.state.selection;
    const { all, shown } = view.state.field(blocksField);
    if (!main.empty || shown.size === 0) return false;
    const { head } = view.moveVertically(main, isDown);
    const passed = all.filter(
      (block) =>
        block.kind !== "drawing" &&
        (isDown ? block.from > main.head && block.from <= head : block.to < main.head && block.to >= head),
    );
    const block = isDown ? passed[0] : passed.at(-1);
    if (!block) return false;
    const anchor = isDown ? block.from : view.state.doc.lineAt(block.to).from;
    view.dispatch({ selection: { anchor }, scrollIntoView: true, userEvent: "select" });
    return true;
  };
}

const blockKeys = Prec.high(
  keymap.of([
    { key: "ArrowDown", run: enterBlock(true) },
    { key: "ArrowUp", run: enterBlock(false) },
  ]),
);

const updating = ViewPlugin.define((view) => ({
  update(update) {
    const hasAnswers = update.transactions.some((one) => one.effects.some((effect) => effect.is(answersArrived)));
    if (hasAnswers) updateTables(view);
  },
}));

export const blocks: Extension = [allowanceField, blocksField, blockKeys, updating];
