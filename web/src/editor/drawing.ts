import { type EditorView, WidgetType } from "@codemirror/view";
import { hostFacet } from "./host";
import { buttonOf, showPicture } from "./pictureElement";
import { mayTakeLong } from "./pictures";
import type { EditorTexts } from "./texts";

/** Longer than the page waits before it keeps a text that was typed just now. The browser finishes that even if the page stops. */
const keepingTime = 1_000;

/** Asks before a drawing is opened that can stop the page, and gives the page the time to keep what is not saved. */
function askToOpen(parent: HTMLElement, button: HTMLElement, texts: EditorTexts, open: () => void): void {
  if (parent.querySelector("small")) return;
  const question = document.createElement("small");
  question.setAttribute("role", "alert");
  question.textContent = texts.drawingOpensSlowly;
  const end = () => {
    for (const one of [question, yes, no]) one.remove();
  };
  const yes = buttonOf(texts.openAnyway, () => {
    yes.disabled = true;
    yes.textContent = texts.loading;
    setTimeout(() => {
      if (!yes.isConnected) return; // Cancelled, or another note is open.
      end();
      open();
    }, keepingTime);
  });
  const no = buttonOf(texts.cancel, () => {
    end();
    button.focus({ preventScroll: true });
  });
  parent.append(question, yes, " ", no);
  yes.focus(); // This also scrolls to it: below a high picture, nobody would see the question.
}

/** The picture of a drawing. A click opens it, but only once it was drawn: what stops the frame would stop the page too. */
export class DrawingPreview extends WidgetType {
  constructor(
    private readonly source: string,
    private readonly isEmpty: boolean,
    private readonly isDark: boolean,
    private readonly texts: EditorTexts,
    private readonly isFixed: boolean,
    /** It is open in the window in front of the note, so it is not drawn here at each change. */
    readonly isOpen: boolean,
  ) {
    super();
  }

  eq(other: DrawingPreview) {
    return (
      other.source === this.source &&
      other.isDark === this.isDark &&
      other.texts === this.texts &&
      other.isFixed === this.isFixed &&
      other.isOpen === this.isOpen
    );
  }

  get estimatedHeight() {
    return this.isEmpty ? 80 : 300;
  }

  /** While it is open, the picture from before stays. */
  updateDOM() {
    return this.isOpen;
  }

  toDOM(view: EditorView) {
    const { source, isDark, texts, isFixed } = this;
    const parent = document.createElement("div");
    parent.className = "cm-drawing-place";
    if (this.isOpen) return parent;
    const button = document.createElement("button");
    button.type = "button";
    button.className = "cm-drawing";
    button.disabled = isFixed;
    button.setAttribute("aria-label", isFixed ? texts.drawing : texts.editDrawing);
    button.title = isFixed ? texts.drawing : texts.editDrawing;
    const request = { kind: "drawing", source, isDark } as const;
    button.addEventListener("click", () => {
      const open = () => view.state.facet(hostFacet).editDrawing(view.posAtDOM(parent));
      if (!mayTakeLong(request)) return open();
      askToOpen(parent, button, texts, open);
      view.requestMeasure();
    });
    if (this.isEmpty) {
      button.textContent = texts.emptyDrawing;
      parent.append(button);
      return parent;
    }
    showPicture(view, parent, request, texts, "", (image) => {
      button.replaceChildren(image);
      parent.replaceChildren(button);
    });
    return parent;
  }
}
