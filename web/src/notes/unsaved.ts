import { applyChanges, type NoteChanges, type NoteContent, repeatChanges } from "./content";

/** A change that was sent, and whose answer did not come. The server has it if it has this revision. */
export interface Doubt {
  revision: string;
  /** The revision from which it started. Once the note has another one, the change cannot arrive any more. */
  from: string;
  /** All that the note would then have, as it was sent. */
  content: NoteContent;
}

/** A text that the user typed and that the server does not have yet. */
export interface UnsavedText {
  key: string;
  /** Null for a text that was typed into the inbox and is not a note yet. */
  noteId: string | null;
  /** The browser tab in which it was typed. */
  tab: string;
  title: string;
  /** The revision from which the changes started. */
  revision: string;
  changes: NoteChanges;
  /** The other titles before the changes, so that one that the server has added since is not taken for removed. */
  aliasesBefore?: string[];
  /** What of it the server may have all the same, or may still get. */
  doubts?: Doubt[];
  /** The id with which this text for the inbox was sent. */
  sentAs?: string;
  at: number;
}

/**
 * What a note becomes if a text that was left behind is put on top of it.
 *
 * @param before is what the changes started from, as far as it is known.
 */
export function withLeftText(
  note: NoteContent,
  { changes, aliasesBefore = note.aliases }: UnsavedText,
  before: NoteContent = { ...note, aliases: aliasesBefore },
): NoteContent {
  return repeatChanges(before, applyChanges(before, changes), note);
}

/**
 * Each text has one owner: the open note or inbox field that wrote it, under a key that nothing else ever uses. Only the owner
 * removes it, once nothing is unsaved any more. A text whose browser tab was closed has no owner. It is removed when the server has
 * it, when a new owner has kept it under its own key, or when the user throws it away.
 *
 * Each call must end within a few seconds, because saving waits for it.
 */
export interface UnsavedStore {
  put(text: UnsavedText): Promise<void>;
  remove(key: string): Promise<void>;
  all(): Promise<UnsavedText[]>;
}

export interface TabStore extends UnsavedStore {
  /** The user has logged out: from now on, this page writes no text any more, also none that waits to be written. */
  stopKeeping(): void;
}

const longestWait = 2000;

/** Lets the calls to a store fail when it does not answer. What it does later still counts. */
export function withTimeLimit(store: TabStore): TabStore {
  const limited = <Answer>(work: Promise<Answer>): Promise<Answer> => {
    let timer: ReturnType<typeof setTimeout>;
    const end = new Promise<never>((_resolve, reject) => {
      timer = setTimeout(() => reject(new Error("the store of the browser does not answer")), longestWait);
    });
    return Promise.race([work, end]).finally(() => clearTimeout(timer));
  };
  return {
    put: (text) => limited(store.put(text)),
    remove: (key) => limited(store.remove(key)),
    all: () => limited(store.all()),
    stopKeeping: () => store.stopKeeping(),
  };
}

const storeName = "texts";

function finished(transaction: IDBTransaction): Promise<void> {
  return new Promise((resolve, reject) => {
    transaction.oncomplete = () => resolve();
    transaction.onabort = () => reject(transaction.error);
    transaction.onerror = () => reject(transaction.error);
  });
}

function open(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const request = indexedDB.open("knoten-unsaved", 1);
    request.onupgradeneeded = () => request.result.createObjectStore(storeName, { keyPath: "key" });
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error);
  });
}

/**
 * Keeps unsaved texts in the IndexedDB of the browser. localStorage would be simpler, but Chrome writes it to the disk only
 * after 5 seconds or more, and it has no room for a large note.
 */
export function browserStore(): TabStore {
  let database: Promise<IDBDatabase> | null = null;
  let isStopped = false;
  const connect = async () => {
    database ??= open();
    try {
      return await database;
    } catch (error) {
      database = null;
      throw error;
    }
  };
  const write = async (change: (texts: IDBObjectStore) => void) => {
    const transaction = (await connect()).transaction(storeName, "readwrite", { durability: "strict" });
    change(transaction.objectStore(storeName));
    transaction.commit(); // Otherwise a page that is being reloaded can be gone before the browser ends the write by itself.
    await finished(transaction);
  };
  return withTimeLimit({
    put: (text) => write((texts) => isStopped || texts.put(text)),
    remove: (key) => write((texts) => texts.delete(key)),
    all: async () => {
      const transaction = (await connect()).transaction(storeName);
      const request = transaction.objectStore(storeName).getAll();
      await finished(transaction);
      return request.result as UnsavedText[];
    },
    stopKeeping: () => {
      isStopped = true;
    },
  });
}
