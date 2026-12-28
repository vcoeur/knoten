import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { openAddress } from "./addresses";
import { missingFrom, plainImage, readScene, type Scene, writeScene } from "./drawingScene";
import type { DrawingSession } from "./drawingSession";
import { Excalidraw } from "./excalidraw";
import { whileOpen } from "./openDrawing";
import { longDrawingTime, PictureFailure } from "./pictureFrame";
import { cancelPicture, drawPicture, forgetPicture } from "./pictures";
import { type EditorTexts, editorTexts } from "./texts";

interface Props {
  session: DrawingSession;
  language: "en" | "fr";
  darkTheme: boolean;
  onSave(): void;
  /** `isWritten` is false if the text of the drawing was changed by something else, so that it could not be written. */
  onClose(isWritten: boolean): void;
}

type ExcalidrawProps = Parameters<typeof Excalidraw>[0];
type Api = Parameters<NonNullable<ExcalidrawProps["excalidrawAPI"]>>[0];

const writeAfter = 1000;
/** Done does not wait longer for the frame to start, for example if the server was stopped. The drawing is in the note. */
const startingTime = 5_000;

/** Why the drawing could not be opened again, as far as that is known without drawing it. */
function refusalOf(session: DrawingSession, texts: EditorTexts): string | null {
  if (session.isNoteTooLong) return texts.noteTooLong;
  return readScene(session.source) ? null : texts.drawingRefused;
}

/** The same, but also draws it in the frame. The note then has its picture at once. */
async function fullRefusalOf(
  session: DrawingSession,
  isDark: boolean,
  texts: EditorTexts,
  isWaiting: () => boolean,
): Promise<string | null> {
  const refusal = refusalOf(session, texts);
  const { source } = session;
  if (refusal || readScene(source)?.elements.length === 0) return refusal;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const notStarted = new Promise<void>((resolve) => {
    timer = setTimeout(resolve, startingTime);
  });
  const started = () => clearTimeout(timer);
  const asker = { allowance: session.allowance, isPatient: true, isWaiting, started };
  try {
    await Promise.race([drawPicture({ kind: "drawing", source, isDark }, asker), notStarted]);
    return null;
  } catch (failure) {
    const { reason, seconds } = failure instanceof PictureFailure ? failure : new PictureFailure("refused");
    if (reason === "time") return texts.drawingTooSlow(seconds);
    return reason === "refused" ? texts.drawingNotDrawn : null; // Otherwise it is not the fault of the drawing.
  } finally {
    clearTimeout(timer);
  }
}

/** The window for one drawing. It must be loaded when it is needed: Excalidraw is large. */
export default function DrawingDialog({ session, language, darkTheme, onSave, onClose }: Props) {
  const texts = editorTexts[language];
  const [scene] = useState<Scene>(() => readScene(session.original) ?? { elements: [], appState: {}, files: {} });
  const api = useRef<Api>(null);
  /** The drawing when the user first touched it. Excalidraw completes old drawings by itself, which is not a change. */
  const untouched = useRef<string>(null);
  /** What Excalidraw has dropped when it opened the drawing, such as a text whose size an agent left at 0. It stays in the note. */
  const dropped = useRef<Scene["elements"]>(null);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const isOpen = useRef(true);
  const [warning, setWarning] = useState<string | null>(null);
  /** The drawing that Done is checking. */
  const [checked, setChecked] = useState<string | null>(null);
  const lastCheck = useRef(0);
  /** What the user was warned of. Done once more keeps it anyway. */
  const warnedOf = useRef<string>(null);

  const read = () => {
    const { current } = api;
    if (!current) return null;
    const appState = current.getAppState() as unknown as Record<string, unknown>;
    const missing = missingFrom(dropped.current ?? scene.elements, current.getSceneElementsIncludingDeleted());
    // Only once: what goes later, for example because a file replaces the drawing, is a wish of the user.
    if (!appState.isLoading) dropped.current ??= missing;
    const files = { ...scene.files, ...current.getFiles() };
    return writeScene(scene, [...current.getSceneElements(), ...missing], appState, files);
  };

  const touch = () => {
    untouched.current ??= read();
  };

  /** Writes the drawing if the user has changed it. */
  const write = (): boolean => {
    clearTimeout(timer.current);
    timer.current = undefined;
    const now = read();
    if (now === null || untouched.current === null) return true;
    const isWritten = now === untouched.current ? session.cancel() : session.write(now);
    if (session.source !== warnedOf.current) setWarning(session.isChanged ? refusalOf(session, texts) : null);
    return isWritten;
  };

  const finish = async () => {
    if (!write()) return onClose(false);
    const { source } = session;
    if (!session.isChanged || source === warnedOf.current) return onClose(true);
    const check = ++lastCheck.current;
    const isWaiting = () => isOpen.current && check === lastCheck.current;
    setChecked(source);
    const refusal = await fullRefusalOf(session, darkTheme, texts, isWaiting);
    if (!isWaiting()) return;
    setChecked(null);
    if (!write()) return onClose(false);
    if (session.source !== source) return void finish(); // The user went on drawing meanwhile.
    if (!refusal) return onClose(true);
    warnedOf.current = source;
    setWarning(refusal);
  };

  const stopChecking = () => {
    if (checked === null) return;
    lastCheck.current++;
    const request = { kind: "drawing", source: checked, isDark: darkTheme } as const;
    cancelPicture(request);
    forgetPicture(request); // Done asks for it again.
    setChecked(null);
  };

  const writeSoon = () => {
    if (dropped.current === null) read();
    if (untouched.current === null) return;
    timer.current ??= setTimeout(() => {
      if (!write()) onClose(false);
    }, writeAfter);
  };

  useEffect(() => {
    session.writeRest = write;
  });

  useEffect(() => {
    isOpen.current = true;
    const end = whileOpen(() => session.writeRest());
    return () => {
      end();
      session.writeRest = () => {};
      isOpen.current = false;
    };
  }, [session]);

  useEffect(() => {
    // The keys of the page behind must not work here.
    const stop = (event: KeyboardEvent) => event.stopPropagation();
    document.addEventListener("keydown", stop);
    return () => {
      document.removeEventListener("keydown", stop);
      clearTimeout(timer.current);
    };
  }, []);

  return createPortal(
    <div
      role="dialog"
      aria-modal="true"
      aria-label={texts.drawing}
      tabIndex={-1}
      className="note-drawing-dialog"
      onPointerDownCapture={touch}
      onPasteCapture={touch}
      onDropCapture={touch}
      onKeyDownCapture={(event) => {
        touch();
        if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "s") {
          event.preventDefault();
          event.stopPropagation();
          if (write()) onSave();
          else onClose(false);
        }
      }}
    >
      <div className="note-drawing-bar">
        <span aria-live="polite">
          {checked === null ? texts.drawing : texts.checkingDrawing(longDrawingTime / 1000)}
        </span>
        {checked !== null && (
          <button type="button" className="button button-plain" onClick={stopChecking}>
            {texts.goOnDrawing}
          </button>
        )}
        <button
          type="button"
          className="button button-plain"
          onClick={() => {
            stopChecking();
            onClose(session.cancel());
          }}
        >
          {texts.cancel}
        </button>
        <button type="button" className="button button-main" disabled={checked !== null} onClick={finish}>
          {texts.done}
        </button>
      </div>
      <output className="note-drawing-warning">{warning && texts.drawingNotKept(warning)}</output>
      <div className="note-drawing-canvas">
        <Excalidraw
          excalidrawAPI={(given) => {
            api.current = given;
          }}
          initialData={{ ...(scene as ExcalidrawProps["initialData"] & object), scrollToContent: true }}
          onChange={writeSoon}
          theme={darkTheme ? "dark" : "light"}
          langCode={language === "fr" ? "fr-FR" : "en"}
          validateEmbeddable={false}
          generateIdForFile={(file) => {
            // Excalidraw shows this message, takes the image away, and otherwise makes the name itself.
            if (!plainImage.test(`data:${file.type};`)) throw new Error(texts.noSVG);
            return "";
          }}
          aiEnabled={false}
          autoFocus
          onLinkOpen={(element, event) => {
            event.preventDefault();
            if (element.link) openAddress(element.link);
          }}
          UIOptions={{
            canvasActions: { loadScene: false, export: false, saveToActiveFile: false, toggleTheme: false },
          }}
        />
      </div>
    </div>,
    document.body,
  );
}
