import { Pencil, X } from "lucide-react";
import { type FormEvent, useId, useMemo, useState } from "react";
import { api } from "../api/client";
import type { Problem, Schema, SchemaProperty } from "../api/documents";
import { named } from "../names";
import { fileInfo } from "../noteFiles";
import type { NoteLinks } from "../noteLinks";
import { isJson, type Property } from "../notes/content";
import { converted, jsonFor, type PropertyType, propertyTypes, textFor, typeOf } from "../notes/propertyTypes";
import { useTexts } from "../preferences";
import { readTextPieces } from "../propertyLinks";
import { jsonOf, textsIn } from "../schema/fit";
import { propertiesIn, propertyNamed, rulesFor, typeProperty } from "../schema/rules";
import { Failure, useIsShown } from "./basics";
import type { AskForNote } from "./LinkField";
import { useNoteAbove } from "./NewNoteWindow";
import { RowProblems } from "./Problems";
import { PropertyLinks, type Targets } from "./PropertyLinks";
import { Mistake, PlainField, TextsField } from "./TextsField";
import { sparingly, useLookup } from "./useLookup";
import { type AttachFile, OpenAddress, ValueField } from "./ValueField";

const rowsAtOnce = 100;
const noRules = { requires: [] as string[], suggests: [] as string[] };
const webAddress = /^https?:\/\/\S+$/i;

export type OpenLink = (target: { id: string } | { missingTitle: string }, newTab: boolean) => void;

/**
 * The properties of a note: first those that its type requires and suggests, also without a value, then the others. Those with links show
 * them first. With `isReadOnly`, all of them can still be read, so this must not be in a disabled fieldset, which would stop "Show more"
 * too.
 */
export function PropertiesForm({
  properties,
  schema,
  kind,
  type,
  problems,
  isReadOnly,
  onChange,
  links,
  openLink,
  attachFile,
}: {
  properties: Property[];
  /** Null if it could not be read. Each property then has the field for any value. */
  schema: Schema | null;
  kind: string;
  /** The type, for which the page has a field elsewhere, or null if the value is no type. */
  type: string | null;
  problems: Problem[];
  isReadOnly: boolean;
  onChange: (properties: Property[]) => void;
  links: NoteLinks;
  openLink: OpenLink;
  attachFile: AttachFile;
}) {
  const texts = useTexts();
  const id = useId();
  const { targets, error } = useTargets(links, openLink);
  const { above, askForNote } = useNoteAbove();
  const [name, setName] = useState("");
  const [shown, setShown] = useState(rowsAtOnce);
  const values = new Map(properties);
  const { requires, suggests } = schema ? rulesFor(schema, kind, type ?? "") : noRules;
  const isForField = (name: string) => name !== typeProperty || type === null;
  const ofType = [...requires, ...suggests].filter((name) => isForField(name) && (!isReadOnly || values.has(name)));
  const others = properties.map(([name]) => name).filter((name) => isForField(name) && !ofType.includes(name));
  const rows = [...ofType, ...others];
  const newName = name.trim();
  const isTaken = rows.includes(newName) || values.has(newName);
  const known = schema ? propertiesIn(schema).flatMap(([name]) => (rows.includes(name) ? [] : [name])) : [];

  const set = (name: string, json: string) =>
    onChange(
      values.has(name)
        ? properties.map((one) => (one[0] === name ? [name, json] : one))
        : [...properties, [name, json]],
    );
  const remove = (name: string) => onChange(properties.filter(([other]) => other !== name));

  const add = (event: FormEvent) => {
    event.preventDefault();
    if (newName === "" || isTaken) return;
    onChange([...properties, [newName, '""']]);
    setShown(Math.max(shown, rows.length + 1));
    setName("");
  };

  return (
    <section>
      <h2 className="heading-small">{texts.properties.title}</h2>
      {error !== null && <Failure error={error} />}
      {rows.length === 0 && <p className="text-sm text-muted-foreground">{texts.properties.none}</p>}
      <div className="space-y-2">
        {rows.slice(0, shown).map((name) => {
          const json = values.get(name) ?? null;
          const rule = schema ? propertyNamed(schema, name) : undefined;
          const shownValues = rule ? textsIn(rule, json) : null;
          const isOfType = ofType.includes(name);
          const common = {
            name,
            isReadOnly,
            targets,
            problems: problems.filter(({ property }) => property === name),
          };
          if (schema && rule && shownValues) {
            const change = (values: string[]) => {
              const next = jsonOf(rule, values);
              // An empty field of the type stays by itself. Another property would take its row with it.
              if (next === null && isOfType) remove(name);
              else set(name, next ?? '""');
            };
            return (
              <RuledRow
                key={name}
                {...common}
                rule={rule}
                schema={schema}
                values={shownValues}
                isRequired={requires.includes(name)}
                askForNote={askForNote}
                attachFile={attachFile}
                onChange={change}
                onRemove={isOfType ? null : () => remove(name)}
              />
            );
          }
          return (
            <PropertyRow
              key={name}
              {...common}
              json={json ?? '""'}
              schema={schema}
              onChange={(json) => set(name, json)}
              onRemove={() => remove(name)}
            />
          );
        })}
      </div>
      {rows.length > shown && (
        <button type="button" className="button button-plain mt-2" onClick={() => setShown(shown + rowsAtOnce)}>
          {texts.common.more}
        </button>
      )}
      <form onSubmit={add} className="mt-2 flex gap-1">
        <input
          type="text"
          value={name}
          disabled={isReadOnly}
          onChange={(event) => setName(event.target.value)}
          placeholder={texts.properties.name}
          aria-label={texts.properties.name}
          list={`${id}-known`}
          autoComplete="off"
          className="field flex-1"
        />
        <datalist id={`${id}-known`}>
          {known.map((name) => (
            <option key={name} value={name} />
          ))}
        </datalist>
        <button type="submit" className="button button-plain" disabled={isReadOnly || newName === "" || isTaken}>
          {texts.common.add}
        </button>
      </form>
      {isTaken && <Mistake text={texts.properties.exists} />}
      {above}
    </section>
  );
}

function useTargets(links: NoteLinks, openLink: OpenLink): { targets: Targets; error: unknown } {
  const [error, setError] = useState<unknown>(null);
  const isShown = useIsShown();
  const askForNote = useMemo(() => {
    const askServer = sparingly(api.resolve);
    return (title: string, mustAsk?: boolean) => links.resolve(title, mustAsk, askServer);
  }, [links]);
  const notes = useLookup(askForNote);
  const files = useLookup(useMemo(() => sparingly(fileInfo), []));
  const targets = useMemo(() => {
    const follow = async (title: string) => {
      setError(null);
      try {
        const note = await notes.lookup.refresh(title);
        if (isShown.current) openLink(note ? { id: note.id } : { missingTitle: title }, false);
      } catch (failure) {
        setError(failure);
      }
    };
    return { notes, files, follow };
  }, [notes, files, openLink, isShown]);
  return { targets, error };
}

/** The texts in which links are looked for. A web address has a button of its own. */
function textsWithLinks(type: PropertyType, json: string): string[] {
  if (type !== "text" && type !== "list") return [];
  const value: unknown = JSON.parse(json);
  return Array.isArray(value) ? value : typeof value === "string" && !webAddress.test(value) ? [value] : [];
}

/** Shows texts with their links until the user wants to change them. */
function useLinkLines(withLinks: string[], isReadOnly: boolean) {
  const lines = useMemo(() => withLinks.filter((text) => text.trim() !== "").map(readTextPieces), [withLinks]);
  const hasLinks = lines.some((line) => line.some((piece) => piece.kind !== "text"));
  // Only the pencil goes back to the links, so nothing changes under the cursor when a link is typed or comes from elsewhere.
  const [isOpen, setIsOpen] = useState(false);
  return { lines, hasLinks, showsLinks: hasLinks && (!isOpen || isReadOnly), isOpen, setIsOpen };
}

function EditButton({
  name,
  isOpen,
  isReadOnly,
  onClick,
}: {
  name: string;
  isOpen: boolean;
  isReadOnly: boolean;
  onClick: () => void;
}) {
  const texts = useTexts();
  return (
    <button
      type="button"
      className="button-icon"
      title={texts.properties.edit}
      aria-label={`${texts.properties.edit}: ${named(name)}`}
      aria-pressed={isOpen}
      disabled={isReadOnly}
      onClick={onClick}
    >
      <Pencil size={14} />
    </button>
  );
}

const noTexts: string[] = [];

/** A property that the schema knows, with the fields of its form. */
function RuledRow({
  name,
  rule,
  schema,
  values,
  isRequired,
  isReadOnly,
  targets,
  problems,
  askForNote,
  attachFile,
  onChange,
  onRemove,
}: {
  name: string;
  rule: SchemaProperty;
  schema: Schema;
  values: string[];
  isRequired: boolean;
  isReadOnly: boolean;
  targets: Targets;
  problems: Problem[];
  askForNote: AskForNote;
  attachFile: AttachFile;
  onChange: (values: string[]) => void;
  /** Null for a row that stays when the property is gone. */
  onRemove: (() => void) | null;
}) {
  const texts = useTexts();
  const id = useId();
  const canHaveLinks = rule.form === "text" || rule.form === "link";
  const { lines, hasLinks, showsLinks, isOpen, setIsOpen } = useLinkLines(canHaveLinks ? values : noTexts, isReadOnly);
  const isOneField = !rule.several && rule.form !== "file" && !showsLinks;
  return (
    <div>
      <div className="flex min-h-6 items-center gap-1">
        <label htmlFor={isOneField ? id : undefined} className="min-w-0 flex-1 truncate font-mono text-xs" title={name}>
          <bdi>{name}</bdi>
          {isRequired && <span className="ml-2 font-sans text-muted-foreground">{texts.properties.required}</span>}
        </label>
        {hasLinks && (
          <EditButton name={name} isOpen={!showsLinks} isReadOnly={isReadOnly} onClick={() => setIsOpen(!isOpen)} />
        )}
        {onRemove && (
          <button
            type="button"
            className="button-icon"
            aria-label={texts.common.remove(name)}
            disabled={isReadOnly}
            onClick={onRemove}
          >
            <X size={14} />
          </button>
        )}
      </div>
      {showsLinks ? (
        <PropertyLinks name={name} lines={lines} targets={targets} />
      ) : (
        // biome-ignore lint/a11y/noStaticElementInteractions: it only notes that one of the fields in it is in use
        <div onFocus={() => setIsOpen(true)}>
          <ValueField
            id={id}
            name={name}
            rule={rule}
            schema={schema}
            values={values}
            isReadOnly={isReadOnly}
            isInvalid={problems.length > 0}
            describedBy={problems.length > 0 ? `${id}-problems` : undefined}
            onChange={onChange}
            onFound={(title) => void targets.notes.lookup.refresh(title).catch(() => {})}
            askForNote={askForNote}
            attachFile={attachFile}
          />
        </div>
      )}
      <RowProblems id={`${id}-problems`} problems={problems} schema={schema} />
    </div>
  );
}

/** A property that the schema does not know, or with a value that the fields of its form would change. */
function PropertyRow({
  name,
  json,
  schema,
  isReadOnly,
  targets,
  problems,
  onChange,
  onRemove,
}: {
  name: string;
  json: string;
  schema: Schema | null;
  isReadOnly: boolean;
  targets: Targets;
  problems: Problem[];
  onChange: (json: string) => void;
  onRemove: () => void;
}) {
  const texts = useTexts();
  const id = useId();
  // The field starts again when the value comes from elsewhere. `typed` is what the user has entered or found here: every other
  // type is made from it, so that going through the types changes nothing for good.
  const read = (json: string) => ({ json, typed: json, type: typeOf(json), text: textFor(typeOf(json), json) });
  const [field, setField] = useState(() => read(json));
  if (field.json !== json) setField(read(json));
  const { type, text } = field;

  const write = (next: typeof field) => {
    setField(next);
    if (next.json !== json) onChange(next.json);
  };
  const enter = (json: string, text: string) => write({ json, typed: json, type, text });
  const edit = (text: string) => {
    const value = jsonFor(type, text);
    // A text that is no value yet, such as "1.", goes to the note as it is, where it is kept and stops the saving.
    if (value === null && isJson(text)) write(read(text));
    else enter(value ?? text, text);
  };
  const chooseType = (type: PropertyType) => {
    const { typed } = field;
    const json = converted(typed, type) ?? typed;
    write({ json, typed, type, text: textFor(type, json) });
  };
  const isWrong = type !== "list" && jsonFor(type, text) === null;
  const isAddress = type === "text" && webAddress.test(text);
  const checked = {
    isInvalid: isWrong || problems.length > 0,
    describedBy: problems.length > 0 ? `${id}-problems` : undefined,
  };
  const withLinks = useMemo(() => textsWithLinks(type, field.json), [type, field.json]);
  const { lines, hasLinks, showsLinks, isOpen, setIsOpen } = useLinkLines(withLinks, isReadOnly);

  return (
    <div>
      <div className="flex items-center gap-1">
        <label
          htmlFor={type === "list" || showsLinks ? undefined : id}
          className="min-w-0 flex-1 truncate font-mono text-xs"
          title={name}
        >
          <bdi>{name}</bdi>
        </label>
        {isAddress && <OpenAddress name={name} address={text} />}
        {hasLinks && (
          <EditButton name={name} isOpen={!showsLinks} isReadOnly={isReadOnly} onClick={() => setIsOpen(!isOpen)} />
        )}
        <select
          value={type}
          disabled={isReadOnly}
          onChange={(event) => chooseType(event.target.value as PropertyType)}
          aria-label={`${texts.properties.type}: ${named(name)}`}
          className="cursor-pointer rounded bg-transparent text-xs text-muted-foreground"
        >
          {propertyTypes.map((type) => (
            <option key={type} value={type}>
              {texts.properties.types[type]}
            </option>
          ))}
        </select>
        <button
          type="button"
          className="button-icon"
          aria-label={texts.common.remove(name)}
          disabled={isReadOnly}
          onClick={onRemove}
        >
          <X size={14} />
        </button>
      </div>
      {showsLinks ? (
        <PropertyLinks name={name} lines={lines} targets={targets} />
      ) : (
        // biome-ignore lint/a11y/noStaticElementInteractions: it only notes that one of the fields in it is in use
        <div onFocus={() => setIsOpen(true)}>
          {type === "boolean" ? (
            <select
              id={id}
              value={text}
              disabled={isReadOnly}
              onChange={(event) => edit(event.target.value)}
              aria-invalid={checked.isInvalid}
              aria-describedby={checked.describedBy}
              className="field w-full"
            >
              {isWrong && <option value={text} />}
              <option value="true">{texts.common.yes}</option>
              <option value="false">{texts.common.no}</option>
            </select>
          ) : type === "json" ? (
            // A textarea changes only line ends, which mean nothing between the parts of JSON. In its texts they are escaped.
            <textarea
              id={id}
              value={text}
              disabled={isReadOnly}
              onChange={(event) => edit(event.target.value)}
              aria-invalid={checked.isInvalid}
              aria-describedby={checked.describedBy}
              spellCheck={false}
              rows={3}
              className="field block w-full font-mono"
            />
          ) : type === "list" ? (
            <ListField
              name={name}
              json={json}
              isReadOnly={isReadOnly}
              {...checked}
              onChange={(json) => enter(json, "")}
            />
          ) : (
            <input
              id={id}
              type={type === "date" ? "date" : "text"}
              inputMode={type === "number" ? "decimal" : undefined}
              value={text}
              disabled={isReadOnly}
              onChange={(event) => edit(event.target.value)}
              aria-invalid={checked.isInvalid}
              aria-describedby={checked.describedBy}
              className="field block w-full"
            />
          )}
        </div>
      )}
      {isWrong && <Mistake text={isJson(json) ? texts.properties.doesNotFit : texts.properties.unfinished} />}
      <RowProblems id={`${id}-problems`} problems={problems} schema={schema} />
    </div>
  );
}

function ListField({
  name,
  json,
  isReadOnly,
  isInvalid,
  describedBy,
  onChange,
}: {
  name: string;
  json: string;
  isReadOnly: boolean;
  isInvalid: boolean;
  describedBy: string | undefined;
  onChange: (json: string) => void;
}) {
  const texts = useTexts();
  const parsed: unknown = JSON.parse(json);
  const items = Array.isArray(parsed) ? (parsed as string[]) : [];
  const change = (items: string[]) => onChange(JSON.stringify(items));
  return (
    <TextsField
      texts={items}
      isReadOnly={isReadOnly}
      onChange={change}
      label={(position) => texts.properties.item(name, position)}
      newLabel={texts.properties.newItem}
      field={(props) => <PlainField {...props} isInvalid={isInvalid} describedBy={describedBy} />}
    />
  );
}
