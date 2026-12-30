import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { api } from "../api/client";
import { Failure, Loading, Rich, useFocusBack, usePageTitle } from "../components/basics";
import { editorQuestions, useOpenLink, useUploads } from "../components/editorLinks";
import { NoteRow } from "../components/NoteRow";
import { Pagination } from "../components/Pagination";
import { TextsLeftForInbox } from "../components/TextsLeftForInbox";
import { useListPage } from "../components/useAnswer";
import { NoteEditor, type NoteEditorHandle } from "../editor/NoteEditor";
import { usePreferences, useTexts } from "../preferences";
import { capture } from "../session";
import { showShortcut, useAction, useShortcuts } from "../shortcuts";

/** Keeps a thought quickly, and lists what is still to sort. */
export function InboxPage() {
  const texts = useTexts();
  const { language, isDark } = usePreferences();
  const shortcuts = useShortcuts();
  const editor = useRef<NoteEditorHandle>(null);
  const giveFocusBack = useFocusBack();
  const openLink = useOpenLink();
  const followUpload = useUploads(() => null);
  const view = useSyncExternalStore(capture.subscribe, () => capture.view);
  const [isKept, setIsKept] = useState(false);
  const { answer, error, askAgain, pageSize } = useListPage(api.inbox);
  const isEmpty = view.text.trim() === "";
  usePageTitle(texts.inbox.title);
  useEffect(() => editor.current?.focus("end"), []);

  const keep = async () => {
    setIsKept(false);
    if (!(await capture.send())) return;
    setIsKept(capture.isEmpty); // What was typed during the sending is not kept yet.
    askAgain();
    giveFocusBack(editor);
  };
  useAction("save", () => void keep());

  return (
    <>
      <h1 className="mb-3 text-lg font-semibold">{texts.inbox.title}</h1>
      <TextsLeftForInbox onBroughtBack={() => editor.current?.focus("end")} />
      <section aria-label={texts.inbox.help} className="mb-6">
        <p className="mb-1 text-sm">{texts.inbox.help}</p>
        <div className="mb-2 rounded border bg-card px-3 focus-within:ring-2 focus-within:ring-blue-500">
          <NoteEditor
            ref={editor}
            text={view.text}
            documentKey="inbox"
            plainText
            language={language}
            darkTheme={isDark}
            onChange={(text) => {
              setIsKept(false);
              capture.edit(text);
            }}
            onSave={() => void keep()}
            openLink={openLink}
            {...editorQuestions}
            appendLink={(links) => capture.append(links)}
            followUpload={followUpload}
          />
        </div>
        {!view.browserKeepsText && !isEmpty && (
          <p role="alert" className="notice">
            {texts.saving.notKeptInBrowser}
          </p>
        )}
        {view.error !== null && <Failure error={view.error} onRetry={keep} />}
        <div className="flex items-center gap-3">
          <button
            type="button"
            className="button button-main"
            title={showShortcut(shortcuts.save)}
            disabled={isEmpty || view.isSending}
            onClick={keep}
          >
            {texts.inbox.keep}
          </button>
          <p role="status" className="text-sm text-muted-foreground">
            {view.isSending ? texts.note.saving : isKept && texts.inbox.kept}
          </p>
        </div>
      </section>
      {error !== null && <Failure error={error} onRetry={askAgain} />}
      {!answer && error === null && <Loading />}
      {answer && (
        <>
          <p className="mb-2 text-xs text-muted-foreground">
            {answer.total === 0 ? texts.inbox.empty : `${texts.notes(answer.total)}. `}
            {answer.total > 0 && <Rich text={texts.inbox.sortHelp} />}
          </p>
          <div className="space-y-1">
            {answer.data.map((note) => (
              <NoteRow key={note.id} note={note} />
            ))}
          </div>
          <Pagination total={answer.total} pageSize={pageSize} />
        </>
      )}
    </>
  );
}
