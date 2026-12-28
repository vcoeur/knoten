import { useState } from "react";
import { useNavigate } from "react-router";
import { api } from "../api/client";
import { today } from "../dates";
import { createOrFind } from "../notes/create";

/** Makes notes and opens them. */
export function useNewNote() {
  const navigate = useNavigate();
  const [error, setError] = useState<unknown>(null);
  const open = async (find: () => Promise<string>, focus = "") => {
    setError(null);
    try {
      navigate(`/notes/${await find()}${focus}`);
      return true;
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
