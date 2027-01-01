import { ApiError, type api } from "../api/client";
import type { Schema } from "../api/documents";
import { isUncertain } from "../notes/editing";
import { isSameProperty, isSameSchema, isSameType, propertyNamed, typeNamed } from "./rules";

export type SchemaServer = Pick<typeof api, "schema" | "saveSchema" | "renameInSchema">;

/** What the user wants of one type or one property. */
export interface WantedEntry {
  entry: "type" | "property";
  /** The name in the schema that the user has seen. Null for a new one. */
  name: string | null;
  newName: string;
  /** Makes the change in a schema that has the entry under this name. */
  change: (schema: Schema, name: string | null) => Schema;
}

/** Where the schema stands afterwards. Without a failure, everything is saved. */
export interface SavingResult {
  schema: Schema;
  /** What the entry is called there, or null if it is not in it. */
  name: string | null;
  failure: unknown;
}

const isConflict = (error: unknown) => error instanceof ApiError && error.kind === "conflict";

export const isIn = (schema: Schema, entry: WantedEntry["entry"], name: string) =>
  (entry === "type" ? typeNamed(schema, name) : propertyNamed(schema, name)) !== undefined;

/** Tells whether an entry is the same in two schemas, apart from its name. Null stands for an entry that is not there. */
function isSameEntry(
  entry: WantedEntry["entry"],
  [one, name]: [Schema, string | null],
  [other, otherName]: [Schema, string | null],
): boolean {
  if (name === null || otherName === null) return name === otherName;
  if (entry === "property") return isSameProperty(propertyNamed(one, name), propertyNamed(other, otherName));
  const type = typeNamed(one, name);
  return type !== undefined && isSameType({ ...type, type: otherName }, typeNamed(other, otherName));
}

/**
 * Renames the entry first, because that is what the server refuses most, and then saves the rest. If the schema is no longer what the
 * user has seen, or if an answer was lost, it reads the schema again: what the user wants can be there already. If someone else has only
 * changed other entries, nothing contradicts, and it tries once more.
 */
export async function saveEntry(
  server: SchemaServer,
  seen: Schema,
  wanted: WantedEntry,
  mayRepeat = true,
): Promise<SavingResult> {
  const { entry, newName, change } = wanted;
  let { name } = wanted;
  let schema = seen;
  const rename = async (from: string) => {
    const { revision } = await server.renameInSchema(entry, schema.revision, from, newName);
    const now = await server.schema();
    const isOnlyRenamed = now.revision === revision;
    schema = now;
    name = newName;
    if (!isOnlyRenamed) throw new ApiError(409, { error: "conflict", message: "" }, 0);
  };
  try {
    if (name !== null && name !== newName) await rename(name);
    const next = change(schema, name);
    if (!isSameSchema(schema, next)) await server.saveSchema(schema.revision, next);
    return { schema: next, name: newName, failure: null };
  } catch (failure) {
    if (!isConflict(failure) && !isUncertain(failure)) return { schema, name, failure };
    const now = await server.schema().catch(() => null);
    if (!now) return { schema, name, failure };
    const known = [name, newName].find((one) => one !== null && isIn(now, entry, one)) ?? null;
    const isDone = (known === null || known === newName) && isSameSchema(now, change(now, known));
    if (isDone) return { schema: now, name: known, failure: null };
    if (mayRepeat && isConflict(failure) && isSameEntry(entry, [seen, wanted.name], [now, known]))
      return saveEntry(server, now, { ...wanted, name: known }, false);
    return { schema: now, name: known, failure };
  }
}

/** Removes an entry. If someone else has done it, that is as good. */
export function removeEntry(
  server: SchemaServer,
  seen: Schema,
  entry: WantedEntry["entry"],
  name: string,
  change: (schema: Schema) => Schema,
): Promise<SavingResult> {
  return saveEntry(server, seen, { entry, name, newName: name, change });
}
