const [isolate, endOfIsolate] = ["\u2068", "\u2069"];
/** The parts of Unicode for scripts that are written from right to left, and the signs that change the direction. */
const turning =
  /[\p{Bidi_Control}\u2028\u2029\u0590-\u08ff\ufb1d-\ufdff\ufe70-\ufeff\u{10800}-\u{10fff}\u{1e800}-\u{1efff}]/u;

/**
 * Removes the signs that change the order in which a text is shown, and those that end a paragraph: a `<bdi>` element ends
 * there too. Anyone who names something can write them.
 */
export const withoutDirectionSigns = (text: string) => text.replace(/[\p{Bidi_Control}\u2028\u2029]/gu, "");

/** Spaces, and signs that no font draws. U+2800 is an empty field of Braille. */
const unseen = /[\s\p{Default_Ignorable_Code_Point}\p{Cc}\p{Cf}\u2800]/gu;

/** A name as a page shows it where it stands alone, or `replacement` if nothing of it can be seen. */
export function shownName(name: string, replacement: string): string {
  const shown = withoutDirectionSigns(name);
  return shown.replace(unseen, "") === "" ? replacement : shown;
}

/**
 * A title or another name for the middle of a sentence that is only text, such as the label of a button. It then cannot turn
 * the words around it. Where a page can have elements, `Name` and `Sentence` show names.
 */
export const named = (name: string) =>
  turning.test(name) ? isolate + withoutDirectionSigns(name) + endOfIsolate : name;
