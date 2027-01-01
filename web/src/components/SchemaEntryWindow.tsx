import { X } from "lucide-react";
import { type FormEvent, type ReactNode, useId, useRef, useState } from "react";
import { ApiError, api } from "../api/client";
import type { Schema } from "../api/documents";
import { useTexts } from "../preferences";
import { entryAsText } from "../schema/describe";
import { isSameSchema } from "../schema/rules";
import { isIn, removeEntry, type SavingResult, saveEntry, type WantedEntry } from "../schema/saveEntry";
import { readSchema } from "../schema/useSchema";
import { ConfirmButton, Dialog, useFocusBack, useFocusKept, useIsShown } from "./basics";
import { TextDifferences } from "./Differences";
import { Name, Sentence, useShownName } from "./Name";
import { canBeSaved, type Preview, SchemaFailure, SchemaPreview, useSchemaPreview } from "./SchemaPreview";
import { useWaiting } from "./Waiting";

/** A schema, and what the entry is called in it. */
export interface Place {
  schema: Schema;
  name: string | null;
}

export interface EntryActions {
  /** The change is saved. The window can be closed by then. */
  onDone: (what: "saved" | "removed", name: string) => void;
  onClose: () => void;
}

const isConflict = (error: unknown) => error instanceof ApiError && error.kind === "conflict";

/**
 * Saves one type or one property. What the user enters stays if someone else has changed the schema: it is then a change of that one.
 *
 * @param start is what the user has opened.
 */
export function useSchemaEntry(
  start: Place,
  { entry, newName, change }: Omit<WantedEntry, "name">,
  { onDone, onClose }: EntryActions,
): EntryState {
  const [place, setPlace] = useState(start);
  const [before, setBefore] = useState<Place | null>(null);
  const [failure, setFailure] = useState<unknown>(null);
  const [savedName, setSavedName] = useState<string | null>(null);
  const { isWaiting, run } = useWaiting();
  const isShown = useIsShown();
  const texts = useTexts();
  const { schema, name } = place;
  const isTaken = newName !== name && isIn(schema, entry, newName);
  const isNamed = newName !== "" && !isTaken;
  const next = isNamed ? change(schema, name) : schema;
  const isChanged = !isSameSchema(schema, next);
  const describe = (at: Place) => (at.name === null ? "" : entryAsText(texts, at.schema, { entry, name: at.name }));
  /** The user goes on with the schema of now, and is told if someone else has changed this entry. */
  const goOnWith = (now: Place, mustTell = false) => {
    if (mustTell || describe(now) !== describe(place)) setBefore(before ?? place);
    setPlace(now);
  };
  const preview = useSchemaPreview(isChanged ? next : null, schema.revision, (now) =>
    goOnWith({ schema: now, name: name !== null && isIn(now, entry, name) ? name : null }),
  );
  /** What is read here also reaches the page behind, which the user can see again without having saved everything. */
  const server = { ...api, schema: () => readSchema() };

  const finish = (what: "saved" | "removed", result: SavingResult) => {
    if (result.failure === null) {
      onDone(what, what === "removed" ? (name ?? "") : newName);
      if (isShown.current) onClose(); // Else another window or another page can be there by now.
      return;
    }
    if (name !== null && name !== newName && result.name === newName) setSavedName(newName);
    if (!isConflict(result.failure)) setFailure(result.failure);
    goOnWith({ schema: result.schema, name: result.name }, isConflict(result.failure));
  };
  return {
    place,
    isTaken,
    isWaiting,
    failure,
    preview,
    canSave: isNamed && (isChanged || newName !== name) && canBeSaved(preview) && !isWaiting,
    isRenamed: name !== null && isNamed && newName !== name,
    savedName,
    change: before && {
      isGone: before.name !== null && name === null,
      before: describe(before),
      now: describe(place),
    },
    save: () =>
      run(async () => {
        setFailure(null);
        finish("saved", await saveEntry(server, schema, { entry, name, newName, change }));
      }),
    remove: (without) =>
      run(async () => {
        if (name === null) return;
        setFailure(null);
        finish("removed", await removeEntry(server, schema, entry, name, without));
      }),
    forgetChange: () => setBefore(null),
  };
}

export interface EntryState {
  /** The schema that a save starts from now. */
  place: Place;
  isTaken: boolean;
  isWaiting: boolean;
  failure: unknown;
  preview: Preview;
  canSave: boolean;
  isRenamed: boolean;
  /** The new name, if it was saved and the rest was not. */
  savedName: string | null;
  /** What someone else did with the entry since the user opened it, as texts to compare. */
  change: { isGone: boolean; before: string; now: string } | null;
  save: () => Promise<void>;
  remove: (without: (schema: Schema) => Schema) => Promise<void>;
  forgetChange: () => void;
}

/** The window around the fields of a type or a property. */
export function SchemaEntryWindow({
  label,
  description,
  state,
  isEdited,
  removal,
  onTakeTheirs,
  onClose,
  children,
}: {
  /** The name of the entry, or what a new one is. */
  label: ReactNode;
  description: string;
  state: EntryState;
  /** The user has entered something. */
  isEdited: boolean;
  removal: { label: string; note?: string | undefined; without: (schema: Schema) => Schema } | null;
  onTakeTheirs: (place: Place) => void;
  onClose: () => void;
  children: ReactNode;
}) {
  const texts = useTexts();
  const shownName = useShownName();
  const buttons = useRef<HTMLDivElement>(null);
  const keepFocus = useFocusKept(buttons);
  const { place, change, failure, preview, isWaiting, savedName } = state;
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (state.canSave) void keepFocus(state.save);
  };
  const takeTheirs = () => {
    onTakeTheirs(place);
    state.forgetChange();
  };
  return (
    <Dialog
      label={place.name === null ? description : `${shownName(place.name)}, ${description}`}
      onClose={onClose}
      isEdited={isEdited}
      className="max-w-xl p-5"
    >
      <form onSubmit={submit} className="space-y-3">
        <h2 className="flex min-w-0 flex-wrap items-baseline gap-x-2 font-semibold">
          {label} <span className="text-sm font-normal text-muted-foreground">{description}</span>
        </h2>
        {(change || savedName !== null) && (
          <div role="alert" className="notice space-y-2">
            {change && <p>{texts.schema.changed}</p>}
            <p>
              {savedName === null ? (
                texts.schema.notSavedYet
              ) : (
                <Sentence text={texts.schema.nameSaved} name={savedName} />
              )}
            </p>
            {change?.isGone && <p>{texts.schema.entryGone}</p>}
            {change && !change.isGone && change.before !== change.now && (
              <>
                <p>{texts.schema.entryChanged}</p>
                <TextDifferences before={change.before} after={change.now} />
                <button type="button" className="button button-plain" onClick={takeTheirs}>
                  {texts.schema.takeTheirs}
                </button>
              </>
            )}
          </div>
        )}
        <fieldset disabled={isWaiting} className="min-w-0 space-y-3">
          {children}
        </fieldset>
        {state.isRenamed && <p className="text-sm text-muted-foreground">{texts.schema.renames}</p>}
        <SchemaPreview preview={preview} />
        {failure !== null && <SchemaFailure error={failure} />}
        {isWaiting && <p role="status">{texts.saving.waiting}</p>}
        <div ref={buttons} tabIndex={-1} className="flex flex-wrap items-center gap-2 outline-none">
          {removal && place.name !== null && (
            <ConfirmButton
              label={removal.label}
              question={
                <>
                  {texts.schema.removeQuestion} {removal.note}
                </>
              }
              disabled={isWaiting}
              onConfirm={() => state.remove(removal.without)}
            />
          )}
          <span className="flex-1" />
          <button type="button" className="button button-plain" onClick={onClose}>
            {texts.common.cancel}
          </button>
          <button type="submit" className="button button-main" disabled={!state.canSave}>
            {texts.note.save}
          </button>
        </div>
      </form>
    </Dialog>
  );
}

/** One line of the window, with its name at the left where there is room. */
export function EntryField({ label, id, children }: { label: string; id?: string; children: ReactNode }) {
  const nameStyle = "text-sm text-muted-foreground sm:w-24 sm:shrink-0";
  return (
    <div className="flex flex-col gap-x-3 gap-y-1 sm:flex-row sm:items-baseline">
      {id ? (
        <label htmlFor={id} className={nameStyle}>
          {label}
        </label>
      ) : (
        <span className={nameStyle}>{label}</span>
      )}
      <div className="min-w-0 flex-1">{children}</div>
    </div>
  );
}

export function NameField({
  name,
  isTaken,
  onChange,
}: {
  name: string;
  isTaken: boolean;
  onChange: (name: string) => void;
}) {
  const texts = useTexts();
  const id = useId();
  const problem = `${id}-problem`;
  return (
    <EntryField label={texts.schema.name} id={id}>
      <input
        id={id}
        // biome-ignore lint/a11y/noAutofocus: the user has just opened this window
        autoFocus
        type="text"
        autoComplete="off"
        spellCheck={false}
        value={name}
        aria-invalid={isTaken}
        aria-describedby={isTaken ? problem : undefined}
        onChange={(event) => onChange(event.target.value)}
        className="field w-full"
      />
      {isTaken && (
        <p id={problem} role="alert" className="mt-1 text-xs text-destructive">
          {texts.schema.nameTaken}
        </p>
      )}
    </EntryField>
  );
}

const pillStyles = {
  strong: "border-blue-200 bg-blue-50 text-blue-700 dark:border-blue-400/20 dark:bg-blue-400/10 dark:text-blue-300",
  plain: "text-muted-foreground",
};

export const pill = (isStrong: boolean) =>
  `inline-flex max-w-full items-center rounded-full border px-2 py-0.5 font-mono text-xs ${pillStyles[isStrong ? "strong" : "plain"]}`;

/**
 * Chosen names, each with a button that takes it away, and a list of the others to add one. What is chosen in that list but not added is
 * `wanted`: whoever saves the names must count it, because the user sees it there.
 */
export function NameChoice({
  label,
  chosen,
  others,
  isStrong = false,
  wanted,
  onWant,
  onChange,
}: {
  label: string;
  chosen: string[];
  others: string[];
  isStrong?: boolean;
  wanted: string;
  onWant: (name: string) => void;
  onChange: (chosen: string[]) => void;
}) {
  const texts = useTexts();
  const shownName = useShownName();
  const next = others.includes(wanted) ? wanted : "";
  const list = useRef<HTMLSelectElement>(null);
  const group = useRef<HTMLFieldSetElement>(null);
  const giveFocusBack = useFocusBack();
  return (
    <fieldset ref={group} tabIndex={-1} className="flex min-w-0 flex-wrap items-center gap-1.5 outline-none">
      <legend className="sr-only">{label}</legend>
      {chosen.map((name) => (
        <span key={name} className={pill(isStrong)}>
          <Name name={name} className="truncate" />
          <button
            type="button"
            aria-label={texts.common.remove(name)}
            onClick={() => onChange(chosen.filter((other) => other !== name))}
            className="-mr-1 ml-1 cursor-pointer rounded-full p-1 outline-none hover:bg-foreground/10 focus-visible:ring-2 focus-visible:ring-blue-500"
          >
            <X size={12} />
          </button>
        </span>
      ))}
      {others.length > 0 && (
        <span className="inline-flex min-w-0 items-center gap-1">
          <select
            ref={list}
            value={next}
            aria-label={texts.schema.addTo(label)}
            onChange={(event) => onWant(event.target.value)}
            className="field max-w-44"
          >
            <option value="">{texts.note.choose}</option>
            {others.map((name) => (
              <option key={name} value={name}>
                {shownName(name)}
              </option>
            ))}
          </select>
          <button
            type="button"
            className="button button-plain"
            disabled={next === ""}
            onClick={() => {
              onChange([...chosen, next]);
              onWant("");
              giveFocusBack(list, group); // The list goes away with its last name.
            }}
          >
            {texts.common.add}
          </button>
        </span>
      )}
    </fieldset>
  );
}
