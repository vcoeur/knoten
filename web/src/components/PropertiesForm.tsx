import { ExternalLink, Pencil, X } from "lucide-react";
import { type FormEvent, useId, useMemo, useRef, useState } from "react";
import { api } from "../api/client";
import { named } from "../names";
import { fileInfo } from "../noteFiles";
import type { NoteLinks } from "../noteLinks";
import { isJson, type Property } from "../notes/content";
import { converted, jsonFor, type PropertyType, propertyTypes, textFor, typeOf } from "../notes/propertyTypes";
import { useTexts } from "../preferences";
import { readTextPieces } from "../propertyLinks";
import { Failure, useIsShown } from "./basics";
import { PropertyLinks, type Targets } from "./PropertyLinks";
import { sparingly, useLookup } from "./useLookup";

const rowsAtOnce = 100;
const webAddress = /^https?:\/\/\S+$/i;

export type OpenLink = (target: { id: string } | { missingTitle: string }, newTab: boolean) => void;

/**
 * The properties of a note, each with a field for its type. Those with links show them first. With `isReadOnly`, all of them can still be
 * read, so this must not be in a disabled fieldset, which would stop "Show more" too.
 */
export function PropertiesForm({
  properties,
  isReadOnly,
  onChange,
  links,
  openLink,
}: {
  properties: Property[];
  isReadOnly: boolean;
  onChange: (properties: Property[]) => void;
  links: NoteLinks;
  openLink: OpenLink;
}) {
  const texts = useTexts();
  const { targets, error } = useTargets(links, openLink);
  const [name, setName] = useState("");
  const [shown, setShown] = useState(rowsAtOnce);
  const newName = name.trim();
  const isTaken = properties.some(([other]) => other === newName);

  const add = (event: FormEvent) => {
    event.preventDefault();
    if (newName === "" || isTaken) return;
    onChange([...properties, [newName, '""']]);
    setShown(Math.max(shown, properties.length + 1));
    setName("");
  };

  return (
    <section>
      <h2 className="heading-small">{texts.properties.title}</h2>
      {error !== null && <Failure error={error} />}
      {properties.length === 0 && <p className="text-sm text-muted-foreground">{texts.properties.none}</p>}
      <div className="space-y-2">
        {properties.slice(0, shown).map(([name, json]) => (
          <PropertyRow
            key={name}
            name={name}
            json={json}
            isReadOnly={isReadOnly}
            targets={targets}
            onChange={(json) => onChange(properties.map((other) => (other[0] === name ? [name, json] : other)))}
            onRemove={() => onChange(properties.filter(([other]) => other !== name))}
          />
        ))}
      </div>
      {properties.length > shown && (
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
          className="field flex-1"
        />
        <button type="submit" className="button button-plain" disabled={isReadOnly || newName === "" || isTaken}>
          {texts.common.add}
        </button>
      </form>
      {isTaken && <Mistake text={texts.properties.exists} />}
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

const Mistake = ({ text }: { text: string }) => (
  <p role="alert" className="mt-1 text-xs text-destructive">
    {text}
  </p>
);

/** The texts in which links are looked for. A web address has a button of its own. */
function textsWithLinks(type: PropertyType, json: string): string[] {
  if (type !== "text" && type !== "list") return [];
  const value: unknown = JSON.parse(json);
  return Array.isArray(value) ? value : typeof value === "string" && !webAddress.test(value) ? [value] : [];
}

function PropertyRow({
  name,
  json,
  isReadOnly,
  targets,
  onChange,
  onRemove,
}: {
  name: string;
  json: string;
  isReadOnly: boolean;
  targets: Targets;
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
  const lines = useMemo(
    () =>
      textsWithLinks(type, field.json)
        .filter((text) => text.trim() !== "")
        .map(readTextPieces),
    [type, field.json],
  );
  const hasLinks = lines.some((line) => line.some((piece) => piece.kind !== "text"));
  // Only the pencil goes back to the links, so nothing changes under the cursor when a link is typed or comes from elsewhere.
  const [isOpen, setIsOpen] = useState(false);
  const showsLinks = hasLinks && (!isOpen || isReadOnly);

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
        {isAddress && (
          <a
            href={text}
            target="_blank"
            rel="noopener noreferrer"
            title={texts.properties.openAddress}
            aria-label={`${texts.properties.openAddress}: ${named(name)}`}
            className="button-icon"
          >
            <ExternalLink size={14} />
          </a>
        )}
        {hasLinks && (
          <button
            type="button"
            className="button-icon"
            title={texts.properties.edit}
            aria-label={`${texts.properties.edit}: ${named(name)}`}
            aria-pressed={!showsLinks}
            disabled={isReadOnly}
            onClick={() => setIsOpen(!isOpen)}
          >
            <Pencil size={14} />
          </button>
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
              aria-invalid={isWrong}
              spellCheck={false}
              rows={3}
              className="field block w-full font-mono"
            />
          ) : type === "list" ? (
            <ListField name={name} json={json} isReadOnly={isReadOnly} onChange={(json) => enter(json, "")} />
          ) : (
            <input
              id={id}
              type={type === "date" ? "date" : "text"}
              inputMode={type === "number" ? "decimal" : undefined}
              value={text}
              disabled={isReadOnly}
              onChange={(event) => edit(event.target.value)}
              aria-invalid={isWrong}
              className="field block w-full"
            />
          )}
        </div>
      )}
      {isWrong && <Mistake text={isJson(json) ? texts.properties.doesNotFit : texts.properties.unfinished} />}
    </div>
  );
}

function ListField({
  name,
  json,
  isReadOnly,
  onChange,
}: {
  name: string;
  json: string;
  isReadOnly: boolean;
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
    />
  );
}

/** Several short texts, and an empty field after them that becomes one more as soon as something is typed there. */
export function TextsField({
  texts: items,
  isReadOnly,
  onChange,
  label,
  newLabel,
}: {
  texts: string[];
  isReadOnly: boolean;
  onChange: (texts: string[]) => void;
  label: (position: number) => string;
  newLabel: string;
}) {
  const texts = useTexts();
  const [shown, setShown] = useState(rowsAtOnce);
  const areAllShown = items.length <= shown;
  const edited = useRef(-1);

  const edit = (position: number, text: string) => {
    edited.current = position;
    setShown(Math.max(shown, position + 1));
    onChange(position < items.length ? items.with(position, text) : [...items, text]);
  };
  // An entry that the user has emptied is gone. One that was empty before stays.
  const leave = (position: number) => {
    if (edited.current === position && items[position]?.trim() === "") onChange(items.toSpliced(position, 1));
    edited.current = -1;
  };

  return (
    <div className="space-y-1">
      {[...items.slice(0, shown), ...(areAllShown ? [""] : [])].map((item, position) => {
        const isNew = position === items.length;
        const name = isNew ? newLabel : label(position + 1);
        return (
          // biome-ignore lint/suspicious/noArrayIndexKey: two entries can be equal, and the fields hold no state
          <div key={position} className="flex gap-1">
            <input
              type="text"
              value={item}
              disabled={isReadOnly}
              onChange={(event) => edit(position, event.target.value)}
              onBlur={() => leave(position)}
              placeholder={isNew ? newLabel : undefined}
              aria-label={name}
              className="field flex-1"
            />
            {!isNew && (
              <button
                type="button"
                className="button-icon"
                aria-label={texts.common.remove(name)}
                disabled={isReadOnly}
                onClick={() => onChange(items.toSpliced(position, 1))}
              >
                <X size={14} />
              </button>
            )}
          </div>
        );
      })}
      {!areAllShown && (
        <button type="button" className="button button-plain" onClick={() => setShown(shown + rowsAtOnce)}>
          {texts.common.more}
        </button>
      )}
    </div>
  );
}
