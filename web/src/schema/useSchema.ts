import { useSyncExternalStore } from "react";
import { type Asking, api } from "../api/client";
import type { Schema } from "../api/documents";
import { useAnswer } from "../components/useAnswer";

// The last schema that the server gave. Every page needs it, and it seldom changes, so the old one is shown until the next is there.
let known: Schema | null = null;
const listeners = new Set<() => void>();

const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => void listeners.delete(listener);
};

export function keepSchema(schema: Schema | null): void {
  if (JSON.stringify(known) === JSON.stringify(schema)) return;
  known = schema;
  for (const listener of listeners) listener();
}

/** Reads the schema, and lets every part of the page know it. */
export async function readSchema(asking: Asking = {}): Promise<Schema> {
  const schema = await api.schema(asking);
  keepSchema(schema);
  return schema;
}

/** The schema as it was given last. It asks nothing, so the page around must use `useSchema`. */
export const useKnownSchema = () => useSyncExternalStore(subscribe, () => known);

/** Asks for the schema when it is first shown, and again when `key` changes. With `neverOpensLogin`, a failure is left to others. */
export function useSchema(key = "", neverOpensLogin = false) {
  const found = useAnswer(key, (signal) => readSchema({ signal, neverOpensLogin }));
  return { ...found, schema: useKnownSchema() };
}
