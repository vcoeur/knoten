import { useId, useRef, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router";
import { ApiError, api } from "../api/client";
import type { Schema, SchemaProperty, SchemaType } from "../api/documents";
import { Failure, Loading, useFocusBack, usePageTitle } from "../components/basics";
import { coloursOf } from "../components/kinds";
import { Name, Sentence, useShownName } from "../components/Name";
import { useDestination } from "../components/Problems";
import { PropertyWindow } from "../components/PropertyWindow";
import { type EntryDone, pill } from "../components/SchemaEntryWindow";
import { SchemaFailure } from "../components/SchemaPreview";
import { TypeWindow } from "../components/TypeWindow";
import { useWaiting } from "../components/Waiting";
import { useTexts } from "../preferences";
import { formText } from "../schema/describe";
import { propertiesIn, propertyNamed, typeNamed, typesOf, typesWith } from "../schema/rules";
import { useSchema } from "../schema/useSchema";

/** What the address opens: an entry by its name, or a new one without a name. */
function openedBy(parameters: URLSearchParams): { entry: "type" | "property"; name: string | null } | null {
  for (const entry of ["type", "property"] as const) {
    const name = parameters.get(entry);
    if (name !== null) return { entry, name };
    if (parameters.get("new") === entry) return { entry, name: null };
  }
  return null;
}

const addressOf = (entry: "type" | "property", name: string) => `?${new URLSearchParams({ [entry]: name })}`;

/** The types and properties that the user has defined. What is open is in the address, so that other pages can lead to it. */
export function SchemaPage() {
  const texts = useTexts();
  const navigate = useNavigate();
  const [parameters] = useSearchParams();
  const heading = useRef<HTMLHeadingElement>(null);
  const giveFocusBack = useFocusBack();
  const [done, setDone] = useState<{ what: "saved" | "removed"; name: string } | null>(null);
  const { answer, schema, error, askAgain } = useSchema();
  usePageTitle(texts.schema.title);
  const opened = openedBy(parameters);
  const close = () => navigate("/schema", { replace: true });
  const finish: EntryDone = (what, name) => {
    setDone({ what, name });
    close();
    askAgain();
    giveFocusBack(heading);
  };

  return (
    <div className="mx-auto max-w-4xl">
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <div className="min-w-0 flex-1 basis-60">
          <h1 ref={heading} tabIndex={-1} className="text-lg font-semibold outline-none">
            {texts.schema.title}
          </h1>
          <p className="text-sm text-muted-foreground">{texts.schema.help}</p>
        </div>
        <Link to="/problems" className="button button-plain">
          {texts.problems.title}
        </Link>
        <Link to="/schema/history" className="button button-plain">
          {texts.schema.history}
        </Link>
        <Link to="?new=property" className="button button-plain">
          {texts.schema.newProperty}
        </Link>
        <Link to="?new=type" className="button button-main">
          {texts.schema.newType}
        </Link>
      </div>
      <p role="status" className="text-sm break-words">
        {done && (
          <span className="mb-3 block">
            <Sentence text={texts.schema[done.what]} name={done.name} />
          </span>
        )}
      </p>
      {error !== null && <Failure error={error} onRetry={askAgain} />}
      {/* Only with a fresh schema: a window that starts from an old one would be refused when it is saved. */}
      {schema && answer && opened && (
        <OpenedEntry
          key={`${opened.entry} ${opened.name}`}
          schema={schema}
          entry={opened.entry}
          name={opened.name}
          onDone={finish}
          onClose={close}
        />
      )}
      {!schema && error === null && <Loading />}
      {schema && (
        <>
          <p className="mb-4 text-sm text-muted-foreground">{texts.schema.legend}</p>
          {schema.kinds
            .filter(({ kind }) => kind !== "inbox")
            .map((kind) => (
              <section key={kind.kind} aria-label={kind.kind} className="mb-6">
                <h2 className="mb-1 text-sm text-muted-foreground">
                  <bdi className={`font-mono font-semibold ${coloursOf(kind.kind).text}`}>{kind.kind}</bdi>
                  {Object.hasOwn(texts.schema.kinds, kind.kind) && ` · ${texts.schema.kinds[kind.kind]}`}
                  {kind.notes !== null && ` · ${texts.notes(kind.notes)}`}
                </h2>
                <OfEveryNote requires={kind.requires} suggests={kind.suggests} />
                {kind.types.length === 0 && <p className="px-3 py-2 text-sm">{texts.schema.noTypes}</p>}
                <ul className="divide-y rounded border empty:hidden">
                  {kind.types.map((type) => (
                    <TypeRow key={type.type} type={type} />
                  ))}
                </ul>
              </section>
            ))}
          <TodayField schema={schema} onSaved={askAgain} />
          <section aria-label={texts.schema.properties} className="mb-6">
            <h2 className="mb-1 font-semibold">{texts.schema.properties}</h2>
            <ul className="divide-y rounded border">
              {propertiesIn(schema).map(([name, property]) => (
                <PropertyRow key={name} schema={schema} name={name} property={property} />
              ))}
            </ul>
          </section>
        </>
      )}
    </div>
  );
}

/** The window of an entry. It stays open, with what is typed in it, if the schema changes meanwhile and the entry goes away. */
function OpenedEntry({
  schema,
  entry,
  name,
  ...actions
}: {
  schema: Schema;
  entry: "type" | "property";
  name: string | null;
  onDone: EntryDone;
  onClose: () => void;
}) {
  const texts = useTexts();
  const [seen] = useState(schema);
  // What knoten uses itself cannot be changed.
  const isThere =
    name === null || (entry === "type" ? typeNamed(seen, name) : propertyNamed(seen, name)?.fixed === false);
  if (!isThere) return <p className="notice-bad">{texts.errors.not_found}</p>;
  const Window = entry === "type" ? TypeWindow : PropertyWindow;
  return <Window schema={seen} name={name} {...actions} />;
}

function Rules({ requires, suggests }: { requires: string[]; suggests: string[] }) {
  const texts = useTexts();
  const list = (label: string, names: string[], isStrong: boolean) =>
    names.length > 0 && (
      <>
        <span className="sr-only">{label}: </span>
        {names.map((name) => (
          <span key={name} className={pill(isStrong)}>
            <Name name={name} className="truncate" />
          </span>
        ))}
      </>
    );
  return (
    <>
      {list(texts.schema.requires, requires, true)}
      {list(texts.schema.suggests, suggests, false)}
    </>
  );
}

/** What knoten itself wants of the notes of a kind, whatever their type is. */
function OfEveryNote({ requires, suggests }: { requires: string[]; suggests: string[] }) {
  const texts = useTexts();
  if (requires.length + suggests.length === 0) return null;
  return (
    <p className="mb-1 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
      {texts.schema.allOfKind} <Rules requires={requires} suggests={suggests} />
    </p>
  );
}

const row =
  "flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2 text-sm outline-none focus-visible:ring-2 focus-visible:ring-blue-500";

function TypeRow({ type: { type, meant_for, requires, suggests, notes } }: { type: SchemaType }) {
  const texts = useTexts();
  return (
    <li>
      <Link to={addressOf("type", type)} className={`${row} hover:bg-muted`}>
        <Name name={type} className="w-32 shrink-0 overflow-hidden font-semibold wrap-anywhere" />
        <span className="flex min-w-0 flex-1 basis-52 flex-wrap gap-1.5">
          <Rules requires={requires} suggests={suggests} />
        </span>
        {notes !== null && <span className="text-muted-foreground">{texts.notes(notes)}</span>}
        {meant_for !== "" && (
          <Name name={meant_for} className="basis-full overflow-hidden text-xs text-muted-foreground wrap-anywhere" />
        )}
      </Link>
    </li>
  );
}

function PropertyRow({ schema, name, property }: { schema: Schema; name: string; property: SchemaProperty }) {
  const texts = useTexts();
  const shownName = useShownName();
  const describeDestination = useDestination();
  const kinds = schema.kinds.filter(({ requires, suggests }) => [...requires, ...suggests].includes(name));
  const users = [...kinds.map(({ kind }) => kind), ...typesWith(schema, name).map(({ type }) => type)].map(shownName);
  const content = (
    <>
      <Name name={name} className="w-32 shrink-0 overflow-hidden font-semibold wrap-anywhere" />
      <bdi className="min-w-0 flex-1 basis-52 overflow-hidden wrap-anywhere">
        {formText(texts, property)}
        {property.form === "link" && ` → ${describeDestination(property)}`}
      </bdi>
      <bdi className="min-w-0 overflow-hidden text-muted-foreground wrap-anywhere">
        {property.fixed ? texts.schema.usedByKnoten : users.length === 0 ? texts.schema.unused : users.join(", ")}
      </bdi>
    </>
  );
  return (
    <li>
      {property.fixed ? (
        <div className={row}>{content}</div>
      ) : (
        <Link to={addressOf("property", name)} className={`${row} hover:bg-muted`}>
          {content}
        </Link>
      )}
    </li>
  );
}

/** Saves the type for "Today". If someone else has only changed other parts of the schema, that is no reason to ask. */
async function saveToday(seen: Schema, today: string | null): Promise<void> {
  try {
    await api.saveSchema(seen.revision, { ...seen, today });
  } catch (error) {
    if (!(error instanceof ApiError && error.kind === "conflict")) throw error;
    const now = await api.schema();
    if (now.today !== seen.today && now.today !== today) throw error;
    await api.saveSchema(now.revision, { ...now, today });
  }
}

/** The choice is saved at once: it changes no note. */
function TodayField({ schema, onSaved }: { schema: Schema; onSaved: () => void }) {
  const texts = useTexts();
  const shownName = useShownName();
  const id = useId();
  const { isWaiting, run } = useWaiting();
  const [chosen, setChosen] = useState<string | null>(null);
  const [isSaved, setIsSaved] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const choose = (today: string) =>
    run(async () => {
      setChosen(today);
      setIsSaved(false);
      setError(null);
      try {
        await saveToday(schema, today === "" ? null : today);
        setIsSaved(true);
      } catch (failure) {
        setError(failure);
      }
      onSaved();
      setChosen(null);
    });
  const today = chosen ?? schema.today ?? "";
  const types = typesOf(schema, "note").map(({ type }) => type);
  return (
    <div className="mb-6">
      <label htmlFor={id} className="mb-1 block font-semibold">
        {texts.schema.today}
      </label>
      <select
        id={id}
        value={today}
        disabled={isWaiting}
        onChange={(event) => choose(event.target.value)}
        className="field max-w-full"
      >
        <option value="">{texts.schema.noToday}</option>
        {[...new Set([...types, ...(today === "" ? [] : [today])])].map((type) => (
          <option key={type} value={type}>
            {shownName(type)}
          </option>
        ))}
      </select>
      <p role="status" className="text-sm text-muted-foreground">
        {isSaved && texts.schema.todaySaved}
      </p>
      {error !== null && <SchemaFailure error={error} />}
    </div>
  );
}
