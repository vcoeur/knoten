import type { LoadedNote } from "../api/client";
import {
  changesBetween,
  changesFromAny,
  isAlreadyIn,
  isUnchanged,
  type NoteChanges,
  type NoteContent,
  repeatChanges,
} from "./content";
import type { Decision } from "./editing";
import type { Doubt } from "./unsaved";

/** What the page knows of a note. */
export interface Known {
  /** The version from which the changes of the user are counted. */
  base: LoadedNote;
  draft: NoteContent;
  decision: Decision | null;
  /** What was sent from the base and has no answer. */
  doubts: Doubt[];
}

/** Every content that the note may have on the server, as far as this page has caused it. */
export const startsOf = ({ base, doubts }: Pick<Known, "base" | "doubts">): NoteContent[] => [
  base.content,
  ...doubts.map(({ content }) => content),
];

/** What must be sent, so that the server has the draft whether or not it has saved what is in doubt. */
export const unsavedOf = (known: Omit<Known, "decision">): NoteChanges => changesFromAny(startsOf(known), known.draft);

/**
 * Decides what a version that this page did not know means for the text of the user.
 *
 * @param found what the server has now.
 * @param saved the doubt that the server has saved, and what it made of it.
 * @param changedBy the revision that a question names.
 * @returns what the page knows then, and whether there is more to send.
 */
export function compare(
  known: Known,
  found: LoadedNote,
  saved: { doubt: Doubt; content: NoteContent } | null,
  changedBy: string,
): { next: Known; hasMore: boolean } {
  const isNewer = found.revision !== known.base.revision; // Then no doubt can arrive any more.
  const settled = saved ? [{ ...saved.doubt, content: saved.content }] : [];
  const doubts = isNewer ? settled : known.doubts;
  const draft = isNewer && saved ? repeatChanges(saved.doubt.content, known.draft, saved.content) : known.draft;
  const moved = (draft: NoteContent, decision: Decision | null): Known => ({
    base: found,
    draft,
    decision,
    doubts: isNewer ? [] : doubts,
  });
  const ask = (decision: Decision) => ({ next: { ...known, draft, doubts, decision }, hasMore: false });

  if (isAlreadyIn(found.content, unsavedOf({ ...known, draft, doubts })))
    return { next: moved(found.content, null), hasMore: false };
  const question: Decision = { kind: "conflict", theirs: found, changedBy };
  if (known.decision?.kind === "conflict") return ask(question);
  if (found.summary.deleted) return ask({ kind: "in trash", theirs: found });
  const before = saved?.content ?? known.base.content;
  // If the user has hidden the note too, that is nothing to ask about.
  const hidden = draft.hidden && found.content.hidden ? before.hidden : found.content.hidden;
  if (!isUnchanged(changesBetween(before, { ...found.content, hidden }))) return ask(question);
  const stillOpen = known.decision?.kind === "unfinished" ? known.decision : null;
  return { next: moved(repeatChanges(before, draft, found.content), stillOpen), hasMore: true };
}
