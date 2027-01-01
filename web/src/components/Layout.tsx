import { CalendarDays, Files, Inbox, Moon, Search, Settings, Sun, Trash2 } from "lucide-react";
import { useState, useSyncExternalStore } from "react";
import { Link, Outlet, useLocation } from "react-router";
import { loginGate } from "../api/loginGate";
import { describeFailure, problemsIn } from "../failures";
import type { NoteEditing } from "../notes/editing";
import { chooseTheme, usePreferences, useTexts } from "../preferences";
import { useRecentNotes } from "../recentNotes";
import { useKnownSchema, useSchema } from "../schema/useSchema";
import { openNotes } from "../session";
import { showShortcut, useAction, useShortcuts } from "../shortcuts";
import { Failure, Rich } from "./basics";
import { ConflictsLink } from "./ConflictLinks";
import { ErrorBoundary } from "./ErrorBoundary";
import { FailedUploads } from "./FailedUploads";
import { coloursOf } from "./kinds";
import { Name, Sentence, useShownName } from "./Name";
import { NewNoteWindow } from "./NewNoteWindow";
import { ProblemList } from "./Problems";
import { SearchWindow } from "./SearchWindow";
import { SyncButton, useSync } from "./Sync";
import { useRenewal } from "./useAnswer";
import { useNewNote } from "./useNewNote";

const navigationItem =
  "inline-flex shrink-0 cursor-pointer items-center gap-1 rounded px-2 py-2 text-sm sm:px-2.5 lg:px-3 md:py-1.5";

/** The bars around every page. */
export function Layout() {
  const texts = useTexts();
  const { isDark } = usePreferences();
  const shortcuts = useShortcuts();
  const location = useLocation();
  const [isSearching, setIsSearching] = useState(false);
  const [isNaming, setIsNaming] = useState(false);
  const { openToday, unfinished, forgetUnfinished, error } = useNewNote();
  const sync = useSync();
  useAction("search", () => setIsSearching(true));
  const { schema } = useSchemaOfLayout();
  /** Without a type for it, the schema does not want such notes. As long as the schema is not known, the server decides. */
  const hasToday = schema === null || schema.today !== null;
  useAction("today", () => void (hasToday && openToday()));
  useAction("newNote", () => setIsNaming(true));
  const themeLabel = isDark ? texts.nav.lightMode : texts.nav.darkMode;

  return (
    <div className="flex min-h-dvh flex-col">
      <a href="#content" className="button button-main fixed top-2 left-2 z-50 not-focus:sr-only">
        {texts.nav.skip}
      </a>
      <nav aria-label={texts.nav.main} className="border-b bg-card px-3 py-2 md:px-4">
        <div className="mx-auto flex max-w-[1500px] flex-wrap items-center justify-end sm:gap-x-1 lg:gap-x-3">
          <Link to="/" className="inline-flex shrink-0 items-center gap-1.5 font-bold" aria-label={texts.start.title}>
            <img src="/static/icon.svg" alt="" className="h-7" />
            <span className="hidden sm:inline">knoten</span>
          </Link>
          <div className="flex-1" />
          <button
            type="button"
            onClick={() => setIsSearching(true)}
            title={`${texts.nav.search} (${showShortcut(shortcuts.search)})`}
            aria-label={texts.nav.search}
            className="button-icon"
          >
            <Search size={18} />
          </button>
          <ConflictsLink className={navigationItem} />
          <Link
            to="/notes"
            aria-label={texts.list.title}
            className={`${navigationItem} text-muted-foreground hover:bg-muted hover:text-foreground`}
          >
            <Files size={16} />
            <span className="hidden sm:inline">{texts.list.title}</span>
          </Link>
          <Link
            to="/inbox"
            aria-label={texts.nav.inbox}
            className={`${navigationItem} text-muted-foreground hover:bg-muted hover:text-foreground`}
          >
            <Inbox size={16} />
            <span className="hidden sm:inline">{texts.nav.inbox}</span>
          </Link>
          {hasToday && (
            <button
              type="button"
              onClick={openToday}
              title={showShortcut(shortcuts.today)}
              aria-label={texts.nav.today}
              className={`${navigationItem} bg-blue-50 text-blue-700 hover:bg-blue-100 dark:bg-blue-950 dark:text-blue-300 dark:hover:bg-blue-900`}
            >
              <CalendarDays size={16} />
              <span className="hidden sm:inline">{texts.nav.today}</span>
            </button>
          )}
          <SyncButton sync={sync} />
          <button
            type="button"
            onClick={() => chooseTheme(isDark ? "light" : "dark")}
            title={themeLabel}
            aria-label={themeLabel}
            className="button-icon"
          >
            {isDark ? <Sun size={18} /> : <Moon size={18} />}
          </button>
          <Link to="/trash" title={texts.nav.trash} aria-label={texts.nav.trash} className="button-icon">
            <Trash2 size={18} />
          </Link>
          <Link to="/settings" title={texts.nav.settings} aria-label={texts.nav.settings} className="button-icon">
            <Settings size={18} />
          </Link>
        </div>
      </nav>
      <RecentNotes />
      <main
        id="content"
        tabIndex={-1}
        className="mx-auto w-full max-w-[1500px] flex-1 px-3 py-2 outline-none md:px-4 md:py-3"
      >
        {error !== null && <Failure error={error} />}
        <NotesLeftUnsaved />
        <FailedUploads />
        <ErrorBoundary key={location.pathname}>
          <Outlet context={sync} />
        </ErrorBoundary>
      </main>
      {isSearching && <SearchWindow onClose={() => setIsSearching(false)} />}
      {isNaming && <NewNoteWindow onClose={() => setIsNaming(false)} />}
      {unfinished && (
        <NewNoteWindow start={unfinished} help={texts.note.todayRequires(unfinished.type)} onClose={forgetUnfinished} />
      )}
    </div>
  );
}

/** The page asks by itself, so a failure shows nothing and never opens the login. After a login, it asks again. */
function useSchemaOfLayout() {
  const isLoginOpen = useSyncExternalStore(loginGate.subscribe, () => loginGate.isClosed);
  const found = useSchema(String(isLoginOpen), true);
  useRenewal(found, null);
  return found;
}

function RecentNotes() {
  const texts = useTexts();
  const shownName = useShownName();
  const notes = useRecentNotes();
  const { pathname } = useLocation();
  if (notes.length === 0) return null;
  return (
    <nav aria-label={texts.nav.recent} className="border-b bg-card/50 px-3 py-1 md:px-4">
      <div className="mx-auto flex max-w-[1500px] items-center gap-1 overflow-x-auto [scrollbar-width:none]">
        {notes.map(({ id, title, kind }) => {
          const { text, background } = coloursOf(kind);
          const isCurrent = pathname.startsWith(`/notes/${id}`);
          return (
            <Link
              key={id}
              to={`/notes/${id}`}
              title={shownName(title)}
              aria-current={isCurrent ? "page" : undefined}
              className={`max-w-60 shrink-0 truncate rounded px-2.5 py-1 text-sm ${text} ${isCurrent ? `${background} font-medium` : "hover:underline"}`}
            >
              <Name name={title} />
            </Link>
          );
        })}
      </div>
    </nav>
  );
}

/** Names the notes that the user has left and that could not be saved. */
function NotesLeftUnsaved() {
  const left = useSyncExternalStore(openNotes.subscribe, () => openNotes.left);
  return left.map((editing) => <NoteLeftUnsaved key={editing.id} editing={editing} />);
}

function NoteLeftUnsaved({ editing }: { editing: NoteEditing }) {
  const texts = useTexts();
  const schema = useKnownSchema();
  const { activity, draft } = editing.view;
  const error = activity.step === "failed" ? activity.error : null;
  const problems = problemsIn(error);
  return (
    <div role="alert" className="notice flex flex-wrap items-center gap-2">
      <span className="min-w-0 break-words">
        <Sentence text={texts.saving.left} name={draft.title} />{" "}
        {error !== null && <Rich text={describeFailure(texts, error)} />}
      </span>
      <Link to={`/notes/${editing.id}`} className="button button-plain">
        {texts.common.open}
      </Link>
      {/* What the schema refuses, it refuses again until the user has changed the note. */}
      {problems.length === 0 && (
        <button type="button" onClick={() => editing.save()} className="button button-plain">
          {texts.common.tryAgain}
        </button>
      )}
      {problems.length > 0 && (
        <div className="basis-full">
          <ProblemList problems={problems} schema={schema} />
        </div>
      )}
    </div>
  );
}
