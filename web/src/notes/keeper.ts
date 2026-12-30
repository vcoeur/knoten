import type { UnsavedStore, UnsavedText } from "./unsaved";

const pause = 400;

/** Writes the unsaved text of one editor to the browser, a moment after each change, one write after the other. */
export class Keeper {
  /** The browser refused to keep the text, for example because its disk is full. */
  hasFailed = false;
  private timer: ReturnType<typeof setTimeout> | null = null;
  private writing: Promise<void> = Promise.resolve();
  /** A write that has not begun yet. It will take what is unsaved then, so a second one can never be needed. */
  private waiting: Promise<void> | null = null;
  private isKept = false;

  /** @param current returns what is unsaved at this moment, or null. */
  constructor(
    private readonly store: UnsavedStore,
    readonly key: string,
    private readonly current: () => Omit<UnsavedText, "key"> | null,
    private readonly changed: () => void,
  ) {}

  /** Does not start again with each key, so that someone who never pauses is protected too. */
  keepSoon(): void {
    this.timer ??= setTimeout(() => this.keep(), pause);
  }

  keep(): Promise<void> {
    if (this.timer) clearTimeout(this.timer);
    this.timer = null;
    if (this.waiting) return this.waiting;
    this.waiting = this.writing.then(() => {
      this.waiting = null;
      return this.write();
    });
    this.writing = this.waiting;
    return this.waiting;
  }

  private async write(): Promise<void> {
    const text = this.current();
    let failed = false;
    try {
      if (text) {
        this.isKept = true; // Also if it fails: it can still be written after that.
        await this.store.put({ ...text, key: this.key });
      } else if (this.isKept) {
        await this.store.remove(this.key);
        this.isKept = false;
      }
    } catch {
      failed = text !== null;
    }
    if (failed !== this.hasFailed) {
      this.hasFailed = failed;
      this.changed();
    }
  }
}
