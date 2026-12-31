import { readNoteLink } from "./editor/inlineReader";

/** A part of a text in a property: words, or what leads to a note or to a file. */
export type TextPiece =
  { kind: "text"; text: string } | { kind: "note"; title: string; text: string } | { kind: "file"; hash: string };

/** No note can have a longer title, so the server need not be asked for one. */
const longestTitle = 1000;

/** Finds the links in a text that is not Markdown, as the server does for the links of a note. */
export function readTextPieces(text: string): TextPiece[] {
  const pieces: TextPiece[] = [];
  const start = /\[\[|attachment:([0-9a-f]{64})/g;
  let end = 0;
  const add = (piece: TextPiece, from: number, to: number) => {
    if (from > end) pieces.push({ kind: "text", text: text.slice(end, from) });
    pieces.push(piece);
    end = to;
    start.lastIndex = to;
  };
  for (let found = start.exec(text); found; found = start.exec(text)) {
    const [written, hash] = found;
    if (hash) {
      add({ kind: "file", hash }, found.index, found.index + written.length);
      continue;
    }
    const link = readNoteLink(text, found.index);
    if (link && link.target !== "" && link.target.length <= longestTitle) {
      const { target, heading, label } = link;
      add(
        { kind: "note", title: target, text: label || (heading ? `${target}#${heading}` : target) },
        link.from,
        link.to,
      );
    } else start.lastIndex = link?.to ?? found.index + 1;
  }
  if (end < text.length) pieces.push({ kind: "text", text: text.slice(end) });
  return pieces;
}
