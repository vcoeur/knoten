import { newRevisionId } from "./newIds";

export interface FailedUpload {
  key: string;
  file: string;
  /** Null for the inbox. */
  note: { id: string; title: string } | null;
  error: unknown;
}

const prefix = "upload/";
export const isUpload = (key: string) => key.startsWith(prefix);

/** The files on their way to the server, whatever page is shown. One that fails is named until the user has read it, unless its page does that. */
export class Uploads {
  failed: FailedUpload[] = [];
  private readonly running = new Set<string>();
  private readonly listeners = new Set<() => void>();

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  /** One for each upload that would be lost if the page were closed now. */
  get keys(): string[] {
    return [...this.running];
  }

  /**
   * Follows an upload until its link is in the text.
   *
   * @param isShown tells whether the page that began the upload is still there, and says itself what has failed.
   */
  async follow<Result>(
    file: string,
    note: () => FailedUpload["note"],
    isShown: () => boolean,
    work: () => Promise<Result>,
  ): Promise<Result> {
    const key = `${prefix}${newRevisionId()}`;
    this.running.add(key);
    this.tell();
    try {
      return await work();
    } catch (error) {
      if (!isShown()) this.show([...this.failed, { key, file, note: note(), error }]);
      throw error;
    } finally {
      this.running.delete(key);
      this.tell();
    }
  }

  /** The user has agreed to lose what is still running, so nothing may ask about it any more. */
  forgetRunning(): void {
    this.running.clear();
    this.tell();
  }

  dismiss(key: string): void {
    this.show(this.failed.filter((upload) => upload.key !== key));
  }

  private show(failed: FailedUpload[]): void {
    this.failed = failed;
    this.tell();
  }

  private tell(): void {
    for (const listener of this.listeners) listener();
  }
}

export const uploads = new Uploads();
