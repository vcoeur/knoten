import { useState } from "react";
import { useNavigate } from "react-router";
import { api } from "../api/client";
import { today } from "../dates";
import { problemsIn } from "../failures";
import type { Property } from "../notes/content";
import { createOrFind, createWithContent, type NewNote } from "../notes/create";
import { useIsShown } from "./basics";

/** What the window for a new note has in its fields at first. */
export interface StartOfNote {
  title: string;
  kind: string;
  type: string;
  values: Property[];
}

const typeForToday = (): Promise<string | null> =>
  api.schema().then(
    ({ today }) => today,
    () => null,
  );

/** Makes notes and opens them, unless what has asked for one is closed by then. Each call tells whether it has opened the note. */
export function useNewNote() {
  const navigate = useNavigate();
  const [error, setError] = useState<unknown>(null);
  const [unfinished, setUnfinished] = useState<StartOfNote | null>(null);
  const isShown = useIsShown();
  const open = async (find: () => Promise<string>) => {
    setError(null);
    try {
      const id = await find();
      if (isShown.current) navigate(`/notes/${id}?focus=end`);
      return isShown.current;
    } catch (failure) {
      setError(failure);
      return false;
    }
  };
  return {
    error,
    /** If the user has entered more than a title, a note that has this title already is not opened: the rest would be lost. */
    create: (note: NewNote, hasMore: boolean) =>
      open(() => (hasMore ? createWithContent({ ...note, body: "", aliases: [], hidden: false }) : createOrFind(note))),
    openToday: async () => {
      const day = today();
      setUnfinished(null);
      setError(null);
      try {
        const { id } = await api.today(day);
        if (isShown.current) navigate(`/notes/${id}?focus=end`);
      } catch (failure) {
        const type = problemsIn(failure).length > 0 ? await typeForToday() : null;
        if (type === null) setError(failure);
        else setUnfinished({ title: day, kind: "note", type, values: [["date", JSON.stringify(day)]] });
      }
    },
    /** The note of the day, if the schema requires something of it that only the user can tell. */
    unfinished,
    forgetUnfinished: () => setUnfinished(null),
  };
}
