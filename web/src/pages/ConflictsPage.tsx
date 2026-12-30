import { Link, useSearchParams } from "react-router";
import { api } from "../api/client";
import type { OpenConflict } from "../api/documents";
import { Failure, Loading, usePageTitle } from "../components/basics";
import { KindBadge } from "../components/kinds";
import { Name, useShownName } from "../components/Name";
import { HiddenMark } from "../components/NoteRow";
import { Pagination } from "../components/Pagination";
import { useListPage } from "../components/useAnswer";
import { useTexts } from "../preferences";

/** The conflicts of sync that are not settled. The address can name a note, and then only its conflicts are listed. */
export function ConflictsPage() {
  const note = useSearchParams()[0].get("note") ?? undefined;
  return <Conflicts key={note} note={note} />;
}

function Conflicts({ note }: { note: string | undefined }) {
  const texts = useTexts();
  const { answer, error, askAgain, pageSize } = useListPage((offset, limit) => api.conflicts(offset, limit, note));
  const empty = note ? texts.conflicts.emptyOfNote : texts.conflicts.empty;
  usePageTitle(texts.conflicts.title);
  return (
    <>
      <h1 className="mb-3 text-lg font-semibold">{texts.conflicts.title}</h1>
      {error !== null && <Failure error={error} onRetry={askAgain} />}
      {!answer && error === null && <Loading />}
      {answer && (
        <>
          <p className="mb-3 text-sm text-muted-foreground">{answer.total === 0 ? empty : texts.conflicts.help}</p>
          <ul className="space-y-1">
            {answer.data.map((open) => (
              <ConflictRow key={open.conflict.id} open={open} />
            ))}
          </ul>
          <Pagination total={answer.total} pageSize={pageSize} />
          {note && (
            <Link to="/conflicts" className="button button-plain mt-3 inline-block">
              {texts.conflicts.showAll}
            </Link>
          )}
        </>
      )}
    </>
  );
}

function ConflictRow({ open: { conflict, first } }: { open: OpenConflict }) {
  const texts = useTexts();
  const shownName = useShownName();
  return (
    <li className="rounded border px-3 py-2">
      <div className="flex items-center gap-2">
        <Link
          to={`/conflicts/${conflict.id}`}
          title={shownName(conflict.title)}
          className="link min-w-0 truncate text-sm font-medium"
        >
          <Name name={conflict.title} />
        </Link>
        {conflict.hidden && <HiddenMark />}
        <KindBadge kind={conflict.kind} />
      </div>
      {(!first || first.deleted) && (
        <p className="text-xs text-muted-foreground">
          {first ? texts.conflicts.firstInTrash : texts.conflicts.firstPurged}
        </p>
      )}
    </li>
  );
}
