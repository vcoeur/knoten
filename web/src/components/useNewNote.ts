import { useState } from "react";
import { useNavigate } from "react-router";
import { api } from "../api/client";
import { today } from "../dates";
import { createOrFind } from "../notes/create";
import { useIsShown } from "./basics";

/** Makes notes and opens them, unless what has asked for one is closed by then. Each call tells whether it has opened the note. */
export function useNewNote() {
  const navigate = useNavigate();
  const [error, setError] = useState<unknown>(null);
  const isShown = useIsShown();
  const open = async (find: () => Promise<string>, focus = "") => {
    setError(null);
    try {
      const id = await find();
      if (isShown.current) navigate(`/notes/${id}${focus}`);
      return isShown.current;
    } catch (failure) {
      setError(failure);
      return false;
    }
  };
  return {
    error,
    create: (title: string) => open(() => createOrFind(title), "?focus=end"),
    openToday: () =>
      open(async () => (await api.resolve(today()))?.id ?? createOrFind(today(), "journal"), "?focus=end"),
  };
}
