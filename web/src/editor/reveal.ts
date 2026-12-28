import { type EditorState, type Extension, StateEffect, StateField } from "@codemirror/state";
import { EditorView } from "@codemirror/view";

/** The lines that show their Markdown: those where the selection starts and ends, while the editor has the focus. */
interface Reveal {
  isFocused: boolean;
  /** While a mouse button is down nothing moves, or else the text would slip away under the pointer. */
  isHeld: boolean;
  lines: readonly { from: number; to: number }[];
}

export const setFocused = StateEffect.define<boolean>();
const setHeld = StateEffect.define<boolean>();

export const revealField = StateField.define<Reveal>({
  create: () => ({ isFocused: false, isHeld: false, lines: [] }),
  update(value, transaction) {
    let { isFocused, isHeld } = value;
    for (const effect of transaction.effects) {
      if (effect.is(setFocused)) isFocused = effect.value;
      if (effect.is(setHeld)) isHeld = effect.value;
    }
    const isSame = isFocused === value.isFocused && isHeld === value.isHeld;
    if (isSame && !transaction.docChanged && !transaction.selection && !transaction.reconfigured) return value;
    if (isHeld && !transaction.docChanged) return { ...value, isFocused, isHeld };
    const lines = isFocused && !transaction.state.readOnly ? cursorLines(transaction.state) : [];
    const isSameLines =
      lines.length === value.lines.length &&
      lines.every((line, index) => line.from === value.lines[index].from && line.to === value.lines[index].to);
    return isSame && isSameLines ? value : { isFocused, isHeld, lines: isSameLines ? value.lines : lines };
  },
});

/** The first and the last line of the selection, so that selecting everything does not show everything. */
function cursorLines(state: EditorState) {
  return state.selection.ranges.flatMap(({ anchor, head }) =>
    [anchor, head].map((position) => {
      const { from, to } = state.doc.lineAt(position);
      return { from, to };
    }),
  );
}

export function isRevealed(state: EditorState, from: number, to: number): boolean {
  return state.field(revealField).lines.some((line) => line.from <= to && line.to >= from);
}

export const reveal: Extension = [
  revealField,
  EditorView.focusChangeEffect.of((_state, isFocused) => setFocused.of(isFocused)),
  EditorView.domEventHandlers({
    mousedown(event, view) {
      if (event.button !== 0) return;
      view.dispatch({ effects: setHeld.of(true) });
      const release = () => {
        window.removeEventListener("mouseup", release, true);
        window.removeEventListener("blur", release);
        window.removeEventListener("dragend", release, true);
        // CodeMirror must first take the last position of the pointer.
        setTimeout(() => view.dispatch({ effects: setHeld.of(false) }));
      };
      window.addEventListener("mouseup", release, true);
      window.addEventListener("blur", release);
      window.addEventListener("dragend", release, true);
    },
  }),
];
