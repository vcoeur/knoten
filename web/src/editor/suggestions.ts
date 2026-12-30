import {
  autocompletion,
  type Completion,
  type CompletionContext,
  type CompletionResult,
  pickedCompletion,
} from "@codemirror/autocomplete";
import type { Extension } from "@codemirror/state";
import type { EditorView } from "@codemirror/view";
import { isLiteral } from "./commands";
import { hostFacet, lookFacet } from "./host";
import { readNoteLink } from "./inlineReader";
import { withSigns } from "./signs";

const longestPrefix = 200;

/** The rest of a link behind the cursor: what is left of its title, then its heading and its label, up to the brackets. */
const restOfLink = /^([^[\]|#]*?)((?:#[^[\]|]*?)?(?:\\?\|[^[\]]*)?\]\])/;

/** Puts the title into [[ ]], with the cursor behind. In a link that is there already, it replaces only the old title. */
function insertTitle(view: EditorView, completion: Completion, from: number, to: number): void {
  const { state } = view;
  const [, oldTitle = "", end = ""] = restOfLink.exec(state.sliceDoc(to, state.doc.lineAt(to).to)) ?? [];
  const insert = end === "" ? `${completion.label}]]` : completion.label;
  view.dispatch({
    changes: { from, to: to + oldTitle.length, insert },
    selection: { anchor: from + insert.length + end.length },
    userEvent: "input.complete",
    annotations: pickedCompletion.of(completion),
    scrollIntoView: true,
  });
}

/** Some titles, such as a|b, would make a link to another note. */
const canBeLinked = ({ title }: { title: string }) => readNoteLink(`[[${title}]]`, 0)?.target === title;

/** Offers titles after [[. The server finds and sorts them. */
export async function suggestTitles(context: CompletionContext): Promise<CompletionResult | null> {
  const { state, pos } = context;
  const before = state.sliceDoc(Math.max(state.doc.lineAt(pos).from, pos - longestPrefix), pos);
  const prefix = /\[\[([^[\]|#]*)$/.exec(before)?.[1];
  if (prefix === undefined || isLiteral(state, pos)) return null;
  const { texts } = state.facet(lookFacet);
  try {
    const found = await state.facet(hostFacet).props.suggestTitles(prefix);
    if (context.aborted) return null;
    const options = found.filter(canBeLinked).map(({ title, kind }) => ({
      label: title,
      displayLabel: withSigns(title),
      detail: texts.kind[kind] ?? kind,
      apply: insertTitle,
    }));
    return options.length === 0 ? null : { from: pos - prefix.length, options, filter: false };
  } catch {
    return null; // Typing goes on without suggestions.
  }
}

export const suggestions: Extension = autocompletion({ override: [suggestTitles], icons: false });
