import { withTextAtEnd } from "./content";
import { Keeper } from "./keeper";
import { newNoteId } from "./newIds";
import type { UnsavedStore, UnsavedText } from "./unsaved";

export interface CaptureServer {
  /** Makes the note `id` of the text. If it was made already, nothing happens. */
  capture(text: string, id: string): Promise<unknown>;
}

export interface CaptureView {
  text: string;
  isSending: boolean;
  error: unknown;
  browserKeepsText: boolean;
}

/** The text that the user types into the inbox, until it is a note. */
export class Capture {
  view: CaptureView = { text: "", isSending: false, error: null, browserKeepsText: true };
  private readonly keeper: Keeper;
  private readonly listeners = new Set<() => void>();
  /** The last text that was sent and is not known to be a note, and the id of that note. Another text is another note. */
  private sent: { text: string; id: string } | null = null;

  constructor(
    private readonly server: CaptureServer,
    private readonly store: UnsavedStore,
    private readonly tab: string,
  ) {
    this.keeper = new Keeper(
      store,
      `inbox/${tab}`,
      () => (this.isEmpty ? null : this.describe()),
      () => this.show({ browserKeepsText: !this.keeper.hasFailed }),
    );
  }

  get isEmpty(): boolean {
    return this.view.text.trim() === "";
  }

  /** Where the store keeps this text. */
  get key(): string {
    return this.keeper.key;
  }

  private describe(): Omit<UnsavedText, "key"> {
    const { text } = this.view;
    const sentAs = this.sent?.text === text ? { sentAs: this.sent.id } : {};
    return { noteId: null, tab: this.tab, title: "", revision: "", changes: { body: text }, ...sentAs, at: Date.now() };
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  edit(text: string): void {
    this.show({ text });
    this.keeper.keepSoon();
  }

  /** Adds the link to a file, also if the user has left the inbox in the meantime. */
  append(text: string): void {
    this.edit(withTextAtEnd(this.view.text, text));
  }

  keep(): Promise<void> {
    return this.keeper.keep();
  }

  /** Makes a note of the text. If an answer was lost, the same text goes out with the same id, so there are never two. */
  async send(): Promise<boolean> {
    const { text } = this.view;
    if (this.view.isSending || text.trim() === "") return false;
    if (this.sent?.text !== text) this.sent = { text, id: newNoteId() };
    const { id } = this.sent;
    this.show({ isSending: true, error: null });
    await this.keep(); // With the id, so that a crash forgets nothing.
    try {
      await this.server.capture(text, id);
      this.sent = null;
      // What was typed since stays.
      if (this.view.text === text) this.show({ text: "" });
      return true;
    } catch (error) {
      this.show({ error });
      return false;
    } finally {
      this.show({ isSending: false });
      await this.keep();
    }
  }

  /** Brings back a text that an earlier page left behind, after what is there now. */
  async takeUp(left: UnsavedText): Promise<void> {
    const { body = "" } = left.changes;
    if (this.isEmpty && left.sentAs) this.sent = { text: body, id: left.sentAs };
    const parts = [this.isEmpty ? "" : this.view.text, body].filter((part) => part !== "");
    this.show({ text: parts.join("\n\n") });
    await this.keep();
    if (!this.keeper.hasFailed) await this.store.remove(left.key);
  }

  private show(part: Partial<CaptureView>): void {
    this.view = { ...this.view, ...part };
    for (const listener of this.listeners) listener();
  }
}
