import { type KeyboardEvent, type ReactNode, useEffect, useId, useRef, useState } from "react";
import { api } from "../api/client";
import type { NoteSummary, Schema, SchemaProperty } from "../api/documents";
import { createOrFind } from "../notes/create";
import { useTexts } from "../preferences";
import { linkTo, titleInLink } from "../schema/fit";
import { rulesFor, typeProperty, typesOf } from "../schema/rules";
import { afterPress } from "./afterPress";
import { Failure } from "./basics";
import { useSettled } from "./Differences";
import { KindBadge } from "./kinds";
import { Name, useShownName } from "./Name";
import { Mistake, type OneFieldProps } from "./TextsField";
import { useAnswer } from "./useAnswer";

const notesAtOnce = 8;
const mostTypes = 5;
const pauseInTyping = 150;

type Destination = SchemaProperty["to"];

/** Asks for everything that a note needs which a link leads to, and tells its title once it is there. */
export type AskForNote = (
  note: { title: string; to: NonNullable<Destination> },
  onMade: (title: string) => void,
) => void;

/** The server takes one type in a question, so each type of a destination is asked for alone. */
async function findNotes(text: string, to: Destination, signal: AbortSignal): Promise<NoteSummary[]> {
  const types = to && to.types.length > 0 ? to.types.slice(0, mostTypes) : [undefined];
  const pages = await Promise.all(
    types.map((type) => {
      const choice = { kind: to?.kind, type, limit: notesAtOnce };
      return text === "" ? api.list(choice, { signal }) : api.search(text, choice, signal);
    }),
  );
  const found = new Map(pages.flatMap(({ data }) => data.map((note) => [note.id, note])));
  return [...found.values()].filter(({ title }) => titleInLink(linkTo(title)) === title).slice(0, notesAtOnce);
}

/** What can be made for a link: a note of these types with its title alone, and one of the others with more. */
interface ToCreate {
  types: string[];
  hasOthers: boolean;
}

const nothingToCreate: ToCreate = { types: [], hasOthers: false };

function whatToCreate(schema: Schema, to: Destination): ToCreate {
  if (!to) return nothingToCreate;
  const all = to.types.length > 0 ? to.types : typesOf(schema, to.kind).map(({ type }) => type);
  const types = all
    .filter((type) => rulesFor(schema, to.kind, type).requires.every((name) => name === typeProperty))
    .slice(0, mostTypes);
  return { types, hasOthers: types.length < all.length || all.length === 0 };
}

interface Rows extends ToCreate {
  notes: NoteSummary[];
}

/** A plain link is shown as its title. Any other text stays as it is written. */
function shownText(value: string): string {
  const inner = value.slice(2, -2);
  return linkTo(inner) === value ? inner : value;
}

/**
 * The field of a link to a note. What is typed is the title, whether such a note exists or not. Below it are the notes that the property
 * may lead to, and a way to make one.
 */
export function LinkField({
  schema,
  to,
  onFound,
  askForNote,
  ...field
}: OneFieldProps & {
  schema: Schema;
  to: Destination;
  /** There is surely a note with this title now. */
  onFound: (title: string) => void;
  askForNote: AskForNote;
}) {
  const { value, isReadOnly, onChange } = field;
  const texts = useTexts();
  const shownName = useShownName();
  const id = useId();
  const [isOpen, setIsOpen] = useState(false);
  const input = useRef<HTMLInputElement>(null);
  const [chosen, setChosen] = useState<string | null>(null);
  /** The rows during a click: an answer that comes meanwhile must not move what is under the pointer. */
  const [held, setHeld] = useState<Rows | null>(null);
  const [created, setCreated] = useState("");
  const [error, setError] = useState<unknown>(null);
  const text = shownText(value);
  const isLink = value === "" || titleInLink(value) !== "" || linkTo(text) !== text;
  const key = useSettled(isOpen && isLink ? text.trim() : null, pauseInTyping);
  const found = useAnswer(JSON.stringify(key), async (signal) =>
    key === null ? [] : findNotes(titleInLink(value) || key, to, signal),
  );
  const isShown = isOpen && !isReadOnly && isLink;
  const foundNotes = isShown ? (found.answer ?? []) : [];
  const title = titleInLink(value);
  const isThere = foundNotes.some((note) => note.title.toLowerCase() === title.toLowerCase());
  const canCreate = isShown && title !== "" && found.isCurrent && key === text.trim() && !isThere;
  const live: Rows = { notes: foundNotes, ...(canCreate ? whatToCreate(schema, to) : nothingToCreate) };
  const { notes, types, hasOthers } = held ?? live;
  const rows = [...notes.map(({ id }) => id), ...types.map((type) => `+${type}`), ...(hasOthers ? ["+"] : [])];
  const last = rows.length - 1;
  // By its name, because a later answer can have other rows.
  const position = chosen === null ? -1 : rows.indexOf(chosen);

  const close = () => {
    setIsOpen(false);
    setChosen(null);
    setHeld(null);
  };
  /** Keeps the rows until the click has ended. */
  const hold = (then: () => void) => {
    setHeld(held ?? live);
    afterPress(then);
  };
  const leave = () =>
    hold(() => {
      if (document.activeElement === input.current) setHeld(null);
      else {
        close();
        field.onLeave?.();
      }
    });
  const choose = (note: NoteSummary) => {
    onChange(linkTo(note.title));
    onFound(note.title);
    close();
  };
  const create = async (type: string) => {
    setError(null);
    close();
    try {
      await createOrFind({ title, kind: to?.kind ?? "", properties: [[typeProperty, JSON.stringify(type)]] });
      setCreated(title);
      onFound(title);
    } catch (failure) {
      setError(failure);
    }
  };
  const latest = useRef({ onChange, onFound });
  useEffect(() => {
    latest.current = { onChange, onFound };
  });
  const createWithMore = () => {
    if (!to) return;
    setError(null);
    close();
    askForNote({ title, to }, (title) => {
      latest.current.onChange(linkTo(title));
      setCreated(title);
      latest.current.onFound(title);
    });
  };
  const onKeyDown = (event: KeyboardEvent) => {
    if (event.nativeEvent.isComposing) return;
    if (event.key === "ArrowDown") {
      setIsOpen(true);
      setChosen(rows[Math.min(position + 1, last)] ?? null);
    } else if (event.key === "ArrowUp") setChosen(rows[position - 1] ?? null);
    else if (event.key === "Enter" && position >= 0) {
      const note = notes[position];
      const type = types[position - notes.length];
      if (note) choose(note);
      else if (type !== undefined) void create(type);
      else createWithMore();
    } else return;
    event.preventDefault();
  };
  // A window around the field closes at the end of Escape, which is meant for the list as long as it is open.
  const [isLeavingList, setIsLeavingList] = useState(false);
  const hasList = last >= 0;

  return (
    <div className="min-w-0 flex-1">
      <input
        ref={input}
        id={field.id}
        type="text"
        role="combobox"
        dir="auto"
        autoComplete="off"
        spellCheck={false}
        value={text}
        disabled={isReadOnly}
        placeholder={to ? texts.properties.findOrCreate : texts.properties.findNote}
        aria-label={field.label}
        aria-invalid={field.isInvalid}
        aria-describedby={field.describedBy}
        aria-expanded={hasList}
        aria-controls={`${id}-list`}
        aria-autocomplete="list"
        aria-activedescendant={position >= 0 ? `${id}-${position}` : undefined}
        onFocus={() => setIsOpen(true)}
        onBlur={leave}
        onChange={(event) => {
          onChange(event.target.value === "" ? "" : linkTo(event.target.value));
          setIsOpen(true);
          setChosen(null);
          setCreated("");
        }}
        onKeyDown={(event) => {
          if (event.key === "Escape" && hasList) {
            event.preventDefault();
            event.stopPropagation();
            setIsLeavingList(true);
            close();
          } else onKeyDown(event);
        }}
        onKeyUp={(event) => {
          if (event.key !== "Escape" || !isLeavingList) return;
          event.stopPropagation();
          setIsLeavingList(false);
        }}
        className="field block w-full"
      />
      {hasList && (
        <div
          id={`${id}-list`}
          role="listbox"
          onMouseDown={(event) => {
            event.preventDefault(); // The field keeps the focus.
            hold(() => setHeld(null));
          }}
          aria-label={texts.properties.found}
          className="mt-1 max-h-60 divide-y overflow-y-auto rounded border bg-background"
        >
          {notes.map((note, index) => (
            <Option key={note.id} id={`${id}-${index}`} isChosen={index === position} onChoose={() => choose(note)}>
              <Name name={note.title} className="min-w-0 flex-1 truncate" />
              <KindBadge kind={note.kind} />
            </Option>
          ))}
          {types.map((type, index) => (
            <Option
              key={`+${type}`}
              id={`${id}-${notes.length + index}`}
              isChosen={notes.length + index === position}
              onChoose={() => create(type)}
            >
              <span className="min-w-0 wrap-anywhere">
                {texts.properties.createAs(shownName(type))} <Name name={title} className="font-semibold" />
              </span>
            </Option>
          ))}
          {hasOthers && (
            <Option id={`${id}-${last}`} isChosen={last === position} onChoose={createWithMore}>
              <span className="min-w-0 wrap-anywhere">
                {texts.properties.createWithMore} <Name name={title} className="font-semibold" />
              </span>
            </Option>
          )}
        </div>
      )}
      <p role="status" className="text-xs text-muted-foreground">
        {created !== "" && created === title && texts.properties.createdAs(created)}
      </p>
      {error !== null && <Failure error={error} />}
      {isShown && found.isCurrent && found.error !== null && <Mistake text={texts.errors.noAnswer} />}
    </div>
  );
}

function Option({
  id,
  isChosen,
  onChoose,
  children,
}: {
  id: string;
  isChosen: boolean;
  onChoose: () => void;
  children: ReactNode;
}) {
  return (
    // biome-ignore lint/a11y/useKeyWithClickEvents: the field keeps the focus, and answers to the keys
    <div
      id={id}
      role="option"
      aria-selected={isChosen}
      tabIndex={-1}
      onClick={onChoose}
      className={`flex min-w-0 cursor-pointer items-center gap-2 px-2 py-1.5 text-sm ${isChosen ? "bg-accent" : "hover:bg-muted"}`}
    >
      {children}
    </div>
  );
}
