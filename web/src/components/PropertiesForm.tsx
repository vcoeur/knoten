import { ExternalLink, X } from "lucide-react";
import { type FormEvent, useId, useRef, useState } from "react";
import { named } from "../names";
import { isJson, type Property } from "../notes/content";
import { converted, jsonFor, type PropertyType, propertyTypes, textFor, typeOf } from "../notes/propertyTypes";
import { useTexts } from "../preferences";

const rowsAtOnce = 100;

/** The properties of a note, each with a field for its type. */
export function PropertiesForm({
  properties,
  onChange,
}: {
  properties: Property[];
  onChange: (properties: Property[]) => void;
}) {
  const texts = useTexts();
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
      {properties.length === 0 && <p className="text-sm text-muted-foreground">{texts.properties.none}</p>}
      <div className="space-y-2">
        {properties.slice(0, shown).map(([name, json]) => (
          <PropertyRow
            key={name}
            name={name}
            json={json}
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
          onChange={(event) => setName(event.target.value)}
          placeholder={texts.properties.name}
          aria-label={texts.properties.name}
          className="field flex-1"
        />
        <button type="submit" className="button button-plain" disabled={newName === "" || isTaken}>
          {texts.common.add}
        </button>
      </form>
      {isTaken && <Mistake text={texts.properties.exists} />}
    </section>
  );
}

const Mistake = ({ text }: { text: string }) => (
  <p role="alert" className="mt-1 text-xs text-destructive">
    {text}
  </p>
);

function PropertyRow({
  name,
  json,
  onChange,
  onRemove,
}: {
  name: string;
  json: string;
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
  const isAddress = type === "text" && /^https?:\/\/\S+$/i.test(text);

  return (
    <div>
      <div className="flex items-center gap-1">
        <label
          htmlFor={type === "list" ? undefined : id}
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
        <select
          value={type}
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
        <button type="button" className="button-icon" aria-label={texts.common.remove(name)} onClick={onRemove}>
          <X size={14} />
        </button>
      </div>
      {type === "boolean" ? (
        <select id={id} value={text} onChange={(event) => edit(event.target.value)} className="field w-full">
          {isWrong && <option value={text} />}
          <option value="true">{texts.common.yes}</option>
          <option value="false">{texts.common.no}</option>
        </select>
      ) : type === "json" ? (
        // A textarea changes only line ends, which mean nothing between the parts of JSON. In its texts they are escaped.
        <textarea
          id={id}
          value={text}
          onChange={(event) => edit(event.target.value)}
          aria-invalid={isWrong}
          spellCheck={false}
          rows={3}
          className="field block w-full font-mono"
        />
      ) : type === "list" ? (
        <ListField name={name} json={json} onChange={(json) => enter(json, "")} />
      ) : (
        <input
          id={id}
          type={type === "date" ? "date" : "text"}
          inputMode={type === "number" ? "decimal" : undefined}
          value={text}
          onChange={(event) => edit(event.target.value)}
          aria-invalid={isWrong}
          className="field block w-full"
        />
      )}
      {isWrong && <Mistake text={isJson(json) ? texts.properties.doesNotFit : texts.properties.unfinished} />}
    </div>
  );
}

function ListField({ name, json, onChange }: { name: string; json: string; onChange: (json: string) => void }) {
  const texts = useTexts();
  const parsed: unknown = JSON.parse(json);
  const items = Array.isArray(parsed) ? (parsed as string[]) : [];
  const change = (items: string[]) => onChange(JSON.stringify(items));
  return (
    <TextsField
      texts={items}
      onChange={change}
      label={(position) => texts.properties.item(name, position)}
      newLabel={texts.properties.newItem}
    />
  );
}

/** Several short texts, and an empty field after them that becomes one more as soon as something is typed there. */
export function TextsField({
  texts: items,
  onChange,
  label,
  newLabel,
}: {
  texts: string[];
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
