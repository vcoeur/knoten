/** What the page and the frame that draws pictures say to each other. The page trusts nothing that the frame says. */
export interface PictureRequest {
  kind: "diagram" | "drawing";
  source: string;
  isDark: boolean;
  /** About how wide a diagram is shown at most. Browsers lose thin lines when they halve a picture more than once. */
  widest?: number;
}

export interface Job extends PictureRequest {
  number: number;
  /** Points of the screen for each point of the page. */
  sharpness: number;
}

/**
 * The frame answers in these steps, each once: it is alive, everything is loaded, and the end. The times of loading and
 * drawing are limited apart, because a slow network is not the fault of a picture.
 */
export type Answer =
  | { step: "ready" | "received" | "drawing"; number: number }
  | { step: "drawn"; number: number; picture: Blob; width: number; height: number }
  | { step: "failed"; number: number; reason: string };

/** The page shows no picture with more points, so that its memory does not depend on a note: this takes 64 MB. */
export const mostPoints = 4096 * 4096;
/** The longest side of a picture as it is shown. */
export const longestSide = 16_000;
export const longestReason = 300;

export function readAnswer(data: unknown): Answer | null {
  if (typeof data !== "object" || data === null) return null;
  const { step, number, picture, width, height, reason } = data as Record<string, unknown>;
  if (typeof number !== "number") return null;
  if (step === "ready" || step === "received" || step === "drawing") return { step, number };
  if (step === "failed" && typeof reason === "string") return { step, number, reason: reason.slice(0, longestReason) };
  const isSide = (side: unknown): side is number => typeof side === "number" && side > 0 && side <= longestSide;
  if (step !== "drawn" || !(picture instanceof Blob) || !isSide(width) || !isSide(height)) return null;
  return { step, number, picture, width, height };
}
