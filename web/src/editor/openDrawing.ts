import { StateEffect, StateField } from "@codemirror/state";

export const setPlace = StateEffect.define<{ from: number; to: number } | null>();

/** Where the text of the open drawing is. It moves with changes in front of it. */
export const drawingPlace = StateField.define<{ from: number; to: number } | null>({
  create: () => null,
  update(place, transaction) {
    let next = place && {
      from: transaction.changes.mapPos(place.from, -1),
      to: transaction.changes.mapPos(place.to, 1),
    };
    for (const effect of transaction.effects) if (effect.is(setPlace)) next = effect.value;
    return next;
  },
});

const writers = new Set<() => void>();

/** Registers how the window of a drawing writes what was drawn last. Returns what ends that. */
export function whileOpen(write: () => void): () => void {
  writers.add(write);
  return () => writers.delete(write);
}

/**
 * Writes what was drawn last into its note. The page must call it before it keeps its texts: when a tab closes, a listener
 * of the window itself would come too late.
 */
export function writeOpenDrawing(): void {
  for (const write of writers) write();
}
