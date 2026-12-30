import { type Extension, RangeSetBuilder } from "@codemirror/state";
import { Decoration, type DecorationSet, EditorView, ViewPlugin, type ViewUpdate } from "@codemirror/view";

/** The scripts that are written from right to left. */
const fromTheRight = /[\u0590-\u08ff\ufb1d-\ufdff\ufe70-\ufefc\u{10800}-\u{10fff}\u{1e800}-\u{1efff}]/u;
const ownDirection = Decoration.line({ attributes: { dir: "auto" } });

/** Only lines with such a script need it. In a very long line, it is looked for at the start. */
const longestSearched = 2_000;

function findLines(view: EditorView): DecorationSet {
  const builder = new RangeSetBuilder<Decoration>();
  const { doc } = view.state;
  let last = -1;
  for (const { from, to } of view.visibleRanges) {
    for (let line = doc.lineAt(from); ; line = doc.line(line.number + 1)) {
      if (line.from > last && fromTheRight.test(line.text.slice(0, longestSearched))) {
        builder.add(line.from, line.from, ownDirection);
      }
      last = Math.max(last, line.from);
      if (line.to >= to) break;
    }
  }
  return builder.finish();
}

/** Each line runs in the direction of its first letter, as its text does everywhere else. */
export const directions: Extension = [
  EditorView.perLineTextDirection.of(true),
  ViewPlugin.fromClass(
    class {
      decorations: DecorationSet;
      constructor(view: EditorView) {
        this.decorations = findLines(view);
      }
      update(update: ViewUpdate) {
        if (update.docChanged || update.viewportChanged) this.decorations = findLines(update.view);
      }
    },
    { decorations: (plugin) => plugin.decorations },
  ),
];
