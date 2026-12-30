import { type ReactNode, useState } from "react";
import { useTexts } from "../preferences";
import { useIsShown } from "./basics";

/** Tells whether an action still waits: it can have to wait minutes for an earlier request. */
export function useWaiting() {
  const [isWaiting, setIsWaiting] = useState(false);
  const isShown = useIsShown();
  const run = async (action: () => Promise<unknown>) => {
    setIsWaiting(true);
    try {
      await action();
    } finally {
      if (isShown.current) setIsWaiting(false);
    }
  };
  return { isWaiting, run };
}

/** Buttons of which one can be chosen. While it waits, none can be pressed, and the page says so. */
export function Choices({ isWaiting, children }: { isWaiting: boolean; children: ReactNode }) {
  const texts = useTexts();
  return (
    <>
      <fieldset disabled={isWaiting} className="flex min-w-0 flex-wrap items-center gap-2">
        {children}
      </fieldset>
      {isWaiting && <p role="status">{texts.saving.waiting}</p>}
    </>
  );
}
