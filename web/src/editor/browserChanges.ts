import {
  deleteCharBackwardStrict,
  deleteCharForward,
  deleteGroupBackward,
  deleteGroupForward,
  deleteLineBoundaryBackward,
  deleteLineBoundaryForward,
  deleteToLineEnd,
  deleteToLineStart,
} from "@codemirror/commands";
import { type Command, EditorView } from "@codemirror/view";
import { insertLineBreak } from "./commands";
import { withPlainLineEnds } from "./lineEnds";

/** What the browser's own delete commands do where nothing is selected. */
const deletions: Partial<Record<string, Command>> = {
  deleteContentBackward: deleteCharBackwardStrict,
  deleteContentForward: deleteCharForward,
  deleteWordBackward: deleteGroupBackward,
  deleteWordForward: deleteGroupForward,
  deleteSoftLineBackward: deleteLineBoundaryBackward,
  deleteSoftLineForward: deleteLineBoundaryForward,
  deleteHardLineBackward: deleteToLineStart,
  deleteHardLineForward: deleteToLineEnd,
};

/** On phones CodeMirror turns the commands to delete and to break a line into keys itself. Doing it here too would delete twice. */
const isPhone =
  /Android|Mobile\//.test(navigator.userAgent) || (/Apple/.test(navigator.vendor) && navigator.maxTouchPoints > 2);

function replaceSelection(view: EditorView, text: string): void {
  const userEvent = text === "" ? "delete.selection" : "input.type";
  view.dispatch(view.state.replaceSelection(text), { userEvent, scrollIntoView: true });
}

/** The text that the browser would insert. Null if it would insert something else. */
function insertedText({ inputType, data, dataTransfer }: InputEvent): string | null {
  if (inputType === "insertText") return data;
  if (inputType !== "insertReplacementText" && inputType !== "insertFromYank") return null;
  const text = data ?? dataTransfer?.getData("text/plain") ?? null;
  return text && withPlainLineEnds(text);
}

/** Correcting a word can concern other text than what is selected in the note so far. */
function selectTarget(view: EditorView, event: InputEvent): void {
  const [range] = event.inputType === "insertReplacementText" ? event.getTargetRanges() : [];
  if (!range || !view.contentDOM.contains(range.startContainer) || !view.contentDOM.contains(range.endContainer))
    return;
  const anchor = view.posAtDOM(range.startContainer, range.startOffset);
  const head = view.posAtDOM(range.endContainer, range.endOffset);
  view.dispatch({ selection: { anchor, head } });
}

/** The text nodes that the browser has just changed, with what was in them before. */
function changedTexts(records: MutationRecord[]): Map<Text, string> {
  const before = new Map<Text, string>();
  for (const { target, oldValue, addedNodes } of records) {
    if (target instanceof Text && !before.has(target)) before.set(target, oldValue ?? "");
    for (const node of addedNodes) if (node instanceof Text && !before.has(node)) before.set(node, "");
  }
  return before;
}

/**
 * Chrome counts the characters in front of the cursor before it tells that a composition starts. If the text in front of it
 * is shown in another way then, such as a table that opens, the cursor lands elsewhere. CodeMirror would draw the composed
 * text again, the composition would end, and its text would stay twice. So the cursor is put back before CodeMirror looks.
 */
function correctCursorAfterFirstInput(view: EditorView): void {
  const { offset } = view.domAtPos(view.state.selection.main.head);
  const observer = new MutationObserver(() => {}); // What it has seen before the first input is not of interest.
  observer.observe(view.contentDOM, {
    subtree: true,
    childList: true,
    characterData: true,
    characterDataOldValue: true,
  });
  const correct = (event: Event) => {
    const text = (event as InputEvent).data ?? "";
    const selection = document.getSelection();
    for (const [node, old] of changedTexts(observer.takeRecords())) {
      if (text === "" || !selection || selection.focusNode === node || !node.isConnected) continue;
      const start = [Math.min(offset, old.length), old.length, 0].find(
        (at) => old.slice(0, at) + text + old.slice(at) === node.data,
      );
      if (start !== undefined) selection.collapse(node, start + text.length);
    }
    stop();
  };
  const stop = () => {
    observer.disconnect();
    window.removeEventListener("input", correct, true);
  };
  // Only a listener of the window runs early enough: CodeMirror reads the page right after the first listener.
  window.addEventListener("input", correct, true);
  view.contentDOM.addEventListener("compositionend", stop, { once: true });
}

/**
 * The browser would make these changes in the page, where CodeMirror then reads the text again. When lines are joined, it
 * loses line ends next to tables and takes the signs of invisible characters for text. So the note is changed instead.
 */
export const browserChanges = EditorView.domEventHandlers({
  beforeinput(event, view) {
    const { inputType } = event;
    if (!event.cancelable || view.compositionStarted || view.state.readOnly) return false;
    if (!isPhone && (inputType === "insertParagraph" || inputType === "insertLineBreak")) return insertLineBreak(view);
    const isDeletion = inputType.startsWith("delete") && !isPhone;
    const text = isDeletion ? "" : insertedText(event);
    if (text !== null) selectTarget(view, event);
    if (view.state.selection.main.empty) return (isDeletion && deletions[inputType]?.(view)) ?? false;
    if (text === null) return false;
    replaceSelection(view, text);
    return true;
  },
  compositionstart(_event, view) {
    // The browser would write the composed text into a link or beside a hidden sign. CodeMirror then loses its place.
    const { doc, selection, readOnly } = view.state;
    const { from, to } = selection.main;
    // Without the text between them, a CR and an LF would become one line end, and the cursor would stand before it.
    const wouldJoin = doc.sliceString(Math.max(0, from - 1), from) === "\r" && doc.sliceString(to, to + 1) === "\n";
    if (from < to && !readOnly && !wouldJoin) replaceSelection(view, "");
    correctCursorAfterFirstInput(view);
    return false;
  },
});
