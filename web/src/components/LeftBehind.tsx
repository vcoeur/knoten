import { type ReactNode, useCallback, useEffect, useState } from "react";
import { Link, useNavigate } from "react-router";
import { fullDate } from "../dates";
import { applyChanges, type NoteContent } from "../notes/content";
import { createWithContent } from "../notes/create";
import type { NoteEditing } from "../notes/editing";
import { type UnsavedText, withLeftText } from "../notes/unsaved";
import { usePreferences, useTexts } from "../preferences";
import { openNotes } from "../session";
import { ConfirmButton, Failure } from "./basics";
import { NoteDifferences } from "./Differences";
import { Choices, useWaiting } from "./Waiting";

const never = async () => false;
const inbox = "inbox";

/**
 * The texts that closed tabs left behind in this browser.
 *
 * @param settle removes a text that nobody needs any more, and tells whether it did.
 */
function useLeftBehind(settle: (text: UnsavedText) => Promise<boolean> = never) {
  const [left, setLeft] = useState<UnsavedText[]>([]);
  const [error, setError] = useState<unknown>(null);
  const look = useCallback(async () => {
    try {
      const open: UnsavedText[] = [];
      for (const text of await openNotes.leftBehind()) {
        if (!(await settle(text).catch(() => false))) open.push(text);
      }
      setLeft(open);
    } catch (failure) {
      setError(failure);
    }
  }, [settle]);
  useEffect(() => {
    void look();
  }, [look]);
  const run = async (work: () => Promise<unknown>) => {
    setError(null);
    try {
      await work();
    } catch (failure) {
      setError(failure);
    }
    await look();
  };
  return { left, error, run };
}

/** On the page of a note: offers the texts for this note. */
export function TextsLeftForNote({ editing }: { editing: NoteEditing }) {
  const { saving } = useTexts();
  const [timesBlocked, setTimesBlocked] = useState(0);
  // The answer to the last save of a closed tab was lost, but it has worked.
  // biome-ignore lint/correctness/useExhaustiveDependencies: timesBlocked looks at the texts again
  const settle = useCallback(
    async (text: UnsavedText) => {
      if (text.noteId !== editing.id) return false;
      let isSaved = await editing.hasSaved(text);
      // A request that arrives only now can have undone the last wish of the closed tab.
      if (isSaved && (await editing.block(text))) isSaved = await editing.hasSaved(text);
      if (isSaved) await editing.dismiss(text);
      else {
        // This can take long, so the text is offered at once. After that, the server can have the text. A failure keeps the warning.
        const look = (isNewer: boolean) => isNewer && setTimesBlocked((times) => times + 1);
        void editing.block(text).then(look, () => {});
      }
      return isSaved;
    },
    [editing, timesBlocked],
  );
  const { left, error, run } = useLeftBehind(settle);
  return (
    <>
      {error !== null && <Failure error={error} />}
      {left
        .filter((text) => text.noteId === editing.id)
        .map((text) => (
          <LeftText
            key={text.key}
            text={text}
            labels={{ show: saving.show, hide: saving.stopComparing, action: saving.bringBack }}
            content={() => {
              const { content } = editing.view.base;
              return <NoteDifferences before={content} after={withLeftText(content, text)} />;
            }}
            onThrowAway={() => run(() => editing.dismiss(text))}
            onAction={() => run(() => editing.takeUp(text))}
          />
        ))}
    </>
  );
}

/** On the page of a note that is gone: its texts can only become a new note. */
export function TextsLeftForLostNote({ id }: { id: string }) {
  const { saving } = useTexts();
  const navigate = useNavigate();
  const { left, error, run } = useLeftBehind();
  const saveAsNew = async (text: UnsavedText) => {
    const newId = await createWithContent(asNewNote(text));
    await openNotes.store.remove(text.key);
    navigate(`/notes/${newId}`);
  };
  return (
    <>
      {error !== null && <Failure error={error} />}
      {left
        .filter((text) => text.noteId === id)
        .map((text) => (
          <LeftText
            key={text.key}
            text={text}
            labels={{ show: saving.show, hide: saving.stopComparing, action: saving.saveAsNewHidden }}
            content={() => <NoteDifferences before={emptyNote(text.title)} after={asNewNote(text)} />}
            onThrowAway={() => run(() => openNotes.store.remove(text.key))}
            onAction={() => run(() => saveAsNew(text))}
          />
        ))}
    </>
  );
}

/**
 * Hidden, because nobody knows any more whether agents could see the lost note. In the inbox, because nobody can edit the text before it is
 * saved, and no rule of the schema may keep it from that.
 */
const emptyNote = (title: string): NoteContent => ({
  title,
  kind: inbox,
  body: "",
  aliases: [],
  hidden: true,
  properties: [],
});

const asNewNote = ({ title, changes }: UnsavedText) => ({ ...applyChanges(emptyNote(title), changes), kind: inbox });

/**
 * Offers one text.
 *
 * @param labels names the button of the action, and the one that shows and hides the content.
 * @param content draws the text, or how it differs. It is only called while that is shown.
 */
export function LeftText({
  text,
  labels,
  content,
  onAction,
  onThrowAway,
}: {
  text: UnsavedText;
  labels: { action: string; show: string; hide: string };
  content: () => ReactNode;
  onAction: () => Promise<void>;
  onThrowAway: () => Promise<void>;
}) {
  const texts = useTexts();
  const { language } = usePreferences();
  const [isShown, setIsShown] = useState(false);
  const { isWaiting, run } = useWaiting();
  return (
    <div role="alert" className="notice space-y-2">
      <p>{texts.saving.leftBehind(fullDate(text.at, language))}</p>
      <Choices isWaiting={isWaiting}>
        <button type="button" className="button button-main" onClick={() => run(onAction)}>
          {labels.action}
        </button>
        <button
          type="button"
          className="button button-plain"
          aria-expanded={isShown}
          onClick={() => setIsShown(!isShown)}
        >
          {isShown ? labels.hide : labels.show}
        </button>
        <ConfirmButton
          label={texts.saving.throwAway}
          question={texts.saving.throwAwayQuestion}
          onConfirm={() => run(onThrowAway)}
        />
      </Choices>
      {isShown && content()}
    </div>
  );
}

/** On the first page: names the places where texts wait. */
export function TextsLeftElsewhere() {
  const texts = useTexts();
  const { left, error } = useLeftBehind();
  if (error !== null) return <Failure error={error} />;
  if (left.length === 0) return null;
  const places = new Map(left.map((text) => [text.noteId ? `/notes/${text.noteId}` : "/inbox", text]));
  return (
    <div role="status" className="notice">
      {texts.saving.elsewhere(left.length)}
      <ul className="list-disc pl-5">
        {[...places].map(([address, text]) => (
          <li key={address}>
            <Link to={address} className="link break-words">
              {text.noteId ? <bdi>{text.title}</bdi> : texts.saving.inboxText}
            </Link>
          </li>
        ))}
      </ul>
    </div>
  );
}
