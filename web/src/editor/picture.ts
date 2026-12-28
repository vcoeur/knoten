import type { EditorView } from "@codemirror/view";
import type { LinkAttributes } from "./links";
import { withSigns } from "./signs";

/** An image that the server shows in place. */
export function pictureElement(view: EditorView, address: string, alt: string, link: LinkAttributes): HTMLElement {
  const image = document.createElement("img");
  image.className = "cm-picture";
  image.alt = withSigns(alt);
  image.title = image.alt || link.title;
  image.draggable = false;
  image.loading = "lazy";
  for (const event of ["load", "error"]) image.addEventListener(event, () => view.requestMeasure());
  image.src = address;
  return image;
}
