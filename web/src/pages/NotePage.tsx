import { Clock, Code, Network, Paperclip, PencilRuler, Save, Trash2 } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";
import { ApiError, api } from "../api/client";
import { ConfirmButton, Dialog, Failure, Loading, useIsShown, usePageTitle } from "../components/basics";
import { ConflictsOfNote } from "../components/ConflictLinks";
import { editorQuestions, useUploads } from "../components/editorLinks";
import { TextsLeftForLostNote, TextsLeftForNote } from "../components/LeftBehind";
import { NoteDetails } from "../components/NoteDetails";
import { SaveNotices } from "../components/SaveNotices";
import { useNewNote } from "../components/useNewNote";
import { Choices, useWaiting } from "../components/Waiting";
import { today } from "../dates";
import { NoteEditor, type NoteEditorHandle } from "../editor/NoteEditor";
import { withSigns } from "../editor/signs";
import { editorTexts } from "../editor/texts";
import { NoteLinks } from "../noteLinks";
import { type EditingView, isReadOnly, isUncertain, type NoteEditing } from "../notes/editing";
import { usePreferences, useTexts } from "../preferences";
import { forgetRecent, remember } from "../recentNotes";
import { openNotes } from "../session";
import { showShortcut, useAction, useShortcuts } from "../shortcuts";

export function NotePage() {
  const { id = "" } = useParams();
  const [editing, setEditing] = useState<NoteEditing | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [attempt, setAttempt] = useState(0);

  // biome-ignore lint/correctness/useExhaustiveDependencies: attempt reads the note again
  useEffect(() => {
    let isCurrent = true;
    openNotes.open(id).then(
      (opened) => {
        if (!isCurrent) return;
        setEditing(opened);
        setError(null);
      },
      (failure) => {
        if (!isCurrent) return;
        if (isNotFound(failure)) forgetRecent(id);
        setEditing(null);
        setError(failure);
      },
    );
    return () => {
      isCurrent = false;
    };
  }, [id, attempt]);

  useEffect(() => {
    if (!editing) return;
    openNotes.enter(editing);
    return () => openNotes.leave(editing);
  }, [editing]);

  useEffect(() => {
    if (!editing) return;
    // Only the list of the start page needs it, so a failure must not disturb the note.
    return whenSeen(() => void api.consult(editing.id).catch(() => {}));
  }, [editing]);

  const tryAgain = () => {
    setError(null);
    setAttempt((count) => count + 1);
  };

  return (
    <>
      {error !== null && <Failure error={error} onRetry={isNotFound(error) ? undefined : tryAgain} />}
      {error !== null && isNotFound(error) && <TextsLeftForLostNote id={id} />}
      {editing ? <OpenNote key={editing.id} editing={editing} /> : error === null && <Loading />}
    </>
  );
}

/** Runs something as soon as the user can see the page: a tab that opens in the background may never be looked at. */
function whenSeen(run: () => void): (() => void) | undefined {
  if (!document.hidden) {
    run();
    return;
  }
  const stop = () => document.removeEventListener("visibilitychange", onChange);
  const onChange = () => {
    if (document.hidden) return;
    stop();
    run();
  };
  document.addEventListener("visibilitychange", onChange);
  return stop;
}

const isNotFound = (error: unknown) => error instanceof ApiError && error.kind === "not_found";

const plainTextKey = "knoten-plain-text";

function OpenNote({ editing }: { editing: NoteEditing }) {
  const texts = useTexts();
  const { language, isDark } = usePreferences();
  const navigate = useNavigate();
  const view = useSyncExternalStore(editing.subscribe, () => editing.view);
  const { draft, base } = view;
  const { id, title, kind } = base.summary;
  const isInTrash = isReadOnly(view);
  const editor = useRef<NoteEditorHandle>(null);
  const titleField = useRef<HTMLInputElement>(null);
  const [isPlain, setIsPlain] = useState(() => localStorage.getItem(plainTextKey) === "yes");
  const [missingTitle, setMissingTitle] = useState<string | null>(null);
  const [error, setError] = useState<unknown>(null);
  const links = useMemo(() => new NoteLinks(id), [id]);
  const { isWaiting, run } = useWaiting();
  const followUpload = useUploads(() => ({ id: editing.id, title: editing.view.draft.title }));

  usePageTitle(draft.title);
  useAction("save", () => void editing.save());
  useAction("insertDate", () => isInTrash || editor.current?.insertText(today()));
  useFocusFromAddress(editor, titleField);
  useEffect(() => {
    if (!isInTrash) remember({ id, title, kind });
  }, [id, title, kind, isInTrash]);

  const openLink = useCallback(
    (target: { id: string } | { missingTitle: string }, newTab: boolean) => {
      if ("missingTitle" in target) setMissingTitle(target.missingTitle);
      else if (newTab) window.open(`/notes/${target.id}`, "_blank", "noopener");
      else navigate(`/notes/${target.id}`);
    },
    [navigate],
  );

  const restore = async () => {
    setError(null);
    try {
      await editing.restore();
    } catch (failure) {
      setError(failure);
    }
  };

  /** By the time a file is uploaded, the user can have left the note, and then there is no editor. */
  const addLink = async (link: string) => {
    if (editor.current && !isReadOnly(editing.view)) editor.current.insertText(link);
    else await openNotes.append(editing.id, link);
  };

  /** One that fails is named by the app, so that each of several files has its message. */
  const attachFile = (file: File) =>
    followUpload(
      file.name,
      () => false,
      async () => addLink((await api.upload(file)).link),
    ).catch(() => {});

  return (
    <>
      <TextsLeftForNote editing={editing} />
      <SaveNotices editing={editing} view={view} editor={editor} />
      <ConflictsOfNote note={base.summary} />
      {error !== null && <Failure error={error} />}
      {isInTrash && (
        <div className="notice flex flex-wrap items-center gap-2">
          {texts.note.inTrash}
          <Choices isWaiting={isWaiting}>
            <button type="button" className="button button-plain" onClick={() => run(restore)}>
              {texts.note.restore}
            </button>
          </Choices>
        </div>
      )}
      <div className="mb-3 flex flex-wrap items-center gap-1">
        <input
          ref={titleField}
          type="text"
          dir="auto"
          value={draft.title}
          onChange={(event) => editing.edit({ title: event.target.value })}
          onKeyDown={(event) => {
            if (event.key !== "Enter" || event.nativeEvent.isComposing) return;
            event.preventDefault();
            editor.current?.focus("start");
          }}
          readOnly={isInTrash}
          aria-label={texts.note.title}
          spellCheck={false}
          className="field min-w-48 flex-1 basis-full border-transparent text-lg font-semibold hover:border-border sm:basis-0"
        />
        <NoteButtons
          editing={editing}
          view={view}
          attachFile={attachFile}
          addDrawing={() => editor.current?.insertDrawing()}
          isPlain={isPlain}
          onPlain={(isPlain) => {
            localStorage.setItem(plainTextKey, isPlain ? "yes" : "no");
            setIsPlain(isPlain);
          }}
          onError={setError}
        />
      </div>
      <div className="flex flex-col gap-6 min-[1200px]:flex-row">
        <div className="min-w-0 flex-1">
          <NoteEditor
            ref={editor}
            text={draft.body}
            documentKey={id}
            readOnly={isInTrash}
            plainText={isPlain}
            language={language}
            darkTheme={isDark}
            onChange={(body) => editing.edit({ body })}
            onSave={() => void editing.save()}
            {...editorQuestions}
            resolveLink={(title, mustAsk) => links.resolve(title, mustAsk)}
            openLink={openLink}
            appendLink={(links) => openNotes.append(editing.id, links)}
            followUpload={followUpload}
          />
        </div>
        <div className="min-[1200px]:w-80 min-[1200px]:shrink-0">
          <NoteDetails editing={editing} view={view} isReadOnly={isInTrash} links={links} openLink={openLink} />
        </div>
      </div>
      {missingTitle !== null && <CreateMissing title={missingTitle} onClose={() => setMissingTitle(null)} />}
    </>
  );
}

/** With the cursor in its first line, a drawing, a diagram or a table would show its text. */
const startsWithBlock = /^\s*(```|~~~|\|)/;

/** Puts the cursor into the text of a note that was opened with the keyboard, once: at the end to write, at the start to read. */
function useFocusFromAddress(
  editor: React.RefObject<NoteEditorHandle | null>,
  titleField: React.RefObject<HTMLInputElement | null>,
): void {
  const [parameters, setParameters] = useSearchParams();
  const wanted = parameters.get("focus");
  useEffect(() => {
    if (!wanted) return;
    if (wanted === "end") editor.current?.focus("end");
    else if (startsWithBlock.test(editor.current?.getText() ?? "")) titleField.current?.focus({ preventScroll: true });
    else editor.current?.focus();
    setParameters({}, { replace: true });
  }, [wanted, editor, titleField, setParameters]);
}

function NoteButtons({
  editing,
  view,
  attachFile,
  addDrawing,
  isPlain,
  onPlain,
  onError,
}: {
  editing: NoteEditing;
  view: EditingView;
  attachFile: (file: File) => Promise<void>;
  addDrawing: () => void;
  isPlain: boolean;
  onPlain: (isPlain: boolean) => void;
  onError: (error: unknown) => void;
}) {
  const texts = useTexts();
  const { newDrawing } = editorTexts[usePreferences().language];
  const shortcuts = useShortcuts();
  const navigate = useNavigate();
  const fileInput = useRef<HTMLInputElement>(null);
  const [isUploading, setIsUploading] = useState(false);
  const [isBlocked, setIsBlocked] = useState(false);
  const isInTrash = isReadOnly(view);
  const isShown = useIsShown();

  const attach = async (files: File[]) => {
    onError(null);
    setIsUploading(true);
    for (const file of files) await attachFile(file);
    setIsUploading(false);
  };

  const remove = async () => {
    onError(null);
    setIsBlocked(false);
    if (!(await editing.save())) {
      setIsBlocked(true);
      return;
    }
    try {
      await api.remove(editing.id, editing.view.base.revision);
    } catch (failure) {
      // Someone else may have changed the note, which the user should see before deciding again. Or only the answer was lost.
      await editing.readAgain().catch(() => {});
      if (!isUncertain(failure) || !isReadOnly(editing.view)) {
        onError(failure);
        return;
      }
    }
    forgetRecent(editing.id);
    if (isShown.current) navigate("/notes"); // The user can have opened another note in the meantime.
  };

  return (
    <>
      <SaveStatus view={view} />
      <Link
        to={`/notes/${editing.id}/history`}
        className="button-icon"
        title={texts.note.history}
        aria-label={texts.note.history}
      >
        <Clock size={16} />
      </Link>
      <Link
        to={`/notes/${editing.id}/graph`}
        className="button-icon"
        title={texts.note.graph}
        aria-label={texts.note.graph}
      >
        <Network size={16} />
      </Link>
      <button
        type="button"
        className="button-icon"
        title={texts.note.plainText}
        aria-label={texts.note.plainText}
        aria-pressed={isPlain}
        onClick={() => onPlain(!isPlain)}
      >
        <Code size={16} />
      </button>
      {!isInTrash && (
        <>
          <button
            type="button"
            className="button-icon"
            title={texts.note.attach}
            aria-label={texts.note.attach}
            disabled={isUploading}
            onClick={() => fileInput.current?.click()}
          >
            <Paperclip size={16} />
          </button>
          <input
            ref={fileInput}
            type="file"
            multiple
            hidden
            onChange={(event) => {
              void attach([...(event.target.files ?? [])]);
              event.target.value = "";
            }}
          />
          <button type="button" className="button-icon" title={newDrawing} aria-label={newDrawing} onClick={addDrawing}>
            <PencilRuler size={16} />
          </button>
          <ConfirmButton
            label={<Trash2 size={16} />}
            title={texts.common.delete}
            className="button-icon"
            question={texts.note.deleteQuestion}
            onConfirm={remove}
          />
          <button
            type="button"
            className={`button ${view.isDirty ? "button-main" : "button-plain"}`}
            title={showShortcut(shortcuts.save)}
            disabled={view.activity.step === "saving"}
            onClick={() => editing.save()}
          >
            <Save size={16} aria-hidden="true" />
            {texts.note.save}
          </button>
        </>
      )}
      {isBlocked && (
        <p role="alert" className="notice-bad basis-full">
          {texts.note.deleteBlocked}
        </p>
      )}
    </>
  );
}

const slowAfter = 5000;

function SaveStatus({ view }: { view: EditingView }) {
  const texts = useTexts();
  const isSaving = view.isDirty && view.activity.step === "saving";
  const [isSlow, setIsSlow] = useState(false);
  const [wasDirty, setWasDirty] = useState(false);
  if (view.isDirty && !wasDirty) setWasDirty(true);
  useEffect(() => {
    if (!isSaving) return;
    const timer = setTimeout(() => setIsSlow(true), slowAfter);
    return () => {
      clearTimeout(timer);
      setIsSlow(false);
    };
  }, [isSaving]);
  const { slow, saving, unsaved, saved } = texts.note;
  const open = isSaving ? (isSlow ? slow : saving) : unsaved;
  const text = view.isDirty ? open : wasDirty ? saved : "";
  return (
    <span
      role="status"
      className={`px-1 text-xs ${view.isDirty ? "text-amber-700 dark:text-amber-400" : "text-muted-foreground"}`}
    >
      {text}
    </span>
  );
}

/** Asks before a click on a link makes a note. */
function CreateMissing({ title, onClose }: { title: string; onClose: () => void }) {
  const texts = useTexts();
  const newNote = useNewNote();
  const { error } = newNote;
  const [isBusy, setIsBusy] = useState(false);
  const create = async () => {
    setIsBusy(true);
    if (await newNote.create(title)) onClose();
    else setIsBusy(false);
  };
  return (
    <Dialog label={texts.note.create} onClose={onClose}>
      <p className="mb-4 break-words">{texts.note.createMissing(withSigns(title))}</p>
      {error !== null && <Failure error={error} />}
      <div className="flex justify-end gap-2">
        <button type="button" className="button button-plain" onClick={onClose}>
          {texts.common.cancel}
        </button>
        <button type="button" className="button button-main" disabled={isBusy} onClick={create}>
          {texts.note.create}
        </button>
      </div>
    </Dialog>
  );
}
