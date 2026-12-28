import { type Answer, type Job, mostPoints, type PictureRequest, readAnswer } from "./frame/messages";

/** From the moment when everything is loaded. An ordinary picture takes less than a second. */
export const drawingTime = 3_000;
/** For a picture that the user has asked for, such as a large diagram on a slow computer. */
export const longDrawingTime = 20_000;
/** For the files, which can come over a slow network. */
const loadingTime = 20_000;
/** For the first sign of a frame that is there already. */
const answeringTime = 3_000;
const mostBytes = 30_000_000;

export interface Picture {
  picture: Blob;
  width: number;
  height: number;
}

/**
 * Why there is no picture: it took too long, it cannot be drawn, the files did not come, or the frame was still busy with
 * the picture before.
 */
export type Reason = "time" | "refused" | "loading" | "busy";

export class PictureFailure extends Error {
  constructor(
    readonly reason: Reason | "paused" | "left" | "cancelled",
    /** What the frame says about it. A note can choose these words. */
    readonly detail = "",
    /** How many seconds the picture had. */
    readonly seconds = drawingTime / 1000,
  ) {
    super(`${reason} ${detail}`);
  }
}

interface Waiting {
  steps: Answer["step"][];
  number: number;
  resolve(answer: Answer): void;
  reject(failure: PictureFailure): void;
}

/**
 * The frame that draws. It has no origin (`sandbox` without `allow-same-origin`), so it reaches neither the page nor the
 * session. It says one awaited thing after the other. At anything else, or if it is late, it is removed.
 */
export class PictureFrame {
  private readonly element = document.createElement("iframe");
  private readonly isReady: Promise<Answer>;
  private waiting: Waiting | null = null;
  private lastNumber = 0;
  /** What has the focus in the page, or has just lost it. */
  private focused: Element | null = document.activeElement;
  isRemoved = false;
  /** How long the last picture was drawn, without the loading. */
  time = 0;

  constructor() {
    this.element.setAttribute("sandbox", "allow-scripts");
    this.element.src = "/static/frame.html";
    this.element.className = "note-picture-frame";
    this.element.title = "";
    this.element.ariaHidden = "true";
    this.element.tabIndex = -1;
    this.element.inert = true;
    window.addEventListener("message", this.hear);
    window.addEventListener("blur", this.guardFocus);
    document.addEventListener("focusin", this.followFocus);
    document.addEventListener("focusout", this.followFocus);
    document.body.append(this.element);
    this.isReady = this.hearNext(["ready"], loadingTime, "loading");
    this.isReady.catch(() => {}); // `draw` tells it.
  }

  /** @param started is called once everything is loaded and `time` begins. */
  async draw(request: PictureRequest, time = drawingTime, started = () => {}): Promise<Picture> {
    this.time = 0;
    await this.isReady;
    const job: Job = { ...request, number: ++this.lastNumber, sharpness: window.devicePixelRatio };
    this.element.contentWindow?.postMessage(job, "*"); // The frame has no origin that could be named here.
    await this.hearNext(["received"], answeringTime, "busy");
    const loaded = await this.hearNext(["drawing", "failed"], loadingTime, "loading");
    if (loaded.step === "failed") throw new PictureFailure("loading");
    started();
    const start = performance.now();
    const last = await this.hearNext(["drawn", "failed"], time, "time").finally(() => {
      this.time = performance.now() - start;
    });
    if (last.step === "failed") throw new PictureFailure("refused", last.reason);
    if (last.step !== "drawn") throw new PictureFailure("refused");
    if (!(await isPicture(last.picture))) {
      this.remove(); // A frame that sends something else does not run our program any more.
      throw new PictureFailure("refused");
    }
    const picture = last.picture.slice(0, last.picture.size, "image/png");
    return { picture, width: last.width, height: last.height };
  }

  remove(failure = new PictureFailure("refused")): void {
    if (this.isRemoved) return;
    this.isRemoved = true;
    window.removeEventListener("message", this.hear);
    window.removeEventListener("blur", this.guardFocus);
    document.removeEventListener("focusin", this.followFocus);
    document.removeEventListener("focusout", this.followFocus);
    this.element.remove();
    this.waiting?.reject(failure);
    this.waiting = null;
  }

  private hearNext(steps: Answer["step"][], time: number, late: Reason): Promise<Answer> {
    if (this.isRemoved) return Promise.reject(new PictureFailure("refused"));
    const timer = setTimeout(() => this.remove(new PictureFailure(late, "", time / 1000)), time);
    return new Promise<Answer>((resolve, reject) => {
      this.waiting = { steps, number: this.lastNumber, resolve, reject };
    }).finally(() => clearTimeout(timer));
  }

  private readonly followFocus = ({ type, target }: FocusEvent) => {
    if (target === this.element) return;
    this.focused = target as Element;
    if (type === "focusin") return;
    setTimeout(() => {
      if (document.activeElement === document.body) this.focused = null; // The user has left it, not the frame.
    });
  };

  /** Our program never takes the focus. Another one in its place could take what the user types. */
  private readonly guardFocus = () => {
    if (document.activeElement !== this.element) return;
    const { focused } = this;
    this.remove();
    if (focused instanceof HTMLElement) focused.focus({ preventScroll: true });
  };

  private readonly hear = (event: MessageEvent) => {
    if (event.source === null || event.source !== this.element.contentWindow) return;
    const { waiting } = this;
    const answer = waiting && event.origin === "null" ? readAnswer(event.data) : null;
    if (!waiting || !answer || answer.number !== waiting.number || !waiting.steps.includes(answer.step)) {
      this.remove(); // This also ends a flood of messages.
      return;
    }
    this.waiting = null;
    waiting.resolve(answer);
  };
}

/** Whether it is a PNG of a size that the page can hold. The browser would also show other files, such as SVG. */
async function isPicture(picture: Blob): Promise<boolean> {
  if (picture.size > mostBytes) return false;
  const start = new DataView(await picture.slice(0, 24).arrayBuffer());
  const isPNG =
    start.byteLength === 24 &&
    start.getUint32(0) === 0x89504e47 &&
    start.getUint32(4) === 0x0d0a1a0a &&
    start.getUint32(12) === 0x49484452;
  return isPNG && start.getUint32(16) * start.getUint32(20) <= mostPoints;
}
