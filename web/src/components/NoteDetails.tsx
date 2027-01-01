import { useDeferredValue, useEffect, useId, useMemo, useState } from "react";
import { Link } from "react-router";
import { api } from "../api/client";
import type { NoteSummary, Page, Problem, Schema } from "../api/documents";
import { fullDate } from "../dates";
import { problemsIn } from "../failures";
import { filesIn } from "../noteFiles";
import type { NoteLinks } from "../noteLinks";
import type { NoteContent } from "../notes/content";
import type { EditingView, NoteEditing } from "../notes/editing";
import { usePreferences, useTexts } from "../preferences";
import { problemsOf, withDatesAsTexts } from "../schema/fit";
import { typeProperty } from "../schema/rules";
import { useSchema } from "../schema/useSchema";
import { Failure, Loading } from "./basics";
import { FileLine } from "./FileLine";
import { EditTypes, KindSelect, TypeSelect, typeForKind, typeIn, withTypeName } from "./KindAndType";
import { allKinds, coloursOf, KindBadge } from "./kinds";
import { RowProblems } from "./Problems";
import { type OpenLink, PropertiesForm } from "./PropertiesForm";
import { TextsField } from "./TextsField";
import { useRenewal } from "./useAnswer";
import type { AttachFile } from "./ValueField";

/** Everything about a note beside its title and its text. */
export function NoteDetails({
  editing,
  view,
  isReadOnly,
  links,
  openLink,
  attachFile,
}: {
  editing: NoteEditing;
  view: EditingView;
  isReadOnly: boolean;
  links: NoteLinks;
  openLink: OpenLink;
  attachFile: AttachFile;
}) {
  const texts = useTexts();
  const { language } = usePreferences();
  const { draft, base, activity, decision } = view;
  /** During a question, saving can leave the note as it is. */
  const canSaveAgain = !isReadOnly && activity.step !== "saving" && (!decision || decision.kind === "unfinished");
  const refused = useRefused(view);
  const found = useSchema(String(refused.count)); // What was refused can be a rule that this page does not know yet.
  useRenewal(found, null);
  const { schema } = found;
  const { kind, properties } = draft;
  // Not again for each letter in the text: there can be very many values.
  const misfits = useMemo(() => (schema ? problemsOf(schema, { kind, properties }) : []), [schema, kind, properties]);
  const problems = schema && !isReadOnly ? problemsWith(misfits, refused.problems) : [];
  useDatesAsTexts(editing, view, schema, isReadOnly);
  const type = typeIn(draft.properties);
  const hasTypeField = type !== null && (draft.kind !== "inbox" || type === "");
  return (
    <aside aria-label={texts.note.details} className="space-y-5">
      <section className="space-y-3">
        <KindField
          kind={draft.kind}
          schema={schema}
          problems={problems.filter(({ property }) => property === "kind")}
          isReadOnly={isReadOnly}
          onChange={(kind) => {
            const next = type === null ? null : typeForKind(schema, kind, type);
            const properties =
              next === null || next === type ? {} : { properties: withTypeName(draft.properties, next) };
            editing.edit({ kind, ...properties });
          }}
        />
        {type !== null && draft.kind !== "inbox" && (
          <TypeField
            schema={schema}
            kind={draft.kind}
            type={type}
            problems={problems.filter(({ property }) => property === typeProperty)}
            isReadOnly={isReadOnly}
            onChange={(type) => editing.edit({ properties: withTypeName(draft.properties, type) })}
          />
        )}
      </section>
      <section>
        <h2 className="heading-small">{texts.note.aliases}</h2>
        <TextsField
          texts={draft.aliases}
          isReadOnly={isReadOnly}
          onChange={(aliases) => editing.edit({ aliases })}
          label={(position) => texts.properties.item(texts.note.aliases, position)}
          newLabel={texts.note.newAlias}
        />
      </section>
      {schema || found.error !== null ? (
        <PropertiesForm
          properties={draft.properties}
          schema={schema}
          kind={draft.kind}
          type={hasTypeField ? type : null}
          problems={problems}
          isReadOnly={isReadOnly}
          onChange={(properties) => editing.edit({ properties })}
          links={links}
          openLink={openLink}
          attachFile={attachFile}
        />
      ) : (
        <Loading />
      )}
      <section>
        <label className="flex items-center gap-2 text-sm">
          <input
            type="checkbox"
            checked={draft.hidden}
            disabled={isReadOnly}
            onChange={(event) => {
              if (event.target.checked) void editing.hide();
              else {
                editing.edit({ hidden: false });
                void editing.save();
              }
            }}
          />
          {texts.note.hide}
        </label>
        {view.canAgentsRead && (
          <p role="status" className="mt-1 text-xs text-amber-700 dark:text-amber-400">
            {texts.note.stillReadable} {canSaveAgain && texts.note.saveToHide}
          </p>
        )}
      </section>
      <Files content={draft} />
      <Backlinks id={editing.id} />
      <dl className="grid grid-cols-[auto_1fr] gap-x-3 text-xs text-muted-foreground">
        <dt>{texts.note.created}</dt>
        <dd>{fullDate(base.summary.created, language)}</dd>
        <dt>{texts.note.updated}</dt>
        <dd>{fullDate(base.summary.updated, language)}</dd>
      </dl>
    </aside>
  );
}

/** A date of knoten 1 can be a number. It becomes a text together with what the user changes, and not because the note is only read. */
function useDatesAsTexts(editing: NoteEditing, view: EditingView, schema: Schema | null, isReadOnly: boolean): void {
  const { isDirty, decision, draft } = view;
  const { properties } = draft;
  const mayChange = schema !== null && isDirty && decision === null && !isReadOnly;
  useEffect(() => {
    const changed = mayChange ? withDatesAsTexts(schema, properties) : properties;
    if (changed !== properties) editing.edit({ properties: changed });
  }, [editing, schema, mayChange, properties]);
}

const valueIn = ({ properties }: NoteContent, name: string) => properties.find(([other]) => other === name)?.[1];

/**
 * What the server has refused at the last save, as long as it is still so: a problem goes away when the user changes what it is about. The
 * next save then tells more.
 */
function useRefused({ activity, draft }: EditingView): { problems: Problem[]; count: number } {
  const [refused, setRefused] = useState<{ error: unknown; draft: NoteContent; count: number }>({
    error: null,
    draft,
    count: 0,
  });
  const error = activity.step === "failed" ? activity.error : activity.step === "idle" ? null : refused.error;
  if (error !== refused.error) {
    setRefused({ error, draft, count: refused.count + (problemsIn(error).length > 0 ? 1 : 0) });
  }
  const isSame = ({ property }: Problem) =>
    refused.draft.kind === draft.kind &&
    [typeProperty, property].every((name) => valueIn(refused.draft, name) === valueIn(draft, name));
  return { problems: problemsIn(refused.error).filter(isSame), count: refused.count };
}

/** Adds what only the server knows, such as where a link leads. */
const problemsWith = (found: Problem[], refused: Problem[]): Problem[] => [
  ...found,
  ...refused.filter(({ property, reason }) => !found.some((one) => one.property === property && one.reason === reason)),
];

interface ChoiceProps {
  schema: Schema | null;
  kind: string;
  problems: Problem[];
  isReadOnly: boolean;
  onChange: (chosen: string) => void;
}

function KindField({ schema, kind, problems, isReadOnly, onChange }: ChoiceProps) {
  const texts = useTexts();
  const id = useId();
  return (
    <div>
      <label htmlFor={id} className="heading-small block">
        {texts.note.kind}
      </label>
      <KindSelect
        id={id}
        kind={kind}
        kinds={allKinds}
        isReadOnly={isReadOnly}
        isInvalid={problems.length > 0}
        describedBy={problems.length > 0 ? `${id}-problems` : undefined}
        onChange={onChange}
      />
      <RowProblems id={`${id}-problems`} problems={problems} schema={schema} />
    </div>
  );
}

function TypeField({ schema, kind, type, problems, isReadOnly, onChange }: ChoiceProps & { type: string }) {
  const texts = useTexts();
  const id = useId();
  return (
    <div>
      <div className="flex items-baseline justify-between gap-2">
        <label htmlFor={id} className="heading-small block">
          {texts.note.type}
        </label>
        <EditTypes schema={schema} type={type} />
      </div>
      <TypeSelect
        id={id}
        schema={schema}
        kind={kind}
        type={type}
        isReadOnly={isReadOnly}
        isInvalid={problems.length > 0}
        describedBy={problems.length > 0 ? `${id}-problems` : undefined}
        onChange={onChange}
      />
      <RowProblems id={`${id}-problems`} problems={problems} schema={schema} />
    </div>
  );
}

const filesAtOnce = 20;

function Files({ content }: { content: NoteContent }) {
  const texts = useTexts();
  const { body, properties } = useDeferredValue(content);
  const hashes = useMemo(() => filesIn({ body, properties }), [body, properties]);
  const [shown, setShown] = useState(filesAtOnce);
  if (hashes.length === 0) return null;
  return (
    <section>
      <h2 className="heading-small">{texts.note.attachments}</h2>
      <ul className="space-y-1 text-sm">
        {hashes.slice(0, shown).map((hash) => (
          <li key={hash}>
            <FileLine hash={hash} />
          </li>
        ))}
      </ul>
      {hashes.length > shown && (
        <button type="button" className="button button-plain mt-1" onClick={() => setShown(shown + filesAtOnce)}>
          {texts.common.more}
        </button>
      )}
    </section>
  );
}

function Backlinks({ id }: { id: string }) {
  const texts = useTexts();
  const [found, setFound] = useState<Page<NoteSummary> | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [wanted, setWanted] = useState({ offset: 0 });

  useEffect(() => {
    const abort = new AbortController();
    setError(null);
    api.backlinks(id, wanted.offset, abort.signal).then(
      (page) =>
        setFound((before) => ({ ...page, data: [...(before?.data.slice(0, wanted.offset) ?? []), ...page.data] })),
      (failure) => abort.signal.aborted || setError(failure),
    );
    return () => abort.abort();
  }, [id, wanted]);

  return (
    <section>
      <h2 className="heading-small">
        {texts.note.backlinks}
        {found && found.total > 0 && ` (${found.total})`}
      </h2>
      {found?.total === 0 && <p className="text-sm text-muted-foreground">{texts.note.noBacklinks}</p>}
      <ul className="space-y-1 text-sm">
        {found?.data.map((note) => (
          <li key={note.id}>
            <Link to={`/notes/${note.id}`} className="flex min-w-0 items-center gap-2 hover:underline">
              <KindBadge kind={note.kind} />
              <span className={`min-w-0 break-words ${coloursOf(note.kind).text}`}>
                <bdi>{note.title}</bdi>
              </span>
            </Link>
          </li>
        ))}
      </ul>
      {error !== null && <Failure error={error} onRetry={() => setWanted({ ...wanted })} />}
      {!found && error === null && <Loading />}
      {found && found.data.length < found.total && error === null && (
        <button
          type="button"
          className="button button-plain mt-1"
          onClick={() => setWanted({ offset: found.data.length })}
        >
          {texts.common.more}
        </button>
      )}
    </section>
  );
}
