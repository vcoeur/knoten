import { type FormEvent, type ReactNode, useId, useRef, useState } from "react";
import { Link } from "react-router";
import { ApiError, api } from "../api/client";
import type { Problem, Schema, SchemaProperty } from "../api/documents";
import { problemsIn } from "../failures";
import type { Property } from "../notes/content";
import { useTexts } from "../preferences";
import { jsonOf, problemsOf } from "../schema/fit";
import { kindsWithTypes, propertyNamed, rulesFor, typeProperty, typesOf } from "../schema/rules";
import { useSchema } from "../schema/useSchema";
import { Dialog, Failure, useFocusKept } from "./basics";
import { EditTypes, KindSelect, TypeSelect, typeForKind, withTypeName } from "./KindAndType";
import type { AskForNote } from "./LinkField";
import { useShownName } from "./Name";
import { RowProblems } from "./Problems";
import { type StartOfNote, useNewNote } from "./useNewNote";
import { type AttachFile, ValueField } from "./ValueField";

/** The rule of a property for its fields here. Without one in the schema, it holds a text. */
function ruleFor(schema: Schema | null, name: string, texts: string[]): SchemaProperty {
  const rule = (schema && propertyNamed(schema, name)) ?? { form: "text", several: false, to: null, fixed: false };
  // Someone can have changed the schema since these texts were entered. All of them stay, and the page says that one is allowed.
  return texts.length > 1 ? { ...rule, several: true } : rule;
}

const isBlank = (text: string) => text.trim() === "";

/** Asks for what the schema requires of a note, makes the note and opens it. The inbox takes it with a title alone. */
export function NewNoteWindow({
  title: givenTitle = "",
  start: givenStart = { title: givenTitle, kind: "note", type: "", values: [] },
  help,
  to,
  onClose,
  onCreated = onClose,
}: {
  title?: string;
  /** For more than a title. */
  start?: StartOfNote;
  /** Why the window is open, if the user has not asked for a new note. */
  help?: string;
  /** What the note must be if a link is to lead to it. It is not opened then. */
  to?: NonNullable<SchemaProperty["to"]>;
  onClose: () => void;
  onCreated?: (title: string) => void;
}) {
  const texts = useTexts();
  const shownName = useShownName();
  const id = useId();
  const buttons = useRef<HTMLDivElement>(null);
  const keepFocus = useFocusKept(buttons);
  const { above, askForNote } = useNoteAbove();
  const { create, error } = useNewNote(!to);
  const [start] = useState(givenStart);
  const { schema, error: schemaError, askAgain } = useSchema();
  const [title, setTitle] = useState(start.title);
  const [kind, setKind] = useState(start.kind);
  const [chosenType, setType] = useState(start.type);
  const [values, setValues] = useState(start.values);
  const [refused, setRefused] = useState<Property[] | null>(null);
  const [uploads, setUploads] = useState(0);
  const [uploadError, setUploadError] = useState<unknown>(null);
  const [isBusy, setIsBusy] = useState(false);

  const wanted = title.trim();
  const type = typeForKind(schema, kind, chosenType);
  const required = schema ? rulesFor(schema, kind, type).requires.filter((name) => name !== typeProperty) : [];
  const given = kind === start.kind && type === start.type ? start.values.map(([name]) => name) : [];
  const fields = [...new Set([...required, ...given])];
  // What was entered for another type comes back with that type.
  const entries = values.flatMap(([name, texts]): Property[] => {
    if (!fields.includes(name)) return [];
    const rule = ruleFor(schema, name, texts);
    const json = jsonOf(rule, rule.several ? texts.filter((text) => !isBlank(text)) : texts);
    return json === null ? [] : [[name, json]];
  });
  const properties = withTypeName(entries, type);
  const found = schema ? problemsOf(schema, { kind, properties }) : [];
  const needsType = to !== undefined && to.types.length > 0 && type === "";
  const isTypeMissing = found.some(({ property, reason }) => property === typeProperty && reason === "missing");
  const problems =
    needsType && !isTypeMissing
      ? [{ property: typeProperty, reason: "missing", value: "", message: "" }, ...found]
      : found;
  const missing = problems.filter(({ reason }) => reason === "missing").map(({ property }) => property);
  const isWrong = (problem: Problem) =>
    problem.reason !== "missing" && refused?.find(([name]) => name === problem.property)?.[1] === entered(problem);
  const entered = ({ property }: Problem) => properties.find(([name]) => name === property)?.[1];
  const shownProblems = [
    ...problems.filter(({ reason }) => reason !== "missing"),
    ...problemsIn(error).filter(isWrong),
  ];
  const canCreate = schema !== null && wanted !== "" && problems.length === 0 && !isBusy && uploads === 0;
  const isEdited =
    title !== start.title || kind !== start.kind || chosenType !== start.type || values !== start.values || uploads > 0;
  const holder = error instanceof ApiError ? error.document.taken_by : undefined;

  const make = async (kind: string) => {
    setIsBusy(true);
    setRefused(properties);
    const hasMore = properties.some(([name]) => name !== typeProperty);
    if (await create({ title: wanted, kind, properties }, hasMore)) onCreated(wanted);
    else {
      setIsBusy(false);
      askAgain(); // The schema may have changed since the window was opened.
    }
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (canCreate) void keepFocus(() => make(kind));
  };
  const attachFile: AttachFile = async (file, isShown, use) => {
    setUploadError(null);
    setUploads((count) => count + 1);
    try {
      const { hash } = await api.upload(file);
      if (isShown()) use(hash);
    } catch (failure) {
      setUploadError(failure);
    }
    setUploads((count) => count - 1);
  };

  const form = (
    <Dialog label={texts.note.new} onClose={onClose} isEdited={isEdited} className="max-w-lg p-5">
      <form onSubmit={submit} className="space-y-3">
        <h2 className="font-semibold">{texts.note.new}</h2>
        {help && <p className="text-sm break-words">{help}</p>}
        <label className="block text-sm">
          {texts.note.title}
          <input
            autoFocus
            type="text"
            dir="auto"
            autoComplete="off"
            spellCheck={false}
            value={title}
            onChange={(event) => setTitle(event.target.value)}
            className="field mt-1 block w-full"
          />
        </label>
        {schemaError !== null && <Failure error={schemaError} onRetry={askAgain} />}
        {schema && (
          <>
            <div className="grid gap-3 sm:grid-cols-2">
              <div className="min-w-0 text-sm">
                <label htmlFor={`${id}-kind`} className="mb-1 block">
                  {texts.note.kind}
                </label>
                <KindSelect id={`${id}-kind`} kind={kind} kinds={to ? [to.kind] : kindsWithTypes} onChange={setKind} />
              </div>
              <div className="min-w-0 text-sm">
                <div className="mb-1 flex items-baseline justify-between gap-2">
                  <label htmlFor={`${id}-type`}>{texts.note.type}</label>
                  <EditTypes schema={schema} type={type} isInWindow />
                </div>
                <TypeSelect
                  id={`${id}-type`}
                  schema={schema}
                  kind={kind}
                  type={type}
                  only={to?.types}
                  onChange={setType}
                />
              </div>
            </div>
            <MeantFor schema={schema} kind={kind} type={type} />
            {fields.map((name) => (
              <RequiredField
                key={name}
                name={name}
                schema={schema}
                texts={values.find(([other]) => other === name)?.[1] ?? []}
                problems={shownProblems.filter(({ property }) => property === name)}
                askForNote={askForNote}
                attachFile={attachFile}
                onChange={(texts) =>
                  setValues((before) => [...before.filter(([other]) => other !== name), [name, texts]])
                }
              />
            ))}
          </>
        )}
        {uploadError !== null && <Failure error={uploadError} />}
        {error !== null && <Failure error={error} />}
        {holder && (
          <Link to={`/notes/${holder}`} target="_blank" className="link text-sm">
            {texts.saving.holder}
          </Link>
        )}
        <p role="status" className="text-sm text-muted-foreground empty:hidden">
          {uploads > 0 && `${texts.note.uploading} `}
          {missing.length > 0 &&
            texts.note.missingValues(
              missing.map((name) => (name === typeProperty ? texts.note.type : shownName(name))).join(", "),
            )}
        </p>
        <div ref={buttons} tabIndex={-1} className="flex flex-wrap items-center justify-end gap-2 outline-none">
          {!to && (
            <button
              type="button"
              className="button button-plain"
              title={texts.note.toInboxHelp}
              disabled={wanted === "" || isBusy || uploads > 0}
              onClick={() => keepFocus(() => make("inbox"))}
            >
              {texts.note.toInbox}
            </button>
          )}
          <span className="flex-1" />
          <button type="button" className="button button-plain" onClick={onClose}>
            {texts.common.cancel}
          </button>
          <button type="submit" className="button button-main" disabled={!canCreate}>
            {texts.note.create}
          </button>
        </div>
      </form>
    </Dialog>
  );
  return (
    <>
      {form}
      {above}
    </>
  );
}

/** A window for the note that a link leads to, above the one or the page that has the link. */
export function useNoteAbove(): { above: ReactNode; askForNote: AskForNote } {
  const texts = useTexts();
  const [asked, setAsked] = useState<{ note: Parameters<AskForNote>[0]; onMade: (title: string) => void } | null>(null);
  const askForNote: AskForNote = (note, onMade) => setAsked({ note, onMade });
  if (!asked) return { above: null, askForNote };
  const { title, to } = asked.note;
  const close = () => setAsked(null);
  const above = (
    <NewNoteWindow
      start={{ title, kind: to.kind, type: to.types.length === 1 ? (to.types[0] ?? "") : "", values: [] }}
      to={to}
      help={texts.note.forLink}
      onClose={close}
      onCreated={(title) => {
        close();
        asked.onMade(title);
      }}
    />
  );
  return { above, askForNote };
}

/** What the chosen kind or type is for, to help with the choice. */
function MeantFor({ schema, kind, type }: { schema: Schema; kind: string; type: string }) {
  const texts = useTexts();
  const shownName = useShownName();
  const ofType = typesOf(schema, kind).find((one) => one.type === type)?.meant_for;
  const text = ofType || texts.schema.kinds[kind];
  return text ? <p className="text-xs wrap-anywhere text-muted-foreground">{shownName(text)}</p> : null;
}

function RequiredField({
  name,
  schema,
  texts,
  problems,
  askForNote,
  attachFile,
  onChange,
}: {
  name: string;
  schema: Schema;
  texts: string[];
  problems: Problem[];
  askForNote: AskForNote;
  attachFile: AttachFile;
  onChange: (texts: string[]) => void;
}) {
  const id = useId();
  const rule = ruleFor(schema, name, texts);
  const isOneField = !rule.several && rule.form !== "file";
  return (
    <div className="text-sm">
      <label htmlFor={isOneField ? id : undefined} className="mb-1 block truncate font-mono text-xs" title={name}>
        <bdi>{name}</bdi>
      </label>
      <ValueField
        id={id}
        name={name}
        rule={rule}
        schema={schema}
        values={texts}
        isReadOnly={false}
        isInvalid={problems.length > 0}
        describedBy={problems.length > 0 ? `${id}-problems` : undefined}
        onChange={onChange}
        onFound={() => {}}
        askForNote={askForNote}
        attachFile={attachFile}
      />
      <RowProblems id={`${id}-problems`} problems={problems} schema={schema} />
    </div>
  );
}
