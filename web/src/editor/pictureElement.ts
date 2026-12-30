import type { EditorView } from "@codemirror/view";
import type { PictureRequest } from "./frame/messages";
import { longDrawingTime, type Picture, PictureFailure } from "./pictureFrame";
import { allowanceField, cancelPicture, drawPicture, forgetPicture, mayTakeLong } from "./pictures";
import { withSigns } from "./signs";
import type { EditorTexts } from "./texts";

/** The text of a drawing with images can be very long, and is of no use to a reader. */
const longestShown = 20_000;

/** In steps, so that a small change of the window leaves the pictures as they are. */
function widestIn(parent: HTMLElement): number | undefined {
  const inside = parent.clientWidth - 30;
  return inside > 0 ? Math.max(100, Math.floor(inside / 100) * 100) : undefined;
}

/** Only ever an image, in which nothing runs. */
function imageOf({ picture, width, height }: Picture, alt: string, onChange: () => void): HTMLImageElement {
  const image = document.createElement("img");
  image.alt = alt;
  image.width = Math.ceil(width);
  image.height = Math.ceil(height);
  const address = URL.createObjectURL(picture);
  for (const event of ["load", "error"]) {
    image.addEventListener(event, () => {
      URL.revokeObjectURL(address);
      onChange();
    });
  }
  image.src = address;
  return image;
}

export function buttonOf(text: string, work: () => void): HTMLButtonElement {
  const button = document.createElement("button");
  button.type = "button";
  button.className = "button button-plain";
  button.textContent = text;
  button.addEventListener("click", (event) => {
    event.stopPropagation(); // A click on the text beside it opens the text.
    work();
  });
  return button;
}

export function reasonOf(failure: unknown, texts: EditorTexts): string {
  const { reason, detail, seconds } = failure instanceof PictureFailure ? failure : new PictureFailure("refused");
  if (reason === "time") return texts.pictureTooSlow(seconds);
  if (reason === "paused") return texts.picturePaused;
  if (reason === "cancelled") return texts.pictureCancelled;
  if (reason === "refused") return detail ? texts.pictureRefusedFor(withSigns(detail)) : texts.pictureRefused;
  return texts.pictureNotLoaded;
}

/**
 * Fills an element with the picture of a diagram or a drawing. If there is none, with its text, the reason, and a button to
 * try it again. That gives it more time, during which another button stops it.
 *
 * @param show puts the picture into its place, once it is there.
 */
export function showPicture(
  view: EditorView,
  parent: HTMLElement,
  request: PictureRequest,
  texts: EditorTexts,
  alt: string,
  show: (image: HTMLImageElement) => void,
): void {
  const allowance = view.state.field(allowanceField);
  const measure = () => view.requestMeasure();
  /** The keyboard stays at the button that takes the place of the one that was used. */
  const keepFocus = (change: () => void) => {
    const hadFocus = parent.contains(document.activeElement);
    change();
    if (hadFocus) parent.querySelector("button")?.focus({ preventScroll: true });
  };
  const fail = (failure: unknown) => {
    const text = document.createElement("pre");
    const { source } = request;
    text.textContent = withSigns(source.slice(0, longestShown)) + (source.length > longestShown ? "…" : "");
    const reason = document.createElement("small");
    reason.textContent = reasonOf(failure, texts);
    const again = buttonOf(texts.tryAgain, () => {
      allowance.renew();
      forgetPicture(request);
      keepFocus(() => start(true));
    });
    const isFinal = failure instanceof PictureFailure && failure.reason === "refused";
    parent.replaceChildren(text, reason, ...(isFinal ? [] : [again]));
  };
  const start = (isPatient: boolean) => {
    parent.textContent = isPatient ? texts.pictureTakesLong(longDrawingTime / 1000) : texts.loading;
    if (isPatient)
      parent.append(
        " ",
        buttonOf(texts.stop, () => cancelPicture(request)),
      );
    // The place has a width only once the editor has put it into the page.
    Promise.resolve()
      .then(() => {
        const sized = request.kind === "diagram" ? { ...request, widest: widestIn(parent) } : request;
        return drawPicture(sized, { allowance, isPatient, isWaiting: () => parent.isConnected });
      })
      .then(
        (picture) => keepFocus(() => show(imageOf(picture, alt, measure))),
        (failure) => keepFocus(() => fail(failure)),
      )
      .then(measure);
  };
  start(mayTakeLong(request));
}
