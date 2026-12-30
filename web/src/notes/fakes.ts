import { ApiError, type LoadedNote, NoAnswer } from "../api/client";
import type { SavedNote } from "../api/documents";
import { applyChanges, changesBetween, isUnchanged, type NoteChanges, type NoteContent } from "./content";
import type { TabStore, UnsavedText } from "./unsaved";

// What the tests of this folder use instead of the server and of the browser.

export const refusal = (status: number, error: string) => new ApiError(status, { error, message: error }, 0);

/** What the server makes of the changes to a note (`after` and `clean` in internal/notes). */
export function savedContent(before: NoteContent, changes: NoteChanges): NoteContent {
  const next = applyChanges(before, changes);
  const title = next.title.trim();
  const aliases = title === before.title ? next.aliases : [...next.aliases, before.title];
  const properties = next.properties.map(([name, json]): [string, string] => [name, json.replace(/([:,[{]) +/g, "$1")]);
  return { ...next, title, aliases: [...new Set(aliases)].filter((alias) => alias !== title), properties };
}

/** A server with one note, which behaves like the real one as far as saving goes. */
export class FakeServer {
  deleted = false;
  isPurged = false;
  sent: NoteChanges[] = [];
  /** What happens to the next requests, before or after the server has done its work. */
  before: (() => unknown)[] = [];
  after: (() => unknown)[] = [];
  beforeRead: (() => unknown)[] = [];
  /** Each change that was sent, to let it arrive once more, or late. */
  arrivals: (() => SavedNote)[] = [];
  content: NoteContent = {
    title: "Oak",
    kind: "note",
    body: "one",
    aliases: [],
    hidden: false,
    properties: [["height", "1.50"]],
  };
  private now = "r1";

  constructor(readonly id = "oak") {}

  private number = 1;
  private readonly earlier = new Map<string, NoteContent>();

  /** Counts the revisions. Those that the page does not name are r1, r2 and so on. */
  get revisionNumber() {
    return this.number;
  }
  set revisionNumber(number: number) {
    this.advance(this.content, `r${number}`);
    this.number = number;
  }

  private advance(content: NoteContent, id: string) {
    this.earlier.set(this.now, this.content);
    this.number++;
    this.content = content;
    this.now = id;
  }

  private get summary() {
    const { title, kind, hidden } = this.content;
    return { id: this.id, title, kind, hidden, created: "", updated: "", deleted: this.deleted ? "now" : null };
  }
  private saved = (): SavedNote => ({ ...this.summary, revision: this.now, changed: true });

  changeElsewhere(changes: NoteChanges) {
    this.advance(applyChanges(this.content, changes), `r${this.number + 1}`);
  }

  read = async (): Promise<LoadedNote> => {
    await this.beforeRead.shift()?.();
    if (this.isPurged) throw refusal(404, "not_found");
    return { summary: this.summary, revision: this.now, content: this.content };
  };

  revision = async (id: string): Promise<{ content: NoteContent }> => {
    const content = id === this.now ? this.content : this.earlier.get(id);
    if (!content || this.isPurged) throw refusal(404, "not_found");
    return { content };
  };

  private apply(from: string, changes: NoteChanges, newRevision: string): SavedNote {
    if (this.isPurged) throw refusal(404, "not_found");
    const isThere = isUnchanged(changesBetween(this.content, savedContent(this.content, changes)));
    if (newRevision === this.now && isThere) return this.saved(); // The same request once more.
    if (from !== this.now) throw refusal(409, "conflict");
    if (this.deleted) throw refusal(409, "in_trash");
    if (this.earlier.has(newRevision) || !/^[A-Z2-7]{26}$/.test(newRevision)) throw refusal(400, "invalid");
    this.advance(savedContent(this.content, changes), newRevision);
    return this.saved();
  }

  change = async (_id: string, from: string, changes: NoteChanges, newRevision: string): Promise<SavedNote> => {
    this.sent.push(changes);
    this.arrivals.push(() => this.apply(from, changes, newRevision));
    await this.before.shift()?.();
    const saved = this.apply(from, changes, newRevision);
    await this.after.shift()?.();
    return saved;
  };

  private moveToTrash(from: string): SavedNote {
    if (this.isPurged) throw refusal(404, "not_found");
    if (from !== this.now) throw refusal(409, "conflict");
    if (this.deleted) throw refusal(409, "in_trash");
    this.deleted = true;
    this.advance(this.content, `r${this.number + 1}`);
    return this.saved();
  }

  remove = async (_id: string, from: string): Promise<SavedNote> => {
    this.arrivals.push(() => this.moveToTrash(from));
    await this.before.shift()?.();
    const saved = this.moveToTrash(from);
    await this.after.shift()?.();
    return saved;
  };

  restore = async (_id: string, { from }: { from?: string }): Promise<SavedNote> => {
    await this.before.shift()?.();
    if (from !== undefined && from !== this.now) throw refusal(409, "conflict");
    if (!this.deleted) throw refusal(409, "not_in_trash");
    this.deleted = false;
    this.advance(this.content, `r${this.number + 1}`);
    const saved = this.saved();
    await this.after.shift()?.();
    return saved;
  };
}

export class FakeStore implements TabStore {
  texts = new Map<string, UnsavedText>();
  isFull = false;
  hangs = false;
  /** How long each call takes, in ms. */
  delay = 0;
  private isStopped = false;
  private wait = () => (this.delay > 0 ? new Promise<void>((resolve) => setTimeout(resolve, this.delay)) : null);
  put = async (text: UnsavedText) => {
    if (this.hangs) await new Promise(() => {});
    text = structuredClone(text); // As the browser does, before it writes.
    await this.wait();
    if (this.isFull) throw new Error("full");
    if (!this.isStopped) this.texts.set(text.key, text);
  };
  remove = async (key: string) => {
    await this.wait();
    this.texts.delete(key);
  };
  all = async () => [...this.texts.values()];
  stopKeeping = () => {
    this.isStopped = true;
  };
  get bodies() {
    return [...this.texts.values()].map((text) => text.changes.body);
  }
}

export const lose = () => {
  throw new NoAnswer("cut");
};
