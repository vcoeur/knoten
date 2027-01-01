import { Plus } from "lucide-react";
import { type KeyboardEvent, useState } from "react";
import { useNavigate } from "react-router";
import type { NoteSummary } from "../api/documents";
import { useTexts } from "../preferences";
import { readSearchInput } from "../search";
import { Dialog, Failure } from "./basics";
import { Name } from "./Name";
import { NewNoteWindow } from "./NewNoteWindow";
import { NoteRow, toRead } from "./NoteRow";
import { type FoundNotes, useNoteSearch } from "./useNoteSearch";

/** The title of the note that the user could make from the input, or "" if there is one with this title. */
export function titleToCreate(input: string, found: FoundNotes | null): string {
  const title = input.trim();
  const isOnlyTag = readSearchInput(input).query === "";
  const isThere = found?.data.some((note) => note.title.toLowerCase() === title.toLowerCase());
  return isOnlyTag || isThere || found?.input !== input ? "" : title;
}

/** The rows that the keys can open: none while those of an earlier input are still shown. */
export const rowsFor = (input: string, found: FoundNotes | null) => (found?.input === input ? found.data : []);

/**
 * Lets the arrow keys choose a row and Enter open it. The first note is chosen from the start. The row before it is the one that
 * makes a note: Enter alone only does so if nothing was found.
 */
export function useChosenRow(
  notes: NoteSummary[],
  newTitle: string,
  open: (note: NoteSummary, newTab: boolean) => void,
  create: () => void,
) {
  const [chosen, setChosen] = useState(0);
  const first = newTitle ? -1 : 0;
  const position = Math.min(Math.max(chosen, first), notes.length - 1);
  const onKeyDown = (event: KeyboardEvent) => {
    if (event.nativeEvent.isComposing) return;
    if (event.key === "ArrowDown") setChosen(position + 1);
    else if (event.key === "ArrowUp") setChosen(position - 1);
    else if (event.key === "Enter" && notes[position]) open(notes[position], event.ctrlKey || event.metaKey);
    else if (event.key === "Enter" && newTitle) create();
    else return;
    event.preventDefault();
  };
  return { position, onKeyDown, choose: setChosen };
}

export function CreateRow({ title, isChosen, onCreate }: { title: string; isChosen: boolean; onCreate: () => void }) {
  const texts = useTexts();
  return (
    <button
      type="button"
      onClick={onCreate}
      className={`flex w-full cursor-pointer items-center gap-2 rounded border-2 border-dashed px-3 py-2.5 text-left font-mono text-sm hover:bg-accent ${isChosen ? "ring-2 ring-blue-500" : ""}`}
    >
      <Plus size={14} aria-hidden="true" />
      <span className="shrink-0 text-muted-foreground">{texts.list.create}</span>
      <Name name={title} className="truncate font-semibold" />
    </button>
  );
}

const rowsInWindow = 30;
const keyStyle = "rounded border bg-muted px-1 font-mono";

/** The search over any page. */
export function SearchWindow({ onClose }: { onClose: () => void }) {
  const texts = useTexts();
  const navigate = useNavigate();
  const [input, setInput] = useState("");
  const search = useNoteSearch({ input, kind: "", type: "", tag: "", property: [], offset: 0, limit: rowsInWindow });
  const { found, isAsking, askAgain } = search;
  const [isNaming, setIsNaming] = useState(false);
  const { error } = search;
  const newTitle = titleToCreate(input, found);
  const notes = found?.data ?? [];
  const create = () => setIsNaming(true);
  const open = (note: NoteSummary, newTab: boolean) => {
    if (newTab) {
      window.open(`/notes/${note.id}`, "_blank", "noopener");
      return;
    }
    navigate(toRead(note));
    onClose();
  };
  const { position, onKeyDown, choose } = useChosenRow(rowsFor(input, found), newTitle, open, create);

  const naming = isNaming && <NewNoteWindow title={newTitle} onClose={() => setIsNaming(false)} onCreated={onClose} />;
  const searching = (
    <Dialog label={texts.nav.search} onClose={onClose} className="max-w-2xl">
      <div className="flex max-h-[70vh] flex-col">
        <input
          autoFocus
          type="search"
          value={input}
          onChange={(event) => {
            setInput(event.target.value);
            choose(0);
          }}
          onKeyDown={onKeyDown}
          placeholder={texts.list.placeholder}
          aria-label={texts.list.searchLabel}
          className="border-b bg-transparent px-4 py-3 text-sm outline-none"
        />
        <div className="space-y-1 overflow-y-auto p-2" aria-busy={isAsking}>
          {error !== null && <Failure error={error} onRetry={askAgain} />}
          {newTitle && <CreateRow title={newTitle} isChosen={position === -1} onCreate={create} />}
          {notes.map((note, index) => (
            <NoteRow key={note.id} note={note} query={found?.query} isChosen={index === position} onOpen={onClose} />
          ))}
          {found && notes.length === 0 && !isAsking && (
            <p className="px-2 py-3 text-sm text-muted-foreground">{texts.list.nothingFound}</p>
          )}
        </div>
        <p className="hidden gap-4 border-t px-4 py-2 text-xs text-muted-foreground sm:flex">
          <span>
            <kbd className={keyStyle}>↑↓</kbd> {texts.list.keys.choose}
          </span>
          <span>
            <kbd className={keyStyle}>Enter</kbd> {texts.list.keys.open}
          </span>
          <span>
            <kbd className={keyStyle}>Ctrl+Enter</kbd> {texts.list.keys.newTab}
          </span>
        </p>
      </div>
    </Dialog>
  );
  return (
    <>
      {searching}
      {naming}
    </>
  );
}
