import { useEffect, useMemo, useSyncExternalStore } from "react";
import { type Answer, Lookup } from "../editor/lookup";

/** What several links of a page ask the server about. */
export interface SharedLookup<Value> {
  lookup: Lookup<Value>;
  subscribe: (listener: () => void) => () => void;
}

const mostQuestions = 100;

/**
 * Lets the links of a page ask by themselves only so often, because a note can name thousands of others. The rest stays unknown until
 * a click, which always asks.
 */
export function sparingly<Value>(ask: (key: string) => Promise<Value | null>) {
  let left = mostQuestions;
  return async (key: string, mustAsk = false): Promise<Value | null> => {
    if (!mustAsk && left-- <= 0) throw new Error("too many questions");
    return ask(key);
  };
}

/**
 * Asks a few at a time, as the editor does, so that what the user saves finds a free connection. Every link that is drawn asks, so
 * `ask` needs a limit of its own, such as `sparingly`. It must stay the same.
 */
export function useLookup<Value>(ask: (key: string, mustAsk?: boolean) => Promise<Value | null>): SharedLookup<Value> {
  const shared = useMemo(() => {
    const listeners = new Set<() => void>();
    const lookup = new Lookup(ask, () => {
      for (const listener of listeners) listener();
    });
    const subscribe = (listener: () => void) => {
      listeners.add(listener);
      return () => void listeners.delete(listener);
    };
    return { lookup, subscribe };
  }, [ask]);
  useEffect(() => () => shared.lookup.stop(), [shared]);
  return shared;
}

export function useLookedUp<Value>({ lookup, subscribe }: SharedLookup<Value>, key: string): Answer<Value> {
  useEffect(() => {
    lookup.get(key);
  }, [lookup, key]);
  useSyncExternalStore(subscribe, () => lookup.peek(key).state);
  return lookup.peek(key);
}
