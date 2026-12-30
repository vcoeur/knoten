import {
  type ChangeSpec,
  EditorSelection,
  EditorState,
  type Extension,
  RangeSet,
  RangeSetBuilder,
  RangeValue,
  type Text,
  Transaction,
} from "@codemirror/state";
import { Decoration, type DecorationSet, EditorView, ViewPlugin, type ViewUpdate, WidgetType } from "@codemirror/view";
import { signOf, specialCharacters } from "./signs";

/*
 * The document is split at LF only, so a CR stays in the text as the last character of its line. This file hides the CR of
 * a CR LF, and keeps the two together: the cursor never stands between them, and a new line gets the line end of its
 * neighbours.
 */

/** Whether a position is between the CR and the LF of one line end. */
function isInsideLineEnd(doc: Text, position: number): boolean {
  return position > 0 && position < doc.length && doc.sliceString(position - 1, position + 1) === "\r\n";
}

/** The line end to use for a new line at a position: that of its line, or of the line before if it is the last one. */
export function lineBreakAt(doc: Text, position: number): string {
  let line = doc.lineAt(position);
  if (line.number === doc.lines && line.number > 1) line = doc.line(line.number - 1);
  return line.number < doc.lines && line.text.endsWith("\r") ? "\r\n" : "\n";
}

/** Text from outside gets plain line ends here. `keepLineEnds` then gives them the form that the note uses. */
export function withPlainLineEnds(text: string): string {
  return text.replace(/\r\n/g, "\n");
}

/** The commands that delete to the end of a word or line would see the CR as a part of it, and take the line end too. */
function goesTooFar(transaction: Transaction, deleted: Text): boolean {
  if (!transaction.isUserEvent("delete.forward") || deleted.length <= 2) return false;
  return deleted.sliceString(deleted.length - 2) === "\r\n";
}

const keepLineEnds = EditorState.transactionFilter.of((transaction) => {
  if (!transaction.docChanged) return transaction;
  const before = transaction.startState.doc;
  const corrections: ChangeSpec[] = [];
  transaction.changes.iterChanges((fromBefore, toBefore, fromAfter, toAfter, inserted) => {
    if (inserted.length === 0 && goesTooFar(transaction, before.slice(fromBefore, toBefore))) {
      corrections.push({ from: toAfter, insert: "\r\n" });
    }
    if (isInsideLineEnd(before, fromBefore)) corrections.push({ from: fromAfter - 1, to: fromAfter });
    if (inserted.lines > 1 && lineBreakAt(before, fromBefore) === "\r\n") {
      for (let number = 1; number < inserted.lines; number++) {
        const line = inserted.line(number);
        if (!line.text.endsWith("\r")) corrections.push({ from: fromAfter + line.to, insert: "\r" });
      }
    }
    if (isInsideLineEnd(before, toBefore)) corrections.push({ from: toAfter, insert: "\r" });
  });
  return corrections.length === 0 ? transaction : [transaction, { changes: corrections, sequential: true }];
});

/** Moves a selection that starts or ends inside a line end. Returns null if there is nothing to move. */
function correctedSelection(doc: Text, { ranges, mainIndex }: EditorSelection): EditorSelection | null {
  if (!ranges.some((range) => isInsideLineEnd(doc, range.from) || isInsideLineEnd(doc, range.to))) return null;
  const outside = (position: number) => (isInsideLineEnd(doc, position) ? position - 1 : position);
  const moved = ranges.map((range) => EditorSelection.range(outside(range.anchor), outside(range.head)));
  return EditorSelection.create(moved, mainIndex);
}

const keepCursorOutOfLineEnds = EditorState.transactionFilter.of((transaction) => {
  if (!transaction.docChanged && !transaction.selection) return transaction;
  const selection = correctedSelection(transaction.newDoc, transaction.newSelection);
  return selection ? [transaction, { selection, sequential: true }] : transaction;
});

/** Undo and redo pass by the filters, so that they put back exactly what was there. */
const correctCursorAfterUndo = EditorView.updateListener.of(({ docChanged, state, view }) => {
  const selection = docChanged && view.state === state && correctedSelection(state.doc, state.selection);
  if (selection) view.dispatch({ selection, annotations: Transaction.addToHistory.of(false) });
});

class LineEnd extends RangeValue {}
const lineEnd = new LineEnd();

/** Moving and deleting treat CR LF as one character. Only the lines around the cursor matter for that. */
const atomicLineEnds = EditorView.atomicRanges.of((view) => {
  const { doc, selection } = view.state;
  const around = new Set<number>();
  for (const { head } of selection.ranges) {
    const { number } = doc.lineAt(head);
    for (const near of [number - 1, number, number + 1]) if (near >= 1 && near < doc.lines) around.add(near);
  }
  const lineEnds = [...around]
    .sort((a, b) => a - b)
    .map((number) => doc.line(number))
    .filter((line) => line.text.endsWith("\r"))
    .map((line) => lineEnd.range(line.to - 1, line.to + 1));
  return RangeSet.of(lineEnds);
});

class SpecialCharacter extends WidgetType {
  constructor(private readonly character: string) {
    super();
  }
  eq(other: SpecialCharacter) {
    return other.character === this.character;
  }
  toDOM() {
    const sign = document.createElement("span");
    sign.className = "cm-specialChar";
    sign.textContent = signOf(this.character);
    sign.title = `U+${this.character.charCodeAt(0).toString(16).toUpperCase().padStart(4, "0")}`;
    return sign;
  }
}

const hidden = Decoration.replace({});

/** A line of nothing but such characters would hold up the page. The signs after these are left out. */
const mostSigns = 1_000;

function drawSpecialCharacters(view: EditorView) {
  const builder = new RangeSetBuilder<Decoration>();
  const { doc } = view.state;
  let left = mostSigns;
  for (const { from, to } of view.visibleRanges) {
    const text = doc.sliceString(from, Math.min(to + 1, doc.length));
    for (const { 0: character, index } of text.matchAll(specialCharacters)) {
      if (from + index >= to) break;
      const isLineEnd = character === "\r" && text[index + 1] === "\n";
      if (!isLineEnd && left-- <= 0) continue;
      const sign = isLineEnd ? hidden : Decoration.replace({ widget: new SpecialCharacter(character) });
      builder.add(from + index, from + index + 1, sign);
    }
  }
  return builder.finish();
}

/** `highlightSpecialChars` of CodeMirror is not used: it loses its places when text changes outside of the window. */
const showSpecialCharacters = ViewPlugin.fromClass(
  class {
    decorations: DecorationSet;
    constructor(view: EditorView) {
      this.decorations = drawSpecialCharacters(view);
    }
    update(update: ViewUpdate) {
      if (update.docChanged || update.viewportChanged) this.decorations = drawSpecialCharacters(update.view);
    }
  },
  { decorations: (plugin) => plugin.decorations },
);

/** The order matters: CodeMirror runs the filters from the last to the first. */
export const lineEnds: Extension = [
  EditorState.lineSeparator.of("\n"),
  keepCursorOutOfLineEnds,
  keepLineEnds,
  correctCursorAfterUndo,
  atomicLineEnds,
  showSpecialCharacters,
  EditorView.clipboardInputFilter.of(withPlainLineEnds),
  // Copying without a selection takes the line, which ends with its CR here.
  EditorView.clipboardOutputFilter.of((text, state) => (state.selection.main.empty ? text.replace(/\r$/, "") : text)),
];
