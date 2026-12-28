import { isolateHistory, undo } from "@codemirror/commands";
import { forceParsing, syntaxTree } from "@codemirror/language";
import { type Text, Transaction, type TransactionSpec } from "@codemirror/state";
import type { EditorView } from "@codemirror/view";
import { fencedContent, fenceName } from "./blocks";
import { sourceOf } from "./drawingScene";
import { longestFormatted } from "./host";
import { lineBreakAt } from "./lineEnds";
import { drawingPlace, setPlace } from "./openDrawing";
import { type Allowance, allowanceField } from "./pictures";

/** In milliseconds. The Markdown of a note of 1 MB is read in about one second. */
const longestReading = 5_000;

/**
 * A drawing that is open. It is written into the note while the user draws, so that a crash loses little, but all of that
 * is one step for undo.
 */
export class DrawingSession {
  private written: string;
  private hasWritten = false;
  /** Something else has changed the note between two writes, so one step of undo is no longer all of the drawing. */
  private isMixed = false;
  /** The document after the last write, to see whether anything else has changed since. */
  private document: Text | null = null;
  /** Writes what the user has drawn since the last write. The window of the drawing sets this. */
  writeRest = () => {};

  private constructor(
    private readonly view: EditorView,
    readonly original: string,
    /** It was put into the note just now, so what is drawn in it belongs to the same step of undo. */
    private readonly isNew: boolean,
  ) {
    this.written = original;
    if (isNew) this.document = view.state.doc;
  }

  static open(view: EditorView, position: number, isNew = false): DrawingSession | null {
    if (view.state.readOnly) return null;
    forceParsing(view, view.state.doc.lineAt(position).to + 1, longestReading);
    const { state } = view;
    let node = syntaxTree(state).topNode.childAfter(position);
    if (node && node.from > state.doc.lineAt(position).to) node = null;
    if (node?.name !== "FencedCode" || fenceName(state, node) !== "drawing") return null;
    const place = fencedContent(state, node);
    if (!place) return null;
    view.dispatch({ effects: setPlace.of(place) });
    return new DrawingSession(view, state.sliceDoc(place.from, place.to), isNew);
  }

  /** Puts the drawing into the note. False if its text is not there any more, or is not what was written last. */
  write(scene: string): boolean {
    const place = this.view.state.field(drawingPlace);
    if (!place) return false;
    const lineBreak = lineBreakAt(this.view.state.doc, Math.max(0, place.from - 1));
    return this.replace(`${scene}\n`.replaceAll("\n", lineBreak));
  }

  /** Puts back exactly the drawing that was there. What else has changed in the note since then stays. */
  cancel(): boolean {
    if (!this.hasWritten) return true;
    if (!this.isMixed && !this.isNew && this.view.state.doc === this.document) {
      undo(this.view);
      this.written = this.original;
    } else if (!this.replace(this.original)) return false;
    this.hasWritten = false;
    this.isMixed = false;
    if (!this.isNew) this.document = null; // What is drawn from now on is a step of its own.
    return true;
  }

  get isChanged(): boolean {
    return this.hasWritten;
  }

  /** The drawing as it is in the note now. */
  get source(): string {
    return sourceOf(this.written);
  }

  /** Of the note, whose frame then also draws this drawing. */
  get allowance(): Allowance {
    return this.view.state.field(allowanceField);
  }

  /** Whether the note has become so long that it is only shown as plain text, without its drawings. */
  get isNoteTooLong(): boolean {
    return this.view.state.doc.length > longestFormatted;
  }

  /**
   * Closes the drawing and puts the cursor on a line behind it: a drawing that touches the cursor shows its text, and typing
   * there would break it. Returns false if the note has no line for the cursor.
   */
  close(): boolean {
    const { state } = this.view;
    const place = state.field(drawingPlace);
    const isWritten = place !== null && !state.readOnly && state.sliceDoc(place.from, place.to) === this.written;
    const beside = isWritten ? this.placeBeside(place) : {};
    this.view.dispatch({
      ...beside,
      effects: setPlace.of(null),
      annotations: [this.stepOfUndo(), isolateHistory.of("full")],
      filter: false, // The line end is right already.
    });
    return beside !== null;
  }

  /** The line for the cursor. Only a drawing that was changed gets a new one. */
  private placeBeside(place: { from: number; to: number }): TransactionSpec | null {
    const { doc, selection } = this.view.state;
    const first = doc.lineAt(place.from - 1);
    const last = doc.lineAt(place.to);
    const isTouched = selection.main.from <= last.to && selection.main.to >= first.from;
    if (!this.hasWritten && !isTouched) return {};
    const next = last.number < doc.lines ? last.to + 1 : null;
    if (next !== null && !this.isBlockAt(next)) return { selection: { anchor: next } };
    if (this.hasWritten) {
      const insert = lineBreakAt(doc, first.from);
      const from = next ?? last.to;
      return { changes: { from, insert }, selection: { anchor: next ?? from + insert.length } };
    }
    return first.number > 1 ? { selection: { anchor: doc.line(first.number - 1).from } } : null;
  }

  /** Whether another block starts at a line, which would then show its text in turn. */
  private isBlockAt(lineStart: number): boolean {
    const { to } = this.view.state.doc.lineAt(lineStart);
    forceParsing(this.view, to, longestReading);
    const block = syntaxTree(this.view.state).topNode.childAfter(lineStart);
    return block !== null && block.from <= to && /^(FencedCode|Table)$/.test(block.name);
  }

  /** The history joins a change of the first name to the one before, whatever that was. */
  private stepOfUndo() {
    return Transaction.userEvent.of(this.view.state.doc === this.document ? "input.type.compose" : "input.drawing");
  }

  private replace(text: string): boolean {
    const { state } = this.view;
    const place = state.field(drawingPlace);
    if (state.readOnly || !place || state.sliceDoc(place.from, place.to) !== this.written) return false;
    if (text === this.written) return true;
    const isNextWrite = state.doc === this.document;
    if (this.hasWritten && !isNextWrite) this.isMixed = true;
    this.view.dispatch({
      changes: { ...place, insert: state.toText(text) },
      effects: setPlace.of({ from: place.from, to: place.from + text.length }),
      annotations: [this.stepOfUndo(), ...(isNextWrite ? [] : [isolateHistory.of("before")])],
      filter: false, // The line ends are right already.
    });
    this.written = text;
    this.hasWritten = true;
    this.document = this.view.state.doc;
    return true;
  }
}

/** The end of the block at a line. The Markdown must have been read beyond it. Null if that takes too long. */
function endOfBlock(view: EditorView, lineEnd: number): number | null {
  const { length } = view.state.doc;
  for (let upTo = lineEnd; ; upTo = Math.min(length, upTo + 100_000)) {
    if (!forceParsing(view, upTo, longestReading)) return null;
    const block = syntaxTree(view.state).topNode.childBefore(lineEnd + 1);
    if (!block || block.to < upTo || upTo === length) return block ? Math.max(block.to, lineEnd) : lineEnd;
  }
}

/** Puts an empty drawing behind the paragraph, the list or the other block with the cursor. Returns its place, or null. */
export function insertDrawing(view: EditorView): number | null {
  const { state } = view;
  const { doc } = state;
  const line = doc.lineAt(state.selection.main.head);
  const blockEnd = doc.length > longestFormatted ? null : endOfBlock(view, line.to);
  if (blockEnd === null) return null;
  const end = doc.lineAt(blockEnd).to;
  const last = doc.lineAt(end);
  const isBlank = last.text.trim() === "";
  const hasNext = last.number < doc.lines && doc.line(last.number + 1).text.trim() !== "";
  const before = isBlank ? "" : "\n\n";
  const at = isBlank ? last.from : end;
  const insert = `${before}\`\`\`drawing\n\`\`\`${hasNext ? "\n" : ""}`;
  view.dispatch({
    changes: { from: at, insert },
    userEvent: "input.drawing",
    annotations: isolateHistory.of("full"),
  });
  return view.state.doc.line(last.number + (isBlank ? 0 : 2)).from;
}
