import { ApiError, type LoadedNote, NoAnswer } from "../api/client";
import type { SavedNote } from "../api/documents";
import { compare, type Known, startsOf, unsavedOf } from "./compare";
import {
  changesBetween,
  doClash,
  isAlreadyIn,
  isJson,
  isUnchanged,
  type NoteChanges,
  type NoteContent,
  repeatChanges,
} from "./content";
import { Keeper } from "./keeper";
import { newRevisionId } from "./newIds";
import { type Doubt, type UnsavedStore, type UnsavedText, withLeftText } from "./unsaved";

/**
 * How saving works. `activity` is what the page is doing, and `decision` is what only the user can settle: the end of a save
 * never closes a question. Whatever replaces the draft or the base runs in a turn, one after the other (`inTurn`). An action
 * that had to wait looks at the draft and the question again, because the user can have typed, and the question can be another.
 * Whether the note is saved is not stored. It follows from the base, the draft and the doubts: a doubt is a content that was
 * sent from the revision of the base and has no answer, so the server can still save it. Each has the id of the revision that it
 * makes. Once the note has a newer revision, none can arrive any more, and the server knows which of these ids exists. A
 * change of nothing makes such a revision too. It is the barrier that ends what closed tabs have sent (`endRequests`).
 * Logging out closes the store instead (`stopKeeping`): it cannot wait for a save that itself waits for a login.
 */

export interface NoteServer {
  read(id: string): Promise<LoadedNote>;
  /** Always makes the revision `newRevision`, unless the note has another one than `from`. */
  change(id: string, from: string, changes: NoteChanges, newRevision: string): Promise<SavedNote>;
  revision(id: string): Promise<{ content: NoteContent }>;
  restore(id: string, options: { from?: string }): Promise<SavedNote>;
}

export type Activity =
  | { step: "idle" }
  | { step: "saving" }
  | { step: "looking" }
  /** Nothing is lost, and saving again can work. */
  | { step: "failed"; error: unknown };

/** Nothing is sent before the user has settled it. */
export type Decision =
  /** The note was changed elsewhere. `changedBy` is the revision that did it, before this page may have hidden the note. */
  | { kind: "conflict"; theirs: LoadedNote; changedBy: string }
  | { kind: "in trash"; theirs: LoadedNote }
  /** The note was removed for good. */
  | { kind: "gone" }
  /** The value of a property is not finished, such as JSON without its last bracket. */
  | { kind: "unfinished"; property: string };

/** What a page shows. Each change makes a new one. */
export interface EditingView {
  /** The note as the server has it, as far as this page knows. */
  base: LoadedNote;
  draft: NoteContent;
  /** The server may lack something of the draft. Only without this may a page say that the note is saved. */
  isDirty: boolean;
  /** The user wants the note hidden, and the server may show it. */
  canAgentsRead: boolean;
  activity: Activity;
  decision: Decision | null;
  /** The text of someone else, while the user puts both together by hand. */
  comparedWith: LoadedNote | null;
  browserKeepsText: boolean;
}

const idle: Activity = { step: "idle" };
const mostRounds = 5;

/** May the server have saved something, although it did not say so? */
export const isUncertain = (error: unknown) =>
  error instanceof NoAnswer || (error instanceof ApiError && error.status >= 500 && error.kind !== "in_use");

const unfinishedIn = ({ setProperties = [] }: NoteChanges): Decision | null => {
  const found = setProperties.find(([, json]) => !isJson(json));
  return found ? { kind: "unfinished", property: found[0] } : null;
};

const isEqual = (one: NoteContent, other: NoteContent) => isUnchanged(changesBetween(one, other));

const isRefused = (error: unknown, ...kinds: string[]) => error instanceof ApiError && kinds.includes(error.kind);

/** Tells whether an answer to one question also fits the other: only this page has changed the note since, by hiding it. */
function isSameQuestion(one: Decision | null, other: Decision | null): boolean {
  if (one?.kind !== "conflict" || other?.kind !== "conflict") return one === other;
  const [before, after] = [one.theirs.content, other.theirs.content];
  return isUnchanged(changesBetween({ ...before, hidden: before.hidden || after.hidden }, after));
}

/** The latest version of the note that this page knows. While the user has to decide, that is not the base. */
const latest = ({ base, decision }: EditingView) => (decision && "theirs" in decision ? decision.theirs : base);

/** The note as it is after a change. */
function loaded({ revision, changed: _changed, ...summary }: SavedNote, content: NoteContent): LoadedNote {
  return { summary, revision, content };
}

/** A note in the trash can only be read. A text that found its note in the trash while saving can still be edited. */
export const isReadOnly = (view: EditingView) =>
  view.decision?.kind !== "in trash" && latest(view).summary.deleted !== null;

/**
 * One note that is open for editing. It knows nothing of the page, so an answer that comes late, or after the user has gone
 * to another note, still reaches the right text. A browser that cannot keep the text does not stop the saving.
 */
export class NoteEditing {
  view: EditingView;
  private readonly keeper: Keeper;
  private readonly listeners = new Set<() => void>();
  /** How many turns run or wait. */
  private turns = 0;
  private lastTurn: Promise<unknown> = Promise.resolve();
  /** A save that waits, with nothing behind it. It will take what is unsaved then, so a second one is not needed. */
  private waitingSave: Promise<boolean> | null = null;
  private timesSetAside = 0;
  private timesTakenUp = 0;
  /** The open question is about a text that was brought back and did not start from the base. */
  private isFromElsewhere = false;
  /** The server has tidied up what was saved, and this page has not read the result yet. */
  private mustLook = false;
  private doubts: Doubt[] = [];
  /** What closed tabs have sent without an answer. It only counts until a barrier has ended it. */
  private strangers: Doubt[] = [];

  constructor(
    readonly id: string,
    note: LoadedNote,
    private readonly server: NoteServer,
    private readonly store: UnsavedStore,
    private readonly tab: string,
    /** Where the store keeps the unsaved text. Nothing else may use it. */
    readonly key = `${id}/${tab}`,
  ) {
    this.view = {
      base: note,
      draft: note.content,
      isDirty: false,
      canAgentsRead: false,
      activity: idle,
      decision: null,
      comparedWith: null,
      browserKeepsText: true,
    };
    const describe = () => (this.view.isDirty ? this.describeUnsaved() : null);
    this.keeper = new Keeper(store, key, describe, () => this.show({ browserKeepsText: !this.keeper.hasFailed }));
  }

  /** Something has not ended yet, although the page may know already that the note is saved. */
  get isAtWork(): boolean {
    return this.turns > 0;
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  /** Takes over what the user typed or chose. */
  edit(part: Partial<NoteContent>): void {
    this.show({ draft: { ...this.view.draft, ...part } });
    this.keeper.keepSoon();
  }

  /** Writes the unsaved text to the browser now. */
  keep(): Promise<void> {
    return this.keeper.keep();
  }

  /** Saves everything that is not saved. Tells whether the server has it all. */
  save(): Promise<boolean> {
    if (this.waitingSave) return this.waitingSave;
    const mustWait = this.isAtWork;
    const save = this.inTurn("saving", () => {
      this.waitingSave = null;
      return this.saveNow();
    }).then((isSaved) => this.waitingSave ?? isSaved); // Someone has asked for more in the meantime.
    if (mustWait) this.waitingSave = save;
    return save;
  }

  /** Hides the note because the user has just asked for it, also if only someone else has made it visible. */
  hide(): Promise<boolean> {
    this.edit({ hidden: true });
    return this.inTurn("saving", () => this.saveNow(true));
  }

  /** Puts the changes of the user on top of the text of someone else, and saves them. */
  keepMine(): Promise<boolean> {
    const isStillAsked = this.rememberQuestion();
    return this.inTurn("saving", () => {
      if (isStillAsked()) this.putOnTop();
      return this.saveNow();
    });
  }

  /** Lets the user put both texts together. The next save is a change on top of theirs. */
  editByHand(): Promise<void> {
    const isStillAsked = this.rememberQuestion();
    return this.inTurn("looking", async () => {
      if (isStillAsked() && this.putOnTop()) this.show({ comparedWith: this.view.base });
    });
  }

  stopComparing(): void {
    this.show({ comparedWith: null });
  }

  /** Gives up what is not saved. The user must have agreed. If what is typed after that does not fit theirs, the question stays. */
  takeTheirs(): Promise<void> {
    const { draft: givenUp } = this.view;
    const isStillAsked = this.rememberQuestion();
    return this.inTurn("looking", async () => {
      if (!isStillAsked()) return;
      const theirs = latest(this.view);
      if (doClash(givenUp, this.view.draft, theirs.content)) return;
      this.moveTo(theirs, repeatChanges(givenUp, this.view.draft, theirs.content), null);
      this.show({ comparedWith: null });
    });
  }

  /** Takes the note out of the trash. What is unsaved stays, and so does what the user has to decide. */
  restore(): Promise<void> {
    return this.inTurn("looking", () => this.restoreNow());
  }

  restoreAndSave(): Promise<boolean> {
    return this.inTurn("saving", async () => {
      try {
        await this.restoreNow();
      } catch (error) {
        this.fail(error);
        return false;
      }
      return this.saveNow();
    });
  }

  /** Reads what the server has now. What is unsaved stays, and so does what the user has to decide. */
  readAgain(): Promise<void> {
    return this.inTurn("looking", () => this.look());
  }

  /** Tells whether the server has all of a text that an earlier page left behind. */
  async hasSaved(left: UnsavedText): Promise<boolean> {
    const now = latest(this.view);
    if (isAlreadyIn(now.content, left.changes)) return true;
    const saved = await this.findSaved(left.doubts, now);
    return saved !== null && isAlreadyIn(saved.doubt.content, left.changes);
  }

  /** Ends the requests that a closed tab has sent without an answer. Tells whether the note has another version since. */
  async block(left: UnsavedText): Promise<boolean> {
    const before = latest(this.view).revision;
    if (left.doubts) await this.afterRequests(left, "looking", async () => {});
    return latest(this.view).revision !== before;
  }

  /** Removes a text that an earlier page left behind. */
  dismiss(left: UnsavedText): Promise<void> {
    return this.afterRequests(left, "saving", () => this.replaceCopy(left));
  }

  /** Brings back a text that an earlier page left behind. What is unsaved here is set aside in the same way. */
  takeUp(left: UnsavedText): Promise<void> {
    return this.afterRequests(left, "looking", async () => {
      if (!isAlreadyIn(this.view.draft, left.changes)) {
        const theirs = latest(this.view);
        const saved = await this.findSaved(left.doubts, theirs);
        // A barrier changes nothing that the user would have to look at. The trash does.
        const isComparable = left.revision === theirs.revision || !theirs.summary.deleted;
        const start = saved?.content ?? (isComparable ? await this.contentOf(left.revision, theirs) : null);
        await this.setAside();
        const isStillToHide = this.view.draft.hidden && !theirs.content.hidden;
        const onTop = withLeftText(theirs.content, left, saved?.doubt.content);
        const draft = isStillToHide ? { ...onTop, hidden: true } : onTop;
        const isDecided = [start, draft].some((content) => content && isEqual(content, theirs.content));
        const question: Decision | null = isDecided ? null : { kind: "conflict", theirs, changedBy: theirs.revision };
        const { decision } = this.view;
        this.moveTo(theirs, draft, decision?.kind === "gone" ? decision : question);
        this.isFromElsewhere = question !== null;
        this.timesTakenUp++;
      }
      await this.replaceCopy(left);
    });
  }

  /** Runs `work` once no request of a closed tab can arrive any more. Until then, the page warns if one can show the note. */
  private afterRequests(left: UnsavedText, step: "saving" | "looking", work: () => Promise<void>): Promise<void> {
    this.strangers.push(...(left.doubts ?? []));
    this.show({});
    return this.inTurn(step, async () => {
      await this.endRequests().catch((error) => {
        if (!isRefused(error, "not_found")) throw error;
        this.fail(error);
      });
      await work();
    });
  }

  /** Removes the copy of an earlier page, but only once this note has kept its own. */
  private async replaceCopy(left: UnsavedText): Promise<void> {
    await this.keep();
    if (!this.keeper.hasFailed && left.key !== this.key) await this.store.remove(left.key);
  }

  /** Keeps what is unsaved as a text that was left behind, also what is typed while the browser writes it. */
  private async setAside(): Promise<void> {
    let written: { key?: string; draft?: NoteContent } = {};
    while (this.view.isDirty && this.view.draft !== written.draft) {
      // A key of its own each time: another page may have read the text before and remove it by its key.
      const key = `${this.key}/aside-${++this.timesSetAside}`;
      const { draft } = this.view;
      await this.store.put({ ...this.describeUnsaved(), key, tab: "aside" });
      if (written.key) await this.store.remove(written.key);
      written = { key, draft };
    }
  }

  /** Runs `work` once everything that was asked for before has ended: at once, if nothing is at work. */
  private inTurn<Result>(step: "saving" | "looking", work: () => Promise<Result>): Promise<Result> {
    const run = async () => {
      this.show({ activity: { step } });
      try {
        return await work();
      } finally {
        await this.keep();
        this.turns--;
        this.show(this.view.activity.step === step ? { activity: idle } : {});
      }
    };
    this.waitingSave = null; // It comes too early for what this turn does.
    const turn = this.turns++ === 0 ? run() : this.lastTurn.then(run);
    this.lastTurn = turn.catch(() => {});
    return turn;
  }

  private get known(): Known {
    const { base, draft, decision } = this.view;
    return { base, draft, decision, doubts: this.doubts };
  }

  private unsaved(): NoteChanges {
    return unsavedOf(this.known);
  }

  private describeUnsaved(): Omit<UnsavedText, "key"> {
    const { base, draft } = this.view;
    // While the user has not decided, a later page must not take the text for one that started from theirs.
    const revision = this.isFromElsewhere ? "" : base.revision;
    const doubts = this.doubts.length > 0 ? { doubts: this.doubts } : {};
    const about = { noteId: this.id, tab: this.tab, title: draft.title, revision };
    const changes = { changes: this.unsaved(), aliasesBefore: base.content.aliases };
    return { ...about, ...changes, ...doubts, at: Date.now() };
  }

  // Everything below runs within a turn.

  private async saveNow(mustHide = false): Promise<boolean> {
    try {
      const { decision, isDirty } = this.view;
      const isDecided = decision && "theirs" in decision && !isDirty && !this.mustHideTheirs(mustHide);
      if (isDecided) this.moveTo(decision.theirs, decision.theirs.content, null); // Nothing is left to decide.
      let rounds = 0;
      while (this.canSend && (await this.sendOnce())) {
        if (++rounds === mostRounds) throw new NoAnswer("the note keeps changing");
      }
      await this.endRequests(mustHide);
    } catch (error) {
      this.fail(error);
    }
    return !this.view.isDirty;
  }

  private get canSend(): boolean {
    const { isDirty, decision } = this.view;
    return isDirty && (decision === null || decision.kind === "unfinished");
  }

  private fail(error: unknown): void {
    if (error instanceof ApiError && error.kind === "not_found") {
      this.doubts = []; // Nothing can be saved in it any more.
      this.strangers = [];
      this.show({ decision: { kind: "gone" } });
    } else this.show({ activity: { step: "failed", error } });
  }

  /**
   * Tells whether the user wants the note hidden although the question about the rest is open.
   *
   * @param isAsked tells that the user has just clicked. Without a click, what someone else made visible stays so.
   */
  private mustHideTheirs(isAsked: boolean): boolean {
    const { decision, draft } = this.view;
    if (decision?.kind !== "conflict" || !draft.hidden || !(isAsked || this.unsaved().hidden)) return false;
    return !decision.theirs.content.hidden && !decision.theirs.summary.deleted;
  }

  /**
   * Sees to it that no request without an answer can arrive any more, neither of this page nor of a closed tab. If one still could, a
   * barrier goes first: any new revision makes the server refuse it. If the note must be hidden during a question, that is the barrier.
   */
  private async endRequests(isAsked = false): Promise<void> {
    const canArrive = ({ from }: Doubt) => {
      const { revision, summary } = latest(this.view);
      return from === revision && !summary.deleted; // It has to leave the trash first, which makes a new revision.
    };
    for (let round = 0; round < mostRounds; round++) {
      const isHiding = this.mustHideTheirs(isAsked);
      if (!isHiding && this.strangers.length > 0) {
        await this.look();
        this.strangers = this.strangers.filter(canArrive);
      }
      if (!isHiding && ![...this.strangers, ...this.doubts].some(canArrive)) return;
      if (await this.addRevision(isHiding ? { hidden: true } : {})) this.strangers = [];
    }
    throw new NoAnswer("the note keeps changing");
  }

  /**
   * Changes the latest version that this page knows. During a question that is theirs, not the base, from which the changes of the user
   * are counted. Tells whether the server still had that version.
   */
  private async addRevision(changes: NoteChanges): Promise<boolean> {
    const { decision } = this.view;
    const now = latest(this.view);
    try {
      const saved = await this.server.change(this.id, now.revision, changes, newRevisionId());
      const changedBy = decision?.kind === "conflict" ? decision.changedBy : saved.revision;
      await this.compare(loaded(saved, { ...now.content, ...changes }), changedBy);
      return true;
    } catch (error) {
      if (!isRefused(error, "conflict", "in_trash")) throw error;
      await this.compare(await this.server.read(this.id));
      return false;
    }
  }

  /**
   * Sends what is unsaved. Tells whether there is more to send. Hiding goes alone and first: nothing else can hold it up, and a text
   * that agents should not see never arrives before it.
   */
  private async sendOnce(): Promise<boolean> {
    if (this.mustLook || this.doubts.length > 0) {
      const found = await this.server.read(this.id);
      if (found.revision !== this.view.base.revision) return this.compare(found);
      this.moveTo(found, repeatChanges(this.view.base.content, this.view.draft, found.content));
    }
    const { base, draft } = this.view;
    const isHiding = draft.hidden && startsOf(this.known).some(({ hidden }) => !hidden);
    const content = isHiding ? { ...base.content, hidden: true } : draft;
    const changes = changesBetween(base.content, content);
    const unfinished = unfinishedIn(changes);
    if (unfinished) {
      this.show({ decision: unfinished });
      return false;
    }
    // The same content goes out with the same id again, so that the doubts do not pile up.
    const known = this.doubts.find((doubt) => isUnchanged(changesBetween(doubt.content, content)));
    const doubt = known ?? { revision: newRevisionId(), from: base.revision, content };
    if (!known) this.doubts.push(doubt);
    await this.keep(); // With the id, so that a crash forgets nothing.
    let saved: SavedNote;
    try {
      saved = await this.server.change(this.id, base.revision, changes, doubt.revision);
    } catch (error) {
      const isLost = isUncertain(error);
      if (!isLost && !known) this.doubts = this.doubts.filter((other) => other !== doubt);
      if (!isLost && !isRefused(error, "conflict", "in_trash")) throw error;
      const found = await this.server.read(this.id).catch((failure) => {
        throw isLost ? error : failure;
      });
      if (isLost && found.revision === base.revision) throw error;
      return this.compare(found);
    }
    const now = { ...content, title: saved.title, kind: saved.kind, hidden: saved.hidden };
    this.moveTo(loaded(saved, now), repeatChanges(content, this.view.draft, now));
    if (isHiding) return true;
    this.show({ comparedWith: null });
    // The server keeps the old title as an alias, and tidies up aliases and properties.
    if ((changes.title ?? changes.aliases ?? changes.setProperties) === undefined) return false;
    this.mustLook = true;
    try {
      const found = await this.server.read(this.id);
      if (found.revision === saved.revision) this.moveTo(found, repeatChanges(now, this.view.draft, found.content));
    } catch {
      // The change is saved. The next save looks first.
    }
    return false;
  }

  private async look(): Promise<void> {
    const found = await this.server.read(this.id);
    const { base, draft } = this.view;
    if (found.revision === base.revision) this.moveTo(found, repeatChanges(base.content, draft, found.content));
    else await this.compare(found);
  }

  private async restoreNow(): Promise<void> {
    const { summary, revision } = latest(this.view);
    const restored = summary.deleted ? this.server.restore(this.id, { from: revision }) : Promise.resolve();
    const failure: unknown = await restored.then(
      () => null,
      (error) => error,
    );
    // It may have worked without an answer, or someone else has done it.
    await this.look().catch((error) => {
      throw failure ?? error;
    });
    if (failure !== null && latest(this.view).summary.deleted) throw failure;
  }

  /** Finds the change that the server has saved. All were sent from one revision, so it is one at most. */
  private async findSaved(doubts: Doubt[] = [], now: LoadedNote) {
    for (const doubt of doubts) {
      if (doubt.from === now.revision) continue; // It can still arrive.
      const content = await this.contentOf(doubt.revision, now);
      if (content) return { doubt, content };
    }
    return null;
  }

  /** What a revision holds, or null if there is no such revision. */
  private async contentOf(revision: string, now: LoadedNote): Promise<NoteContent | null> {
    if (revision === now.revision) return now.content;
    if (revision === "") return null;
    try {
      return (await this.server.revision(revision)).content;
    } catch (error) {
      if (isRefused(error, "not_found")) return null;
      throw error;
    }
  }

  /** Takes in a version that this page did not know. Tells whether there is more to send. */
  private async compare(found: LoadedNote, changedBy = found.revision): Promise<boolean> {
    const saved = await this.findSaved(this.doubts, found);
    const { next, hasMore } = compare(this.known, found, saved, changedBy); // Now, because the user can have typed meanwhile.
    this.become(next);
    return hasMore;
  }

  /** Returns a function that tells whether the question is still the one that the user sees now, and about the same text. */
  private rememberQuestion(): () => boolean {
    const { decision } = this.view;
    const { timesTakenUp } = this;
    return () => timesTakenUp === this.timesTakenUp && isSameQuestion(decision, this.view.decision);
  }

  /** Puts everything that is unsaved on top of theirs. */
  private putOnTop(): boolean {
    const { draft, decision } = this.view;
    if (decision?.kind !== "conflict") return false;
    const { theirs } = decision;
    const onTop = startsOf(this.known).reduce((onto, start) => repeatChanges(start, draft, onto), theirs.content);
    // The page has shown the note as hidden, so it must not come out visible because it is so in theirs.
    this.moveTo(
      theirs,
      { ...onTop, hidden: onTop.hidden || draft.hidden },
      theirs.summary.deleted ? { kind: "in trash", theirs } : null,
    );
    return true;
  }

  private moveTo(base: LoadedNote, draft: NoteContent, decision = this.view.decision): void {
    const doubts = base.revision === this.view.base.revision ? this.doubts : [];
    this.become({ base, draft, decision, doubts });
  }

  /** The only place where the base changes. */
  private become({ doubts, ...part }: Known): void {
    if (part.base !== this.view.base) this.mustLook = false;
    this.doubts = doubts;
    if (part.decision?.kind !== "conflict") this.isFromElsewhere = false;
    this.show(part);
  }

  private show(part: Partial<EditingView>): void {
    const view = { ...this.view, ...part };
    this.view = view;
    const unsaved = this.unsaved();
    view.isDirty = !isUnchanged(unsaved);
    const { revision, content } = latest(view);
    // A tab can have started from a version that this page has not seen yet.
    const open = [...this.strangers, ...this.doubts.filter(({ from }) => from === revision)];
    const canBecomeVisible = open.some((doubt) => !doubt.content.hidden);
    view.canAgentsRead = view.draft.hidden && (!content.hidden || canBecomeVisible);
    // These two are over when the user has corrected or taken back what could not be saved.
    if (view.activity.step === "failed" && !view.isDirty) view.activity = idle;
    if (view.decision?.kind === "unfinished") view.decision = unfinishedIn(unsaved);
    this.tell();
  }

  private tell(): void {
    for (const listener of this.listeners) listener();
  }
}
