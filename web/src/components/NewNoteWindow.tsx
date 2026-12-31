import { type FormEvent, useState } from "react";
import { useTexts } from "../preferences";
import { Dialog, Failure } from "./basics";
import { useNewNote } from "./useNewNote";

/** Asks for a title and opens the note. If there is one with this title already, it opens that one, as the search does. */
export function NewNoteWindow({ onClose }: { onClose: () => void }) {
  const texts = useTexts();
  const { create, error } = useNewNote();
  const [title, setTitle] = useState("");
  const [isBusy, setIsBusy] = useState(false);
  const wanted = title.trim();
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (wanted === "" || isBusy) return;
    setIsBusy(true);
    if (await create(wanted)) onClose();
    else setIsBusy(false);
  };
  return (
    <Dialog label={texts.note.new} onClose={onClose}>
      <form onSubmit={submit}>
        <h2 className="mb-3 font-semibold">{texts.note.new}</h2>
        <label className="mb-4 block text-sm">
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
        {error !== null && <Failure error={error} />}
        <div className="flex justify-end gap-2">
          <button type="button" className="button button-plain" onClick={onClose}>
            {texts.common.cancel}
          </button>
          <button type="submit" className="button button-main" disabled={wanted === "" || isBusy}>
            {texts.note.create}
          </button>
        </div>
      </form>
    </Dialog>
  );
}
