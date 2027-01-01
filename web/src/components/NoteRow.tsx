import { EyeOff } from "lucide-react";
import { useEffect, useRef } from "react";
import { Link, useNavigate } from "react-router";
import type { NoteSummary } from "../api/documents";
import { fullDate, relativeDate } from "../dates";
import { usePreferences, useTexts } from "../preferences";
import { coloursOf, KindBadge } from "./kinds";
import { Marked, Name } from "./Name";

/** The address of a note for someone who uses the keyboard. */
export const toRead = ({ id }: Pick<NoteSummary, "id">) => `/notes/${id}?focus=start`;

export function HiddenMark() {
  return <EyeOff size={14} className="shrink-0 text-muted-foreground" role="img" aria-label={useTexts().list.hidden} />;
}

/** One note in a list. */
export function NoteRow({
  note,
  query = "",
  isChosen = false,
  hasDate = true,
  onOpen,
}: {
  note: NoteSummary & { excerpt?: string };
  query?: string;
  isChosen?: boolean;
  /** The date of the last change says nothing in a list with another order. */
  hasDate?: boolean;
  onOpen?: () => void;
}) {
  const { language } = usePreferences();
  const navigate = useNavigate();
  const { background, text } = coloursOf(note.kind);
  const row = useRef<HTMLAnchorElement>(null);
  useEffect(() => {
    if (isChosen) row.current?.scrollIntoView({ block: "nearest" });
  }, [isChosen]);
  return (
    <Link
      to={`/notes/${note.id}`}
      onClick={(event) => {
        // Enter makes a click without a button of the mouse. The keyboard then goes on in the text.
        if (event.detail === 0 && !event.ctrlKey && !event.metaKey && !event.shiftKey) {
          event.preventDefault();
          navigate(toRead(note));
        }
        onOpen?.();
      }}
      ref={row}
      className={`block min-w-0 rounded px-3 py-2.5 outline-none hover:brightness-97 dark:hover:brightness-125 focus-visible:ring-2 focus-visible:ring-blue-500 ${background} ${isChosen ? "ring-2 ring-blue-500" : ""}`}
    >
      <span className="flex items-center justify-between gap-2">
        <span className={`truncate font-mono text-sm font-semibold ${text}`}>
          <Name name={note.title} query={query} />
        </span>
        <span className="flex shrink-0 items-center gap-2">
          {note.hidden && <HiddenMark />}
          {hasDate && (
            <time
              className="hidden text-xs text-muted-foreground sm:inline"
              dateTime={note.updated}
              title={fullDate(note.updated, language)}
            >
              {relativeDate(note.updated, language)}
            </time>
          )}
          <KindBadge kind={note.kind} />
        </span>
      </span>
      {note.excerpt && (
        <span dir="auto" className="mt-0.5 block truncate text-xs text-muted-foreground">
          <Marked text={note.excerpt} query={query} />
        </span>
      )}
    </Link>
  );
}
