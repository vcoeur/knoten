import { type ReactNode, type RefObject, useEffect, useState } from "react";
import { Link, useNavigate } from "react-router";
import { ApiError, api } from "../api/client";
import type { NoteEditorHandle } from "../editor/NoteEditor";
import { describeFailure, problemsIn } from "../failures";
import type { NoteContent } from "../notes/content";
import { createWithContent } from "../notes/create";
import type { EditingView, NoteEditing } from "../notes/editing";
import { useTexts } from "../preferences";
import { useKnownSchema } from "../schema/useSchema";
import { ConfirmButton, Failure, Rich, useFocusBack } from "./basics";
import { NoteDifferences, useSettled } from "./Differences";
import { Sentence } from "./Name";
import { ProblemList } from "./Problems";
import { Choices, useWaiting } from "./Waiting";

/** Says what keeps a note from being saved, and what the user can do. */
export function SaveNotices({
  editing,
  view,
  editor,
}: {
  editing: NoteEditing;
  view: EditingView;
  editor: RefObject<NoteEditorHandle | null>;
}) {
  const texts = useTexts();
  const { activity, decision, draft } = view;
  const { isWaiting, run } = useWaiting();
  const giveFocusBack = useFocusBack();
  /** The buttons of the question go away with it, so the keyboard goes on in the text. */
  const answer = async (action: () => Promise<unknown>) => {
    await run(action);
    giveFocusBack(editor);
  };
  const kept = view.browserKeepsText ? texts.saving.keptInBrowser : texts.saving.notKeptInBrowser;
  const discard = (
    <ConfirmButton
      label={texts.saving.discard}
      question={texts.saving.discardQuestion}
      onConfirm={() => answer(() => editing.takeTheirs())}
    />
  );
  const retry = decision ? undefined : () => editing.save();
  const putInInbox = async () => {
    editing.edit({ kind: "inbox" });
    await editing.save();
  };
  const failure = activity.step === "failed" && (
    <FailedSave
      error={activity.error}
      kept={kept}
      onRetry={retry}
      onInbox={decision || draft.kind === "inbox" ? undefined : putInInbox}
    />
  );
  switch (decision?.kind) {
    case "conflict":
      return (
        <Notice
          text={
            <>
              <WhoChanged revision={decision.changedBy} /> {texts.saving.nothingLost} {kept}
            </>
          }
        >
          {failure}
          <Choices isWaiting={isWaiting}>
            <button type="button" className="button button-main" onClick={() => answer(() => editing.keepMine())}>
              {texts.saving.keepMine}
            </button>
            <span className="text-sm">{texts.saving.keepMineHelp}</span>
            <button type="button" className="button button-plain" onClick={() => answer(() => editing.editByHand())}>
              {texts.saving.byHand}
            </button>
            <ConfirmButton
              label={texts.saving.takeTheirs}
              question={texts.saving.takeTheirsQuestion}
              onConfirm={() => answer(() => editing.takeTheirs())}
            />
          </Choices>
          <p>{texts.saving.conflictHelp}</p>
          <LiveDifferences before={decision.theirs.content} draft={draft} />
        </Notice>
      );
    case "in trash":
      return (
        <>
          {failure}
          <Notice text={`${texts.saving.trashed} ${kept}`}>
            <Choices isWaiting={isWaiting}>
              <button
                type="button"
                className="button button-main"
                onClick={() => answer(() => editing.restoreAndSave())}
              >
                {texts.saving.restoreAndSave}
              </button>
              {discard}
            </Choices>
          </Notice>
        </>
      );
    case "gone":
      return (
        <Notice text={`${texts.saving.gone} ${kept}`}>
          <SaveAsNew editing={editing} />
        </Notice>
      );
    case "unfinished":
      return (
        <p role="alert" className="notice-bad break-words">
          {texts.saving.failed} {texts.saving.unfinishedProperty(decision.property)} {kept}
        </p>
      );
    default:
      return (
        <>
          {failure}
          {!failure && !view.browserKeepsText && view.isDirty && <Notice text={texts.saving.notKeptInBrowser} />}
          {view.comparedWith && (
            <Notice text={texts.saving.comparing}>
              <LiveDifferences before={view.comparedWith.content} draft={draft} />
              <button type="button" className="button button-plain" onClick={() => editing.stopComparing()}>
                {texts.saving.stopComparing}
              </button>
            </Notice>
          )}
        </>
      );
  }
}

const agentPrefix = "agent:";

/** Names who made a revision, as far as the server knows. */
function WhoChanged({ revision }: { revision: string }) {
  const texts = useTexts();
  const [author, setAuthor] = useState<string | null>(null);
  useEffect(() => {
    let isCurrent = true;
    setAuthor(null);
    api.revision(revision).then(
      ({ summary }) => isCurrent && setAuthor(summary.author),
      () => {}, // The general sentence is enough.
    );
    return () => {
      isCurrent = false;
    };
  }, [revision]);
  if (author?.startsWith(agentPrefix))
    return <Sentence text={texts.saving.conflict.agent} name={author.slice(agentPrefix.length)} />;
  if (author === "sync") return texts.saving.conflict.sync;
  return author === "owner" ? texts.saving.conflict.owner : texts.saving.conflict.unknown;
}

function Notice({ text, children }: { text: ReactNode; children?: ReactNode }) {
  return (
    <section className="notice space-y-2">
      <p role="alert">{text}</p>
      {children}
    </section>
  );
}

const longestWhileTyping = 200;

/** The user can go on typing while both texts are compared. */
function LiveDifferences({ before, draft }: { before: NoteContent; draft: NoteContent }) {
  return <NoteDifferences before={before} after={useSettled(draft)} longest={longestWhileTyping} />;
}

function FailedSave({
  error,
  kept,
  onRetry,
  onInbox,
}: {
  error: unknown;
  kept: string;
  onRetry: (() => void) | undefined;
  /** For a note that the schema does not allow: no rule holds in the inbox. */
  onInbox: (() => void) | undefined;
}) {
  const texts = useTexts();
  const schema = useKnownSchema();
  const problems = problemsIn(error);
  const holder = error instanceof ApiError ? error.document.taken_by : undefined;
  return (
    <div role="alert" className="notice-bad flex flex-wrap items-center gap-2">
      <span className="min-w-0 break-words">
        {texts.saving.failed} <Rich text={describeFailure(texts, error)} /> {problems.length === 0 && kept}
      </span>
      {problems.length > 0 && (
        <div className="basis-full space-y-1">
          <ProblemList problems={problems} schema={schema} />
          <p>{kept}</p>
        </div>
      )}
      {onRetry && (
        <button type="button" onClick={onRetry} className="button button-plain">
          {texts.common.tryAgain}
        </button>
      )}
      {holder && (
        <Link to={`/notes/${holder}`} className="link">
          {texts.saving.holder}
        </Link>
      )}
      {problems.length > 0 && onInbox && (
        <>
          <button type="button" onClick={onInbox} className="button button-plain">
            {texts.note.toInbox}
          </button>
          <span className="text-sm">{texts.note.toInboxHelp}</span>
        </>
      )}
    </div>
  );
}

function SaveAsNew({ editing }: { editing: NoteEditing }) {
  const texts = useTexts();
  const navigate = useNavigate();
  const [isBusy, setIsBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const save = async () => {
    setIsBusy(true);
    setError(null);
    try {
      const { draft } = editing.view;
      const id = await createWithContent(draft);
      // What was typed in the meantime is not in the new note: the text then stays, and can be saved again.
      if (editing.view.draft !== draft) return;
      await editing.takeTheirs();
      navigate(`/notes/${id}`);
    } catch (failure) {
      setError(failure);
    } finally {
      setIsBusy(false);
    }
  };
  return (
    <>
      <button type="button" className="button button-main" disabled={isBusy} onClick={save}>
        {texts.saving.saveAsNew}
      </button>
      {error !== null && <Failure error={error} />}
      {problemsIn(error).length > 0 && (
        <button type="button" className="button button-plain" onClick={() => editing.edit({ kind: "inbox" })}>
          {texts.note.toInbox}
        </button>
      )}
    </>
  );
}
