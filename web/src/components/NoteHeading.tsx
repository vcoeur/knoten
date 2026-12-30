import { Link } from "react-router";
import type { NoteSummary } from "../api/documents";
import { KindBadge } from "./kinds";
import { Name } from "./Name";

/** The heading of a page about a note, with the way back to it. */
export function NoteHeading({ heading, note }: { heading: string; note: NoteSummary | undefined }) {
  return (
    <div className="mb-3 flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
      <h1 className="text-lg font-semibold">{heading}</h1>
      {note && (
        <Link to={`/notes/${note.id}`} className="link inline-flex min-w-0 max-w-full items-center gap-2">
          <Name name={note.title} className="truncate" />
          <KindBadge kind={note.kind} />
        </Link>
      )}
    </div>
  );
}
