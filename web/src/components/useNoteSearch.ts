import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { NoteSummary, Page } from "../api/documents";
import { readSearchInput } from "../search";

const pauseInTyping = 150;

export interface NoteSearch {
  input: string;
  kind: string;
  type: string;
  tag: string;
  /** Each is `NAME=VALUE`. */
  property: string[];
  offset: number;
  limit: number;
}

export interface FoundNotes extends Page<NoteSummary & { excerpt?: string }> {
  /** The words that were searched, without the tag. */
  query: string;
  input: string;
}

/** Lists or searches notes. The answer to an earlier question never replaces that to a later one. */
export function useNoteSearch({ input, kind, type, tag, property, offset, limit }: NoteSearch) {
  const [found, setFound] = useState<FoundNotes | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [isAsking, setIsAsking] = useState(true);
  const [attempt, setAttempt] = useState(0);

  const properties = JSON.stringify(property);

  // biome-ignore lint/correctness/useExhaustiveDependencies: attempt asks the same question again
  useEffect(() => {
    const abort = new AbortController();
    const typed = readSearchInput(input);
    const choice = { kind, type, tag: tag || typed.tag, property: JSON.parse(properties) as string[], limit, offset };
    setIsAsking(true);
    const timer = setTimeout(
      async () => {
        try {
          const page = await (typed.query
            ? api.search(typed.query, choice, abort.signal)
            : api.list(choice, { signal: abort.signal }));
          setFound({ ...page, query: typed.query, input });
          setError(null);
        } catch (failure) {
          if (abort.signal.aborted) return;
          setError(failure);
        }
        if (!abort.signal.aborted) setIsAsking(false);
      },
      input ? pauseInTyping : 0,
    );
    return () => {
      clearTimeout(timer);
      abort.abort();
    };
  }, [input, kind, type, tag, properties, offset, limit, attempt]);

  return { found, error, isAsking, askAgain: () => setAttempt((count) => count + 1) };
}
