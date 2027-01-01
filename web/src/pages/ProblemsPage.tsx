import { Link } from "react-router";
import { api } from "../api/client";
import { Failure, Loading, Rich, usePageTitle } from "../components/basics";
import { NoteRow } from "../components/NoteRow";
import { Pagination } from "../components/Pagination";
import { ProblemList } from "../components/Problems";
import { useListPage } from "../components/useAnswer";
import { useTexts } from "../preferences";
import { useKnownSchema } from "../schema/useSchema";

// Each note comes with its problems, which can be many.
const pageSize = 25;

/** The notes that do not fit the schema. */
export function ProblemsPage() {
  const texts = useTexts();
  const { answer, error, askAgain } = useListPage(api.misfits, pageSize);
  const schema = useKnownSchema();
  usePageTitle(texts.problems.title);
  return (
    <>
      <div className="mb-3 flex flex-wrap items-center gap-x-3 gap-y-1">
        <h1 className="text-lg font-semibold">{texts.problems.title}</h1>
        <Link to="/schema" className="link text-sm">
          {texts.schema.back}
        </Link>
      </div>
      {error !== null && <Failure error={error} onRetry={askAgain} />}
      {!answer && error === null && <Loading />}
      {answer && (
        <>
          <p className="mb-3 max-w-3xl text-sm text-muted-foreground">
            {answer.total === 0 ? (
              texts.problems.empty
            ) : (
              <>
                {texts.notes(answer.total)}. {texts.problems.help} <Rich text={texts.problems.afterUpdate} />
              </>
            )}
          </p>
          <ul className="space-y-3">
            {answer.data.map((note) => (
              <li key={note.id} className="min-w-0">
                <NoteRow note={note} />
                <div className="px-3 pt-1 text-sm">
                  <ProblemList problems={note.problems} more={note.more_problems} schema={schema} />
                </div>
              </li>
            ))}
          </ul>
          <Pagination total={answer.total} pageSize={pageSize} />
        </>
      )}
    </>
  );
}
