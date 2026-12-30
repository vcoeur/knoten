import { useEffect, useRef, useState } from "react";
import { api, everyPage } from "../api/client";
import { isUpload } from "../notes/uploads";
import { useTexts } from "../preferences";
import { findUnsaved, forgetEverything } from "../session";
import { Dialog, Failure, focusIfLost, useIsShown } from "./basics";

async function endThisLogin(): Promise<void> {
  const current = (await everyPage(api.sessions)).find((session) => session.current);
  if (!current) throw new Error("the server names no login as the current one");
  await api.endSession(current.id);
}

/** Ends a login. If the answer is lost, it can have worked: then this browser is not logged in any more. */
async function endSurely(end: () => Promise<unknown>): Promise<void> {
  try {
    await end();
  } catch (error) {
    if (await api.isLoggedIn().catch(() => true)) throw error;
  }
}

/** Ends this login or all of them. It asks first, and says which texts would be lost. */
export function EndLogins({ all = false }: { all?: boolean }) {
  const texts = useTexts();
  const [isOpen, setIsOpen] = useState(false);
  const label = all ? texts.settings.endAll : texts.settings.logOut;
  return (
    <>
      <button
        type="button"
        className={`button ${all ? "button-danger" : "button-plain"}`}
        onClick={() => setIsOpen(true)}
      >
        {label}
      </button>
      {isOpen && <Question label={label} all={all} onClose={() => setIsOpen(false)} />}
    </>
  );
}

function Question({ label, all, onClose }: { label: string; all: boolean; onClose: () => void }) {
  const texts = useTexts();
  /** The keys of what would be lost. Null as long as nobody knows, or if the browser cannot tell. */
  const [unsaved, setUnsaved] = useState<string[] | null>(null);
  const uploadCount = unsaved?.filter(isUpload).length ?? 0;
  const textCount = (unsaved?.length ?? 0) - uploadCount;
  const [step, setStep] = useState<"counting" | "asking" | "ending">("counting");
  const isShown = useIsShown();
  const [hasEnded, setHasEnded] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const mainButton = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (step === "asking") focusIfLost(mainButton.current); // It was disabled, or another one is in its place now.
  }, [step]);

  useEffect(() => {
    const count = async () => {
      setUnsaved(await findUnsaved().catch(() => null));
      setStep("asking");
    };
    void count();
  }, []);

  const run = async (work: () => Promise<void>) => {
    setError(null);
    try {
      await work();
    } catch (failure) {
      setError(failure);
      setStep("asking");
    }
  };
  const end = async () => {
    // Another tab may have kept a text since the question was asked.
    setStep("counting");
    const now = await findUnsaved().catch(() => null);
    if (!isShown.current) return; // Cancelled meanwhile.
    const isAgreed = now === null ? unsaved === null : unsaved !== null && now.every((key) => unsaved.includes(key));
    if (!isAgreed) {
      setUnsaved(now);
      setStep("asking");
      return;
    }
    setStep("ending");
    await endSurely(all ? api.endAllSessions : endThisLogin);
    setHasEnded(true);
    await forgetEverything();
  };

  if (hasEnded && error !== null) {
    return (
      <Dialog label={label}>
        <p role="alert" className="notice-bad">
          {texts.settings.forgetFailed}
        </p>
        <button
          ref={mainButton}
          type="button"
          className="button button-main"
          onClick={() =>
            run(async () => {
              setStep("ending");
              await forgetEverything();
            })
          }
        >
          {texts.common.tryAgain}
        </button>
      </Dialog>
    );
  }
  return (
    <Dialog label={label} onClose={step === "ending" ? undefined : onClose}>
      <p className="mb-4">{all ? texts.settings.endAllQuestion : texts.settings.logOutQuestion}</p>
      {step === "counting" && <p className="mb-4 text-sm text-muted-foreground">{texts.settings.lookingForUnsaved}</p>}
      {step !== "counting" && unsaved?.length !== 0 && (
        <div role="alert" className="notice">
          {unsaved === null && <p>{texts.settings.unsavedUnknown}</p>}
          {textCount > 0 && <p>{texts.settings.unsavedAtLogout(textCount)}</p>}
          {uploadCount > 0 && <p>{texts.settings.uploadsAtLogout(uploadCount)}</p>}
        </div>
      )}
      {error !== null && <Failure error={error} />}
      <div className="flex justify-end gap-2">
        <button type="button" className="button button-plain" disabled={step === "ending"} onClick={onClose}>
          {texts.common.cancel}
        </button>
        <button
          ref={mainButton}
          type="button"
          className="button button-danger"
          disabled={step !== "asking"}
          onClick={() => run(end)}
        >
          {label}
        </button>
      </div>
    </Dialog>
  );
}
