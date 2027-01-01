import { type KeyboardEvent, type ReactNode, useId, useState } from "react";
import { api } from "../api/client";
import type { NoteSummary, Schema, SchemaProperty } from "../api/documents";
import { createOrFind } from "../notes/create";
import { useTexts } from "../preferences";
import { linkTo, titleInLink } from "../schema/fit";
import { rulesFor, typeProperty, typesOf } from "../schema/rules";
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

/** The types that a note which is only a title can have. The others require more. */
function typesToCreate(schema: Schema, to: Destination): string[] {
  if (!to) return [];
  const types = to.types.length > 0 ? to.types : typesOf(schema, to.kind).map(({ type }) => type);
  return types
    .filter((type) => rulesFor(schema, to.kind, type).requires.every((name) => name === typeProperty))
    .slice(0, mostTypes);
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
  ...field
}: OneFieldProps & {
  schema: Schema;
  to: Destination;
  /** There is surely a note with this title now. */
  onFound: (title: string) => void;
}) {
  const { value, isReadOnly, onChange } = field;
  const texts = useTexts();
  const shownName = useShownName();
  const id = useId();
  const [isOpen, setIsOpen] = useState(false);
  const [chosen, setChosen] = useState(-1);
  const [created, setCreated] = useState("");
  const [error, setError] = useState<unknown>(null);
  const text = shownText(value);
  const isLink = value === "" || titleInLink(value) !== "" || linkTo(text) !== text;
  const key = useSettled(isOpen && isLink ? text.trim() : null, pauseInTyping);
  const found = useAnswer(JSON.stringify(key), async (signal) =>
    key === null ? [] : findNotes(titleInLink(value) || key, to, signal),
  );
  const isShown = isOpen && !isReadOnly && isLink;
  const notes = isShown ? (found.answer ?? []) : [];
  const title = titleInLink(value);
  const isThere = notes.some((note) => note.title.toLowerCase() === title.toLowerCase());
  const canCreate = isShown && title !== "" && found.isCurrent && key === text.trim() && !isThere;
  const types = canCreate ? typesToCreate(schema, to) : [];
  const last = notes.length + types.length - 1;
  const position = Math.min(chosen, last);

  const close = () => {
    setIsOpen(false);
    setChosen(-1);
  };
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
  const onKeyDown = (event: KeyboardEvent) => {
    if (event.nativeEvent.isComposing) return;
    if (event.key === "ArrowDown") {
      setIsOpen(true);
      setChosen(Math.min(position + 1, last));
    } else if (event.key === "ArrowUp") setChosen(Math.max(position - 1, -1));
    else if (event.key === "Enter" && position >= 0) {
      const note = notes[position];
      if (note) choose(note);
      else void create(types[position - notes.length] ?? "");
    } else return;
    event.preventDefault();
  };
  // A window around the field closes at the end of Escape, which is meant for the list as long as it is open.
  const [isLeavingList, setIsLeavingList] = useState(false);
  const hasList = last >= 0;

  return (
    <div className="min-w-0 flex-1">
      <input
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
        onBlur={() => {
          close();
          field.onLeave?.();
        }}
        onChange={(event) => {
          onChange(event.target.value === "" ? "" : linkTo(event.target.value));
          setIsOpen(true);
          setChosen(-1);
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
      onMouseDown={(event) => event.preventDefault()}
      onClick={onChoose}
      className={`flex min-w-0 cursor-pointer items-center gap-2 px-2 py-1.5 text-sm ${isChosen ? "bg-accent" : "hover:bg-muted"}`}
    >
      {children}
    </div>
  );
}
