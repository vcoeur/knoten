import { ApiError, type LoadedNote } from "../api/client";
import type { NoteSummary, OpenConflict, Page, SavedNote } from "../api/documents";

import { changesBetween, isUnchanged, type NoteContent } from "./content";
import { isUncertain, type NoteServer } from "./editing";
import { newRevisionId } from "./newIds";
import { Unanswered } from "./unanswered";

/** The two versions as the page shows them. Each choice is about these, and changes nothing if one of them is no longer so. */
export interface ShownConflict {
  /** The version of the server: null if the note was removed for good, and for the schema. */
  first: LoadedNote | null;
  /** The conflict note, with the version of a device. */
  other: LoadedNote;
}

/** Tells whether this is the conflict note of the schema, which no list has and which is not an ordinary note. */
export const isOfSchema = ({ kind }: NoteSummary) => kind === "schema";

export interface ConflictServer extends Pick<NoteServer, "read" | "change" | "restore"> {
  conflicts(offset: number, limit: number, note?: string): Promise<Page<OpenConflict>>;
  remove(id: string, from: string): Promise<SavedNote>;
}

/** The text of one of the two notes is still only in this browser, so the page has not shown it. */
export class UnsavedText extends Error {}

/**
 * What the first note becomes with the other version. It keeps its title. Links that lead to the conflict note by another title then
 * lead to it. What one of the two hides from agents stays hidden.
 */
export function withOtherVersion(first: NoteContent, other: NoteContent): NoteContent {
  const added = other.aliases.filter((alias) => alias !== first.title && !first.aliases.includes(alias));
  const { kind, body, properties } = other;
  const aliases = [...first.aliases, ...added];
  return { title: first.title, kind, body, properties, aliases, hidden: first.hidden || other.hidden };
}

const endingOfSync = " (conflict, ";

/** The title that the note had before sync called it a conflict. */
export function titleBeforeConflict(title: string): string {
  const end = title.lastIndexOf(endingOfSync);
  return end > 0 ? title.slice(0, end) : title;
}

/** The title that the device had given the note, if the first note gets it as one more of its other titles. */
export function titleToAdd(first: NoteContent, other: NoteContent): string | undefined {
  const before = titleBeforeConflict(other.title); // Sync can have shortened it.
  const { aliases } = withOtherVersion(first, other);
  return aliases.slice(first.aliases.length).find((alias) => alias.startsWith(before));
}

/** Settles conflicts. Whatever step fails, both versions are still there: in a note, in its history or in the trash. */
export class Conflicts {
  /** How many choices have ended, to count the open conflicts again. */
  choices = 0;
  private readonly listeners = new Set<() => void>();
  private readonly unanswered = new Unanswered();
  private lastChoice: Promise<void> = Promise.resolve();

  constructor(
    private readonly server: ConflictServer,
    /** Saves the text of a note that is open in this tab, and tells whether the server has it all. */
    private readonly settle: (id: string) => Promise<boolean>,
  ) {}

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  /** Returns null if this is not the conflict note of an open conflict. The address can have the id in capital letters. */
  async read(address: string): Promise<ShownConflict | null> {
    const id = address.toLowerCase();
    await this.settle(id); // It can hold a new title, which settles the conflict.
    const [found] = (await this.server.conflicts(0, 1, id)).data;
    if (found?.conflict.id !== id) return null;
    const { first } = found;
    if (first) await this.settle(first.id);
    const [other, current] = await Promise.all([this.server.read(id), first && this.server.read(first.id)]);
    return { first: current, other };
  }

  keepCurrent = (shown: ShownConflict) => this.choose(shown, ({ other }) => this.remove(other));

  takeOther = (shown: ShownConflict) =>
    this.choose(shown, async ({ first, other }) => {
      if (!first) return;
      const changes = changesBetween(first.content, withOtherVersion(first.content, other.content));
      // Nothing is left to change if an earlier try has only failed to remove the other note.
      if (!isUnchanged(changes)) await this.change(first, changes);
      await this.remove(other);
    });

  /** The new title is what settles the conflict. */
  keepBoth = (shown: ShownConflict, title: string) =>
    this.choose(shown, async ({ other }) => {
      await this.change(other, { title });
    });

  /** Its request is not remembered: a note in the trash accepts no empty change, and a late one only does what was asked. */
  restoreFirst = (shown: ShownConflict) =>
    this.choose(shown, async ({ first }) => {
      if (first) await this.server.restore(first.summary.id, { from: first.revision });
    });

  /** One choice waits for the other: the user can leave the page while one is at work, and open it again. */
  private choose(shown: ShownConflict, action: (shown: ShownConflict) => Promise<void>): Promise<void> {
    const choice = this.lastChoice.then(() => this.carryOut(shown, action));
    this.lastChoice = choice.catch(() => {});
    return choice;
  }

  private async carryOut(shown: ShownConflict, action: (shown: ShownConflict) => Promise<void>): Promise<void> {
    try {
      for (const note of [shown.first, shown.other]) {
        if (note && !(await this.settle(note.summary.id))) throw new UnsavedText();
      }
      const other = await this.endRequests(shown.other);
      const first = shown.first && (await this.endRequests(shown.first)); // Last, or both could end in the trash.
      await action({ first, other });
    } finally {
      this.choices++;
      for (const listener of this.listeners) listener();
    }
  }

  /**
   * Returns the note once no earlier request can change it any more, if it still is as shown. A change of nothing makes a new revision,
   * so the server refuses what was sent from the one before.
   */
  private async endRequests(note: LoadedNote): Promise<LoadedNote> {
    const { summary, revision } = note;
    const now = await this.server.read(summary.id);
    if (now.revision !== revision) throw new ApiError(409, { error: "conflict", message: "" }, 0);
    return this.unanswered.has(summary.id, revision) ? this.change(note, {}) : note;
  }

  /** Returns the note with its new revision. If the answer is lost, the id of that revision tells whether the change was saved. */
  private async change(note: LoadedNote, changes: Partial<NoteContent>): Promise<LoadedNote> {
    const { summary, revision } = note;
    const wanted = newRevisionId();
    try {
      await this.send(note, () => this.server.change(summary.id, revision, changes, wanted));
    } catch (error) {
      if (!isUncertain(error) || (await this.server.read(summary.id)).revision !== wanted) throw error;
    }
    return { ...note, revision: wanted };
  }

  private remove(note: LoadedNote): Promise<void> {
    return this.send(note, () => this.server.remove(note.summary.id, note.revision));
  }

  /** Remembers the request until nothing that was sent from this revision can arrive any more. */
  private async send({ summary: { id }, revision }: LoadedNote, request: () => Promise<SavedNote>): Promise<void> {
    const hasEarlier = this.unanswered.has(id, revision);
    this.unanswered.add(id, revision);
    try {
      await request();
    } catch (error) {
      if (!hasEarlier && !isUncertain(error)) this.unanswered.remove(id);
      throw error;
    }
    this.unanswered.remove(id);
  }
}
