import { Filter } from "lucide-react";
import { useEffect, useState } from "react";
import { useLocation, useNavigate, useNavigationType, useSearchParams } from "react-router";
import { api } from "../api/client";
import type { KindCount, NoteSummary } from "../api/documents";
import { Failure, Loading, usePageTitle } from "../components/basics";
import { coloursOf } from "../components/kinds";
import { TextsLeftElsewhere } from "../components/LeftBehind";
import { NoteRow, toRead } from "../components/NoteRow";
import { Pagination, pageOf } from "../components/Pagination";
import { CreateRow, rowsFor, titleToCreate, useChosenRow } from "../components/SearchWindow";
import { useNewNote } from "../components/useNewNote";
import { useNoteSearch } from "../components/useNoteSearch";
import { useTexts } from "../preferences";

const pageSize = 50;

/** Comes with an address from the search field of the start page: the keyboard then goes on in the one here. */
export const fromStart = { isFromStart: true };

/** The list of notes. What it shows is in the address, so that "back" returns to it. */
export function ListPage() {
  const texts = useTexts();
  const navigate = useNavigate();
  const [parameters, setParameters] = useSearchParams();
  const [input, setInput] = useSearchText(parameters.get("q") ?? "");
  const kind = parameters.get("kind") ?? "";
  const tag = parameters.get("tag") ?? "";
  const [areFiltersOpen, setAreFiltersOpen] = useState(kind !== "" || tag !== "");
  const offset = (pageOf(parameters) - 1) * pageSize;
  const search = useNoteSearch({ input, kind, tag, offset, limit: pageSize });
  const { found, isAsking } = search;
  const newNote = useNewNote();
  const { state } = useLocation();
  const isGoingOn = useNavigationType() !== "POP" && (state as Partial<typeof fromStart> | null)?.isFromStart === true;
  usePageTitle(texts.list.title);

  const change = (name: string, value: string, isTyped: boolean) => {
    const next = new URLSearchParams(parameters);
    if (value) next.set(name, value);
    else next.delete(name);
    next.delete("page");
    setParameters(next, isTyped ? { replace: true, state: typed } : {});
  };

  const newTitle = titleToCreate(input, found);
  const notes = found?.data ?? [];
  const create = () => newNote.create(newTitle);
  const open = (note: NoteSummary, newTab: boolean) => {
    if (newTab) window.open(`/notes/${note.id}`, "_blank", "noopener");
    else navigate(toRead(note));
  };
  const { position, onKeyDown, choose } = useChosenRow(rowsFor(input, found), newTitle, open, create);
  const isFiltered = input.trim() !== "" || kind !== "" || tag !== "";

  return (
    <>
      <h1 className="sr-only">{texts.list.title}</h1>
      <TextsLeftElsewhere />
      <div className="mb-2 flex items-center gap-1">
        <input
          // biome-ignore lint/a11y/noAutofocus: the user has just typed in the search field of the start page
          autoFocus={isGoingOn}
          type="search"
          value={input}
          onChange={(event) => {
            setInput(event.target.value);
            change("q", event.target.value, true);
            choose(0);
          }}
          onKeyDown={onKeyDown}
          placeholder={texts.list.placeholder}
          aria-label={texts.list.searchLabel}
          className="field flex-1 py-2"
        />
        <button
          type="button"
          onClick={() => setAreFiltersOpen(!areFiltersOpen)}
          title={texts.list.filters}
          aria-label={texts.list.filters}
          aria-expanded={areFiltersOpen}
          aria-pressed={kind !== "" || tag !== ""}
          className="button-icon"
        >
          <Filter size={16} />
        </button>
      </div>
      {areFiltersOpen && <Filters kind={kind} tag={tag} onChange={(name, value) => change(name, value, false)} />}
      {search.error !== null && <Failure error={search.error} onRetry={search.askAgain} />}
      {newNote.error !== null && <Failure error={newNote.error} />}
      {found && (
        <p className="mb-2 text-xs text-muted-foreground" aria-live="polite">
          {texts.notes(found.total)}
        </p>
      )}
      {!found && isAsking && <Loading />}
      <div className="space-y-1" aria-busy={isAsking}>
        {newTitle && <CreateRow title={newTitle} isChosen={position === -1} onCreate={create} />}
        {notes.map((note, index) => (
          // The first row is chosen from the start, but only marked once the user has typed something.
          <NoteRow key={note.id} note={note} query={found?.query} isChosen={index === position && input !== ""} />
        ))}
      </div>
      {found && found.total === 0 && !isAsking && (
        <p className="py-4 text-sm text-muted-foreground">
          {isFiltered ? texts.list.nothingFound : texts.list.noNotes}
        </p>
      )}
      {found && <Pagination total={found.total} pageSize={pageSize} />}
    </>
  );
}

const typed = { isTyped: true };

/**
 * The text in the search field. The address follows it a moment later, so only an address that comes from elsewhere, such as
 * a link or the "back" of the browser, replaces it.
 */
function useSearchText(inAddress: string) {
  const [input, setInput] = useState(inAddress);
  const { key, state } = useLocation();
  const isFromTyping = useNavigationType() !== "POP" && (state as typeof typed | null)?.isTyped === true;
  // biome-ignore lint/correctness/useExhaustiveDependencies: each navigation has its own key
  useEffect(() => {
    if (!isFromTyping) setInput(inAddress);
  }, [key]);
  return [input, setInput] as const;
}

function Filters({
  kind,
  tag,
  onChange,
}: {
  kind: string;
  tag: string;
  onChange: (name: "kind" | "tag", value: string) => void;
}) {
  const texts = useTexts();
  const [kinds, setKinds] = useState<KindCount[]>([]);
  const [tags, setTags] = useState<string[]>([]);
  const [error, setError] = useState<unknown>(null);
  const [attempt, setAttempt] = useState(0);

  // biome-ignore lint/correctness/useExhaustiveDependencies: attempt asks again
  useEffect(() => {
    let isCurrent = true;
    Promise.all([api.kinds(), api.tags(0)]).then(
      ([kinds, tags]) => {
        if (!isCurrent) return;
        setKinds(kinds.data);
        setTags(tags.data.map(({ tag }) => tag));
        setError(null);
      },
      (failure) => isCurrent && setError(failure),
    );
    return () => {
      isCurrent = false;
    };
  }, [attempt]);

  if (error !== null) return <Failure error={error} onRetry={() => setAttempt(attempt + 1)} />;
  const pill =
    "cursor-pointer rounded-full border px-2.5 py-1 font-mono text-xs aria-pressed:ring-2 aria-pressed:ring-blue-500";
  const isKnown = kind === "" || kinds.some((known) => known.kind === kind);
  return (
    <div className="mb-3 space-y-2">
      <fieldset className="flex flex-wrap items-center gap-1.5">
        <legend className="sr-only">{texts.list.kind}</legend>
        <button type="button" className={pill} aria-pressed={kind === ""} onClick={() => onChange("kind", "")}>
          {texts.list.anyKind}
        </button>
        {[...kinds, ...(isKnown ? [] : [{ kind, notes: 0 }])].map((known) => {
          const { background, text, border } = coloursOf(known.kind);
          return (
            <button
              key={known.kind}
              type="button"
              className={`max-w-60 truncate ${pill} ${background} ${text} ${border}`}
              aria-pressed={known.kind === kind}
              onClick={() => onChange("kind", known.kind === kind ? "" : known.kind)}
            >
              {known.kind} {known.notes}
            </button>
          );
        })}
      </fieldset>
      <TagField key={tag} tag={tag} known={tags} onChoose={(chosen) => onChange("tag", chosen)} />
    </div>
  );
}

function TagField({ tag, known, onChoose }: { tag: string; known: string[]; onChoose: (tag: string) => void }) {
  const texts = useTexts();
  const [text, setText] = useState(tag);
  const choose = (value: string) => {
    const chosen = value.trim().replace(/^#/, "");
    if (chosen !== tag) onChoose(chosen);
  };
  return (
    <label className="flex items-center gap-2 text-sm">
      {texts.list.tag}
      <input
        type="search"
        list="known-tags"
        value={text}
        onChange={(event) => {
          setText(event.target.value);
          // Typing a letter has an inputType of its own, so this is a choice from the list or the cross that empties the field.
          const isTyping = (event.nativeEvent as InputEvent).inputType?.startsWith("insertText");
          if (event.target.value === "" || (!isTyping && known.includes(event.target.value)))
            choose(event.target.value);
        }}
        onBlur={() => choose(text)}
        onKeyDown={(event) => event.key === "Enter" && choose(text)}
        className="field w-60"
      />
      <datalist id="known-tags">
        {known.map((name) => (
          <option key={name} value={name} />
        ))}
      </datalist>
    </label>
  );
}
