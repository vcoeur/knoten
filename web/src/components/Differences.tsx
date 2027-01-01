import { useEffect, useMemo, useState } from "react";
import { compareTexts, type DifferenceRow } from "../differences";
import type { NoteContent } from "../notes/content";
import { useTexts } from "../preferences";
import type { Texts } from "../texts/en";

const mostRows = 1000;
const longestLine = 2000;

const withoutLineEnds = (text: string) => text.replace(/\r\n?/g, "\n");

/** Shows two texts line by line: red is only in `before`, green only in `after`. */
export function TextDifferences({ before, after, longest }: { before: string; after: string; longest?: number }) {
  const texts = useTexts();
  const rows = useMemo(() => compareTexts(before, after, longest), [before, after, longest]);
  if (before === after) return <p className="text-sm text-muted-foreground">{texts.history.noChanges}</p>;
  if (withoutLineEnds(before) === withoutLineEnds(after))
    return <p className="text-sm">{texts.differences.onlyLineEnds}</p>;
  if (!rows) return <p className="text-sm">{texts.differences.tooLarge}</p>;
  return (
    <div className="max-h-[50vh] overflow-auto rounded border bg-background font-mono text-xs text-foreground">
      {rows.slice(0, mostRows).map((row, position) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: rows have no state
        <Row key={position} row={row} texts={texts} />
      ))}
      {rows.length > mostRows && <p className="px-2 py-1 text-muted-foreground">{texts.differences.cut}</p>}
    </div>
  );
}

const rowStyles = {
  same: "",
  removed: "bg-red-100 dark:bg-red-950",
  added: "bg-green-100 dark:bg-green-950",
};
const signs = { same: " ", removed: "−", added: "+" };

function Row({ row, texts }: { row: DifferenceRow; texts: Texts }) {
  if (row.kind === "skipped") {
    return <div className="bg-muted px-2 py-0.5 text-muted-foreground">⋯ {texts.differences.skipped(row.lines)}</div>;
  }
  const line = row.text.replace(/\n$/, "");
  // A changed line can differ only by its CR, which nobody would see.
  const shown = (row.kind === "same" ? line.replace(/\r$/, "") : line.replaceAll("\r", "␍")).slice(0, longestLine);
  return (
    <div className={`flex gap-2 px-2 ${rowStyles[row.kind]}`}>
      <span aria-hidden="true" className="whitespace-pre select-none">
        {signs[row.kind]}
      </span>
      {row.kind !== "same" && <span className="sr-only">{texts.differences[row.kind]}</span>}
      <span dir="auto" className="min-w-0 flex-1 whitespace-pre-wrap break-words">
        {shown}
        {line.length > longestLine && (
          <span className="text-muted-foreground">{texts.differences.longLine(line.length - longestLine)}</span>
        )}
      </span>
    </div>
  );
}

/** Writes line breaks, control and direction signs visibly. Otherwise the name of a property could show a line that is not true. */
export const inOneLine = (text: string) =>
  text.replace(
    /[\p{Cc}\p{Bidi_Control}\u2028\u2029]/gu,
    (sign) => `\\u${sign.charCodeAt(0).toString(16).padStart(4, "0")}`,
  );

/** Everything about a note but its text, one thing in a line. */
function describe(content: NoteContent, texts: Texts): string {
  const lines = [
    ...(content.title ? [`${texts.note.title}: ${content.title}`] : []),
    ...(content.kind ? [`${texts.note.kind}: ${content.kind}`] : []),
    ...content.aliases.map((alias) => `${texts.note.aliases}: ${alias}`),
    `${texts.differences.hidden}: ${content.hidden ? texts.common.yes : texts.common.no}`,
    ...content.properties.map(([name, json]) => `${name}: ${json}`),
  ];
  return lines.map((line) => `${inOneLine(line)}\n`).join("");
}

/** Shows what differs between two versions of a note. */
export function NoteDifferences({
  before,
  after,
  longest,
}: {
  before: NoteContent;
  after: NoteContent;
  longest?: number;
}) {
  const texts = useTexts();
  const details = [describe(before, texts), describe(after, texts)] as const;
  const areDetailsSame = details[0] === details[1];
  return (
    <div className="space-y-2">
      {!areDetailsSame && <TextDifferences before={details[0]} after={details[1]} longest={longest} />}
      {(areDetailsSame || before.body !== after.body) && (
        <TextDifferences before={before.body} after={after.body} longest={longest} />
      )}
    </div>
  );
}

const pauseInTyping = 600;

/** Follows a value that changes with each key, but only once the user pauses. */
export function useSettled<Value>(value: Value, pause = pauseInTyping): Value {
  const [settled, setSettled] = useState(value);
  useEffect(() => {
    const timer = setTimeout(() => setSettled(value), pause);
    return () => clearTimeout(timer);
  }, [value, pause]);

  return settled;
}
