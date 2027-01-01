import { Link } from "react-router";
import type { Schema } from "../api/documents";
import { isJson, type Property } from "../notes/content";
import { useTexts } from "../preferences";
import { rulesFor, typeNamed, typeProperty, typesOf } from "../schema/rules";
import { coloursOf } from "./kinds";
import { useShownName } from "./Name";

/** The type of a note, "" if it has none, or null if the value is no name of a type, such as a list. */
export function typeIn(properties: Property[]): string | null {
  const json = properties.find(([name]) => name === typeProperty)?.[1];
  if (json === undefined || !isJson(json)) return json === undefined ? "" : null;
  const value: unknown = JSON.parse(json);
  return value === null ? "" : typeof value === "string" ? value : null;
}

/** The properties with another type, or without one. */
export const withTypeName = (properties: Property[], type: string): Property[] => [
  ...(type === "" ? [] : [[typeProperty, JSON.stringify(type)] as Property]),
  ...properties.filter(([name]) => name !== typeProperty),
];

/** The type after a change of the kind: a type of another kind cannot stay, and if there is only one to choose, it is chosen. */
export function typeForKind(schema: Schema | null, kind: string, type: string): string {
  if (!schema || kind === "inbox") return type;
  const types = typesOf(schema, kind);
  const isWrong = typeNamed(schema, type) !== undefined && !types.some((one) => one.type === type);
  const kept = isWrong ? "" : type;
  const isRequired = rulesFor(schema, kind, "").requires.includes(typeProperty);
  return kept === "" && isRequired && types.length === 1 ? (types[0]?.type ?? "") : kept;
}

interface SelectProps {
  id: string;
  isReadOnly?: boolean;
  isInvalid?: boolean;
  describedBy?: string | undefined;
}

export function KindSelect({
  kind,
  kinds,
  onChange,
  ...props
}: SelectProps & { kind: string; kinds: string[]; onChange: (kind: string) => void }) {
  const shownName = useShownName();
  return (
    <select
      id={props.id}
      value={kind}
      disabled={props.isReadOnly}
      aria-invalid={props.isInvalid}
      aria-describedby={props.describedBy}
      onChange={(event) => onChange(event.target.value)}
      className={`field w-full font-mono ${coloursOf(kind).text}`}
    >
      {[...kinds, ...(kinds.includes(kind) ? [] : [kind])].map((one) => (
        <option key={one} value={one}>
          {shownName(one)}
        </option>
      ))}
    </select>
  );
}

export function TypeSelect({
  schema,
  kind,
  type,
  only = [],
  onChange,
  ...props
}: SelectProps & {
  schema: Schema | null;
  kind: string;
  type: string;
  /** If there are any, only these types can be chosen. */
  only?: string[];
  onChange: (type: string) => void;
}) {
  const texts = useTexts();
  const shownName = useShownName();
  const ofKind = schema ? typesOf(schema, kind) : [];
  const types = only.length > 0 ? ofKind.filter((one) => only.includes(one.type)) : ofKind;
  const isRequired = schema !== null && rulesFor(schema, kind, "").requires.includes(typeProperty);
  const isOther = type !== "" && !types.some((one) => one.type === type);
  return (
    <select
      id={props.id}
      value={type}
      disabled={props.isReadOnly}
      aria-invalid={props.isInvalid}
      aria-describedby={props.describedBy}
      onChange={(event) => onChange(event.target.value)}
      className="field w-full"
    >
      <option value="">{isRequired || only.length > 0 ? texts.note.choose : texts.note.noType}</option>
      {types.map((one) => (
        <option key={one.type} value={one.type} title={shownName(one.meant_for)}>
          {shownName(one.type)}
        </option>
      ))}
      {isOther && <option value={type}>{shownName(type)}</option>}
    </select>
  );
}

/** Leads to the schema, at the type that is chosen. */
export function EditTypes({ schema, type, isInWindow }: { schema: Schema | null; type: string; isInWindow?: boolean }) {
  const texts = useTexts();
  const address = schema && typeNamed(schema, type) ? `/schema?${new URLSearchParams({ type })}` : "/schema";
  return (
    <Link to={address} target={isInWindow ? "_blank" : undefined} className="link text-xs">
      {texts.note.editTypes}
    </Link>
  );
}
