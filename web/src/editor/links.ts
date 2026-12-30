import { EditorView } from "@codemirror/view";
import { openAddress, type Target } from "./addresses";
import { hostFacet, lookFacet } from "./host";
import type { Answer } from "./lookup";
import { isImageType, lookups } from "./lookups";
import type { Piece } from "./pieces";
import { isRevealed } from "./reveal";
import { withSigns } from "./signs";

/** What a link in the page carries. Its text comes from the note, so it is only ever set as an attribute. */
export type LinkAttributes = Record<string, string>;

export type LinkPiece = Exclude<Piece, { kind: "style" }>;

const linkState = (answer: Answer<unknown>) => (answer.state === "missing" ? "cm-link cm-link-missing" : "cm-link");

/** Describes a link. What the cursor is in is not asked for, because it changes with each key. */
export function linkAttributes(view: EditorView, piece: LinkPiece, isAsked: boolean): LinkAttributes {
  const known = view.plugin(lookups);
  const { texts } = view.state.facet(lookFacet);
  if (piece.kind === "note") {
    const answer = known?.notes[isAsked ? "get" : "peek"](piece.title) ?? { state: "waiting" };
    const name = withSigns(piece.title);
    const title = answer.state === "missing" ? texts.createNote(name) : texts.openNote(name);
    return { class: `${linkState(answer)} cm-link-note`, "data-note": piece.title, title };
  }
  return targetAttributes(view, piece.target, isAsked, piece.kind === "image");
}

function targetAttributes(view: EditorView, target: Target, isAsked: boolean, isImage: boolean): LinkAttributes {
  const { texts } = view.state.facet(lookFacet);
  if (target.kind === "web") {
    const title = isImage ? `${texts.foreignImage}: ${target.address}` : texts.openAddress(target.address);
    return { class: "cm-link", "data-address": target.address, title };
  }
  const files = view.plugin(lookups)?.files;
  const answer = files?.[isAsked ? "get" : "peek"](target.hash) ?? { state: "waiting" };
  const name = answer.state === "found" ? withSigns(answer.value.name) : target.hash.slice(0, 8);
  const title = answer.state === "missing" ? texts.missingFile : texts.openFile(name);
  return { class: `${linkState(answer)} cm-link-file`, "data-file": target.hash, title };
}

/** The address of a file that can be shown in place, or null while that is not known. */
export function imageAddress(view: EditorView, hash: string, isAsked: boolean): string | null {
  const answer = view.plugin(lookups)?.files[isAsked ? "get" : "peek"](hash);
  if (answer?.state !== "found" || !isImageType(answer.value.mediaType)) return null;
  return view.state.facet(hostFacet).props.attachmentUrl(hash);
}

/** Follows a link. If the note is missing, the page offers to create it. */
export async function follow(view: EditorView, element: HTMLElement, newTab: boolean): Promise<void> {
  const { note, address, file } = element.dataset;
  const { props } = view.state.facet(hostFacet);
  if (address !== undefined) openAddress(address);
  if (file !== undefined) window.open(props.attachmentUrl(file), "_blank", "noopener,noreferrer");
  if (note === undefined) return;
  const notes = view.plugin(lookups)?.notes;
  const known = notes?.peek(note);
  if (known?.state === "found") {
    props.openLink({ id: known.value.id }, newTab);
    return;
  }
  // It may have been created since. If the server does not answer, the page is told what the link says.
  const found = await notes?.refresh(note).catch(() => undefined);
  if (found) props.openLink({ id: found.id }, newTab);
  else if (found === null) props.openLink({ missingTitle: note }, newTab);
  else view.state.facet(hostFacet).tell(view.state.facet(lookFacet).texts.noAnswer);
}

const linkOf = (event: Event) =>
  event.target instanceof Element
    ? event.target.closest<HTMLElement>("[data-note], [data-address], [data-file]")
    : null;

const wantsNewTab = (event: MouseEvent) => event.ctrlKey || event.metaKey || event.button === 1;

/** Tells whether a click on a link follows it. Where the cursor is, a click only moves the cursor. */
function isToFollow(view: EditorView, link: HTMLElement, event: MouseEvent): boolean {
  if (event.button > 1 || event.shiftKey || event.altKey) return false;
  if (wantsNewTab(event)) return true;
  const position = view.posAtDOM(link);
  return !isRevealed(view.state, position, position);
}

/** For what is drawn by a widget, whose events do not reach the editor. */
export function followLinksIn(view: EditorView, element: HTMLElement): void {
  for (const type of ["click", "auxclick"] as const) {
    element.addEventListener(type, (event) => {
      const link = linkOf(event);
      if (!link || event.button > 1) return;
      event.preventDefault();
      event.stopPropagation();
      follow(view, link, wantsNewTab(event));
    });
  }
}

/** What a link leads to. Its element can be drawn again between pressing and releasing the mouse button. */
const keyOf = ({ dataset }: HTMLElement) => JSON.stringify([dataset.note, dataset.address, dataset.file]);

/** The link where the mouse button went down. The cursor does not go there, or else the text would move. */
let pressed = "";

export const clicks = EditorView.domEventHandlers({
  mousedown(event, view) {
    const link = linkOf(event);
    pressed = link && isToFollow(view, link, event) ? keyOf(link) : "";
    return pressed !== "";
  },
  click(event, view) {
    const link = linkOf(event);
    if (!link || keyOf(link) !== pressed) return false;
    follow(view, link, wantsNewTab(event));
    return true;
  },
  auxclick(event, view) {
    const link = linkOf(event);
    if (!link || keyOf(link) !== pressed || event.button !== 1) return false;
    follow(view, link, true);
    return true;
  },
});

/** Follows the link at the cursor, for the keyboard. */
export function followLinkAtCursor(view: EditorView): boolean {
  const { node, offset } = view.domAtPos(view.state.selection.main.head);
  const near = [node, node.childNodes[offset], node.childNodes[offset - 1]];
  for (const one of near) {
    const element = one instanceof HTMLElement ? one : one?.parentElement;
    const link = element?.closest<HTMLElement>("[data-note], [data-address], [data-file]");
    if (!link || !view.contentDOM.contains(link)) continue;
    follow(view, link, false);
    return true;
  }
  return false;
}
