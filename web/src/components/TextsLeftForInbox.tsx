import { useState } from "react";
import { useTexts } from "../preferences";
import { capture, openNotes } from "../session";
import { Failure } from "./basics";
import { LeftText } from "./LeftBehind";
import { ReadOnlyText } from "./ReadOnlyText";
import { useAnswer } from "./useAnswer";

/** Offers the texts for the inbox that closed tabs left behind in this browser. */
export function TextsLeftForInbox({ onBroughtBack }: { onBroughtBack: () => void }) {
  const { saving, inbox } = useTexts();
  const [failure, setFailure] = useState<unknown>(null);
  const { answer, error, askAgain } = useAnswer("", async () =>
    (await openNotes.leftBehind()).filter((text) => text.noteId === null),
  );
  const run = async (work: () => Promise<void>) => {
    setFailure(null);
    try {
      await work();
    } catch (failure) {
      setFailure(failure);
    }
    askAgain();
  };
  return (
    <>
      {error !== null && <Failure error={error} onRetry={askAgain} />}
      {failure !== null && <Failure error={failure} />}
      {answer?.map((text) => (
        <LeftText
          key={text.key}
          text={text}
          labels={{ show: inbox.showText, hide: inbox.hideText, action: saving.bringBack }}
          content={() => <ReadOnlyText text={text.changes.body ?? ""} textKey={text.key} />}
          onAction={() =>
            run(async () => {
              await capture.takeUp(text);
              onBroughtBack();
            })
          }
          onThrowAway={() => run(() => openNotes.store.remove(text.key))}
        />
      ))}
    </>
  );
}
