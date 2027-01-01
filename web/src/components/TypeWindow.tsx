import { useId, useState } from "react";
import { Link } from "react-router";
import type { Schema } from "../api/documents";
import { useTexts } from "../preferences";
import {
  kindsWithTypes,
  propertiesIn,
  propertiesLeadingTo,
  propertyNamed,
  type TypeOfKind,
  typeNamed,
  typeProperty,
  withoutType,
  withType,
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

const newType: TypeOfKind = { kind: "source", type: "", meant_for: "", requires: [], suggests: [], notes: null };
const noneWanted = { requires: "", suggests: "" };

/** Changes one type, or adds one. */
export function TypeWindow({
  schema: seen,
  name: seenName,
  ...actions
}: EntryActions & {
  schema: Schema;
  /** Null for a new type. */
  name: string | null;
}) {
  const texts = useTexts();
  const id = useId();
  const [start] = useState(() => (seenName === null ? newType : (typeNamed(seen, seenName) ?? newType)));
  const [draft, setDraft] = useState(start);
  const [wanted, setWanted] = useState(noneWanted);
  const newName = draft.type.trim();
  const change = (schema: Schema, name: string | null) => {
    const withWanted = (chosen: string[], wanted: string) =>
      propertyNamed(schema, wanted) && !chosen.includes(wanted) ? [...chosen, wanted] : chosen;
    const requires = withWanted(draft.requires, wanted.requires);
    const suggests = withWanted(draft.suggests, wanted.suggests).filter((property) => !requires.includes(property));
    return withType(schema, name, { ...draft, type: name ?? newName, requires, suggests });
  };
  const state = useSchemaEntry({ schema: seen, name: seenName }, { entry: "type", newName, change }, actions);
  const { schema, name } = state.place;
  const edit = (part: Partial<TypeOfKind>) => setDraft({ ...draft, ...part });
  const properties = propertiesIn(schema).flatMap(([name]) => (name === typeProperty ? [] : [name]));
  // Without a number, the server decides whether notes have the type.
  const notes = name === null ? 0 : (typeNamed(schema, name)?.notes ?? null);
  const leading = name === null ? [] : propertiesLeadingTo(schema, name);
  const canBeRemoved = name !== null && leading.length === 0 && (notes === null || notes === 0);

  return (
    <SchemaEntryWindow
      label={name === null ? texts.schema.newType : <Name name={name} className="min-w-0 overflow-hidden" />}
      description={name === null ? texts.schema.newType : texts.schema.typeOf(draft.kind)}
      state={state}
      isEdited={draft !== start || wanted !== noneWanted}
      removal={
        canBeRemoved
          ? {
              label: texts.schema.removeType,
              note: schema.today === name ? texts.schema.isToday : undefined,
              without: (schema) => withoutType(schema, name),
            }
          : null
      }
      onTakeTheirs={({ schema, name }) => {
        setDraft((name !== null && typeNamed(schema, name)) || draft);
        setWanted(noneWanted);
      }}
      onClose={actions.onClose}
    >
      <NameField name={draft.type} isTaken={state.isTaken} onChange={(type) => edit({ type })} />
      {name === null && (
        <EntryField label={texts.schema.kind} id={`${id}-kind`}>
          <select
            id={`${id}-kind`}
            value={draft.kind}
            onChange={(event) => edit({ kind: event.target.value })}
            className="field w-full"
          >
            {kindsWithTypes.map((kind) => (
              <option key={kind} value={kind}>
                {kind} – {texts.schema.kinds[kind]}
              </option>
            ))}
          </select>
        </EntryField>
      )}
      <EntryField label={texts.schema.meantFor} id={`${id}-use`}>
        <input
          id={`${id}-use`}
          type="text"
          dir="auto"
          value={draft.meant_for}
          placeholder={texts.schema.meantForHelp}
          onChange={(event) => edit({ meant_for: event.target.value })}
          className="field w-full"
        />
      </EntryField>
      <EntryField label={texts.schema.requires}>
        <NameChoice
          label={texts.schema.requires}
          isStrong
          chosen={draft.requires}
          others={properties.filter((property) => !draft.requires.includes(property))}
          wanted={wanted.requires}
          onWant={(requires) => setWanted({ ...wanted, requires })}
          onChange={(requires) =>
            edit({ requires, suggests: draft.suggests.filter((property) => !requires.includes(property)) })
          }
        />
      </EntryField>
      <EntryField label={texts.schema.suggests}>
        <NameChoice
          label={texts.schema.suggests}
          chosen={draft.suggests}
          others={properties.filter((property) => ![...draft.requires, ...draft.suggests].includes(property))}
          wanted={wanted.suggests}
          onWant={(suggests) => setWanted({ ...wanted, suggests })}
          onChange={(suggests) => edit({ suggests })}
        />
      </EntryField>
      {name !== null && notes !== 0 && (
        <p className="text-sm text-muted-foreground">
          {notes !== null && `${texts.schema.typeInUse(notes)} `}
          <Link to={`/notes?${new URLSearchParams({ type: name })}`} target="_blank" className="link">
            {texts.schema.showNotes}
          </Link>
        </p>
      )}
      {leading.length > 0 && (
        <p className="text-sm text-muted-foreground">
          {texts.schema.typeIsDestination} <EntryLinks entry="property" names={leading} />
        </p>
      )}
    </SchemaEntryWindow>
  );
}

/** Links to other entries of the schema. They open in another tab, because what is typed in a window is not saved. */
export function EntryLinks({ entry, names }: { entry: "type" | "property"; names: string[] }) {
  return names.map((name, position) => (
    <span key={name}>
      {position > 0 && ", "}
      <Link
        to={`/schema?${new URLSearchParams({ [entry]: name })}`}
        target="_blank"
        className="link inline-block max-w-full overflow-hidden align-bottom font-mono text-xs wrap-anywhere"
      >
        <Name name={name} />
      </Link>
    </span>
  ));
}
