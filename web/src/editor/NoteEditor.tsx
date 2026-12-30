import { Compartment, EditorState, type Extension, Prec } from "@codemirror/state";
import { EditorView, keymap } from "@codemirror/view";
import {
  lazy,
  type Ref,
  Suspense,
  useCallback,
  useEffect,
  useImperativeHandle,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { browserChanges } from "./browserChanges";
import { commands } from "./commands";
import { directions } from "./direction";
import { DrawingSession, insertDrawing } from "./drawingSession";
import "./editor.css";
import { formatting } from "./formatting";
import { type Host, hostFacet, longestFormatted, lookFacet, type NoteEditorHandle, type NoteEditorProps } from "./host";
import { lineEnds, withPlainLineEnds } from "./lineEnds";
import { followLinkAtCursor } from "./links";
import { longLines } from "./longLines";
import { markdownLanguage } from "./markdown";
import { drawingPlace } from "./openDrawing";
import { reveal, setFocused } from "./reveal";
import { Echoes, fromPage, setText } from "./setText";
import { suggestions } from "./suggestions";
import { editorTexts } from "./texts";
import { theme } from "./theme";
import { fileUploads } from "./uploads";

export type { NoteEditorHandle, NoteEditorProps } from "./host";
export { longestFormatted } from "./host";

const DrawingDialog = lazy(() => import("./DrawingDialog"));

/** The parts that change while a note is open. */
const lookPart = new Compartment();
const readOnlyPart = new Compartment();
const formatPart = new Compartment();

function look({ language, darkTheme }: NoteEditorProps): Extension {
  const texts = editorTexts[language];
  return [
    lookFacet.of({ texts, isDark: darkTheme }),
    EditorView.darkTheme.of(darkTheme),
    EditorView.contentAttributes.of({ "aria-label": texts.editor }),
  ];
}

function readOnly({ readOnly = false }: NoteEditorProps): Extension {
  // Without the focus, the keyboard could not scroll or select in a note that cannot be changed.
  const attributes = EditorView.contentAttributes.of(readOnly ? { tabindex: "0", "aria-readonly": "true" } : {});
  return [EditorState.readOnly.of(readOnly), EditorView.editable.of(!readOnly), attributes];
}

type Format = "formatted" | "plain" | "long";

function formatOf(length: number, { plainText }: NoteEditorProps): Format {
  if (length > longestFormatted) return "long";
  return plainText ? "plain" : "formatted";
}

/** In plain text, the Markdown is still read, for lists and code. In a long note it is not. */
const formats: Record<Format, Extension> = {
  formatted: [markdownLanguage, formatting],
  plain: markdownLanguage,
  long: [],
};

function newState(host: Host, echoes: () => Echoes): EditorState {
  const save = () => {
    host.props.onSave();
    return true;
  };
  return EditorState.create({
    doc: host.props.text,
    extensions: [
      hostFacet.of(host),
      lookPart.of(look(host.props)),
      readOnlyPart.of(readOnly(host.props)),
      formatPart.of(formats[formatOf(host.props.text.length, host.props)]),
      lineEnds,
      browserChanges,
      longLines,
      directions,
      Prec.high(
        keymap.of([
          { key: "Mod-s", run: save, preventDefault: true },
          { key: "Mod-Enter", run: followLinkAtCursor },
        ]),
      ),
      commands,
      reveal,
      suggestions,
      fileUploads,
      drawingPlace,
      theme,
      EditorView.lineWrapping,
      EditorView.contentAttributes.of({ spellcheck: "true", autocapitalize: "sentences" }),
      EditorView.updateListener.of((update) => {
        if (!update.docChanged) return;
        const format = formats[formatOf(update.state.doc.length, host.props)];
        if (formatPart.get(update.state) !== format) {
          update.view.dispatch({ effects: formatPart.reconfigure(format) });
        }
        if (update.transactions.every((one) => one.annotation(fromPage))) return;
        const text = update.state.sliceDoc();
        echoes().given(text);
        host.props.onChange(text);
      }),
    ],
  });
}

/** The editor of a note. The document is the Markdown itself: what the user does not edit keeps every byte. */
export function NoteEditor({ ref, ...props }: NoteEditorProps & { ref?: Ref<NoteEditorHandle> }) {
  const parent = useRef<HTMLDivElement>(null);
  const [message, setMessage] = useState("");
  const [drawing, setDrawing] = useState<DrawingSession | null>(null);
  const openDrawing = useRef<DrawingSession>(null);
  const viewRef = useRef<EditorView>(null);
  const showDrawing = useCallback((session: DrawingSession | null) => {
    openDrawing.current = session;
    setDrawing(session);
  }, []);
  const [host] = useState<Host>(() => ({
    props,
    tell: setMessage,
    editDrawing: (position, isNew) =>
      showDrawing(viewRef.current && DrawingSession.open(viewRef.current, position, isNew)),
  }));
  const echoes = useRef(new Echoes());
  const shown = useRef({ documentKey: props.documentKey, text: props.text });

  useLayoutEffect(() => {
    // Before the properties change, because the drawing belongs to the note that was open until now.
    if (props.documentKey !== host.props.documentKey) openDrawing.current?.writeRest();
    host.props = props;
  });

  useLayoutEffect(() => {
    const view = new EditorView({
      state: newState(host, () => echoes.current),
      parent: parent.current as HTMLDivElement,
    });
    viewRef.current = view;
    shown.current = { documentKey: host.props.documentKey, text: host.props.text };
    echoes.current = new Echoes();
    return () => {
      openDrawing.current?.writeRest();
      viewRef.current = null;
      view.destroy();
    };
  }, [host]);

  const closeDrawing = (isWritten: boolean, reason = editorTexts[props.language].drawingChanged) => {
    if (!isWritten) setMessage(reason);
    const hasPlace = openDrawing.current?.close() ?? true;
    showDrawing(null);
    if (hasPlace) viewRef.current?.focus();
    else viewRef.current?.contentDOM.querySelector<HTMLElement>(".cm-drawing")?.focus({ preventScroll: true });
  };

  const { documentKey, text, language, darkTheme, plainText, readOnly: isReadOnly } = props;

  useLayoutEffect(() => {
    const view = viewRef.current;
    if (!view) return;
    if (documentKey !== shown.current.documentKey) {
      echoes.current = new Echoes();
      showDrawing(null);
      view.setState(newState(host, () => echoes.current));
      if (view.hasFocus) view.dispatch({ effects: setFocused.of(true) });
      view.scrollDOM.scrollTop = 0;
    } else if (text !== shown.current.text && !echoes.current.isEcho(text)) {
      setText(view, text);
    }
    shown.current = { documentKey, text };
  }, [host, documentKey, text, showDrawing]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: these are the properties that are shown.
  useLayoutEffect(() => {
    viewRef.current?.dispatch({ effects: lookPart.reconfigure(look(host.props)) });
  }, [host, language, darkTheme]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: as above.
  useLayoutEffect(() => {
    viewRef.current?.dispatch({ effects: readOnlyPart.reconfigure(readOnly(host.props)) });
    if (isReadOnly && openDrawing.current) closeDrawing(false, editorTexts[language].drawingReadOnly);
  }, [host, isReadOnly]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: as above.
  useLayoutEffect(() => {
    const view = viewRef.current;
    view?.dispatch({ effects: formatPart.reconfigure(formats[formatOf(view.state.doc.length, host.props)]) });
  }, [host, plainText]);

  useEffect(() => {
    if (!message) return;
    const timer = setTimeout(() => setMessage(""), 8000);
    return () => clearTimeout(timer);
  }, [message]);

  useImperativeHandle(
    ref,
    () => ({
      focus(position) {
        const view = viewRef.current;
        if (!view) return;
        if (position) {
          const anchor = position === "start" ? 0 : view.state.doc.length;
          view.dispatch({ selection: { anchor }, scrollIntoView: true });
        }
        view.focus();
      },
      insertText(inserted) {
        const view = viewRef.current;
        if (!view || view.state.readOnly) return;
        view.dispatch(view.state.replaceSelection(withPlainLineEnds(inserted)), {
          userEvent: "input",
          scrollIntoView: true,
        });
      },
      insertDrawing() {
        const view = viewRef.current;
        if (!view || view.state.readOnly) return;
        const place = insertDrawing(view);
        if (place === null) host.tell(editorTexts[host.props.language].noDrawingHere);
        else host.editDrawing(place, true);
      },
      getText: () => viewRef.current?.state.sliceDoc() ?? props.text,
    }),
    [host, props.text],
  );

  return (
    <div className="note-editor">
      <div ref={parent} />
      <output className="note-editor-message">{message}</output>
      {drawing && (
        <Suspense>
          <DrawingDialog
            session={drawing}
            language={language}
            darkTheme={darkTheme}
            onSave={() => host.props.onSave()}
            onClose={(isWritten) => closeDrawing(isWritten)}
          />
        </Suspense>
      )}
    </div>
  );
}
