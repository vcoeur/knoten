import { useState } from "react";
import { Link } from "react-router";
import type { Page, RevisionSummary } from "../api/documents";
import { fullDate } from "../dates";
import { usePreferences, useTexts } from "../preferences";
import type { Texts } from "../texts/en";
import { Failure } from "./basics";
import { Name, useShownName } from "./Name";

const agentPrefix = "agent:";

export function describeAuthor(author: string | null, texts: Texts, shownName: (name: string) => string): string {
  if (author === "owner") return texts.history.owner;
  if (author === "import") return texts.history.import;
  if (author === "sync") return texts.history.sync;
  if (author?.startsWith("conflict:")) return texts.history.conflict;
  if (author?.startsWith(agentPrefix)) return texts.history.agent(shownName(author.slice(agentPrefix.length)));
  return texts.history.unknownAuthor;
}

/** The versions of a note or of the schema, last first. */
export function Revisions({
  ask,
  first,
  current,
  chosen,
  addressOf,
  hasTitles = true,
  nameOfFirst,
}: {
  ask: (offset: number) => Promise<Page<RevisionSummary>>;
  first: Page<RevisionSummary>;
  current: string;
  chosen: string | null;
  addressOf: (revision: string) => string;
  /** Each version of a note can have another title. */
  hasTitles?: boolean;
  /** For a first version that nobody has made: it is shown with this name, without a date and an author. */
  nameOfFirst?: string;
}) {
  const texts = useTexts();
  const { language } = usePreferences();
  const shownName = useShownName();
  const [revisions, setRevisions] = useState(first.data);
  const [total, setTotal] = useState(first.total);
  const [error, setError] = useState<unknown>(null);
  const [isAsking, setIsAsking] = useState(false);
  const showMore = async () => {
    setIsAsking(true);
    setError(null);
    try {
      const more = await ask(revisions.length);
      // A new version moves the others back, so some can come twice.
      const known = new Set(revisions.map(({ revision }) => revision));
      setRevisions([...revisions, ...more.data.filter(({ revision }) => !known.has(revision))]);
      setTotal(more.total);
    } catch (failure) {
      setError(failure);
    }
    setIsAsking(false);
  };

  return (
    <nav
      aria-label={texts.history.title}
      className="max-h-56 overflow-y-auto rounded border p-1 md:max-h-[calc(100dvh-10rem)] md:w-72 md:shrink-0"
    >
      <ol>
        {revisions.map(({ revision, parent, created, author, title, deleted }) => {
          const name = parent === null ? nameOfFirst : undefined;
          const marks = [
            revision === current && texts.history.current,
            parent === null && texts.history.first,
            deleted && texts.history.deleted,
          ].filter((mark) => mark !== false);
          return (
            <li key={revision}>
              <Link
                to={addressOf(revision)}
                aria-current={revision === chosen ? "true" : undefined}
                className="block rounded px-2 py-1.5 text-sm outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-blue-500 aria-[current]:bg-blue-50 dark:aria-[current]:bg-blue-950"
              >
                {name ? (
                  <span className="block font-medium">{name}</span>
                ) : (
                  <time dateTime={created} className="block font-medium">
                    {fullDate(created, language)}
                  </time>
                )}
                <span className="block truncate text-xs text-muted-foreground">
                  {!name && describeAuthor(author, texts, shownName)}
                  {marks.map((mark, position) => (
                    // Not in the style of the name, because an agent could be named like a mark.
                    <span key={mark} className="font-medium text-foreground">
                      {name && position === 0 ? mark : ` · ${mark}`}
                    </span>
                  ))}
                </span>
                {hasTitles && <Name name={title} className="block truncate text-xs text-muted-foreground" />}
              </Link>
            </li>
          );
        })}
      </ol>
      {error !== null && <Failure error={error} />}
      {revisions.length < total && (
        <button type="button" className="button button-plain m-1" disabled={isAsking} onClick={showMore}>
          {texts.common.more}
        </button>
      )}
    </nav>
  );
}
