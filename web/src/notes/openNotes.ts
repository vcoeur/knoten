import type { LoadedNote } from "../api/client";
import { withTextAtEnd } from "./content";
import { NoteEditing, type NoteServer } from "./editing";
import type { TabStore, UnsavedText } from "./unsaved";

/**
 * The notes in use in this tab: a page shows it, something in it is unsaved, or something is at work in it. Any other note is
 * read again when it is opened. A note whose text could not be saved stays here after the user has left it, and `left` names it.
 */
export class OpenNotes {
  /** Notes that nobody looks at any more, and that are not saved. */
  left: NoteEditing[] = [];
  private readonly notes = new Set<NoteEditing>();
  private readonly shown = new Set<NoteEditing>();
  private lastNumber = 0;
  private isForgotten = false;
  private readonly listeners = new Set<() => void>();

  constructor(
    private readonly server: NoteServer,
    readonly store: TabStore,
    private readonly tab: string,
    private readonly openTabs: () => Promise<(tab: string) => boolean>,
  ) {}

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  /** Returns the note with its unsaved text, or as the server has it. */
  async open(id: string): Promise<NoteEditing> {
    return this.find(id) ?? this.make(await this.server.read(id));
  }

  private find(id: string): NoteEditing | undefined {
    return [...this.notes].find((editing) => editing.id === id);
  }

  private make(note: LoadedNote): NoteEditing {
    const { id } = note.summary;
    const known = this.find(id); // It can have come into use during the reading.
    if (known) return known;
    const key = `${id}/${this.tab}/${++this.lastNumber}`;
    const editing = new NoteEditing(id, note, this.server, this.store, this.tab, key);
    editing.subscribe(() => {
      if (!this.shown.has(editing)) this.sort(editing);
    });
    return editing;
  }

  enter(editing: NoteEditing): void {
    this.shown.add(editing);
    this.sort(editing);
  }

  /** Saves the note of a page that closes. */
  leave(editing: NoteEditing): void {
    this.shown.delete(editing);
    void editing.save();
  }

  private sort(editing: NoteEditing): void {
    if (this.isForgotten) return;
    const isInUse = this.shown.has(editing) || editing.view.isDirty || editing.isAtWork;
    if (isInUse) this.notes.add(editing);
    else this.notes.delete(editing);
    this.tell();
  }

  /** Adds a text at the end of a note that the user may have left in the meantime. */
  async append(id: string, text: string): Promise<void> {
    const editing = await this.open(id);
    editing.edit({ body: withTextAtEnd(editing.view.draft.body, text) });
    if (!this.shown.has(editing)) await editing.save();
  }

  /** Saves a note before a page shows what the server has of it, such as its history. */
  async settle(id: string): Promise<boolean> {
    return (await this.find(id)?.save()) ?? true;
  }

  async saveAll(): Promise<void> {
    await Promise.all([...this.notes].map((editing) => editing.save()));
  }

  /** Gives up everything that is not saved, for good: this page keeps no text any more. The user must have agreed. */
  async forgetAll(): Promise<void> {
    const keys = this.unsavedKeys;
    this.store.stopKeeping();
    this.isForgotten = true;
    this.notes.clear();
    this.tell();
    await Promise.all(keys.map((key) => this.store.remove(key)));
  }

  /** Where the store keeps the unsaved notes of this tab, if the browser can keep them. */
  get unsavedKeys(): string[] {
    return [...this.notes].filter((editing) => editing.view.isDirty).map((editing) => editing.key);
  }

  async keepAll(): Promise<void> {
    await Promise.all([...this.notes].map((editing) => editing.keep()));
  }

  /** The texts that an earlier page left behind, the latest first. */
  async leftBehind(): Promise<UnsavedText[]> {
    const texts = await this.store.all();
    const isOpen = await this.openTabs();
    return texts.filter((text) => text.tab !== this.tab && !isOpen(text.tab)).sort((a, b) => b.at - a.at);
  }

  private tell(): void {
    this.left = [...this.notes].filter(
      (editing) => !this.shown.has(editing) && editing.view.isDirty && editing.view.activity.step !== "saving",
    );
    for (const listener of this.listeners) listener();
  }
}
