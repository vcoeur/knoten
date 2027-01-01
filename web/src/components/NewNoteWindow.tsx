import { type FormEvent, useId, useState } from "react";
import { Link } from "react-router";
import { ApiError, api } from "../api/client";
import type { Problem, Schema } from "../api/documents";
import { problemsIn } from "../failures";
import type { Property } from "../notes/content";
import { useTexts } from "../preferences";
import { jsonOf, problemsOf, textsIn } from "../schema/fit";
import { kindsWithTypes, propertyNamed, rulesFor, typeProperty, typesOf } from "../schema/rules";
import { useSchema } from "../schema/useSchema";
import { Dialog, Failure } from "./basics";
import { EditTypes, KindSelect, TypeSelect, typeForKind, withTypeName } from "./KindAndType";
import { useShownName } from "./Name";
import { RowProblems } from "./PropertiesForm";
import { type StartOfNote, useNewNote } from "./useNewNote";
import { type AttachFile, ValueField } from "./ValueField";

/** Asks for what the schema requires of a note, makes the note and opens it. The inbox takes it with a title alone. */
export function NewNoteWindow({
  title: givenTitle = "",
  start = { title: givenTitle, kind: "note", type: "", values: [] },
  help,
  onClose,
  onCreated = onClose,
}: {
  title?: string;
  /** For more than a title. */
  start?: StartOfNote;
  /** Why the window is open, if the user has not asked for a new note. */
  help?: string;
  onClose: () => void;
  onCreated?: () => void;
}) {
  const texts = useTexts();
  const shownName = useShownName();
  const id = useId();
  const { create, error } = useNewNote();
  const { schema, error: schemaError, askAgain } = useSchema();
  const [title, setTitle] = useState(start.title);
  const [kind, setKind] = useState(start.kind);
  const [chosenType, setType] = useState(start.type);
  const [values, setValues] = useState(start.values);
  const [refused, setRefused] = useState<Property[] | null>(null);
  const [uploadError, setUploadError] = useState<unknown>(null);
  const [isBusy, setIsBusy] = useState(false);

  const wanted = title.trim();
  const type = typeForKind(schema, kind, chosenType);
  const required = schema ? rulesFor(schema, kind, type).requires.filter((name) => name !== typeProperty) : [];
  const given = kind === start.kind && type === start.type ? start.values.map(([name]) => name) : [];
  const fields = [...new Set([...required, ...given])];
  // What was entered for another type comes back with that type.
  const properties = withTypeName(
    values.filter(([name]) => fields.includes(name)),
    type,
  );
  const problems = schema ? problemsOf(schema, { kind, properties }) : [];
  const missing = problems.filter(({ reason }) => reason === "missing").map(({ property }) => property);
  const isWrong = (problem: Problem) =>
    problem.reason !== "missing" && refused?.find(([name]) => name === problem.property)?.[1] === entered(problem);
  const entered = ({ property }: Problem) => properties.find(([name]) => name === property)?.[1];
  const shownProblems = [
    ...problems.filter(({ reason }) => reason !== "missing"),
    ...problemsIn(error).filter(isWrong),
  ];
  const canCreate = schema !== null && wanted !== "" && problems.length === 0 && !isBusy;
  const holder = error instanceof ApiError ? error.document.taken_by : undefined;

  const make = async (kind: string) => {
    setIsBusy(true);
    setRefused(properties);
    const hasMore = properties.some(([name]) => name !== typeProperty);
    if (await create({ title: wanted, kind, properties }, hasMore)) onCreated();
    else {
      setIsBusy(false);
      askAgain(); // The schema may have changed since the window was opened.
    }
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (canCreate) void make(kind);
  };
  const attachFile: AttachFile = async (file, isShown, use) => {
    setUploadError(null);
    try {
      const { hash } = await api.upload(file);
      if (isShown()) use(hash);
    } catch (failure) {
      setUploadError(failure);
    }
  };

  return (
    <Dialog label={texts.note.new} onClose={onClose} className="max-w-lg p-5">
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
                <KindSelect id={`${id}-kind`} kind={kind} kinds={kindsWithTypes} onChange={setKind} />
              </div>
              <div className="min-w-0 text-sm">
                <div className="mb-1 flex items-baseline justify-between gap-2">
                  <label htmlFor={`${id}-type`}>{texts.note.type}</label>
                  <EditTypes schema={schema} type={type} isInWindow />
                </div>
                <TypeSelect id={`${id}-type`} schema={schema} kind={kind} type={type} onChange={setType} />
              </div>
            </div>
            <MeantFor schema={schema} kind={kind} type={type} />
            {fields.map((name) => (
              <RequiredField
                key={name}
                name={name}
                schema={schema}
                json={values.find(([other]) => other === name)?.[1] ?? null}
                problems={shownProblems.filter(({ property }) => property === name)}
                attachFile={attachFile}
                onChange={(json) =>
                  setValues([
                    ...values.filter(([other]) => other !== name),
                    ...(json === null ? [] : [[name, json] as Property]),
                  ])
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
          {missing.length > 0 &&
            texts.note.missingValues(
              missing.map((name) => (name === typeProperty ? texts.note.type : shownName(name))).join(", "),
            )}
        </p>
        <div className="flex flex-wrap items-center justify-end gap-2">
          <button
            type="button"
            className="button button-plain"
            title={texts.note.toInboxHelp}
            disabled={wanted === "" || isBusy}
            onClick={() => make("inbox")}
          >
            {texts.note.toInbox}
          </button>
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
  json,
  problems,
  attachFile,
  onChange,
}: {
  name: string;
  schema: Schema;
  json: string | null;
  problems: Problem[];
  attachFile: AttachFile;
  onChange: (json: string | null) => void;
}) {
  const id = useId();
  const rule = propertyNamed(schema, name) ?? { form: "text", several: false, to: null, fixed: false };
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
        values={textsIn(rule, json) ?? []}
        isReadOnly={false}
        isInvalid={problems.length > 0}
        describedBy={problems.length > 0 ? `${id}-problems` : undefined}
        onChange={(values) => onChange(jsonOf(rule, values))}
        onFound={() => {}}
        attachFile={attachFile}
      />
      <RowProblems id={`${id}-problems`} problems={problems} schema={schema} />
    </div>
  );
}
