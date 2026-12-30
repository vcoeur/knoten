import { api } from "./api/client";
import type { Attachment } from "./api/documents";
import type { NoteContent } from "./notes/content";

const reference = /attachment:([0-9a-f]{64})/g;

/** The hashes of the files that a note uses, each once, in their order. */
export function filesIn({ body, properties }: Pick<NoteContent, "body" | "properties">): string[] {
  const hashes = new Set<string>();
  for (const text of [body, ...properties.map(([, json]) => json)]) {
    for (const [, hash] of text.matchAll(reference)) hashes.add(hash);
  }
  return [...hashes];
}

const known = new Map<string, Promise<Attachment | null>>();

/** What the server knows of a file. A hash always means the same file, so it is asked once. */
export function fileInfo(hash: string): Promise<Attachment | null> {
  const asked = known.get(hash);
  if (asked) return asked;
  const answer = api.attachment(hash);
  known.set(hash, answer);
  const forget = () => known.delete(hash);
  // A missing file can still be uploaded.
  answer.then((file) => file ?? forget(), forget);
  return answer;
}

export function showSize(bytes: number, language: string): string {
  const [size, unit] =
    bytes < 1000 ? [bytes, "byte"] : bytes < 1e6 ? [bytes / 1e3, "kilobyte"] : [bytes / 1e6, "megabyte"];
  return size.toLocaleString(language, {
    style: "unit",
    unit,
    unitDisplay: unit === "byte" ? "long" : "short",
    maximumFractionDigits: 1,
  });
}
