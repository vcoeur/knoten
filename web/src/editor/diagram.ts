import { type EditorView, WidgetType } from "@codemirror/view";
import { showPicture } from "./pictureElement";
import { withSigns } from "./signs";
import type { EditorTexts } from "./texts";

export class Diagram extends WidgetType {
  constructor(
    private readonly source: string,
    private readonly isDark: boolean,
    private readonly texts: EditorTexts,
  ) {
    super();
  }

  eq(other: Diagram) {
    return other.source === this.source && other.isDark === this.isDark && other.texts === this.texts;
  }

  get estimatedHeight() {
    return 240;
  }

  toDOM(view: EditorView) {
    const { source, isDark, texts } = this;
    const parent = document.createElement("div");
    parent.className = "cm-diagram";
    parent.title = texts.editSource;
    const alt = `${texts.diagram}: ${withSigns(source.slice(0, 500))}`;
    showPicture(view, parent, { kind: "diagram", source, isDark }, texts, alt, (image) =>
      parent.replaceChildren(image),
    );
    parent.addEventListener("click", () => {
      view.dispatch({ selection: { anchor: view.state.doc.lineAt(view.posAtDOM(parent)).to } });
      view.focus();
    });
    return parent;
  }
}
