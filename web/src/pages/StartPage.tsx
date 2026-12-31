import { Plus } from "lucide-react";
import { type FormEvent, useId, useLayoutEffect, useRef, useState } from "react";
import { Navigate, useNavigate, useOutletContext, useSearchParams } from "react-router";
import { api } from "../api/client";
import type { NoteSummary, Page } from "../api/documents";
import { Failure, focusIfLost, Loading, usePageTitle } from "../components/basics";
import { TextsLeftElsewhere } from "../components/LeftBehind";
import { NewNoteWindow } from "../components/NewNoteWindow";
import { NoteRow } from "../components/NoteRow";
import { type Sync, SyncLine } from "../components/Sync";
import { useAnswer } from "../components/useAnswer";
import { useTexts } from "../preferences";
import { showShortcut, useShortcuts } from "../shortcuts";
import { fromStart } from "./ListPage";

const notesInList = 10;
const parametersOfList = ["q", "kind", "tag", "page"];

/** The list of all notes was at this address once, so an old address of a search goes on to the list. */
export function HomePage() {
  const [parameters] = useSearchParams();
  const isOfList = parametersOfList.some((name) => parameters.has(name));
  return isOfList ? <Navigate to={`/notes?${parameters}`} replace /> : <StartPage />;
}

function StartPage() {
  const texts = useTexts();
  const sync = useOutletContext<Sync>();
  const lastSync = sync.shown?.state.last_success ?? "";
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
          version={lastSync}
          ask={(signal) => api.list({ order: "created", limit: notesInList }, signal)}
        />
        <LatestNotes
          title={texts.start.consulted}
          empty={texts.start.noneConsulted}
          version={lastSync}
          ask={(signal) => api.consulted(0, notesInList, signal)}
        />
      </div>
      {isNaming && <NewNoteWindow onClose={() => setIsNaming(false)} />}
    </>
  );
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
  ask: (signal: AbortSignal) => Promise<Page<NoteSummary>>;
}) {
  const id = useId();
  const { answer, error, askAgain } = useAnswer(version, ask);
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
      onBlur={() => {
        hasFocus.current = false;
      }}
    >
      <h2 ref={heading} tabIndex={-1} id={id} className="heading-small outline-none">
        {title}
      </h2>
      {error !== null && <Failure error={error} onRetry={askAgain} />}
      {!answer && error === null && <Loading />}
      {answer?.data.length === 0 && <p className="py-2 text-sm text-muted-foreground">{empty}</p>}
      <div className="space-y-1">
        {answer?.data.map((note) => (
          <NoteRow key={note.id} note={note} hasDate={false} />
        ))}
      </div>
    </section>
  );
}
