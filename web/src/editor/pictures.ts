import { StateField } from "@codemirror/state";
import type { PictureRequest } from "./frame/messages";
import { drawingTime, longDrawingTime, type Picture, PictureFailure, PictureFrame } from "./pictureFrame";

/** So many pictures of one note may fail late. Then the user must ask for more. */
const mostFailures = 3;

const mostKept = 100;
const mostBytesKept = 64_000_000;
/** The files could not be loaded, for example because the server was stopped. */
const loadingAgainAfter = 30_000;
/** An idle frame holds the memory of Mermaid and Excalidraw. */
const idleTime = 120_000;
const mostSlowKnown = 30;

/**
 * What the pictures of one open note may still use, so that a note with many bad ones does not keep the computer busy. It
 * also stands for the note: pictures of two notes never share a frame.
 */
export class Allowance {
  private failures = 0;

  get isUsedUp(): boolean {
    return this.failures >= mostFailures;
  }

  /** One that fails just before its time is over was as much work. What was drawn never counts: it may be a slow computer. */
  countFailure(time: number, isTimeout: boolean): void {
    this.failures += isTimeout ? 1 : Math.min(1, time / drawingTime);
  }

  renew(): void {
    this.failures = 0;
  }
}

/** Another note starts with a new state, and so with a new allowance. */
export const allowanceField = StateField.define<Allowance>({
  create: () => new Allowance(),
  update: (allowance) => allowance,
});

export interface Asker {
  allowance: Allowance;
  /** The user asks for this picture, so it may take long. */
  isPatient?: boolean;
  /** Whether the place for the picture is still there when its turn comes. */
  isWaiting(): boolean;
  /** Everything is loaded, and drawing starts. */
  started?(): void;
}

interface Entry {
  state: "waiting" | "drawn" | "failed";
  askers: Asker[];
  picture: Promise<Picture>;
  cancel(): void;
  isPatient: boolean;
  bytes: number;
  widest: number | undefined;
}

const kept = new Map<string, Entry>();
/** Pictures that were drawn, but only in the longer time. */
const slowKnown = new Set<string>();
let running: Promise<unknown> = Promise.resolve();
let current: Entry | null = null;
let frame: PictureFrame | null = null;
let frameOwner: Allowance | null = null;
let idle: ReturnType<typeof setTimeout> | undefined;

const keyOf = ({ kind, isDark, source }: PictureRequest) => `${kind} ${isDark} ${source}`;
const slowKeyOf = ({ kind, source }: PictureRequest) => `${kind} ${source}`;

function canUse(known: Entry, request: PictureRequest, { isPatient = false }: Asker): boolean {
  // A failure holds for every width, so that a change of the window tries nothing again.
  const isSameWidth = known.state === "failed" || known.widest === request.widest;
  return isSameWidth && (known.state === "drawn" || known.isPatient || !isPatient);
}

/**
 * Draws a picture in the frame, one after the other. The last ones are kept, also those that failed, so that scrolling
 * draws nothing again.
 */
export function drawPicture(request: PictureRequest, asker: Asker): Promise<Picture> {
  const key = keyOf(request);
  const known = kept.get(key);
  if (known && canUse(known, request, asker)) {
    if (known.state === "waiting") known.askers.push(asker); // Not later, because it holds the editor.
    kept.delete(key); // To the end, as the one that was used last.
    kept.set(key, known);
    return known.picture;
  }
  // Another note does not wait for a long picture that nobody sees any more.
  if (current?.isPatient && frameOwner !== asker.allowance && !current.askers.some((one) => one.isWaiting())) {
    frame?.remove(new PictureFailure("left"));
  }
  let cancel = () => {};
  const cancelled = new Promise<never>((_, reject) => {
    cancel = () => reject(new PictureFailure("cancelled"));
  });
  const work = running.then(() => drawInTurn(request, entry));
  running = work.catch(() => {});
  const entry: Entry = {
    state: "waiting",
    askers: [asker],
    picture: Promise.race([work, cancelled]),
    cancel,
    isPatient: asker.isPatient ?? false,
    bytes: 0,
    widest: request.widest,
  };
  kept.delete(key);
  kept.set(key, entry);
  const forget = () => {
    if (kept.get(key) === entry) kept.delete(key);
  };
  const settle = (state: "drawn" | "failed", size: number) => {
    entry.state = state;
    entry.askers = [];
    entry.bytes = size + 2 * key.length;
    forgetOldest();
  };
  entry.picture.then(
    ({ picture }) => settle("drawn", picture.size),
    ({ reason }: PictureFailure) => {
      settle("failed", 0);
      if (reason === "left" || reason === "paused") forget();
      if (reason === "loading") setTimeout(forget, loadingAgainAfter);
    },
  );
  return entry.picture;
}

/** Lets a picture that failed be drawn again, because the user asks for it. */
export function forgetPicture(request: PictureRequest): void {
  kept.delete(keyOf(request));
}

/** Gives up a picture that is being drawn or waits for its turn. */
export function cancelPicture(request: PictureRequest): void {
  const entry = kept.get(keyOf(request));
  if (entry?.state !== "waiting") return;
  entry.cancel();
  if (entry === current) frame?.remove(new PictureFailure("cancelled"));
}

/** Whether a picture is known to need the longer time, or is being drawn with it. */
export function mayTakeLong(request: PictureRequest): boolean {
  const known = kept.get(keyOf(request));
  // One that Done has drawn quickly had the longer time too, but did not need it.
  return slowKnown.has(slowKeyOf(request)) || (known?.state === "waiting" && known.isPatient);
}

async function drawInTurn(request: PictureRequest, entry: Entry): Promise<Picture> {
  const asker = entry.askers.find((one) => one.isWaiting()); // None if it was cancelled.
  if (!asker) throw new PictureFailure("left");
  if (asker.allowance.isUsedUp && !entry.isPatient) throw new PictureFailure("paused");
  clearTimeout(idle);
  current = entry;
  try {
    const picture = await drawWithFrame(request, asker.allowance, entry);
    if ((frame?.time ?? 0) > drawingTime) rememberSlow(request);
    return picture;
  } catch (failure) {
    const reason = failure instanceof PictureFailure ? failure.reason : "refused";
    if (reason !== "cancelled" && reason !== "left") {
      asker.allowance.countFailure(frame?.time ?? 0, reason === "time" || reason === "loading");
    }
    throw failure;
  } finally {
    current = null;
    idle = setTimeout(() => frame?.remove(), idleTime);
  }
}

async function drawWithFrame(request: PictureRequest, owner: Allowance, entry: Entry): Promise<Picture> {
  const time = entry.isPatient ? longDrawingTime : drawingTime;
  const started = () => {
    for (const asker of entry.askers) asker.started?.();
  };
  if (frameOwner !== owner) frame?.remove();
  frameOwner = owner;
  const wasThere = frame !== null && !frame.isRemoved;
  if (!frame || frame.isRemoved) frame = new PictureFrame();
  try {
    return await frame.draw(request, time, started);
  } catch (failure) {
    // The picture before has left the frame in a state in which it does not answer. That is not the fault of this one.
    const isOldFault = wasThere && failure instanceof PictureFailure && failure.reason === "busy";
    if (!isOldFault) throw failure;
    frame = new PictureFrame();
    return frame.draw(request, time, started);
  }
}

function rememberSlow(request: PictureRequest): void {
  slowKnown.add(slowKeyOf(request));
  if (slowKnown.size > mostSlowKnown) slowKnown.delete([...slowKnown][0]);
}

function forgetOldest(): void {
  let bytes = 0;
  for (const entry of kept.values()) bytes += entry.bytes;
  for (const [key, entry] of kept) {
    if (kept.size <= mostKept && bytes <= mostBytesKept) return;
    if (entry.bytes === 0) continue; // It waits for its turn.
    bytes -= entry.bytes;
    kept.delete(key);
  }
}
