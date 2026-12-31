import { useDeferredValue, useEffect, useId, useMemo, useState } from "react";
import { Link } from "react-router";
import { api, attachmentAddress } from "../api/client";
import type { Attachment, NoteSummary, Page } from "../api/documents";
import { fullDate } from "../dates";
import { fileInfo, filesIn, showSize } from "../noteFiles";
import type { NoteLinks } from "../noteLinks";
import type { NoteContent } from "../notes/content";
import type { EditingView, NoteEditing } from "../notes/editing";
import { usePreferences, useTexts } from "../preferences";
import { Failure, Loading } from "./basics";
import { coloursOf, KindBadge, usualKinds } from "./kinds";
import { type OpenLink, PropertiesForm, TextsField } from "./PropertiesForm";

/** Everything about a note beside its title and its text. */
export function NoteDetails({
  editing,
  view,
  isReadOnly,
  links,
  openLink,
}: {
  editing: NoteEditing;
  view: EditingView;
  isReadOnly: boolean;
  links: NoteLinks;
  openLink: OpenLink;
}) {
  const texts = useTexts();
  const { language } = usePreferences();
  const { draft, base, activity, decision } = view;
  /** During a question, saving can leave the note as it is. */
  const canSaveAgain = !isReadOnly && activity.step !== "saving" && (!decision || decision.kind === "unfinished");
  return (
    <aside aria-label={texts.note.details} className="space-y-5">
      <KindField kind={draft.kind} isReadOnly={isReadOnly} onChange={(kind) => editing.edit({ kind })} />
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
      <PropertiesForm
        properties={draft.properties}
        isReadOnly={isReadOnly}
        onChange={(properties) => editing.edit({ properties })}
        links={links}
        openLink={openLink}
      />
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

function KindField({
  kind,
  isReadOnly,
  onChange,
}: {
  kind: string;
  isReadOnly: boolean;
  onChange: (kind: string) => void;
}) {
  const texts = useTexts();
  const id = useId();
  const [kinds, setKinds] = useState(usualKinds);
  useEffect(() => {
    api.kinds().then(
      ({ data }) => setKinds([...new Set([...usualKinds, ...data.map(({ kind }) => kind)])]),
      () => {}, // The usual ones are enough to go on.
    );
  }, []);
  return (
    <section>
      <label htmlFor={id} className="heading-small block">
        {texts.note.kind}
      </label>
      <input
        id={id}
        type="text"
        list={`${id}-kinds`}
        value={kind}
        disabled={isReadOnly}
        onChange={(event) => onChange(event.target.value)}
        className={`field w-full font-mono ${coloursOf(kind).text}`}
      />
      <datalist id={`${id}-kinds`}>
        {kinds.map((kind) => (
          <option key={kind} value={kind} />
        ))}
      </datalist>
    </section>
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
          <FileLine key={hash} hash={hash} />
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

function FileLine({ hash }: { hash: string }) {
  const texts = useTexts();
  const { language } = usePreferences();
  const [file, setFile] = useState<Attachment | null | undefined>(undefined);
  const [error, setError] = useState<unknown>(null);
  useEffect(() => {
    let isCurrent = true;
    fileInfo(hash).then(
      (file) => isCurrent && setFile(file),
      (failure) => isCurrent && setError(failure),
    );
    return () => {
      isCurrent = false;
    };
  }, [hash]);
  if (error !== null) return <Failure error={error} />;
  if (file === undefined) return <li className="text-muted-foreground">…</li>;
  if (file === null) {
    return (
      <li className="truncate text-destructive" title={hash}>
        {texts.note.missingFile} <span className="font-mono text-xs">{hash.slice(0, 12)}…</span>
      </li>
    );
  }
  return (
    <li className="flex min-w-0 gap-2">
      <a href={attachmentAddress(hash)} target="_blank" rel="noopener noreferrer" className="link truncate">
        <bdi>{file.name}</bdi>
      </a>
      <span className="shrink-0 text-muted-foreground">{showSize(file.size, language)}</span>
    </li>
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
