export interface SearchInput {
  query: string;
  tag: string;
}

const tagInInput = /(^|\s)#(\p{L}[\p{L}\p{M}\p{Nd}_/-]*)/u;

/** Takes a #tag out of what the user typed. */
export function readSearchInput(input: string): SearchInput {
  const tag = tagInInput.exec(input)?.[2] ?? "";
  return { query: input.replace(tagInInput, " ").trim(), tag };
}

const isAccent = /\p{Mn}/gu;

/** Folds one character as the search does: without case and accents. */
const fold = (character: string) => character.toLowerCase().normalize("NFD").replace(isAccent, "");

export interface TextPart {
  text: string;
  isMatch: boolean;
}

/** Cuts a text at the words of a query, to show where they are. */
export function markMatches(text: string, query: string): TextPart[] {
  const words = [...query]
    .map(fold)
    .join("")
    .split(/[^\p{L}\p{N}]+/u)
    .filter((word) => word !== "");
  const characters = [...text];
  const folded = characters.map(fold);
  const isInMatch = new Array<boolean>(characters.length).fill(false);
  for (const word of words) {
    for (let start = 0; start < characters.length; start++) {
      let end = start;
      let found = "";
      while (end < characters.length && found.length < word.length) found += folded[end++];
      const isWordStart = start === 0 || !/[\p{L}\p{N}]/u.test(characters[start - 1]);
      if (isWordStart && found.startsWith(word)) isInMatch.fill(true, start, end);
    }
  }
  const parts: TextPart[] = [];
  characters.forEach((character, position) => {
    const last = parts.at(-1);
    if (last?.isMatch === isInMatch[position]) last.text += character;
    else parts.push({ text: character, isMatch: isInMatch[position] });
  });
  return parts;
}
