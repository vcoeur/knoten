import {
  Fragment,
  type ReactNode,
  type RefObject,
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { describeFailure, problemsIn } from "../failures";
import { withoutDirectionSigns } from "../names";
import { useTexts } from "../preferences";
import { ProblemList } from "./Problems";

/** Shows `code` between backquotes as such. Only for the texts of the pages, never for those of notes. */
export function Rich({ text }: { text: string }) {
  return text.split("`").map((part, position) =>
    position % 2 === 1 ? (
      // biome-ignore lint/suspicious/noArrayIndexKey: the parts never change their order
      <code key={position} className="rounded bg-muted px-1 font-mono text-[0.9em]">
        {part}
      </code>
    ) : (
      // biome-ignore lint/suspicious/noArrayIndexKey: the parts never change their order
      <Fragment key={position}>{part}</Fragment>
    ),
  );
}

export function Failure({ error, onRetry }: { error: unknown; onRetry?: (() => void) | undefined }) {
  const texts = useTexts();
  const problems = problemsIn(error);
  return (
    <div role="alert" className="notice-bad">
      <Rich text={describeFailure(texts, error)} />
      {problems.length > 0 && <ProblemList problems={problems} />}
      {onRetry && (
        <button type="button" onClick={onRetry} className="button button-plain ml-2">
          {texts.common.tryAgain}
        </button>
      )}
    </div>
  );
}

export function Loading() {
  return <p className="py-4 text-sm text-muted-foreground">{useTexts().common.loading}</p>;
}

/** Tells whether the page still shows a component when an answer comes. */
export function useIsShown() {
  const isShown = useRef(true);
  useEffect(() => {
    isShown.current = true;
    return () => {
      isShown.current = false;
    };
  }, []);
  return isShown;
}

interface Focusable {
  focus(): void;
}

/**
 * Gives the focus to `place`, but only if it was lost: what had it has gone away or was disabled, and the user has not put it
 * elsewhere. Nothing else in the pages may move the focus after an answer of the server. Returns whether it did.
 */
export function focusIfLost(place: Focusable | null): boolean {
  const active = document.activeElement;
  const isLost = active === null || active === document.body || active.matches(":disabled");
  // A heading only gets it so that the keyboard goes on from there: the user stays where the list was.
  if (isLost && place instanceof HTMLHeadingElement) place.focus({ preventScroll: true });
  else if (isLost) place?.focus();
  return isLost && place !== null;
}

/**
 * Returns `focusIfLost` for the code that waits for an answer: it runs once the page shows what has changed. The first of the places
 * that can have the focus gets it.
 */
export function useFocusBack() {
  const [wanted, setWanted] = useState<RefObject<Focusable | null>[]>([]);
  useEffect(() => {
    for (const place of wanted) focusIfLost(place.current);
  }, [wanted]);
  return useCallback((...places: RefObject<Focusable | null>[]) => setWanted(places), []);
}

/**
 * For a window that stays after an action: what had the focus is disabled meanwhile. It gets the focus back, or else `place`. That must not
 * be before the first field of the window, or it would have the focus from the start.
 */
export function useFocusKept(place: RefObject<Focusable | null>) {
  const before = useRef<HTMLElement>(null);
  const giveFocusBack = useFocusBack();
  return async (action: () => Promise<unknown>) => {
    before.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    await action();
    giveFocusBack(before, place);
  };
}

/**
 * For the entries of a list, which a new answer of the server can take away together with the focus: `place` gets it then. Only after
 * the returned function was called, because at the start the focus is nowhere yet.
 */
export function useFocusAfterAnswer(place: RefObject<Focusable | null>, answer: unknown) {
  const hasActed = useRef(false);
  // biome-ignore lint/correctness/useExhaustiveDependencies: it runs for each new answer
  useLayoutEffect(() => {
    if (hasActed.current) focusIfLost(place.current);
  }, [answer, place]);
  return useCallback(() => {
    hasActed.current = true;
  }, []);
}

/** A button for something that cannot be undone: it asks once more. */
export function ConfirmButton({
  label,
  question,
  onAsk,
  onConfirm,
  className = "button button-danger",
  disabled,
  title,
  isForGood = false,
}: {
  label: ReactNode;
  question: ReactNode;
  onAsk?: () => void;
  onConfirm: () => Promise<unknown> | unknown;
  className?: string;
  disabled?: boolean;
  title?: string;
  /** Nothing can bring back what is lost, so pressing Enter twice must not be enough: "Cancel" has the focus. */
  isForGood?: boolean;
}) {
  const texts = useTexts();
  const [isAsking, setIsAsking] = useState(false);
  const [isBusy, setIsBusy] = useState(false);
  const confirmButton = useRef<HTMLButtonElement>(null);
  const cancelButton = useRef<HTMLButtonElement>(null);
  const firstButton = useRef<HTMLButtonElement>(null);
  const hasAsked = useRef(false);
  const isShown = useIsShown();

  useEffect(() => {
    if (isAsking) focusIfLost(isForGood ? cancelButton.current : confirmButton.current);
    else if (hasAsked.current) focusIfLost(firstButton.current);
    hasAsked.current = isAsking;
  }, [isAsking, isForGood]);

  async function confirm() {
    setIsBusy(true);
    await onConfirm();
    if (!isShown.current) return;
    setIsBusy(false);
    setIsAsking(false);
  }

  if (!isAsking) {
    return (
      <button
        ref={firstButton}
        type="button"
        className={className}
        disabled={disabled}
        title={title}
        aria-label={title}
        onClick={() => {
          onAsk?.();
          setIsAsking(true);
        }}
      >
        {label}
      </button>
    );
  }
  return (
    // biome-ignore lint/a11y/noStaticElementInteractions: Escape is a second way to press "Cancel"
    <span
      className="inline-flex max-w-full flex-wrap items-center gap-2"
      onKeyDown={(event) => event.key === "Escape" && setIsAsking(false)}
    >
      <span className="min-w-0 text-sm wrap-anywhere">{question}</span>
      <button ref={confirmButton} type="button" className="button button-danger" disabled={isBusy} onClick={confirm}>
        {texts.common.confirm}
      </button>
      <button
        ref={cancelButton}
        type="button"
        className="button button-plain"
        disabled={isBusy}
        onClick={() => setIsAsking(false)}
      >
        {texts.common.cancel}
      </button>
    </span>
  );
}

/** The border of a window and the space inside it belong to the window, although the browser reports them like what is beside it. */
function isBeside(window: HTMLElement, { clientX, clientY }: { clientX: number; clientY: number }): boolean {
  const { left, right, top, bottom } = window.getBoundingClientRect();
  return clientX < left || clientX > right || clientY < top || clientY > bottom;
}

/** A window over the page. The browser keeps the focus in it, and it then goes back to where it was. */
export function Dialog({
  label,
  onClose,
  isEdited = false,
  className = "max-w-md p-5",
  children,
}: {
  label: string;
  /** Without it, the window cannot be closed. */
  onClose?: () => void;
  /** The user has entered something that would be lost, so a click beside the window does not close it. */
  isEdited?: boolean;
  className?: string;
  children: ReactNode;
}) {
  const element = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const dialog = element.current;
    const before = document.activeElement;
    dialog?.showModal();
    return () => {
      dialog?.close();
      if (before instanceof HTMLElement) focusIfLost(before);
    };
  }, []);
  return (
    <dialog
      ref={element}
      aria-label={label}
      className={`m-auto mt-[10vh] w-[calc(100%-1.5rem)] rounded-lg border bg-background text-foreground shadow-2xl backdrop:bg-black/50 ${className}`}
      onCancel={(event) => {
        event.preventDefault();
        onClose?.();
      }}
      onClose={() => {
        if (!element.current) return;
        if (onClose) onClose();
        else element.current.showModal();
      }}
      // Chrome closes a window at the second Escape whatever the page says.
      onKeyDown={(event) => event.key === "Escape" && event.preventDefault()}
      onKeyUp={(event) => event.key === "Escape" && onClose?.()}
      onMouseDown={(event) => {
        if (!isEdited && event.target === event.currentTarget && isBeside(event.currentTarget, event)) onClose?.();
      }}
    >
      {children}
    </dialog>
  );
}

export function usePageTitle(title: string): void {
  useEffect(() => {
    document.title = title === "" ? "knoten" : `${withoutDirectionSigns(title)} – knoten`;
  }, [title]);
}
