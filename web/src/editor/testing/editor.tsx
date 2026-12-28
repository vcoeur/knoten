import "./dom";
import { forceParsing } from "@codemirror/language";
import { EditorView } from "@codemirror/view";
import { act, createRef } from "react";
import { createRoot, type Root } from "react-dom/client";
import { vi } from "vitest";
import { NoteEditor, type NoteEditorHandle, type NoteEditorProps } from "../NoteEditor";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const opened: OpenEditor[] = [];

export function closeEditors() {
  for (const editor of opened.splice(0)) editor.close();
}

/** A page with nothing but the editor. It gives back each text that it gets, unless `echo` is false. */
export class OpenEditor {
  readonly parent = document.body.appendChild(document.createElement("div"));
  readonly handle = createRef<NoteEditorHandle>();
  readonly changes: string[] = [];
  echo = true;
  props: NoteEditorProps;
  private readonly root: Root;

  constructor(text: string, props: Partial<NoteEditorProps> = {}) {
    this.props = {
      text,
      documentKey: "1",
      language: "en",
      darkTheme: false,
      onChange: (changed) => {
        this.changes.push(changed);
        if (this.echo) this.set({ text: changed });
      },
      onSave: vi.fn(),
      resolveLink: vi.fn(async (title: string) =>
        title.startsWith("Missing") ? null : { id: `id of ${title}`, title },
      ),
      suggestTitles: vi.fn(async () => []),
      openLink: vi.fn(),
      attachmentUrl: (hash) => `/api/v1/attachments/${hash}/content`,
      attachmentInfo: vi.fn(async () => null),
      upload: vi.fn(async (file: File) => ({ hash: "a".repeat(64), name: file.name, mediaType: file.type })),
      ...props,
    };
    this.root = createRoot(this.parent);
    this.set({});
    // The editor reads Markdown for some milliseconds only, and then in turns. On a busy computer, a test would see a part.
    if (text.length < 100_000) act(() => void forceParsing(this.view, text.length, 5000));
    opened.push(this);
  }

  set(props: Partial<NoteEditorProps>) {
    this.props = { ...this.props, ...props };
    act(() => this.root.render(<NoteEditor ref={this.handle} {...this.props} />));
  }

  get view(): EditorView {
    return EditorView.findFromDOM(this.parent) as EditorView;
  }

  get text(): string {
    return this.handle.current?.getText() ?? "";
  }

  get content(): HTMLElement {
    return this.view.contentDOM;
  }

  find<Kind extends Element = HTMLElement>(selector: string): Kind | null {
    return this.parent.querySelector<Kind>(selector);
  }

  type(text: string, at?: number) {
    act(() => {
      if (at !== undefined) this.view.dispatch({ selection: { anchor: at } });
      this.view.dispatch(this.view.state.replaceSelection(text), { userEvent: "input.type" });
    });
  }

  press(key: string, modifiers: KeyboardEventInit = {}) {
    const code = { Enter: 13, Backspace: 8, Delete: 46, Tab: 9, Escape: 27 }[key] ?? key.toUpperCase().charCodeAt(0);
    act(() => {
      this.content.dispatchEvent(
        new KeyboardEvent("keydown", { key, keyCode: code, bubbles: true, cancelable: true, ...modifiers }),
      );
    });
  }

  /** Lets answers of the server arrive, and what waits for them be drawn. */
  async settle(milliseconds = 60) {
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, milliseconds));
    });
  }

  close() {
    act(() => this.root.unmount());
    this.parent.remove();
  }
}
