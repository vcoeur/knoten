import { type FormEvent, useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { ApiError, api, type LoadedNote } from "../api/client";
import type { NoteSummary } from "../api/documents";
import {
  ConfirmButton,
  Failure,
  focusIfLost,
  Loading,
  useFocusAfterAnswer,
  useFocusBack,
  usePageTitle,
} from "../components/basics";
import { KindBadge } from "../components/kinds";
import { Name, Sentence, useShownName } from "../components/Name";
import { Pagination } from "../components/Pagination";
import { useListPage } from "../components/useAnswer";
import { fullDate } from "../dates";
import { usePreferences, useTexts } from "../preferences";
import { forgetRecent } from "../recentNotes";

/** The note in the trash is not the one that the list showed: someone has restored it, and deleted it again. */
class ChangedSinceShown extends Error {
  constructor(
    readonly shown: NoteSummary,
    readonly now: NoteSummary,
  ) {
    super();
  }
}

export function TrashPage() {
  const texts = useTexts();
  const heading = useRef<HTMLHeadingElement>(null);
  const [done, setDone] = useState<{ what: "restored" | "purged"; note: NoteSummary } | null>(null);
  const [failure, setFailure] = useState<unknown>(null);
  const { answer, error, askAgain, pageSize } = useListPage(api.trash);
  usePageTitle(texts.trash.title);
  const keepFocus = useFocusAfterAnswer(heading, answer);

  const finish = (what: "restored" | "purged", note: NoteSummary) => {
    setFailure(null);
    setDone({ what, note });
    if (what === "purged") forgetRecent(note.id);
    keepFocus();
    askAgain();
  };
  const fail = (failure: unknown) => {
    setDone(null);
    setFailure(failure);
    keepFocus();
    askAgain(); // Someone else may have been here.
  };

  return (
    <>
      <h1 ref={heading} tabIndex={-1} className="mb-3 text-lg font-semibold outline-none">
        {texts.trash.title}
      </h1>
      <p role="status" className="text-sm break-words">
        {done && (
          <span className="mb-3 block">
            <Sentence text={texts.trash[done.what]} name={done.note.title} />{" "}
            {done.what === "restored" && (
              <Link to={`/notes/${done.note.id}`} className="link">
                {texts.common.open}
              </Link>
            )}
          </span>
        )}
      </p>
      {failure instanceof ChangedSinceShown ? (
        <WhatHasChanged change={failure} />
      ) : (
        failure !== null && <Failure error={failure} />
      )}
      {error !== null && <Failure error={error} onRetry={askAgain} />}
      {!answer && error === null && <Loading />}
      {answer?.total === 0 && <p className="text-sm text-muted-foreground">{texts.trash.empty}</p>}
      {answer && (
        <>
          <ul className="space-y-1">
            {answer.data.map((note) => (
              <TrashedNote key={`${note.id} ${note.deleted}`} note={note} onDone={finish} onFailure={fail} />
            ))}
          </ul>
          <Pagination total={answer.total} pageSize={pageSize} />
        </>
      )}
    </>
  );
}

function WhatHasChanged({ change: { shown, now } }: { change: ChangedSinceShown }) {
  const texts = useTexts();
  const { language } = usePreferences();
  return (
    <div role="alert" className="notice-bad">
      <p>{texts.trash.changed}</p>
      {now.title !== shown.title && (
        <p>
          <Sentence text={texts.trash.titleNow} name={now.title} />
        </p>
      )}
      {now.deleted !== null && now.deleted !== shown.deleted && (
        <p>{texts.trash.deletedNow(fullDate(now.deleted, language))}</p>
      )}
    </div>
  );
}

function TrashedNote({
  note,
  onDone,
  onFailure,
}: {
  note: NoteSummary;
  onDone: (what: "restored" | "purged", note: NoteSummary) => void;
  onFailure: (failure: unknown) => void;
}) {
  const texts = useTexts();
  const { language } = usePreferences();
  const [isBusy, setIsBusy] = useState(false);
  const [isTitleTaken, setIsTitleTaken] = useState(false);
  const [title, setTitle] = useState(note.title);
  const titleField = useRef<HTMLInputElement>(null);
  const restoreButton = useRef<HTMLButtonElement>(null);
  const giveFocusBack = useFocusBack();
  const shownName = useShownName();
  const asked = useRef<Promise<LoadedNote>>(null);
  useEffect(() => {
    if (isTitleTaken && focusIfLost(titleField.current)) titleField.current?.select();
  }, [isTitleTaken]);

  const restore = async (options: { title?: string } = {}) => {
    setIsBusy(true);
    try {
      onDone("restored", await api.restore(note.id, options));
    } catch (failure) {
      if (failure instanceof ApiError && failure.kind === "title_taken") setIsTitleTaken(true);
      else onFailure(failure);
    }
    setIsBusy(false);
    giveFocusBack(isTitleTaken ? titleField : restoreButton);
  };
  /** The user decides about the note as it is when the question is asked, not about a later one. */
  const ask = () => {
    asked.current = api.read(note.id);
    asked.current.catch(() => {}); // The confirmation tells it.
  };
  const purge = async () => {
    try {
      const { summary, revision } = await (asked.current ?? api.read(note.id));
      // Nor about another text than the one that the list has shown.
      if (summary.deleted !== note.deleted || summary.title !== note.title) throw new ChangedSinceShown(note, summary);
      await api.purge(note.id, revision);
      onDone("purged", note);
    } catch (failure) {
      onFailure(failure);
    }
  };
  const restoreWithTitle = (event: FormEvent) => {
    event.preventDefault();
    void restore({ title });
  };

  return (
    <li className="rounded border px-3 py-2">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <div className="min-w-0 flex-1 basis-60">
          <div className="flex items-center gap-2">
            <Link
              to={`/notes/${note.id}`}
              title={shownName(note.title)}
              className="link min-w-0 truncate text-sm font-medium"
            >
              <Name name={note.title} />
            </Link>
            <KindBadge kind={note.kind} />
          </div>
          {note.deleted && (
            <p className="text-xs text-muted-foreground">{texts.trash.deleted(fullDate(note.deleted, language))}</p>
          )}
        </div>
        {!isTitleTaken && (
          <button
            ref={restoreButton}
            type="button"
            className="button button-plain"
            disabled={isBusy}
            onClick={() => restore()}
          >
            {texts.trash.restore}
          </button>
        )}
        <ConfirmButton
          label={texts.trash.purge}
          question={
            <>
              <Sentence text={texts.trash.purgeQuestion} name={note.title} />
              {note.hidden && ` ${texts.trash.purgeHidden}`}
            </>
          }
          isForGood
          onAsk={ask}
          onConfirm={purge}
        />
      </div>
      {isTitleTaken && (
        <form onSubmit={restoreWithTitle} className="mt-2 flex flex-wrap items-end gap-2">
          <label className="min-w-0 flex-1 basis-60 text-sm">
            {texts.trash.newTitle}
            <input
              ref={titleField}
              required
              value={title}
              onChange={(event) => setTitle(event.target.value)}
              className="field mt-1 block w-full"
            />
          </label>
          <button type="submit" className="button button-main" disabled={isBusy}>
            {texts.trash.restore}
          </button>
        </form>
      )}
    </li>
  );
}
