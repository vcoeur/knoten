import { Facet } from "@codemirror/state";
import { type EditorTexts, editorTexts } from "./texts";

/** A longer note is shown as plain text, without drawings. In Chrome, a key took up to 0.14 s at 1 MB and 0.27 s at 2 MB. */
export const longestFormatted = 1_500_000;

export interface NoteEditorHandle {
  focus(position?: "start" | "end"): void;
  insertText(text: string): void;
  getText(): string;
  /** Puts an empty drawing behind the block with the cursor, and opens it. */
  insertDrawing(): void;
}

export interface NoteEditorProps {
  /** The note. A new value replaces the document. */
  text: string;
  /** Changes with the note, and resets undo. */
  documentKey: string;
  readOnly?: boolean;
  /** Shows the Markdown everywhere. */
  plainText?: boolean;
  language: "en" | "fr";
  darkTheme: boolean;
  onChange(text: string): void;
  onSave(): void;
  /** With `mustAsk`, after a click, an answer that is known from before is not enough. */
  resolveLink(title: string, mustAsk?: boolean): Promise<{ id: string; title: string } | null>;
  suggestTitles(prefix: string): Promise<{ id: string; title: string; kind: string }[]>;
  openLink(target: { id: string } | { missingTitle: string }, newTab: boolean): void;
  attachmentUrl(hash: string): string;
  attachmentInfo(hash: string): Promise<{ name: string; mediaType: string; size: number } | null>;
  upload(file: File): Promise<{ hash: string; name: string; mediaType: string }>;
  /** Puts links to files at the end of this note. For files whose upload ends after the user has left it. */
  appendLink?(links: string): void | Promise<void>;
  /**
   * Follows one file, from the start of its upload until its link is in the text. It must do `work` and give back what that
   * gives. If `work` fails, `isShown` tells whether the editor is still there to say so.
   */
  followUpload?<Result>(name: string, isShown: () => boolean, work: () => Promise<Result>): Promise<Result>;
}

/** The page around the editor, as its extensions see it. `props` are always those of the last render. */
export interface Host {
  props: NoteEditorProps;
  /** Shows a message under the text for some seconds. */
  tell(message: string): void;
  /** `isNew` if the drawing was put there just now, so that both are one step of undo. */
  editDrawing(position: number, isNew?: boolean): void;
}

export const hostFacet = Facet.define<Host, Host>({ combine: ([host]) => host });

interface Look {
  texts: EditorTexts;
  isDark: boolean;
}

/** Language and theme. When they change, what was drawn is drawn again. */
export const lookFacet = Facet.define<Look, Look>({
  combine: ([look]) => look ?? { texts: editorTexts.en, isDark: false },
});
