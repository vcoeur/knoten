import { diffLines } from "diff";

export type DifferenceRow = { kind: "same" | "removed" | "added"; text: string } | { kind: "skipped"; lines: number };

const context = 3;
const longestSearch = 1000;

/** Splits after each line end, which stays with its line. */
const splitLines = (text: string) => text.match(/[^\n]*\n|[^\n]+$/g) ?? [];

/**
 * Compares two texts line by line. Returns null if that takes more than `longest` milliseconds, in which the page is blocked.
 * There can be very many rows: whoever shows them needs a limit.
 */
export function compareTexts(before: string, after: string, longest = longestSearch): DifferenceRow[] | null {
  const parts = diffLines(before, after, { timeout: longest });
  if (!parts) return null;
  const rows: DifferenceRow[] = [];
  parts.forEach((part, position) => {
    const lines = splitLines(part.value);
    if (part.added || part.removed) {
      for (const text of lines) rows.push({ kind: part.added ? "added" : "removed", text });
      return;
    }
    const start = position === 0 ? 0 : context;
    const end = position === parts.length - 1 ? 0 : context;
    const skipped = lines.length - start - end;
    if (skipped <= 1) {
      for (const text of lines) rows.push({ kind: "same", text });
      return;
    }
    for (const text of lines.slice(0, start)) rows.push({ kind: "same", text });
    rows.push({ kind: "skipped", lines: skipped });
    for (const text of lines.slice(lines.length - end)) rows.push({ kind: "same", text });
  });
  return rows;
}
