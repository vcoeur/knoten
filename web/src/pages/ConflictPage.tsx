import { type FormEvent, type ReactNode, useRef, useState } from "react";
import { Link, useParams } from "react-router";
import { ApiError, type LoadedNote } from "../api/client";
import { Failure, Loading, useFocusAfterAnswer, usePageTitle } from "../components/basics";
import { NoteDifferences } from "../components/Differences";
import { Name, Sentence, useShownName } from "../components/Name";
import { HiddenMark } from "../components/NoteRow";
import { ReadOnlyText } from "../components/ReadOnlyText";
import { SchemaConflict } from "../components/SchemaConflict";
import { useAnswer } from "../components/useAnswer";
import { Choices, useWaiting } from "../components/Waiting";
import { fullDate } from "../dates";
import {
  isOfSchema,
  type ShownConflict,
  titleBeforeConflict,
  titleToAdd,
  UnsavedText,
  withOtherVersion,
} from "../notes/conflicts";

import { changesBetween, isUnchanged } from "../notes/content";
import { isUncertain } from "../notes/editing";
import { usePreferences, useTexts } from "../preferences";
import { forgetRecent } from "../recentNotes";
import { conflicts } from "../session";

/** Compares the two versions of a conflict, and settles it. The address has the id of the conflict note. */
export function ConflictPage() {
  const { id = "" } = useParams();
  return <Conflict key={id} id={id} />;
}

/** What the user has done, and the note to go on with. */
interface Settled {
  text: ReactNode;
  noteId: string | undefined;
  isOfSchema?: boolean;
}

function Conflict({ id }: { id: string }) {
  const texts = useTexts();
  const heading = useRef<HTMLHeadingElement>(null);
  const [settled, setSettled] = useState<Settled | null>(null);
  const [failed, setFailed] = useState<{ failure: unknown; before: unknown } | null>(null);
  const { answer, error, askAgain } = useAnswer(id, async () => ({ shown: await conflicts.read(id) }));
  const shown = answer?.shown;
  const shownName = useShownName();
  usePageTitle(shown ? `${texts.conflicts.heading}: ${shownName(shown.other.summary.title)}` : texts.conflicts.heading);
  const keepFocus = useFocusAfterAnswer(heading, settled ?? answer);

  /** After a failure the page reads both again: they can have changed, or only the answer was lost. */
  const attempt = async (action: () => Promise<Settled | null>) => {
    setFailed(null);
    keepFocus();
    try {
      const done = await action();
      if (done) setSettled(done);
      else askAgain();
    } catch (failure) {
      setFailed({ failure, before: answer });
      askAgain();
    }
  };

  return (
    <>
      <h1 ref={heading} tabIndex={-1} className="mb-3 text-lg font-semibold outline-none">
        {texts.conflicts.heading}
      </h1>
      {settled ? (
        <Outcome noteId={settled.noteId} isOfSchema={settled.isOfSchema}>
          {settled.text}
        </Outcome>
      ) : (
        <>
          {error !== null && <Failure error={error} onRetry={askAgain} />}
          {!answer && error === null && <Loading />}
          {answer && !shown && <Outcome noteId={undefined}>{texts.conflicts.settled}</Outcome>}
          {shown && failed && (
            // Without an answer, only what the page reads after it tells what the server has done.
            <FailedChoice failure={failed.failure} isKnown={!isUncertain(failed.failure) || answer !== failed.before} />
          )}
          {shown &&
            (isOfSchema(shown.other.summary) ? (
              <SchemaConflict
                shown={shown}
                onSettled={() => {
                  keepFocus();
                  setSettled({ text: texts.schemaConflict.done, noteId: undefined, isOfSchema: true });
                }}
                onFailure={askAgain}
              />
            ) : (
              <Versions shown={shown} attempt={attempt} />
            ))}
        </>
      )}
    </>
  );
}

function Outcome({
  noteId,
  isOfSchema = false,
  children,
}: {
  noteId: string | undefined;
  isOfSchema?: boolean | undefined;
  children: ReactNode;
}) {
  const texts = useTexts();
  return (
    <>
      <p role="status" className="mb-3 text-sm break-words">
        {children}
      </p>
      <p className="flex flex-wrap gap-2">
        {noteId && (
          <Link to={`/notes/${noteId}`} className="button button-plain">
            {texts.conflicts.showNote}
          </Link>
        )}
        {isOfSchema && (
          <Link to="/schema" className="button button-plain">
            {texts.schemaConflict.open}
          </Link>
        )}
        <Link to="/conflicts" className="button button-plain">
          {texts.conflicts.showAll}
        </Link>
      </p>
    </>
  );
}

function FailedChoice({ failure, isKnown }: { failure: unknown; isKnown: boolean }) {
  const texts = useTexts();
  const holder = failure instanceof ApiError ? failure.document.taken_by : undefined;
  return (
    <>
      <p className="mb-1 text-sm">{isKnown ? texts.conflicts.failed : texts.conflicts.unknown}</p>
      {failure instanceof UnsavedText ? (
        <p role="alert" className="notice-bad">
          {texts.conflicts.unsaved}
        </p>
      ) : (
        <Failure error={failure} />
      )}
      {holder && (
        <Link to={`/notes/${holder}`} className="link mb-2 inline-block text-sm">
          {texts.saving.holder}
        </Link>
      )}
    </>
  );
}

function Versions({
  shown,
  attempt,
}: {
  shown: ShownConflict;
  attempt: (action: () => Promise<Settled | null>) => Promise<void>;
}) {
  const texts = useTexts();
  const { first, other } = shown;
  const { isWaiting, run } = useWaiting();
  const result = first && withOtherVersion(first.content, other.content);
  const addedTitle = first && titleToAdd(first.content, other.content);
  const isSame = first !== null && result !== null && isUnchanged(changesBetween(first.content, result));
  const isInTrash = first !== null && first.summary.deleted !== null;
  const canChoose = first !== null && !isInTrash;
  const choose = (action: () => Promise<Settled | null>) => run(() => attempt(action));

  const removeOther = (text: string) =>
    choose(async () => {
      await conflicts.keepCurrent(shown);
      forgetRecent(other.summary.id);
      return { text, noteId: canChoose ? first.summary.id : undefined };
    });
  const takeOther = () =>
    choose(async () => {
      await conflicts.takeOther(shown);
      forgetRecent(other.summary.id);
      return { text: texts.conflicts.otherUsed, noteId: first?.summary.id };
    });
  const keepBoth = (title: string) =>
    choose(async () => {
      await conflicts.keepBoth(shown, title);
      return { text: <Sentence text={texts.conflicts.bothKept} name={title} />, noteId: other.summary.id };
    });
  const restoreFirst = () =>
    choose(async () => {
      await conflicts.restoreFirst(shown);
      return null;
    });

  return (
    <>
      <dl className="mb-3 grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-sm">
        {first && <VersionName label={texts.conflicts.current} note={first} />}
        <VersionName label={texts.conflicts.other} note={other} />
      </dl>
      {!canChoose && <p className="notice">{first ? texts.conflicts.firstInTrash : texts.conflicts.firstPurged}</p>}
      <div className="mb-4 space-y-2">
        <Choices isWaiting={isWaiting}>
          {canChoose && (
            <>
              <Choice label={texts.conflicts.keepCurrent} onChoose={() => removeOther(texts.conflicts.currentKept)}>
                {texts.conflicts.keepCurrentHelp}
              </Choice>
              {!isSame && (
                <Choice label={texts.conflicts.useOther} onChoose={takeOther}>
                  {texts.conflicts.useOtherHelp}
                  {addedTitle && (
                    <>
                      {" "}
                      <Sentence text={texts.conflicts.titleAdded} name={addedTitle} />
                    </>
                  )}
                </Choice>
              )}
            </>
          )}
          {isInTrash && (
            <Choice label={texts.conflicts.restoreFirst} onChoose={restoreFirst}>
              {texts.conflicts.restoreFirstHelp}
            </Choice>
          )}
          {!canChoose && (
            <Choice label={texts.conflicts.trashOther} onChoose={() => removeOther(texts.conflicts.otherTrashed)} />
          )}
          <OwnTitle
            label={canChoose ? texts.conflicts.keepBoth : texts.conflicts.keepOther}
            before={other.summary.title}
            suggested={first ? other.summary.title : titleBeforeConflict(other.summary.title)}
            onChoose={keepBoth}
          />
        </Choices>
      </div>
      {result === null && <ReadOnlyText text={other.content.body} textKey={other.revision} />}
      {first && result && (
        <>
          <p className="mb-2 text-sm text-muted-foreground">
            {isSame ? texts.conflicts.same : texts.conflicts.colours}
          </p>
          {!isSame && <NoteDifferences before={result} after={first.content} />}
        </>
      )}
    </>
  );
}

function VersionName({ label, note: { summary } }: { label: string; note: LoadedNote }) {
  const { language } = usePreferences();
  const shownName = useShownName();
  return (
    <>
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="flex min-w-0 flex-wrap items-center gap-x-2">
        <Link to={`/notes/${summary.id}`} title={shownName(summary.title)} className="link min-w-0 truncate">
          <Name name={summary.title} />
        </Link>
        {summary.hidden && <HiddenMark />}
        <span className="text-xs text-muted-foreground">{fullDate(summary.updated, language)}</span>
      </dd>
    </>
  );
}

function Choice({ label, onChoose, children }: { label: string; onChoose: () => void; children?: ReactNode }) {
  return (
    <div className="flex basis-full flex-wrap items-center gap-x-3 gap-y-1">
      <button type="button" className="button button-plain" onClick={onChoose}>
        {label}
      </button>
      {children && <span className="text-sm text-muted-foreground">{children}</span>}
    </div>
  );
}

/** Another title is what makes the other version a note of its own. */
function OwnTitle({
  label,
  before,
  suggested,
  onChoose,
}: {
  label: string;
  before: string;
  suggested: string;
  onChoose: (title: string) => void;
}) {
  const texts = useTexts();
  const [title, setTitle] = useState(suggested);
  const wanted = title.trim();
  const choose = (event: FormEvent) => {
    event.preventDefault();
    onChoose(wanted);
  };
  return (
    <form onSubmit={choose} className="flex basis-full flex-wrap items-end gap-x-3 gap-y-1">
      <button type="submit" className="button button-plain" disabled={wanted === "" || wanted === before}>
        {label}
      </button>
      <label className="min-w-0 flex-1 basis-60 text-sm text-muted-foreground">
        {texts.conflicts.ownTitle}
        <input
          value={title}
          dir="auto"
          spellCheck={false}
          onChange={(event) => setTitle(event.target.value)}
          className="field mt-1 block w-full max-w-xl text-foreground"
        />
      </label>
    </form>
  );
}
