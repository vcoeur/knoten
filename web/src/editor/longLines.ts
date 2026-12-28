import { findClusterBreak, RangeSetBuilder, type Text } from "@codemirror/state";
import {
  Decoration,
  type DecorationSet,
  type EditorView,
  ViewPlugin,
  type ViewUpdate,
  WidgetType,
} from "@codemirror/view";

/** From this length on, a line is cut for the browser. No text that people write has signs joined over a thousand places. */
const longLine = 2_000;
const partLength = 250;

class Cut extends WidgetType {
  eq() {
    return true;
  }
  toDOM() {
    return document.createElement("span");
  }
}
const cut = Decoration.widget({ widget: new Cut() });

/** Signs that a browser joins with the ones before or behind them: accents, joiners, emoji, flags, and parts of Hangul. */
const joined =
  /[\p{M}\p{Cf}\p{Extended_Pictographic}\p{Emoji_Modifier}\p{Regional_Indicator}\u1100-\u11ff\ua960-\ua97f\ud7b0-\ud7ff]/u;
const nearby = 4;

/** Plain text needs no cut, and a cut would hide a match from the search of the browser. */
function needsCut(doc: Text, position: number): boolean {
  return joined.test(doc.sliceString(position - nearby, position + nearby));
}

/** The nearest place in front of a position that is not inside a sign, or the position if that sign is a very long one. */
function placeOfCut(doc: Text, position: number): number {
  const reach = 40;
  const before = doc.sliceString(position - reach, position + reach);
  const found = findClusterBreak(before, reach + 1, false);
  if (found > 0) return position - reach + found;
  return /[\udc00-\udfff]/.test(before[reach]) ? position - 1 : position;
}

/**
 * Chrome looks for the start of a joined sign, such as a family of emoji or a letter with accents, each time it places the
 * cursor. With 100,000 of them joined in one line it did not end in 6 s, also in plain text. Empty elements in between end
 * the search: then a key took 0.3 s. The text itself stays whole.
 */
function cutLongLines(view: EditorView): DecorationSet {
  const builder = new RangeSetBuilder<Decoration>();
  const { doc } = view.state;
  for (const { from, to } of view.visibleRanges) {
    for (let line = doc.lineAt(from); ; line = doc.line(line.number + 1)) {
      if (line.length > longLine) {
        const first = Math.floor(Math.max(0, from - line.from) / partLength) + 1;
        const end = Math.min(to, line.to);
        for (let at = line.from + first * partLength; at < end; at += partLength) {
          if (!needsCut(doc, at)) continue;
          const place = placeOfCut(doc, at);
          builder.add(place, place, cut);
        }
      }
      if (line.to >= to) break;
    }
  }
  return builder.finish();
}

export const longLines = ViewPlugin.fromClass(
  class {
    decorations: DecorationSet;
    constructor(view: EditorView) {
      this.decorations = cutLongLines(view);
    }
    update(update: ViewUpdate) {
      if (update.docChanged || update.viewportChanged) this.decorations = cutLongLines(update.view);
    }
  },
  { decorations: (plugin) => plugin.decorations },
);
