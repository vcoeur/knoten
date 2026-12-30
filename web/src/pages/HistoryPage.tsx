import { useState } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";
import { ApiError, api, type LoadedNote } from "../api/client";
import type { Page, RevisionSummary } from "../api/documents";
import { ConfirmButton, Failure, Loading, useIsShown, usePageTitle } from "../components/basics";
import { NoteDifferences } from "../components/Differences";
import { Name, useShownName } from "../components/Name";
import { NoteHeading } from "../components/NoteHeading";
import { ReadOnlyText } from "../components/ReadOnlyText";
import { useAnswer } from "../components/useAnswer";
import { fullDate } from "../dates";
import type { NoteContent } from "../notes/content";
import { usePreferences, useTexts } from "../preferences";
import { openNotes } from "../session";
import type { Texts } from "../texts/en";

const views = ["changes", "toNow", "text"] as const;
type View = (typeof views)[number];

const agentPrefix = "agent:";

export function describeAuthor(author: string | null, texts: Texts, shownName: (name: string) => string): string {
  if (author === "owner") return texts.history.owner;
  if (author === "import") return texts.history.import;
  if (author === "sync") return texts.history.sync;
  if (author?.startsWith("conflict:")) return texts.history.conflict;
  if (author?.startsWith(agentPrefix)) return texts.history.agent(shownName(author.slice(agentPrefix.length)));
  return texts.history.unknownAuthor;
}

/** The versions of a note. The chosen one is in the address. */
export function HistoryPage() {
  const texts = useTexts();
  const { id = "" } = useParams();
  const [parameters] = useSearchParams();
  const chosen = parameters.get("revision");
  const view = views.find((name) => name === parameters.get("view")) ?? "changes";
  const shownName = useShownName();
  const { language } = usePreferences();
  const [failed, setFailed] = useState<{ created: string; failure: unknown } | null>(null);
  const { answer, error, askAgain } = useAnswer(id, async (signal) => {
    await openNotes.settle(id);
    const [note, revisions] = await Promise.all([api.read(id, signal), api.revisions(id, 0)]);
    return { note, revisions };
  });
  const summary = answer?.note.summary;
  usePageTitle(summary ? `${texts.history.title}: ${shownName(summary.title)}` : texts.history.title);

  return (
    <>
      <NoteHeading heading={texts.history.title} note={summary} />
      {error !== null && <Failure error={error} onRetry={askAgain} />}
      {failed && (
        <>
          <p className="mb-1 text-sm">{texts.history.takeBackFailed(fullDate(failed.created, language))}</p>
          <FailedTakingBack failure={failed.failure} />
        </>
      )}
      {!answer && error === null && <Loading />}
      {answer && (
        <div className="flex flex-col gap-4 md:flex-row md:gap-6">
          <Revisions
            key={answer.note.revision}
            id={id}
            first={answer.revisions}
            current={answer.note.revision}
            chosen={chosen}
            view={view}
          />
          <div className="min-w-0 flex-1">
            {chosen ? (
              <Version
                key={chosen}
                note={answer.note}
                revision={chosen}
                view={view}
                onTakingBack={() => setFailed(null)}
                onTakenBackLate={askAgain}
                onFailure={(created, failure) => {
                  setFailed({ created, failure });
                  askAgain(); // The note may have changed since this page was opened.
                }}
              />
            ) : (
              <p className="text-sm text-muted-foreground">{texts.history.choose}</p>
            )}
          </div>
        </div>
      )}
    </>
  );
}

const addressOf = (revision: string, view: View) => `?${new URLSearchParams({ revision, view })}`;

function Revisions({
  id,
  first,
  current,
  chosen,
  view,
}: {
  id: string;
  first: Page<RevisionSummary>;
  current: string;
  chosen: string | null;
  view: View;
}) {
  const texts = useTexts();
  const { language } = usePreferences();
  const shownName = useShownName();
  const [revisions, setRevisions] = useState(first.data);
  const [total, setTotal] = useState(first.total);
  const [error, setError] = useState<unknown>(null);
  const [isAsking, setIsAsking] = useState(false);
  const showMore = async () => {
    setIsAsking(true);
    setError(null);
    try {
      const more = await api.revisions(id, revisions.length);
      // A new version moves the others back, so some can come twice.
      const known = new Set(revisions.map(({ revision }) => revision));
      setRevisions([...revisions, ...more.data.filter(({ revision }) => !known.has(revision))]);
      setTotal(more.total);
    } catch (failure) {
      setError(failure);
    }
    setIsAsking(false);
  };

  return (
    <nav
      aria-label={texts.history.title}
      className="max-h-56 overflow-y-auto rounded border p-1 md:max-h-[calc(100dvh-10rem)] md:w-72 md:shrink-0"
    >
      <ol>
        {revisions.map(({ revision, parent, created, author, title, deleted }) => {
          const marks = [
            revision === current && texts.history.current,
            parent === null && texts.history.first,
            deleted && texts.history.deleted,
          ].filter((mark) => mark !== false);
          return (
            <li key={revision}>
              <Link
                to={addressOf(revision, view)}
                aria-current={revision === chosen ? "true" : undefined}
                className="block rounded px-2 py-1.5 text-sm outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-blue-500 aria-[current]:bg-blue-50 dark:aria-[current]:bg-blue-950"
              >
                <time dateTime={created} className="block font-medium">
                  {fullDate(created, language)}
                </time>
                <span className="block truncate text-xs text-muted-foreground">
                  {describeAuthor(author, texts, shownName)}
                  {marks.map((mark) => (
                    // Not in the style of the name, because an agent could be named like a mark.
                    <span key={mark} className="font-medium text-foreground">
                      {` · ${mark}`}
                    </span>
                  ))}
                </span>
                <Name name={title} className="block truncate text-xs text-muted-foreground" />
              </Link>
            </li>
          );
        })}
      </ol>
      {error !== null && <Failure error={error} />}
      {revisions.length < total && (
        <button type="button" className="button button-plain m-1" disabled={isAsking} onClick={showMore}>
          {texts.common.more}
        </button>
      )}
    </nav>
  );
}

const emptyNote: NoteContent = { title: "", kind: "", body: "", aliases: [], hidden: false, properties: [] };

/** Reads a version of this note, and the one before it. */
async function readVersion(noteId: string, revision: string) {
  const version = await api.revision(revision);
  // The address can name a version of another note.
  if (version.summary.id !== noteId) throw new ApiError(404, { error: "not_found", message: "" }, 0);
  const { parent } = version.summary;
  const before = parent ? (await api.revision(parent)).content : emptyNote;
  return { ...version, before };
}

function Version({
  note,
  revision,
  view,
  onTakingBack,
  onTakenBackLate,
  onFailure,
}: {
  note: LoadedNote;
  revision: string;
  view: View;
  onTakingBack: () => void;
  /** The version was taken back, but the user has gone on by then. */
  onTakenBackLate: () => void;
  /** The server refused. The user may look at another version by then, so it says which one this was about. */
  onFailure: (created: string, failure: unknown) => void;
}) {
  const texts = useTexts();
  const { language } = usePreferences();
  const shownName = useShownName();
  const navigate = useNavigate();
  const isShown = useIsShown();
  const { id, deleted } = note.summary;
  const { answer, error, askAgain } = useAnswer(revision, () => readVersion(id, revision));
  if (error !== null) return <Failure error={error} onRetry={askAgain} />;
  if (!answer) return <Loading />;
  const { summary, content, before } = answer;
  const canTakeBack = deleted === null && revision !== note.revision;

  const takeBack = async () => {
    onTakingBack();
    try {
      if (!(await openNotes.settle(id))) throw new UnsavedText();
      await api.revert(id, revision, note.revision);
      if (isShown.current) navigate(`/notes/${id}`);
      else onTakenBackLate();
    } catch (failure) {
      onFailure(summary.created, failure);
    }
  };

  return (
    <>
      <h2 className="mb-2 overflow-hidden text-sm break-words">
        {fullDate(summary.created, language)} · {describeAuthor(summary.author, texts, shownName)}
      </h2>
      <div className="mb-3 flex flex-wrap items-center gap-2">
        {views.map((name) => (
          <Link
            key={name}
            to={addressOf(revision, name)}
            replace
            aria-current={name === view ? "true" : undefined}
            className="button button-plain aria-[current]:border-blue-500 aria-[current]:text-blue-700 dark:aria-[current]:text-blue-300"
          >
            {texts.history[name]}
          </Link>
        ))}
        {canTakeBack && (
          <ConfirmButton
            label={texts.history.takeBack}
            question={texts.history.takeBackQuestion}
            onConfirm={takeBack}
            className="button button-main"
          />
        )}
      </div>
      {view === "changes" && <NoteDifferences before={before} after={content} />}
      {view === "toNow" && <NoteDifferences before={content} after={note.content} />}
      {view === "text" && <ReadOnlyText text={content.body} textKey={revision} />}
    </>
  );
}

/** The text in the editor is newer than what the server has. */
class UnsavedText extends Error {}

function FailedTakingBack({ failure }: { failure: unknown }) {
  const texts = useTexts();
  if (failure instanceof UnsavedText) {
    return (
      <p role="alert" className="notice-bad">
        {texts.history.takeBackBlocked}
      </p>
    );
  }
  const holder = failure instanceof ApiError ? failure.document.taken_by : undefined;
  return (
    <>
      <Failure error={failure} />
      {holder && (
        <Link to={`/notes/${holder}`} className="link mb-2 inline-block text-sm">
          {texts.saving.holder}
        </Link>
      )}
    </>
  );
}
