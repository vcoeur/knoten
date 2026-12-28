import { isolateHistory } from "@codemirror/commands";
import { Annotation } from "@codemirror/state";
import type { EditorView } from "@codemirror/view";

/** Marks a change that comes from the page, which must not be reported back to it. */
export const fromPage = Annotation.define<boolean>();

/** Replaces only the part that differs, so that the cursor stays, and can be undone. */
export function setText(view: EditorView, text: string): void {
  const now = view.state.sliceDoc();
  if (now === text) return;
  const shorter = Math.min(now.length, text.length);
  let start = 0;
  while (start < shorter && now[start] === text[start]) start++;
  let end = 0;
  while (end < shorter - start && now.at(-1 - end) === text.at(-1 - end)) end++;
  view.dispatch({
    changes: { from: start, to: now.length - end, insert: text.slice(start, text.length - end) },
    annotations: [fromPage.of(true), isolateHistory.of("full")],
    filter: false, // This text is exact already.
  });
}

/**
 * The texts that were given to the page and have not come back yet. When one of them comes back, it is an echo, and the user
 * may have typed more since.
 */
export class Echoes {
  private pending: string[] = [];

  given(text: string): void {
    this.pending.push(text);
    if (this.pending.length > 20) this.pending.shift();
  }

  isEcho(text: string): boolean {
    const index = this.pending.lastIndexOf(text);
    this.pending = index < 0 ? [] : this.pending.slice(index + 1);
    return index >= 0;
  }
}
