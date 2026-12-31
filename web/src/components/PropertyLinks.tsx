import { type MouseEvent, memo, useState } from "react";
import { Link } from "react-router";
import { attachmentAddress } from "../api/client";
import type { Attachment, NoteSummary } from "../api/documents";
import { withSigns } from "../editor/signs";
import { editorTexts } from "../editor/texts";
import { named } from "../names";
import { usePreferences, useTexts } from "../preferences";
import type { TextPiece } from "../propertyLinks";
import { Name } from "./Name";
import { type SharedLookup, useLookedUp } from "./useLookup";

/** How much of a property is shown at once, in characters. Each piece counts as some, so that many short links count too. */
const shownAtOnce = 1500;
const leastOfPiece = 25;

/** Where the links of the properties lead. */
export interface Targets {
  notes: SharedLookup<NoteSummary>;
  files: SharedLookup<Attachment>;
  /** Asks once more for a note that seems to be missing, then opens it or offers to create it. */
  follow: (title: string) => void;
}

/** The pieces that fit, the last of them cut if need be, and whether that is not all. */
function firstPieces(lines: TextPiece[][], most: number): { pieces: TextPiece[][]; hasMore: boolean } {
  const pieces: TextPiece[][] = [];
  for (const line of lines) {
    if (most <= 0) return { pieces, hasMore: true };
    const shown: TextPiece[] = [];
    pieces.push(shown);
    for (const piece of line) {
      if (most <= 0) return { pieces, hasMore: true };
      if (piece.kind !== "file" && piece.text.length > most) {
        shown.push({ ...piece, text: `${piece.text.slice(0, most)}…` });
        return { pieces, hasMore: true };
      }
      shown.push(piece);
      most -= Math.max(leastOfPiece, piece.kind === "file" ? 0 : piece.text.length);
    }
  }
  return { pieces, hasMore: false };
}

/** The value of a property with its links. A list has a line for each entry. */
export const PropertyLinks = memo(function PropertyLinks({
  name,
  lines,
  targets,
}: {
  name: string;
  lines: TextPiece[][];
  targets: Targets;
}) {
  const texts = useTexts();
  const [shown, setShown] = useState(shownAtOnce);
  const { pieces, hasMore } = firstPieces(lines, shown);
  return (
    <>
      <ul aria-label={named(name)} className="space-y-1 text-sm">
        {pieces.map((line, position) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: two entries can be equal
          <li key={position} dir="auto" className="overflow-hidden px-2 py-0.5 wrap-anywhere">
            {line.map((piece, position) => (
              // biome-ignore lint/suspicious/noArrayIndexKey: the pieces have no name of their own
              <Piece key={position} piece={piece} targets={targets} />
            ))}
          </li>
        ))}
      </ul>
      {hasMore && (
        <button type="button" className="button button-plain mt-1" onClick={() => setShown(shown + shownAtOnce)}>
          {texts.common.more}
        </button>
      )}
    </>
  );
});

function Piece({ piece, targets }: { piece: TextPiece; targets: Targets }) {
  if (piece.kind === "note") return <NoteTarget title={piece.title} text={piece.text} targets={targets} />;
  if (piece.kind === "file") return <FileTarget hash={piece.hash} files={targets.files} />;
  return <bdi>{withSigns(piece.text)}</bdi>;
}

function NoteTarget({ title, text, targets }: { title: string; text: string; targets: Targets }) {
  const { openNote, createNote } = editorTexts[usePreferences().language];
  const answer = useLookedUp(targets.notes, title);
  const isMissing = answer.state === "missing";
  const follow = (event: MouseEvent) => {
    // In a new tab, the list of notes finds the note or offers to create it.
    if (answer.state === "found" || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    targets.follow(title);
  };
  return (
    <Link
      to={answer.state === "found" ? `/notes/${answer.value.id}` : `/notes?${new URLSearchParams({ q: title })}`}
      onClick={follow}
      title={(isMissing ? createNote : openNote)(withSigns(title))}
      className={isMissing ? "link-missing" : "link"}
    >
      <Name name={text} />
    </Link>
  );
}

function FileTarget({ hash, files }: { hash: string; files: SharedLookup<Attachment> }) {
  const texts = useTexts();
  const { openFile } = editorTexts[usePreferences().language];
  const answer = useLookedUp(files, hash);
  const shortHash = `${hash.slice(0, 12)}…`;
  if (answer.state === "missing") {
    return (
      <span className="text-destructive" title={hash}>
        {texts.note.missingFile} <span className="font-mono text-xs">{shortHash}</span>
      </span>
    );
  }
  const name = answer.state === "found" ? answer.value.name : `attachment:${shortHash}`;
  return (
    <a
      href={attachmentAddress(hash)}
      target="_blank"
      rel="noopener noreferrer"
      title={openFile(withSigns(name))}
      className="link"
    >
      <Name name={name} />
    </a>
  );
}
