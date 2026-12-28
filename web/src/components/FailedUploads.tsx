import { useSyncExternalStore } from "react";
import { Link } from "react-router";
import { describeFailure } from "../failures";
import { uploads } from "../notes/uploads";
import { useTexts } from "../preferences";
import { Rich } from "./basics";
import { Sentence } from "./Name";

/** Names the files that could not be attached, unless the editor that got them does it. */
export function FailedUploads() {
  const texts = useTexts();
  const failed = useSyncExternalStore(uploads.subscribe, () => uploads.failed);
  return failed.map(({ key, file, note, error }) => (
    <div key={key} role="alert" className="notice-bad flex flex-wrap items-center gap-2">
      <span className="min-w-0 break-words">
        <Sentence text={texts.saving.uploadFailed} name={file} />{" "}
        {note ? <Sentence text={texts.saving.uploadFailedIn} name={note.title} /> : texts.saving.uploadFailedInInbox}{" "}
        <Rich text={describeFailure(texts, error)} />
      </span>
      <Link to={note ? `/notes/${note.id}` : "/inbox"} className="button button-plain">
        {texts.common.open}
      </Link>
      <button type="button" className="button button-plain" onClick={() => uploads.dismiss(key)}>
        {texts.saving.understood}
      </button>
    </div>
  ));
}
