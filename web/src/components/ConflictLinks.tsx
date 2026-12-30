import { FileDiff } from "lucide-react";
import { useSyncExternalStore } from "react";
import { Link, useLocation } from "react-router";
import { api } from "../api/client";
import type { NoteSummary } from "../api/documents";
import { useTexts } from "../preferences";
import { conflicts } from "../session";
import { useAnswer } from "./useAnswer";

/** Leads to the conflicts, if there are any. It counts them again on each page and after each choice. */
export function ConflictsLink({ className }: { className: string }) {
  const texts = useTexts();
  const { pathname } = useLocation();
  const choices = useSyncExternalStore(conflicts.subscribe, () => conflicts.choices);
  const { answer } = useAnswer(`${pathname} ${choices}`, (signal) => api.conflicts(0, 1, undefined, signal));
  if (!answer || answer.total === 0) return null;
  const label = texts.conflicts.count(answer.total);
  return (
    <Link
      to="/conflicts"
      title={label}
      aria-label={label}
      className={`${className} max-sm:gap-0.5 max-sm:px-1 bg-amber-50 text-amber-900 hover:bg-amber-100 dark:bg-amber-950 dark:text-amber-200 dark:hover:bg-amber-900`}
    >
      <FileDiff size={16} />
      <span className="hidden sm:inline">{texts.conflicts.title}</span>
      {answer.total}
    </Link>
  );
}

/** Tells on a note that sync has kept another version of it, or that it is one. */
export function ConflictsOfNote({ note: { id, title, deleted } }: { note: NoteSummary }) {
  const texts = useTexts();
  // A new title or the trash can settle it.
  const { answer } = useAnswer(`${id} ${deleted} ${title}`, (signal) => api.conflicts(0, 1, id, signal));
  const found = answer?.data[0];
  if (!found) return null;
  const isOne = answer.total === 1;
  return (
    <p className="notice">
      {isOne ? texts.conflicts.ofNote : texts.conflicts.severalOfNote}{" "}
      <Link to={isOne ? `/conflicts/${found.conflict.id}` : `/conflicts?note=${id}`} className="link underline">
        {texts.conflicts.compare}
      </Link>
    </p>
  );
}
