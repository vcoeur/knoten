import { Filter, X } from "lucide-react";
import { type FormEvent, useEffect, useId, useState } from "react";
import { useLocation, useNavigate, useNavigationType, useSearchParams } from "react-router";
import { api } from "../api/client";
import type { KindCount, NoteSummary, Schema } from "../api/documents";
import { Failure, Loading, usePageTitle } from "../components/basics";
import { coloursOf } from "../components/kinds";
import { TextsLeftElsewhere } from "../components/LeftBehind";
import { Name, useShownName } from "../components/Name";
import { NewNoteWindow } from "../components/NewNoteWindow";
import { NoteRow, toRead } from "../components/NoteRow";
import { Pagination, pageOf } from "../components/Pagination";
import { pill as pillOfEntry } from "../components/SchemaEntryWindow";
import { CreateRow, rowsFor, titleToCreate, useChosenRow } from "../components/SearchWindow";
import { useNoteSearch } from "../components/useNoteSearch";
import { usePlaceInList } from "../components/usePlaceInList";
import { useTexts } from "../preferences";
import { propertiesIn, typeNamed, typesIn } from "../schema/rules";
import { useSchema } from "../schema/useSchema";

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
  const type = parameters.get("type") ?? "";
  const tag = parameters.get("tag") ?? "";
  const property = parameters.getAll("property");
  const hasFilter = kind !== "" || type !== "" || tag !== "" || property.length > 0;
  const [areFiltersOpen, setAreFiltersOpen] = useState(hasFilter);
  const offset = (pageOf(parameters) - 1) * pageSize;
  const search = useNoteSearch({ input, kind, type, tag, property, offset, limit: pageSize });
  const { found, isAsking } = search;
  const [isNaming, setIsNaming] = useState(false);
  const { state } = useLocation();
  const isGoingOn = useNavigationType() !== "POP" && (state as Partial<typeof fromStart> | null)?.isFromStart === true;
  usePageTitle(texts.list.title);
  usePlaceInList(found !== null && !isAsking);

  const change = (changes: Partial<FilterValues> & { q?: string }, isTyped = false) => {
    const next = new URLSearchParams(parameters);
    for (const [name, value] of Object.entries(changes)) {
      next.delete(name);
      for (const one of [value].flat()) if (one) next.append(name, one);
    }
    next.delete("page");
    setParameters(next, isTyped ? { replace: true, state: typed } : {});
  };

  const newTitle = titleToCreate(input, found);
  const notes = found?.data ?? [];
  const create = () => setIsNaming(true);
  const open = (note: NoteSummary, newTab: boolean) => {
    if (newTab) window.open(`/notes/${note.id}`, "_blank", "noopener");
    else navigate(toRead(note));
  };
  const { position, onKeyDown, choose } = useChosenRow(rowsFor(input, found), newTitle, open, create);
  const isFiltered = input.trim() !== "" || hasFilter;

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
            change({ q: event.target.value }, true);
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
          aria-pressed={hasFilter}
          className="button-icon"
        >
          <Filter size={16} />
        </button>
      </div>
      {areFiltersOpen && <Filters values={{ kind, type, tag, property }} onChange={change} />}
      {search.error !== null && <Failure error={search.error} onRetry={search.askAgain} />}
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
      {isNaming && <NewNoteWindow title={newTitle} onClose={() => setIsNaming(false)} />}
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

interface FilterValues {
  kind: string;
  type: string;
  tag: string;
  /** Each is `NAME=VALUE`. */
  property: string[];
}

function Filters({
  values: { kind, type, tag, property },
  onChange,
}: {
  values: FilterValues;
  onChange: (changes: Partial<FilterValues>) => void;
}) {
  const texts = useTexts();
  const { schema } = useSchema();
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
  /** No note can have a type of another kind without a problem, so the type goes with its kind. */
  const chooseKind = (chosen: string) => {
    const isOther = chosen !== "" && schema !== null && typeNamed(schema, type)?.kind !== chosen;
    onChange({ kind: chosen, ...(isOther && { type: "" }) });
  };
  return (
    <div className="mb-3 space-y-2">
      <fieldset className="flex flex-wrap items-center gap-1.5">
        <legend className="sr-only">{texts.list.kind}</legend>
        <button type="button" className={pill} aria-pressed={kind === ""} onClick={() => chooseKind("")}>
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
              onClick={() => chooseKind(known.kind === kind ? "" : known.kind)}
            >
              {known.kind} {known.notes}
            </button>
          );
        })}
      </fieldset>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <TypeFilter schema={schema} kind={kind} type={type} onChoose={(type) => onChange({ type })} />
        <TagField key={tag} tag={tag} known={tags} onChoose={(tag) => onChange({ tag })} />
      </div>
      <PropertyFilter schema={schema} chosen={property} onChange={(property) => onChange({ property })} />
    </div>
  );
}

function TypeFilter({
  schema,
  kind,
  type,
  onChoose,
}: {
  schema: Schema | null;
  kind: string;
  type: string;
  onChoose: (type: string) => void;
}) {
  const texts = useTexts();
  const id = useId();
  const shownName = useShownName();

  const types = schema ? typesIn(schema).filter((one) => kind === "" || one.kind === kind) : [];
  const names = [...new Set([...types.map((one) => one.type), ...(type === "" ? [] : [type])])];
  return (
    <span className="flex items-center gap-2 text-sm">
      <label htmlFor={id}>{texts.list.type}</label>
      <select id={id} value={type} onChange={(event) => onChoose(event.target.value)} className="field w-48">
        <option value="">{texts.list.anyType}</option>
        {names.map((name) => (
          <option key={name} value={name}>
            {shownName(name)}
          </option>
        ))}
      </select>
    </span>
  );
}

const mostProperties = 20; // The server takes no more.

/** Each condition is one in the address, and a note must fulfil all of them. */
function PropertyFilter({
  schema,
  chosen,
  onChange,
}: {
  schema: Schema | null;
  chosen: string[];
  onChange: (chosen: string[]) => void;
}) {
  const texts = useTexts();
  const id = useId();
  const [name, setName] = useState("");
  const [value, setValue] = useState("");
  const wanted = `${name.trim()}=${value.trim()}`;
  const canAdd = name.trim() !== "" && value.trim() !== "" && chosen.length < mostProperties;
  const add = (event: FormEvent) => {
    event.preventDefault();
    if (!canAdd) return;
    if (!chosen.includes(wanted)) onChange([...chosen, wanted]);
    setName("");
    setValue("");
  };
  return (
    <form onSubmit={add} className="flex flex-wrap items-center gap-2 text-sm">
      {chosen.map((condition) => {
        const [name = "", ...value] = condition.split("=");
        return (
          <span key={condition} className={pillOfEntry(true)}>
            <span className="truncate">
              <Name name={name} /> = <Name name={value.join("=")} />
            </span>
            <button
              type="button"
              aria-label={texts.common.remove(condition)}
              onClick={() => onChange(chosen.filter((other) => other !== condition))}
              className="-mr-1 ml-1 cursor-pointer rounded-full p-1 outline-none hover:bg-foreground/10 focus-visible:ring-2 focus-visible:ring-blue-500"
            >
              <X size={12} />
            </button>
          </span>
        );
      })}
      <label className="flex items-center gap-2">
        {texts.list.property}
        <input
          type="text"
          list={`${id}-names`}
          autoComplete="off"
          value={name}
          onChange={(event) => setName(event.target.value)}
          className="field w-36"
        />
      </label>
      <datalist id={`${id}-names`}>
        {schema && propertiesIn(schema).map(([name]) => <option key={name} value={name} />)}
      </datalist>
      <label className="flex items-center gap-2">
        {texts.list.propertyValue}
        <input
          type="text"
          value={value}
          aria-describedby={`${id}-help`}
          onChange={(event) => setValue(event.target.value)}
          className="field w-36"
        />
      </label>
      <button type="submit" className="button button-plain" disabled={!canAdd}>
        {texts.common.add}
      </button>
      <span id={`${id}-help`} className="basis-full text-xs text-muted-foreground">
        {texts.list.propertyHelp}
      </span>
    </form>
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
