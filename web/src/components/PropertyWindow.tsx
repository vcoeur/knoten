import { useId, useState } from "react";
import type { Schema, SchemaProperty } from "../api/documents";
import { useTexts } from "../preferences";
import { formText } from "../schema/describe";
import {
  forms,
  kindsWithTypes,
  propertyNamed,
  typesOf,
  typesWith,
  withoutProperty,
  withProperty,
} from "../schema/rules";
import { Name } from "./Name";
import {
  type EntryActions,
  EntryField,
  NameChoice,
  NameField,
  SchemaEntryWindow,
  useSchemaEntry,
} from "./SchemaEntryWindow";
import { EntryLinks } from "./TypeWindow";

const newProperty: SchemaProperty = { form: "text", several: false, to: null, fixed: false };

/** Changes one property, or adds one. */
export function PropertyWindow({
  schema: seen,
  name: seenName,
  ...actions
}: EntryActions & {
  schema: Schema;
  /** Null for a new property. */
  name: string | null;
}) {
  const texts = useTexts();
  const id = useId();
  const [typedName, setTypedName] = useState(seenName ?? "");
  const [start] = useState(() => (seenName === null ? undefined : propertyNamed(seen, seenName)) ?? newProperty);
  const [draft, setDraft] = useState(start);
  const [wantedType, setWantedType] = useState("");
  const newName = typedName.trim();
  const { to } = draft;
  const othersOf = (schema: Schema) =>
    to ? typesOf(schema, to.kind).flatMap(({ type }) => (to.types.includes(type) ? [] : [type])) : [];
  const change = (schema: Schema, name: string | null) => {
    const isWanted = to !== null && othersOf(schema).includes(wantedType);
    const entered = isWanted ? { ...draft, to: { ...to, types: [...to.types, wantedType] } } : draft;
    return withProperty(schema, name, name ?? newName, entered);
  };
  const state = useSchemaEntry({ schema: seen, name: seenName }, { entry: "property", newName, change }, actions);
  const { schema, name } = state.place;
  const edit = (part: Partial<SchemaProperty>) => setDraft({ ...draft, ...part });
  const users = name === null ? [] : typesWith(schema, name).map(({ type }) => type);
  const shownForms = forms.some((form) => form === draft.form) ? forms : [...forms, draft.form];

  return (
    <SchemaEntryWindow
      label={name === null ? texts.schema.newProperty : <Name name={name} className="min-w-0 overflow-hidden" />}
      description={name === null ? texts.schema.newProperty : texts.schema.property}
      state={state}
      isEdited={draft !== start || typedName !== (seenName ?? "") || wantedType !== ""}
      removal={
        name !== null && users.length === 0
          ? { label: texts.schema.removeProperty, without: (schema) => withoutProperty(schema, name) }
          : null
      }
      onTakeTheirs={({ schema, name }) => {
        const theirs = name === null ? undefined : propertyNamed(schema, name);
        if (theirs) setDraft(theirs);
        if (name !== null) setTypedName(name);
        setWantedType("");
      }}
      onClose={actions.onClose}
    >
      <NameField name={typedName} isTaken={state.isTaken} onChange={setTypedName} />
      <EntryField label={texts.schema.holds} id={`${id}-form`}>
        <span className="flex flex-wrap items-center gap-3">
          <select
            id={`${id}-form`}
            value={draft.form}
            onChange={({ target: { value: form } }) => edit({ form, to: form === "link" ? to : null })}
            className="field min-w-40 flex-1"
          >
            {shownForms.map((form) => (
              <option key={form} value={form}>
                {formText(texts, { form, several: false })}
              </option>
            ))}
          </select>
          <label className="flex items-center gap-2 text-sm">
            <input
              type="checkbox"
              checked={draft.several}
              onChange={(event) => edit({ several: event.target.checked })}
            />
            {texts.schema.several}
          </label>
        </span>
      </EntryField>
      {draft.form === "link" && (
        <EntryField label={texts.schema.leadsTo} id={`${id}-to`}>
          <div className="space-y-2">
            <select
              id={`${id}-to`}
              value={to?.kind ?? ""}
              onChange={({ target: { value: kind } }) => {
                edit({ to: kind === "" ? null : { kind, types: [] } });
                setWantedType("");
              }}
              className="field w-full"
            >
              <option value="">{texts.schema.anyNote}</option>
              {[...new Set([...kindsWithTypes, ...(to ? [to.kind] : [])])].map((kind) => (
                <option key={kind} value={kind}>
                  {kind}
                </option>
              ))}
            </select>
            {to && (
              <NameChoice
                label={texts.schema.leadsTo}
                isStrong
                chosen={to.types}
                others={othersOf(schema)}
                wanted={wantedType}
                onWant={setWantedType}
                onChange={(types) => edit({ to: { kind: to.kind, types } })}
              />
            )}
            {to?.types.length === 0 && wantedType === "" && (
              <p className="text-xs text-muted-foreground">{texts.schema.anyType}</p>
            )}
          </div>
        </EntryField>
      )}
      {users.length > 0 && (
        <p className="text-sm text-muted-foreground">
          {texts.schema.propertyInUse} <EntryLinks entry="type" names={users} />
        </p>
      )}
    </SchemaEntryWindow>
  );
}
