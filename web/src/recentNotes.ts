import { useSyncExternalStore } from "react";

export interface RecentNote {
  id: string;
  title: string;
  kind: string;
}

const storageKey = "knoten-recent";
const most = 20;
const listeners = new Set<() => void>();

function read(): RecentNote[] {
  try {
    return JSON.parse(sessionStorage.getItem(storageKey) ?? "[]") as RecentNote[];
  } catch {
    return [];
  }
}

let recent = read();

function write(notes: RecentNote[]): void {
  recent = notes;
  try {
    sessionStorage.setItem(storageKey, JSON.stringify(notes));
  } catch {
    // The bar then only lasts as long as the page.
  }
  for (const listener of listeners) listener();
}

/** Puts a note first in the bar, or gives it its new title there. */
export function remember({ id, title, kind }: RecentNote): void {
  write([{ id, title, kind }, ...recent.filter((note) => note.id !== id)].slice(0, most));
}

export const forgetRecent = (id: string) => write(recent.filter((note) => note.id !== id));

export const useRecentNotes = () =>
  useSyncExternalStore(
    (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    () => recent,
  );
