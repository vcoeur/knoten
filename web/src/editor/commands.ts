import {
  deleteCharBackwardStrict,
  history,
  historyKeymap,
  insertNewlineAndIndent,
  standardKeymap,
  transposeChars,
} from "@codemirror/commands";
import { syntaxTree } from "@codemirror/language";
import {
  type ChangeSpec,
  EditorSelection,
  type EditorState,
  type Extension,
  type Line,
  type SelectionRange,
  type StateCommand,
  Text,
} from "@codemirror/state";
import { type KeyBinding, keymap } from "@codemirror/view";

/** The signs in front of the text of a line: quotes, indent, and those of a list and a task. */
const lineStart = /^((?:[ \t]*>[ \t]?)*)([ \t]*)(?:([-+*]|\d{1,9}[.)])([ \t]+)(\[[ xX]\][ \t]+)?)?/;

function readLineStart(text: string) {
  const [all, quotes, indent, mark = "", space = "", task = ""] = lineStart.exec(text) as RegExpExecArray;
  return { length: all.length, quotes, indent, mark, space, task };
}

const isBlank = (text: string) => /^[ \t\r]*$/.test(text);

/** Whether a position is in code or HTML, where the signs of Markdown are ordinary text. */
export function isLiteral(state: EditorState, position: number): boolean {
  for (const side of [-1, 1] as const) {
    for (let node = syntaxTree(state).resolveInner(position, side); node.parent; node = node.parent) {
      if (/^(FencedCode|CodeBlock|HTMLBlock|CommentBlock|HorizontalRule)$/.test(node.name)) return true;
    }
  }
  return false;
}

const isLiteralLine = (state: EditorState, line: Line) =>
  isLiteral(state, line.from + (/^[ \t]*/.exec(line.text) as RegExpExecArray)[0].length);

const largestNumber = 999_999_999; // By CommonMark.

function nextMark(mark: string): string {
  const number = Number.parseInt(mark, 10);
  return Number.isNaN(number) || number >= largestNumber ? mark : `${number + 1}${mark.slice(-1)}`;
}

/**
 * What a new line needs before its LF. Behind a single CR, an LF alone would make a CR LF of the two, and Backspace would
 * then take the CR away too. Everywhere else `keepLineEnds` decides.
 */
const lineEndAt = (state: EditorState, position: number) =>
  state.sliceDoc(Math.max(0, position - 1), position) === "\r" ? "\r" : "";

function breakLine(state: EditorState, { from, to }: SelectionRange): { changes: ChangeSpec; range: SelectionRange } {
  const line = state.doc.lineAt(from);
  const start = readLineStart(line.text);
  const textStart = line.from + start.length;
  const literal = isLiteralLine(state, line);
  const hasMarks = !literal && (start.mark !== "" || start.quotes !== "");
  if (from === to && hasMarks && from >= textStart && isBlank(line.text.slice(start.length))) {
    // Enter in an empty item ends the list, and in an empty line of a quote the quote.
    const marksStart = line.from + (start.mark ? start.quotes.length : 0);
    return { changes: { from: marksStart, to: textStart }, range: EditorSelection.cursor(marksStart) };
  }
  let next = "";
  if (from >= textStart) {
    next = start.quotes + start.indent;
    if (start.mark && !literal) next += nextMark(start.mark) + start.space + (start.task && "[ ] ");
  } else if (from >= line.from + start.quotes.length) {
    next = start.quotes;
  }
  const lineEnd = lineEndAt(state, from);
  return {
    changes: { from, to, insert: Text.of([lineEnd, next]) },
    range: EditorSelection.cursor(from + lineEnd.length + 1 + next.length),
  };
}

/** Goes on with the list or the quote on the next line. Nothing else changes: later items keep their numbers. */
export const insertLineBreak: StateCommand = ({ state, dispatch }) => {
  if (state.readOnly) return false;
  const changes = state.changeByRange((range) => breakLine(state, range));
  dispatch(state.update(changes, { scrollIntoView: true, userEvent: "input" }));
  return true;
};

const insertPlainLineBreak: StateCommand = ({ state, dispatch }) => {
  if (state.readOnly) return false;
  const lineBreak = `${lineEndAt(state, state.selection.main.from)}\n`;
  dispatch(state.update(state.replaceSelection(lineBreak), { scrollIntoView: true, userEvent: "input" }));
  return true;
};

function selectedLines({ doc, selection }: EditorState): Line[] {
  const { from, to } = selection.main;
  const last = doc.lineAt(to);
  const lines: Line[] = [];
  for (let number = doc.lineAt(from).number; number <= last.number; number++) lines.push(doc.line(number));
  // A selection of whole lines ends at the start of the next one.
  if (lines.length > 1 && last.from === to) lines.pop();
  return lines;
}

/** Moves list items in or out. Anywhere else, Tab leaves the editor, as in any field. */
function moveItems(isInward: boolean): StateCommand {
  return ({ state, dispatch }) => {
    const items = selectedLines(state).filter((line) => readLineStart(line.text).mark && !isLiteralLine(state, line));
    if (state.readOnly || items.length === 0) return false;
    const changes = items.map((line): ChangeSpec => {
      const { quotes, indent, mark } = readLineStart(line.text);
      const at = line.from + quotes.length;
      const width = mark.length + 1;
      if (isInward) return { from: at, insert: " ".repeat(width) };
      const spaces = indent.startsWith("\t") ? 1 : Math.min(width, (/^ */.exec(indent) as RegExpExecArray)[0].length);
      return { from: at, to: at + spaces };
    });
    dispatch(state.update({ changes, scrollIntoView: true, userEvent: isInward ? "input.indent" : "delete.dedent" }));
    return true;
  };
}

function lengthOfRun(text: string, sign: string, isAtEnd: boolean): number {
  let length = 0;
  while (length < text.length && text.at(isAtEnd ? -1 - length : length) === sign) length++;
  return length;
}

/** Whether the signs behind the cursor end a format that starts in front of it, and do not start another one. */
function isBeforeEnd(state: EditorState, position: number, signs: string): boolean {
  const mark = syntaxTree(state).resolveInner(position, 1);
  const format = /^(Emphasis|Code)Mark$/.test(mark.name) ? mark.parent : null;
  if (format) return format.from < position;
  // With a blank in front of the last signs, they are not a format yet.
  return state.sliceDoc(state.doc.lineAt(position).from, position).includes(signs);
}

/** Puts signs such as ** around the selection, or takes them away. Without a selection, it goes out of them behind a text. */
export function toggleSigns(signs: string): StateCommand {
  const sign = signs[0];
  const isAround = (count: number) => (sign !== "*" ? count >= signs.length : count === 3 || count === signs.length);
  return ({ state, dispatch }) => {
    if (state.readOnly) return false;
    const changes = state.changeByRange((range) => {
      let { from, to } = range;
      const text = state.sliceDoc(from, to);
      if (/\n[ \t\r]*\n/.test(text)) return { range }; // Signs do not reach over paragraphs.
      if (text.trim() !== "") {
        from += text.length - text.trimStart().length;
        to -= text.length - text.trimEnd().length;
      }
      const before = lengthOfRun(state.sliceDoc(Math.max(0, from - 4), from), sign, true);
      const behind = lengthOfRun(state.sliceDoc(to, to + 4), sign, false);
      const width = signs.length;
      if (range.empty && !isAround(before) && isAround(behind) && isBeforeEnd(state, from, signs)) {
        return { range: EditorSelection.cursor(from + (sign === "*" ? width : behind)) };
      }
      if (isAround(Math.min(before, behind)) && (!range.empty || (isAround(before) && isAround(behind)))) {
        return {
          changes: [
            { from: from - width, to: from },
            { from: to, to: to + width },
          ],
          range: EditorSelection.range(from - width, to - width),
        };
      }
      return {
        changes: [
          { from, insert: signs },
          { from: to, insert: signs },
        ],
        range: EditorSelection.range(from + width, to + width),
      };
    });
    dispatch(state.update(changes, { scrollIntoView: true, userEvent: "input" }));
    return true;
  };
}

/** Makes a link of the selection. The cursor goes to the part that is missing. */
export const insertLink: StateCommand = ({ state, dispatch }) => {
  if (state.readOnly) return false;
  const changes = state.changeByRange(({ from, to }) => {
    const text = state.sliceDoc(from, to);
    const isAddress = /^https?:\/\/\S+$/.test(text);
    const insert = isAddress ? `[](${text})` : `[${text}]()`;
    const cursor = isAddress || text === "" ? from + 1 : from + insert.length - 1;
    return { changes: { from, to, insert }, range: EditorSelection.cursor(cursor) };
  });
  dispatch(state.update(changes, { scrollIntoView: true, userEvent: "input" }));
  return true;
};

const taskBox = /^(?:[ \t]*>[ \t]?)*[ \t]*(?:[-+*]|\d{1,9}[.)])[ \t]+\[([ xX])\](?=[ \t\r]|$)/;

/** The one character in the box of a task, and what a click makes of it. */
function taskChange(line: Line): { from: number; to: number; insert: string } | null {
  const match = taskBox.exec(line.text);
  if (!match) return null;
  const from = line.from + match[0].length - 2;
  return { from, to: from + 1, insert: match[1] === " " ? "x" : " " };
}

const toggleTasks: StateCommand = ({ state, dispatch }) => {
  const changes = selectedLines(state).flatMap((line) => (isLiteralLine(state, line) ? [] : (taskChange(line) ?? [])));
  if (state.readOnly || changes.length === 0) return false;
  dispatch(state.update({ changes, userEvent: "input.task" }));
  return true;
};

const ownKeys: KeyBinding[] = [
  { key: "Enter", run: insertLineBreak, shift: insertPlainLineBreak },
  { key: "Backspace", run: deleteCharBackwardStrict, shift: deleteCharBackwardStrict, preventDefault: true },
  { key: "Tab", run: moveItems(true), shift: moveItems(false) },
  { key: "Mod-b", run: toggleSigns("**"), preventDefault: true },
  { key: "Mod-i", run: toggleSigns("*"), preventDefault: true },
  { key: "Mod-e", run: toggleSigns("`"), preventDefault: true },
  { key: "Mod-k", run: insertLink, preventDefault: true },
  { key: "Mod-Enter", run: toggleTasks },
];

/** The rest of the usual keys. These two would change characters that the user did not touch. */
const usualKeys = standardKeymap.filter(({ run }) => run !== insertNewlineAndIndent && run !== transposeChars);

export const commands: Extension = [
  history({ minDepth: 1000 }),
  keymap.of([...ownKeys, ...historyKeymap, ...usualKeys]),
];
