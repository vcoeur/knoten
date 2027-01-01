import { Plus } from "lucide-react";
import { type FormEvent, useId, useLayoutEffect, useRef, useState } from "react";
import { Navigate, useNavigate, useOutletContext, useSearchParams } from "react-router";
import { type Asking, api } from "../api/client";
import type { NoteSummary, Page } from "../api/documents";
import { Failure, focusIfLost, Loading, usePageTitle } from "../components/basics";
import { TextsLeftElsewhere } from "../components/LeftBehind";
import { NewNoteWindow } from "../components/NewNoteWindow";
import { NoteRow } from "../components/NoteRow";
import { type Sync, SyncLine } from "../components/Sync";
import { useAnswer, useRenewal } from "../components/useAnswer";
import { useTexts } from "../preferences";
import { showShortcut, useShortcuts } from "../shortcuts";
import { fromStart } from "./ListPage";

const notesInList = 10;
const pause = 30_000;
const parametersOfList = ["q", "kind", "type", "tag", "property", "page"];

/** The list of all notes was at this address once, so an old address of a search goes on to the list. */
export function HomePage() {
  const [parameters] = useSearchParams();
  const isOfList = parametersOfList.some((name) => parameters.has(name));
  return isOfList ? <Navigate to={`/notes?${parameters}`} replace /> : <StartPage />;
}

function StartPage() {
  const texts = useTexts();
  const sync = useOutletContext<Sync>();
  const version = useSyncAskedFor(sync);
  const shortcuts = useShortcuts();
  const [isNaming, setIsNaming] = useState(false);
  usePageTitle("");
  return (
    <>
      <h1 className="sr-only">{texts.start.title}</h1>
      <TextsLeftElsewhere />
      <div className="mb-4 flex items-center gap-2">
        <SearchField />
        <button
          type="button"
          onClick={() => setIsNaming(true)}
          title={showShortcut(shortcuts.newNote)}
          className="button button-main"
        >
          <Plus size={16} aria-hidden="true" />
          {texts.note.new}
        </button>
      </div>
      <SyncLine sync={sync} />
      <div className="grid gap-6 md:grid-cols-2">
        <LatestNotes
          title={texts.start.added}
          empty={texts.start.noneAdded}
          version={version}
          ask={(asking) => api.list({ order: "created", limit: notesInList }, asking)}
        />
        <LatestNotes
          title={texts.start.consulted}
          empty={texts.start.noneConsulted}
          version={version}
          ask={(asking) => api.consulted(0, notesInList, asking)}
        />
      </div>
      {isNaming && <NewNoteWindow onClose={() => setIsNaming(false)} />}
    </>
  );
}

/**
 * Changes when a sync that the user has asked for is over, so that its notes are seen at once. Those that run by themselves can wait
 * until the lists are renewed.
 */
function useSyncAskedFor({ shown, isAsking }: Sync): string {
  const [isFollowed, setIsFollowed] = useState(false);
  const [version, setVersion] = useState("");
  if (isAsking && !isFollowed) setIsFollowed(true);
  if (isFollowed && !isAsking && shown?.look !== "syncing") {
    setIsFollowed(false);
    setVersion(shown?.state.last_success ?? "");
  }
  return version;
}

/** Enter leads to the list of all notes, which shows what was found. */
function SearchField() {
  const texts = useTexts();
  const navigate = useNavigate();
  const [input, setInput] = useState("");
  const search = (event: FormEvent) => {
    event.preventDefault();
    navigate(input.trim() === "" ? "/notes" : `/notes?${new URLSearchParams({ q: input })}`, { state: fromStart });
  };
  return (
    <search className="flex min-w-0 flex-1">
      <form onSubmit={search} className="flex min-w-0 flex-1">
        <input
          type="search"
          enterKeyHint="search"
          value={input}
          onChange={(event) => setInput(event.target.value)}
          placeholder={texts.list.searchLabel}
          aria-label={texts.list.searchLabel}
          className="field flex-1 py-2"
        />
      </form>
    </search>
  );
}

/** A list that renews itself while the user can see it. If that fails, the old one stays, and the next time is soon. */
function LatestNotes({
  title,
  empty,
  version,
  ask,
}: {
  title: string;
  empty: string;
  /** Another one asks again. */
  version: string;
  ask: (asking: Asking) => Promise<Page<NoteSummary>>;
}) {
  const id = useId();
  // Only the first question and a click may open the login.
  const mayOpenLogin = useRef(true);
  const found = useAnswer(version, (signal) => {
    const neverOpensLogin = !mayOpenLogin.current;
    mayOpenLogin.current = false;
    return ask({ signal, neverOpensLogin });
  });
  const { answer, error, isCurrent, askAgain } = found;
  useRenewal(found, isCurrent ? pause : null); // Not while a question for another version is on its way.
  const tryAgain = () => {
    mayOpenLogin.current = true;
    askAgain();
  };
  const heading = useRef<HTMLHeadingElement>(null);
  const hasFocus = useRef(false);
  // The note with the focus can leave the list. React tells nothing of a focus that is lost in this way.
  // biome-ignore lint/correctness/useExhaustiveDependencies: it runs for each new answer
  useLayoutEffect(() => {
    if (hasFocus.current) focusIfLost(heading.current);
  }, [answer]);
  return (
    <section
      aria-labelledby={id}
      className="min-w-0"
      onFocus={() => {
        hasFocus.current = true;
      }}
      onBlur={({ target }) => {
        // It keeps the focus when the user only goes to another window.
        hasFocus.current = target === document.activeElement;
      }}
    >
      <h2 ref={heading} tabIndex={-1} id={id} className="heading-small outline-none">
        {title}
      </h2>
      {!answer && (error === null ? <Loading /> : <Failure error={error} onRetry={tryAgain} />)}
      {answer?.data.length === 0 && <p className="py-2 text-sm text-muted-foreground">{empty}</p>}
      <div className="space-y-1">
        {answer?.data.map((note) => (
          <NoteRow key={note.id} note={note} hasDate={false} />
        ))}
      </div>
    </section>
  );
}
